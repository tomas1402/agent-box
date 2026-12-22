package reloj

import (
	"testing"
	"time"
)

func t0() time.Time { return time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC) }

func ev(t time.Time, que, valor string) Evento {
	return Evento{TS: t.Format(time.RFC3339), Que: que, Valor: valor}
}

// cadena deja un evento cada 10 min. Un hueco de 1 h sin eventos no es trabajo:
// a los 30 min la sesión se corta.
func cadena(id string, fase Fase, repo string, desde time.Time, pasos int) WI {
	evs := make([]Evento, 0, pasos+1)
	for i := 0; i <= pasos; i++ {
		evs = append(evs, ev(desde.Add(time.Duration(i)*10*time.Minute), "etapa", "codigo"))
	}
	return WI{ID: id, Fase: fase, Tracker: Tracker{Repo: repo}, Eventos: evs}
}

func TestMedirTresRelojes(t *testing.T) {
	base := t0()
	// Dos cajas, la misma hora, con latido cada 10 min. Caja = 2 h, reloj = 1 h.
	a := cadena("a", Listo, "web", base, 6)
	b := cadena("b", Trabajando, "web", base, 6)
	// Otro día, para que no se superponga con a y b.
	// Un silencio de 31 min parte. 10 min + 10 min = 20 min de trabajo; el hueco no cuenta.
	dia := base.Add(24 * time.Hour)
	corte := dia.Add(10*time.Minute + HuecoSesion + time.Second)
	c := WI{ID: "c", Fase: Cerrado, Tracker: Tracker{Repo: "api"}, Eventos: []Evento{
		ev(dia, "fase", "admitido"),
		ev(dia.Add(10*time.Minute), "etapa", "codigo"),
		ev(corte, "etapa", "tests"),
		ev(corte.Add(10*time.Minute), "etapa", "e2e"),
	}}
	// inactiva en el medio no cose el hueco.
	otro := base.Add(48 * time.Hour)
	d := WI{ID: "d", Fase: Frenado, Tracker: Tracker{Repo: "bot"}, Eventos: []Evento{
		ev(otro, "etapa", "codigo"),
		ev(otro.Add(20*time.Minute), "etapa", "inactiva"),
		ev(otro.Add(50*time.Minute), "etapa", "codigo"),
	}}

	m := Medir([]WI{c, a, d, b})
	if m.N != 4 || m.HuecoMin != 30 {
		t.Fatalf("n=%d hueco=%d", m.N, m.HuecoMin)
	}
	// 1 h + 1 h + 20 min. Las dos primeras ocupan la misma hora de pared.
	if m.CajaH != 2.33 || m.RelojH != 1.33 || m.ParaleloH != 1 {
		t.Fatalf("caja=%v reloj=%v paralelo=%v", m.CajaH, m.RelojH, m.ParaleloH)
	}
	if m.NTerminados != 2 || m.MedianaTerminadosH != 0.67 {
		t.Fatalf("terminados n=%d med=%v", m.NTerminados, m.MedianaTerminadosH)
	}
	if m.Items[0].ID != "a" || m.Items[0].Sesiones != 1 || m.Items[0].ActivoH != 1 {
		t.Fatalf("item a: %+v", m.Items[0])
	}
	if m.Items[2].ID != "c" || m.Items[2].Sesiones != 2 || m.Items[2].ActivoH != 0.33 {
		t.Fatalf("item c: %+v", m.Items[2])
	}
	if m.Items[3].ID != "d" || m.Items[3].Sesiones != 2 || m.Items[3].ActivoH != 0 {
		t.Fatalf("inactiva no tiene que coser: %+v", m.Items[3])
	}
	var web, api MedidaRepo
	for _, r := range m.PorRepo {
		switch r.Repo {
		case "web":
			web = r
		case "api":
			api = r
		}
	}
	if web.N != 2 || web.ActivoH != 2 || web.RelojH != 1 || web.NTerminados != 1 || web.MedianaTerminadosH != 1 {
		t.Fatalf("web: %+v", web)
	}
	if api.NTerminados != 1 || api.MedianaTerminadosH != 0.33 {
		t.Fatalf("api: %+v", api)
	}
}

func TestMedirSesionGuardadaSobreviveAlAnillo(t *testing.T) {
	base := t0()
	w := WI{ID: "1", Fase: Trabajando, Tracker: Tracker{Repo: "web"}}
	for i := 0; i < 60; i++ {
		w.evento(base.Add(time.Duration(i)*time.Minute), "etapa", "codigo", "")
	}
	if len(w.Eventos) != topeEventos {
		t.Fatalf("anillo=%d", len(w.Eventos))
	}
	if len(w.Sesiones) != 1 {
		t.Fatalf("sesiones=%d", len(w.Sesiones))
	}
	if w.Abierta != base.Format(time.RFC3339) {
		t.Fatalf("abierta=%s", w.Abierta)
	}
	m := Medir([]WI{w})
	if m.Items[0].Recortado {
		t.Fatal("con abierta anterior al anillo no está recortado")
	}
	// 59 minutos de trabajo. El anillo solo vería 49.
	if m.CajaH != 0.98 {
		t.Fatalf("caja=%v", m.CajaH)
	}
}

func TestMedirRecortadoSinAbierta(t *testing.T) {
	base := t0()
	evs := make([]Evento, topeEventos)
	for i := range evs {
		evs[i] = ev(base.Add(time.Duration(i)*time.Minute), "etapa", "codigo")
	}
	w := WI{ID: "9", Fase: Cerrado, Tracker: Tracker{Repo: "new-core"}, Eventos: evs}
	m := Medir([]WI{w})
	if !m.Items[0].Recortado || m.Recortados != 1 {
		t.Fatalf("%+v rec=%d", m.Items[0], m.Recortados)
	}
}

func TestMedirHuecoJustoNoParte(t *testing.T) {
	base := t0()
	w := WI{ID: "h", Fase: Trabajando, Eventos: []Evento{
		ev(base, "etapa", "codigo"),
		ev(base.Add(HuecoSesion), "etapa", "tests"),
	}}
	m := Medir([]WI{w})
	if m.Items[0].Sesiones != 1 || m.CajaH != 0.5 {
		t.Fatalf("%+v", m.Items[0])
	}
}

func TestMedirVacio(t *testing.T) {
	m := Medir(nil)
	if m.N != 0 || m.CajaH != 0 || m.PorRepo == nil && m.Items == nil {
		// PorRepo e Items pueden ser nil en vacío. No tiene que panic.
		if m.N != 0 || m.CajaH != 0 {
			t.Fatalf("%+v", m)
		}
	}
}
