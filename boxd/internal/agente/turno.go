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
	Tipo   string            `json:"tipo"`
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
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--user", "65534:65534", "--log-driver", "none"}
	if runtime != "" {
		args = append(args, "--runtime", runtime)
	}
	return append(append(args, t.Imagen), t.Cmd...)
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
			_, _ = g.docker("rm", "-f", n)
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
	switch {
	case stdout.paso:
		mal = &falloTurno{"salida_excedida", "stdout pasó los 256 KB", stderr}
	case vencio:
		mal = &falloTurno{"plazo", fmt.Sprintf("pasó su plazo de %s", plazo), stderr}
	case err != nil:
		mal = &falloTurno{"salida_error", err.Error(), stderr}
	default:
		if e := estricto(stdout.buf.Bytes(), &out); e != nil {
			mal = &falloTurno{"salida_invalida", limpio(e.Error()), stderr}
		} else if out.Resumen == nil || out.Acciones == nil {
			mal = &falloTurno{"salida_invalida", "faltan resumen o acciones", stderr}
		}
	}
	return out, mal, sinConfirmar
}

// fallado anota un turno fallido: intento del evento, racha y freno al llegar al tope.
func (c *cambio) fallado(en EnCurso, que string, datos map[string]any) error {
	datos["turno"] = en.Turno
	if err := c.anotar(que, datos); err != nil {
		return err
	}
	c.e.EnCurso = nil
	c.e.FallosSeguidos++
	c.e.Hoy.Fallidos++
	if err := c.falloEvento(en.Evento); err != nil {
		return err
	}
	if c.e.Frenado == "" && c.m.Topes.FallosSeguidos > 0 && c.e.FallosSeguidos >= c.m.Topes.FallosSeguidos {
		return c.frenar("fallos_seguidos", fmt.Sprintf("%d turnos fallidos seguidos", c.e.FallosSeguidos))
	}
	return c.guardar()
}

// saltear deja constancia de por qué no corrió. Solo audita cuando la causa cambia, para que
// un tic por minuto no llene la auditoría.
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
			if err := c.anotar("sin_turno", map[string]any{"codigo": cod, "motivo": limpio(motivo.Error())}); err != nil {
				return err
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

	var cfg TurnoCfg
	err = g.con(id, func(c *cambio) error {
		if en := c.e.EnCurso; en != nil {
			if err := c.fallado(*en, "turno_interrumpido", map[string]any{"desde": en.Desde}); err != nil {
				return err
			}
		}
		cfg = c.m.Turno
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := g.borrar(id, ""); err != nil {
		return nil, g.saltear(id, err)
	}
	err = g.con(id, func(c *cambio) error {
		if err := c.negativa(); err != nil {
			return err
		}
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
	soltarNodo, err := g.nodoLibre()
	if err != nil {
		return nil, g.saltear(id, err)
	}
	defer soltarNodo()
	nodo := g.Nodo
	nodo.SinEspera = true
	// ":" no puede ser parte de un id de WI: el ticket no se confunde con el de una caja.
	soltarMem, err := nodo.Admitir(ctx, "agente:"+id, "turno", cfg.MemMB, nil)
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
		cola, err := g.cola(id)
		if err != nil {
			return err
		}
		n := c.e.Turnos + 1
		in := entradaTurno{Agente: id, Turno: n, Proposito: c.m.Proposito, Acciones: []tipoTurno{}, Ultimas: []accionPasada{}}
		for _, a := range c.m.Acciones {
			in.Acciones = append(in.Acciones, tipoTurno{a.Tipo, a.Campos})
		}
		for _, a := range c.e.Ultimas {
			in.Ultimas = append(in.Ultimas, accionPasada{a.Tipo, a.Campos, a.Estado, a.Codigo})
		}
		en = EnCurso{Turno: n, Contenedor: contenedor(id, n), Desde: c.ahora.UTC().Format(time.RFC3339)}
		datos := map[string]any{"turno": n}
		if len(cola) > 0 {
			ev := cola[0]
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
			return c.fallado(en, "turno_fallo", map[string]any{"codigo": mal.codigo, "detalle": mal.detalle, "stderr": mal.stderr})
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
		c.e.EnCurso, c.e.FallosSeguidos = nil, 0
		if err := c.guardar(); err != nil {
			return err
		}
		if en.Evento != 0 {
			if err := os.Remove(g.rutaEvento(id, en.Evento)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	return res, falla
}
