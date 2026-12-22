package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// salidaPreflight es lo que devuelve el git falso del preflight; vacío = autentica.
var salidaPreflight string

// Los tests no leen la configuración de quien los corre ni salen a la red: el preflight
// usa un ejecutor falso y un env del supervisor temporal.
func TestMain(m *testing.M) {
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

func TestCLIPublicaSoloSiElGateDejaElE2EFresco(t *testing.T) {
	raiz := t.TempDir()
	wt := filepath.Join(raiz, "wt")
	os.MkdirAll(wt, 0o755)
	conf := filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{
	  "gates": [{"name": "test", "cmd": "mkdir -p e2e && touch e2e/report.json", "hard": true}],
	  "e2e": {"artifact": "e2e/report.json"},
	  "prTarget": "main",
	  "branchPrefix": "feature/",
	  "prTitlePrefix": "[demo] ",
	  "tracker": {"provider": "azure", "repo": "repo-demo"}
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
	if len(resp.Datos.Argv) != 3 || !strings.Contains(strings.Join(resp.Datos.Argv[0], " "), "az repos pr list") ||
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
	conf := filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{
	  "gates": [{"name": "test", "cmd": "exit 7", "hard": true}],
	  "e2e": {"artifact": "e2e/report.json"},
	  "prTarget": "main",
	  "branchPrefix": "feature/",
	  "tracker": {"provider": "azure", "repo": "repo-demo"}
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
	conf = filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{"gates":[{"name":"test","cmd":"true","hard":true}],"prTarget":"main","branchPrefix":"feature/","tracker":{"provider":"azure","repo":"repo-demo"}}`), 0o644)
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
