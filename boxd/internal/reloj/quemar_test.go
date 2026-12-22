package reloj

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

// nodoConClon arma un workspace de ejemplo: un clon con remoto, la raíz wt/ y el
// worktree de la caja 1234 en su rama, con un commit propio.
// lsDe hace de ls-remote contra el remoto de prueba (<ws>/remoto.git): la prueba de
// "publicado" sale del remoto, no de los refs/remotes del clon.
func lsDe(raiz string) func(context.Context, WI, string) string {
	bare := filepath.Join(filepath.Dir(raiz), "remoto.git")
	return func(_ context.Context, _ WI, rama string) string {
		out, err := exec.Command("git", "-C", bare, "rev-parse", "--verify", "-q", "refs/heads/"+rama).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
}

func nodoConClon(t *testing.T) (ws, raiz, clon, wt string, st Store) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sin git")
	}
	ws = t.TempDir()
	raiz = filepath.Join(ws, "wt")
	os.MkdirAll(raiz, 0o755)
	remoto := filepath.Join(ws, "remoto.git")
	gitT(t, ws, "init", "-q", "--bare", remoto)
	clon = filepath.Join(ws, "Repo")
	gitT(t, ws, "clone", "-q", remoto, clon)
	gitT(t, clon, "config", "user.email", "a@b")
	gitT(t, clon, "config", "user.name", "a")
	gitT(t, clon, "commit", "-q", "--allow-empty", "-m", "base")
	gitT(t, clon, "push", "-q", "origin", "HEAD:refs/heads/main")
	wt = filepath.Join(raiz, "1234")
	gitT(t, clon, "worktree", "add", "-q", "-b", "feature/1234-x", wt)
	os.WriteFile(filepath.Join(wt, "a.txt"), []byte("x"), 0o644)
	gitT(t, wt, "add", "a.txt")
	gitT(t, wt, "commit", "-q", "-m", "trabajo")
	os.MkdirAll(filepath.Join(wt, ".caja", "evidencia"), 0o755)
	os.WriteFile(filepath.Join(wt, ".caja", "evidencia", "AC1.png"), []byte("png"), 0o644)
	os.MkdirAll(filepath.Join(wt, "node_modules", "x"), 0o755) // ignorado: lo borra el RemoveAll
	os.WriteFile(filepath.Join(clon, ".git", "info", "exclude"), []byte(".caja/\nnode_modules/\n"), 0o644)
	st = Store{Dir: filepath.Join(ws, "estado")}
	if err := st.Save(WI{ID: "1234", Fase: Cerrado, Worktree: wt, Clon: filepath.Join(clon, ".git"), PRTarget: "main", Titulo: "secreto del cliente", PR: "https://pr/1"}); err != nil {
		t.Fatal(err)
	}
	return
}

func TestQuemarSeNiegaSinGarantias(t *testing.T) {
	ws, raiz, _, wt, st := nodoConClon(t)
	q := Quemador{Remoto: lsDe(raiz), Raiz: raiz, Docker: &cajaFalsa{estados: map[string]string{}}}
	ctx := context.Background()
	// Sin raíz no borra nada.
	if _, err := (Quemador{}).Quemar(ctx, st, "1234", true, false); err == nil || err.(*Error).Codigo != "sin_raiz" {
		t.Fatal(err)
	}
	if _, err := (Quemador{Raiz: "/"}).Quemar(ctx, st, "1234", true, false); err == nil || err.(*Error).Codigo != "raiz_invalida" {
		t.Fatal(err)
	}
	// Un worktree que no cuelga de la raíz.
	if _, err := (Quemador{Raiz: filepath.Join(ws, "otra")}).Quemar(ctx, st, "1234", true, false); err == nil {
		t.Fatal("raíz inexistente")
	}
	os.MkdirAll(filepath.Join(ws, "otra"), 0o755)
	if _, err := (Quemador{Raiz: filepath.Join(ws, "otra")}).Quemar(ctx, st, "1234", true, false); err == nil || err.(*Error).Codigo != "fuera_de_raiz" {
		t.Fatal(err)
	}
	// La rama no está en el remoto.
	p, err := q.Quemar(ctx, st, "1234", true, false)
	if err == nil || err.(*Error).Codigo != "rama_sin_publicar" || p.Aplicado {
		t.Fatal(err, p)
	}
	w, _ := st.Load("1234")
	if w.QuemaBloqueada == nil || w.QuemaBloqueada.Codigo != "rama_sin_publicar" {
		t.Fatalf("%+v", w)
	}
	// Cambios sin commitear.
	gitT(t, wt, "push", "-q", "origin", "HEAD:refs/heads/feature/1234-x")
	os.WriteFile(filepath.Join(wt, "b.txt"), []byte("sin commit"), 0o644)
	if _, err := q.Quemar(ctx, st, "1234", true, false); err == nil || err.(*Error).Codigo != "cambios_sin_publicar" {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatal("bloqueada no borra el worktree")
	}
	os.Remove(filepath.Join(wt, "b.txt"))
	// Otro WI vivo usa el mismo worktree.
	st.Save(WI{ID: "9999", Fase: Trabajando, Worktree: wt})
	if _, err := q.Quemar(ctx, st, "1234", true, false); err == nil || err.(*Error).Codigo != "worktree_compartido" {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(st.Dir, "9999.json"))
	// No cerrada.
	w, _ = st.Load("1234")
	w.Fase = Listo
	st.Save(w)
	if _, err := q.Quemar(ctx, st, "1234", true, false); err == nil || err.(*Error).Codigo != "no_cerrada" {
		t.Fatal(err)
	}
}

