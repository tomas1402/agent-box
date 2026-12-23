package reloj

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Robustez es lo que hace que un gate no muera por el nodo: admisión por memoria real,
// techo de la caja al tamaño del gate, pico medido y un reintento solo para memoria y red.
// Nil deja el comportamiento de antes (presupuesto por reservas).
type Robustez struct {
	Nodo   *Nodo
	Sensor Sensor
	Picos  Picos
	// BurstMB: lo que pide un gate sin memMb ni pico aprendido. PisoMB: el techo de edición.
	BurstMB int
	PisoMB  int
	// TopeMB: lo máximo que se le da a un gate (--presupuesto-mb). Además nunca más que la
	// memoria total del nodo menos el margen.
	TopeMB int
	// Reintentar: una vez, si la causa es memoria o red. Un timeout no se reintenta.
	Reintentar bool
	// Muestreo del pico (respaldo de memory.peak). Cero: cada 2 s.
	Muestreo time.Duration
	// Avisar recibe cada cambio de lugar en la cola (nil al salir). Para el humano/agente.
	Avisar func(*EnCola)
	// Rearrancar levanta la caja cuando docker dice que murió (y le reescribe el DNS).
	// Nil: boxd no puede arrancarla y el gate falla diciéndolo.
	Rearrancar func(ctx context.Context, id string) error
}

// Forense es lo que boxd le pregunta a docker por la caja antes y después de un gate.
// Docker lo cumple; un Sensor que no lo cumple deja solo la cuenta de oom_kill del cgroup.
type Forense interface {
	Fin(ctx context.Context, id string) (FinCaja, bool)
}

// Cronista lee los eventos de docker del contenedor en una ventana de tiempo. Opcional en
// el Sensor; Docker lo cumple.
type Cronista interface {
	Eventos(ctx context.Context, id string, desde, hasta time.Time) (EventosCaja, bool)
}

// MedidorPico lee memory.peak del gate (ver Docker.MedirPico). Opcional en el Sensor.
type MedidorPico interface {
	MedirPico(ctx context.Context, id string) func() (int, bool)
}

// tope es lo máximo que este nodo le da a un gate, y de dónde sale ese número.
func (r *Robustez) tope() (int, string) {
	mb, origen := r.TopeMB, "--budget-mb"
	if r.Nodo != nil {
		if total, _, _ := r.Nodo.memoria(); total > 0 {
			if m := total - r.Nodo.margen(); m > 0 && (mb <= 0 || m < mb) {
				mb, origen = m, "the total node memory minus --margin-mb"
			}
		}
	}
	return mb, origen
}

// vivo envuelve al runner: antes de cada gate deja en el estado qué se está
// corriendo, le pone plazo y mide cuánto tardó. Así el panel ve el avance de
// un publicar mientras corre, no recién al final. Con Robustez, además admite el gate
// en el nodo, le ajusta la RAM de la caja, mide el pico, mira si la caja murió y reintenta
// lo de infraestructura. Un gate rojo deja su Fallo legible en el estado.
type vivo struct {
	st      Store
	w       *WI
	dentro  Runner
	ahora   func() time.Time
	tiempos map[string]int64
	rob     *Robustez
	mem     Memoria
	// pedido: el mayor techo que se le dio a la caja en esta corrida.
	pedido int
	// tipo: paso, publicar o preparar (va al Fallo).
	tipo string
	// taken: someone took the box down in this run. The gates left do not bring it back.
	taken bool
	// swept: this run already looked for gates left running by a boxd that died.
	swept bool
	// delNodo: gates cuyo rojo fue del nodo y no del código. La base no los excusa.
	delNodo map[string]bool
}

// excusado dice si el rojo de un gate es el mismo que ya tenía la base. Un rojo del nodo
// no lo es nunca, aunque el exit coincida.
func (v *vivo) excusado(nombre string, exit int) bool {
	return !v.delNodo[nombre] && preexisting(v.w.Baseline, nombre, exit)
}

func (v *vivo) guardar() { _ = v.st.Save(*v.w) }

