package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func jsonDe(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return m
}

func TestVersionDiceSusCapacidades(t *testing.T) {
	var out bytes.Buffer
	Ejecutar([]string{"--json", "version"}, &out, &bytes.Buffer{})
	if !strings.Contains(out.String(), `"capacidades":["preflight","fallo","capacidad","cola","enfriar","quemar","harness","quieta","agentes"]`) {
		t.Fatal(out.String())
	}
}

func TestLatidoTraeFalloCapacidadYCola(t *testing.T) {
	raiz := t.TempDir()
	wt := filepath.Join(raiz, "wt")
	os.MkdirAll(wt, 0o755)
	conf := filepath.Join(raiz, "harness.json")
	os.WriteFile(conf, []byte(`{
	  "gates": [{"name": "test", "cmd": "echo 'token=abc123secreto'; echo '  ● Pedido › rechaza sin cantidad'; echo 'Tests: 1 failed'; exit 1", "hard": true}],
	  "e2e": {"artifact": "e2e/report.json"},
	  "prTarget": "main",
	  "tracker": {"provider": "azure", "repo": "repo-demo"}
	}`), 0o644)
	estado := filepath.Join(raiz, "estado")
	base := []string{"--json", "--estado-dir", estado}
	if c := Ejecutar(append(base, "--aplicar", "caja", "alta", "--wi", "55", "--worktree", wt, "--config", conf, "--sin-preflight"), &bytes.Buffer{}, &bytes.Buffer{}); c != 0 {
		t.Fatal(c)
	}
	if c := Ejecutar(append(base, "paso", "--wi", "55", "--gate", "test"), &bytes.Buffer{}, &bytes.Buffer{}); c == 0 {
		t.Fatal("el gate rojo sale distinto de cero")
	}
	// Un ticket vivo en la cola del nodo (este mismo proceso).
	cola := filepath.Join(estado, "capacidad", "cola")
	os.MkdirAll(cola, 0o755)
	os.WriteFile(filepath.Join(cola, "00000000000000000001__55__1.json"),
		[]byte(fmt.Sprintf(`{"wi":"55","gate":"test","necesitaMb":5000,"pid":%d,"desde":"2026-11-19T10:00:00Z","motivo":"memoria: pide 4,9 GB y hay 2,0 GB libres"}`, os.Getpid())), 0o644)
	var out bytes.Buffer
	if c := Ejecutar(append(base, "latido"), &out, &bytes.Buffer{}); c != 0 {
		t.Fatal(out.String())
	}
	d := jsonDe(t, out.Bytes())["datos"].(map[string]any)
	capac := d["capacidad"].(map[string]any)
	for _, k := range []string{"memTotalMb", "memDisponibleMb", "reservadoMb", "gatesCorriendo", "cola"} {
		if _, ok := capac[k]; !ok {
			t.Fatalf("falta capacidad.%s: %v", k, capac)
		}
	}
	if capac["cola"].(float64) != 1 {
		t.Fatalf("%v", capac)
	}
	caja := d["cajas"].([]any)[0].(map[string]any)
	f := caja["fallo"].(map[string]any)
	if f["gate"] != "test" || f["causa"] != "codigo" || f["diagnostico"] != "Falló 1 test: Pedido › rechaza sin cantidad" || f["exit"].(float64) != 1 {
		t.Fatalf("%v", f)
	}
	if s := f["salida"].(string); strings.Contains(s, "abc123secreto") || !strings.Contains(s, "rechaza sin cantidad") {
		t.Fatalf("salida %q", s)
	}
	for _, k := range []string{"duracionMs", "ts", "reintentos"} {
		if _, ok := f[k]; !ok {
			t.Fatalf("falta fallo.%s", k)
		}
	}
	c := caja["cola"].(map[string]any)
	if c["posicion"].(float64) != 1 || !strings.HasPrefix(c["motivo"].(string), "memoria") {
		t.Fatalf("%v", c)
	}
	// Los campos nuevos no aparecen vacíos: enfriada, quemada.
	if _, ok := caja["enfriada"]; ok {
		t.Fatal("enfriada en falso no se manda")
	}
}

