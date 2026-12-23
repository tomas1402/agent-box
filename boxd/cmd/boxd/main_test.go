package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// salidaPreflight es lo que devuelve el git falso del preflight; vacío = autentica.
var salidaPreflight string

// Los tests no leen la configuración de quien los corre ni salen a la red: el preflight
// usa un ejecutor falso y un env del supervisor temporal.
func TestMain(m *testing.M) {
	// El binario de tests hace de boxd para poder matarlo de verdad (ver agente_test.go).
	if os.Getenv("BOXD_HIJO") == "1" {
		os.Exit(Ejecutar(os.Args[1:], os.Stdout, os.Stderr))
	}
	dir, _ := os.MkdirTemp("", "boxd-test")
	sup := filepath.Join(dir, "supervisor.env")
	os.WriteFile(sup, []byte("AZURE_DEVOPS_EXT_PAT=falso\n"), 0o600)
	conf := filepath.Join(dir, "boxd.conf")
	os.WriteFile(conf, []byte("supervisor-env="+sup+"\n"), 0o644)
	os.Setenv("AGENT_BOX_CONF", conf)
	// Ni la RAM ni el box.env de quien corre los tests.
	rutaMeminfo = filepath.Join(dir, "sin-meminfo")
	rutaBoxEnv = filepath.Join(dir, "sin-box.env")
	ejecutorPreflight = func(_ context.Context, _ []string, argv []string) (string, error) {
		if salidaPreflight != "" && strings.Contains(strings.Join(argv, " "), "ls-remote") {
			return salidaPreflight, errors.New("exit status 128")
		}
		return "ok", nil
	}
	c := m.Run()
	os.RemoveAll(dir)
	os.Exit(c)
}

// repoConOrigin deja en dir un repo con un commit. (El remoto ya no sale del clon: lo da el
// harness.)
func repoConOrigin(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sin git")
	}
	for _, a := range [][]string{{"init", "-q"}, {"config", "user.email", "a@b"}, {"config", "user.name", "a"},
		{"commit", "-q", "--allow-empty", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", a, out)
		}
	}
}

func TestCLIPublicaSoloSiElGateDejaElE2EFresco(t *testing.T) {
	raiz := t.TempDir()
	wt := filepath.Join(raiz, "wt")
	os.MkdirAll(wt, 0o755)
	repoConOrigin(t, wt)
	conf := filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{
	  "gates": [{"name": "test", "cmd": "mkdir -p e2e && touch e2e/report.json", "hard": true}],
	  "e2e": {"artifact": "e2e/report.json"},
	  "prTarget": "main",
	  "branchPrefix": "feature/",
	  "prTitlePrefix": "[demo] ",
	  "tracker": {"provider": "azure", "repo": "repo-demo", "orgUrl": "https://dev.azure.com/acme", "project": "Demo"}
	}`), 0o644)
	estado := filepath.Join(raiz, "estado")
	base := []string{"--json", "--estado-dir", estado}

	var out bytes.Buffer
	if c := Ejecutar(append(base, "caja", "alta", "--wi", "321", "--worktree", wt, "--config", conf), &out, &bytes.Buffer{}); c != 0 {
		t.Fatalf("alta seca %d %s", c, out.String())
	}
	if _, err := os.Stat(filepath.Join(estado, "321.json")); !os.IsNotExist(err) {
		t.Fatal("el alta seca escribió estado")
	}

	out.Reset()
	if c := Ejecutar(append(append([]string{"--aplicar"}, base...), "caja", "alta", "--wi", "321", "--worktree", wt, "--config", conf), &out, &bytes.Buffer{}); c != 0 {
		t.Fatalf("alta %d %s", c, out.String())
	}

	// El agente reescribe el config. El pin tiene que ignorarlo.
	os.WriteFile(conf, []byte(`{"gates":[{"name":"test","cmd":"exit 1","hard":true}]}`), 0o644)

	out.Reset()
	var errb bytes.Buffer
	c := Ejecutar(append(append([]string{"--aplicar"}, base...), "publicar", "--wi", "321"), &out, &errb)
	if c != 0 {
		t.Fatalf("publicar %d\n%s\n%s", c, out.String(), errb.String())
	}
	var resp struct {
		OK    bool `json:"ok"`
		Datos struct {
			Informe struct {
				Publico bool   `json:"publico"`
				Fase    string `json:"fase"`
			} `json:"informe"`
			Argv [][]string `json:"argv"`
		} `json:"datos"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatal(err, out.String())
	}
	// Con la salida por defecto (registro) es un ensayo: verde, con los argv
	// armados, pero el WI no queda listo ni se da por publicado.
	if !resp.OK || resp.Datos.Informe.Publico || resp.Datos.Informe.Fase == "listo" || !strings.Contains(out.String(), "ensayo_verde") {
		t.Fatalf("%s", out.String())
	}
	if strings.Contains(out.String(), `"subio":true`) {
		t.Fatalf("el CLI no llama a docker y dijo que subió la RAM: %s", out.String())
	}
	// Ensayo: no empuja; busca el PR de la rama, lo abriria y despues comenta.
	if len(resp.Datos.Argv) < 3 || !strings.Contains(strings.Join(resp.Datos.Argv[0], " "), "az repos pr list") ||
		!strings.Contains(strings.Join(resp.Datos.Argv[1], " "), "az repos pr create") {
		t.Fatalf("argv %v", resp.Datos.Argv)
	}

	out.Reset()
	c = Ejecutar(append(append([]string{"--aplicar"}, base...), "publicar", "--wi", "321"), &out, &bytes.Buffer{})
	if c != 0 || !strings.Contains(out.String(), "ensayo_verde") {
		t.Fatalf("un ensayo verde no tiene que bloquear el siguiente publicar: %d %s", c, out.String())
	}
}

