package reloj

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Hallazgo 2: los objetos del clon no se leen en el lugar. Sin caja se copian confinados, y
// un clon que declara alternates o esconde objetos detrás de un enlace no se importa.
func TestImportarNoSigueAlternatesNiEnlacesDelClon(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	ctx := context.Background()
	// Otro repo del host, con un commit que la caja no tiene que poder sacar.
	ajeno := filepath.Join(filepath.Dir(wt), "ajeno")
	os.MkdirAll(ajeno, 0o755)
	git(t, ajeno, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(ajeno, "secreto.txt"), []byte("CLAVE-DEL-HOST\n"), 0o644)
	git(t, ajeno, "add", ".")
	git(t, ajeno, "commit", "-q", "-m", "secreto")
	secreto := gitSalida(t, ajeno, "rev-parse", "HEAD")
	w, _ := st.Load("123")
	e := Entrega{Store: st}
	enRepoDeBoxd := func() bool { return tieneCommit(ctx, e.Repo("123"), secreto) }

	// El agente declara el repo ajeno como alternativa y apunta su rama al commit ajeno.
	os.WriteFile(filepath.Join(wt, ".git", "objects", "info", "alternates"), []byte(filepath.Join(ajeno, ".git", "objects")+"\n"), 0o644)
	os.WriteFile(filepath.Join(wt, ".git", "refs", "heads", "main"), []byte(secreto+"\n"), 0o644)
	if _, err := e.Importar(ctx, w); err == nil || err.(*Error).Codigo != "alternates" {
		t.Fatalf("con alternates tenía que negarse: %v", err)
	}
	if enRepoDeBoxd() {
		t.Fatal("el commit del repo ajeno llegó al repo de boxd por alternates")
	}
	// Sin alternates, pero con el directorio del objeto enlazado al repo ajeno.
	os.Remove(filepath.Join(wt, ".git", "objects", "info", "alternates"))
	dirObj := filepath.Join(wt, ".git", "objects", secreto[:2])
	os.RemoveAll(dirObj)
	os.Symlink(filepath.Join(ajeno, ".git", "objects", secreto[:2]), dirObj)
	if _, err := e.Importar(ctx, w); err == nil {
		t.Fatal("un objeto detrás de un enlace no se importa")
	}
	// Y con todo objects/ enlazado.
	os.Rename(filepath.Join(wt, ".git", "objects"), filepath.Join(wt, ".git", "objects.bak"))
	os.Symlink(filepath.Join(ajeno, ".git", "objects"), filepath.Join(wt, ".git", "objects"))
	if _, err := e.Importar(ctx, w); err == nil {
		t.Fatal("objects/ enlazado no se importa")
	}
	if enRepoDeBoxd() {
		t.Fatal("el commit del repo ajeno llegó al repo de boxd por un enlace")
	}
	// El espejo de boxd no copió nada de afuera.
	espejo := strings.TrimSuffix(e.Repo("123"), ".git") + ".espejo.git"
	if _, err := os.Stat(filepath.Join(espejo, "objects", secreto[:2], secreto[2:])); err == nil {
		t.Fatal("el objeto ajeno quedó en el espejo")
	}
}

