package reloj

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dockerDeTopes es un docker falso: anota cada llamada y contesta inspect con lo que se le diga.
func dockerDeTopes(t *testing.T, limites, falla string) (string, func() string) {
	t.Helper()
	dir := t.TempDir()
	log, bin := filepath.Join(dir, "log"), filepath.Join(dir, "docker")
	guion := `#!/bin/sh
echo "$*" >> "` + log + `"
case "$*" in
  *"` + falla + `"*) echo "no se puede"; exit 1 ;;
  "info "*) echo 12 ;;
  *NanoCpus*) echo "` + limites + `" ;;
  *HostConfig.Memory*) echo 2147483648 ;;
  *State.Status*) exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(guion), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, func() string { b, _ := os.ReadFile(log); return string(b) }
}

func TestCajaNuevaNaceConTechoDeCPUYProcesos(t *testing.T) {
	for _, c := range []struct {
		cpus, quiere string
		pids         int
	}{{"", "--cpus 10 --pids-limit 4096", 0}, {"3.5", "--cpus 3.5 --pids-limit 900", 900}} {
		bin, log := dockerDeTopes(t, "0 <nil>", "nunca")
		s := Spec{Nombre: "box-1", Imagen: "x", Worktree: "/w", MemoryMaxMB: 1200, MemoryHighMB: 1000}
		if err := (Docker{Bin: bin, CPUs: c.cpus, Pids: c.pids}).Crear(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(log(), c.quiere) {
			t.Fatalf("falta %q en:\n%s", c.quiere, log())
		}
	}
}

func TestCajaViejaRecibeSoloLosTechosQueLeFaltan(t *testing.T) {
	for limites, quiere := range map[string]string{
		"0 <nil>":               "update --cpus 10 --pids-limit 4096 box-1",
		"0 512":                 "update --cpus 10 box-1",
		"4000000000 0":          "update --pids-limit 4096 box-1",
		"4000000000 <no value>": "update --pids-limit 4096 box-1",
		"4000000000 512":        "",
	} {
		bin, log := dockerDeTopes(t, limites, "nunca")
		if _, err := (Docker{Bin: bin}).Aplicar("1", 2048, 0); err != nil {
			t.Fatal(err)
		}
		hay := strings.Contains(log(), "update --cpus") || strings.Contains(log(), "update --pids-limit")
		if quiere == "" && hay || quiere != "" && !strings.Contains(log(), quiere+"\n") {
			t.Fatalf("%s: quería %q en:\n%s", limites, quiere, log())
		}
	}
}

func TestTechoQueNoSePuedePonerAvisaYNoFrenaElGate(t *testing.T) {
	bin, _ := dockerDeTopes(t, "0 <nil>", "update --cpus")
	aviso := ""
	d := Docker{Bin: bin, Avisar: func(s string) { aviso = s }}
	if _, err := d.Aplicar("1", 2048, 0); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(aviso, "box-1 still has no CPU") {
		t.Fatalf("aviso = %q", aviso)
	}
}

func TestCPUsPorDefecto(t *testing.T) {
	for n, q := range map[int]string{1: "1", 2: "1", 4: "2", 12: "10"} {
		if v := CPUsPorDefecto(n); v != q {
			t.Errorf("%d núcleos: %s, quería %s", n, v, q)
		}
	}
}