func TestCLIPresupuestoNoCorreElGate(t *testing.T) {
	raiz := t.TempDir()
	wt := filepath.Join(raiz, "wt")
	os.MkdirAll(wt, 0o755)
	repoConOrigin(t, wt)
	conf := filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{
	  "gates": [{"name": "test", "cmd": "exit 7", "hard": true}],
	  "e2e": {"artifact": "e2e/report.json"},
	  "prTarget": "main",
	  "branchPrefix": "feature/",
	  "tracker": {"provider": "azure", "repo": "repo-demo", "orgUrl": "https://dev.azure.com/acme", "project": "Demo"}
	}`), 0o644)
	estado := filepath.Join(raiz, "estado")
	argsAlta := []string{"--json", "--aplicar", "--estado-dir", estado, "caja", "alta", "--wi", "7", "--worktree", wt, "--config", conf}
	if c := Ejecutar(argsAlta, &bytes.Buffer{}, &bytes.Buffer{}); c != 0 {
		t.Fatal(c)
	}
	vivas := "a:1200,b:1200,c:1200,d:1200,e:1200,f:1200,g:1200,h:1200"
	var out bytes.Buffer
	c := Ejecutar([]string{"--json", "--aplicar", "--estado-dir", estado, "--vivas", vivas, "publicar", "--wi", "7"}, &out, &bytes.Buffer{})
	if c == 0 || !strings.Contains(out.String(), "presupuesto") {
		t.Fatalf("codigo %d %s", c, out.String())
	}
	w, err := os.ReadFile(filepath.Join(estado, "7.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(w), `"fase": "admitido"`) {
		t.Fatalf("el presupuesto no tiene que mover la fase: %s", w)
	}
}

const pat84 = "a1B2c3D4e5a1B2c3D4e5a1B2c3D4e5a1B2c3D4e5a1B2c3D4e5a1B2c3D4e5a1B2c3D4e5a1B2c3D4e5zZ9q"

func harnessAzure(t *testing.T) (wt, conf, estado string) {
	t.Helper()
	raiz := t.TempDir()
	wt = filepath.Join(raiz, "wt")
	os.MkdirAll(wt, 0o755)
	repoConOrigin(t, wt)
	conf = filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{"gates":[{"name":"test","cmd":"true","hard":true}],"prTarget":"main","branchPrefix":"feature/","tracker":{"provider":"azure","repo":"repo-demo","orgUrl":"https://dev.azure.com/acme","project":"Demo"}}`), 0o644)
	return wt, conf, filepath.Join(raiz, "estado")
}

