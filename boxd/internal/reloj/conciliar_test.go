package reloj

import (
	"context"
	"strings"
	"testing"
)

var shaCertificado = strings.Repeat("7", 40)

type headFijo string

func (h headFijo) Head(context.Context, string) string { return string(h) }

func frenadoEnPR(t *testing.T) Store {
	t.Helper()
	st, _ := preparar(t, cfgBueno)
	w, _ := st.Load("123")
	w.Fase, w.UltimoGate = Frenado, "pr"
	w.Corrida = &Corrida{Tipo: "publicar", Inicio: "2026-11-13T10:30:00-03:00", Codigo: "pr", SHA: shaCertificado,
		Gates: []GateResumido{{Nombre: "build", Verde: true}, {Nombre: "test", Verde: true}}}
	st.Save(w)
	return st
}

func TestConciliarConPRMergeadoDelMismoCommit(t *testing.T) {
	st := frenadoEnPR(t)
	reg := &Registro{PRs: `[{"pullRequestId": 1136, "status": "completed", "lastMergeSourceCommit": {"commitId": "` + shaCertificado + `"}, "repository": {"webUrl": "u"}}]`}
	w, url, err := Conciliar(context.Background(), st, "123", reg, headFijo(shaCertificado), false, ahoraFijo())
	if err != nil || url != "u/pullrequest/1136" || w.Fase != Frenado {
		t.Fatalf("en seco no cambia nada: %v %q %s", err, url, w.Fase)
	}
	w, _, err = Conciliar(context.Background(), st, "123", reg, headFijo(shaCertificado), true, ahoraFijo())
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
	if _, _, err := Conciliar(context.Background(), st, "123", reg, headFijo(shaCertificado), true, ahoraFijo()); err == nil || !strings.Contains(err.Error(), "sin_pr") {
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

// Un PR abierto de la rama no alcanza: tiene que mostrar el commit que la corrida certificó.
func TestConciliarExigeElCommitCertificado(t *testing.T) {
	otro := strings.Repeat("b", 40)
	abierto := func(head string) *Registro {
		return &Registro{PRs: `[{"pullRequestId": 9, "status": "active", "lastMergeSourceCommit": {"commitId": "` + head + `"}, "repository": {"webUrl": "u"}}]`}
	}
	// Alguien empujó otra cosa a la rama después de que los gates dieron verde.
	st := frenadoEnPR(t)
	if w, _, err := Conciliar(context.Background(), st, "123", abierto(otro), nil, true, ahoraFijo()); err == nil || err.(*Error).Codigo != "pr_otro_commit" || w.Fase == Listo {
		t.Fatalf("%v %s", err, w.Fase)
	}
	if w, _ := st.Load("123"); w.Fase == Listo {
		t.Fatal("quedó listo con un PR en otro commit")
	}
	// El tracker no informa el commit del PR: tampoco.
	sinHead := &Registro{PRs: `[{"pullRequestId": 9, "status": "active", "repository": {"webUrl": "u"}}]`}
	if _, _, err := Conciliar(context.Background(), st, "123", sinHead, nil, true, ahoraFijo()); err == nil {
		t.Fatal("sin el commit del PR no se concilia")
	}
	// El worktree se movió del commit certificado.
	if _, _, err := Conciliar(context.Background(), st, "123", abierto(shaCertificado), headFijo(otro), true, ahoraFijo()); err == nil || err.(*Error).Codigo != "no_conciliable" {
		t.Fatalf("%v", err)
	}
	// Una corrida que no anotó qué certificó (estado viejo) no concilia.
	st2 := frenadoEnPR(t)
	w, _ := st2.Load("123")
	w.Corrida.SHA = ""
	st2.Save(w)
	if _, _, err := Conciliar(context.Background(), st2, "123", abierto(shaCertificado), nil, true, ahoraFijo()); err == nil || err.(*Error).Codigo != "no_conciliable" {
		t.Fatalf("%v", err)
	}
	// Con el PR en el commit certificado, sí.
	if w, url, err := Conciliar(context.Background(), st, "123", abierto(shaCertificado), nil, true, ahoraFijo()); err != nil || w.Fase != Listo || url != "u/pullrequest/9" {
		t.Fatalf("%v %s %q", err, w.Fase, url)
	}
}