// rearrancar levanta la caja que docker dio por muerta y lo deja en los eventos.
func (v *vivo) rearrancar(ctx context.Context, gate string, fin FinCaja) error {
	if v.rob == nil || v.rob.Rearrancar == nil {
		return &Error{Codigo: "caja_muerta", Mensaje: "boxd has no way to start it in this run"}
	}
	if err := v.rob.Rearrancar(ctx, v.w.ID); err != nil {
		v.w.evento(v.ahora(), "caja", "no_arranca", gate+": "+fin.String()+": "+err.Error())
		v.guardar()
		return err
	}
	v.w.evento(v.ahora(), "caja", "rearrancada", gate+": "+fin.String())
	v.guardar()
	return nil
}

func (v *vivo) Run(ctx context.Context, dir, nombre, cmd string) (int, string, error) {
	v.w.ponerEtapa(etapaDeGate(nombre), nombre, v.ahora())
	v.guardar()
	plazo := GateTimeoutDefault
	for _, g := range v.w.Gates {
		if g.Nombre == nombre && g.TimeoutSec > 0 {
			plazo = time.Duration(g.TimeoutSec) * time.Second
		}
	}
	necesita, tope, origen := 0, 0, ""
	if v.rob != nil {
		necesita = Necesidad(*v.w, nombre, v.rob.BurstMB, v.rob.PisoMB, v.rob.Picos)
		tope, origen = v.rob.tope()
		// What was learned never asks for more than the node can give once its gates end: it would
		// wait forever at the head of the queue. What the harness declares and the retry with
		// double are not touched.
		if v.rob.Nodo != nil {
			if r := v.rob.Nodo.reachable(ctx); r > 0 && necesita > r {
				necesita = minEntero(necesita, maxInt(Necesidad(*v.w, nombre, v.rob.BurstMB, v.rob.PisoMB, Picos{}), r))
			}
		}
		if tope > 0 && necesita > tope {
			necesita = tope
		}
	}
	t0 := time.Now()
	defer func() { v.tiempos[nombre] = time.Since(t0).Milliseconds() }()
	for intento := 0; ; intento++ {
		r := v.uno(ctx, dir, nombre, cmd, plazo, necesita)
		if r.err == nil && r.exit == 0 {
			if v.rob != nil {
				_ = v.rob.Picos.AnotarVerde(*v.w, nombre, r.pico, r.techo)
			}
			if v.w.Fallo != nil && v.w.Fallo.Gate == nombre {
				v.w.Fallo = nil
			}
			delete(v.delNodo, nombre)
			if intento > 0 {
				v.w.evento(v.ahora(), "reintento", "verde", nombre)
			}
			return 0, r.cola, nil
		}
		// La caja murió durante el gate: se levanta ya, haya reintento o no. Si no, los
		// gates que siguen (y el agente) encuentran "container is not running".
		var rearranque error
		if r.muerta && r.noCorrio == "" && !r.killed {
			rearranque = v.rearrancar(ctx, nombre, r.fin)
		}
		if ctx.Err() != nil {
			// boxd was told to stop: says nothing about the code or the node, and nothing is learned.
			if v.delNodo == nil {
				v.delNodo = map[string]bool{}
			}
			v.delNodo[nombre] = true
			v.w.Fallo = &Fallo{Gate: nombre, Corrida: v.tipo, Causa: CausaCancelada, Exit: exitCanceled, DuracionMS: r.ms, PicoMB: r.pico,
				TS: v.ahora().Format(time.RFC3339), Reintentos: intento, PedidoMB: necesita, Escalado: true,
				Diagnostico: "boxd was told to stop during gate " + nombre + ": run it again to get a result",
				Salida:      Redactar(ColaLineas(r.cola, LineasFallo))}
			v.w.evento(v.ahora(), "fallo", CausaCancelada, v.w.Fallo.Diagnostico)
			return exitCanceled, r.cola, nil
		}
		causa, tests := ClasificarGate(r.exit, r.cola, r.oom)
		if r.admision != nil || r.sinTecho {
			causa = CausaMemoria
		}
		if r.killed {
			v.taken = true
			causa, tests = CausaDetenida, nil
		}
		// El plazo confirmado por boxd gana, aunque además haya habido un OOM: un gate que
		// ya gastó su plazo entero no se vuelve a correr.
		if r.plazo {
			causa = CausaTimeout
		}
		// El mismo rojo que ya tenía la base no es un fallo de esta caja. Pero lo que es del
		// nodo (memoria, plazo, caja muerta, gate que no corrió, reporte que falta) no se
		// tapa con la base: ese exit no dice nada del código.
		delNodo := causa == CausaMemoria || causa == CausaTimeout || r.muerta || r.killed || r.noCorrio != "" || reSinReporte.MatchString(r.cola)
		if delNodo {
			if v.delNodo == nil {
				v.delNodo = map[string]bool{}
			}
			v.delNodo[nombre] = true
		}
		if r.err == nil && !delNodo && preexisting(v.w.Baseline, nombre, r.exit) {
			return r.exit, r.cola, nil
		}
		techo := maxInt(r.techo, necesita)
		if r.oom {
			// Solo la primera muerte de la corrida: si el reintento con el doble también
			// muere, anotar ese techo haría que el repo entero pida cuatro veces más por una
			// rama con una fuga.
			if v.rob != nil && intento == 0 {
				_ = v.rob.Picos.AnotarOOM(*v.w, nombre, techo)
			}
			r.cola += "\n[boxd] " + etiquetaOOM(nombre, techo)
		}
		f := &Fallo{
			Gate: nombre, Corrida: v.tipo, Causa: causa, Exit: r.exit, DuracionMS: r.ms, PicoMB: r.pico,
			TS: v.ahora().Format(time.RFC3339), Reintentos: intento, PedidoMB: necesita, Tests: tests,
			Salida: Redactar(ColaLineas(r.cola, LineasFallo)),
		}
		// Lo que no entró en el nodo ya esperó su cola entera, y lo que no llegó a correr no
		// cambia por repetirlo: no se reintenta.
		reintentable := v.rob != nil && v.rob.Reintentar && intento == 0 && SeReintenta(causa) && r.admision == nil && r.noCorrio == ""
		motivo, nueva := "", necesita
		if reintentable && rearranque != nil {
			motivo = "Not retrying: the box died and could not be restarted (" + rearranque.Error() + ")"
		}
		if reintentable && motivo == "" && causa == CausaMemoria {
			// El doble del techo con el que murió. Si no puede subir, repetirlo con lo mismo
			// es gastar otra corrida para morir igual.
			nueva = necesita * 2
			if tope > 0 && nueva > tope {
				nueva = tope
			}
			if nueva <= necesita {
				motivo = fmt.Sprintf("Not retrying: it already ran with %d MB, which is the most this node gives a gate (%s); with the same limit it would die again", necesita, origen)
			}
		}
		if reintentable && motivo == "" {
			v.w.evento(v.ahora(), "reintento", causa, fmt.Sprintf("%s: exit %d, retrying once with %s", nombre, r.exit, gb(nueva)))
			necesita = nueva
			v.guardar()
			continue
		}
		f.Escalado = !SeReintenta(causa) || intento > 0 || r.admision != nil || r.noCorrio != "" || motivo != ""
		libres := 0
		if v.rob != nil && v.rob.Nodo != nil {
			libres = v.rob.Nodo.Foto(ctx).LibresMB
		}
		switch {
		case r.admision != nil:
			f.Diagnostico = "There was no memory for the gate: " + r.admision.Mensaje
		case r.noCorrio != "" && !r.killed:
			f.Diagnostico = "Gate " + nombre + " did not run: " + r.noCorrio
		case r.oom:
			f.Diagnostico = diagnosticoOOM(nombre, techo, r, intento, libres, rearranque)
			if causa == CausaTimeout {
				f.Diagnostico += ". It also exceeded its time limit: not retrying"
			}
		case causa == CausaDetenida:
			f.Diagnostico = "The box was stopped or removed from outside before gate " + nombre + " ended: it is not a lack of memory and boxd neither restarts it nor retries"
		default:
			f.Diagnostico = Diagnosticar(*f, libres)
			if r.muerta {
				f.Diagnostico = "The box died during the gate (" + r.fin.String() + ")" + textoRearranque(rearranque) + ". " + f.Diagnostico
			}
		}
		if motivo != "" {
			f.Diagnostico += ". " + motivo
		}
		v.w.Fallo = f
		v.w.evento(v.ahora(), "fallo", causa, f.Diagnostico)
		return r.exit, r.cola, r.err
	}
}

