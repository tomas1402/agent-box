package reloj

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Lo que sigue lee el cgroup v2 de la caja desde el host. Bajo gVisor también existe
// (runsc crea el scope de systemd): memory.current, memory.peak y memory.events.
// Si no se encuentra, el uso sale de docker stats y el OOM queda sin saber.

var (
	cgroupMu    sync.Mutex
	cgroupCache = map[string]string{}
	// RaizCgroup se cambia en los tests.
	RaizCgroup = "/sys/fs/cgroup"
)

func (d Docker) cgroupDir(ctx context.Context, id string) (string, bool) {
	cgroupMu.Lock()
	dir, ok := cgroupCache[id]
	cgroupMu.Unlock()
	if ok {
		if _, err := os.Stat(filepath.Join(dir, "memory.current")); err == nil {
			return dir, true
		}
	}
	full, err := d.salida(ctx, "inspect", "-f", "{{.Id}}", "box-"+id)
	if err != nil || full == "" {
		return "", false
	}
	for _, c := range []string{
		filepath.Join(RaizCgroup, "system.slice", "docker-"+full+".scope"),
		filepath.Join(RaizCgroup, "docker", full),
	} {
		if _, err := os.Stat(filepath.Join(c, "memory.current")); err == nil {
			cgroupMu.Lock()
			cgroupCache[id] = c
			cgroupMu.Unlock()
			return c, true
		}
	}
	return "", false
}

