package reloj

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type cajaFalsa struct {
	estados  map[string]string
	procs    map[string][]string
	agentes  []string
	paradas  []string
	arranque []string
	quitadas []string
}

func (d *cajaFalsa) EstadoCaja(_ context.Context, id string) string { return d.estados[id] }
func (d *cajaFalsa) Parar(_ context.Context, id string) error {
	d.paradas = append(d.paradas, id)
	d.estados[id] = "exited"
	return nil
}
func (d *cajaFalsa) Arrancar(_ context.Context, id string, _ []string) error {
	d.arranque = append(d.arranque, id)
	d.estados[id] = "running"
	return nil
}
func (d *cajaFalsa) Procesos(_ context.Context, id string) ([]string, error) {
	p, ok := d.procs[id]
	if !ok {
		return nil, errors.New("sin caja")
	}
	return p, nil
}
func (d *cajaFalsa) ProcesosDe(context.Context, string) ([]string, error) { return d.agentes, nil }
func (d *cajaFalsa) Quitar(_ context.Context, id string) error {
	d.quitadas = append(d.quitadas, id)
	delete(d.estados, id)
	return nil
}

func TestHayTrabajoYDelWorktree(t *testing.T) {
	if HayTrabajo([]string{"/sbin/docker-init -- sleep infinity", "sleep infinity", "ps -eo args=", ""}) {
		t.Fatal("solo init no es trabajo")
	}
	if !HayTrabajo([]string{"sleep infinity", "node /x/node_modules/.bin/jest --ci"}) {
		t.Fatal("jest es trabajo")
	}
	ag := []string{"bash -lc cd /home/agent/workspace/wt/12400/apps/web && npx playwright test", "claude --resume", "node /home/agent/workspace/wt/124000/x.js"}
	got := DelWorktree(ag, "/home/agent/workspace/wt/12400")
	if len(got) != 1 || !strings.Contains(got[0], "playwright") {
		t.Fatalf("%q", got)
	}
}

func TestDebeEnfriar(t *testing.T) {
	ahora := ahoraFijo()
	hace := func(m int) string { return ahora.Add(-time.Duration(m) * time.Minute).Format(time.RFC3339) }
	quieta := WI{ID: "1", Actividad: &Actividad{Etapa: EtapaInactiva, Desde: hace(5), UltimoCambio: hace(45)},
		Eventos: []Evento{{TS: hace(40), Que: "corrida", Valor: "paso"}, {TS: hace(5), Que: "etapa", Valor: "inactiva"}}}
	init := []string{"/sbin/docker-init -- sleep infinity", "sleep infinity"}
	if si, m := DebeEnfriar(quieta, ahora, 30*time.Minute, init, nil, false, false); !si {
		t.Fatal(m)
	}
	if si, m := DebeEnfriar(quieta, ahora, 30*time.Minute, init, []string{"claude /wt"}, false, true); !si || !strings.Contains(m, "agent idle") {
		t.Fatal("un agente sin CPU y sin escrituras se enfría:", m)
	}
	reciente := WI{ID: "1", Actividad: &Actividad{Etapa: EtapaCodigo, UltimoCambio: hace(10), Desde: hace(10)}}
	if si, m := DebeEnfriar(reciente, ahora, 30*time.Minute, init, []string{"claude /wt"}, false, true); si {
		t.Fatal("escribió hace 10 min, no se enfría:", m)
	}
	casos := []struct {
		nombre string
		w      WI
		caja   []string
		ag     []string
		ocup   bool
	}{
		{"gate de boxd", quieta, init, nil, true},
		{"jest en la caja", quieta, append(init, "node jest"), nil, false},
		{"agente sobre el worktree", quieta, init, []string{"claude"}, false},
		{"escribió hace 10 min", WI{ID: "1", Actividad: &Actividad{Etapa: EtapaCodigo, UltimoCambio: hace(10), Desde: hace(10)}}, init, nil, false},
		{"corrida reciente", WI{ID: "1", Corrida: &Corrida{Inicio: hace(40), MS: int64(25 * time.Minute / time.Millisecond)}}, init, nil, false},
		{"ya fría", WI{ID: "1", Enfriada: true}, init, nil, false},
		{"etapa gates", WI{ID: "1", Actividad: &Actividad{Etapa: EtapaGates, Desde: hace(90)}}, init, nil, false},
	}
	for _, c := range casos {
		if si, m := DebeEnfriar(c.w, ahora, 30*time.Minute, c.caja, c.ag, c.ocup, false); si {
			t.Errorf("%s: se enfrió (%s)", c.nombre, m)
		}
	}
}

