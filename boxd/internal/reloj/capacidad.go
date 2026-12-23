package reloj

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Admisión de gates por memoria REAL del nodo, no por la suma de techos reservados.
//
// Un gate entra si MemAvailable del host, menos el margen de seguridad y menos lo que
// todavía no consumieron los gates que ya corren (su pedido menos su uso actual), cubre
// lo que pide. Además hay un tope de gates a la vez por CPU. Lo que no entra espera en
// una cola por nodo (FIFO); un gate pesado siempre pasa por la cola, así dos suites
// grandes no arrancan juntas salvo que la memoria alcance para las dos.
//
// Todo vive en <estado-dir>/capacidad/ (subdirectorio: Store.Lista no lo lee como WI):
//
//	cap.lock                     flock: una admisión a la vez
//	corriendo/<wi>__<gate>__<pid>.json
//	cola/<seq>__<wi>__<pid>.json
//
// Un archivo cuyo pid ya no vive es de un boxd muerto y se borra en la pasada siguiente.

const (
	MargenPorDefectoMB   = 1024
	PesadoPorDefectoMB   = 3072
	ColaMaxPorDefecto    = 60 * time.Minute
	SondeoColaPorDefecto = 5 * time.Second
	// AlertaPorDefectoPct: a partir de acá no entra una suite nueva. El corte
	// que mata a la más grande sigue en el vigía (MEM_CORTE_PCT, 90).
	AlertaPorDefectoPct = 80
)

// SlotsPorDefecto es la mitad de los núcleos, al menos uno: una suite de jest ya usa varios.
func SlotsPorDefecto() int {
	n := runtime.NumCPU() / 2
	if n < 1 {
		n = 1
	}
	return n
}

// LeerMeminfo devuelve MemTotal y MemAvailable en MB.
func LeerMeminfo(ruta string) (total, disp int, err error) {
	f, err := os.Open(ruta)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		c := strings.Fields(sc.Text())
		if len(c) < 2 {
			continue
		}
		kb, e := strconv.Atoi(c[1])
		if e != nil {
			continue
		}
		switch c[0] {
		case "MemTotal:":
			total = kb / 1024
		case "MemAvailable:":
			disp = kb / 1024
		}
	}
	if total == 0 {
		return 0, 0, &Error{Codigo: "meminfo", Mensaje: "no MemTotal in " + ruta}
	}
	return total, disp, nil
}

// Sensor lee el cgroup de la caja: uso actual y cuántas veces mató el OOM killer.
type Sensor interface {
	UsoMB(ctx context.Context, id string) (int, bool)
	OOMKills(ctx context.Context, id string) (int, bool)
}

// Capacidad es la foto del nodo que sale en `latido` (datos.capacidad) y en `lista --metricas`.
type Capacidad struct {
	MemTotalMB      int `json:"memTotalMb"`
	MemDisponibleMB int `json:"memDisponibleMb"`
	// ReservadoMB: lo que los gates que corren pidieron y todavía no consumieron.
	ReservadoMB    int `json:"reservadoMb"`
	GatesCorriendo int `json:"gatesCorriendo"`
	Cola           int `json:"cola"`
	// LibresMB = disponible - margen - reservado: lo que un gate nuevo puede pedir ya.
	LibresMB int `json:"libresMb"`
	MargenMB int `json:"margenMb"`
	Slots    int `json:"slots"`
	// Fuente: meminfo (memoria real del host) o presupuesto (sin /proc/meminfo, p. ej. la Mac).
	Fuente string `json:"fuente"`
}

// EnCola es la espera de una caja: posición 1 es la próxima.
type EnCola struct {
	Posicion int    `json:"posicion"`
	Motivo   string `json:"motivo"`
	Desde    string `json:"desde,omitempty"`
	Gate     string `json:"gate,omitempty"`
}

type ticket struct {
	WI         string `json:"wi"`
	Gate       string `json:"gate"`
	NecesitaMB int    `json:"necesitaMb"`
	Pid        int    `json:"pid"`
	Desde      string `json:"desde"`
	Motivo     string `json:"motivo,omitempty"`
	archivo    string
}

// Nodo admite gates. Los campos en cero toman el default.
type Nodo struct {
	Dir       string
	MargenMB  int
	Slots     int
	PesadoMB  int
	MaxEspera time.Duration
	Sondeo    time.Duration
	// Mem devuelve total y disponible en MB. Nil: /proc/meminfo.
	Mem func() (int, int, error)
	// PresupuestoMB es el total cuando no hay /proc/meminfo (la Mac): ahí lo disponible
	// es el presupuesto menos lo pedido por los gates que corren.
	PresupuestoMB int
	Sensor        Sensor
	Dormir        func(time.Duration)
	Ahora         func() time.Time
	Pid           int
	Vivo          func(pid int) bool
	// AlertaPct: uso de la memoria a partir del cual no entra una suite nueva.
	// 0 usa AlertaPorDefectoPct.
	AlertaPct int
	// NoWait: if it does not fit right now, Admitir returns "sin_lugar" without queueing,
	// and it never goes ahead of a queued gate.
	NoWait bool
}