// UsoMB es la memoria que usa la caja ahora.
func (d Docker) UsoMB(ctx context.Context, id string) (int, bool) {
	if dir, ok := d.cgroupDir(ctx, id); ok {
		b, err := os.ReadFile(filepath.Join(dir, "memory.current"))
		if err == nil {
			if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
				// Igual que docker stats: sin la cache de archivos inactiva, que el kernel
				// suelta solo. Con runc es un cuarto del uso y haría crecer el pico aprendido.
				if st, err := os.ReadFile(filepath.Join(dir, "memory.stat")); err == nil {
					n -= campoStat(string(st), "inactive_file")
				}
				return int(n / (1024 * 1024)), true
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := d.salida(ctx, "stats", "--no-stream", "--format", "{{.MemUsage}}", "box-"+id)
	if err != nil {
		return 0, false
	}
	uso, _, _ := strings.Cut(out, "/")
	return aMB(uso), true
}

// campoStat lee un campo de memory.stat, o 0.
func campoStat(stat, campo string) int64 {
	for _, l := range strings.Split(stat, "\n") {
		c := strings.Fields(l)
		if len(c) == 2 && c[0] == campo {
			n, _ := strconv.ParseInt(c[1], 10, 64)
			return n
		}
	}
	return 0
}

// OOMKills cuenta los procesos de la caja que mató el OOM killer desde que arrancó.
func (d Docker) OOMKills(ctx context.Context, id string) (int, bool) {
	dir, ok := d.cgroupDir(ctx, id)
	if !ok {
		return 0, false
	}
	b, err := os.ReadFile(filepath.Join(dir, "memory.events"))
	if err != nil {
		return 0, false
	}
	return LeerOOMKills(string(b))
}

// LeerOOMKills saca oom_kill de un memory.events.
func LeerOOMKills(events string) (int, bool) {
	for _, l := range strings.Split(events, "\n") {
		c := strings.Fields(l)
		if len(c) == 2 && c[0] == "oom_kill" {
			n, err := strconv.Atoi(c[1])
			return n, err == nil
		}
	}
	return 0, false
}

// FinCaja es lo que docker dice del contenedor: si corre y, si no, cómo terminó.
type FinCaja struct {
	Estado    string
	OOMKilled bool
	Exit      int
	// PorEventos: no salió del inspect sino del evento die de docker.
	PorEventos bool
}

func (f FinCaja) Corre() bool { return f.Estado == "running" }

// OOM: el contenedor murió y docker lo anota como OOMKilled, o salió con 137 (SIGKILL).
// Bajo gVisor el OOM mata el contenedor entero y su cgroup desaparece: esta es la única
// evidencia que queda.
func (f FinCaja) OOM() bool { return !f.Corre() && (f.OOMKilled || f.Exit == 137) }

func (f FinCaja) String() string {
	oom := "without OOMKilled"
	if f.OOMKilled {
		oom = "OOMKilled"
	}
	fuente := "docker inspect"
	if f.PorEventos {
		fuente = "docker events"
	}
	return fmt.Sprintf("%s: %s, exit %d, %s", fuente, f.Estado, f.Exit, oom)
}

// EventosCaja es lo que docker anotó del contenedor en una ventana: si hubo un evento oom,
// si el contenedor murió (die) y con qué exit.
type EventosCaja struct {
	OOM   bool
	Murio bool
	Exit  int
	// Killed: docker got a stop, kill or rm for the container. The kernel never sends one: with
	// it, exit 137 is someone taking the box down, not a lack of memory.
	Killed bool
}

// LeerEventos interpreta la salida de docker events con una línea JSON por evento y se
// queda solo con los estrictamente posteriores a desde (timeNano): el OOM de un intento
// anterior no es de este. Un evento sin timeNano vale por su segundo (time), sin ser
// anterior al de desde.
func LeerEventos(out string, desde time.Time) EventosCaja {
	var ev EventosCaja
	for _, l := range strings.Split(out, "\n") {
		var e struct {
			Status   string `json:"status"`
			Action   string `json:"Action"`
			Time     int64  `json:"time"`
			TimeNano int64  `json:"timeNano"`
			Actor    struct {
				Attributes map[string]string `json:"Attributes"`
			} `json:"Actor"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(l)), &e) != nil {
			continue
		}
		switch {
		case e.TimeNano > 0:
			if e.TimeNano <= desde.UnixNano() {
				continue
			}
		case e.Time > 0:
			if e.Time < desde.Unix() {
				continue
			}
		default:
			continue // sin fecha no se puede atribuir a este intento
		}
		accion := e.Action
		if accion == "" {
			accion = e.Status
		}
		switch accion {
		case "oom":
			ev.OOM = true
		case "kill":
			ev.Killed = true
		case "die":
			ev.Murio = true
			if n, err := strconv.Atoi(e.Actor.Attributes["exitCode"]); err == nil {
				ev.Exit = n
			}
		}
	}
	return ev
}

// Eventos pide a docker los eventos oom, die y kill del contenedor entre desde y hasta. Con
// --until en el pasado docker contesta y sale: no queda escuchando.
func (d Docker) Eventos(ctx context.Context, id string, desde, hasta time.Time) (EventosCaja, bool) {
	// Segundos con fracción: --until no puede quedar en el futuro (docker esperaría).
	sello := func(t time.Time) string { return fmt.Sprintf("%d.%09d", t.Unix(), t.Nanosecond()) }
	out, err := d.salida(ctx, "events", "--since", sello(desde), "--until", sello(hasta),
		"--filter", "container=box-"+id, "--filter", "event=oom", "--filter", "event=die", "--filter", "event=kill", "--format", "{{json .}}")
	if err != nil {
		return EventosCaja{}, false
	}
	return LeerEventos(out, desde), true
}

// LeerFin interpreta la salida de inspect "{{.State.Status}} {{.State.OOMKilled}} {{.State.ExitCode}}".
func LeerFin(out string) (FinCaja, bool) {
	c := strings.Fields(out)
	if len(c) != 3 {
		return FinCaja{}, false
	}
	exit, err := strconv.Atoi(c[2])
	if err != nil {
		return FinCaja{}, false
	}
	return FinCaja{Estado: c[0], OOMKilled: c[1] == "true", Exit: exit}, true
}

// Fin pregunta a docker por el contenedor de la caja. ok es falso si no existe o docker no
// respondió.
func (d Docker) Fin(ctx context.Context, id string) (FinCaja, bool) {
	out, err := d.salida(ctx, "inspect", "-f", "{{.State.Status}} {{.State.OOMKilled}} {{.State.ExitCode}}", "box-"+id)
	if err != nil {
		return FinCaja{}, false
	}
	return LeerFin(out)
}

func leerMB(leer func() ([]byte, error)) (int, bool) {
	b, err := leer()
	if err != nil {
		return 0, false
	}
	linea, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	n, err := strconv.ParseInt(strings.TrimSpace(linea), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return int(n / (1024 * 1024)), true
}

// MedirPico prepara la lectura de memory.peak del cgroup de la caja para un gate y devuelve
// la función que lo lee al final. memory.peak es el máximo desde que arrancó el contenedor,
// no el del gate, así que el valor crudo no se usa nunca:
//
//   - si el kernel deja reiniciarlo (Linux 6.12: escribir en el archivo lo reinicia para ese
//     descriptor), se reinicia acá y al final se lee por el mismo descriptor;
//   - si no, el valor del final vale solo si subió durante el gate: ahí el máximo es de este gate.
//
// En cualquier otro caso (sin cgroup, no subió, la caja murió y el scope desapareció) la
// lectura devuelve falso y vale el muestreo. Devuelve nil si no hay memory.peak.
func (d Docker) MedirPico(ctx context.Context, id string) func() (int, bool) {
	dir, ok := d.cgroupDir(ctx, id)
	if !ok {
		return nil
	}
	ruta := filepath.Join(dir, "memory.peak")
	antes, ok := leerMB(func() ([]byte, error) { return os.ReadFile(ruta) })
	if !ok {
		return nil
	}
	porDescriptor := func(f *os.File) (int, bool) {
		return leerMB(func() ([]byte, error) {
			b := make([]byte, 64)
			n, err := f.ReadAt(b, 0)
			if n > 0 {
				return b[:n], nil
			}
			return nil, err
		})
	}
	if f, err := os.OpenFile(ruta, os.O_RDWR, 0); err == nil {
		if _, err := f.WriteAt([]byte("0\n"), 0); err == nil {
			if ahora, ok := porDescriptor(f); ok && ahora <= antes {
				return func() (int, bool) {
					defer f.Close()
					return porDescriptor(f)
				}
			}
		}
		f.Close()
	}
	return func() (int, bool) {
		fin, ok := leerMB(func() ([]byte, error) { return os.ReadFile(ruta) })
		if !ok || fin <= antes {
			return 0, false
		}
		return fin, true
	}
}

// EstadoCaja es el estado del contenedor de un WI: running, exited, created, paused o
// vacío si no existe.
func (d Docker) EstadoCaja(ctx context.Context, id string) string {
	out, err := d.salida(ctx, "inspect", "-f", "{{.State.Status}}", "box-"+id)
	if err != nil {
		return ""
	}
	return out
}

// Parar detiene la caja sin borrarla: el contenedor y el worktree quedan.
func (d Docker) Parar(ctx context.Context, id string) error {
	if err := ValidarID(id); err != nil {
		return err
	}
	_, err := d.salida(ctx, "stop", "-t", "10", "box-"+id)
	return err
}

// Arrancar levanta una caja parada y le vuelve a escribir el DNS (docker lo regenera).
func (d Docker) Arrancar(ctx context.Context, id string, dns []string) error {
	if err := ValidarID(id); err != nil {
		return err
	}
	if _, err := d.salida(ctx, "start", "box-"+id); err != nil {
		return err
	}
	return d.aplicarDNS(ctx, Spec{Nombre: "box-" + id, DNS: dns})
}

// Procesos lista la línea de comando de cada proceso de la caja.
func (d Docker) Procesos(ctx context.Context, id string) ([]string, error) {
	out, err := d.salida(ctx, "exec", "box-"+id, "ps", "-eo", "args=")
	if err != nil {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

// ProcesosDe lista los procesos de otro contenedor (el de los agentes, contenedor-clon).
func (d Docker) ProcesosDe(ctx context.Context, contenedor string) ([]string, error) {
	out, err := d.salida(ctx, "exec", contenedor, "ps", "-eo", "args=")
	if err != nil {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

// Muestras lee la CPU de cada proceso del contenedor de agentes. ok es falso si
// ps no respondió: enfriar no toma un agente quieto sin esa medida.
func (d Docker) Muestras(ctx context.Context, contenedor string) ([]MuestraProc, bool) {
	out, err := d.salida(ctx, "exec", contenedor, "ps", "-eo", "pcpu=,args=")
	if err != nil {
		return nil, false
	}
	var ms []MuestraProc
	for _, linea := range strings.Split(out, "\n") {
		f := strings.Fields(linea)
		if len(f) < 2 {
			continue
		}
		cpu, e := strconv.ParseFloat(strings.Replace(f[0], ",", ".", 1), 64)
		if e != nil {
			continue
		}
		ms = append(ms, MuestraProc{Linea: strings.Join(f[1:], " "), CPU: cpu})
	}
	return ms, true
}

// Quitar borra la caja y sus volúmenes anónimos. Que no exista no es error.
func (d Docker) Quitar(ctx context.Context, id string) error {
	if err := ValidarID(id); err != nil {
		return err
	}
	if d.EstadoCaja(ctx, id) == "" {
		return nil
	}
	_, err := d.salida(ctx, "rm", "-f", "-v", "box-"+id)
	return err
}

// Renombrar cambia el nombre de una caja (box-<de> a box-<a>). Lo usa migrar para guardar
// la caja vieja hasta saber que la nueva quedó bien.
func (d Docker) Renombrar(ctx context.Context, de, a string) error {
	if err := ValidarID(de); err != nil {
		return err
	}
	if err := ValidarID(a); err != nil {
		return err
	}
	_, err := d.salida(ctx, "rename", "box-"+de, "box-"+a)
	return err
}
