package reloj

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Un PAT de 84 caracteres, y uno metido en la URL del remoto.
var patFalso = strings.Repeat("a1B2c3D4e5", 8) + "zZ9q"

type llamadaFake struct {
	env  []string
	argv []string
}

// execFake responde según el primer argv que contiene la clave. Anota cada llamada.
type execFake struct {
	mu       sync.Mutex
	llamadas []llamadaFake
	salidas  map[string]string // "git" o "az" -> salida con la que falla
	colgar   string            // ese comando no vuelve hasta que vence el plazo
}

func (f *execFake) Exec(ctx context.Context, env, argv []string) (string, error) {
	f.mu.Lock()
	f.llamadas = append(f.llamadas, llamadaFake{env, argv})
	f.mu.Unlock()
	cmd := argv[0]
	for _, a := range argv {
		if a == "git" || a == "az" || a == "gh" {
			cmd = a
			break
		}
	}
	if cmd == f.colgar {
		<-ctx.Done()
		return "", ctx.Err()
	}
	if s, ok := f.salidas[cmd]; ok {
		return s, errors.New("exit status 128")
	}
	return "ok", nil
}

func envSupervisor(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "supervisor.env")
	os.WriteFile(p, []byte("# comentario\nAZURE_DEVOPS_EXT_PAT="+patFalso+"\n"), 0o600)
	return p
}

// La URL que el alta dejó en el estado: el preflight va a esa URL, no al config del worktree.
const urlDePrueba = "https://dev.azure.com/acme/Proyecto/_git/repo-demo"

var trackerDePrueba = Tracker{Provider: "azure", Repo: "repo-demo", OrgURL: "https://dev.azure.com/acme", Project: "Proyecto"}

func wiAzure(wt string) WI {
	return WI{ID: "123", Worktree: wt, PRTarget: "main", BranchPrefix: "feature/", Tracker: trackerDePrueba}
}

func TestClasificarFalloConSalidasReales(t *testing.T) {
	casos := map[string]string{
		"remote: TF400813: The user '' is not authorized\nfatal: Authentication failed for 'https://dev.azure.com/acme/Proyecto/_git/app/'":                             CredencialVencida,
		"TF400813: The user 'x' is not authorized to access this resource.":                                                                                                             CredencialVencida,
		"fatal: could not read Username for 'https://dev.azure.com': terminal prompts disabled":                                                                                         CredencialAusente,
		"Before you can run Azure DevOps commands, you need to run the login command(az login if using AAD/MSA identity else az devops login if using PAT token) to setup credentials.": CredencialAusente,
		"fatal: unable to access 'https://dev.azure.com/x/': Could not resolve host: dev.azure.com":                                                                                     RedCaida,
		"fatal: unable to access 'https://dev.azure.com/x/': Failed to connect to dev.azure.com port 443 after 3 ms: Connection refused":                                                RedCaida,
		"fatal: cannot change to '/home/agent/workspace/wt/14013': Permission denied":                                                                                                   PreflightError,
		"fatal: unable to access 'https://dev.azure.com/x/': The requested URL returned error: 401":                                                                                     CredencialVencida,
		"fatal: 'origin' does not appear to be a git repository\nfatal: Could not read from remote repository.":                                                                         PreflightError,
	}
	for salida, want := range casos {
		if got := ClasificarFallo(salida); got != want {
			t.Errorf("%q: %s, quería %s", salida, got, want)
		}
	}
}

func TestPreflightVerdeChequeaClonYTrackerConElEnvDelSupervisor(t *testing.T) {
	f := &execFake{}
	r := Preflight{Exec: f.Exec, EnvFile: envSupervisor(t), Ahora: ahoraFijo}.Correr(context.Background(), wiAzure("/tmp/wt"))
	if !r.OK || r.Codigo != "" || len(r.Chequeos) != 2 {
		t.Fatalf("%+v", r)
	}
	var git, az *llamadaFake
	for i := range f.llamadas {
		switch strings.Join(f.llamadas[i].argv, " ") {
		case strings.Join(argvLsRemote(urlDePrueba, "--exit-code", "HEAD"), " "):
			git = &f.llamadas[i]
		default:
			if strings.Contains(strings.Join(f.llamadas[i].argv, " "), "az repos pr list --repository repo-demo --source-branch feature/123") {
				az = &f.llamadas[i]
			}
		}
	}
	if git == nil || az == nil {
		t.Fatalf("llamadas %+v", f.llamadas)
	}
	if len(az.env) != 1 || !strings.HasPrefix(az.env[0], "AZURE_DEVOPS_EXT_PAT=") || len(git.env) != 0 {
		t.Fatalf("el env del supervisor va solo al tracker: git %v az %d", git.env, len(az.env))
	}
}

