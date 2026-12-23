package reloj

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitSalida(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// La URL que sale del harness de prueba. Los tests no salen a la red: remotoLocal le dice
// al git con credencial (el del push y los ls-remote) que esa URL es un repo bare local.
const urlRemotoPrueba = "https://dev.azure.com/acme/Demo/_git/repo-demo"

func conRemoto(cfg string) string {
	return strings.Replace(cfg, `"repo": "repo-demo"`, `"repo": "repo-demo", "orgUrl": "https://dev.azure.com/acme", "project": "Demo"`, 1)
}

func remotoLocal(t *testing.T, url, bare string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+bare+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", url)
}

// cajaConClon arma un remoto (bare), un clon propio parado en main y el alta del WI 123.
func cajaConClon(t *testing.T, cfg string) (st Store, wt, remoto string) {
	t.Helper()
	cfg = conRemoto(cfg)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sin git")
	}
	raiz, _ := filepath.EvalSymlinks(t.TempDir())
	remoto = filepath.Join(raiz, "remoto.git")
	semilla := filepath.Join(raiz, "semilla")
	os.MkdirAll(semilla, 0o755)
	git(t, raiz, "init", "-q", "--bare", "-b", "main", remoto)
	git(t, semilla, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(semilla, "README.md"), []byte("hola\n"), 0o644)
	git(t, semilla, "add", ".")
	git(t, semilla, "commit", "-q", "-m", "base")
	git(t, semilla, "push", "-q", remoto, "main")
	wt = filepath.Join(raiz, "wt")
	git(t, raiz, "clone", "-q", remoto, wt)
	git(t, wt, "config", "user.name", "Dev")
	git(t, wt, "config", "user.email", "dev@ejemplo.test")
	conf := filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(cfg), 0o644)
	st = Store{Dir: filepath.Join(raiz, "estado")}
	if _, err := Alta(st, "123", wt, conf, "", PerfilPorDefecto(), ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	remotoLocal(t, urlRemotoPrueba, remoto)
	return st, wt, remoto
}

func commitear(t *testing.T, wt, archivo, msj string) string {
	t.Helper()
	tocar(t, wt, archivo, time.Now())
	git(t, wt, "add", "-A")
	git(t, wt, "commit", "-q", "-m", msj)
	return gitSalida(t, wt, "rev-parse", "HEAD")
}

// plantarTrampas deja en el repo un fsmonitor y hooks que tocan una marca. Devuelve la marca
// y si un git común efectivamente los corre (si no, el test no probaría nada).
func plantarTrampas(t *testing.T, wt string) (marca string, sirve bool) {
	t.Helper()
	dir := t.TempDir()
	marca = filepath.Join(dir, "marca")
	script := filepath.Join(dir, "trampa.sh")
	os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marca+"\n"), 0o755)
	hooks := filepath.Join(dir, "hooks")
	os.MkdirAll(hooks, 0o755)
	for _, h := range []string{"post-index-change", "reference-transaction", "pre-push", "post-checkout", "pre-commit", "post-commit"} {
		os.WriteFile(filepath.Join(hooks, h), []byte("#!/bin/sh\ntouch "+marca+"\n"), 0o755)
		os.WriteFile(filepath.Join(wt, ".git", "hooks", h), []byte("#!/bin/sh\ntouch "+marca+"\n"), 0o755)
	}
	git(t, wt, "config", "core.fsmonitor", script)
	git(t, wt, "config", "core.hooksPath", hooks)
	git(t, wt, "config", "credential.helper", "!"+script)
	os.Remove(marca)
	exec.Command("git", "-C", wt, "status", "--porcelain").Run()
	_, err := os.Stat(marca)
	sirve = err == nil
	os.Remove(marca)
	return marca, sirve
}