// Con caja, boxd no toca los archivos de objetos del clon: todo llega por el bundle que arma
// la caja, y un bundle que no verifica no se importa.
func TestConCajaTodoLlegaPorBundleVerificado(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	ctx := context.Background()
	sha := commitear(t, wt, "src/a.ts", "cambio")
	w, _ := st.Load("123")
	// Una caja que contesta basura en vez de un bundle.
	dir := t.TempDir()
	basura := filepath.Join(dir, "docker")
	os.WriteFile(basura, []byte("#!/bin/sh\n[ \"$1\" = inspect ] && { echo running; exit 0; }\necho 'esto no es un bundle'\n"), 0o755)
	e := Entrega{Store: st, Docker: &Docker{Bin: basura}}
	if _, err := e.Importar(ctx, w); err == nil || !strings.Contains(err.Error(), "bundle verify") {
		t.Fatalf("un bundle inválido no se importa: %v", err)
	}
	if tieneCommit(ctx, e.Repo("123"), sha) {
		t.Fatal("el commit llegó sin bundle válido")
	}
	// Con una caja de verdad (falsa: corre el git de la caja acá) llega, y no hay espejo:
	// el host no copió ni abrió los objetos del clon.
	dk, log := dockerQueCorreGit(t)
	e = Entrega{Store: st, Docker: &dk, Usuario: "agent"}
	if got, err := e.Importar(ctx, w); err != nil || got != sha {
		t.Fatalf("%q %v", got, err)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "git bundle create - HEAD") {
		t.Fatalf("el bundle se pide a la caja: %s", b)
	}
	if _, err := os.Stat(strings.TrimSuffix(e.Repo("123"), ".git") + ".espejo.git"); err == nil {
		t.Fatal("con caja no se copian objetos del clon en el host")
	}
	// Observar también va por la caja.
	commitear(t, wt, "src/b.ts", "otro")
	g := GitCLI{Store: st, Docker: &dk, Usuario: "agent"}
	if toc, err := g.Tocados(ctx, wt, "origin/main"); err != nil || !strings.Contains(strings.Join(toc, " "), "src/b.ts") {
		t.Fatalf("%v %v", toc, err)
	}
	// Caja apagada y commit nuevo sin importar: sin datos, no git en el host.
	commitear(t, wt, "src/c.ts", "con la caja apagada")
	apagada := filepath.Join(dir, "apagada")
	os.WriteFile(apagada, []byte("#!/bin/sh\n[ \"$1\" = inspect ] && { echo exited; exit 0; }\nexit 1\n"), 0o755)
	g = GitCLI{Store: st, Docker: &Docker{Bin: apagada}}
	if _, err := g.Tocados(ctx, wt, "origin/main"); err == nil || err.(*Error).Codigo != "sin_datos" {
		t.Fatalf("caja apagada: %v", err)
	}
	if w, err := Latido(ctx, st, g, "123", time.Now()); err != nil || w.ID != "123" {
		t.Fatalf("el latido de una caja apagada no es un error: %v", err)
	}
	// Con Calentar, se arranca y sigue.
	arrancada := false
	e = Entrega{Store: st, Docker: &Docker{Bin: apagada}, Calentar: func(context.Context, string) error { arrancada = true; return nil }}
	e.Importar(ctx, w)
	if !arrancada {
		t.Fatal("con Calentar, la caja apagada se arranca")
	}
}

// Hallazgo 4: borrar una rama empaquetada no escribe a través de un temporal predecible ni
// de un enlace plantado en el clon.
func TestBorrarRamaLocalNoPisaArchivosDelHost(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	clon := filepath.Join(base, "clon")
	os.MkdirAll(clon, 0o755)
	git(t, clon, "init", "-q", "-b", "main")
	git(t, clon, "commit", "-q", "--allow-empty", "-m", "x")
	git(t, clon, "branch", "feature/1")
	git(t, clon, "pack-refs", "--all")
	gitDir := filepath.Join(clon, ".git")
	victima := filepath.Join(base, "victima")
	os.WriteFile(victima, []byte("intacto"), 0o644)
	// El temporal que usaba boxd, plantado como enlace a un archivo del host.
	os.Symlink(victima, filepath.Join(gitDir, "packed-refs.boxd"))
	if err := borrarRamaLocal(gitDir, "feature/1"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victima); string(b) != "intacto" {
		t.Fatalf("se pisó un archivo del host: %q", b)
	}
	if out := gitSalida(t, clon, "branch", "--list", "feature/1"); out != "" {
		t.Fatalf("la rama sigue: %q", out)
	}
	if gitSalida(t, clon, "rev-parse", "main") == "" {
		t.Fatal("se perdieron los otros refs")
	}
	// packed-refs enlazado hacia afuera: no se lee ni se escribe a través.
	git(t, clon, "branch", "feature/2")
	git(t, clon, "pack-refs", "--all")
	os.Rename(filepath.Join(gitDir, "packed-refs"), filepath.Join(base, "packed-afuera"))
	os.Symlink(filepath.Join(base, "packed-afuera"), filepath.Join(gitDir, "packed-refs"))
	antes, _ := os.ReadFile(filepath.Join(base, "packed-afuera"))
	if err := borrarRamaLocal(gitDir, "feature/2"); err == nil {
		t.Fatal("con packed-refs enlazado tenía que fallar")
	}
	if despues, _ := os.ReadFile(filepath.Join(base, "packed-afuera")); string(despues) != string(antes) {
		t.Fatal("se escribió a través del enlace")
	}
	// refs/heads enlazado: el ref suelto de afuera no se borra.
	afuera := filepath.Join(base, "refs-afuera")
	os.MkdirAll(afuera, 0o755)
	os.WriteFile(filepath.Join(afuera, "x"), []byte("no me borres"), 0o644)
	os.RemoveAll(filepath.Join(gitDir, "refs", "heads"))
	os.Symlink(afuera, filepath.Join(gitDir, "refs", "heads"))
	borrarRamaLocal(gitDir, "x")
	if _, err := os.Stat(filepath.Join(afuera, "x")); err != nil {
		t.Fatal("se borró un archivo fuera del clon")
	}
}

