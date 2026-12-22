package reloj

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHarnessSeAplicaAUnaCajaViva(t *testing.T) {
	st, wt := preparar(t, cfgConMem)
	nuevo := filepath.Join(t.TempDir(), "harness.json")
	os.WriteFile(nuevo, []byte(`{
  "gates": [{"name": "test", "cmd": "jest --runInBand", "hard": false, "memMb": 4096, "timeoutSec": 60},
            {"name": "e2e", "cmd": "playwright test", "hard": true}],
  "prTarget": "otra", "tracker": {"provider": "ninguno", "repo": "api"}}`), 0o644)

	// Sin aplicar: la diferencia, y el estado igual.
	r, err := AplicarHarness(st, "123", nuevo, false, ahoraFijo())
	if err != nil || r.Aplicado || len(r.Cambios) != 2 || r.Hash == "" {
		t.Fatalf("%v %+v", err, r)
	}
	if w, _ := st.Load("123"); w.Gates[0].Cmd != "jest" || w.Gates[0].MemMB != 0 {
		t.Fatalf("en seco no cambia nada: %+v", w.Gates)
	}
	r, err = AplicarHarness(st, "123", nuevo, true, ahoraFijo())
	if err != nil || !r.Aplicado {
		t.Fatalf("%v %+v", err, r)
	}
	w, _ := st.Load("123")
	g := w.Gates[0]
	// Solo cmd y memMb. hard, timeoutSec, gates nuevos y el destino del PR no se tocan.
	if len(w.Gates) != 1 || g.Cmd != "jest --runInBand" || g.MemMB != 4096 || !g.Hard || g.TimeoutSec != 0 || w.PRTarget != "main" {
		t.Fatalf("%+v prTarget=%s", w.Gates, w.PRTarget)
	}
	if len(r.NoTocado) != 3 || !hayEvento(w, "harness", r.Hash) {
		t.Fatalf("%q %+v", r.NoTocado, w.Eventos)
	}
	// El próximo gate ya pide lo nuevo.
	if n := Necesidad(w, "test", 2048, 1200, Picos{}); n != 4096 {
		t.Fatal(n)
	}

	// Un harness adentro del worktree lo puede haber escrito el agente.
	adentro := filepath.Join(wt, "harness.json")
	os.WriteFile(adentro, []byte(cfgConMem), 0o644)
	if _, err := AplicarHarness(st, "123", adentro, true, ahoraFijo()); err == nil || err.(*Error).Codigo != "harness_en_worktree" {
		t.Fatal(err)
	}
	enlace := filepath.Join(t.TempDir(), "enlace.json")
	if os.Symlink(adentro, enlace) == nil {
		if _, err := AplicarHarness(st, "123", enlace, true, ahoraFijo()); err == nil || err.(*Error).Codigo != "harness_en_worktree" {
			t.Fatal("un symlink al worktree también se niega:", err)
		}
	}
	// Con un gate corriendo no se toca.
	soltar, _, _ := st.Trabar("123", false)
	if _, err := AplicarHarness(st, "123", nuevo, true, ahoraFijo()); err == nil || err.(*Error).Codigo != "en_curso" {
		t.Fatal(err)
	}
	soltar()
}

