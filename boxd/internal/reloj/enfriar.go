package reloj

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"
)

// EnfriarPermitido dice si la caja puede pasar a fría. No llama a docker
// ni borra nada: solo mira lo que ya se observó.
//
// Sí, si la etapa es inactiva o no hay sesión de agente, y no hay un
// publicar con el lock, ni etapa gates o publicando, ni un agente vivo.
// Agente vivo es claude, codex u orcad (también una línea con .orca-remote/).
// sleep, docker-init, tini y sshd no lo son.
func EnfriarPermitido(etapa Etapa, haySesion, publicarEnCurso bool, procesos []string) bool {
	if publicarEnCurso || etapa == EtapaGates || etapa == EtapaPublicando || agenteVivo(procesos) {
		return false
	}
	return etapa == EtapaInactiva || !haySesion
}

func agenteVivo(procesos []string) bool {
	for _, p := range procesos {
		if lineaDeAgente(p) {
			return true
		}
	}
	return false
}

// lineaDeAgente acepta el comm pelado o la línea de args de ps.
func lineaDeAgente(linea string) bool {
	linea = strings.TrimSpace(linea)
	if linea == "" {
		return false
	}
	if strings.Contains(linea, ".orca-remote/") {
		return true
	}
	for _, tok := range strings.Fields(linea) {
		switch path.Base(tok) {
		case "claude", "codex", "orcad":
			return true
		}
	}
	return false
}

// EnfriarPorDefecto: minutos sin actividad real para parar la caja.
const EnfriarPorDefecto = 30 * time.Minute

// procesoOcioso: lo que queda en una caja sin trabajo.
func procesoOcioso(linea string) bool {
	c := strings.Fields(strings.TrimSpace(linea))
	if len(c) == 0 {
		return true
	}
	switch path.Base(c[0]) {
	case "docker-init", "tini", "sleep", "sshd", "ps", "init":
		return true
	}
	return false
}

// HayTrabajo dice si en la caja corre algo más que el init: un gate que lanzó el agente,
// un servidor, un npm. Una caja con trabajo no se enfría aunque no haya agente.
func HayTrabajo(procesos []string) bool {
	for _, p := range procesos {
		if !procesoOcioso(p) {
			return true
		}
	}
	return false
}

// DelWorktree filtra, de los procesos del contenedor de los agentes, los que trabajan
// sobre este worktree (lo nombran en su línea de comando).
func DelWorktree(procesos []string, worktree string) []string {
	if worktree == "" {
		return nil
	}
	var out []string
	for _, p := range procesos {
		if strings.Contains(p, worktree+"/") || strings.HasSuffix(strings.TrimSpace(p), worktree) || strings.Contains(p, worktree+" ") {
			out = append(out, p)
		}
	}
	return out
}

// UltimaActividad es lo más nuevo entre: el último archivo tocado de la rama, el fin de
// la última corrida de boxd y el último evento del WI. El paso a etapa inactiva no cuenta:
// es el reloj marcando que no hubo nada.
func UltimaActividad(w WI) time.Time {
	var t time.Time
	mas := func(s string) {
		if x, err := time.Parse(time.RFC3339, s); err == nil && x.After(t) {
			t = x
		}
	}
	if a := w.Actividad; a != nil {
		mas(a.UltimoCambio)
		if a.Etapa != EtapaInactiva && a.Etapa != EtapaSinCambios {
			mas(a.Desde)
		}
	}
	if c := w.Corrida; c != nil {
		if x, err := time.Parse(time.RFC3339, c.Inicio); err == nil {
			if fin := x.Add(time.Duration(c.MS) * time.Millisecond); fin.After(t) {
				t = fin
			}
		}
	}
	for _, e := range w.Eventos {
		if e.Que == "etapa" && (e.Valor == string(EtapaInactiva) || e.Valor == string(EtapaSinCambios)) {
			continue
		}
		if e.Que == "enfriar" {
			continue
		}
		mas(e.TS)
	}
	return t
}

// CPUAgenteQuieto: por debajo de esto, un claude/codex/orcad que no escribe hace
// rato no cuenta como vivo. 1 es un punto de porcentaje de `ps`.
const CPUAgenteQuieto = 1.0