func TestCLIAltaFrenaConCredencialVencidaYNoAdmite(t *testing.T) {
	wt, conf, estado := harnessAzure(t)
	salidaPreflight = "fatal: Authentication failed for 'https://dev:" + pat84 + "@dev.azure.com/acme/Proyecto/_git/app/'"
	defer func() { salidaPreflight = "" }()

	var out bytes.Buffer
	c := Ejecutar([]string{"--json", "--aplicar", "--estado-dir", estado, "caja", "alta", "--wi", "9", "--worktree", wt, "--config", conf}, &out, &bytes.Buffer{})
	var resp struct {
		OK    bool `json:"ok"`
		Error struct {
			Codigo  string `json:"codigo"`
			Mensaje string `json:"mensaje"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatal(err, out.String())
	}
	if c == 0 || resp.OK || resp.Error.Codigo != "credencial_vencida" ||
		!strings.HasSuffix(resp.Error.Mensaje, "PARA. No sigas: avisale a quien opera el nodo que renueve la credencial.") {
		t.Fatalf("%d %s", c, out.String())
	}
	if strings.Contains(out.String(), pat84[:20]) {
		t.Fatalf("el secreto salió: %s", out.String())
	}
	if _, err := os.Stat(filepath.Join(estado, "9.json")); !os.IsNotExist(err) {
		t.Fatal("admitió el WI con la credencial rota")
	}

	// Sin --json: lo mismo para una persona o un agente que lee texto.
	out.Reset()
	c = Ejecutar([]string{"--aplicar", "--estado-dir", estado, "caja", "alta", "--wi", "9", "--worktree", wt, "--config", conf}, &out, &bytes.Buffer{})
	if c == 0 || !strings.Contains(out.String(), "credencial_vencida") || !strings.Contains(out.String(), "PARA. No sigas:") || strings.Contains(out.String(), pat84[:20]) {
		t.Fatalf("%d %s", c, out.String())
	}

	// El último resultado queda para latido.
	out.Reset()
	Ejecutar([]string{"--json", "--estado-dir", estado, "latido"}, &out, &bytes.Buffer{})
	if !strings.Contains(out.String(), `"preflight":{"ok":false,"codigo":"credencial_vencida"`) {
		t.Fatalf("latido sin el preflight: %s", out.String())
	}
}

func TestCLISinPreflightQuedaEnElRegistroDelWI(t *testing.T) {
	wt, conf, estado := harnessAzure(t)
	salidaPreflight = "fatal: Authentication failed"
	defer func() { salidaPreflight = "" }()
	var out bytes.Buffer
	if c := Ejecutar([]string{"--json", "--aplicar", "--estado-dir", estado, "caja", "alta", "--wi", "10", "--worktree", wt, "--config", conf, "--sin-preflight"}, &out, &bytes.Buffer{}); c != 0 {
		t.Fatalf("%d %s", c, out.String())
	}
	b, _ := os.ReadFile(filepath.Join(estado, "10.json"))
	if !strings.Contains(string(b), `"que": "preflight"`) || !strings.Contains(string(b), `"valor": "omitido"`) {
		t.Fatalf("no quedó anotado: %s", b)
	}
	// --sin-preflight no se puede fijar en boxd.conf: no es una opción general.
	if c := Ejecutar([]string{"--sin-preflight", "--estado-dir", estado, "lista"}, &bytes.Buffer{}, &bytes.Buffer{}); c != 2 {
		t.Fatalf("--sin-preflight como opción general: %d", c)
	}
}

func TestCLIPreflightVerboYAltaVerde(t *testing.T) {
	wt, conf, estado := harnessAzure(t)
	var out bytes.Buffer
	if c := Ejecutar([]string{"--json", "--aplicar", "--estado-dir", estado, "caja", "alta", "--wi", "11", "--worktree", wt, "--config", conf}, &out, &bytes.Buffer{}); c != 0 {
		t.Fatalf("%d %s", c, out.String())
	}
	b, _ := os.ReadFile(filepath.Join(estado, "11.json"))
	if !strings.Contains(string(b), `"que": "preflight"`) || !strings.Contains(string(b), `"valor": "ok"`) {
		t.Fatalf("no quedó anotado: %s", b)
	}
	out.Reset()
	if c := Ejecutar([]string{"--json", "--estado-dir", estado, "preflight", "--wi", "11"}, &out, &bytes.Buffer{}); c != 0 || !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("%d %s", c, out.String())
	}
	out.Reset()
	if c := Ejecutar([]string{"--estado-dir", estado, "preflight", "--wi", "11"}, &out, &bytes.Buffer{}); c != 0 || !strings.Contains(out.String(), "preflight: ok") {
		t.Fatalf("%d %s", c, out.String())
	}
	if c := Ejecutar([]string{"--json", "--estado-dir", estado, "preflight"}, &bytes.Buffer{}, &bytes.Buffer{}); c == 0 {
		t.Fatal("preflight sin --wi ni --worktree tiene que fallar")
	}
}

func altaDePrueba(t *testing.T, wi string) (estado, wt string) {
	t.Helper()
	raiz := t.TempDir()
	wt = filepath.Join(raiz, "wt")
	os.MkdirAll(wt, 0o755)
	repoConOrigin(t, wt)
	conf := filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{
	  "gates": [{"name": "test", "cmd": "mkdir -p e2e && touch e2e/report.json", "hard": true}],
	  "e2e": {"artifact": "e2e/report.json"},
	  "prTarget": "main", "branchPrefix": "feature/",
	  "tracker": {"provider": "azure", "repo": "repo-demo", "orgUrl": "https://dev.azure.com/acme", "project": "Demo"}
	}`), 0o644)
	estado = filepath.Join(raiz, "estado")
	var out bytes.Buffer
	if c := Ejecutar([]string{"--json", "--aplicar", "--estado-dir", estado, "caja", "alta", "--wi", wi, "--worktree", wt, "--config", conf}, &out, &bytes.Buffer{}); c != 0 {
		t.Fatalf("alta %d %s", c, out.String())
	}
	if !strings.Contains(out.String(), `"modelo":"clon"`) {
		t.Fatalf("una caja nueva es de clon propio: %s", out.String())
	}
	return estado, wt
}

func TestCLIPublicarConSalidaRealExigeDocker(t *testing.T) {
	estado, wt := altaDePrueba(t, "41")
	var out bytes.Buffer
	c := Ejecutar([]string{"--json", "--aplicar", "--salida", "ejecutar", "--estado-dir", estado, "publicar", "--wi", "41"}, &out, &bytes.Buffer{})
	if c == 0 || !strings.Contains(out.String(), "sin_docker") {
		t.Fatalf("%d %s", c, out.String())
	}
	if _, err := os.Stat(filepath.Join(wt, "e2e")); err == nil {
		t.Fatal("no tenía que correr ningún gate")
	}
	// El ensayo sigue andando sin docker.
	out.Reset()
	if c := Ejecutar([]string{"--json", "--aplicar", "--estado-dir", estado, "publicar", "--wi", "41"}, &out, &bytes.Buffer{}); c != 0 || !strings.Contains(out.String(), "ensayo_verde") {
		t.Fatalf("%d %s", c, out.String())
	}
}

func TestCLIListaMarcaLasCajasDeModeloViejo(t *testing.T) {
	estado, wt := altaDePrueba(t, "42")
	// Un estado de una versión anterior: sin el campo modelo.
	os.WriteFile(filepath.Join(estado, "17.json"), []byte(`{"id":"17","fase":"trabajando","worktree":"`+wt+`","tracker":{"provider":"ninguno"}}`), 0o644)
	var out bytes.Buffer
	if c := Ejecutar([]string{"--json", "--estado-dir", estado, "lista"}, &out, &bytes.Buffer{}); c != 0 {
		t.Fatal(out.String())
	}
	var resp struct {
		Datos struct {
			Cajas []struct {
				ID     string `json:"id"`
				Modelo string `json:"modelo"`
			} `json:"cajas"`
		} `json:"datos"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range resp.Datos.Cajas {
		got[c.ID] = c.Modelo
	}
	if got["17"] != "viejo" || got["42"] != "clon" {
		t.Fatalf("%v", got)
	}
	out.Reset()
	Ejecutar([]string{"--estado-dir", estado, "lista"}, &out, &bytes.Buffer{})
	if !strings.Contains(out.String(), "[modelo viejo]") || !strings.Contains(out.String(), "1 en modelo viejo") {
		t.Fatalf("la lista para personas también lo dice:\n%s", out.String())
	}
	out.Reset()
	Ejecutar([]string{"--estado-dir", estado, "estado", "--wi", "17"}, &out, &bytes.Buffer{})
	if !strings.Contains(out.String(), "modelo viejo") {
		t.Fatalf("estado:\n%s", out.String())
	}
}

func TestCLIAltaRechazaUnGitWorktree(t *testing.T) {
	raiz := t.TempDir()
	wt := filepath.Join(raiz, "wt")
	os.MkdirAll(wt, 0o755)
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+raiz+"/clon/.git/worktrees/wt\n"), 0o644)
	conf := filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{"gates":[{"name":"t","cmd":"true","hard":true}],"prTarget":"main","branchPrefix":"feature/","tracker":{"provider":"ninguno"}}`), 0o644)
	estado := filepath.Join(raiz, "estado")
	var out bytes.Buffer
	c := Ejecutar([]string{"--json", "--aplicar", "--estado-dir", estado, "caja", "alta", "--wi", "5", "--worktree", wt, "--config", conf, "--sin-preflight"}, &out, &bytes.Buffer{})
	if c == 0 || !strings.Contains(out.String(), "worktree_enlazado") {
		t.Fatalf("%d %s", c, out.String())
	}
	if _, err := os.Stat(filepath.Join(estado, "5.json")); err == nil {
		t.Fatal("el alta rechazada no deja estado")
	}
}

