package reloj

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Etiqueta que marca una caja de WI. Con ella se listan las vivas para el
// presupuesto de RAM, sin que nadie tenga que pasarlas a mano.
const EtiquetaWI = "agent-box.wi"

// Docker es el backend real: crea la caja, le mueve el techo de RAM, la
// inspecciona y corre los gates adentro. Bin se puede cambiar en los tests.
type Docker struct {
	Bin string
	// CPUs y Pids: el techo de cada caja. Vacío y cero toman el default (CPUsPorDefecto con los
	// núcleos que ve docker, PidsPorDefecto): ninguna caja queda sin techo.
	CPUs string
	Pids int
	// Avisar recibe lo que no frena al gate pero alguien tiene que ver. Nil no avisa.
	Avisar func(string)
}

func (d Docker) bin() string {
	if d.Bin != "" {
		return d.Bin
	}
	return "docker"
}

func (d Docker) salida(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, d.bin(), args...).CombinedOutput()
	if err != nil {
		return "", &Error{Codigo: "docker", Mensaje: strings.TrimSpace(d.bin() + " " + args[0] + ": " + ultimaLinea(string(out)))}
	}
	return strings.TrimSpace(string(out)), nil
}

func ultimaLinea(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// ArgsDockerRun arma el docker run de la caja de un WI. No hay --env-file:
// lo que entra al entorno es solo lo que diga la Spec, y SpecLimpia ya rechazó
// tokens y montajes del host.
func ArgsDockerRun(s Spec) []string {
	m := fmt.Sprintf("%dm", s.MemoryMaxMB)
	args := []string{"run", "-d", "--name", s.Nombre,
		"--label", EtiquetaWI + "=" + strings.TrimPrefix(s.Nombre, "box-"),
		"--memory", m, "--memory-swap", m}
	if s.Runtime != "" {
		args = append(args, "--runtime", s.Runtime)
	}
	if s.Init {
		args = append(args, "--init")
	}
	if s.CPUs != "" {
		args = append(args, "--cpus", s.CPUs)
	}
	if s.Pids > 0 {
		args = append(args, "--pids-limit", strconv.Itoa(s.Pids))
	}
	if s.Shm != "" {
		args = append(args, "--shm-size", s.Shm)
	}
	if s.Red != "" {
		args = append(args, "--network", s.Red)
	}
	for _, mnt := range s.Montajes {
		args = append(args, "-v", mnt)
	}
	for _, e := range s.Env {
		args = append(args, "-e", e)
	}
	args = append(args, "-w", s.Worktree, "--entrypoint", "sleep", s.Imagen, "infinity")
	return args
}

// Crear levanta la caja. Si ya existe con ese nombre la arranca y no la recrea:
// recrear tiraría lo que el agente instaló adentro.
func (d Docker) Crear(ctx context.Context, s Spec) error {
	if err := SpecLimpia(s); err != nil {
		return err
	}
	if s.Imagen == "" {
		return &Error{Codigo: "imagen", Mensaje: "the box image is missing"}
	}
	if _, err := ArgsResolvConf(s.Nombre, s.DNS); err != nil {
		return err
	}
	estado, _ := d.salida(ctx, "inspect", "-f", "{{.State.Status}}", s.Nombre)
	switch estado {
	case "running":
		return nil
	case "exited", "created", "paused":
		if _, err := d.salida(ctx, "start", s.Nombre); err != nil {
			return err
		}
		return d.aplicarDNS(ctx, s)
	}
	cpus, pids := d.topes(ctx)
	if s.CPUs == "" {
		s.CPUs = cpus
	}
	if s.Pids <= 0 {
		s.Pids = pids
	}
	if _, err := d.salida(ctx, ArgsDockerRun(s)...); err != nil {
		return err
	}
	return d.aplicarDNS(ctx, s)
}

// ArgsResolvConf arma el docker exec que escribe el /etc/resolv.conf de la caja con
// esos servidores. Devuelve nil si no hay DNS pedido. Cada uno tiene que ser una IP.
//
// Por qué no alcanza con `docker run --dns`: en una red definida por el usuario docker
// siempre deja `nameserver 127.0.0.11` (su resolvedor embebido) y los --dns pasan a ser
// los servidores a los que ese resolvedor reenvía (docs de Docker, "Networking overview",
// sección DNS services). Bajo gVisor (runsc) ese 127.0.0.11 no responde. Por eso se
// reescribe el archivo, y se hace con `>` para conservar el montaje que docker pone.
func ArgsResolvConf(nombre string, dns []string) ([]string, error) {
	if len(dns) == 0 {
		return nil, nil
	}
	var b strings.Builder
	for _, ip := range dns {
		if net.ParseIP(ip) == nil {
			return nil, &Error{Codigo: "dns", Mensaje: "not an IP: " + ip}
		}
		b.WriteString("nameserver " + ip + "\n")
	}
	return []string{"exec", "-u", "root", nombre, "sh", "-c", "printf '%s' '" + b.String() + "' > /etc/resolv.conf"}, nil
}

// aplicarDNS reescribe el resolv.conf de la caja. Docker lo regenera en cada arranque,
// así que se reaplica cada vez que boxd crea o arranca la caja.
func (d Docker) aplicarDNS(ctx context.Context, s Spec) error {
	args, err := ArgsResolvConf(s.Nombre, s.DNS)
	if err != nil || args == nil {
		return err
	}
	_, err = d.salida(ctx, args...)
	return err
}

// Baja borra la caja. El worktree vive en el host y no se toca.
func (d Docker) Baja(ctx context.Context, id string) error {
	if err := ValidarID(id); err != nil {
		return err
	}
	_, err := d.salida(ctx, "rm", "-f", "box-"+id)
	return err
}

// Aplicar mueve el techo duro y confirma con docker inspect (HostConfig.Memory) que quedó.
// El bool no dice si salió bien: docker no escribe memory.high, así que es siempre falso.
// El único fracaso es el error.
func (d Docker) Aplicar(id string, maxMB, _ int) (bool, error) {
	d.asegurarTopes(context.Background(), id)
	args := ArgsDockerUpdate("box-"+id, maxMB)
	if _, err := d.salida(context.Background(), args[1:]...); err != nil {
		return false, err
	}
	real, err := d.TechoMB(context.Background(), id)
	if err != nil {
		return false, err
	}
	if real != maxMB {
		return false, &Error{Codigo: "techo", Mensaje: fmt.Sprintf("docker did not set the requested limit on box-%s: %d MB were requested and docker inspect says %d MB", id, maxMB, real)}
	}
	return false, nil
}

// TechoMB es el techo de memoria que la caja tiene de verdad (HostConfig.Memory).
func (d Docker) TechoMB(ctx context.Context, id string) (int, error) {
	out, err := d.salida(ctx, "inspect", "-f", "{{.HostConfig.Memory}}", "box-"+id)
	if err != nil {
		return 0, err
	}
	b, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return 0, &Error{Codigo: "docker", Mensaje: "inspect did not return the limit of box-" + id + ": " + ultimaLinea(out)}
	}
	return int(b / (1024 * 1024)), nil
}