// Hallazgo 6: testsConCodigo mira el commit que sale, no el worktree.
func TestUnTestSinCommitearNoSatisfaceTestsConCodigo(t *testing.T) {
	cfg := strings.Replace(cfgBueno, `"prTarget"`, `"reglas": {"testsConCodigo": true}, "prTarget"`, 1)
	st, wt, _ := cajaConClon(t, cfg)
	ctx := context.Background()
	commitear(t, wt, "src/a.ts", "solo producción")
	// El test existe en el worktree pero no está commiteado: no llega al PR.
	tocar(t, wt, "src/a.spec.ts", time.Now())
	pub := func() (Informe, *cuenta) {
		c := &cuenta{fn: func(dir string) {
			os.MkdirAll(filepath.Join(dir, "e2e"), 0o755)
			os.WriteFile(filepath.Join(dir, "e2e", "report.json"), []byte("ok"), 0o644)
		}}
		inf, err := Publicar(ctx, st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: c, Sonda: SondaVacia{}, Salida: &Registro{}, Git: GitCLI{Store: st}, Entrega: Entrega{Store: st}, Ahora: time.Now})
		if err != nil {
			t.Fatal(err)
		}
		return inf, c
	}
	if inf, c := pub(); inf.Codigo != "sin_tests" || c.n != 0 {
		t.Fatalf("con el test sin commitear: %+v", inf)
	}
	// Tampoco por la librería sin Entrega.
	w, _ := st.Load("123")
	if cod, _ := chequearReglas(ctx, w, GitCLI{Store: st}, time.Now(), nil); cod != "sin_tests" {
		t.Fatalf("%q", cod)
	}
	// Commiteado, pasa.
	git(t, wt, "add", "-A")
	git(t, wt, "commit", "-q", "-m", "con test")
	if inf, _ := pub(); !inf.Publico {
		t.Fatalf("con el test commiteado: %+v", inf)
	}
	// Sin commit del alta en el estado no hay contra qué medir: falla cerrado.
	st2, wt2, _ := cajaConClon(t, cfg)
	commitear(t, wt2, "src/a.ts", "x")
	w2, _ := st2.Load("123")
	w2.BaseSHA = ""
	st2.Save(w2)
	if cod, _ := chequearReglas(ctx, w2, GitCLI{Store: st2}, time.Now(), nil); cod != codReglasGit {
		t.Fatalf("%q", cod)
	}
}

