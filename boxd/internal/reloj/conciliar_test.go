package reloj

import (
	"context"
	"strings"
	"testing"
)

type headFijo string

func (h headFijo) Head(context.Context, string) string { return string(h) }

func frenadoEnPR(t *testing.T) Store {
	t.Helper()
	st, _ := preparar(t, cfgBueno)
	w, _ := st.Load("123")
	w.Fase, w.UltimoGate = Frenado, "pr"
	w.Corrida = &Corrida{Tipo: "publicar", Inicio: "2026-11-13T10:30:00-03:00", Codigo: "pr",
		Gates: []GateResumido{{Nombre: "build", Verde: true}, {Nombre: "test", Verde: true}}}
	st.Save(w)
	return st
}

func TestConciliarConPRMergeadoDelMismoCommit(t *testing.T) {
	st := frenadoEnPR(t)
	reg := &Registro{PRs: `[{"pullRequestId": 1136, "status": "completed", "lastMergeSourceCommit": {"commitId": "703b"}, "repository": {"webUrl": "u"}}]`}
	w, url, err := Conciliar(context.Background(), st, "123", reg, headFijo("703b"), false, ahoraFijo())
	if err != nil || url != "u/pullrequest/1136" || w.Fase != Frenado {
		t.Fatalf("en seco no cambia nada: %v %q %s", err, url, w.Fase)
	}
	w, _, err = Conciliar(context.Background(), st, "123", reg, headFijo("703b"), true, ahoraFijo())
	if err != nil || w.Fase != Listo || w.PR != "u/pullrequest/1136" {
		t.Fatalf("%v %+v", err, w)
	}
	if llamadasCon(reg, "work-item update") != 0 || llamadasCon(reg, "pr create") != 0 {
		t.Fatalf("conciliar no escribe afuera: %v", reg.Llamadas)
	}
}

func TestConciliarSeNiega(t *testing.T) {
	// Commit distinto al mergeado: hay trabajo sin publicar.
	st := frenadoEnPR(t)
	reg := &Registro{PRs: `[{"pullRequestId": 1, "status": "completed", "lastMergeSourceCommit": {"commitId": "viejo"}}]`}
	if _, _, err := Conciliar(context.Background(), st, "123", reg, headFijo("nuevo"), true, ahoraFijo()); err == nil || !strings.Contains(err.Error(), "sin_pr") {
		t.Fatal(err)
	}
	// Gate rojo en la ultima corrida.
	w, _ := st.Load("123")
	w.Corrida.Gates[1].Verde = false
	st.Save(w)
	if _, _, err := Conciliar(context.Background(), st, "123", &Registro{}, headFijo("x"), true, ahoraFijo()); err == nil || !strings.Contains(err.Error(), "gates_rojos") {
		t.Fatal(err)
	}
	// Frenado por un gate (no en la salida).
	w.Corrida.Gates[1].Verde = true
	w.Corrida.Codigo = "gates_rojos"
	st.Save(w)
	if _, _, err := Conciliar(context.Background(), st, "123", &Registro{}, headFijo("x"), true, ahoraFijo()); err == nil || !strings.Contains(err.Error(), "no_conciliable") {
		t.Fatal(err)
	}
}