// etiquetaOOM es el mensaje corto de un gate que murió por memoria.
func etiquetaOOM(gate string, techoMB int) string {
	return fmt.Sprintf("oom (gate %s, limit %d MB)", gate, techoMB)
}

func textoRearranque(err error) string {
	if err != nil {
		return " and boxd could not restart it"
	}
	return "; boxd restarted it with its DNS, but what the setup or the agent left running inside does not come back by itself"
}

func diagnosticoOOM(gate string, techoMB int, r corridaGate, intento, libresMB int, rearranque error) string {
	d := etiquetaOOM(gate, techoMB) + ": "
	if r.muerta {
		d += r.fin.String() + ". The whole box died" + textoRearranque(rearranque)
	} else {
		d += "the box cgroup counted an oom_kill during the gate"
	}
	if intento > 0 {
		d += ". It is the second time: the retry already ran with twice as much"
	}
	if libresMB > 0 {
		d += ". The node has " + gb(libresMB) + " free"
	}
	return d
}

type corridaGate struct {
	exit     int
	cola     string
	err      error
	pico     int
	oom      bool
	ms       int64
	admision *Error
	// techo: el techo de memoria que la caja tenía aplicado en esta corrida (0: no se sabe).
	techo int
	// noCorrio: por qué el gate no llegó a correr. sinTecho: fue por no poder subir el techo.
	noCorrio string
	sinTecho bool
	// plazo: el plazo que boxd le puso al gate venció (lo dice su contexto, no la salida).
	plazo bool
	// muerta: docker dice que el contenedor no corre. fin: cómo terminó.
	muerta bool
	fin    FinCaja
	// killed: someone stopped or removed the box during the gate, and nothing says it ran out of memory.
	killed bool
}