// Hallazgo 9: lo que está solo en stage también es trabajo sin publicar.
func TestQuemarNoBorraConCambiosSoloEnStage(t *testing.T) {
	ws, _ := filepath.EvalSymlinks(t.TempDir())
	raiz := filepath.Join(ws, "wt")
	os.MkdirAll(raiz, 0o755)
	remoto := filepath.Join(ws, "remoto.git")
	gitT(t, ws, "init", "-q", "--bare", "-b", "main", remoto)
	wt := filepath.Join(raiz, "55")
	gitT(t, ws, "clone", "-q", remoto, wt)
	gitT(t, wt, "config", "user.email", "a@b")
	gitT(t, wt, "config", "user.name", "a")
	os.WriteFile(filepath.Join(wt, "a.txt"), []byte("publicado\n"), 0o644)
	gitT(t, wt, "add", "a.txt")
	gitT(t, wt, "commit", "-q", "-m", "trabajo")
	head := gitT(t, wt, "rev-parse", "HEAD")
	// Una versión nueva queda en stage y el archivo vuelve a ser el del commit.
	os.WriteFile(filepath.Join(wt, "a.txt"), []byte("trabajo que solo está en el índice\n"), 0o644)
	gitT(t, wt, "add", "a.txt")
	os.WriteFile(filepath.Join(wt, "a.txt"), []byte("publicado\n"), 0o644)
	st := Store{Dir: filepath.Join(ws, "estado")}
	w := WI{ID: "55", Fase: Cerrado, Modelo: ModeloClon, Worktree: wt, PRTarget: "main", Rama: "feature/55", HeadMergeado: head}
	st.Save(w)
	q := Quemador{Raiz: raiz, Docker: &cajaFalsa{estados: map[string]string{}}}
	p, err := q.Quemar(context.Background(), st, "55", true, false)
	if err == nil || err.(*Error).Codigo != "cambios_sin_publicar" || p.Aplicado || !strings.Contains(err.Error(), "stage") {
		t.Fatalf("%+v %v", p, err)
	}
	if _, e := os.Stat(wt); e != nil {
		t.Fatal("se borró el worktree con trabajo en stage")
	}
	// Sin nada en stage, se quema.
	gitT(t, wt, "reset", "-q", "--hard", "HEAD")
	if p, err := q.Quemar(context.Background(), st, "55", true, false); err != nil || !p.Aplicado {
		t.Fatalf("%+v %v", p, err)
	}
}

// Hallazgo 10: el PR recién abierto también tiene que mostrar el commit certificado.
func TestPRNuevoEnOtroCommitNoQuedaListo(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	sha := commitear(t, wt, "src/a.ts", "cambio")
	pub := func(reg *Registro) Informe {
		inf, err := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Salida: reg, Git: GitCLI{Store: st}, Entrega: Entrega{Store: st}})
		if err != nil {
			t.Fatal(err)
		}
		return inf
	}
	// Alguien empujó a la rama entre el push de boxd y el alta del PR.
	reg := &Registro{HeadDelPRNuevo: strings.Repeat("b", 40)}
	inf := pub(reg)
	if inf.Codigo != "pr_otro_commit" || inf.Publico || inf.Fase == Listo || llamadasCon(reg, "pr create") != 1 || llamadasCon(reg, "work-item update") != 0 {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
	if w, _ := st.Load("123"); w.Fase == Listo {
		t.Fatal("quedó listo con un PR que muestra otro commit")
	}
	// Con el PR en el commit certificado, sí.
	reg = &Registro{}
	if inf := pub(reg); !inf.Publico || inf.Fase != Listo {
		t.Fatalf("%+v", inf)
	}
	if !strings.Contains(strings.Join(reg.Llamadas[0], " "), sha) {
		t.Fatalf("%v", reg.Llamadas)
	}
}

// Segunda vuelta, 5: el adjunto se sube desde los bytes que boxd ya leyó confinado; a la CLI
// del tracker no se le pasa una ruta del worktree (la caja podría cambiarla por un enlace).
type salidaQueAnota struct {
	*Registro
	antes func()
	visto string
}

func (s *salidaQueAnota) Correr(ctx context.Context, argv []string) (string, error) {
	for _, a := range argv {
		if ruta, ok := strings.CutPrefix(a, "@"); ok {
			if s.antes != nil {
				s.antes()
			}
			b, _ := os.ReadFile(ruta) // lo que abriría la CLI
			s.visto = ruta + "\x00" + string(b)
		}
	}
	return s.Registro.Correr(ctx, argv)
}

