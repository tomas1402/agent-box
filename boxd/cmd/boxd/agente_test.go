package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCLIDeAgentes(t *testing.T) {
	raiz := t.TempDir()
	bin := filepath.Join(raiz, "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "docker"), []byte(`#!/bin/sh
echo "$*" >> "$(dirname "$0")/log"
[ "$1" = image ] && echo "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa null"
[ "$1" = run ] && { cat >/dev/null; echo '{"resumen":"ok","acciones":[{"tipo":"comentar","campos":{"ticket":"123","texto":"hola\\nfalso"}}]}'; }
exit 0
`), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	mandato := filepath.Join(raiz, "mandato.json")
	os.WriteFile(mandato, []byte(`{"proposito":"p","duenio":"d","venceEn":"`+time.Now().Add(48*time.Hour).Format(time.RFC3339)+`","cadenciaMin":5,
	 "turno":{"imagen":"img","cmd":["true"],"timeoutSec":30,"memMb":64,"cpus":1,"pids":32,"tmpMb":8},
	 "topes":{"turnosPorDia":5,"accionesPorTurno":2,"accionesPorDia":5,"fallosSeguidos":3,"eventosEnCola":5,"avisosPorDia":5,"rechazosPorDia":5},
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
	if codigoDe("--aplicar", "agente", "alta", "--id", "a", "--mandato", mandato) != "uso" {
		t.Fatal("el alta resuelve la imagen: exige --docker")
	}
	noExiste()
	bien("--aplicar", "--docker", "agente", "alta", "--id", "a", "--mandato", mandato)
	bien("agente", "evento", "--id", "a", "--clave", "k1", "--archivo", ev)
	if bien("agente", "turno", "--id", "a")["codigo"] != "seco" || bien("agente", "tic")["codigo"] != "seco" || bien("agente", "baja", "--id", "a")["codigo"] != "seco" {
		t.Fatal("secos")
	}
	if codigoDe("--aplicar", "agente", "turno", "--id", "a") != "uso" || codigoDe("--aplicar", "agente", "tic") != "uso" {
		t.Fatal("turno y tic exigen --docker")
	}
	if x, _ := os.ReadFile(filepath.Join(bin, "log")); strings.Count(string(x), "\n") != 1 || !strings.HasPrefix(string(x), "image inspect ") {
		t.Fatal("fuera de resolver la imagen en el alta, nada llama a docker: " + string(x))
	}
	bien("--aplicar", "--docker", "agente", "turno", "--id", "a")
	v := bien("agente", "estado", "--id", "a")["agentes"].([]any)[0].(map[string]any)
	p := v["pendientes"].([]any)[0].(map[string]any)
	clave, hash := p["clave"].(string), p["hash"].(string)

	var humano bytes.Buffer
	Ejecutar([]string{"--estado-dir", estado, "agente", "estado", "--id", "a"}, &humano, &bytes.Buffer{})
	if !strings.Contains(humano.String(), `"texto": "hola\nfalso"`) {
		t.Fatal("el texto del agente va entre comillas y escapado: " + humano.String())
	}
	if x := bien("agente", "auditoria", "--id", "a", "--ultimas", "2"); len(x["entradas"].([]any)) != 2 || x["lineas"].(float64) <= 2 {
		t.Fatal(x)
	}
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
	if codigoDe("--aplicar", "agente", "baja", "--id", "a") != "uso" {
		t.Fatal("la baja corta contenedores: exige --docker")
	}
	bien("--aplicar", "--docker", "agente", "baja", "--id", "a")
	if codigoDe("agente", "estado", "--id", "nadie") != "agente_no_existe" || codigoDe("agente", "volar") != "uso" {
		t.Fatal("errores")
	}
	var m map[string]any
	b, _ := os.ReadFile(filepath.Join(estado, "agentes", "a", "auditoria.jsonl"))
	if json.Unmarshal(bytes.SplitN(b, []byte("\n"), 2)[0], &m) != nil || m["que"] != "alta" {
		t.Fatal("la auditoría queda tras la baja")
	}
}

// Un boxd matado con SIGKILL a mitad de un turno: la pasada siguiente borra el contenedor que
// quedó, cuenta el turno como fallido y consumido, y el evento sigue en la cola.
func TestBoxdMatadoAMitadDeTurno(t *testing.T) {
	raiz := t.TempDir()
	bin := filepath.Join(raiz, "bin")
	os.MkdirAll(bin, 0o755)
	// El "contenedor" sigue vivo mientras figure en vivos, muera o no quien lo lanzó.
	os.WriteFile(filepath.Join(bin, "docker"), []byte(`#!/bin/sh
D=$(dirname "$0")
echo "$*" >> "$D/log"
case "$1" in
image) echo "sha256:`+strings.Repeat("a", 64)+` null" ;;
ps) cat "$D/vivos" 2>/dev/null ;;
rm) grep -vxF -- "$4" "$D/vivos" > "$D/v2"; mv "$D/v2" "$D/vivos" ;;
run)
  cat >/dev/null
  if [ -e "$D/colgar" ]; then
    echo "$5" >> "$D/vivos"
    while grep -qxF -- "$5" "$D/vivos"; do sleep 0.05; done
    exit 137
  fi
  echo '{"resumen":"ok","acciones":[]}' ;;
esac
exit 0
`), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	mandato := filepath.Join(raiz, "mandato.json")
	os.WriteFile(mandato, []byte(`{"proposito":"p","duenio":"d","venceEn":"`+time.Now().Add(48*time.Hour).Format(time.RFC3339)+`","cadenciaMin":5,
	 "turno":{"imagen":"img","cmd":["true"],"timeoutSec":60,"memMb":64,"cpus":1,"pids":32,"tmpMb":8},
	 "topes":{"turnosPorDia":5,"accionesPorTurno":2,"accionesPorDia":5,"fallosSeguidos":3,"eventosEnCola":5,"avisosPorDia":5,"rechazosPorDia":5},
	 "acciones":[{"tipo":"comentar","modo":"aprobar","porDia":5,"campos":["ticket"],"identidad":["ticket"]}]}`), 0o644)
	ev := filepath.Join(raiz, "ev.json")
	os.WriteFile(ev, []byte(`{}`), 0o644)
	estado := filepath.Join(raiz, "estado")
	base := []string{"--json", "--estado-dir", estado, "--docker", "--aplicar", "agente"}
	boxd := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if c := Ejecutar(append(append([]string{}, base...), args...), &out, &bytes.Buffer{}); c != 0 {
			t.Fatal(args, out.String())
		}
		return out.String()
	}
	boxd("alta", "--id", "a", "--mandato", mandato)
	boxd("evento", "--id", "a", "--clave", "k", "--archivo", ev)

	os.WriteFile(filepath.Join(bin, "colgar"), nil, 0o644)
	hijo := exec.Command(os.Args[0], append(append([]string{}, base...), "turno", "--id", "a")...)
	hijo.Env = append(os.Environ(), "BOXD_HIJO=1")
	if err := hijo.Start(); err != nil {
		t.Fatal(err)
	}
	defer hijo.Process.Kill()
	vivos := func() string {
		x, _ := os.ReadFile(filepath.Join(bin, "vivos"))
		return strings.TrimSpace(string(x))
	}
	for i := 0; vivos() != "turno-a-1"; i++ {
		if i > 500 {
			t.Fatal("el turno no arrancó")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := hijo.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err := hijo.Wait(); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatal("tenía que morir por la señal: ", err)
	}
	if vivos() != "turno-a-1" {
		t.Fatal("el contenedor sobrevive a boxd")
	}
	os.Remove(filepath.Join(bin, "colgar"))

	boxd("tic")
	aud, _ := os.ReadFile(filepath.Join(estado, "agentes", "a", "auditoria.jsonl"))
	var e struct {
		FallosSeguidos int
		Turnos         int
		EnCurso        any
		Hoy            struct{ Turnos, Fallidos int }
	}
	x, _ := os.ReadFile(filepath.Join(estado, "agentes", "a", "estado.json"))
	json.Unmarshal(x, &e)
	log, _ := os.ReadFile(filepath.Join(bin, "log"))
	if vivos() != "" || !strings.Contains(string(log), "rm -f -v turno-a-1\n") ||
		!strings.Contains(string(aud), `"que":"turno_interrumpido"`) || e.EnCurso != nil {
		t.Fatal(string(aud), string(log))
	}
	// El tic recuperó y en la misma pasada reintentó el evento, que ahora sale bien.
	if e.Turnos != 2 || e.Hoy.Turnos != 2 || e.Hoy.Fallidos != 1 || e.FallosSeguidos != 0 {
		t.Fatalf("%+v", e)
	}
	boxd("auditoria", "--id", "a", "--ultimas", "1")
}