func TestPreflightCredencialVencidaNoFiltraElSecreto(t *testing.T) {
	f := &execFake{salidas: map[string]string{
		"git": "fatal: Authentication failed for 'https://dev:" + patFalso + "@dev.azure.com/acme/Proyecto/_git/app/'",
		"az":  "ERROR: TF400813: The user '' is not authorized. token=" + patFalso,
	}}
	r := Preflight{Exec: f.Exec, EnvFile: envSupervisor(t), Ahora: ahoraFijo}.Correr(context.Background(), wiAzure("/tmp/wt"))
	if r.OK || r.Codigo != CredencialVencida {
		t.Fatalf("%+v", r)
	}
	if !strings.HasSuffix(r.Mensaje, FinPreflight) {
		t.Fatalf("el mensaje no termina con la orden de parar: %s", r.Mensaje)
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), patFalso) || strings.Contains(string(b), patFalso[:20]) {
		t.Fatalf("el secreto salió en el resultado: %s", b)
	}
	dir := t.TempDir()
	if err := GuardarPreflight(dir, r); err != nil {
		t.Fatal(err)
	}
	guardado, _ := os.ReadFile(filepath.Join(dir, archivoPreflight))
	if strings.Contains(string(guardado), patFalso[:20]) {
		t.Fatal("el secreto quedó en el archivo")
	}
}

func TestPreflightSinEnvDelSupervisorEsCredencialAusenteYNoLoCorre(t *testing.T) {
	f := &execFake{}
	r := Preflight{Exec: f.Exec, EnvFile: filepath.Join(t.TempDir(), "no-existe.env")}.Correr(context.Background(), wiAzure("/tmp/wt"))
	if r.OK || r.Codigo != CredencialAusente || !strings.HasSuffix(r.Mensaje, FinPreflight) {
		t.Fatalf("%+v", r)
	}
	for _, l := range f.llamadas {
		if l.argv[0] == "az" {
			t.Fatal("corrió az sin credencial")
		}
	}
}

func TestPreflightRedCaidaPorPlazo(t *testing.T) {
	f := &execFake{colgar: "git"}
	t0 := time.Now()
	r := Preflight{Exec: f.Exec, EnvFile: envSupervisor(t), Timeout: 50 * time.Millisecond}.Correr(context.Background(), wiAzure("/tmp/wt"))
	if r.OK || r.Codigo != RedCaida || time.Since(t0) > 2*time.Second {
		t.Fatalf("%+v en %v", r, time.Since(t0))
	}
}

func TestPreflightErrorDesconocidoNoPideRenovarLaCredencial(t *testing.T) {
	f := &execFake{salidas: map[string]string{"git": "fatal: 'origin' does not appear to be a git repository"}}
	r := Preflight{Exec: f.Exec, EnvFile: envSupervisor(t)}.Correr(context.Background(), wiAzure("/tmp/wt"))
	if r.OK || r.Codigo != PreflightError || strings.Contains(r.Mensaje, "renueve") || !strings.Contains(r.Mensaje, "PARA.") {
		t.Fatalf("%+v", r)
	}
}

func TestPreflightSinProveedorNoCorreNada(t *testing.T) {
	f := &execFake{}
	w := wiAzure("/tmp/wt")
	w.Tracker.Provider = "ninguno"
	if r := (Preflight{Exec: f.Exec}).Correr(context.Background(), w); !r.OK || len(f.llamadas) != 0 {
		t.Fatalf("%+v %v", r, f.llamadas)
	}
}

func TestEjecutorRealCortaElArbolAlVencer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	// El nieto hereda el pipe: si solo se matara a bash, la lectura esperaría 30 s.
	_, err := EjecutorReal(ctx, nil, []string{"bash", "-c", "sleep 30 & wait"})
	if err == nil || time.Since(t0) > 5*time.Second {
		t.Fatalf("err %v en %v", err, time.Since(t0))
	}
}

func TestUltimoPreflightNoApareceComoWI(t *testing.T) {
	st := nuevoStore(t)
	if err := GuardarPreflight(st.Dir, ResultadoPreflight{OK: true, TS: "x", Chequeos: []ChequeoPreflight{}}); err != nil {
		t.Fatal(err)
	}
	if l, _ := st.Lista(); len(l) != 0 {
		t.Fatalf("el preflight apareció como WI: %+v", l)
	}
	// Uno corrido sin permiso para leer el env no pisa el último bueno.
	_ = GuardarPreflight(st.Dir, ResultadoPreflight{Codigo: CredencialAusente, NoGuardar: true})
	if u := UltimoPreflight(st.Dir); u == nil || !u.OK {
		t.Fatalf("%+v", u)
	}
}