func TestBarrerEnfriaYCalentarLaVuelve(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	w, _ := st.Load("123")
	viejo := ahoraFijo().Add(-2 * time.Hour).Format(time.RFC3339)
	w.Actividad = &Actividad{Etapa: EtapaInactiva, Desde: viejo, UltimoCambio: viejo}
	w.Eventos = []Evento{{TS: viejo, Que: "fase", Valor: "admitido"}}
	st.Save(w)
	dk := &cajaFalsa{estados: map[string]string{"123": "running"}, procs: map[string][]string{"123": {"sleep infinity"}},
		agentes: []string{"claude --x", "bash -lc cd /otra/ruta && npm test"}}
	e := Enfriador{Docker: dk, Umbral: 30 * time.Minute, ContenedorAgentes: "orca-agent-box", Ahora: ahoraFijo}
	// Ensayo: no para nada.
	rs, err := e.Barrer(context.Background(), st, false, "")
	if err != nil || len(rs) != 1 || rs[0].Enfriada || !strings.HasPrefix(rs[0].Motivo, "would cool down") || len(dk.paradas) != 0 {
		t.Fatalf("%v %+v %v", err, rs, dk.paradas)
	}
	// Con un agente trabajando sobre el worktree no se enfría.
	dk.agentes = append(dk.agentes, "node "+wt+"/node_modules/.bin/vitest")
	rs, _ = e.Barrer(context.Background(), st, true, "")
	if rs[0].Enfriada || len(dk.paradas) != 0 {
		t.Fatalf("%+v", rs)
	}
	dk.agentes = dk.agentes[:2]
	// Con un gate de boxd en curso (lock del WI) tampoco.
	suelta, _, _ := st.Trabar("123", false)
	rs, _ = e.Barrer(context.Background(), st, true, "")
	suelta()
	if rs[0].Enfriada {
		t.Fatalf("%+v", rs)
	}
	rs, _ = e.Barrer(context.Background(), st, true, "")
	if !rs[0].Enfriada || len(dk.paradas) != 1 {
		t.Fatalf("%+v %v", rs, dk.paradas)
	}
	w, _ = st.Load("123")
	if !w.Enfriada || w.EnfriadaDesde == "" {
		t.Fatalf("%+v", w)
	}
	// Cualquier verbo la recalienta: arranca y limpia la marca.
	cal, err := Calentar(context.Background(), st, dk, "123", nil, ahoraFijo())
	if err != nil || !cal || len(dk.arranque) != 1 {
		t.Fatal(err, cal, dk.arranque)
	}
	w, _ = st.Load("123")
	if w.Enfriada || w.EnfriadaDesde != "" || !hayEvento(w, "calentar", "arrancada") {
		t.Fatalf("%+v", w)
	}
	// Corriendo: no hace nada. Sin contenedor: lo dice.
	if cal, err := Calentar(context.Background(), st, dk, "123", nil, ahoraFijo()); err != nil || cal {
		t.Fatal(err, cal)
	}
	delete(dk.estados, "123")
	if _, err := Calentar(context.Background(), st, dk, "123", nil, ahoraFijo()); err == nil || err.(*Error).Codigo != "caja_ausente" {
		t.Fatal(err)
	}
}

type gitTocado struct{ archivos []string }

func (g gitTocado) Tocados(context.Context, string, string) ([]string, error) { return g.archivos, nil }

func TestBarrerMiraElWorktreeAntesDeEnfriar(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	w, _ := st.Load("123")
	viejo := time.Now().Add(-3 * time.Hour).Format(time.RFC3339)
	// Lo guardado dice inactiva hace horas (nadie corrió latido), pero el agente escribió recién.
	w.Actividad = &Actividad{Etapa: EtapaInactiva, Desde: viejo, UltimoCambio: viejo}
	w.Eventos = nil
	st.Save(w)
	os.WriteFile(filepath.Join(wt, "a.go"), []byte("x"), 0o644)
	dk := &cajaFalsa{estados: map[string]string{"123": "running"}, procs: map[string][]string{"123": {"sleep infinity"}}}
	e := Enfriador{Docker: dk, Git: gitTocado{[]string{"a.go"}}, Umbral: 30 * time.Minute}
	rs, _ := e.Barrer(context.Background(), st, true, "")
	if rs[0].Enfriada || len(dk.paradas) != 0 {
		t.Fatalf("enfrió una caja con un archivo recién escrito: %+v", rs)
	}
	// Sin Git decide con lo guardado (y la para).
	e.Git = nil
	rs, _ = e.Barrer(context.Background(), st, true, "")
	if !rs[0].Enfriada {
		t.Fatalf("%+v", rs)
	}
}

func TestCalentarNoEsperaElLock(t *testing.T) {
	st, _ := preparar(t, cfgBueno)
	w, _ := st.Load("123")
	w.Enfriada = true
	st.Save(w)
	dk := &cajaFalsa{estados: map[string]string{"123": "exited"}}
	suelta, _, _ := st.Trabar("123", false)
	defer suelta()
	hecho := make(chan struct{})
	go func() {
		Calentar(context.Background(), st, dk, "123", nil, ahoraFijo())
		close(hecho)
	}()
	select {
	case <-hecho:
	case <-time.After(3 * time.Second):
		t.Fatal("Calentar se quedó esperando el lock del WI")
	}
	if dk.estados["123"] != "running" {
		t.Fatal("igual arranca la caja")
	}
}