func TestElAdjuntoNoSeReabrePorLaRutaDelWorktree(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	w, _ := st.Load("123")
	w.Tracker.OrgURL = "https://dev.azure.com/acme"
	secreto := filepath.Join(filepath.Dir(wt), "secreto")
	os.WriteFile(secreto, []byte("CLAVE-DEL-HOST"), 0o600)
	reporte := filepath.Join(wt, "e2e", "report.json")
	os.MkdirAll(filepath.Dir(reporte), 0o755)
	os.WriteFile(reporte, []byte(`{"ok":true}`), 0o644)
	prov, _ := ProveedorDe(w.Tracker)
	// La caja cambia el reporte por un enlace justo cuando la CLI lo va a abrir.
	sal := &salidaQueAnota{Registro: &Registro{}, antes: func() {
		os.Remove(reporte)
		os.Symlink(secreto, reporte)
	}}
	if _, err := adjuntarE2E(context.Background(), w, prov, sal, reporte, "abc"); err != nil {
		t.Fatal(err)
	}
	ruta, contenido, _ := strings.Cut(sal.visto, "\x00")
	if ruta == "" || strings.HasPrefix(ruta, wt) {
		t.Fatalf("a la CLI se le pasó una ruta del worktree: %q", ruta)
	}
	if contenido != `{"ok":true}` {
		t.Fatalf("la CLI habría subido %q", contenido)
	}
	if _, err := os.Stat(ruta); err == nil {
		t.Fatal("la copia temporal no se borró")
	}
	// Y si el reporte ya es un enlace, no se sube nada.
	sal2 := &salidaQueAnota{Registro: &Registro{}}
	if _, err := adjuntarE2E(context.Background(), w, prov, sal2, reporte, "abc"); err == nil || sal2.visto != "" {
		t.Fatalf("un reporte enlazado no se adjunta: %v %q", err, sal2.visto)
	}
}

// Segunda vuelta, 6: repetir el alta de una caja sin commit del alta no adopta el HEAD del agente.
func TestRepetirElAltaSinCommitBaseNoAdoptaElHead(t *testing.T) {
	cfg := strings.Replace(cfgBueno, `"prTarget"`, `"reglas": {"testsConCodigo": true}, "prTarget"`, 1)
	st, wt, _ := cajaConClon(t, cfg)
	ctx := context.Background()
	base := gitSalida(t, wt, "rev-parse", "HEAD")
	// Un estado viejo: sin commit del alta. El agente ya commiteó código sin tests.
	w, _ := st.Load("123")
	w.BaseSHA = ""
	st.Save(w)
	commitear(t, wt, "src/a.ts", "solo producción")
	conf := filepath.Join(filepath.Dir(wt), "harness.json")
	if _, err := Alta(st, "123", wt, conf, "", PerfilPorDefecto(), ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	if w, _ = st.Load("123"); w.BaseSHA != "" {
		t.Fatalf("el alta repetida adoptó %s como base", w.BaseSHA)
	}
	if cod, det := chequearReglas(ctx, w, GitCLI{Store: st}, time.Now(), nil); cod != codReglasGit || !strings.Contains(det, "--base-commit") {
		t.Fatalf("sin base confiable la regla no se evalúa: %q %q", cod, det)
	}
	// Con la base explícita del operador, la regla ve el commit sin tests.
	if _, err := AltaCon(st, "123", wt, conf, "", PerfilPorDefecto(), ahoraFijo(), OpcAlta{CommitBase: base}); err != nil {
		t.Fatal(err)
	}
	w, _ = st.Load("123")
	if cod, _ := chequearReglas(ctx, w, GitCLI{Store: st}, time.Now(), nil); w.BaseSHA != base || cod != "sin_tests" {
		t.Fatalf("base=%s cod=%q", w.BaseSHA, cod)
	}
}

// Segunda vuelta, 8: si la vuelta atrás falla, no se informa "deshecho": queda migracion_rota.
type recreadorQueNoVuelve struct{ *recreadorFalso }

func (r recreadorQueNoVuelve) Renombrar(ctx context.Context, de, a string) error {
	if strings.HasSuffix(de, sufijoPrevia) {
		return &Error{Codigo: "docker", Mensaje: "rename falló"}
	}
	return r.recreadorFalso.Renombrar(ctx, de, a)
}

func TestMigrarConRollbackFallidoQuedaRota(t *testing.T) {
	st, _, _, m, dk := cajaVieja(t)
	dk.falla = "montajes"
	m.Docker = recreadorQueNoVuelve{dk}
	ctx := context.Background()
	res, err := m.Migrar(ctx, st, "88", true)
	if err == nil || err.(*Error).Codigo != "migracion_rota" || res.Deshecho || res.Codigo != "migracion_rota" {
		t.Fatalf("%+v %v", res, err)
	}
	if !strings.Contains(err.Error(), "rename falló") || !strings.Contains(err.Error(), "box-88-previa") {
		t.Fatalf("el detalle tiene que decir qué no volvió: %v", err)
	}
	w, _ := st.Load("88")
	if w.MigracionRota == nil || !strings.Contains(w.MigracionRota.Detalle, "rename falló") || w.Modelo != ModeloViejo {
		t.Fatalf("%+v", w.MigracionRota)
	}
	// Con la marca, ni migrar ni publicar siguen como si nada.
	if _, err := m.Migrar(ctx, st, "88", true); err == nil || err.(*Error).Codigo != "migracion_rota" {
		t.Fatalf("%v", err)
	}
	c := &cuenta{}
	inf, _ := Publicar(ctx, st, "88", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: c, Sonda: SondaVacia{}, Salida: &Registro{}})
	if inf.Codigo != "migracion_rota" || c.n != 0 {
		t.Fatalf("%+v", inf)
	}
	// Una persona lo resuelve y saca la marca.
	if w, err := ResolverMigracion(st, "88", ahoraFijo()); err != nil || w.MigracionRota != nil {
		t.Fatalf("%v", err)
	}
}