func TestQuemarBorraTodoYDejaLapida(t *testing.T) {
	ws, raiz, clon, wt, st := nodoConClon(t)
	gitT(t, wt, "push", "-q", "origin", "HEAD:refs/heads/feature/1234-x")
	// Restos del WI fuera del worktree, y cosas que NO son suyas.
	os.MkdirAll(filepath.Join(ws, "_capturas", "1234"), 0o755)
	os.WriteFile(filepath.Join(ws, "_capturas", "1234", "a.png"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(ws, "descripcion-1234.md"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(ws, "e2e-1234"), 0o755)
	os.WriteFile(filepath.Join(ws, "fe-1234.bundle"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(ws, "descripcion-12345.md"), []byte("otro id"), 0o644)
	os.WriteFile(filepath.Join(ws, "e2e-1234-web.log"), []byte("de 1234-web, vivo"), 0o644)
	os.MkdirAll(filepath.Join(ws, "repo-1234", ".git"), 0o755) // un clon con el id: no se toca
	os.Symlink(filepath.Join(ws, "Repo"), filepath.Join(ws, "link-1234"))
	st.Save(WI{ID: "1234-web", Fase: Trabajando, Worktree: filepath.Join(raiz, "front-web")})

	dk := &cajaFalsa{estados: map[string]string{"1234": "exited"}}
	q := Quemador{Remoto: lsDe(raiz), Raiz: raiz, Workspace: ws, Docker: dk}
	ctx := context.Background()
	p, err := q.Quemar(ctx, st, "1234", false, false)
	if err != nil || p.Aplicado {
		t.Fatal(err, p)
	}
	if p.Contenedor != "box-1234" || p.Rama != "feature/1234-x" || !strings.HasSuffix(p.Worktree, "/wt/1234") || !strings.Contains(p.Verificado, "(ls-remote)") {
		t.Fatalf("%+v", p)
	}
	var nombres []string
	raizReal, _ := filepath.EvalSymlinks(raiz)
	for _, r := range p.Restos {
		nombres = append(nombres, strings.TrimPrefix(r, filepath.Dir(raizReal)+"/"))
	}
	sort.Strings(nombres)
	if strings.Join(nombres, ",") != "_capturas/1234" {
		t.Fatalf("restos %v", nombres)
	}
	var ajenos []string
	for _, r := range p.RestosNoReconocidos {
		ajenos = append(ajenos, strings.TrimPrefix(r, filepath.Dir(raizReal)+"/"))
	}
	sort.Strings(ajenos)
	if strings.Join(ajenos, ",") != "descripcion-1234.md,e2e-1234,e2e-1234-web.log,fe-1234.bundle,link-1234,repo-1234" {
		t.Fatalf("no reconocidos %v", ajenos)
	}
	if _, err := os.Stat(wt); err != nil || len(dk.quitadas) != 0 {
		t.Fatal("el ensayo no borra")
	}
	// Con aplicar.
	p, err = q.Quemar(ctx, st, "1234", true, false)
	if err != nil || !p.Aplicado || len(p.Errores) > 0 {
		t.Fatalf("%v %+v", err, p)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatal("el worktree sigue")
	}
	if _, err := os.Stat(filepath.Join(ws, "_capturas", "1234")); !os.IsNotExist(err) {
		t.Fatal("quedó _capturas/1234")
	}
	// Lo que tiene el número pero boxd no reconoce sobrevive: solo se listó.
	for _, n := range []string{"descripcion-1234.md", "e2e-1234", "fe-1234.bundle", "descripcion-12345.md", "e2e-1234-web.log", "repo-1234", "Repo", "link-1234", "_capturas"} {
		if _, err := os.Lstat(filepath.Join(ws, n)); err != nil {
			t.Fatalf("borró %s, que no era de la caja", n)
		}
	}
	if out := gitT(t, clon, "branch", "--list", "feature/1234-x"); out != "" {
		t.Fatalf("la rama local sigue: %q", out)
	}
	if out := gitT(t, clon, "worktree", "list"); strings.Contains(out, "1234") {
		t.Fatalf("git sigue viendo el worktree: %s", out)
	}
	if len(dk.quitadas) != 1 || dk.quitadas[0] != "1234" {
		t.Fatal(dk.quitadas)
	}
	// La lápida: sin contenido de la caja.
	b, _ := os.ReadFile(filepath.Join(st.Dir, "1234.json"))
	if strings.Contains(string(b), "secreto del cliente") || strings.Contains(string(b), wt) {
		t.Fatalf("la lápida tiene contenido:\n%s", b)
	}
	w, _ := st.Load("1234")
	if !w.Quemada || w.QuemadaTS == "" || w.PR != "https://pr/1" || w.Fase != Cerrado {
		t.Fatalf("%+v", w)
	}
	if _, err := q.Quemar(ctx, st, "1234", true, false); err == nil || err.(*Error).Codigo != "ya_quemada" {
		t.Fatal(err)
	}
}

func TestQuemarConElHeadQueConfirmoElTracker(t *testing.T) {
	_, raiz, _, wt, st := nodoConClon(t)
	// Sin push pero con el commit que el tracker vio mergeado (publicado desde otra máquina).
	w, _ := st.Load("1234")
	w.HeadMergeado = gitT(t, wt, "rev-parse", "HEAD")
	st.Save(w)
	p, err := Quemador{Remoto: lsDe(raiz), Raiz: raiz, Docker: &cajaFalsa{estados: map[string]string{}}}.Quemar(context.Background(), st, "1234", false, false)
	if err != nil || !strings.Contains(p.Verificado, "PR mergeado") {
		t.Fatal(err, p)
	}
}

func TestRaizDeBoxEnv(t *testing.T) {
	p := filepath.Join(t.TempDir(), "box.env")
	os.WriteFile(p, []byte("NODO=nodo-a\nWORKSPACE=/home/agent/workspace\n"), 0o644)
	if r := RaizDeBoxEnv(p); r != "/home/agent/workspace/wt" {
		t.Fatal(r)
	}
	os.WriteFile(p, []byte("WORKSPACE=\n"), 0o644)
	if r := RaizDeBoxEnv(p); r != "" {
		t.Fatal(r)
	}
	os.WriteFile(p, []byte("WORKSPACE=/\n"), 0o644)
	if r := RaizDeBoxEnv(p); r != "" {
		t.Fatal(r)
	}
}

func TestQuemarSinWorktreeBorraLaRamaSoloSiEstaPublicada(t *testing.T) {
	ws, raiz, clon, wt, st := nodoConClon(t)
	head := gitT(t, wt, "rev-parse", "HEAD")
	gitT(t, clon, "worktree", "remove", "--force", wt)
	w, _ := st.Load("1234")
	w.Rama, w.Tracker.Repo = "feature/1234-x", "Repo"
	st.Save(w)
	q := Quemador{Remoto: lsDe(raiz), Raiz: raiz, Docker: &cajaFalsa{estados: map[string]string{}}}
	// La rama local tiene un commit que no está en el remoto: no se quema.
	if _, err := q.Quemar(context.Background(), st, "1234", true, false); err == nil || err.(*Error).Codigo != "rama_sin_publicar" {
		t.Fatal(err)
	}
	// El tracker confirmó ese commit (cerrar lo anota): se borra la rama y queda la lápida.
	w, _ = st.Load("1234")
	w.HeadMergeado = head
	st.Save(w)
	p, err := q.Quemar(context.Background(), st, "1234", true, false)
	if err != nil || !p.Aplicado || p.Rama != "feature/1234-x" {
		t.Fatal(err, p)
	}
	if out := gitT(t, clon, "branch", "--list", "feature/1234-x"); out != "" {
		t.Fatalf("la rama sigue: %q", out)
	}
	_ = ws
}

func TestQuemarNoBorraRestosNoReconocidosNiSinWorkspace(t *testing.T) {
	ws, raiz, _, wt, st := nodoConClon(t)
	gitT(t, wt, "push", "-q", "origin", "HEAD:refs/heads/feature/1234-x")
	ajeno := filepath.Join(ws, "informe-cliente-1234.pdf")
	os.WriteFile(ajeno, []byte("de otra persona"), 0o644)
	os.MkdirAll(filepath.Join(ws, "_capturas", "1234"), 0o755)
	ctx := context.Background()
	// Sin Workspace (raiz-worktrees a mano): nada fuera del worktree, ni siquiera listado.
	p, err := Quemador{Remoto: lsDe(raiz), Raiz: raiz, Docker: &cajaFalsa{estados: map[string]string{}}}.Quemar(ctx, st, "1234", false, false)
	if err != nil || len(p.Restos) != 0 || len(p.RestosNoReconocidos) != 0 {
		t.Fatal(err, p.Restos, p.RestosNoReconocidos)
	}
	// Con Workspace: el archivo ajeno con el número se lista y sobrevive a la quema.
	p, err = Quemador{Remoto: lsDe(raiz), Raiz: raiz, Workspace: ws, Docker: &cajaFalsa{estados: map[string]string{}}}.Quemar(ctx, st, "1234", true, false)
	if err != nil || !p.Aplicado || len(p.Restos) != 1 || len(p.RestosNoReconocidos) != 1 || !strings.HasSuffix(p.RestosNoReconocidos[0], "informe-cliente-1234.pdf") {
		t.Fatal(err, p)
	}
	if b, err := os.ReadFile(ajeno); err != nil || string(b) != "de otra persona" {
		t.Fatal("quemar borró un archivo que no reconoce")
	}
}

func TestQuemarUnaCajaDeClonPropioBorraElClonYElRepoDeBoxd(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sin git")
	}
	ws, _ := filepath.EvalSymlinks(t.TempDir())
	raiz := filepath.Join(ws, "wt")
	os.MkdirAll(raiz, 0o755)
	remoto := filepath.Join(ws, "remoto.git")
	gitT(t, ws, "init", "-q", "--bare", "-b", "main", remoto)
	wt := filepath.Join(raiz, "77")
	gitT(t, ws, "clone", "-q", remoto, wt)
	gitT(t, wt, "config", "user.email", "a@b")
	gitT(t, wt, "config", "user.name", "a")
	gitT(t, wt, "checkout", "-q", "-b", "trabajo")
	os.WriteFile(filepath.Join(wt, "a.txt"), []byte("x"), 0o644)
	gitT(t, wt, "add", "a.txt")
	gitT(t, wt, "commit", "-q", "-m", "trabajo")
	head := gitT(t, wt, "rev-parse", "HEAD")
	st := Store{Dir: filepath.Join(ws, "estado")}
	w := WI{ID: "77", Fase: Cerrado, Modelo: ModeloClon, Worktree: wt, PRTarget: "main", Rama: "feature/77", Remoto: urlRemotoPrueba,
		Tracker: Tracker{Provider: "azure", Repo: "repo-demo", OrgURL: "https://dev.azure.com/acme", Project: "Demo"}}
	remotoLocal(t, urlRemotoPrueba, remoto)
	if err := st.Save(w); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := (Entrega{Store: st}).Importar(ctx, w); err != nil {
		t.Fatal(err)
	}
	// El push salió del repo de boxd a feature/77: el clon de la caja no tiene esa rama remota.
	gitT(t, st.Repo("77"), "push", "-q", remoto, head+":refs/heads/feature/77")
	q := Quemador{Raiz: raiz, Docker: &cajaFalsa{estados: map[string]string{}}, Remoto: LsRemote("", "", nil)}
	p, err := q.Quemar(ctx, st, "77", true, false)
	if err != nil || !p.Aplicado || len(p.Errores) != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	if !strings.Contains(p.Verificado, "origin/feature/77") {
		t.Fatalf("verificado: %q", p.Verificado)
	}
	for _, r := range []string{wt, st.Repo("77")} {
		if _, err := os.Stat(r); err == nil {
			t.Fatalf("quedó %s", r)
		}
	}
	if l, _ := st.Load("77"); !l.Quemada || l.Modelo != ModeloClon {
		t.Fatalf("%+v", l)
	}
}