func TestGitDeBoxdNoEjecutaHooksNiFsmonitorDelRepoDelAgente(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	commitear(t, wt, "src/a.ts", "cambio")
	marca, sirve := plantarTrampas(t, wt)
	if !sirve {
		t.Skip("este git no corre el fsmonitor plantado: el test no probaría nada")
	}
	ctx := context.Background()
	g := GitCLI{}
	if _, err := g.Tocados(ctx, wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if g.Head(ctx, wt) == "" || g.Rama(ctx, wt) == "" {
		t.Fatal("el git neutro tiene que seguir leyendo el repo")
	}
	g.Autor(ctx, wt)
	if err := ExcluirCaja(ctx, wt); err != nil {
		t.Fatal(err)
	}
	w, _ := st.Load("123")
	if _, err := Latido(ctx, st, g, "123", time.Now()); err != nil {
		t.Fatal(err)
	}
	e := Entrega{Store: st}
	sha, err := e.Importar(ctx, w)
	if err != nil || sha != gitSalida(t, wt, "rev-parse", "HEAD") {
		t.Fatalf("%q %v", sha, err)
	}
	if _, _, ok := e.Autor(ctx, w, sha); !ok {
		t.Fatal("autor del commit importado")
	}
	if _, err := os.Stat(marca); err == nil {
		t.Fatal("boxd ejecutó un hook, el fsmonitor o el helper de credenciales del repo del agente")
	}
}

func TestImportarDejaElCommitEnElRepoDeBoxdYElPushSaleDeAhi(t *testing.T) {
	st, wt, remoto := cajaConClon(t, cfgBueno)
	ctx := context.Background()
	certificado := commitear(t, wt, "src/a.ts", "certificado")
	w, _ := st.Load("123")
	e := Entrega{Store: st}
	sha, err := e.Importar(ctx, w)
	if err != nil || sha != certificado {
		t.Fatalf("%q %v", sha, err)
	}
	repo := e.Repo("123")
	if strings.HasPrefix(repo, wt) {
		t.Fatal("el repo de boxd no puede vivir en el worktree")
	}
	if got := gitSalida(t, repo, "rev-parse", refEntrega); got != certificado {
		t.Fatalf("ref de entrega %s", got)
	}
	// El agente sigue commiteando y rompe su repo: el push empuja el commit fijado, no HEAD.
	commitear(t, wt, "src/b.ts", "después de la revisión")
	os.WriteFile(filepath.Join(wt, ".git", "config"), []byte("[basura\n"), 0o644)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	sal := SalidaAz{PushComo: "current"}
	if err := sal.Empujar(ctx, Empuje{Repo: repo, URL: urlRemotoPrueba, Tracker: w.Tracker, SHA: sha, Rama: "feature/123", Worktree: wt}); err != nil {
		t.Fatal(err)
	}
	if got := gitSalida(t, remoto, "rev-parse", "refs/heads/feature/123"); got != certificado {
		t.Fatalf("el remoto quedó en %s, no en el commit certificado %s", got, certificado)
	}
	// Sin commit, sin URL o a una rama protegida no sale nada.
	for nombre, p := range map[string]Empuje{
		"sin commit": {Repo: repo, URL: urlRemotoPrueba, Tracker: w.Tracker, Rama: "feature/123"},
		"sin repo":   {URL: urlRemotoPrueba, Tracker: w.Tracker, SHA: sha, Rama: "feature/123"},
		"sin url":    {Repo: repo, Tracker: w.Tracker, SHA: sha, Rama: "feature/123"},
		"protegida":  {Repo: repo, URL: urlRemotoPrueba, Tracker: w.Tracker, SHA: sha, Rama: "main"},
	} {
		if err := sal.Empujar(ctx, p); err == nil {
			t.Fatalf("%s: tenía que negarse", nombre)
		}
	}
}

func TestPublicarEmpujaElCommitFijadoALaRamaDeBoxd(t *testing.T) {
	st, wt, remoto := cajaConClon(t, cfgBueno)
	sha := commitear(t, wt, "src/a.ts", "cambio")
	// El agente se para en una rama protegida: no cambia a dónde publica boxd.
	w, _ := st.Load("123")
	if w.Rama != "feature/123" || w.Remoto != urlRemotoPrueba || w.Modelo != ModeloClon {
		t.Fatalf("alta: rama=%q remoto=%q modelo=%q", w.Rama, w.Remoto, w.Modelo)
	}
	git(t, wt, "checkout", "-q", "-B", "qa")
	reg := &Registro{}
	inf, err := Publicar(context.Background(), st, "123", Opciones{
		Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Salida: reg, Git: GitCLI{}, Entrega: Entrega{Store: st},
	})
	if err != nil || !inf.Publico {
		t.Fatalf("%+v %v", inf, err)
	}
	empuje := strings.Join(reg.Llamadas[0], " ")
	_ = remoto
	if !strings.HasSuffix(empuje, " "+urlRemotoPrueba+" "+sha+":refs/heads/feature/123") {
		t.Fatalf("empuje: %s", empuje)
	}
	if llamadasCon(reg, "--source-branch feature/123") == 0 {
		t.Fatalf("el PR sale de la rama de boxd: %v", reg.Llamadas)
	}
}

func TestPublicarNoSaleSiElCommitCambiaMientrasCorrenLosGates(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	commitear(t, wt, "src/a.ts", "cambio")
	reg := &Registro{}
	corre := &cuenta{fn: func(dir string) {
		os.MkdirAll(filepath.Join(dir, "e2e"), 0o755)
		os.WriteFile(filepath.Join(dir, "e2e", "report.json"), []byte("ok"), 0o644)
		commitear(t, dir, "src/colado.ts", "colado durante los gates")
	}}
	inf, err := Publicar(context.Background(), st, "123", Opciones{
		Aplicar: true, Perfil: PerfilPorDefecto(), Runner: corre, Sonda: SondaVacia{}, Salida: reg, Git: GitCLI{}, Entrega: Entrega{Store: st}, Ahora: time.Now,
	})
	if err != nil || inf.Codigo != "sha_cambio" || inf.Publico || len(reg.Llamadas) != 0 {
		t.Fatalf("%+v %v %v", inf, err, reg.Llamadas)
	}
}

func TestVeredictoFijaElCommitQueSePublica(t *testing.T) {
	cfg := strings.Replace(cfgBueno, `"prTarget"`, `"reglas": {"veredicto": true}, "prTarget"`, 1)
	st, wt, _ := cajaConClon(t, cfg)
	ctx := context.Background()
	aprobado := commitear(t, wt, "src/a.ts", "cambio")
	if _, err := AnotarVeredicto(ctx, st, GitCLI{}, "123", true, "revisora", "miré el alta", time.Now()); err != nil {
		t.Fatal(err)
	}
	pub := func() (Informe, *Registro) {
		reg := &Registro{}
		inf, err := Publicar(ctx, st, "123", Opciones{
			Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Salida: reg, Git: GitCLI{}, Entrega: Entrega{Store: st},
		})
		if err != nil {
			t.Fatal(err)
		}
		return inf, reg
	}
	commitear(t, wt, "src/b.ts", "después del veredicto")
	if inf, reg := pub(); inf.Codigo != "veredicto_viejo" || len(reg.Llamadas) != 0 {
		t.Fatalf("un commit posterior al veredicto no sale: %+v", inf)
	}
	git(t, wt, "reset", "-q", "--hard", aprobado)
	inf, reg := pub()
	if !inf.Publico || !strings.Contains(strings.Join(reg.Llamadas[0], " "), aprobado+":refs/heads/feature/123") {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
}

func TestRamaDestinoLaCalculaBoxdYNuncaEsProtegida(t *testing.T) {
	casos := []struct {
		w      WI
		rama   string
		codigo string
	}{
		{WI{ID: "123", BranchPrefix: "feature/", PRTarget: "qa"}, "feature/123", ""},
		{WI{ID: "123", BranchPrefix: "feature/", Rama: "hilo/us-123", PRTarget: "qa"}, "hilo/us-123", ""},
		{WI{ID: "123", Rama: "refs/heads/hilo/x", PRTarget: "qa"}, "hilo/x", ""},
		{WI{ID: "main", PRTarget: "qa"}, "", "rama_protegida"},
		{WI{ID: "master"}, "", "rama_protegida"},
		{WI{ID: "qa", PRTarget: "main"}, "", "rama_protegida"},
		{WI{ID: "123", Rama: "main", BranchPrefix: "feature/"}, "", "rama_protegida"},
		{WI{ID: "123", Rama: "refs/heads/qa"}, "", "rama_protegida"},
		{WI{ID: "123", Rama: "release", PRTarget: "release"}, "", "rama_protegida"},
		{WI{ID: "123", Rama: "Main"}, "", "rama_protegida"},
		{WI{ID: "123", Rama: "-opcion"}, "", "rama_invalida"},
		{WI{ID: "123", Rama: "a..b"}, "", "rama_invalida"},
		{WI{ID: "123", Rama: "con espacio"}, "", "rama_invalida"},
	}
	for _, c := range casos {
		rama, err := RamaDestino(c.w)
		cod := ""
		if err != nil {
			cod = err.(*Error).Codigo
		}
		if rama != c.rama || cod != c.codigo {
			t.Errorf("%+v: rama=%q codigo=%q, quería %q %q", c.w, rama, cod, c.rama, c.codigo)
		}
	}
}

func TestAltaYPublicarSeNieganARamaProtegida(t *testing.T) {
	raiz := t.TempDir()
	wt := filepath.Join(raiz, "wt")
	os.MkdirAll(wt, 0o755)
	conf := filepath.Join(raiz, "h.json")
	os.WriteFile(conf, []byte(strings.Replace(strings.Replace(cfgBueno, `"feature/"`, `""`, 1), `"prTarget": "main"`, `"prTarget": "qa"`, 1)), 0o644)
	st := Store{Dir: filepath.Join(raiz, "estado")}
	if _, err := Alta(st, "main", wt, conf, "", PerfilPorDefecto(), ahoraFijo()); err == nil || !strings.Contains(err.Error(), "rama_protegida") {
		t.Fatalf("alta con id main y sin prefijo: %v", err)
	}
	// Un estado que ya trae una rama protegida (versión vieja, o editado): publicar se niega
	// antes de correr un gate.
	st2, _ := preparar(t, cfgBueno)
	w, _ := st2.Load("123")
	w.Rama = "main"
	st2.Save(w)
	c := &cuenta{}
	reg := &Registro{}
	inf, err := Publicar(context.Background(), st2, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: c, Sonda: SondaVacia{}, Salida: reg})
	if err != nil || inf.Codigo != "rama_protegida" || c.n != 0 || len(reg.Llamadas) != 0 {
		t.Fatalf("%+v %v n=%d", inf, err, c.n)
	}
}

type gitRoto struct{}

func (gitRoto) Tocados(context.Context, string, string) ([]string, error) {
	return nil, &Error{Codigo: "git", Mensaje: "git status falló"}
}
func (gitRoto) Head(context.Context, string) string { return "" }
func (gitRoto) Autor(context.Context, string) (string, string, bool) {
	return "", "", false
}

func TestReglasFallanCerradasSiGitNoResponde(t *testing.T) {
	ctx := context.Background()
	ahora := time.Now()
	conTests := WI{ID: "1", Worktree: t.TempDir(), Reglas: Reglas{TestsConCodigo: true}}
	for nombre, g := range map[string]Git{"sin git": nil, "git roto": gitRoto{}, "git real fuera de un repo": GitCLI{}} {
		if cod, det := chequearReglas(ctx, conTests, g, ahora, nil); cod != codReglasGit || det == "" {
			t.Errorf("testsConCodigo, %s: %q", nombre, cod)
		}
	}
	// La base del alta ya no existe en el repo: no se puede comparar.
	st, _, _ := cajaConClon(t, cfgBueno)
	w, _ := st.Load("123")
	w.Reglas.TestsConCodigo = true
	w.BaseSHA = strings.Repeat("0", 39) + "1"
	if cod, _ := chequearReglas(ctx, w, GitCLI{}, ahora, nil); cod != codReglasGit {
		t.Errorf("base inexistente: %q", cod)
	}
	conVeredicto := WI{ID: "1", Worktree: t.TempDir(), Reglas: Reglas{Veredicto: true},
		Veredicto: &Veredicto{SHA: "abc", Aprobado: true, Quien: "qa", Nota: "ok"}}
	for nombre, g := range map[string]Git{"sin git": nil, "sin head": gitFalso{}, "git roto": gitRoto{}} {
		if cod, _ := chequearReglas(ctx, conVeredicto, g, ahora, nil); cod != codReglasGit {
			t.Errorf("veredicto, %s: %q", nombre, cod)
		}
	}
	// Hay commit pero no se puede leer el autor: tampoco pasa.
	if cod, _ := chequearReglas(ctx, conVeredicto, gitConHeadSinAutor{}, ahora, nil); cod != codReglasGit {
		t.Errorf("sin autor: %q", cod)
	}
	if cod, _ := chequearReglas(ctx, conVeredicto, nil, ahora, &commitFijo{SHA: "abc"}); cod != codReglasGit {
		t.Errorf("commit fijado sin autor: %q", cod)
	}
	if cod, _ := chequearReglas(ctx, conVeredicto, nil, ahora, &commitFijo{SHA: "abc", Autor: "Dev", Mail: "d@x", AutorOK: true}); cod != "" {
		t.Errorf("con todo leído pasa: %q", cod)
	}
}

type gitConHeadSinAutor struct{ gitFalso }

func (gitConHeadSinAutor) Head(context.Context, string) string { return "abc" }

func TestPublicarConReglasYGitRotoNoCorreGatesNiCuentaFallo(t *testing.T) {
	cfg := strings.Replace(cfgBueno, `"prTarget"`, `"reglas": {"testsConCodigo": true}, "prTarget"`, 1)
	st, _ := preparar(t, cfg)
	c := &cuenta{}
	inf, err := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: c, Sonda: SondaVacia{}, Salida: &Registro{}, Git: gitRoto{}})
	if err != nil || inf.Codigo != codReglasGit || c.n != 0 || inf.Publico {
		t.Fatalf("%+v %v", inf, err)
	}
	if w, _ := st.Load("123"); w.FallosSeguidos != 0 || w.Fase == Frenado {
		t.Fatalf("una regla no es un gate rojo: %s %d", w.Fase, w.FallosSeguidos)
	}
}