// aloneMax is how long the first gate in the queue waits for memory with nothing else running.
const aloneMax = 10 * time.Minute

// ExternalPrefix marks a reservation that is not a gate: ":" cannot be part of a work item id.
const ExternalPrefix = "ext:"

// gatesOnly counts the running tickets that take a parallel-gate slot.
func gatesOnly(running []ticket) int {
	n := 0
	for _, t := range running {
		if !strings.HasPrefix(t.WI, ExternalPrefix) {
			n++
		}
	}
	return n
}

func (n Nodo) margen() int {
	if n.MargenMB > 0 {
		return n.MargenMB
	}
	return MargenPorDefectoMB
}

func (n Nodo) slots() int {
	if n.Slots > 0 {
		return n.Slots
	}
	return SlotsPorDefecto()
}

func (n Nodo) alertaPct() int {
	if n.AlertaPct > 0 {
		return n.AlertaPct
	}
	return AlertaPorDefectoPct
}

func usoPct(c Capacidad) int {
	if c.MemTotalMB <= 0 {
		return 0
	}
	usado := c.MemTotalMB - c.MemDisponibleMB
	if usado < 0 {
		usado = 0
	}
	return usado * 100 / c.MemTotalMB
}

func (n Nodo) pesado() int {
	if n.PesadoMB > 0 {
		return n.PesadoMB
	}
	return PesadoPorDefectoMB
}

func (n Nodo) pid() int {
	if n.Pid > 0 {
		return n.Pid
	}
	return os.Getpid()
}

func (n Nodo) ahora() time.Time {
	if n.Ahora != nil {
		return n.Ahora()
	}
	return time.Now()
}

