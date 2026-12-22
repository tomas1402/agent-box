package reloj

import (
	"math"
	"sort"
	"time"
)

// HuecoSesion: un silencio mayor parte la sesión. Es el mismo plazo que enfriar.
const HuecoSesion = EnfriarPorDefecto

// Sesion es un tramo en el que el WI tuvo trabajo, sin un silencio de HuecoSesion en el medio.
type Sesion struct {
	Desde string `json:"desde"`
	Hasta string `json:"hasta"`
}

// MedidaWI es el reloj de un work item. ActivoH es trabajo; SpanH incluye las noches.
type MedidaWI struct {
	ID        string  `json:"id"`
	Repo      string  `json:"repo"`
	Fase      string  `json:"fase"`
	ActivoH   float64 `json:"activoH"`
	SpanH     float64 `json:"spanH"`
	Sesiones  int     `json:"sesiones"`
	Recortado bool    `json:"recortado"`
}

// MedidaRepo junta las cajas de un repo.
// MedianaH es todas; MedianaTerminadosH es solo fase listo o cerrado.
type MedidaRepo struct {
	Repo               string  `json:"repo"`
	N                  int     `json:"n"`
	NTerminados        int     `json:"nTerminados"`
	ActivoH            float64 `json:"activoH"`
	MedianaH           float64 `json:"medianaH"`
	MedianaTerminadosH float64 `json:"medianaTerminadosH"`
	RelojH             float64 `json:"relojH"`
	SpanH              float64 `json:"spanH"`
}

// Medicion son los tres relojes de un conjunto de cajas.
// CajaH: suma del trabajo (una hora de dos cajas a la vez cuenta dos).
// RelojH: unión de esos tramos (la hora de pared en la que algo trabajó).
// ParaleloH: CajaH − RelojH.
type Medicion struct {
	HuecoMin           int          `json:"huecoMin"`
	N                  int          `json:"n"`
	Recortados         int          `json:"recortados"`
	NTerminados        int          `json:"nTerminados"`
	CajaH              float64      `json:"cajaH"`
	RelojH             float64      `json:"relojH"`
	ParaleloH          float64      `json:"paraleloH"`
	SpanH              float64      `json:"spanH"`
	P50H               float64      `json:"p50H"`
	P90H               float64      `json:"p90H"`
	MedianaTerminadosH float64      `json:"medianaTerminadosH"`
	PorRepo            []MedidaRepo `json:"porRepo"`
	Items              []MedidaWI   `json:"items"`
}

type intervalo struct{ a, b time.Time }

type crudo struct {
	id        string
	repo      string
	fase      Fase
	activo    time.Duration
	span      time.Duration
	sesiones  int
	recortado bool
	tramos    []intervalo
}

// Medir calcula los tres relojes. No escribe estado.
// Si el WI ya tiene sesiones guardadas, se unen con las que salen de los eventos:
// el anillo de 50 no borra el tramo que las sesiones alcanzaron a guardar.
func Medir(ws []WI) Medicion {
	crudos := make([]crudo, 0, len(ws))
	for _, w := range ws {
		crudos = append(crudos, medirUno(w))
	}
	sort.Slice(crudos, func(i, j int) bool { return crudos[i].id < crudos[j].id })

	var caja, span time.Duration
	var todos []intervalo
	var activos, terminados []time.Duration
	recortados, nTerm := 0, 0
	por := map[string]*grupoRepo{}
	items := make([]MedidaWI, 0, len(crudos))
	for _, c := range crudos {
		caja += c.activo
		span += c.span
		todos = append(todos, c.tramos...)
		activos = append(activos, c.activo)
		if c.recortado {
			recortados++
		}
		if faseTerminada(c.fase) {
			nTerm++
			terminados = append(terminados, c.activo)
		}
		g := por[c.repo]
		if g == nil {
			g = &grupoRepo{repo: c.repo}
			por[c.repo] = g
		}
		g.sumar(c)
		items = append(items, MedidaWI{
			ID: c.id, Repo: c.repo, Fase: string(c.fase),
			ActivoH: horas(c.activo), SpanH: horas(c.span),
			Sesiones: c.sesiones, Recortado: c.recortado,
		})
	}
	reloj := duracion(unir(todos))
	repos := make([]MedidaRepo, 0, len(por))
	for _, g := range por {
		repos = append(repos, g.medida())
	}
	sort.Slice(repos, func(i, j int) bool { return repos[i].Repo < repos[j].Repo })
	return Medicion{
		HuecoMin:           int(HuecoSesion / time.Minute),
		N:                  len(crudos),
		Recortados:         recortados,
		NTerminados:        nTerm,
		CajaH:              horas(caja),
		RelojH:             horas(reloj),
		ParaleloH:          horas(caja - reloj),
		SpanH:              horas(span),
		P50H:               horas(mediana(activos)),
		P90H:               horas(percentil(activos, 0.9)),
		MedianaTerminadosH: horas(mediana(terminados)),
		PorRepo:            repos,
		Items:              items,
	}
}