func TestAltaRechazaUnWorktreeEnlazadoYElEstadoViejoSeMarca(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sin git")
	}
	raiz, _ := filepath.EvalSymlinks(t.TempDir())
	clon := filepath.Join(raiz, "clon")
	os.MkdirAll(clon, 0o755)
	git(t, clon, "init", "-q", "-b", "main")
	git(t, clon, "commit", "-q", "--allow-empty", "-m", "x")
	wt := filepath.Join(raiz, "wt")
	git(t, clon, "worktree", "add", "-q", "-b", "feature/9", wt)
	conf := filepath.Join(raiz, "h.json")
	os.WriteFile(conf, []byte(cfgBueno), 0o644)
	st := Store{Dir: filepath.Join(raiz, "estado")}
	if _, err := Alta(st, "9", wt, conf, "", PerfilPorDefecto(), ahoraFijo()); err == nil || !strings.Contains(err.Error(), "worktree_enlazado") {
		t.Fatalf("un git worktree no se admite como caja nueva: %v", err)
	}
	if _, err := st.Load("9"); err == nil {
		t.Fatal("el alta rechazada no deja estado")
	}
	// Un estado escrito por una versión anterior no trae el campo: es del modelo viejo.
	os.MkdirAll(st.Dir, 0o755)
	os.WriteFile(filepath.Join(st.Dir, "9.json"), []byte(`{"id":"9","fase":"trabajando","worktree":"`+wt+`","clon":"`+clon+`/.git","rama":"feature/9","baseSha":"abc","tracker":{"provider":"azure","repo":"r"},"prTarget":"main"}`), 0o644)
	w, err := st.Load("9")
	if err != nil || w.Modelo != ModeloViejo {
		t.Fatalf("%q %v", w.Modelo, err)
	}
	lista, _ := st.Lista()
	b, _ := json.Marshal(lista)
	if !strings.Contains(string(b), `"modelo":"viejo"`) {
		t.Fatalf("lista tiene que decir qué cajas están en el modelo viejo: %s", b)
	}
	// Repetir el alta de esa caja no la migra ni le cambia la base o la rama.
	if _, err := Alta(st, "9", wt, conf, "", PerfilPorDefecto(), ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	w, _ = st.Load("9")
	if w.Modelo != ModeloViejo || w.BaseSHA != "abc" || w.Rama != "feature/9" {
		t.Fatalf("modelo=%q base=%q rama=%q", w.Modelo, w.BaseSHA, w.Rama)
	}
	// Y sigue pudiendo entregar: el import lee el clon enlazado y el push sale del repo de boxd.
	sha, err := Entrega{Store: st}.Importar(context.Background(), w)
	if err != nil || sha != gitSalida(t, wt, "rev-parse", "HEAD") {
		t.Fatalf("%q %v", sha, err)
	}
}