func (n Nodo) vivo(pid int) bool {
	if n.Vivo != nil {
		return n.Vivo(pid)
	}
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// memoria devuelve total, disponible y la fuente.
func (n Nodo) memoria() (int, int, string) {
	if n.Mem != nil {
		if t, d, err := n.Mem(); err == nil {
			return t, d, "meminfo"
		}
	} else if t, d, err := LeerMeminfo("/proc/meminfo"); err == nil {
		return t, d, "meminfo"
	}
	return n.PresupuestoMB, -1, "presupuesto"
}

func (n Nodo) trabar() (func(), error) {
	if err := os.MkdirAll(filepath.Join(n.Dir, "corriendo"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(n.Dir, "cola"), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(n.Dir, "cap.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// leer devuelve los tickets vivos de un subdirectorio, ordenados por nombre (en cola, por
// llegada). Los de procesos muertos (o ilegibles) no cuentan; solo se borran con limpiar,
// que se usa con cap.lock tomado: un lector sin lock no puede borrar un ticket a medio escribir.
func (n Nodo) leer(sub string, limpiar ...bool) []ticket {
	dir := filepath.Join(n.Dir, sub)
	ents, _ := os.ReadDir(dir)
	var out []ticket
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(p)
		var t ticket
		if err != nil || json.Unmarshal(b, &t) != nil || !n.vivo(t.Pid) {
			if len(limpiar) > 0 && limpiar[0] {
				_ = os.Remove(p)
			}
			continue
		}
		t.archivo = p
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].archivo < out[j].archivo })
	return out
}

var reNombreSeguro = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func (n Nodo) escribir(sub, nombre string, t ticket) (string, error) {
	p := filepath.Join(n.Dir, sub, reNombreSeguro.ReplaceAllString(nombre, "_")+".json")
	b, _ := json.Marshal(t)
	if err := os.WriteFile(p+".tmp", b, 0o644); err != nil {
		return "", err
	}
	return p, os.Rename(p+".tmp", p)
}

// reservado suma, de los gates que corren, lo que pidieron y todavía no usan.
func (n Nodo) reservado(ctx context.Context, corr []ticket) int {
	suma := 0
	for _, t := range corr {
		uso := 0
		// An external reservation has no box to measure: it counts in full, on top of what it already uses.
		if n.Sensor != nil && !strings.HasPrefix(t.WI, ExternalPrefix) {
			if u, ok := n.Sensor.UsoMB(ctx, t.WI); ok {
				uso = u
			}
		}
		if d := t.NecesitaMB - uso; d > 0 {
			suma += d
		}
	}
	return suma
}

func (n Nodo) foto(ctx context.Context, corr, cola []ticket) Capacidad {
	total, disp, fuente := n.memoria()
	c := Capacidad{MemTotalMB: total, GatesCorriendo: gatesOnly(corr), Cola: len(cola), MargenMB: n.margen(), Slots: n.slots(), Fuente: fuente}
	if fuente == "presupuesto" {
		// Sin memoria real: lo disponible es el presupuesto menos lo pedido por los que corren.
		pedido := 0
		for _, t := range corr {
			pedido += t.NecesitaMB
		}
		c.MemDisponibleMB = total - pedido
		c.ReservadoMB = 0
		c.LibresMB = c.MemDisponibleMB - c.MargenMB
		return c
	}
	c.MemDisponibleMB = disp
	c.ReservadoMB = n.reservado(ctx, corr)
	c.LibresMB = disp - c.MargenMB - c.ReservadoMB
	return c
}

// reachable is what a gate could get once the gates running now end: available memory plus what
// their boxes use, minus the margin. What cannot be measured (an external reservation) counts in
// full, so it may be too high: then aloneMax takes the request out of the queue. 0 without real memory figures.
func (n Nodo) reachable(ctx context.Context) int {
	if n.Dir == "" {
		return 0
	}
	_, avail, source := n.memoria()
	if source != "meminfo" {
		return 0
	}
	for _, t := range n.leer("corriendo") {
		used := t.NecesitaMB
		if n.Sensor != nil && !strings.HasPrefix(t.WI, ExternalPrefix) {
			if u, ok := n.Sensor.UsoMB(ctx, t.WI); ok {
				used = u
			}
		}
		avail += used
	}
	return maxInt(avail-n.margen(), 0)
}

// Foto lee la capacidad sin admitir nada.
func (n Nodo) Foto(ctx context.Context) Capacidad {
	if n.Dir == "" {
		return n.foto(ctx, nil, nil)
	}
	return n.foto(ctx, n.leer("corriendo"), n.leer("cola"))
}

// PosicionEnCola dice si un WI espera en la cola del nodo y en qué lugar.
func (n Nodo) PosicionEnCola(id string) *EnCola {
	if n.Dir == "" {
		return nil
	}
	for i, t := range n.leer("cola") {
		if t.WI == id {
			return &EnCola{Posicion: i + 1, Motivo: t.Motivo, Desde: t.Desde, Gate: t.Gate}
		}
	}
	return nil
}

// Corriendo dice si el WI tiene un gate admitido ahora.
func (n Nodo) Corriendo(id string) bool {
	if n.Dir == "" {
		return false
	}
	for _, t := range n.leer("corriendo") {
		if t.WI == id {
			return true
		}
	}
	return false
}

// Admitir espera hasta que el gate entre y lo anota como corriendo. avisar se llama cada
// vez que cambia la posición en la cola (para el estado del WI y el aviso al agente).
// soltar lo saca de corriendo; hay que llamarlo siempre.
func (n Nodo) Admitir(ctx context.Context, id, gate string, necesitaMB int, avisar func(*EnCola)) (func(), error) {
	if n.Dir == "" {
		return func() {}, nil
	}
	sondeo := n.Sondeo
	if sondeo <= 0 {
		sondeo = SondeoColaPorDefecto
	}
	maxEspera := n.MaxEspera
	if maxEspera <= 0 {
		maxEspera = ColaMaxPorDefecto
	}
	dormir := n.Dormir
	if dormir == nil {
		dormir = time.Sleep
	}
	pesado := necesitaMB >= n.pesado()
	inicio := n.ahora()
	miTicket := ""
	var alone time.Time
	var ultimo EnCola
	salirDeCola := func() {
		if miTicket != "" {
			_ = os.Remove(miTicket)
			miTicket = ""
		}
	}
	for {
		soltarLock, err := n.trabar()
		if err != nil {
			return nil, err
		}
		corr, cola := n.leer("corriendo", true), n.leer("cola", true)
		c := n.foto(ctx, corr, cola)
		if techo := c.MemTotalMB - c.MargenMB; c.MemTotalMB > 0 && necesitaMB > techo {
			salirDeCola()
			soltarLock()
			return nil, &Error{Codigo: "no_entra", Mensaje: fmt.Sprintf("gate %s asks for %s and the node has %s in total (minus %s of margin)", gate, gb(necesitaMB), gb(c.MemTotalMB), gb(c.MargenMB))}
		}
		pos := 0
		for i, t := range cola {
			if t.archivo == miTicket {
				pos = i + 1
			}
		}
		caliente := usoPct(c) >= n.alertaPct()
		entraMem := c.LibresMB >= necesitaMB && !caliente
		// An external reservation holds memory but takes no gate slot.
		entraCPU := n.NoWait || gatesOnly(corr) < c.Slots
		// El primero de la cola pasa. Un gate liviano se cuela si entra y deja lugar para
		// el primero de la cola; uno pesado espera su turno siempre.
		turno := pos == 1 || len(cola) == 0
		if !turno && !pesado && c.LibresMB-necesitaMB >= cola[0].NecesitaMB {
			turno = true
		}
		if n.NoWait {
			turno = len(cola) == 0
		}
		if entraMem && entraCPU && turno {
			t := ticket{WI: id, Gate: gate, NecesitaMB: necesitaMB, Pid: n.pid(), Desde: n.ahora().Format(time.RFC3339)}
			p, err := n.escribir("corriendo", id+"__"+gate+"__"+strconv.Itoa(n.pid()), t)
			salirDeCola()
			soltarLock()
			if err != nil {
				return nil, err
			}
			if avisar != nil && ultimo.Posicion != 0 {
				avisar(nil)
			}
			return func() { _ = os.Remove(p) }, nil
		}
		motivo := ""
		switch {
		case caliente:
			motivo = fmt.Sprintf("memory: box at %d%% (warning at %d%%), no new suite gets in", usoPct(c), n.alertaPct())
		case !entraMem:
			motivo = fmt.Sprintf("memory: asks for %s and %s is free", gb(necesitaMB), gb(maxInt(c.LibresMB, 0)))
		case !entraCPU:
			motivo = fmt.Sprintf("cpu: %d gates running (limit %d)", gatesOnly(corr), c.Slots)
		default:
			motivo = "turn: there are earlier gates in the queue"
		}
		if n.NoWait {
			soltarLock()
			return nil, &Error{Codigo: "sin_lugar", Mensaje: motivo}
		}
		if miTicket == "" {
			t := ticket{WI: id, Gate: gate, NecesitaMB: necesitaMB, Pid: n.pid(), Desde: inicio.Format(time.RFC3339), Motivo: motivo}
			seq := fmt.Sprintf("%020d", n.ahora().UnixNano())
			p, err := n.escribir("cola", seq+"__"+id+"__"+strconv.Itoa(n.pid()), t)
			if err != nil {
				soltarLock()
				return nil, err
			}
			miTicket = p
			cola = n.leer("cola", true)
			for i, t := range cola {
				if t.archivo == miTicket {
					pos = i + 1
				}
			}
		} else if b, err := os.ReadFile(miTicket); err == nil {
			var t ticket
			if json.Unmarshal(b, &t) == nil && t.Motivo != motivo {
				t.Motivo = motivo
				nb, _ := json.Marshal(t)
				if os.WriteFile(miTicket+".tmp", nb, 0o644) == nil {
					_ = os.Rename(miTicket+".tmp", miTicket)
				}
			}
		}
		soltarLock()
		ahora := EnCola{Posicion: pos, Motivo: motivo, Desde: inicio.Format(time.RFC3339), Gate: gate}
		if avisar != nil && (ahora.Posicion != ultimo.Posicion || ahora.Motivo != ultimo.Motivo) {
			x := ahora
			avisar(&x)
		}
		ultimo = ahora
		// First in line, nothing running and still no room: no gate is going to free memory. It
		// leaves the queue instead of holding everyone behind.
		if pos == 1 && len(corr) == 0 && c.LibresMB < necesitaMB {
			if alone.IsZero() {
				alone = n.ahora()
			}
			if n.ahora().Sub(alone) >= aloneMax {
				salirDeCola()
				return nil, &Error{Codigo: "no_entra", Mensaje: fmt.Sprintf("gate %s asks for %s and, with no gate running for %d min, the node has only %s free", gate, gb(necesitaMB), int(aloneMax/time.Minute), gb(maxInt(c.LibresMB, 0)))}
			}
		} else {
			alone = time.Time{}
		}
		if n.ahora().Sub(inicio) >= maxEspera {
			salirDeCola()
			return nil, &Error{Codigo: "cola_vencida", Mensaje: fmt.Sprintf("waited %d min in the node queue: gate %s asks for %s and the node has %s free", int(maxEspera/time.Minute), gate, gb(necesitaMB), gb(maxInt(c.LibresMB, 0)))}
		}
		select {
		case <-ctx.Done():
			salirDeCola()
			return nil, ctx.Err()
		default:
		}
		dormir(sondeo)
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
