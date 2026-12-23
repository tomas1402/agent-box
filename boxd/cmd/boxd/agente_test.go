package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCLIDeAgentes(t *testing.T) {
	raiz := t.TempDir()
	bin := filepath.Join(raiz, "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "docker"), []byte(`#!/bin/sh
echo "$*" >> "$(dirname "$0")/log"
[ "$1" = run ] && { cat >/dev/null; echo '{"resumen":"ok","acciones":[{"tipo":"comentar","campos":{"ticket":"123","texto":"hola"}}]}'; }
exit 0
`), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	mandato := filepath.Join(raiz, "mandato.json")
	os.WriteFile(mandato, []byte(`{"proposito":"p","duenio":"d","venceEn":"`+time.Now().Add(48*time.Hour).Format(time.RFC3339)+`","cadenciaMin":5,
	 "turno":{"imagen":"img","cmd":["true"],"timeoutSec":30,"memMb":64,"cpus":1,"pids":32,"tmpMb":8},
	 "topes":{"turnosPorDia":5,"accionesPorTurno":2,"accionesPorDia":5,"fallosSeguidos":3,"eventosEnCola":5,"avisosPorDia":5},
	 "acciones":[{"tipo":"comentar","modo":"aprobar","porDia":5,"campos":["ticket","texto"],"identidad":["ticket"]}]}`), 0o644)
	ev := filepath.Join(raiz, "ev.json")
	os.WriteFile(ev, []byte(`{"ticket":"123"}`), 0o644)
	estado := filepath.Join(raiz, "estado")

	correr := func(args ...string) (int, map[string]any) {
		t.Helper()
		var out bytes.Buffer
		c := Ejecutar(append([]string{"--json", "--estado-dir", estado}, args...), &out, &bytes.Buffer{})
		return c, jsonDe(t, out.Bytes())
	}
	bien := func(args ...string) map[string]any {
		t.Helper()
		c, r := correr(args...)
		if c != 0 || r["ok"] != true {
			t.Fatal(args, c, r)
		}
		d, _ := r["datos"].(map[string]any)
		return d
	}
	codigoDe := func(args ...string) string {
		t.Helper()
		c, r := correr(args...)
		e, _ := r["error"].(map[string]any)
		if c == 0 || e == nil {
			t.Fatal(args, c, r)
		}
		return e["codigo"].(string)
	}
	noExiste := func() {
		t.Helper()
		if _, err := os.Stat(filepath.Join(estado, "agentes", "a", "estado.json")); !os.IsNotExist(err) {
			t.Fatal("sin --aplicar no escribe")
		}
	}

	if bien("agente", "alta", "--id", "a", "--mandato", mandato)["codigo"] != "seco" {
		t.Fatal("alta seca")
	}
	noExiste()
	bien("--aplicar", "agente", "alta", "--id", "a", "--mandato", mandato)
	bien("agente", "evento", "--id", "a", "--clave", "k1", "--archivo", ev)
	if bien("agente", "turno", "--id", "a")["codigo"] != "seco" || bien("agente", "tic")["codigo"] != "seco" || bien("agente", "baja", "--id", "a")["codigo"] != "seco" {
		t.Fatal("secos")
	}
	if codigoDe("--aplicar", "agente", "turno", "--id", "a") != "uso" || codigoDe("--aplicar", "agente", "tic") != "uso" {
		t.Fatal("turno y tic exigen --docker")
	}
	if _, err := os.Stat(filepath.Join(bin, "log")); err == nil {
		t.Fatal("nada de lo anterior llama a docker")
	}
	bien("--aplicar", "--docker", "agente", "turno", "--id", "a")
	v := bien("agente", "estado", "--id", "a")["agentes"].([]any)[0].(map[string]any)
	p := v["pendientes"].([]any)[0].(map[string]any)
	clave, hash := p["clave"].(string), p["hash"].(string)

	var humano bytes.Buffer
	Ejecutar([]string{"--estado-dir", estado, "agente", "estado", "--id", "a"}, &humano, &bytes.Buffer{})
	if !strings.Contains(humano.String(), "--accion "+clave+" --hash "+hash) {
		t.Fatal("la salida para personas trae con qué aprobar: " + humano.String())
	}
	if codigoDe("agente", "aprobar", "--id", "a", "--accion", clave, "--hash", "x", "--quien", "persona-a") != "hash_distinto" {
		t.Fatal("hash")
	}
	bien("agente", "aprobar", "--id", "a", "--accion", clave, "--hash", hash, "--quien", "persona-a")
	bien("agente", "frenar", "--id", "a", "--motivo", "pausa")
	if codigoDe("--aplicar", "--docker", "agente", "turno", "--id", "a") != "frenado" {
		t.Fatal("frenado")
	}
	bien("agente", "reanudar", "--id", "a", "--quien", "persona-a")
	bien("--aplicar", "--docker", "agente", "tic")
	if a := bien("agente", "auditoria", "--id", "a"); a["lineas"].(float64) < 8 || a["ultimoHash"] == "" {
		t.Fatal(a)
	}
	if x := bien("agente", "lista")["agentes"].([]any); len(x) != 1 {
		t.Fatal(x)
	}
	if x := bien("lista"); len(x["cajas"].([]any)) != 0 {
		t.Fatal("un agente no es un work item: ", x)
	}
	bien("--aplicar", "agente", "baja", "--id", "a")
	if codigoDe("agente", "estado", "--id", "nadie") != "agente_no_existe" || codigoDe("agente", "volar") != "uso" {
		t.Fatal("errores")
	}
	var m map[string]any
	b, _ := os.ReadFile(filepath.Join(estado, "agentes", "a", "auditoria.jsonl"))
	if json.Unmarshal(bytes.SplitN(b, []byte("\n"), 2)[0], &m) != nil || m["que"] != "alta" {
		t.Fatal("la auditoría queda tras la baja")
	}
}