func TestPrepararFrenaConPreflightRojoAntesDeCorrerElSetup(t *testing.T) {
	st, id := conSetup(t)
	run := &cuenta{}
	inf, err := Preparar(context.Background(), st, id, Opciones{
		Runner: run, Perfil: PerfilDe(1200, 5120, 12288), Ahora: ahoraFijo,
		Preflight: func(context.Context, WI) ResultadoPreflight {
			return Preflight{}.cerrar(ResultadoPreflight{OK: true}, []ChequeoPreflight{{Nombre: "clon", Codigo: CredencialVencida, Detalle: "Authentication failed"}})
		},
	})
	if err != nil || inf.Codigo != CredencialVencida || !strings.HasSuffix(inf.Detalle, FinPreflight) || run.n != 0 {
		t.Fatalf("%v %+v corridas=%d", err, inf, run.n)
	}
	w, _ := st.Load(id)
	if ultimoEvento(w, "preflight") != CredencialVencida {
		t.Fatalf("eventos %+v", w.Eventos)
	}
}

func TestPrepararSinPreflightQuedaAnotado(t *testing.T) {
	st, id := conSetup(t)
	run := &cuenta{}
	inf, err := Preparar(context.Background(), st, id, Opciones{Runner: run, Perfil: PerfilDe(1200, 5120, 12288), Ahora: ahoraFijo, SinPreflight: true})
	if err != nil || inf.Codigo != "" || run.n != 1 {
		t.Fatalf("%v %+v corridas=%d", err, inf, run.n)
	}
	w, _ := st.Load(id)
	if ultimoEvento(w, "preflight") != "omitido" {
		t.Fatalf("eventos %+v", w.Eventos)
	}
}

func ultimoEvento(w WI, que string) string {
	v := ""
	for _, e := range w.Eventos {
		if e.Que == que {
			v = e.Valor
		}
	}
	return v
}

func nuevoStore(t *testing.T) Store {
	return Store{Dir: filepath.Join(t.TempDir(), "estado")}
}

func conSetup(t *testing.T) (Store, string) {
	t.Helper()
	raiz := t.TempDir()
	wt := filepath.Join(raiz, "wt")
	os.MkdirAll(wt, 0o755)
	cfg := filepath.Join(raiz, "h.json")
	os.WriteFile(cfg, []byte(`{"gates":[{"name":"test","cmd":"true","hard":true}],"setup":["true"],"prTarget":"main","tracker":{"provider":"azure","repo":"r"}}`), 0o644)
	st := Store{Dir: filepath.Join(raiz, "estado")}
	if _, err := Alta(st, "55", wt, cfg, "", PerfilDe(1200, 5120, 12288), ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	return st, "55"
}

func TestPreflightClonEnElContenedorDeLosAgentes(t *testing.T) {
	url := urlDePrueba
	f := &execFake{}
	exe := func(ctx context.Context, env, argv []string) (string, error) {
		if strings.Contains(strings.Join(argv, " "), "--get remote.origin.url") {
			f.Exec(ctx, env, argv)
			return url + "\n", nil
		}
		if argv[0] == "docker" {
			f.Exec(ctx, env, argv)
			return "fatal: Authentication failed for '" + url + "/'", errors.New("exit status 128")
		}
		return f.Exec(ctx, env, argv)
	}
	p := Preflight{Exec: exe, EnvFile: envSupervisor(t), ContenedorClon: "orca-agent-box", UsuarioClon: "agent"}
	r := p.Correr(context.Background(), wiAzure("/home/agent/workspace/wt/11413"))
	var docker []string
	for _, l := range f.llamadas {
		if l.argv[0] == "docker" {
			docker = l.argv
		}
	}
	want := "docker exec -u agent orca-agent-box env LC_ALL=C GIT_TERMINAL_PROMPT=0 git ls-remote --exit-code -- " + url + " HEAD"
	if strings.Join(docker, " ") != want {
		t.Fatalf("argv %q", docker)
	}
	if r.OK || r.Codigo != CredencialVencida || !strings.Contains(r.Mensaje, "en el contenedor orca-agent-box") {
		t.Fatalf("%+v", r)
	}
	// El push sigue chequeándose en el host: es de ahí que empuja publicar.
	push := false
	for _, c := range r.Chequeos {
		push = push || c.Nombre == "push"
	}
	if !push {
		t.Fatalf("sin chequeo de push: %+v", r.Chequeos)
	}
}

func TestConPrefijoPasaSinPromptYEnIngles(t *testing.T) {
	got := strings.Join(conPrefijo([]string{"sudo", "-u", "#1001", "-H", "--"}, []string{"git", "ls-remote"}), " ")
	if got != "sudo -n -u #1001 -H -- env LC_ALL=C GIT_TERMINAL_PROMPT=0 git ls-remote" {
		t.Fatal(got)
	}
	if got := conPrefijo(nil, []string{"git"}); len(got) != 1 {
		t.Fatal(got)
	}
}
