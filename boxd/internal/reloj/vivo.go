package reloj

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Robustez es lo que hace que un gate no muera por el nodo: admisión por memoria real,
// techo de la caja al tamaño del gate, pico medido y un reintento solo para las causas
// de infraestructura. Nil deja el comportamiento de antes (presupuesto por reservas).
type Robustez struct {
	Nodo   *Nodo
	Sensor Sensor
	Picos  Picos
	// BurstMB: lo que pide un gate sin memMb ni pico aprendido. PisoMB: el techo de edición.
	BurstMB int
	PisoMB  int
	// TopeMB: lo máximo que se le da a un gate (memoria total menos margen).
	TopeMB int
	// Reintentar: una vez, si la causa es memoria, red o timeout.
	Reintentar bool
	// Muestreo del pico. Cero: cada 2 s.
	Muestreo time.Duration
	// Avisar recibe cada cambio de lugar en la cola (nil al salir). Para el humano/agente.
	Avisar func(*EnCola)
}

// vivo envuelve al runner: antes de cada gate deja en el estado qué se está
// corriendo, le pone plazo y mide cuánto tardó. Así el panel ve el avance de
// un publicar mientras corre, no recién al final. Con Robustez, además admite el gate
// en el nodo, le ajusta la RAM de la caja, mide el pico y reintenta lo de infraestructura.
// Un gate rojo deja su Fallo legible en el estado.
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
}

func (v *vivo) guardar() { _ = v.st.Save(*v.w) }

func (v *vivo) Run(ctx context.Context, dir, nombre, cmd string) (int, string, error) {
	v.w.ponerEtapa(etapaDeGate(nombre), nombre, v.ahora())
	v.guardar()
	plazo := GateTimeoutDefault
	for _, g := range v.w.Gates {
		if g.Nombre == nombre && g.TimeoutSec > 0 {
			plazo = time.Duration(g.TimeoutSec) * time.Second
		}
	}
	necesita := 0
	if v.rob != nil {
		necesita = Necesidad(*v.w, nombre, v.rob.BurstMB, v.rob.PisoMB, v.rob.Picos)
		if v.rob.TopeMB > 0 && necesita > v.rob.TopeMB {
			necesita = v.rob.TopeMB
		}
	}
	t0 := time.Now()
	defer func() { v.tiempos[nombre] = time.Since(t0).Milliseconds() }()
	for intento := 0; ; intento++ {
		r := v.uno(ctx, dir, nombre, cmd, plazo, necesita)
		if r.err == nil && r.exit == 0 {
			if v.rob != nil && r.pico > 0 {
				_ = v.rob.Picos.Anotar(*v.w, nombre, r.pico)
			}
			if v.w.Fallo != nil && v.w.Fallo.Gate == nombre {
				v.w.Fallo = nil
			}
			if intento > 0 {
				v.w.evento(v.ahora(), "reintento", "verde", nombre)
			}
			return 0, r.cola, nil
		}
		// El mismo rojo que ya tenía la base no es un fallo de esta caja.
		if r.err == nil && preexisting(v.w.Baseline, nombre, r.exit) {
			return r.exit, r.cola, nil
		}
		causa, tests := ClasificarGate(r.exit, r.cola, r.oom)
		if r.admision != nil {
			causa = CausaMemoria
		}
		f := &Fallo{
			Gate: nombre, Corrida: v.tipo, Causa: causa, Exit: r.exit, DuracionMS: r.ms, PicoMB: r.pico,
			TS: v.ahora().Format(time.RFC3339), Reintentos: intento, PedidoMB: necesita, Tests: tests,
			Salida: Redactar(ColaLineas(r.cola, LineasFallo)),
		}
		// Lo que no entró en el nodo ya esperó su cola entera: no se vuelve a esperar.
		puedeReintentar := v.rob != nil && v.rob.Reintentar && intento == 0 && EsInfra(causa) && r.admision == nil
		if puedeReintentar {
			if causa == CausaMemoria {
				nueva := maxInt(necesita*3/2, redondeo256(r.pico*3/2))
				if v.rob.TopeMB > 0 && nueva > v.rob.TopeMB {
					nueva = v.rob.TopeMB
				}
				necesita = nueva
			}
			v.w.evento(v.ahora(), "reintento", causa, fmt.Sprintf("%s: exit %d, se reintenta una vez con %s", nombre, r.exit, gb(necesita)))
			v.guardar()
			continue
		}
		f.Escalado = !EsInfra(causa) || intento > 0 || r.admision != nil
		libres := 0
		if v.rob != nil && v.rob.Nodo != nil {
			libres = v.rob.Nodo.Foto(ctx).LibresMB
		}
		if r.admision != nil {
			f.Diagnostico = "No hubo memoria para el gate: " + r.admision.Mensaje
		} else {
			f.Diagnostico = Diagnosticar(*f, libres)
		}
		v.w.Fallo = f
		v.w.evento(v.ahora(), "fallo", causa, f.Diagnostico)
		return r.exit, r.cola, r.err
	}
}

type corridaGate struct {
	exit     int
	cola     string
	err      error
	pico     int
	oom      bool
	ms       int64
	admision *Error
}

// uno corre el gate una vez: admisión, techo de la caja, muestreo del pico.
func (v *vivo) uno(ctx context.Context, dir, nombre, cmd string, plazo time.Duration, necesita int) corridaGate {
	id := v.w.ID
	if v.rob != nil && v.rob.Nodo != nil {
		soltar, err := v.rob.Nodo.Admitir(ctx, id, nombre, necesita, func(c *EnCola) {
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
		defer soltar()
	}
	if v.rob != nil && v.mem != nil && necesita > 0 {
		if _, err := v.mem.Aplicar(id, necesita, necesita*8/10); err == nil && necesita > v.pedido {
			v.pedido = necesita
		}
	}
	var sensor Sensor
	if v.rob != nil {
		sensor = v.rob.Sensor
	}
	oom0, oomOK := 0, false
	if sensor != nil {
		oom0, oomOK = sensor.OOMKills(ctx, id)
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
	t0 := time.Now()
	exit, cola, err := v.dentro.Run(cctx, dir, nombre, cmd)
	cancel()
	close(fin)
	wg.Wait()
	r := corridaGate{exit: exit, cola: cola, err: err, pico: pico, ms: time.Since(t0).Milliseconds()}
	if err != nil {
		r.exit = -1
	}
	if sensor != nil && oomOK {
		if n, ok := sensor.OOMKills(ctx, id); ok && n > oom0 {
			r.oom = true
		}
	}
	return r
}

// cerrarCorrida anota el resumen de la corrida y deja la etapa como quedó el
// worktree. Devuelve el WI listo para guardar.
func cerrarCorrida(ctx context.Context, w *WI, inf *Informe, tipo string, inicio time.Time, t0 time.Time, tiempos map[string]int64, g Git, ahora time.Time) {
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
	w.ponerEtapa(EtapaInactiva, "terminó "+tipo, ahora)
}