func TestQuemarPorCLIEsEnsayoSinAplicar(t *testing.T) {
	raiz := t.TempDir()
	estado := filepath.Join(raiz, "estado")
	base := []string{"--json", "--estado-dir", estado}
	var out bytes.Buffer
	if c := Ejecutar(append(base, "quemar"), &out, &bytes.Buffer{}); c == 0 || !strings.Contains(out.String(), "quemar --wi ID | quemar --cerradas") {
		t.Fatal(out.String())
	}
	out.Reset()
	if c := Ejecutar(append(base, "--aplicar", "quemar", "--cerradas"), &out, &bytes.Buffer{}); c == 0 || !strings.Contains(out.String(), "exige --docker") {
		t.Fatal(out.String())
	}
	out.Reset()
	// Sin raíz configurada y sin box.env: no borra nada, lo dice.
	os.MkdirAll(estado, 0o755)
	os.WriteFile(filepath.Join(estado, "8.json"), []byte(`{"id":"8","fase":"cerrado","worktree":"/tmp/x","tracker":{}}`), 0o644)
	if c := Ejecutar(append(base, "quemar", "--cerradas"), &out, &bytes.Buffer{}); c != 0 || !strings.Contains(out.String(), `"codigo":"sin_raiz"`) {
		t.Fatal(out.String())
	}
}

func TestEnfriarYRetomarExigenDocker(t *testing.T) {
	for _, v := range []string{"enfriar", "retomar"} {
		var out bytes.Buffer
		if c := Ejecutar([]string{"--json", "--estado-dir", t.TempDir(), v}, &out, &bytes.Buffer{}); c == 0 || !strings.Contains(out.String(), "exige --docker") {
			t.Fatal(v, out.String())
		}
	}
}

func TestHarnessYListaQuietas(t *testing.T) {
	raiz := t.TempDir()
	wt := filepath.Join(raiz, "wt")
	os.MkdirAll(wt, 0o755)
	conf := filepath.Join(raiz, "harness.json")
	cfg := func(mem string) {
		os.WriteFile(conf, []byte(`{"gates": [{"name": "e2e", "cmd": "true", "hard": true`+mem+`}],
		  "prTarget": "main", "tracker": {"provider": "ninguno", "repo": "api"}}`), 0o644)
	}
	cfg("")
	estado := filepath.Join(raiz, "estado")
	base := []string{"--json", "--estado-dir", estado}
	var out bytes.Buffer
	if c := Ejecutar(append(base, "--aplicar", "caja", "alta", "--wi", "77", "--worktree", wt, "--config", conf, "--sin-preflight"), &out, &bytes.Buffer{}); c != 0 {
		t.Fatalf("alta %d %s", c, out.String())
	}
	// El harness cambia: sin --aplicar se ve la diferencia, con --aplicar llega a la caja viva.
	cfg(`, "memMb": 4096`)
	out.Reset()
	if c := Ejecutar(append(base, "harness", "--wi", "77", "--config", conf), &out, &bytes.Buffer{}); c != 0 || !strings.Contains(out.String(), `"aplicado":false`) || !strings.Contains(out.String(), `"despues":"4096"`) {
		t.Fatalf("%d %s", c, out.String())
	}
	out.Reset()
	if c := Ejecutar(append(base, "--aplicar", "harness", "--wi", "77", "--config", conf), &out, &bytes.Buffer{}); c != 0 || !strings.Contains(out.String(), `"aplicado":true`) {
		t.Fatalf("%d %s", c, out.String())
	}
	b, _ := os.ReadFile(filepath.Join(estado, "77.json"))
	if !strings.Contains(string(b), `"memMb": 4096`) {
		t.Fatalf("la caja no tomó el memMb: %s", b)
	}
	// lista marca las cajas quietas hace N días y no borra nada. El alta es de recién: con el
	// umbral por defecto no está quieta.
	out.Reset()
	Ejecutar(append(base, "lista"), &out, &bytes.Buffer{})
	if strings.Contains(out.String(), "quietaDias") {
		t.Fatal(out.String())
	}
	viejo := strings.Replace(string(b), time.Now().Format("2006-01-02"), "2020-01-02", -1)
	os.WriteFile(filepath.Join(estado, "77.json"), []byte(viejo), 0o644)
	out.Reset()
	Ejecutar(append(base, "lista"), &out, &bytes.Buffer{})
	if !strings.Contains(out.String(), `"quietaDias":`) {
		t.Fatal(out.String())
	}
	out.Reset()
	Ejecutar(append(base, "lista", "--quieta-dias", "0"), &out, &bytes.Buffer{})
	if strings.Contains(out.String(), "quietaDias") {
		t.Fatal("con 0 no se marca:", out.String())
	}
	out.Reset()
	Ejecutar([]string{"--estado-dir", estado, "lista"}, &out, &bytes.Buffer{})
	if !strings.Contains(out.String(), "quieta hace") {
		t.Fatal(out.String())
	}
	if _, err := os.Stat(filepath.Join(estado, "77.json")); err != nil {
		t.Fatal("lista no borra nada")
	}
}