// Segunda vuelta, 9: un submódulo cambiado solo en stage también frena la quema.
func TestQuemarVeUnGitlinkSoloEnStage(t *testing.T) {
	ws, _ := filepath.EvalSymlinks(t.TempDir())
	raiz := filepath.Join(ws, "wt")
	os.MkdirAll(raiz, 0o755)
	remoto := filepath.Join(ws, "remoto.git")
	gitT(t, ws, "init", "-q", "--bare", "-b", "main", remoto)
	wt := filepath.Join(raiz, "56")
	gitT(t, ws, "clone", "-q", remoto, wt)
	gitT(t, wt, "config", "user.email", "a@b")
	gitT(t, wt, "config", "user.name", "a")
	os.WriteFile(filepath.Join(wt, "a.txt"), []byte("x\n"), 0o644)
	gitT(t, wt, "add", "a.txt")
	gitT(t, wt, "commit", "-q", "-m", "base")
	uno := gitT(t, wt, "rev-parse", "HEAD")
	gitT(t, wt, "update-index", "--add", "--cacheinfo", "160000,"+uno+",sub")
	gitT(t, wt, "commit", "-q", "-m", "con submódulo")
	head := gitT(t, wt, "rev-parse", "HEAD")
	// El submódulo apunta a otro commit, solo en el índice.
	gitT(t, wt, "update-index", "--cacheinfo", "160000,"+head+",sub")
	st := Store{Dir: filepath.Join(ws, "estado")}
	st.Save(WI{ID: "56", Fase: Cerrado, Modelo: ModeloClon, Worktree: wt, PRTarget: "main", Rama: "feature/56", HeadMergeado: head})
	q := Quemador{Raiz: raiz, Docker: &cajaFalsa{estados: map[string]string{}}}
	p, err := q.Quemar(context.Background(), st, "56", true, false)
	if err == nil || err.(*Error).Codigo != "cambios_sin_publicar" || p.Aplicado || !strings.Contains(err.Error(), "sub") {
		t.Fatalf("%+v %v", p, err)
	}
}

// Segunda vuelta, 10: se verifica el PR que se creó (por su número), no el primero abierto.
func TestElPRNuevoSeVerificaPorSuNumero(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	sha := commitear(t, wt, "src/a.ts", "cambio")
	otro := strings.Repeat("b", 40)
	pub := func(tras string) Informe {
		reg := &Registro{PRsTrasAbrir: tras}
		inf, err := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Salida: reg, Git: GitCLI{Store: st}, Entrega: Entrega{Store: st}})
		if err != nil {
			t.Fatal(err)
		}
		return inf
	}
	pr := func(id int, head string) string {
		return `{"pullRequestId": ` + itoa(id) + `, "status": "active", "lastMergeSourceCommit": {"commitId": "` + head + `"}}`
	}
	// Otro PR abierto de la rama (más nuevo) está en el commit certificado; el que abrió boxd (el 1), no.
	if inf := pub("[" + pr(7, sha) + "," + pr(1, otro) + "]"); inf.Codigo != "pr_otro_commit" || inf.Publico {
		t.Fatalf("otro PR no certifica al que se abrió: %+v", inf)
	}
	// El que abrió boxd no aparece en el listado: tampoco.
	if inf := pub("[" + pr(7, sha) + "]"); inf.Codigo != "pr_otro_commit" || inf.Publico {
		t.Fatalf("%+v", inf)
	}
	// El que abrió boxd está bien, aunque haya otro en otro commit.
	if inf := pub("[" + pr(7, otro) + "," + pr(1, sha) + "]"); !inf.Publico {
		t.Fatalf("%+v", inf)
	}
}

