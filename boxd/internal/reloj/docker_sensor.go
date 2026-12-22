package reloj

import (
	"context"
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
