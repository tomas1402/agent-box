package agente

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// Etiqueta marca el contenedor de un turno. No es la de las cajas de WI.
const Etiqueta = "agent-box.agente"

const (
	salidaMax = 256 * 1024
	stderrMax = 8 * 1024
)

// Entrada del turno, por stdin.
type entradaTurno struct {
	Agente    string         `json:"agente"`
	Turno     int            `json:"turno"`
	Proposito string         `json:"proposito"`
	Evento    *eventoTurno   `json:"evento"`
	Acciones  []tipoTurno    `json:"acciones"`
	Ultimas   []accionPasada `json:"ultimas"`
	// RechazadasPorMandato: hoy, cuántas propuestas no entraron. Sin decir cuáles.
	RechazadasPorMandato int `json:"rechazadasPorMandato"`
}

type eventoTurno struct {
	Clave string          `json:"clave"`
	Datos json.RawMessage `json:"datos"`
}

type tipoTurno struct {
	Tipo   string   `json:"tipo"`
	Campos []string `json:"campos"`
}

type accionPasada struct {
	Tipo  string `json:"tipo"`
	Clave string `json:"clave"`
	// Campos: solo los de identidad, recortados.
	Campos map[string]string `json:"campos"`
	Estado string            `json:"estado"`
	Codigo string            `json:"codigo,omitempty"`
}

// salidaTurno es el stdout del turno.
type salidaTurno struct {
	Resumen  *string      `json:"resumen"`
	Acciones *[]Propuesta `json:"acciones"`
}

// Resultado de un turno que corrió.
type Resultado struct {
	Turno    int      `json:"turno"`
	Evento   string   `json:"evento,omitempty"`
	Resumen  string   `json:"resumen,omitempty"`
	Acciones []Accion `json:"acciones"`
}

// ArgsTurno arma el docker run de un turno. No monta nada ni pasa variables de entorno.
func ArgsTurno(id string, n int, t TurnoCfg, runtime string) []string {
	mem := fmt.Sprintf("%dm", t.MemMB)
	args := []string{"run", "--rm", "-i", "--name", contenedor(id, n),
		"--label", Etiqueta + "=" + id,
		"--network", "none", "--read-only",
		"--tmpfs", fmt.Sprintf("/tmp:rw,noexec,nosuid,size=%dm", t.TmpMB),
		"--memory", mem, "--memory-swap", mem,
		"--cpus", strconv.FormatFloat(t.CPUs, 'f', -1, 64),
		"--pids-limit", strconv.Itoa(t.Pids),
		// Peso bajo: si la CPU no alcanza, los gates (1024) van primero.
		"--cpu-shares", "128",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--user", "65534:65534", "--log-driver", "none", "--pull", "never"}
	if runtime != "" {
		args = append(args, "--runtime", runtime)
	}
	// Corre lo que dice el mandato, no el ENTRYPOINT ni el HEALTHCHECK que traiga la imagen.
	return append(append(args, "--no-healthcheck", "--entrypoint", t.Cmd[0], t.Imagen), t.Cmd[1:]...)
}

func contenedor(id string, n int) string { return "turno-" + id + "-" + strconv.Itoa(n) }

func (g Gestor) bin() string {
	if g.Docker != "" {
		return g.Docker
	}
	return "docker"
}

// docker corre un comando corto con su propio plazo, aunque el del turno ya haya vencido.
func (g Gestor) docker(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, g.bin(), args...)
	c.WaitDelay = 5 * time.Second
	var out, errs bytes.Buffer
	c.Stdout, c.Stderr = &out, &errs
	if err := c.Run(); err != nil {
		return "", fallo("docker", "docker "+args[0]+": "+limpio(reloj.ColaLineas(errs.String(), 1)))
	}
	return out.String(), nil
}

func (g Gestor) contenedores(id string) ([]string, error) {
	out, err := g.docker("ps", "-a", "--filter", "label="+Etiqueta+"="+id, "--format", "{{.Names}}")
	return strings.Fields(out), err
}