type inspeccion struct {
	Config struct {
		Env []string `json:"Env"`
	} `json:"Config"`
	Mounts []struct {
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
	HostConfig struct {
		Memory int64 `json:"Memory"`
	} `json:"HostConfig"`
}

func (d Docker) inspeccionar(id string) (inspeccion, error) {
	out, err := d.salida(context.Background(), "inspect", "box-"+id)
	if err != nil {
		return inspeccion{}, err
	}
	var lista []inspeccion
	if err := json.Unmarshal([]byte(out), &lista); err != nil || len(lista) != 1 {
		return inspeccion{}, &Error{Codigo: "docker", Mensaje: "inspect did not return a box"}
	}
	return lista[0], nil
}

// Env y Montajes son la sonda: lo que la caja tiene de verdad, no lo que se pidió.
func (d Docker) Env(id string) ([]string, error) {
	i, err := d.inspeccionar(id)
	return i.Config.Env, err
}

func (d Docker) Montajes(id string) ([]string, error) {
	i, err := d.inspeccionar(id)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range i.Mounts {
		out = append(out, m.Source+":"+m.Destination)
	}
	return out, nil
}

// Vivas lista las cajas de WI que están corriendo, con su techo actual.
func (d Docker) Vivas(ctx context.Context) ([]CajaViva, error) {
	out, err := d.salida(ctx, "ps", "-q", "--filter", "label="+EtiquetaWI)
	if err != nil || out == "" {
		return nil, err
	}
	ids := strings.Fields(out)
	fmtStr := "{{index .Config.Labels \"" + EtiquetaWI + "\"}} {{.HostConfig.Memory}}"
	out, err = d.salida(ctx, append([]string{"inspect", "-f", fmtStr}, ids...)...)
	if err != nil {
		return nil, err
	}
	var vivas []CajaViva
	for _, l := range strings.Split(out, "\n") {
		c := strings.Fields(l)
		if len(c) != 2 {
			continue
		}
		b, _ := strconv.ParseInt(c[1], 10, 64)
		vivas = append(vivas, CajaViva{ID: c[0], MaxMB: int(b / (1024 * 1024))})
	}
	return vivas, nil
}

// EnCaja corre el gate adentro de la caja del WI, como el usuario que se
// indique. Es el runner de verdad: el burst de RAM es para este proceso.
type EnCaja struct {
	Docker  Docker
	ID      string
	Usuario string
}

// guionGate corre el cmd del gate como líder de un grupo de procesos propio (set -m: cada
// trabajo en segundo plano tiene su grupo) y deja el número de grupo en un archivo de la
// caja, para poder matarlo entero si vence el plazo. $1 es el cmd, $2 el nonce de la corrida.
const guionGate = `set -m
bash -lc "$1" &
p=$!
echo "$p $$" > "/tmp/.boxd-gate-$2"
wait "$p"
e=$?
rm -f "/tmp/.boxd-gate-$2"
exit $e`

// guionMatar mata el grupo de procesos del gate y espera a que no quede ninguno vivo (un
// zombi no cuenta). Sale 0 solo si lo confirmó. $1 es el nonce.
const guionMatar = `f="/tmp/.boxd-gate-$1"
# Told to stop right at the start, the gate may not have written its group yet.
t=0
while [ ! -s "$f" ] && [ "$t" -lt 15 ]; do sleep 0.2; t=$((t+1)); done
g=; read -r g _ 2>/dev/null < "$f"
case "$g" in ''|*[!0-9]*|0|1) echo "the process group of the gate was not recorded"; exit 3 ;; esac
command -v ps >/dev/null 2>&1 || { kill -KILL -- "-$g" 2>/dev/null; echo "the box has no ps: the signal was sent and cannot be confirmed"; exit 4; }
# vivo: 0 queda alguno vivo, 1 no queda ninguno, 2 ps falló (no se sabe: no es "terminó").
vivo() {
  l=$(ps -A -o pgid= -o stat=) || return 2
  [ -n "$l" ] || return 2
  while read -r pg st; do
    if [ "$pg" = "$g" ]; then case "$st" in Z*) ;; *) return 0 ;; esac; fi
  done <<EOF_PS
$l
EOF_PS
  return 1
}
i=0
r=2
while [ "$i" -lt 20 ]; do
  kill -KILL -- "-$g" 2>/dev/null
  vivo
  r=$?
  if [ "$r" -eq 1 ]; then rm -f "$f"; exit 0; fi
  if [ "$r" -eq 2 ]; then echo "ps failed in the box: the signal was sent to group $g and cannot be confirmed"; exit 4; fi
  i=$((i+1))
  sleep 0.5
done
echo "processes of group $g are still alive"
exit 1`

// listLeftGates prints the nonce of every gate still running in the box. The file names the
// script that started it, and that process has to carry the nonce: after a restart of the box the
// numbers belong to someone else. A file with nobody behind it is removed and shown as "ended".
const listLeftGates = `for f in /tmp/.boxd-gate-*; do
  [ -f "$f" ] || continue
  n=${f#/tmp/.boxd-gate-}; g=; w=
  read -r g w _ 2>/dev/null < "$f"
  case "$w" in ''|*[!0-9]*) continue ;; esac
  if tr '\0' '\n' < "/proc/$w/cmdline" 2>/dev/null | grep -qxF -- "$n"; then echo "$n"; else rm -f "$f" && echo "ended"; fi
done`

var reNonce = regexp.MustCompile(`^[0-9]+-[0-9]+$`)

// StopLeftGates kills the gates a boxd that died (kill -9) left running in the box and returns
// how many it cleaned up, counting those that had already ended by themselves. The caller holds the lock of the work item: no other boxd has a gate there.
func (d Docker) StopLeftGates(ctx context.Context, id string) (int, error) {
	out, err := d.salida(ctx, "exec", "-u", "root", "box-"+id, "bash", "-c", listLeftGates)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, nonce := range strings.Fields(out) {
		if nonce == "ended" {
			n++
			continue
		}
		if !reNonce.MatchString(nonce) {
			continue
		}
		if ok, detail := (EnCaja{Docker: d, ID: id}).matarGrupo(nonce); !ok {
			return n, &Error{Codigo: "docker", Mensaje: "a gate left running in the box could not be stopped: " + detail}
		}
		n++
	}
	return n, nil
}

// PlazoMatar es cuánto espera boxd a que el grupo del gate termine después de matarlo.
const PlazoMatar = 30 * time.Second

// exitCanceled is the exit of a gate boxd was told to stop: over 123 it is a cut, not a red test.
const exitCanceled = 130

func (e EnCaja) Run(ctx context.Context, dir, _ string, cmd string) (int, string, error) {
	nonce := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	args := []string{"exec", "-w", dir}
	if e.Usuario != "" {
		args = append(args, "-u", e.Usuario)
	}
	args = append(args, "box-"+e.ID, "bash", "-c", guionGate, "boxd-gate", cmd, nonce)
	c := exec.CommandContext(ctx, e.Docker.bin(), args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Al vencer el plazo, o si a boxd le piden que pare, matar el docker exec no mata lo que quedó adentro: primero se mata
	// el grupo del gate en la caja y se confirma, después el cliente. Run no vuelve (y nadie
	// devuelve la memoria) hasta que eso terminó.
	mato, confirmado, detalle := false, false, ""
	c.Cancel = func() error {
		confirmado, detalle = e.matarGrupo(nonce)
		mato = true
		return c.Process.Kill()
	}
	c.WaitDelay = 5 * time.Second
	salida := nuevaCola()
	c.Stdout, c.Stderr = salida, salida
	err := c.Run()
	cola := salida.String()
	if err == nil {
		return 0, cola, nil
	}
	if ctx.Err() != nil {
		if !mato {
			confirmado, detalle = e.matarGrupo(nonce)
		}
		if ctx.Err() == context.Canceled {
			if confirmado {
				return exitCanceled, cola + "\n[boxd] stopped by request: the processes of the gate ended", nil
			}
			return exitCanceled, cola + "\n[boxd] stopped by request; " + MarcaSinConfirmar + ": " + detalle, nil
		}
		if confirmado {
			return 124, cola + "\n" + MarcaPlazo + ": its process group was killed and it was confirmed to have ended", nil
		}
		return 124, cola + "\n" + MarcaPlazo + "; " + MarcaSinConfirmar + ": " + detalle, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), cola, nil
	}
	return -1, cola, err
}

// matarGrupo mata el grupo de procesos del gate adentro de la caja, como root y con un
// plazo propio (el del gate ya venció). Una caja que ya no corre cuenta como terminado.
func (e EnCaja) matarGrupo(nonce string) (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), PlazoMatar)
	defer cancel()
	out, err := exec.CommandContext(ctx, e.Docker.bin(), "exec", "-u", "root", "box-"+e.ID, "bash", "-c", guionMatar, "boxd-matar", nonce).CombinedOutput()
	if err == nil {
		return true, ""
	}
	if fin, ok := e.Docker.Fin(context.Background(), e.ID); ok && !fin.Corre() {
		return true, ""
	}
	if d := ultimaLinea(string(out)); d != "" {
		return false, d
	}
	return false, err.Error()
}