// Nuevos de quemar: sin .git no se borra un worktree con archivos, y un ref remoto del clon
// (que escribe el agente) no prueba que el commit esté publicado.
func TestQuemarFallaCerradoYNoCreeEnLosRefsDelClon(t *testing.T) {
	ws, raiz, _, wt, st := nodoConClon(t)
	ctx := context.Background()
	q := Quemador{Raiz: raiz, Workspace: ws, Docker: &cajaFalsa{estados: map[string]string{}}, Remoto: lsDe(raiz)}
	// El commit nunca se empujó. El agente se inventa el ref remoto en el clon.
	head := gitT(t, wt, "rev-parse", "HEAD")
	gitT(t, wt, "update-ref", "refs/remotes/origin/feature/1234-x", head)
	gitT(t, wt, "update-ref", "refs/remotes/origin/main", head)
	p, err := q.Quemar(ctx, st, "1234", true, false)
	if err == nil || err.(*Error).Codigo != "rama_sin_publicar" || p.Aplicado {
		t.Fatalf("un ref remoto local no prueba nada: %+v %v", p, err)
	}
	if _, e := os.Stat(filepath.Join(wt, "a.txt")); e != nil {
		t.Fatal("se borró trabajo sin publicar")
	}
	// Sin .git (roto o borrado) y con archivos: no se puede saber, no se borra.
	enlace, _ := os.ReadFile(filepath.Join(wt, ".git"))
	os.Remove(filepath.Join(wt, ".git"))
	p, err = q.Quemar(ctx, st, "1234", true, false)
	if err == nil || err.(*Error).Codigo != "git" || p.Aplicado {
		t.Fatalf("sin .git tenía que frenar: %+v %v", p, err)
	}
	if _, e := os.Stat(filepath.Join(wt, "a.txt")); e != nil {
		t.Fatal("se borró un worktree que no se pudo consultar")
	}
	// Publicado de verdad (está en el remoto): se quema.
	os.WriteFile(filepath.Join(wt, ".git"), enlace, 0o644)
	gitT(t, wt, "push", "-q", "origin", "HEAD:refs/heads/feature/1234-x")
	if p, err := q.Quemar(ctx, st, "1234", true, false); err != nil || !p.Aplicado || !strings.Contains(p.Verificado, "ls-remote") {
		t.Fatalf("%+v %v", p, err)
	}
}

// Tercera vuelta, 8: una caja que estaba apagada vuelve a quedar apagada si migrar falla.
func TestMigrarQueFallaDejaApagadaLaCajaQueEstabaApagada(t *testing.T) {
	st, wt, _, m, dk := cajaVieja(t)
	dk.cajas["88"] = "exited"
	// La importación falla: la caja contesta basura en vez de un bundle.
	dir := t.TempDir()
	basura := filepath.Join(dir, "docker")
	os.WriteFile(basura, []byte("#!/bin/sh\n[ \"$1\" = inspect ] && { echo running; exit 0; }\ncase \"$*\" in *bundle*) echo basura; exit 0;; esac\nexit 0\n"), 0o755)
	m.Entrega.Docker = &Docker{Bin: basura}
	res, err := m.Migrar(context.Background(), st, "88", true)
	if err == nil || !res.Deshecho {
		t.Fatalf("%+v %v", res, err)
	}
	if dk.cajas["88"] != "exited" || len(dk.cajas) != 1 {
		t.Fatalf("la caja estaba apagada y quedó: %v", dk.cajas)
	}
	if !Enlazado(wt) {
		t.Fatal("el worktree cambió")
	}
}