var reImagenID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// resolverImagen da el Id local de la imagen del alta. No la baja, y no admite VOLUME: sería
// un disco escribible sin techo.
func (g Gestor) resolverImagen(ref string) (string, error) {
	// Se pide la configuración entera: sin VOLUME, algunas versiones de docker no traen la clave
	// y una plantilla que la nombre falla.
	out, err := g.docker("image", "inspect", "--format", "{{.Id}} {{json .Config}}", ref)
	if err != nil {
		return "", fallo("imagen_ausente", "no se pudo inspeccionar "+ref+" (bajala en el nodo antes del alta): "+err.Error())
	}
	id, config, _ := strings.Cut(strings.TrimSpace(out), " ")
	var cfg struct{ Volumes map[string]any }
	if !reImagenID.MatchString(id) || json.Unmarshal([]byte(config), &cfg) != nil {
		return "", fallo("imagen_ausente", "docker no dio el Id y la configuración de "+ref)
	}
	if len(cfg.Volumes) > 0 {
		var rutas []string
		for r := range cfg.Volumes {
			rutas = append(rutas, r)
		}
		slices.Sort(rutas)
		return "", invalido("la imagen %s declara VOLUME (%s): no se admite", ref, limpio(strings.Join(rutas, ", ")))
	}
	return id, nil
}

// borrar hace docker rm -f de los contenedores del agente (y de nombre, aunque todavía no
// se vea) y confirma que no quedó ninguno.
func (g Gestor) borrar(id, nombre string) error {
	dormir := g.Dormir
	if dormir == nil {
		dormir = time.Sleep
	}
	var quedan []string
	for intento := 0; intento < 5; intento++ {
		if intento > 0 {
			dormir(time.Second)
		}
		hay, err := g.contenedores(id)
		if err != nil {
			return err
		}
		if nombre != "" && !slices.Contains(hay, nombre) && intento == 0 {
			hay = append(hay, nombre)
		}
		for _, n := range hay {
			// Puede no existir ya, o estar borrándose por --rm: lo que vale es el ps.
			_, _ = g.docker("rm", "-f", "-v", n)
		}
		if quedan, err = g.contenedores(id); err != nil {
			return err
		}
		if len(quedan) == 0 {
			return nil
		}
	}
	return fallo("docker", "no se pudo confirmar que se borró "+strings.Join(quedan, ", "))
}

// topeSalida junta stdout y corta el turno al pasar el máximo.
type topeSalida struct {
	buf    bytes.Buffer
	paso   bool
	cortar func()
}

func (w *topeSalida) Write(p []byte) (int, error) {
	if w.paso {
		return len(p), nil
	}
	if w.buf.Len()+len(p) > salidaMax {
		w.paso = true
		w.cortar()
		return len(p), nil
	}
	return w.buf.Write(p)
}

// falloTurno es un turno que corrió mal: cuenta para fallosSeguidos.
type falloTurno struct {
	codigo, detalle, stderr string
	// infra: la causa es del nodo (docker, imagen); no cuenta como intento del evento.
	infra bool
}