type grupoRepo struct {
	repo                string
	n, nTerm            int
	activo, span        time.Duration
	tramos              []intervalo
	activos, terminados []time.Duration
}

func (g *grupoRepo) sumar(c crudo) {
	g.n++
	g.activo += c.activo
	g.span += c.span
	g.tramos = append(g.tramos, c.tramos...)
	g.activos = append(g.activos, c.activo)
	if faseTerminada(c.fase) {
		g.nTerm++
		g.terminados = append(g.terminados, c.activo)
	}
}

func (g *grupoRepo) medida() MedidaRepo {
	return MedidaRepo{
		Repo: g.repo, N: g.n, NTerminados: g.nTerm,
		ActivoH: horas(g.activo), MedianaH: horas(mediana(g.activos)),
		MedianaTerminadosH: horas(mediana(g.terminados)),
		RelojH:             horas(duracion(unir(g.tramos))), SpanH: horas(g.span),
	}
}

func faseTerminada(f Fase) bool { return f == Listo || f == Cerrado }

func medirUno(w WI) crudo {
	repo := w.Tracker.Repo
	if repo == "" {
		repo = "(sin repo)"
	}
	tramos := unir(append(deSesiones(w.Sesiones), deEventos(w.Eventos)...))
	return crudo{
		id: w.ID, repo: repo, fase: w.Fase,
		activo: duracion(tramos), span: spanDe(w),
		sesiones: len(tramos), recortado: recortado(w), tramos: tramos,
	}
}

func (w *WI) anotarSesion(ahora time.Time) {
	ts := ahora.Format(time.RFC3339)
	if len(w.Sesiones) == 0 {
		w.Sesiones = []Sesion{{Desde: ts, Hasta: ts}}
		return
	}
	ult := &w.Sesiones[len(w.Sesiones)-1]
	hasta, err := time.Parse(time.RFC3339, ult.Hasta)
	if err != nil || ahora.Sub(hasta) > HuecoSesion {
		w.Sesiones = append(w.Sesiones, Sesion{Desde: ts, Hasta: ts})
		return
	}
	if ahora.After(hasta) {
		ult.Hasta = ts
	}
}

// ruidoDeReloj es el latido que anota "no pasó nada". UltimaActividad lo saltea igual.
func ruidoDeReloj(que, valor string) bool {
	if que == "enfriar" {
		return true
	}
	return que == "etapa" && (valor == string(EtapaInactiva) || valor == string(EtapaSinCambios))
}

func deSesiones(ss []Sesion) []intervalo {
	out := make([]intervalo, 0, len(ss))
	for _, s := range ss {
		a, aerr := time.Parse(time.RFC3339, s.Desde)
		b, berr := time.Parse(time.RFC3339, s.Hasta)
		if aerr != nil || berr != nil {
			continue
		}
		if b.Before(a) {
			a, b = b, a
		}
		out = append(out, intervalo{a, b})
	}
	return out
}

