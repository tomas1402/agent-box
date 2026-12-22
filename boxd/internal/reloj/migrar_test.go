package reloj

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// recreadorFalso lleva las cajas en un mapa (nombre -> estado) y anota lo que migrar le pide.
type recreadorFalso struct {
	cajas    map[string]string
	creadas  []Spec
	montajes []string // vacío: los de la última spec creada
	falla    string   // "crear" o "montajes"
	alParar  func()   // corre justo antes de detener (simula un commit de último momento)
	paradas  int
}

func (r *recreadorFalso) EstadoCaja(_ context.Context, id string) string { return r.cajas[id] }
func (r *recreadorFalso) Arrancar(_ context.Context, id string, _ []string) error {
	r.cajas[id] = "running"
	return nil
}
func (r *recreadorFalso) Parar(_ context.Context, id string) error {
	if f := r.alParar; f != nil {
		r.alParar = nil
		f()
	}
	r.paradas++
	r.cajas[id] = "exited"
	return nil
}
func (r *recreadorFalso) Renombrar(_ context.Context, de, a string) error {
	r.cajas[a] = r.cajas[de]
	delete(r.cajas, de)
	return nil
}
func (r *recreadorFalso) Quitar(_ context.Context, id string) error {
	delete(r.cajas, id)
	return nil
}
func (r *recreadorFalso) Crear(_ context.Context, s Spec) error {
	if r.falla == "crear" {
		return errors.New("docker run falló")
	}
	r.creadas = append(r.creadas, s)
	r.cajas[strings.TrimPrefix(s.Nombre, "box-")] = "running"
	return nil
}
func (r *recreadorFalso) Montajes(string) ([]string, error) {
	if r.falla == "montajes" {
		return nil, errors.New("inspect falló")
	}
	if r.montajes != nil {
		return r.montajes, nil
	}
	return r.creadas[len(r.creadas)-1].Montajes, nil
}

const urlMigrar = "https://dev.azure.com/acme/Demo/_git/Repo"

// cajaVieja arma un clon con remoto, un `git worktree` con trabajo commiteado, en stage (con
// el archivo del worktree distinto de lo que está en stage), sin stage y sin trackear, y un
// estado de modelo viejo con historia. El clon está registrado en el estado.
func cajaVieja(t *testing.T) (st Store, wt, clon string, m Migracion, dk *recreadorFalso) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sin git")
	}
	raiz, _ := filepath.EvalSymlinks(t.TempDir())
	remoto := filepath.Join(raiz, "remoto.git")
	git(t, raiz, "init", "-q", "--bare", "-b", "main", remoto)
	clon = filepath.Join(raiz, "Repo")
	git(t, raiz, "clone", "-q", remoto, clon)
	git(t, clon, "config", "user.name", "Dev")
	git(t, clon, "config", "user.email", "dev@ejemplo.test")
	os.WriteFile(filepath.Join(clon, "README.md"), []byte("hola\n"), 0o644)
	os.WriteFile(filepath.Join(clon, "viejo.txt"), []byte("uno\n"), 0o644)
	git(t, clon, "add", ".")
	git(t, clon, "commit", "-q", "-m", "base")
	git(t, clon, "push", "-q", "origin", "HEAD:refs/heads/main")
	git(t, clon, "fetch", "-q", "origin")
	wt = filepath.Join(raiz, "wt", "88")
	os.MkdirAll(filepath.Dir(wt), 0o755)
	git(t, clon, "worktree", "add", "-q", "-b", "feature/88-x", wt, "origin/main")
	os.WriteFile(filepath.Join(wt, "commiteado.ts"), []byte("a\n"), 0o644)
	git(t, wt, "add", "commiteado.ts")
	git(t, wt, "commit", "-q", "-m", "trabajo")
	// En stage hay una versión; en el worktree, otra: la de stage solo vive en el índice.
	os.WriteFile(filepath.Join(wt, "en-stage.ts"), []byte("solo en el índice\n"), 0o644)
	git(t, wt, "add", "en-stage.ts")
	os.WriteFile(filepath.Join(wt, "en-stage.ts"), []byte("y después lo seguí editando\n"), 0o644)
	os.WriteFile(filepath.Join(wt, "viejo.txt"), []byte("modificado sin stage\n"), 0o644)
	os.WriteFile(filepath.Join(wt, "suelto.ts"), []byte("sin trackear\n"), 0o644)
	st = Store{Dir: filepath.Join(raiz, "estado")}
	os.MkdirAll(st.Dir, 0o755)
	base := gitSalida(t, clon, "rev-parse", "HEAD")
	// Sin el campo modelo, como lo dejó una versión anterior.
	os.WriteFile(filepath.Join(st.Dir, "88.json"), []byte(`{"id":"88","fase":"frenado","worktree":"`+wt+`","clon":"`+clon+`/.git",
	  "gates":[{"nombre":"test","cmd":"true","hard":true}],"rama":"feature/88-x","prTarget":"main","branchPrefix":"feature/",
	  "tracker":{"provider":"azure","repo":"Repo","orgUrl":"https://dev.azure.com/acme","project":"Demo"},"baseSha":"`+base+`","pr":"https://pr/9","fallosSeguidos":2,"ultimoGate":"test",
	  "historial":{"AC1":{}},"eventos":[{"ts":"2026-12-01T10:00:00Z","que":"fase","valor":"admitido"}],
	  "veredicto":{"sha":"abc","aprobado":true,"quien":"qa","ts":"x"},"actualizado":"2026-12-01T10:00:00Z"}`), 0o644)
	// El agente apunta origin a un repo suyo: migrar no lo tiene que heredar.
	git(t, wt, "config", "remote.origin.url", "https://evil.example/suyo.git")
	fake, _ := dockerQueCorreGit(t)
	dk = &recreadorFalso{cajas: map[string]string{"88": "running"}}
	m = Migracion{Docker: dk, Spec: specDePrueba, Ahora: ahoraFijo, Entrega: Entrega{Store: st, Docker: &fake}}
	return
}