// takenDown is the result of a gate whose box was stopped or removed before it could run.
func takenDown() corridaGate {
	r := noCorrio("the box was stopped or removed from outside")
	r.killed, r.exit = true, 137
	return r
}

func noCorrio(motivo string) corridaGate {
	return corridaGate{exit: 1, cola: "[boxd] the gate did not run: " + motivo, noCorrio: motivo}
}

// uno corre el gate una vez: caja viva, admisión, techo de la caja, pico y cómo terminó.
func (v *vivo) uno(ctx context.Context, dir, nombre, cmd string, plazo time.Duration, necesita int) corridaGate {
	id := v.w.ID
	var sensor Sensor
	var forense Forense
	var medidor MedidorPico
	if v.rob != nil {
		sensor = v.rob.Sensor
		forense, _ = sensor.(Forense)
		medidor, _ = sensor.(MedidorPico)
	}
	if ctx.Err() != nil {
		r := noCorrio("boxd was told to stop")
		r.exit = exitCanceled
		return r
	}
	if v.taken {
		return takenDown()
	}
	if s, ok := sensor.(interface {
		StopLeftGates(context.Context, string) (int, error)
	}); ok && !v.swept {
		v.swept = true
		if n, _ := s.StopLeftGates(ctx, id); n > 0 {
			v.w.evento(v.ahora(), "gate", "left_running", fmt.Sprintf("%d cleaned up before %s: the boxd that started it had died", n, nombre))
			v.guardar()
		}
	}
	// Un gate anterior (o un OOM entre verbos) pudo matar la caja: se levanta antes de correr.
	if forense != nil {
		if fin, ok := forense.Fin(ctx, id); ok && !fin.Corre() {
			if err := v.rearrancar(ctx, nombre, fin); err != nil {
				r := noCorrio("the box is not running (" + fin.String() + ") and could not be started: " + err.Error())
				r.muerta, r.fin = true, fin
				return r
			}
		}
	}
	if v.rob != nil && v.rob.Nodo != nil {
		queued, since := false, time.Now()
		soltar, err := v.rob.Nodo.Admitir(ctx, id, nombre, necesita, func(c *EnCola) {
			queued = true
			v.w.Cola = c
			v.guardar()
			if v.rob.Avisar != nil {
				v.rob.Avisar(c)
			}
		})
		if v.w.Cola != nil {
			v.w.Cola = nil
			v.guardar()
		}
		if err != nil {
			er, ok := err.(*Error)
			if !ok {
				er = &Error{Codigo: "admision", Mensaje: err.Error()}
			}
			return corridaGate{exit: 1, cola: "[boxd] " + er.Mensaje, admision: er}
		}
		// El runner no vuelve de un plazo vencido hasta matar el grupo del gate y confirmar
		// (o agotar la espera): la reserva del nodo se suelta recién ahí.
		defer soltar()
		// The wait can last an hour: a box taken down meanwhile would look like one that died in the gate.
		if queued && forense != nil {
			if fin, ok := forense.Fin(ctx, id); !ok || !fin.Corre() {
				var ev EventosCaja
				if cron, has := sensor.(Cronista); has {
					ev, _ = cron.Eventos(ctx, id, since, time.Now())
				}
				if ev.Killed && ev.Murio && !ev.OOM && !fin.OOMKilled {
					r := takenDown()
					r.muerta, r.fin = true, fin
					return r
				}
				// It died on its own (an OOM of what the agent left running): same as before the queue.
				if ok {
					if err := v.rearrancar(ctx, nombre, fin); err != nil {
						r := noCorrio("the box died in the queue (" + fin.String() + ") and could not be started: " + err.Error())
						r.muerta, r.fin = true, fin
						return r
					}
				}
			}
		}
	}
	techo := 0
	if v.rob != nil && v.mem != nil && necesita > 0 {
		v.w.Raised = true
		v.guardar()
		// El bool de Aplicar no dice nada (docker nunca escribe memory.high): solo el error.
		if _, err := v.mem.Aplicar(id, necesita, necesita*8/10); err != nil {
			// Subiendo: sin el techo el gate correría con el de edición y moriría por memoria
			// sin decir por qué. Bajando: correría con más de lo que reservó en el nodo, y un
			// reintento por OOM calcularía el doble desde un número que no es el real. En los
			// dos casos el techo de la caja no es el pedido: no corre.
			r := noCorrio(fmt.Sprintf("could not set the box memory limit to %d MB (%v)", necesita, err))
			r.sinTecho = true
			return r
		}
		techo = necesita
		if necesita > v.pedido {
			v.pedido = necesita
		}
	}
	oom0, oomOK := 0, false
	if sensor != nil {
		oom0, oomOK = sensor.OOMKills(ctx, id)
	}
	var leerPico func() (int, bool)
	if medidor != nil {
		leerPico = medidor.MedirPico(ctx, id)
	}
	pico := 0
	var mu sync.Mutex
	fin := make(chan struct{})
	var wg sync.WaitGroup
	if sensor != nil {
		cada := v.rob.Muestreo
		if cada <= 0 {
			cada = 2 * time.Second
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			tick := time.NewTicker(cada)
			defer tick.Stop()
			for {
				if u, ok := sensor.UsoMB(ctx, id); ok {
					mu.Lock()
					if u > pico {
						pico = u
					}
					mu.Unlock()
				}
				select {
				case <-fin:
					return
				case <-tick.C:
				}
			}
		}()
	}
	cctx, cancel := context.WithTimeout(ctx, plazo)
	// t0 es el inicio de ESTE intento, con precisión de nanosegundos: los eventos de docker
	// anteriores (el OOM del intento previo) no son de esta corrida.
	t0 := time.Now()
	exit, cola, err := v.dentro.Run(cctx, dir, nombre, cmd)
	// Que el plazo venció lo sabe boxd por su propio reloj, no por lo que diga la salida.
	vencio := cctx.Err() == context.DeadlineExceeded
	cancel()
	close(fin)
	wg.Wait()
	// memory.peak del gate gana al muestreo, que entre dos lecturas no ve un pico corto. No
	// se descarta por estar cerca del techo: no hay forma de medir cuánto de ese pico era
	// cache recuperable, y un pico real perdido es un OOM la próxima vez. Que la cache lo
	// infle no hace crecer el pedido: pedidoAprendido no pasa del techo con el que pasó.
	if leerPico != nil {
		if p, ok := leerPico(); ok && p > pico {
			pico = p
		}
	}
	r := corridaGate{exit: exit, cola: cola, err: err, pico: pico, techo: techo, plazo: vencio, ms: time.Since(t0).Milliseconds()}
	if err != nil {
		r.exit = -1
	}
	if sensor != nil && oomOK {
		if n, ok := sensor.OOMKills(ctx, id); ok && n > oom0 {
			r.oom = true
		}
	}
	// Bajo gVisor el OOM mata el contenedor entero y el cgroup desaparece: lo único que
	// queda es lo que docker anotó.
	if sensor != nil && (r.exit != 0 || err != nil) && ctx.Err() == nil {
		f, ok, ev := v.forenseTrasElGate(ctx, sensor, t0)
		switch {
		case ok && !f.Corre():
			r.muerta, r.fin = true, f
		case ev.Murio:
			// docker anotó la muerte del contenedor durante el gate aunque el inspect no
			// llegó a mostrarla (o alguien ya lo arrancó de nuevo).
			r.muerta, r.fin = true, FinCaja{Estado: "exited", OOMKilled: ev.OOM, Exit: ev.Exit, PorEventos: true}
		}
		// A signal the box survives (HUP) is not this: it has to be dead.
		r.killed = ev.Killed && (r.muerta || ev.Murio) && !ev.OOM && !r.fin.OOMKilled && !r.oom
		if !r.killed && ((r.muerta && r.fin.OOM()) || ev.OOM || (ev.Murio && ev.Exit == 137)) {
			r.oom = true
		}
	}
	return r
}

