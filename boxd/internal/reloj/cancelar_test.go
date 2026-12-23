package reloj

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Told to stop, boxd kills the gate inside the box before leaving, not only the docker client.
func TestToldToStopKillsTheGateInTheBox(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dk, _ := dockerDeMentira(t, "running false 0")
	wt := t.TempDir()
	child := filepath.Join(wt, "child.pid")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 100; i++ {
			if b, _ := os.ReadFile(child); len(b) > 0 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		cancel()
	}()
	exit, out, err := EnCaja{Docker: dk, ID: "9"}.Run(ctx, wt, "test", "sleep 300 & echo $! > "+child+"; sleep 300")
	if err != nil || exit != exitCanceled || !strings.Contains(out, "stopped by request: the processes of the gate ended") {
		t.Fatalf("%v exit=%d %s", err, exit, out)
	}
	b, _ := os.ReadFile(child)
	var pid int
	fmt.Sscan(string(b), &pid)
	if pid <= 1 || !muerto(pid) {
		t.Fatalf("%d is still alive", pid)
	}
}

// cancelRunner is told to stop in the middle of its first gate.
type cancelRunner struct {
	cancel context.CancelFunc
	n      int
}

func (c *cancelRunner) Run(context.Context, string, string, string) (int, string, error) {
	c.n++
	c.cancel()
	return exitCanceled, "half a suite", nil
}

func TestStepToldToStopLearnsNothingAndLowersTheBox(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	ctx, cancel := context.WithCancel(context.Background())
	rob := robustez(t, &sensorPico{uso: 3000, ooms: []int{0}})
	rob.Nodo.Dir = t.TempDir()
	rob.Nodo.Mem = func() (int, int, error) { return 16000, 15000, nil }
	mem, run := &memAnotada{}, &cancelRunner{cancel: cancel}
	inf, err := PasoCon(ctx, st, "123", "test", run, nil, ahoraFijo(), rob, mem)
	w, _ := st.Load("123")
	if err != nil || run.n != 1 || inf.Gates[0].Exit != exitCanceled || w.Fallo == nil || w.Fallo.Causa != CausaCancelada {
		t.Fatalf("%v runs=%d %+v %+v", err, run.n, inf.Gates, w.Fallo)
	}
	if a := rob.Picos.Entrada(w, "test"); a != (Aprendido{}) || w.Raised || mem.maxes[len(mem.maxes)-1] != rob.PisoMB || len(rob.Nodo.leer("corriendo")) != 0 {
		t.Fatalf("%+v %v", a, mem.maxes)
	}
}

// leftCaja has a gate left running by a boxd that died.
type leftCaja struct {
	cajaFalsa
	left    map[string]int
	ceiling []int
}

func (l *leftCaja) StopLeftGates(_ context.Context, id string) (int, error) {
	n := l.left[id]
	delete(l.left, id)
	return n, nil
}
func (l *leftCaja) Aplicar(_ string, max, _ int) (bool, error) {
	l.ceiling = append(l.ceiling, max)
	return false, nil
}

func TestCoolStopsGatesLeftByADeadBoxd(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	c := &leftCaja{cajaFalsa: cajaFalsa{estados: map[string]string{"123": "running"}, procs: map[string][]string{"123": {"node jest"}}}, left: map[string]int{"123": 1}}
	e := Enfriador{Docker: c, Umbral: time.Hour, EditMB: 1200, Ahora: ahoraFijo}
	// Without --apply nothing is touched.
	if _, err := e.Barrer(context.Background(), st, false, ""); err != nil || c.left["123"] != 1 {
		t.Fatalf("%v %+v", err, c.left)
	}
	// With a boxd on it (lock taken), it is that boxd's gate.
	release, _, _ := st.Trabar("123", false)
	if _, err := e.Barrer(context.Background(), st, true, ""); err != nil || c.left["123"] != 1 {
		t.Fatalf("%v %+v", err, c.left)
	}
	release()
	rs, err := e.Barrer(context.Background(), st, true, "")
	w, _ := st.Load("123")
	// The suite that boxd left ended by itself: only the raised ceiling remains.
	w.Raised = true
	if err := st.Save(w); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Barrer(context.Background(), st, true, ""); err != nil || len(c.ceiling) != 2 {
		t.Fatalf("%v %v", err, c.ceiling)
	}
	if w, _ = st.Load("123"); w.Raised {
		t.Fatal("still marked as raised")
	}
	if err != nil || len(c.ceiling) != 2 || c.ceiling[0] != 1200 || rs[0].Enfriada || !hayEvento(w, "gate", "left_running") {
		t.Fatalf("%v %v %+v", err, c.ceiling, rs)
	}
}

// cancelPush is told to stop in the middle of the push.
type cancelPush struct {
	*Registro
	cancel context.CancelFunc
}

func (c cancelPush) Empujar(ctx context.Context, _ Empuje) error {
	c.cancel()
	return ctx.Err()
}

// Told to stop while pushing, three times over: it is not a failed publish and does not escalate.
func TestPublishToldToStopWhilePushingDoesNotEscalate(t *testing.T) {
	st, _ := preparar(t, cfgBueno)
	for i := 0; i < 3; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		reg := &Registro{}
		inf, err := Publicar(ctx, st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Mem: &memFake{}, Sonda: SondaVacia{}, Salida: cancelPush{reg, cancel}})
		w, _ := st.Load("123")
		if err != nil || inf.Codigo != CausaCancelada || w.FallosSeguidos != 0 || w.Fase == Escalado || len(reg.Llamadas) != 0 {
			t.Fatalf("%d: %v %+v fails=%d %s %v", i, err, inf, w.FallosSeguidos, w.Fase, reg.Llamadas)
		}
	}
}

// Told to stop between gates, nothing goes outside.
func TestPublishToldToStopInAGateWritesNothingOutside(t *testing.T) {
	st, _ := preparar(t, cfgBueno)
	ctx, cancel := context.WithCancel(context.Background())
	reg := &Registro{}
	inf, err := Publicar(ctx, st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: &cancelRunner{cancel: cancel}, Mem: &memFake{}, Sonda: SondaVacia{}, Salida: reg})
	w, _ := st.Load("123")
	if err != nil || inf.Codigo != CausaCancelada || w.FallosSeguidos != 0 || len(reg.Llamadas) != 0 {
		t.Fatalf("%v %+v %v", err, inf, reg.Llamadas)
	}
}

// Told to stop before the gate wrote its process group: boxd waits for it instead of leaving it.
func TestToldToStopBeforeTheGateIsRecorded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dk, _ := dockerDeMentira(t, "running false 0")
	for _, ms := range []int{1, 5, 20} {
		wt := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(time.Duration(ms)*time.Millisecond, cancel)
		_, _, _ = EnCaja{Docker: dk, ID: "9"}.Run(ctx, wt, "test", "sleep 2; touch alive")
		time.Sleep(2500 * time.Millisecond)
		if _, err := os.Stat(filepath.Join(wt, "alive")); err == nil {
			t.Fatalf("%d ms: the gate kept running", ms)
		}
	}
}