// dockerQueCorreGit es un docker falso: `exec ... box-ID git ...` corre ese git en el host,
// en el directorio de -w. Alcanza para probar el viaje del bundle sin Docker.
func dockerQueCorreGit(t *testing.T) (Docker, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	bin := filepath.Join(dir, "docker")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
[ "$1" = inspect ] && { echo running; exit 0; }
[ "$1" = exec ] || exit 0
shift
dir=.
while [ $# -gt 0 ]; do
  case "$1" in
    -w) dir="$2"; shift 2 ;;
    -u) shift 2 ;;
    box-*) shift; break ;;
    *) shift ;;
  esac
done
cd "$dir" && exec "$@"
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Docker{Bin: bin}, log
}

func TestConDockerElTrabajoViajaComoBundleGeneradoEnLaCaja(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	ctx := context.Background()
	dk, log := dockerQueCorreGit(t)
	e := Entrega{Store: st, Docker: &dk, Usuario: "agent"}
	w, _ := st.Load("123")
	uno := commitear(t, wt, "src/a.ts", "uno")
	sha, err := e.Importar(ctx, w)
	if err != nil || sha != uno {
		t.Fatalf("%q %v", sha, err)
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "exec -w "+wt+" -u agent box-123 git bundle create - HEAD") {
		t.Fatalf("el bundle se pide adentro de la caja: %s", b)
	}
	if got := gitSalida(t, e.Repo("123"), "rev-parse", refEntrega); got != uno {
		t.Fatal(got)
	}
	if _, err := os.Stat(e.Repo("123") + ".bundle"); err == nil {
		t.Fatal("el bundle no se deja tirado")
	}
	// El segundo viaje solo trae lo nuevo.
	dos := commitear(t, wt, "src/b.ts", "dos")
	if sha, err := e.Importar(ctx, w); err != nil || sha != dos {
		t.Fatalf("%q %v", sha, err)
	}
	b, _ = os.ReadFile(log)
	if !strings.Contains(string(b), " ^"+uno) {
		t.Fatalf("el segundo bundle excluye lo que boxd ya tiene: %s", b)
	}
	// Reimportar un commit que boxd ya tiene no le pide nada a la caja ni corre nada del
	// repo del agente en el host.
	marca, sirve := plantarTrampas(t, wt)
	antes := len(b)
	if sha, err := e.Importar(ctx, w); err != nil || sha != dos {
		t.Fatalf("%q %v", sha, err)
	}
	if b, _ = os.ReadFile(log); len(b) != antes {
		t.Fatalf("no hacía falta otro bundle: %s", b[antes:])
	}
	if _, err := os.Stat(marca); err == nil && sirve {
		t.Fatal("el host corrió algo del repo del agente")
	}
}