// PlazoForense: el total de lo que boxd le pregunta a docker después de un gate rojo.
// esperasSondeo: cuánto se espera entre una vuelta y la siguiente (la última se repite).
// Cada llamada a docker tiene además su propio tope de 60 s, que acá no puede mandar.
// Se cambian en los tests.
var (
	PlazoForense  = 5 * time.Second
	esperasSondeo = []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond}
)

// forenseTrasElGate pregunta a docker qué le pasó a la caja durante un gate rojo, sea cual
// sea su exit y su salida: los eventos oom y die del contenedor posteriores al inicio de
// este intento, y cómo quedó (inspect). docker puede publicar el evento, o anotar la muerte,
// un rato después de que el gate volvió: se pregunta en bucle hasta encontrar un oom, un die
// o un contenedor que no corre, o hasta agotar PlazoForense. Un gate rojo común paga ese
// plazo entero: es el precio de no perder un OOM.
func (v *vivo) forenseTrasElGate(ctx context.Context, sensor Sensor, desde time.Time) (FinCaja, bool, EventosCaja) {
	cron, _ := sensor.(Cronista)
	forense, _ := sensor.(Forense)
	var ev EventosCaja
	var f FinCaja
	ok := false
	if cron == nil && forense == nil {
		return f, ok, ev
	}
	ctx, cancel := context.WithTimeout(ctx, PlazoForense)
	defer cancel()
	id := v.w.ID
	for i := 0; ; i++ {
		if cron != nil {
			if e, eok := cron.Eventos(ctx, id, desde, time.Now()); eok {
				ev = e
			}
		}
		if forense != nil {
			if g, gok := forense.Fin(ctx, id); gok {
				f, ok = g, true
			}
		}
		if ev.OOM || ev.Murio || (ok && !f.Corre()) {
			// inspect can show the death before its events were read: they say whether someone
			// took the box down.
			if cron != nil && !ev.OOM && !ev.Murio {
				if e, eok := cron.Eventos(ctx, id, desde, time.Now()); eok {
					ev = e
				}
			}
			return f, ok, ev
		}
		select {
		case <-ctx.Done():
			return f, ok, ev
		case <-time.After(esperasSondeo[minEntero(i, len(esperasSondeo)-1)]):
		}
	}
}