func deEventos(ev []Evento) []intervalo {
	var ts []time.Time
	for _, e := range ev {
		if ruidoDeReloj(e.Que, e.Valor) {
			continue
		}
		t, err := time.Parse(time.RFC3339, e.TS)
		if err != nil {
			continue
		}
		ts = append(ts, t)
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	if len(ts) == 0 {
		return nil
	}
	out := []intervalo{}
	inicio, prev := ts[0], ts[0]
	for _, t := range ts[1:] {
		if t.Sub(prev) > HuecoSesion {
			out = append(out, intervalo{inicio, prev})
			inicio = t
		}
		prev = t
	}
	out = append(out, intervalo{inicio, prev})
	return out
}

func unir(xs []intervalo) []intervalo {
	if len(xs) == 0 {
		return nil
	}
	sort.Slice(xs, func(i, j int) bool {
		if xs[i].a.Equal(xs[j].a) {
			return xs[i].b.Before(xs[j].b)
		}
		return xs[i].a.Before(xs[j].a)
	})
	cur := xs[0]
	out := make([]intervalo, 0, len(xs))
	for _, x := range xs[1:] {
		if !x.a.After(cur.b) {
			if x.b.After(cur.b) {
				cur.b = x.b
			}
			continue
		}
		out = append(out, cur)
		cur = x
	}
	return append(out, cur)
}

func duracion(xs []intervalo) time.Duration {
	var d time.Duration
	for _, x := range xs {
		if x.b.After(x.a) {
			d += x.b.Sub(x.a)
		}
	}
	return d
}

func spanDe(w WI) time.Duration {
	var min, max time.Time
	ver := func(s string) {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return
		}
		if min.IsZero() || t.Before(min) {
			min = t
		}
		if t.After(max) {
			max = t
		}
	}
	ver(w.Abierta)
	ver(w.Actualizado)
	ver(w.QuemadaTS)
	ver(w.EnfriadaDesde)
	for _, s := range w.Sesiones {
		ver(s.Desde)
		ver(s.Hasta)
	}
	for _, e := range w.Eventos {
		ver(e.TS)
	}
	if c := w.Corrida; c != nil {
		ver(c.Inicio)
		if t, err := time.Parse(time.RFC3339, c.Inicio); err == nil && c.MS > 0 {
			ver(t.Add(time.Duration(c.MS) * time.Millisecond).Format(time.RFC3339))
		}
	}
	if max.IsZero() {
		return 0
	}
	return max.Sub(min)
}

// recortado: el anillo de 50 ya no tiene el alta, y no quedó una abierta anterior
// que pruebe que las sesiones guardan el arranque.
func recortado(w WI) bool {
	if len(w.Eventos) < topeEventos {
		return false
	}
	if w.Abierta != "" {
		abierta, aerr := time.Parse(time.RFC3339, w.Abierta)
		primero, perr := time.Parse(time.RFC3339, w.Eventos[0].TS)
		if aerr == nil && perr == nil && !abierta.After(primero) {
			return false
		}
	}
	return w.Eventos[0].Valor != "admitido"
}

func horas(d time.Duration) float64 {
	if d < 0 {
		d = 0
	}
	return math.Round(d.Hours()*100) / 100
}

// mediana: con cantidad par, el promedio de los dos del centro.
func mediana(xs []time.Duration) time.Duration {
	if len(xs) == 0 {
		return 0
	}
	ord := append([]time.Duration(nil), xs...)
	sort.Slice(ord, func(i, j int) bool { return ord[i] < ord[j] })
	n := len(ord)
	if n%2 == 1 {
		return ord[n/2]
	}
	return (ord[n/2-1] + ord[n/2]) / 2
}

// percentil por rango más cercano: índice ceil(p*n)-1.
func percentil(xs []time.Duration, p float64) time.Duration {
	if len(xs) == 0 {
		return 0
	}
	ord := append([]time.Duration(nil), xs...)
	sort.Slice(ord, func(i, j int) bool { return ord[i] < ord[j] })
	i := int(math.Ceil(p*float64(len(ord)))) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(ord) {
		i = len(ord) - 1
	}
	return ord[i]
}