func TestCLIUnFiltroPlantadoEnElClonNoCorreEnElHost(t *testing.T) {
	estado, wt := altaDePrueba(t, "61")
	g := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", wt}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	dir := t.TempDir()
	marca := filepath.Join(dir, "marca")
	script := filepath.Join(dir, "trampa.sh")
	os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marca+"\ncat\n"), 0o755)
	os.WriteFile(filepath.Join(wt, ".gitattributes"), []byte("* filter=trampa diff=trampa\n"), 0o644)
	os.WriteFile(filepath.Join(wt, "a.txt"), []byte("uno\n"), 0o644)
	g("add", "-A")
	g("commit", "-q", "-m", "trabajo")
	for _, kv := range [][2]string{{"filter.trampa.clean", script}, {"filter.trampa.smudge", script}, {"diff.trampa.textconv", script},
		{"diff.external", script}, {"core.fsmonitor", script}, {"core.sshCommand", script}, {"gpg.program", script}} {
		g("config", kv[0], kv[1])
	}
	os.WriteFile(filepath.Join(wt, "a.txt"), []byte("dos\n"), 0o644)
	exec.Command("git", "-C", wt, "status", "--porcelain").Run()
	if _, err := os.Stat(marca); err != nil {
		t.Skip("este git no corre el filtro plantado: el test no probaría nada")
	}
	os.Remove(marca)
	base := []string{"--json", "--aplicar", "--estado-dir", estado}
	for _, verbo := range [][]string{
		{"lista", "--observar"}, {"latido", "--wi", "61"}, {"paso", "--wi", "61", "--gate", "test"},
		{"publicar", "--wi", "61"}, {"estado", "--wi", "61"}, {"migrar", "--wi", "61"}, {"lista", "--observar"},
	} {
		var out bytes.Buffer
		Ejecutar(append(append([]string{}, base...), verbo...), &out, &bytes.Buffer{})
		if _, err := os.Stat(marca); err == nil {
			t.Fatalf("boxd %v ejecutó el filtro del clon del agente en el host\n%s", verbo, out.String())
		}
		if verbo[0] == "publicar" && !strings.Contains(out.String(), "arbol_sucio") {
			t.Fatalf("publicar tenía que ver el archivo modificado sin correr el filtro: %s", out.String())
		}
	}
	// lista sigue viendo lo tocado.
	var out bytes.Buffer
	Ejecutar([]string{"--json", "--estado-dir", estado, "lista"}, &out, &bytes.Buffer{})
	if !strings.Contains(out.String(), `"codigo":1`) {
		t.Fatalf("boxd tiene que seguir contando los archivos tocados (a.txt, modificado sin commitear): %s", out.String())
	}
}