// Metrica es el consumo de una caja ahora mismo.
type Metrica struct {
	Viva    bool    `json:"viva"`
	MemMB   int     `json:"memMb"`
	TechoMB int     `json:"techoMb"`
	CPUPct  float64 `json:"cpuPct"`
}

func aMB(s string) int {
	s = strings.TrimSpace(s)
	unidades := []struct {
		suf string
		mul float64
	}{{"GiB", 1024}, {"MiB", 1}, {"KiB", 1.0 / 1024}, {"GB", 953.67}, {"MB", 0.9537}, {"kB", 0.00095}, {"B", 1.0 / (1024 * 1024)}}
	for _, u := range unidades {
		if strings.HasSuffix(s, u.suf) {
			v, err := strconv.ParseFloat(strings.TrimSuffix(s, u.suf), 64)
			if err != nil {
				return 0
			}
			return int(v*u.mul + 0.5)
		}
	}
	return 0
}

// Metricas lee de un solo docker stats el consumo de todas las cajas de WI vivas.
func (d Docker) Metricas(ctx context.Context) map[string]Metrica {
	out := map[string]Metrica{}
	ids, err := d.salida(ctx, "ps", "-q", "--filter", "label="+EtiquetaWI)
	if err != nil || ids == "" {
		return out
	}
	args := append([]string{"stats", "--no-stream", "--format", "{{.Name}}|{{.MemUsage}}|{{.CPUPerc}}"}, strings.Fields(ids)...)
	txt, err := d.salida(ctx, args...)
	if err != nil {
		return out
	}
	for _, l := range strings.Split(txt, "\n") {
		c := strings.Split(l, "|")
		if len(c) != 3 || !strings.HasPrefix(c[0], "box-") {
			continue
		}
		uso, techo, _ := strings.Cut(c[1], "/")
		cpu, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(c[2]), "%"), 64)
		out[strings.TrimPrefix(c[0], "box-")] = Metrica{Viva: true, MemMB: aMB(uso), TechoMB: aMB(techo), CPUPct: cpu}
	}
	return out
}
