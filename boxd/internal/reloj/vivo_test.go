package reloj

import (
	"context"
	"strings"
	"testing"
	"time"
)

type resultado struct {
	exit int
	cola string
}

// secuencia devuelve un resultado por corrida, en orden; el último se repite.
type secuencia struct {
	rs []resultado
	n  int
}

func (s *secuencia) Run(context.Context, string, string, string) (int, string, error) {
	r := s.rs[minInt(s.n, len(s.rs)-1)]
	s.n++
	return r.exit, r.cola, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

type memAnotada struct{ maxes []int }

func (m *memAnotada) Aplicar(_ string, maxMB, _ int) (bool, error) {
	m.maxes = append(m.maxes, maxMB)
	return false, nil
}

type sensorPico struct {
	uso      int
	ooms     []int
	consulta int
}

func (s *sensorPico) UsoMB(context.Context, string) (int, bool) { return s.uso, true }
func (s *sensorPico) OOMKills(context.Context, string) (int, bool) {
	n := s.ooms[minInt(s.consulta, len(s.ooms)-1)]
	s.consulta++
	return n, true
}

const cfgConMem = `{
  "gates": [{"name": "test", "cmd": "jest", "hard": true}],
  "e2e": {"artifact": "e2e/report.json"},
  "prTarget": "main",
  "tracker": {"provider": "ninguno", "repo": "api"}
}`

func robustez(t *testing.T, s Sensor) *Robustez {
	disp := 12000
	n := nodoDePrueba(t, &disp, map[int]bool{4242: true})
	n.Pid = 4242
	return &Robustez{Nodo: &n, Sensor: s, Picos: Picos{Dir: t.TempDir()}, BurstMB: 4096, PisoMB: 1200, TopeMB: 14000, Reintentar: true, Muestreo: time.Millisecond}
}

func TestMemoriaSeReintentaConMasYAprendeElPico(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{137, "Killed"}, {0, "ok"}}}
	mem := &memAnotada{}
	sen := &sensorPico{uso: 3000, ooms: []int{0}}
	rob := robustez(t, sen)
	inf, err := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, mem)
	if err != nil || inf.Gates[0].Exit != 0 || run.n != 2 {
		t.Fatalf("%v %+v corridas=%d", err, inf, run.n)
	}
	// 4096 la primera; la segunda el doble.
	// Y al final PasoCon la deja en el techo de edición.
	if len(mem.maxes) != 3 || mem.maxes[0] != 4096 || mem.maxes[1] != 8192 || mem.maxes[2] != 1200 {
		t.Fatalf("techos %v", mem.maxes)
	}
	w, _ := st.Load("123")
	if w.Fallo != nil {
		t.Fatalf("un reintento verde no deja fallo: %+v", w.Fallo)
	}
	if !hayEvento(w, "reintento", CausaMemoria) || !hayEvento(w, "reintento", "verde") {
		t.Fatalf("%+v", w.Eventos)
	}
	if p := rob.Picos.Leer(w, "test"); p != 3000 {
		t.Fatalf("pico aprendido %d", p)
	}
}

func TestMemoriaDosVecesEscalaConDiagnostico(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{1, "algo"}}}
	// El cgroup ve un oom_kill en cada corrida.
	sen := &sensorPico{uso: 5000, ooms: []int{0, 1, 1, 2}}
	inf, err := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), robustez(t, sen), &memAnotada{})
	if err != nil || inf.Gates[0].Exit != 1 || run.n != 2 {
		t.Fatalf("%v %+v corridas=%d", err, inf, run.n)
	}
	w, _ := st.Load("123")
	f := w.Fallo
	if f == nil || f.Causa != CausaMemoria || f.Reintentos != 1 || !f.Escalado || f.PicoMB != 5000 {
		t.Fatalf("%+v", f)
	}
	if !strings.HasPrefix(f.Diagnostico, "oom (gate test, limit 8192 MB): the box cgroup counted an oom_kill during the gate. It is the second time") || f.PedidoMB != 8192 {
		t.Fatal(f.Diagnostico)
	}
	if w.Fase == Escalado {
		t.Fatal("el fallo no cambia la fase del WI")
	}
}