// DebeEnfriar junta la regla de EnfriarPermitido con el tiempo quieto: N minutos sin
// gate, sin proceso de trabajo en la caja, sin agente sobre el worktree y sin escrituras.
// ocupado: boxd tiene el lock del WI o un gate admitido o en cola.
// cpuBajo: el agente sobre este worktree está medido por debajo de CPUAgenteQuieto.
// En ese caso, si tampoco escribió en el umbral, se enfría igual: el proceso sigue
// existiendo pero no está trabajando.
func DebeEnfriar(w WI, ahora time.Time, umbral time.Duration, procCaja, procAgentes []string, ocupado, cpuBajo bool) (bool, string) {
	if w.Quemada || w.Enfriada {
		return false, "already cold"
	}
	if ocupado {
		return false, "boxd is running a gate"
	}
	quieto := false
	if cpuBajo && len(procAgentes) > 0 {
		ultima := UltimaActividad(w)
		if ultima.IsZero() || ahora.Sub(ultima) >= umbral {
			quieto = true
			procAgentes = nil
			procCaja = sinAgentes(procCaja)
		}
	}
	etapa := Etapa("")
	if w.Actividad != nil {
		etapa = w.Actividad.Etapa
	}
	if !EnfriarPermitido(etapa, len(procAgentes) > 0, false, append(append([]string(nil), procCaja...), procAgentes...)) {
		return false, "agent or gate active"
	}
	if HayTrabajo(procCaja) {
		return false, "there are processes working in the box"
	}
	if len(procAgentes) > 0 {
		return false, "there are agent processes on the worktree"
	}
	ultima := UltimaActividad(w)
	if !ultima.IsZero() && ahora.Sub(ultima) < umbral {
		return false, "activity within the last " + ahora.Sub(ultima).Round(time.Minute).String()
	}
	msg := "no activity since " + ultima.Format(time.RFC3339)
	if quieto {
		msg = "agent idle, " + msg
	}
	return true, msg
}

// MuestraProc es una línea de ps con su CPU, en puntos de porcentaje.
type MuestraProc struct {
	Linea string
	CPU   float64
}

// cpuBajoDe es verdadero solo si se pudo medir y todo agente de este worktree
// está por debajo de CPUAgenteQuieto. Sin medición, no se enfría a ciegas.
func cpuBajoDe(e Enfriador, ctx context.Context, worktree string) bool {
	med, ok := e.Docker.(interface {
		Muestras(context.Context, string) ([]MuestraProc, bool)
	})
	if !ok || e.ContenedorAgentes == "" {
		return false
	}
	ms, ok := med.Muestras(ctx, e.ContenedorAgentes)
	if !ok {
		return false
	}
	vio := false
	max := 0.0
	for _, m := range ms {
		if !lineaDeAgente(m.Linea) {
			continue
		}
		if !strings.Contains(m.Linea, worktree) {
			continue
		}
		vio = true
		if m.CPU > max {
			max = m.CPU
		}
	}
	return vio && max < CPUAgenteQuieto
}

func sinAgentes(ps []string) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		if !lineaDeAgente(p) {
			out = append(out, p)
		}
	}
	return out
}

// Calefactor es lo que el enfriado necesita de docker. Docker lo cumple; los tests lo falsean.
type Calefactor interface {
	EstadoCaja(ctx context.Context, id string) string
	Parar(ctx context.Context, id string) error
	Arrancar(ctx context.Context, id string, dns []string) error
	Procesos(ctx context.Context, id string) ([]string, error)
	ProcesosDe(ctx context.Context, contenedor string) ([]string, error)
}

// LeftGates stops what a dead boxd left running in a box and lowers its ceiling.
type LeftGates interface {
	StopLeftGates(ctx context.Context, id string) (int, error)
	Aplicar(id string, maxMB, highMB int) (bool, error)
}

type ResultadoEnfriar struct {
	WI       string `json:"wi"`
	Enfriada bool   `json:"enfriada"`
	Motivo   string `json:"motivo"`
}

// Enfriador barre las cajas vivas del nodo y para las que no tienen actividad real.
type Enfriador struct {
	// Git refresca la actividad del worktree antes de decidir: lo guardado solo lo pone al
	// día un latido, y sin panel abierto puede tener horas. Nil: se decide con lo guardado.
	Git               Git
	Docker            Calefactor
	Nodo              *Nodo
	Umbral            time.Duration
	ContenedorAgentes string
	Ahora             func() time.Time
	// EditMB is the ceiling a box goes back to after stopping a gate left running in it.
	EditMB int
}