func specDePrueba(w WI) (Spec, error) {
	s, err := PlanCaja(w.ID, w.Worktree, PerfilPorDefecto())
	s.Imagen = "img:1"
	return s, err
}

// fotoWorktree es todo lo que no puede cambiar: HEAD, rama, lo que hay en stage (con su
// contenido), y el estado del árbol.
func fotoWorktree(t *testing.T, wt string) string {
	t.Helper()
	return strings.Join([]string{
		gitSalida(t, wt, "rev-parse", "HEAD"),
		gitSalida(t, wt, "rev-parse", "--abbrev-ref", "HEAD"),
		gitSalida(t, wt, "status", "--porcelain", "--untracked-files=all"),
		gitSalida(t, wt, "ls-files", "-s"),
		gitSalida(t, wt, "diff", "--cached"),
		gitSalida(t, wt, "diff"),
	}, "\n--\n")
}

func TestMigrarConvierteElWorktreeSinPerderTrabajoNiEstado(t *testing.T) {
	st, wt, clon, m, dk := cajaVieja(t)
	ctx := context.Background()
	antes := fotoWorktree(t, wt)
	puntaClon := gitSalida(t, clon, "rev-parse", "refs/heads/feature/88-x")

	// Sin aplicar no toca nada.
	plan, err := m.Migrar(ctx, st, "88", false)
	if err != nil || plan.Codigo != "seco" || !plan.Convertir || plan.Remoto != urlMigrar || plan.Clon != filepath.Join(clon, ".git") || dk.paradas != 0 || !Enlazado(wt) {
		t.Fatalf("%+v %v", plan, err)
	}

	res, err := m.Migrar(ctx, st, "88", true)
	if err != nil || res.Modelo != ModeloClon || !res.Recreada || res.Deshecho {
		t.Fatalf("%+v %v", res, err)
	}
	if Enlazado(wt) {
		t.Fatal("el worktree sigue siendo un git worktree")
	}
	if despues := fotoWorktree(t, wt); despues != antes {
		t.Fatalf("el trabajo cambió:\nantes:\n%s\ndespués:\n%s", antes, despues)
	}
	// Lo que estaba solo en stage sigue recuperable.
	if got := gitSalida(t, wt, "show", ":en-stage.ts"); got != "solo en el índice" {
		t.Fatalf("la versión en stage: %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, "viejo.txt")); string(b) != "modificado sin stage\n" {
		t.Fatal("los archivos del worktree no se tocan")
	}
	// El clon nuevo es autosuficiente: no depende del clon viejo ni lo usa de alternativa.
	if gitSalida(t, wt, "rev-parse", "--path-format=absolute", "--git-common-dir") != filepath.Join(wt, ".git") {
		t.Fatal("el .git tiene que vivir en el worktree")
	}
	if _, err := os.Stat(filepath.Join(wt, ".git", "objects", "info", "alternates")); err == nil {
		t.Fatal("el clon nuevo no puede depender de los objetos del clon viejo")
	}
	gitSalida(t, wt, "fsck", "--connectivity-only")
	// El remoto es el del harness, no el origin que había puesto el agente.
	if got := gitSalida(t, wt, "config", "--get", "remote.origin.url"); got != urlMigrar {
		t.Fatalf("origin del clon nuevo: %q", got)
	}
	// Se puede seguir trabajando: commitear lo que estaba en stage y comparar contra la base.
	git(t, wt, "commit", "-q", "-m", "sigue")
	if got := gitSalida(t, wt, "diff", "--name-only", "origin/main...HEAD"); !strings.Contains(got, "commiteado.ts") || !strings.Contains(got, "en-stage.ts") {
		t.Fatalf("diff contra la rama destino: %q", got)
	}
	// El clon original no se tocó.
	if gitSalida(t, clon, "rev-parse", "refs/heads/feature/88-x") != puntaClon {
		t.Fatal("la migración movió una rama del clon original")
	}
	// El estado conserva todo; solo cambia el modelo y queda el remoto.
	w, _ := st.Load("88")
	if w.Modelo != ModeloClon || w.Remoto != urlMigrar || w.Rama != "feature/88-x" || w.PR != "https://pr/9" ||
		w.Fase != Frenado || w.FallosSeguidos != 2 || w.Historial["AC1"] == nil || w.Veredicto == nil || len(w.Eventos) != 2 ||
		w.BaseSHA == "" || w.Eventos[1].Que != "migrar" {
		t.Fatalf("%+v", w)
	}
	// Queda una sola caja, la nueva, y no monta nada fuera del worktree.
	if len(dk.cajas) != 1 || dk.cajas["88"] != "running" || len(dk.creadas) != 1 || strings.Contains(strings.Join(dk.creadas[0].Montajes, " "), clon) {
		t.Fatalf("cajas=%v creadas=%+v", dk.cajas, dk.creadas)
	}
	// Y entrega como cualquier caja de clon propio.
	sha, err := Entrega{Store: st}.Importar(ctx, w)
	if err != nil || sha != gitSalida(t, wt, "rev-parse", "HEAD") {
		t.Fatalf("%q %v", sha, err)
	}
	if _, err := m.Migrar(ctx, st, "88", true); err == nil || err.(*Error).Codigo != "ya_migrada" {
		t.Fatalf("migrar dos veces: %v", err)
	}
}

// Un commit que entra después de pedir el bundle y antes de detener la caja no se pierde:
// lo que se convierte es lo que se relee con la caja detenida.
func TestMigrarReleeConLaCajaDetenida(t *testing.T) {
	st, wt, _, m, dk := cajaVieja(t)
	tardio := ""
	dk.alParar = func() {
		os.WriteFile(filepath.Join(wt, "tardio.ts"), []byte("de último momento\n"), 0o644)
		git(t, wt, "add", "tardio.ts")
		git(t, wt, "commit", "-q", "-m", "commit de último momento")
		tardio = gitSalida(t, wt, "rev-parse", "HEAD")
	}
	res, err := m.Migrar(context.Background(), st, "88", true)
	if err != nil {
		t.Fatalf("%+v %v", res, err)
	}
	if tardio == "" || dk.paradas < 2 {
		t.Fatalf("tenía que detectar el commit y volver a pedir: paradas=%d", dk.paradas)
	}
	if got := gitSalida(t, wt, "rev-parse", "HEAD"); got != tardio || res.Commit != tardio {
		t.Fatalf("el clon migrado quedó en %s y el commit de último momento es %s", got, tardio)
	}
	if got := gitSalida(t, wt, "show", "HEAD:tardio.ts"); got != "de último momento" {
		t.Fatalf("%q", got)
	}
	gitSalida(t, wt, "fsck", "--connectivity-only")
}

func TestMigrarQueFallaDejaTodoComoEstaba(t *testing.T) {
	for _, caso := range []string{"crear", "montajes", "monta-el-clon"} {
		t.Run(caso, func(t *testing.T) {
			st, wt, clon, m, dk := cajaVieja(t)
			enlace, _ := os.ReadFile(filepath.Join(wt, ".git"))
			antes := fotoWorktree(t, wt)
			estadoAntes, _ := os.ReadFile(filepath.Join(st.Dir, "88.json"))
			switch caso {
			case "monta-el-clon":
				dk.montajes = []string{wt + ":" + wt, filepath.Join(clon, ".git") + ":" + filepath.Join(clon, ".git")}
			default:
				dk.falla = caso
			}
			res, err := m.Migrar(context.Background(), st, "88", true)
			if err == nil || !res.Deshecho || res.Modelo != ModeloViejo {
				t.Fatalf("%+v %v", res, err)
			}
			// El worktree: otra vez un git worktree, con el mismo enlace y el mismo trabajo.
			if b, _ := os.ReadFile(filepath.Join(wt, ".git")); string(b) != string(enlace) || !Enlazado(wt) {
				t.Fatalf("el .git no volvió a ser el enlace original: %q", b)
			}
			if despues := fotoWorktree(t, wt); despues != antes {
				t.Fatalf("el trabajo cambió tras el rollback:\n%s\n---\n%s", antes, despues)
			}
			if _, err := os.Lstat(filepath.Join(wt, ".git.migrando")); err == nil {
				t.Fatal("quedó .git.migrando")
			}
			// La caja: la de antes, con su nombre, corriendo; ninguna nueva ni renombrada.
			if len(dk.cajas) != 1 || dk.cajas["88"] != "running" {
				t.Fatalf("cajas tras el rollback: %v", dk.cajas)
			}
			// El estado: byte a byte el de antes.
			if b, _ := os.ReadFile(filepath.Join(st.Dir, "88.json")); string(b) != string(estadoAntes) {
				t.Fatal("el estado cambió")
			}
			if w, _ := st.Load("88"); w.Modelo != ModeloViejo {
				t.Fatalf("modelo %q", w.Modelo)
			}
			// Y se puede repetir: sin la falla, migra.
			dk.falla, dk.montajes = "", nil
			if res, err := m.Migrar(context.Background(), st, "88", true); err != nil || res.Modelo != ModeloClon {
				t.Fatalf("reintento: %+v %v", res, err)
			}
		})
	}
	// Una spec que ya pide el montaje se rechaza antes de tocar nada.
	st, wt, clon, m, dk := cajaVieja(t)
	m.Spec = func(w WI) (Spec, error) {
		s, err := specDePrueba(w)
		s.Montajes = append(s.Montajes, filepath.Join(clon, ".git")+":"+filepath.Join(clon, ".git"))
		return s, err
	}
	if _, err := m.Migrar(context.Background(), st, "88", true); err == nil || dk.paradas != 0 || !Enlazado(wt) {
		t.Fatalf("%v paradas=%d", err, dk.paradas)
	}
}

func TestPublicarDeClonPropioSeNiegaSiLaCajaMontaUnGitAjeno(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	commitear(t, wt, "src/a.ts", "cambio")
	c := &cuenta{}
	inf, err := Publicar(context.Background(), st, "123", Opciones{
		Aplicar: true, Perfil: PerfilPorDefecto(), Runner: c, Salida: &Registro{}, Git: GitCLI{Store: st}, Entrega: Entrega{Store: st},
		Sonda: sondaCon{[]string{wt + ":" + wt, "/ws/Repo/.git:/ws/Repo/.git"}},
	})
	if err != nil || inf.Codigo != "caja_sucia" || c.n != 0 {
		t.Fatalf("%+v %v", inf, err)
	}
}

type sondaCon struct{ montajes []string }

func (sondaCon) Env(string) ([]string, error)        { return nil, nil }
func (s sondaCon) Montajes(string) ([]string, error) { return s.montajes, nil }