// correr hace el docker run. sinConfirmar: el contenedor puede haber quedado vivo.
func (g Gestor) correr(id string, n int, t TurnoCfg, entrada []byte) (out salidaTurno, mal *falloTurno, sinConfirmar error) {
	plazo := time.Duration(t.TimeoutSec) * time.Second
	if g.PlazoMax > 0 && g.PlazoMax < plazo {
		plazo = g.PlazoMax
	}
	ctx, cancel := context.WithTimeout(context.Background(), plazo)
	defer cancel()
	ctx, cortar := context.WithCancel(ctx)
	defer cortar()
	c := exec.CommandContext(ctx, g.bin(), ArgsTurno(id, n, t, g.Runtime)...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 5 * time.Second
	stdout := &topeSalida{cortar: cortar}
	errs := reloj.NuevaCola(stderrMax)
	c.Stdin, c.Stdout, c.Stderr = bytes.NewReader(entrada), stdout, errs
	err := c.Run()
	vencio := errors.Is(ctx.Err(), context.DeadlineExceeded)
	sinConfirmar = g.borrar(id, contenedor(id, n))
	stderr := limpio(errs.String())
	var salio *exec.ExitError
	switch {
	case stdout.paso:
		mal = &falloTurno{codigo: "salida_excedida", detalle: "stdout pasó los 256 KB", stderr: stderr}
	case vencio:
		mal = &falloTurno{codigo: "plazo", detalle: fmt.Sprintf("pasó su plazo de %s", plazo), stderr: stderr}
	case err != nil:
		mal = &falloTurno{codigo: "salida_error", detalle: err.Error(), stderr: stderr}
		// 125 es docker que no pudo correrlo; si no salió, ni arrancó.
		if !errors.As(err, &salio) || salio.ExitCode() == 125 {
			mal.codigo, mal.infra = "infra_docker", true
		}
	default:
		if e := estricto(stdout.buf.Bytes(), &out); e != nil {
			mal = &falloTurno{codigo: "salida_invalida", detalle: limpio(e.Error()), stderr: stderr}
		} else if out.Resumen == nil || out.Acciones == nil {
			mal = &falloTurno{codigo: "salida_invalida", detalle: "faltan resumen o acciones", stderr: stderr}
		}
	}
	// Si ni siquiera se puede preguntar qué contenedores hay, falló docker.
	if mal != nil && sinConfirmar != nil {
		mal.infra = true
	}
	return out, mal, sinConfirmar
}

// fallado anota un turno fallido: intento del evento (si la causa es del agente), racha y
// freno al llegar al tope.
func (c *cambio) fallado(en EnCurso, que string, datos map[string]any, cuentaEvento bool) error {
	datos["turno"] = en.Turno
	if err := c.anotar(que, datos); err != nil {
		return err
	}
	c.e.EnCurso = nil
	c.e.FallosSeguidos++
	c.e.Hoy.Fallidos++
	if cuentaEvento {
		if err := c.falloEvento(en.Evento); err != nil {
			return err
		}
	}
	return c.frenarSiRacha()
}

// frenarSiRacha guarda y, si la racha llegó al tope, frena.
func (c *cambio) frenarSiRacha() error {
	if c.e.Frenado == "" && c.m.Topes.FallosSeguidos > 0 && c.e.FallosSeguidos >= c.m.Topes.FallosSeguidos {
		return c.frenar("fallos_seguidos", fmt.Sprintf("%d turnos fallidos seguidos", c.e.FallosSeguidos))
	}
	return c.guardar()
}

// infra cuenta una causa del nodo que impidió arrancar: suma a la racha, no toca el evento
// ni gasta turno.
func (g Gestor) infra(id string, motivo error) error {
	cod := "interno"
	var er *reloj.Error
	if errors.As(motivo, &er) {
		cod = er.Codigo
	}
	err := g.con(id, func(c *cambio) error {
		if err := c.negativa(); err != nil {
			return err
		}
		if err := c.anotar("turno_fallo_infra", map[string]any{"codigo": cod, "detalle": limpio(motivo.Error())}); err != nil {
			return err
		}
		c.e.FallosSeguidos++
		c.e.Hoy.Fallidos++
		return c.frenarSiRacha()
	})
	if err != nil {
		return err
	}
	return motivo
}

// saltear deja constancia de por qué no corrió. Solo audita cuando la causa cambia, y hasta
// auditadasPorDia veces por día.
func (g Gestor) saltear(id string, motivo error) error {
	cod := "interno"
	if e, ok := motivo.(*reloj.Error); ok {
		cod = e.Codigo
	}
	err := g.con(id, func(c *cambio) error {
		if cod == "tope_turnos" {
			c.tocarTope("turnos")
		}
		if c.e.SinTurno != cod {
			c.e.Hoy.SinTurnos++
			if c.e.Hoy.SinTurnos <= auditadasPorDia {
				if err := c.anotar("sin_turno", map[string]any{"codigo": cod, "motivo": limpio(motivo.Error())}); err != nil {
					return err
				}
			}
			c.e.SinTurno = cod
		}
		return c.guardar()
	})
	if err != nil {
		return err
	}
	return motivo
}

// puede dice por qué el agente no tiene turno (baja, vencido, frenado, tope diario).
func (g Gestor) puede(id string) (enCurso bool, err error) {
	e, err := g.leerEstado(id)
	if err != nil {
		return false, err
	}
	m, _ := g.mandato(e)
	c := &cambio{g: g, e: e, m: m, ahora: g.ahora()}
	return e.EnCurso != nil, c.negativa()
}

// nodoLibre toma uno de los lugares de turno del nodo.
func (g Gestor) nodoLibre() (func(), error) {
	for i := 0; i < max(g.Paralelos, 1); i++ {
		soltar, ocupado, err := trabar(filepath.Join(g.raiz(), ".nodo", "turno-"+strconv.Itoa(i)+".lock"), false)
		if err != nil {
			return nil, err
		}
		if !ocupado {
			return soltar, nil
		}
	}
	return nil, fallo("nodo_ocupado", fmt.Sprintf("ya corren %d turnos en el nodo", max(g.Paralelos, 1)))
}

// Turno corre un turno. Un error sin Resultado es que no corrió; con Resultado, que corrió mal.
func (g Gestor) Turno(ctx context.Context, id string) (*Resultado, error) {
	res, err := g.turno(ctx, id)
	if _, e := g.leerEstado(id); e == nil {
		g.avisarPendientes(id)
	}
	return res, err
}

func (g Gestor) turno(ctx context.Context, id string) (*Resultado, error) {
	enCurso, negado := g.puede(id)
	// Un turno que quedó a medias se cierra aunque el agente ya no pueda correr.
	if negado != nil && !enCurso {
		// con() frena por auditoría rota o mandato alterado.
		if err := g.con(id, func(*cambio) error { return nil }); err != nil {
			return nil, err
		}
		return nil, negado
	}
	soltarTurno, ocupado, err := trabar(g.ruta(id, "turno.lock"), false)
	if err != nil {
		return nil, err
	}
	if ocupado {
		return nil, fallo("ocupado", "ya hay un turno de este agente corriendo")
	}
	defer soltarTurno()
	// Con un turno a medias el contenedor puede seguir: se borra aunque ya no se corra.
	if enCurso {
		_ = g.borrar(id, "")
	}

	var cfg TurnoCfg
	err = g.con(id, func(c *cambio) error {
		if en := c.e.EnCurso; en != nil {
			if err := c.fallado(*en, "turno_interrumpido", map[string]any{"desde": en.Desde}, true); err != nil {
				return err
			}
		}
		if err := c.negativa(); err != nil {
			return err
		}
		if n := c.e.Hoy.Violaciones; n >= c.m.Topes.RechazosPorDia {
			if err := c.frenar("rechazos", fmt.Sprintf("%d propuestas fuera del mandato hoy", n)); err != nil {
				return err
			}
			return c.negativa()
		}
		cfg = c.m.Turno
		cfg.Imagen = c.e.ImagenID
		if c.e.Hoy.Turnos >= c.m.Topes.TurnosPorDia {
			return fallo("tope_turnos", fmt.Sprintf("ya corrió %d turnos hoy (UTC)", c.e.Hoy.Turnos))
		}
		return nil
	})
	if err != nil {
		var e *reloj.Error
		if errors.As(err, &e) && e.Codigo == "tope_turnos" {
			return nil, g.saltear(id, err)
		}
		return nil, err
	}
	// Antes de pedir lugar: fuera los huérfanos, y la imagen del alta tiene que estar.
	if err := g.borrar(id, ""); err != nil {
		return nil, g.infra(id, err)
	}
	if _, err := g.docker("image", "inspect", "--format", "{{.Id}}", cfg.Imagen); err != nil || !reImagenID.MatchString(cfg.Imagen) {
		return nil, g.infra(id, fallo("imagen_ausente", "la imagen del alta ("+cfg.Imagen+") no está en el nodo"))
	}
	soltarNodo, err := g.nodoLibre()
	if err != nil {
		return nil, g.saltear(id, err)
	}
	defer soltarNodo()
	nodo := g.Nodo
	nodo.SinEspera = true
	soltarMem, err := nodo.Admitir(ctx, reloj.PrefijoAgente+id, "turno", cfg.MemMB, nil)
	if err != nil {
		return nil, g.saltear(id, err)
	}
	defer soltarMem()

	var en EnCurso
	var entrada []byte
	res := &Resultado{Acciones: []Accion{}}
	err = g.con(id, func(c *cambio) error {
		if err := c.negativa(); err != nil {
			return err
		}
		cola, err := g.pendientes(id)
		if err != nil {
			return err
		}
		n := c.e.Turnos + 1
		in := entradaTurno{Agente: id, Turno: n, Proposito: c.m.Proposito, Acciones: []tipoTurno{}, Ultimas: []accionPasada{}, RechazadasPorMandato: c.e.Hoy.Violaciones}
		for _, a := range c.m.Acciones {
			in.Acciones = append(in.Acciones, tipoTurno{a.Tipo, a.Campos})
		}
		for _, a := range c.e.Ultimas {
			in.Ultimas = append(in.Ultimas, accionPasada{a.Tipo, a.Clave, a.Campos, a.Estado, a.Codigo})
		}
		en = EnCurso{Turno: n, Contenedor: contenedor(id, n), Desde: c.ahora.UTC().Format(time.RFC3339)}
		datos := map[string]any{"turno": n}
		if len(cola) > 0 {
			ev, err := g.leerEvento(id, cola[0])
			if err != nil {
				return err
			}
			in.Evento = &eventoTurno{ev.Clave, ev.Datos}
			en.Evento, res.Evento = ev.Seq, ev.Clave
			datos["evento"] = map[string]any{"seq": ev.Seq, "clave": limpio(ev.Clave), "datos": limpio(string(ev.Datos)), "intento": ev.Intentos + 1}
		}
		if entrada, err = json.Marshal(in); err != nil {
			return err
		}
		if err := c.anotar("turno_inicio", datos); err != nil {
			return err
		}
		c.e.Turnos, c.e.EnCurso, c.e.SinTurno = n, &en, ""
		c.e.UltimoTurno = c.ahora.UTC().Format(time.RFC3339)
		c.e.Hoy.Turnos++
		return c.guardar()
	})
	if err != nil {
		return nil, err
	}
	res.Turno = en.Turno

	out, mal, sinConfirmar := g.correr(id, en.Turno, cfg, entrada)

	var falla error
	err = g.con(id, func(c *cambio) error {
		if c.e.EnCurso == nil || c.e.EnCurso.Turno != en.Turno {
			return fallo("interno", "el turno ya no figura en curso")
		}
		if sinConfirmar != nil && c.e.Frenado == "" {
			if err := c.frenar("contenedor_sin_confirmar", sinConfirmar.Error()); err != nil {
				return err
			}
		}
		if mal != nil {
			falla = fallo(mal.codigo, mal.detalle)
			return c.fallado(en, "turno_fallo", map[string]any{"codigo": mal.codigo, "detalle": mal.detalle, "stderr": mal.stderr}, !mal.infra)
		}
		// Frenado, dado de baja o vencido mientras corría: lo que contestó no vale.
		if n := c.negativa(); n != nil {
			falla = n
			if err := c.anotar("turno_descartado", map[string]any{"turno": en.Turno, "motivo": limpio(n.Error())}); err != nil {
				return err
			}
			c.e.EnCurso = nil
			return c.guardar()
		}
		res.Resumen = limpio(*out.Resumen)
		var err error
		if res.Acciones, err = c.juzgar(en.Turno, *out.Acciones); err != nil {
			return err
		}
		if err := c.anotar("turno_fin", map[string]any{"turno": en.Turno, "resumen": res.Resumen}); err != nil {
			return err
		}
		// Atendido va en el mismo guardado: si se cae antes de borrar el archivo, se borra después.
		c.e.EnCurso, c.e.FallosSeguidos, c.e.Atendido = nil, 0, en.Evento
		if err := c.guardar(); err != nil {
			return err
		}
		if en.Evento != 0 {
			if err := os.Remove(g.rutaEvento(id, en.Evento)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if n := c.e.Hoy.Violaciones; n >= c.m.Topes.RechazosPorDia {
			return c.frenar("rechazos", fmt.Sprintf("%d propuestas fuera del mandato hoy", n))
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	return res, falla
}