func minEntero(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// cerrarCorrida anota el resumen de la corrida y deja la etapa como quedó el
// worktree. Devuelve el WI listo para guardar.
func cerrarCorrida(ctx context.Context, w *WI, inf *Informe, tipo string, inicio time.Time, t0 time.Time, tiempos map[string]int64, g Git, ahora time.Time) {
	w.Raised = false
	c := &Corrida{Tipo: tipo, Inicio: inicio.Format(time.RFC3339), MS: time.Since(t0).Milliseconds(), Codigo: inf.Codigo}
	for i := range inf.Gates {
		gi := &inf.Gates[i]
		gi.MS = tiempos[gi.Nombre]
		c.Gates = append(c.Gates, GateResumido{
			Nombre: gi.Nombre, Exit: gi.Exit, MS: gi.MS,
			Verde: gi.Exit == 0 || gi.Preexisting || gi.Reemplazado,
		})
	}
	w.Corrida = c
	w.evento(ahora, "corrida", tipo, inf.Codigo)
	if w.Fase == Listo {
		w.Actividad = nil
		w.Fallo = nil
		return
	}
	if g != nil {
		if a, err := Observar(ctx, g, *w, ahora); err == nil {
			w.ponerEtapa(a.Etapa, a.Detalle, ahora)
			w.Actividad.Archivos = a.Archivos
			w.Actividad.UltimoCambio = a.UltimoCambio
			return
		}
	}
	w.ponerEtapa(EtapaInactiva, "finished "+tipo, ahora)
}