func TestCodigoNoSeReintentaYNombraLosTests(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	salida := strings.Repeat("ruido\n", 200) + "  ● Pedido › rechaza sin cantidad\n  ● Pedido › calcula el total\nTests: 2 failed\n"
	run := &secuencia{rs: []resultado{{1, salida}}}
	if _, err := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), robustez(t, &sensorPico{ooms: []int{0}}), nil); err != nil {
		t.Fatal(err)
	}
	w, _ := st.Load("123")
	f := w.Fallo
	if run.n != 1 || f == nil || f.Causa != CausaCodigo || !f.Escalado || f.Reintentos != 0 || f.Corrida != "paso" {
		t.Fatalf("corridas=%d %+v", run.n, f)
	}
	if f.Diagnostico != "2 tests failed: Pedido › rechaza sin cantidad, Pedido › calcula el total" {
		t.Fatal(f.Diagnostico)
	}
	if n := strings.Count(f.Salida, "\n") + 1; n != LineasFallo {
		t.Fatalf("salida de %d líneas", n)
	}
	// Cuando el gate pasa, el fallo se borra.
	verde := &secuencia{rs: []resultado{{0, "ok"}}}
	PasoCon(context.Background(), st, "123", "test", verde, nil, ahoraFijo(), nil, nil)
	if w, _ := st.Load("123"); w.Fallo != nil {
		t.Fatalf("%+v", w.Fallo)
	}
}

func TestSinRobustezIgualDejaElFalloPeroNoReintenta(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{124, "x\n[boxd] the gate exceeded its time limit and was cut off"}}}
	Paso(context.Background(), st, "123", "test", run, nil, ahoraFijo())
	w, _ := st.Load("123")
	// Un timeout no se reintenta nunca: no se arregla solo.
	if run.n != 1 || w.Fallo == nil || w.Fallo.Causa != CausaTimeout || !w.Fallo.Escalado {
		t.Fatalf("corridas=%d %+v", run.n, w.Fallo)
	}
}

func TestPreexistenteNoEsFallo(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	w, _ := st.Load("123")
	w.Baseline = map[string]int{"test": 1}
	st.Save(w)
	run := &secuencia{rs: []resultado{{1, "Killed"}}}
	PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), robustez(t, &sensorPico{ooms: []int{0}}), nil)
	w, _ = st.Load("123")
	if run.n != 1 || w.Fallo != nil {
		t.Fatalf("corridas=%d %+v", run.n, w.Fallo)
	}
}

func TestPublicarConRobustezNoPideElPresupuestoViejo(t *testing.T) {
	st, wt := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{0, "ok"}}}
	mem := &memAnotada{}
	// Vivas que con el presupuesto viejo no dejan lugar: con memoria real entra igual.
	vivas := []CajaViva{{ID: "a", MaxMB: 6000}, {ID: "b", MaxMB: 6000}}
	inf, err := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Vivas: vivas,
		Runner: run, Sonda: SondaVacia{}, Mem: mem, Ahora: ahoraFijo, Robustez: robustez(t, &sensorPico{ooms: []int{0}})})
	if err != nil || inf.Codigo == "presupuesto" {
		t.Fatalf("%v %+v", err, inf)
	}
	if !inf.Memoria.Subio || inf.Memoria.BurstMB != 4096 || !inf.Memoria.Bajo {
		t.Fatalf("%+v techos %v", inf.Memoria, mem.maxes)
	}
	_ = wt
}

func hayEvento(w WI, que, valor string) bool {
	for _, e := range w.Eventos {
		if e.Que == que && e.Valor == valor {
			return true
		}
	}
	return false
}