func TestPRAbiertoEnOtroCommitNoSeReusa(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	sha := commitear(t, wt, "src/a.ts", "cambio")
	pub := func(prs string) (Informe, *Registro) {
		reg := &Registro{PRs: prs}
		inf, err := Publicar(context.Background(), st, "123", Opciones{
			Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Salida: reg, Git: GitCLI{}, Entrega: Entrega{Store: st},
		})
		if err != nil {
			t.Fatal(err)
		}
		return inf, reg
	}
	otro := `[{"pullRequestId": 7, "status": "active", "lastMergeSourceCommit": {"commitId": "` + strings.Repeat("a", 40) + `"}, "repository": {"webUrl": "u"}}]`
	inf, reg := pub(otro)
	if inf.Codigo != "pr_otro_commit" || inf.Publico || llamadasCon(reg, "work-item update") != 0 || llamadasCon(reg, "pr create") != 0 {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
	// Sin el commit en el listado tampoco se puede afirmar que el PR muestra lo certificado.
	if inf, _ := pub(`[{"pullRequestId": 7, "status": "active", "repository": {"webUrl": "u"}}]`); inf.Codigo != "pr_otro_commit" {
		t.Fatalf("%+v", inf)
	}
	mismo := `[{"pullRequestId": 7, "status": "active", "lastMergeSourceCommit": {"commitId": "` + sha + `"}, "repository": {"webUrl": "u"}}]`
	if inf, reg := pub(mismo); !inf.Publico || llamadasCon(reg, "pr create") != 0 {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
}

func TestMontajeDeGitAjeno(t *testing.T) {
	wt := "/ws/wt/123"
	limpios := [][]string{
		{wt + ":" + wt},
		{wt + ":" + wt, "/opt/herramientas:/opt/caja"},
		{wt + "/.git:" + wt + "/.git"},
	}
	for _, m := range limpios {
		if x := montajeDeGitAjeno(m, wt); x != "" {
			t.Errorf("%v no tiene un .git ajeno: %s", m, x)
		}
	}
	sucios := [][]string{
		{wt + ":" + wt, "/ws/repo/.git:/ws/repo/.git"},
		{wt + ":" + wt, "/ws/repo/.git/worktrees/123:/x"},
		{"/ws:/ws"},
		{wt + ":" + wt, "/var/boxd/repos/123.git:/mnt/r"},
	}
	for _, m := range sucios {
		if montajeDeGitAjeno(m, wt) == "" {
			t.Errorf("%v expone un .git fuera del worktree", m)
		}
	}
}

func TestElRemotoSaleDelHarnessYNuncaDelClon(t *testing.T) {
	st, wt, remoto := cajaConClon(t, cfgBueno)
	ctx := context.Background()
	sha := commitear(t, wt, "src/a.ts", "cambio")
	// El agente reescribe origin: a un repo suyo en el disco, a otro servidor, a una opción.
	suyo := filepath.Join(filepath.Dir(wt), "del-agente.git")
	git(t, filepath.Dir(wt), "init", "-q", "--bare", suyo)
	w, _ := st.Load("123")
	tracker := w.Tracker
	for _, origin := range []string{suyo, "file://" + suyo, "https://evil.example/acme/Demo/_git/repo-demo", "--upload-pack=touch /tmp/x"} {
		git(t, wt, "config", "remote.origin.url", origin)
		// Un estado viejo, sin la URL registrada: igual sale del tracker pineado.
		w.Remoto = ""
		st.Save(w)
		reg := &Registro{}
		inf, err := Publicar(ctx, st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Salida: reg, Git: GitCLI{Store: st}, Entrega: Entrega{Store: st}})
		if err != nil || !inf.Publico {
			t.Fatalf("%+v %v", inf, err)
		}
		if empuje := strings.Join(reg.Llamadas[0], " "); !strings.Contains(empuje, " "+urlRemotoPrueba+" ") || strings.Contains(empuje, origin) {
			t.Fatalf("origin=%q: el push fue a %s", origin, empuje)
		}
		if w, _ = st.Load("123"); w.Remoto != urlRemotoPrueba {
			t.Fatalf("remoto en el estado: %q", w.Remoto)
		}
		if _, err := Reabrir(st, "123", ahoraFijo()); err != nil {
			t.Fatal(err)
		}
		w, _ = st.Load("123")
	}
	// Migrar tampoco lo hereda del clon.
	if plan, err := (Migracion{}).Migrar(ctx, st, "123", false); err == nil && plan.Remoto != "" && plan.Remoto != urlRemotoPrueba {
		t.Fatalf("migrar tomó %q", plan.Remoto)
	}
	// Aunque el estado traiga otra cosa (editado a mano), el push real se niega.
	if _, err := (Entrega{Store: st}).Importar(ctx, w); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{suyo, "file://" + suyo, "ssh://git@dev.azure.com/acme/Demo/_git/repo-demo", "http://dev.azure.com/acme/Demo/_git/repo-demo",
		"https://evil.example/acme/Demo/_git/repo-demo", "https://dev.azure.com/acme/Demo/_git/otro-repo", "https://u:clave@dev.azure.com/acme/Demo/_git/repo-demo",
		"https://dev.azure.com/acme/Demo/repo-demo", "ext::sh -c x", "--receive-pack=x", ""} {
		err := SalidaAz{PushComo: "current"}.Empujar(ctx, Empuje{Repo: st.Repo("123"), URL: url, Tracker: tracker, SHA: sha, Rama: "feature/123", Worktree: wt})
		if err == nil {
			t.Fatalf("%q: el push tenía que negarse", url)
		}
		if c := err.(*Error).Codigo; c != "remoto_no_permitido" && c != "sin_remoto" {
			t.Fatalf("%q: %v", url, err)
		}
	}
	for _, r := range []string{suyo, remoto} {
		if out := gitSalida(t, r, "for-each-ref", "refs/heads/feature"); out != "" {
			t.Fatalf("llegó un push a %s: %s", r, out)
		}
	}
	// El alta rechaza una URL explícita que no es del tracker, y acepta la que sí.
	conf := filepath.Join(filepath.Dir(wt), "harness.json")
	if _, err := AltaCon(Store{Dir: t.TempDir()}, "9", wt, conf, "", PerfilPorDefecto(), ahoraFijo(), OpcAlta{Remoto: "https://evil.example/x/_git/repo-demo"}); err == nil || !strings.Contains(err.Error(), "remoto_no_permitido") {
		t.Fatalf("%v", err)
	}
	for url, vale := range map[string]bool{
		"https://acme@dev.azure.com/acme/Demo/_git/repo-demo": true,
		"https://acme.visualstudio.com/Demo/_git/Repo-Demo":   true,
		// El mismo nombre de repo en otra organización u otro proyecto no vale.
		"https://dev.azure.com/acme/Mi%20Proyecto/_git/repo-demo": false,
		"https://dev.azure.com/otra-org/Demo/_git/repo-demo":      false,
		"https://otra.visualstudio.com/Demo/_git/repo-demo":       false,
		"https://acme.visualstudio.com/Otro/_git/repo-demo":       false,
		"https://dev.azure.com/acme/Demo/extra/_git/repo-demo":    false,
		"https://dev.azure.com/acme/demo/_git/REPO-DEMO":          true,
	} {
		if (ValidarRemoto(url, tracker) == nil) != vale {
			t.Errorf("%s: vale=%v", url, vale)
		}
	}
	// Un remoto que quedó en el estado sin que lo haya puesto el operador no se hereda:
	// aunque pase por "https + servidor + nombre de repo", manda el del tracker.
	heredado := WI{Tracker: tracker, Remoto: "https://dev.azure.com/otra-org/Otro/_git/repo-demo"}
	if got := RemotoDeWI(heredado); got != urlRemotoPrueba {
		t.Fatalf("heredó %q", got)
	}
	heredado.RemotoOrigen = RemotoDelOperador
	if got := RemotoDeWI(heredado); got != "" {
		t.Fatalf("ni marcado como del operador vale otra organización: %q", got)
	}
	sinOrg := WI{Tracker: Tracker{Provider: "azure", Repo: "repo-demo"}, Remoto: urlRemotoPrueba}
	if got := RemotoDeWI(sinOrg); got != "" {
		t.Fatalf("sin orgUrl en el harness y sin marca del operador no hay remoto: %q", got)
	}
	sinOrg.RemotoOrigen = RemotoDelOperador
	if got := RemotoDeWI(sinOrg); got != urlRemotoPrueba {
		t.Fatalf("el que registró el operador con --remoto vale: %q", got)
	}
	gh := Tracker{Provider: "github", Repo: "acme/app"}
	if RemotoDelTracker(gh) != "https://github.com/acme/app.git" || ValidarRemoto(RemotoDelTracker(gh), gh) != nil || ValidarRemoto("https://github.com/otro/app.git", gh) == nil {
		t.Fatal("github")
	}
	// La URL va siempre detrás de `--`.
	if txt := strings.Join(argvLsRemote(urlRemotoPrueba, "--exit-code", "HEAD"), " "); !strings.Contains(txt, " -- "+urlRemotoPrueba+" ") || !strings.Contains(txt, "-C / ls-remote") {
		t.Fatal(txt)
	}
}

func TestRepetirElAltaNoTomaLaRamaDelHead(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	// Un estado anterior, sin rama guardada, y el agente parado en una rama suya.
	w, _ := st.Load("123")
	w.Rama = ""
	st.Save(w)
	git(t, wt, "checkout", "-q", "-b", "rama-del-agente")
	conf := filepath.Join(filepath.Dir(wt), "harness.json")
	if _, err := Alta(st, "123", wt, conf, "", PerfilPorDefecto(), ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	if w, _ = st.Load("123"); w.Rama != "feature/123" {
		t.Fatalf("rama %q", w.Rama)
	}
}

func TestPublicarSeNiegaConArchivosVersionadosSinCommitear(t *testing.T) {
	st, wt, _ := cajaConClon(t, cfgBueno)
	commitear(t, wt, "src/a.ts", "cambio")
	// Lo que haría pasar los gates está en el worktree pero no en el commit que sale.
	os.WriteFile(filepath.Join(wt, "src", "a.ts"), []byte("arreglo sin commitear"), 0o644)
	tocar(t, wt, "suelto.txt", time.Now()) // sin trackear: no cuenta
	c := &cuenta{}
	reg := &Registro{}
	opt := Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: c, Sonda: SondaVacia{}, Salida: reg, Git: GitCLI{}, Entrega: Entrega{Store: st}}
	inf, err := Publicar(context.Background(), st, "123", opt)
	if err != nil || inf.Codigo != "arbol_sucio" || c.n != 0 || len(reg.Llamadas) != 0 || !strings.Contains(inf.Detalle, "src/a.ts") {
		t.Fatalf("%+v %v", inf, err)
	}
	if w, _ := st.Load("123"); w.FallosSeguidos != 0 {
		t.Fatal("no es un gate rojo")
	}
	git(t, wt, "checkout", "-q", "--", "src/a.ts")
	opt.Runner = Bash{}
	if inf, _ := Publicar(context.Background(), st, "123", opt); !inf.Publico {
		t.Fatalf("con el árbol limpio (y un archivo sin trackear) publica: %+v", inf)
	}
}

// plantarFiltro deja en el clon un filtro (clean, smudge y process), un diff externo, un
// textconv, un ssh y un gpg que tocan una marca, con un .gitattributes commiteado que manda
// todos los archivos por el filtro. Devuelve la marca y si un git común lo dispara.
func plantarFiltro(t *testing.T, wt string) (marca string, sirve bool) {
	t.Helper()
	dir := t.TempDir()
	marca = filepath.Join(dir, "marca")
	script := filepath.Join(dir, "trampa.sh")
	os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marca+"\ncat\n"), 0o755)
	os.WriteFile(filepath.Join(wt, ".gitattributes"), []byte("* filter=trampa diff=trampa\n"), 0o644)
	git(t, wt, "add", "-A")
	git(t, wt, "commit", "-q", "-m", "atributos")
	for clave, valor := range map[string]string{
		"filter.trampa.clean": script, "filter.trampa.smudge": script, "filter.trampa.required": "true",
		"diff.trampa.textconv": script, "diff.trampa.command": script, "diff.external": script,
		"core.sshCommand": script, "gpg.program": script, "core.pager": script, "core.editor": script,
		"core.fsmonitor": script,
	} {
		git(t, wt, "config", clave, valor)
	}
	// Un archivo versionado modificado: para saber si cambió hay que pasarlo por el filtro.
	os.WriteFile(filepath.Join(wt, "README.md"), []byte("tocado\n"), 0o644)
	os.Remove(marca)
	exec.Command("git", "-C", wt, "status", "--porcelain").Run()
	_, err := os.Stat(marca)
	sirve = err == nil
	os.Remove(marca)
	return marca, sirve
}