// Tercera vuelta, nuevo: repetir el alta no borra una migración rota.
func TestRepetirElAltaConservaLaMigracionRota(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	commitear(t, wt, "src/a.ts", "cambio")
	w, _ := st.Load("123")
	w.MigracionRota = &MigracionRota{Detalle: "quedó box-123-previa", TS: "2026-12-14T10:00:00Z"}
	st.Save(w)
	conf := filepath.Join(filepath.Dir(wt), "harness.json")
	if _, err := Alta(st, "123", wt, conf, "", PerfilPorDefecto(), ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	if w, _ = st.Load("123"); w.MigracionRota == nil || w.MigracionRota.Detalle != "quedó box-123-previa" {
		t.Fatalf("el alta repetida borró la marca: %+v", w.MigracionRota)
	}
	c := &cuenta{}
	inf, _ := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: c, Sonda: SondaVacia{}, Salida: &Registro{}, Git: GitCLI{Store: st}, Entrega: Entrega{Store: st}})
	if inf.Codigo != "migracion_rota" || c.n != 0 {
		t.Fatalf("%+v", inf)
	}
	if _, err := ResolverMigracion(st, "123", ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	if inf, _ := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Salida: &Registro{}, Git: GitCLI{Store: st}, Entrega: Entrega{Store: st}}); !inf.Publico {
		t.Fatalf("resuelta, publica: %+v", inf)
	}
}

// Cuarta vuelta: si docker no contesta el estado durante la vuelta atrás, "desconocido" no
// es "apagada": se intenta parar igual y, sin confirmación, no se informa Deshecho.
type recreadorCiego struct {
	*recreadorFalso
	ciego      *bool // inspect falla desde que se arranca la caja
	seRecupera bool  // ...y vuelve a contestar después de un Parar
}

func (r recreadorCiego) EstadoCaja(ctx context.Context, id string) string {
	if *r.ciego {
		return ""
	}
	return r.recreadorFalso.EstadoCaja(ctx, id)
}
func (r recreadorCiego) Arrancar(ctx context.Context, id string, dns []string) error {
	*r.ciego = true
	return r.recreadorFalso.Arrancar(ctx, id, dns)
}
func (r recreadorCiego) Parar(ctx context.Context, id string) error {
	if r.seRecupera {
		*r.ciego = false
	}
	return r.recreadorFalso.Parar(ctx, id)
}

func TestMigrarNoDaPorDeshechoLoQueNoPuedeConfirmar(t *testing.T) {
	basura := func(t *testing.T) *Docker {
		bin := filepath.Join(t.TempDir(), "docker")
		os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$1\" = inspect ] && { echo running; exit 0; }\ncase \"$*\" in *bundle*) echo basura; exit 0;; esac\nexit 0\n"), 0o755)
		return &Docker{Bin: bin}
	}
	// docker no vuelve a contestar: la caja apagada se intenta parar, y como no se puede
	// confirmar, queda migracion_rota.
	st, _, _, m, dk := cajaVieja(t)
	dk.cajas["88"] = "exited"
	ciego := false
	m.Docker = recreadorCiego{recreadorFalso: dk, ciego: &ciego}
	m.Entrega.Docker = basura(t)
	res, err := m.Migrar(context.Background(), st, "88", true)
	if err == nil || err.(*Error).Codigo != "migracion_rota" || res.Deshecho {
		t.Fatalf("sin confirmación no es Deshecho: %+v %v", res, err)
	}
	if dk.cajas["88"] != "exited" || dk.paradas == 0 {
		t.Fatalf("con el estado desconocido se intenta parar igual: %v paradas=%d", dk.cajas, dk.paradas)
	}
	if w, _ := st.Load("88"); w.MigracionRota == nil || !strings.Contains(w.MigracionRota.Detalle, "could not be confirmed") {
		t.Fatalf("%+v", w.MigracionRota)
	}
	// docker vuelve a contestar después de parar: confirmado, Deshecho.
	st2, _, _, m2, dk2 := cajaVieja(t)
	dk2.cajas["88"] = "exited"
	ciego2 := false
	m2.Docker = recreadorCiego{recreadorFalso: dk2, ciego: &ciego2, seRecupera: true}
	m2.Entrega.Docker = basura(t)
	res, err = m2.Migrar(context.Background(), st2, "88", true)
	if err == nil || !res.Deshecho || dk2.cajas["88"] != "exited" {
		t.Fatalf("%+v %v %v", res, err, dk2.cajas)
	}
	if w, _ := st2.Load("88"); w.MigracionRota != nil {
		t.Fatal("confirmada la vuelta atrás, no queda rota")
	}
}
