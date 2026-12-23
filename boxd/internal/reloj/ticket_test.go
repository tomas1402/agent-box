package reloj

import (
	"context"
	"strings"
	"testing"
)

func TestNumeroTicketSaleDelAltaODelId(t *testing.T) {
	for _, c := range []struct{ id, ticket, quiero string }{
		{"123", "", "123"}, {"123-api", "", "123"}, {"123-2", "", "123"}, {"123b", "", "123"},
		{"arreglo-login", "", ""}, {"integ-123", "", ""}, {"pr99", "", ""}, {"tk-01", "", ""},
		{"arreglo-login", "456", "456"}, {"2024-limpieza", SinTicket, ""}, {"123", SinTicket, ""},
	} {
		if g := (WI{ID: c.id, Ticket: c.ticket}).NumeroTicket(); g != c.quiero {
			t.Errorf("%q ticket %q: %q, quiero %q", c.id, c.ticket, g, c.quiero)
		}
	}
	if ValidarTicket("12; rm") == nil || ValidarTicket("abc") == nil || ValidarTicket("none") != nil || ValidarTicket(SinTicket) == nil || ValidarTicket("12") != nil {
		t.Fatal("ValidarTicket")
	}
}

func TestSinTicketPublicaPRSinTocarElTracker(t *testing.T) {
	st, _ := preparar(t, cfgBueno)
	if err := FijarTicket(st, "123", "none"); err != nil {
		t.Fatal(err)
	}
	reg := &Registro{}
	inf := publicarCon(t, st, reg, nil)
	if !inf.Publico || inf.Fase != Listo || llamadasCon(reg, "pr create") != 1 {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
	if n := llamadasCon(reg, "--work-items") + llamadasCon(reg, "az boards") + llamadasCon(reg, "/wit/"); n != 0 {
		t.Fatalf("no tiene que tocar el work item: %v", reg.Llamadas)
	}
	if llamadasCon(reg, "Gates run by the clock") != 1 {
		t.Fatalf("sin work item el resultado de los gates va en el PR: %v", reg.Llamadas)
	}
	if _, err := Comentar(ctxFondo(), st, "123", inf, Opciones{Salida: reg}); err == nil {
		t.Fatal("comentar sin work item tiene que negarse")
	}
}

func TestCajaPorRepoCuelgaDelMismoTicket(t *testing.T) {
	w := WI{ID: "123-api", PRTarget: "qa", Tracker: Tracker{Provider: "azure", Repo: "r", OrgURL: "https://dev.azure.com/o"}}
	pr := strings.Join(azure{}.PR(w, "rama", "t", "d"), " ")
	if !strings.Contains(pr, "--work-items 123 ") {
		t.Fatal(pr)
	}
	if v := strings.Join(azure{}.AdjuntoVincular(w, "u", "n"), " "); !strings.Contains(v, "workitems/123?") {
		t.Fatal(v)
	}
	w.ID = "arreglo-login"
	if g := strings.Join(github{}.PR(w, "rama", "t", "d"), " "); strings.Contains(g, "Refs #") {
		t.Fatal(g)
	}
}

func ctxFondo() context.Context { return context.Background() }