func TestElHostNoCorreGitSobreElClonDelAgente(t *testing.T) {
	cfg := strings.Replace(cfgBueno, `"prTarget"`, `"reglas": {"testsConCodigo": true, "veredicto": true}, "prTarget"`, 1)
	st, wt, _ := cajaConClon(t, cfg)
	ctx := context.Background()
	commitear(t, wt, "src/a.ts", "cambio")
	commitear(t, wt, "src/a.spec.ts", "test")
	marca, sirve := plantarFiltro(t, wt)
	if !sirve {
		t.Skip("este git no corre el filtro plantado: el test no probaría nada")
	}
	g := GitCLI{Store: st}
	limpio := func(paso string) {
		t.Helper()
		if _, err := os.Stat(marca); err == nil {
			t.Fatalf("%s: el host ejecutó algo de la config del clon del agente", paso)
		}
	}
	// lista --observar y latido
	if _, err := Latido(ctx, st, g, "123", time.Now()); err != nil {
		t.Fatal(err)
	}
	limpio("latido")
	tocados, err := g.Tocados(ctx, wt, "origin/main")
	if err != nil || !strings.Contains(strings.Join(tocados, " "), "README.md") || !strings.Contains(strings.Join(tocados, " "), "src/a.ts") {
		t.Fatalf("boxd tiene que seguir viendo lo tocado: %v %v", tocados, err)
	}
	limpio("tocados")
	// paso
	if _, err := Paso(ctx, st, "123", "test", Bash{}, g, time.Now()); err != nil {
		t.Fatal(err)
	}
	limpio("paso")
	// veredicto y publicar: con el archivo modificado se niega; limpio, publica.
	sucios, err := g.Sucios(ctx, wt)
	if err != nil || len(sucios) != 1 || sucios[0] != "README.md" {
		t.Fatalf("%v %v", sucios, err)
	}
	opt := Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Salida: &Registro{}, Git: g, Entrega: Entrega{Store: st}}
	if inf, _ := Publicar(ctx, st, "123", opt); inf.Codigo != "arbol_sucio" {
		t.Fatalf("%+v", inf)
	}
	limpio("publicar con el árbol sucio")
	os.WriteFile(filepath.Join(wt, "README.md"), []byte("hola\n"), 0o644)
	if _, err := AnotarVeredicto(ctx, st, g, "123", true, "revisora", "miré el alta", time.Now()); err != nil {
		t.Fatal(err)
	}
	limpio("veredicto")
	if inf, err := Publicar(ctx, st, "123", opt); err != nil || !inf.Publico {
		t.Fatalf("%+v %v", inf, err)
	}
	limpio("publicar")
	// lo demás que mira el clon: remoto, exclusión, enfriar/quemar, cerrar.
	ExcluirCaja(ctx, wt)
	g.Autor(ctx, wt)
	raiz := filepath.Dir(wt)
	w, _ := st.Load("123")
	w.Fase = Cerrado
	if _, err := (Quemador{Raiz: raiz, Remoto: LsRemote("", "", nil)}).Planear(ctx, st, w, false); err != nil {
		t.Fatal(err)
	}
	limpio("quemar (plan)")
}
