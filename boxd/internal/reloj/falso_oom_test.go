package reloj

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Taking a box down with a gate running exits 137, like an OOM. It is not one: nothing is
// learned, the box is not brought back and the next request does not change.
func TestTakingTheBoxDownIsNotLearnedAsOOM(t *testing.T) {
	esperasCortas(t)
	for name, fins := range map[string][]FinCaja{
		"removed": {corre},
		"stopped": {corre, {Estado: "exited", Exit: 137}},
	} {
		st, _ := preparar(t, cfgConMem)
		sen := &sensorConEventos{sensorForense: sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: fins},
			ev: EventosCaja{Killed: true, Murio: true, Exit: 137}}
		rob := robustez(t, sen)
		starts := conRearranque(rob, nil)
		w, _ := st.Load("123")
		before := Necesidad(w, "test", 4096, 1200, rob.Picos)
		run := &secuencia{rs: []resultado{{137, "Killed"}, {0, "ok"}}}
		inf, _ := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
		w, _ = st.Load("123")
		if a := rob.Picos.Entrada(w, "test"); a.OOMMB != 0 || Necesidad(w, "test", 4096, 1200, rob.Picos) != before {
			t.Fatalf("%s: learned %+v", name, a)
		}
		if run.n != 1 || *starts != 0 || inf.Gates[0].Exit != 137 || w.Fallo == nil || w.Fallo.Causa != CausaDetenida || !w.Fallo.Escalado {
			t.Fatalf("%s: runs=%d starts=%d %+v", name, run.n, *starts, w.Fallo)
		}
	}
}

// A confirmed OOM still counts even if someone also stopped the box.
func TestConfirmedOOMWinsOverAKill(t *testing.T) {
	esperasCortas(t)
	st, _ := preparar(t, cfgConMem)
	sen := &sensorConEventos{sensorForense: sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre}},
		ev: EventosCaja{Killed: true, OOM: true, Murio: true, Exit: 137}}
	rob := robustez(t, sen)
	conRearranque(rob, nil)
	PasoCon(context.Background(), st, "123", "test", &secuencia{rs: []resultado{{137, "Killed"}, {0, "ok"}}}, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ := st.Load("123")
	if a := rob.Picos.Entrada(w, "test"); a.OOMMB != 4096 {
		t.Fatalf("%+v", a)
	}
}

func TestLeerEventosSeesTheKill(t *testing.T) {
	ev := LeerEventos(`{"Action":"kill","timeNano":20,"Actor":{"Attributes":{"signal":"9"}}}
{"Action":"die","timeNano":30,"Actor":{"Attributes":{"exitCode":"137"}}}`, time.Unix(0, 10))
	if !ev.Killed || !ev.Murio || ev.OOM {
		t.Fatalf("%+v", ev)
	}
}

// What was learned is capped at what the node can really give; what the harness declares is not.
func TestLearnedRequestFitsTheNode(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	rob := robustez(t, &sensorPico{uso: 100, ooms: []int{0}})
	rob.Nodo.Dir = t.TempDir()
	rob.Nodo.Mem = func() (int, int, error) { return 16000, 11000, nil }
	w, _ := st.Load("123")
	if err := rob.Picos.AnotarOOM(w, "test", 8192); err != nil {
		t.Fatal(err)
	}
	mem := &memAnotada{}
	inf, err := PasoCon(context.Background(), st, "123", "test", &secuencia{rs: []resultado{{0, "ok"}}}, nil, ahoraFijo(), rob, mem)
	if err != nil || inf.Gates[0].Exit != 0 || mem.maxes[0] != 11000-rob.Nodo.margen() {
		t.Fatalf("%v %+v %v", err, inf.Gates, mem.maxes)
	}
}

// First in line, nothing running, no room: it leaves with a reason and the next one gets in.
func TestRequestThatNeverFitsLeavesTheQueue(t *testing.T) {
	now := time.Unix(1765700000, 0)
	n := Nodo{Dir: t.TempDir(), Slots: 4, MaxEspera: 5 * time.Hour, Pid: os.Getpid(),
		Mem:    func() (int, int, error) { return 16000, 9000, nil },
		Ahora:  func() time.Time { return now },
		Dormir: func(time.Duration) { now = now.Add(time.Minute) }}
	start := now
	_, err := n.Admitir(context.Background(), "1", "e2e", 12000, nil)
	e, ok := err.(*Error)
	if !ok || e.Codigo != "no_entra" || !strings.Contains(e.Mensaje, "no gate running") || now.Sub(start) > 15*time.Minute {
		t.Fatalf("%v after %s", err, now.Sub(start))
	}
	if release, err := n.Admitir(context.Background(), "2", "lint", 4000, nil); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
}

func TestProjectsWithoutRepoDoNotShareWhatTheyLearn(t *testing.T) {
	p := Picos{Dir: t.TempDir()}
	a := WI{Gates: []Gate{{Nombre: "e2e", Cmd: "npm run e2e", Hard: true}}}
	b := WI{Gates: []Gate{{Nombre: "e2e", Cmd: "dotnet test", Hard: true}}}
	if err := p.AnotarOOM(a, "e2e", 8192); err != nil {
		t.Fatal(err)
	}
	if p.Entrada(b, "e2e").OOMMB != 0 {
		t.Fatal("shared between projects")
	}
	// Another box of the same project, with its own extra gate, does share it.
	a.Gates = append(a.Gates, Gate{Nombre: "repro", Cmd: "x"}, Gate{Nombre: "viaje:9", Cmd: "y", Hard: true})
	if p.Entrada(a, "e2e").OOMMB != 8192 {
		t.Fatal("lost within the project")
	}
}