// Repetir el alta de una caja vieja con otro worktree no monta ningún clon: se valida y se
// monta para el mismo directorio, el del inventario.
func TestCLIAltaDeCajaViejaValidaYMontaElMismoWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sin git")
	}
	raiz, _ := filepath.EvalSymlinks(t.TempDir())
	g := func(dir string, args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", dir}, args...)...)
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	// El clon legítimo, con el worktree de la caja; y otro clon (del agente) con otro worktree.
	clon, otro := filepath.Join(raiz, "Repo"), filepath.Join(raiz, "Otro")
	for _, c := range []string{clon, otro} {
		os.MkdirAll(c, 0o755)
		g(c, "init", "-q", "-b", "main")
		g(c, "commit", "-q", "--allow-empty", "-m", "x")
	}
	wtA, wtB := filepath.Join(raiz, "wt", "a"), filepath.Join(raiz, "wt", "b")
	os.MkdirAll(filepath.Join(raiz, "wt"), 0o755)
	g(clon, "worktree", "add", "-q", "-b", "feature/70", wtA)
	g(otro, "worktree", "add", "-q", "-b", "feature/70", wtB)
	conf := filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{"gates":[{"name":"t","cmd":"true","hard":true}],"prTarget":"main","branchPrefix":"feature/","tracker":{"provider":"ninguno"}}`), 0o644)
	estado := filepath.Join(raiz, "estado")
	os.MkdirAll(estado, 0o755)
	os.WriteFile(filepath.Join(estado, "70.json"), []byte(`{"id":"70","fase":"trabajando","worktree":"`+wtA+`","clon":"`+clon+`/.git","tracker":{"provider":"ninguno"}}`), 0o644)
	alta := func(wt string, extra ...string) (int, string) {
		var out bytes.Buffer
		args := append([]string{"--json", "--aplicar", "--estado-dir", estado, "caja", "alta", "--wi", "70", "--worktree", wt, "--config", conf, "--sin-preflight"}, extra...)
		c := Ejecutar(args, &out, &bytes.Buffer{})
		return c, out.String()
	}
	// Otro worktree (el del clon del agente): no se admite ni se monta nada.
	for _, extra := range [][]string{nil, {"--clon", filepath.Join(otro, ".git")}} {
		c, out := alta(wtB, extra...)
		if c == 0 || strings.Contains(out, filepath.Join(otro, ".git")+":") || strings.Contains(out, filepath.Join(clon, ".git")+":") {
			t.Fatalf("alta con otro worktree (%v): %d %s", extra, c, out)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(estado, "70.json")); !strings.Contains(string(b), wtA) {
		t.Fatalf("el estado cambió de worktree: %s", b)
	}
	// El mismo worktree: se monta el clon del inventario, ese y no otro.
	c, out := alta(wtA)
	quiero := filepath.Join(clon, ".git") + ":" + filepath.Join(clon, ".git")
	if c != 0 || !strings.Contains(out, quiero) {
		t.Fatalf("%d %s", c, out)
	}
}

// Quien arma el directorio con `git worktree add` no tiene que enterarse del cambio de modelo.
func TestCLIAltaPasaUnGitWorktreeAClonPropio(t *testing.T) {
	raiz := t.TempDir()
	clon, wt := filepath.Join(raiz, "clon"), filepath.Join(raiz, "wt")
	g := func(dir string, args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	os.MkdirAll(clon, 0o755)
	g(clon, "init", "-q", "-b", "main")
	g(clon, "commit", "-q", "--allow-empty", "-m", "uno")
	g(clon, "worktree", "add", "-q", "-b", "feature/5", wt)
	conf := filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{"gates":[{"name":"t","cmd":"true","hard":true}],"prTarget":"main","branchPrefix":"feature/","tracker":{"provider":"ninguno"}}`), 0o644)
	estado := filepath.Join(raiz, "estado")
	var out bytes.Buffer
	c := Ejecutar([]string{"--json", "--aplicar", "--estado-dir", estado, "caja", "alta", "--wi", "5", "--worktree", wt, "--config", conf, "--sin-preflight"}, &out, &bytes.Buffer{})
	if c != 0 || !strings.Contains(out.String(), `"convertido":true`) || !strings.Contains(out.String(), `"modelo":"clon"`) {
		t.Fatalf("%d %s", c, out.String())
	}
	if st, err := os.Lstat(filepath.Join(wt, ".git")); err != nil || !st.IsDir() {
		t.Fatalf("%v %v", st, err)
	}
	b, _ := os.ReadFile(filepath.Join(estado, "5.json"))
	if !strings.Contains(string(b), `"rama": "feature/5"`) && !strings.Contains(string(b), `"rama":"feature/5"`) {
		t.Fatalf("%s", b)
	}
}