// Barrer revisa todas las cajas (o solo una). Sin aplicar dice qué haría.
func (e Enfriador) Barrer(ctx context.Context, st Store, aplicar bool, solo string) ([]ResultadoEnfriar, error) {
	ahora := time.Now()
	if e.Ahora != nil {
		ahora = e.Ahora()
	}
	umbral := e.Umbral
	if umbral <= 0 {
		umbral = EnfriarPorDefecto
	}
	todos, err := st.Lista()
	if err != nil {
		return nil, err
	}
	var agentes []string
	agentesOK := e.ContenedorAgentes == ""
	if e.ContenedorAgentes != "" {
		if p, err := e.Docker.ProcesosDe(ctx, e.ContenedorAgentes); err == nil {
			agentes, agentesOK = p, true
		}
	}
	out := []ResultadoEnfriar{}
	for _, w := range todos {
		if (solo != "" && w.ID != solo) || w.Quemada {
			continue
		}
		if e.Docker.EstadoCaja(ctx, w.ID) != "running" {
			continue
		}
		r := ResultadoEnfriar{WI: w.ID}
		if !agentesOK {
			r.Motivo = "could not read the processes of " + e.ContenedorAgentes
			out = append(out, r)
			continue
		}
		suelta, ocupado, err := st.Trabar(w.ID, false)
		if err != nil {
			return out, err
		}
		if ocupado {
			r.Motivo = "boxd is running a gate"
			out = append(out, r)
			continue
		}
		func() {
			defer suelta()
			w, err := st.Load(w.ID)
			if err != nil {
				r.Motivo = err.Error()
				return
			}
			// The lock is free: a gate still running belongs to a boxd that died. It holds memory
			// no one counts, so it is stopped and the box goes back to its editing ceiling.
			if g, ok := e.Docker.(LeftGates); ok && aplicar {
				if n, err := g.StopLeftGates(ctx, w.ID); err == nil && (n > 0 || w.Raised) {
					w.Raised = false
					if e.EditMB > 0 {
						_, _ = g.Aplicar(w.ID, e.EditMB, e.EditMB*2/3)
					}
					w.evento(ahora, "gate", "left_running", fmt.Sprintf("%d cleaned up and memory given back: the boxd that started it had died", n))
					r.Motivo = "cleaned up a gate left by a boxd that died"
					if err := st.Save(w); err != nil {
						r.Motivo = err.Error()
					}
					return
				}
			}
			if e.Git != nil {
				a, err := Observar(ctx, e.Git, w, ahora)
				if err != nil {
					r.Motivo = "could not look at the worktree: not cooling down blind"
					return
				}
				if w.Actividad == nil {
					w.Actividad = &Actividad{}
				}
				// Lo observado ahora pisa lo guardado: una etapa vieja de "gates" de un boxd
				// que murió no frena para siempre, y un archivo recién tocado sí frena.
				w.Actividad.Etapa, w.Actividad.UltimoCambio = a.Etapa, a.UltimoCambio
				w.Actividad.Desde = o(a.UltimoCambio, a.Desde)
			}
			procs, err := e.Docker.Procesos(ctx, w.ID)
			if err != nil {
				r.Motivo = "could not read the box processes"
				return
			}
			enGate := e.Nodo != nil && (e.Nodo.Corriendo(w.ID) || e.Nodo.PosicionEnCola(w.ID) != nil)
			del := DelWorktree(agentes, w.Worktree)
			si, motivo := DebeEnfriar(w, ahora, umbral, procs, del, enGate, cpuBajoDe(e, ctx, w.Worktree))
			r.Motivo = motivo
			if !si {
				return
			}
			if !aplicar {
				r.Motivo = "would cool down (dry run): " + motivo
				return
			}
			if err := e.Docker.Parar(ctx, w.ID); err != nil {
				r.Motivo = "docker stop failed: " + err.Error()
				return
			}
			w.Enfriada, w.EnfriadaDesde = true, ahora.Format(time.RFC3339)
			w.evento(ahora, "enfriar", "parada", motivo)
			if err := st.Save(w); err != nil {
				r.Motivo = err.Error()
				return
			}
			r.Enfriada = true
		}()
		out = append(out, r)
	}
	return out, nil
}

// Calentar deja la caja corriendo antes de un verbo que la usa. Si estaba parada (por el
// enfriado o por cualquier otro), la arranca y le reescribe el DNS. Sin contenedor, avisa
// cómo recrearla.
func Calentar(ctx context.Context, st Store, dk Calefactor, id string, dns []string, ahora time.Time) (bool, error) {
	estado := dk.EstadoCaja(ctx, id)
	switch estado {
	case "running":
	case "exited", "created":
		if err := dk.Arrancar(ctx, id, dns); err != nil {
			return false, err
		}
	case "":
		return false, &Error{Codigo: "caja_ausente", Mensaje: "there is no container box-" + id + ": `boxd box create --docker --apply` recreates it (the worktree stays)"}
	default:
		return false, &Error{Codigo: "caja_" + estado, Mensaje: "box box-" + id + " is " + estado}
	}
	// Sin esperar el lock: si otro boxd corre sobre este WI (un gate, o uno en cola), la caja
	// ya está arrancada y el verbo que sigue devuelve en_curso. Esperar acá colgaría hasta 60 min.
	suelta, ocupado, err := st.Trabar(id, false)
	if err != nil {
		return false, err
	}
	if ocupado {
		return estado != "running", nil
	}
	defer suelta()
	w, err := st.Load(id)
	if err != nil {
		return estado != "running", err
	}
	if w.Enfriada || estado != "running" {
		w.evento(ahora, "calentar", "arrancada", "was "+o(estado, "cold"))
		w.Enfriada, w.EnfriadaDesde = false, ""
		return true, st.Save(w)
	}
	return false, nil
}