func TestDiasQuieta(t *testing.T) {
	ahora := ahoraFijo()
	hace := func(d time.Duration) string { return ahora.Add(-d).Format(time.RFC3339) }
	w := WI{ID: "1", Fase: Trabajando, Eventos: []Evento{{TS: hace(9 * 24 * time.Hour), Que: "fase", Valor: "trabajando"}}}
	if d := DiasQuieta(w, ahora); d != 9 {
		t.Fatal(d)
	}
	// Enfriarla o pasar a inactiva no es actividad.
	w.Eventos = append(w.Eventos, Evento{TS: hace(time.Hour), Que: "enfriar", Valor: "parada"})
	if d := DiasQuieta(w, ahora); d != 9 {
		t.Fatal(d)
	}
	w.Eventos = append(w.Eventos, Evento{TS: hace(2 * time.Hour), Que: "corrida", Valor: "paso"})
	if d := DiasQuieta(w, ahora); d != 0 {
		t.Fatal(d)
	}
	// Terminada, quemada o sin datos: no se marca.
	for _, x := range []WI{{Fase: Listo, Actualizado: hace(900 * time.Hour)}, {Fase: Cerrado, Actualizado: hace(900 * time.Hour)},
		{Fase: Trabajando, Quemada: true, Actualizado: hace(900 * time.Hour)}, {Fase: Trabajando}} {
		if d := DiasQuieta(x, ahora); d != 0 {
			t.Fatalf("%+v: %d", x, d)
		}
	}
	// Sin eventos, vale la última vez que se guardó.
	if d := DiasQuieta(WI{Fase: Admitido, Actualizado: hace(72 * time.Hour)}, ahora); d != 3 {
		t.Fatal(d)
	}
}

// 1: el rojo de la base era del comando viejo.
func TestHarnessCambiarElCmdInvalidaSuBase(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	w, _ := st.Load("123")
	w.Baseline = map[string]int{"test": 1, "otro": 2}
	st.Save(w)
	nuevo := filepath.Join(t.TempDir(), "h.json")
	os.WriteFile(nuevo, []byte(`{"gates": [{"name": "test", "cmd": "exit 1", "hard": true}], "tracker": {"provider": "ninguno", "repo": "api"}}`), 0o644)
	r, err := AplicarHarness(st, "123", nuevo, true, ahoraFijo())
	if err != nil || !r.Aplicado {
		t.Fatalf("%v %+v", err, r)
	}
	w, _ = st.Load("123")
	if _, queda := w.Baseline["test"]; queda || w.Baseline["otro"] != 2 {
		t.Fatalf("base %v", w.Baseline)
	}
	// El comando nuevo sale con el mismo exit que tenía la base: ya no se excusa.
	inf, _ := Paso(context.Background(), st, "123", "test", &secuencia{rs: []resultado{{1, "x"}}}, nil, ahoraFijo())
	if inf.Gates[0].Preexisting {
		t.Fatal("la base vieja excusó al comando nuevo")
	}
	// Cambiar solo memMb no toca la base.
	w.Baseline = map[string]int{"test": 1}
	st.Save(w)
	os.WriteFile(nuevo, []byte(`{"gates": [{"name": "test", "cmd": "exit 1", "hard": true, "memMb": 2048}], "tracker": {"provider": "ninguno", "repo": "api"}}`), 0o644)
	AplicarHarness(st, "123", nuevo, true, ahoraFijo())
	if w, _ = st.Load("123"); w.Baseline["test"] != 1 || w.Gates[0].MemMB != 2048 {
		t.Fatalf("%v %+v", w.Baseline, w.Gates)
	}
}

// 8: el hash anotado y los gates aplicados salen de la misma lectura.
func TestHarnessLeeElArchivoUnaSolaVez(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	v1 := `{"gates": [{"name": "test", "cmd": "uno", "hard": true}], "tracker": {"provider": "ninguno", "repo": "api"}}`
	v2 := `{"gates": [{"name": "test", "cmd": "dos", "hard": true}], "tracker": {"provider": "ninguno", "repo": "api"}}`
	ruta := filepath.Join(t.TempDir(), "h.json")
	os.WriteFile(ruta, []byte(v1), 0o644)
	lecturas := 0
	defer func() { leerArchivo = os.ReadFile }()
	leerArchivo = func(string) ([]byte, error) {
		lecturas++
		if lecturas == 1 {
			return []byte(v1), nil
		}
		return []byte(v2), nil // alguien lo cambió entre una lectura y la otra
	}
	if _, err := AplicarHarness(st, "123", ruta, true, ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	w, _ := st.Load("123")
	if lecturas != 1 || w.Gates[0].Cmd != "uno" {
		t.Fatalf("lecturas=%d cmd=%q", lecturas, w.Gates[0].Cmd)
	}
}
