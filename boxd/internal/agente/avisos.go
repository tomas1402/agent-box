package agente

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Niveles de un aviso. Cada uno tiene su cupo diario.
const (
	NivelDecision = "decision"
	NivelProblema = "problema"
	NivelResumen  = "resumen"
)

// PorVencer: con cuánta anticipación se avisa que un agente vence.
const PorVencer = 72 * time.Hour

const (
	// topeSinMandato: con el mandato alterado no se le cree el tope, y el aviso tiene que salir.
	topeSinMandato = 5
	// entreIntentos: como mucho un intento por causa en este lapso.
	entreIntentos = time.Minute
	// porAvisarMax y porAvisarEdad acotan lo que espera salir. Lo que sigue pasando se
	// vuelve a encolar solo.
	porAvisarMax  = 100
	porAvisarEdad = 48 * time.Hour
)

var plazoAviso = 10 * time.Second

// Aviso es el JSON que recibe aviso-cmd por stdin.
type Aviso struct {
	Agente string `json:"agente"`
	Duenio string `json:"duenio,omitempty"`
	Nivel  string `json:"nivel"`
	Causa  string `json:"causa"`
	Texto  string `json:"texto"`
	TS     string `json:"ts"`
}

// enviar corre aviso-cmd, sin shell.
func (g Gestor) enviar(a Aviso) error {
	if g.AvisoCmd == "" {
		return nil
	}
	b, _ := json.Marshal(a)
	ctx, cancel := context.WithTimeout(context.Background(), plazoAviso)
	defer cancel()
	c := exec.CommandContext(ctx, g.AvisoCmd)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
	c.Stdin = bytes.NewReader(append(b, '\n'))
	return c.Run()
}

// reciente dice si la causa se intentó hace menos de entreIntentos.
func (e Estado) reciente(causa string, ahora time.Time) bool {
	t, err := time.Parse(time.RFC3339, e.Intentos[causa])
	return err == nil && !ahora.Before(t) && ahora.Sub(t) < entreIntentos
}

func (e *Estado) intento(causa string, ahora time.Time) {
	if e.Intentos == nil {
		e.Intentos = map[string]string{}
	}
	for k := range e.Intentos {
		if !e.reciente(k, ahora) {
			delete(e.Intentos, k)
		}
	}
	e.Intentos[causa] = ahora.UTC().Format(time.RFC3339)
}

// encolar deja un aviso esperando salir, una vez por causa. El texto llega ya limpio: lo del
// agente se guarda sin credenciales, y redactar de nuevo taparía la clave y el hash, que son
// de boxd y hacen falta para aprobar. Cada nivel tiene su lugar en la espera: muchas decisiones
// no desalojan un problema. Lo que no entra se vuelve a derivar en la próxima pasada.
func (c *cambio) encolar(nivel, causa, texto string) bool {
	if slices.Contains(c.e.Avisadas, causa) || slices.ContainsFunc(c.e.PorAvisar, func(a Aviso) bool { return a.Causa == causa }) {
		return false
	}
	n := 0
	for _, a := range c.e.PorAvisar {
		if a.Nivel == nivel {
			n++
		}
	}
	if n >= porAvisarMax {
		return false
	}
	c.e.PorAvisar = append(c.e.PorAvisar, Aviso{Agente: c.e.ID, Duenio: c.m.Duenio, Nivel: nivel, Causa: causa, Texto: texto, TS: c.ahora.UTC().Format(time.RFC3339)})
	return true
}

// escribible dice si se puede agregar a la auditoría.
func (g Gestor) escribible(id string) bool {
	f, err := os.OpenFile(g.auditoria(id), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// reservar elige el próximo aviso que puede salir y le guarda el lugar en el cupo.
func (g Gestor) reservar(id string, vistos map[string]bool) (envio *Aviso, causa string) {
	_ = g.con(id, func(c *cambio) error {
		todas, err := g.acciones(id)
		if err != nil {
			return err
		}
		antes := len(c.e.PorAvisar)
		limite := c.ahora.Add(-porAvisarEdad).UTC().Format(time.RFC3339)
		c.e.PorAvisar = slices.DeleteFunc(c.e.PorAvisar, func(a Aviso) bool {
			k, decision := strings.CutPrefix(a.Causa, "decision:")
			return a.TS < limite || decision && todas[k].Estado != EsperaOK
		})
		cambio := len(c.e.PorAvisar) != antes
		for _, p := range c.e.PorAvisar {
			if vistos[p.Causa] {
				continue
			}
			vistos[p.Causa] = true
			tope := c.m.Topes.AvisosPorDia
			if tope == 0 {
				tope = topeSinMandato
			}
			if p.Nivel == NivelResumen {
				tope = 1
			}
			n := c.e.Hoy.Avisos[p.Nivel]
			if n >= tope {
				continue
			}
			x := p
			// El último lugar del cupo se usa para decir que se llegó.
			if p.Nivel != NivelResumen && n+1 == tope {
				x.Causa = "tope:avisos:" + p.Nivel + ":" + c.e.Hoy.Dia
				x.Texto = fmt.Sprintf("llegó al tope de %d avisos de %s de hoy (UTC): no salen más hasta mañana. El último era: %s", tope, p.Nivel, p.Texto)
				if slices.Contains(c.e.Avisadas, x.Causa) {
					continue
				}
			}
			if c.e.reciente(x.Causa, c.ahora) {
				continue
			}
			c.e.intento(x.Causa, c.ahora)
			if c.e.Hoy.Avisos == nil {
				c.e.Hoy.Avisos = map[string]int{}
			}
			c.e.Hoy.Avisos[p.Nivel]++
			x.TS = c.ahora.UTC().Format(time.RFC3339)
			envio, causa = &x, p.Causa
			cambio = true
			break
		}
		if cambio {
			return c.guardar()
		}
		return nil
	})
	return envio, causa
}

// despachar manda lo que espera salir. La causa se marca como avisada recién cuando salió;
// un envío que falla devuelve el lugar y se reintenta. Al primer fallo corta: un aviso-cmd
// colgado cuesta un plazo por pasada, no uno por aviso. El que falló pasa al final, para que un
// aviso que nunca sale no tape a los demás.
func (g Gestor) despachar(id string) {
	if g.AvisoCmd == "" || !g.escribible(id) {
		return
	}
	vistos := map[string]bool{}
	for {
		a, causa := g.reservar(id, vistos)
		if a == nil {
			return
		}
		errEnvio := g.enviar(*a)
		_ = g.con(id, func(c *cambio) error {
			if errEnvio != nil {
				if c.e.Hoy.Avisos[a.Nivel] > 0 {
					c.e.Hoy.Avisos[a.Nivel]--
				}
				if !slices.Contains(c.e.Hoy.AvisosFallos, a.Causa) {
					if err := c.anotar("aviso_fallo", map[string]any{"causa": a.Causa, "error": limpio(errEnvio.Error())}); err != nil {
						return err
					}
					c.e.Hoy.AvisosFallos = ultimos(append(c.e.Hoy.AvisosFallos, a.Causa), porAvisarMax)
				}
				if i := slices.IndexFunc(c.e.PorAvisar, func(p Aviso) bool { return p.Causa == causa }); i >= 0 {
					p := c.e.PorAvisar[i]
					c.e.PorAvisar = append(slices.Delete(c.e.PorAvisar, i, i+1), p)
				}
				return c.guardar()
			}
			if err := c.anotar("aviso", map[string]any{"nivel": a.Nivel, "causa": a.Causa, "texto": a.Texto}); err != nil {
				return err
			}
			c.e.Avisadas = ultimos(append(c.e.Avisadas, a.Causa), 500)
			delete(c.e.Intentos, a.Causa)
			if a.Causa == causa {
				c.e.PorAvisar = slices.DeleteFunc(c.e.PorAvisar, func(p Aviso) bool { return p.Causa == causa })
			}
			return c.guardar()
		})
		if errEnvio != nil {
			return
		}
	}
}

// avisar encola un aviso y trata de mandarlo.
func (g Gestor) avisar(id, nivel, causa, texto string) {
	if g.AvisoCmd == "" {
		return
	}
	_ = g.con(id, func(c *cambio) error {
		if c.encolar(nivel, causa, texto) {
			return c.guardar()
		}
		return nil
	})
	g.despachar(id)
}

// avisarAuditoria avisa que no se puede auditar. No depende de poder escribir: si el estado
// tampoco se guarda, avisa en cada llamada (una por tic).
func (g Gestor) avisarAuditoria(id string) {
	if g.AvisoCmd == "" {
		return
	}
	e, err := g.leerEstado(id)
	if err != nil || e.Baja {
		return
	}
	ahora := g.ahora()
	a := Aviso{Agente: id, Nivel: NivelProblema, TS: ahora.UTC().Format(time.RFC3339)}
	switch _, err := g.integra(e); {
	case errors.Is(err, errRota):
		a.Causa, a.Texto = causaAuditoria+":"+e.FrenadoEn, "quedó frenado: "+err.Error()
	case err != nil || !g.escribible(id):
		a.Causa = "auditoria_no_escribible:" + ahora.UTC().Format("2006-01-02")
		a.Texto = "no se puede escribir su auditoría: no se hace nada hasta que se arregle"
	default:
		return
	}
	if soltar, _, err := trabar(g.ruta(id, "estado.lock"), true); err == nil {
		defer soltar()
		if x, err := g.leerEstado(id); err == nil {
			e = x
		}
	}
	if slices.Contains(e.Avisadas, a.Causa) || e.reciente(a.Causa, ahora) {
		return
	}
	if m, err := g.mandato(e); err == nil {
		a.Duenio = m.Duenio
	}
	e.intento(a.Causa, ahora)
	_ = guardar(g.ruta(id, "estado.json"), e)
	if g.enviar(a) == nil {
		e.Avisadas = ultimos(append(e.Avisadas, a.Causa), 500)
		_ = guardar(g.ruta(id, "estado.json"), e)
	}
}

// avisarPendientes mira el estado, encola lo que todavía no se avisó y manda lo que espera.
func (g Gestor) avisarPendientes(id string) {
	if g.AvisoCmd == "" {
		return
	}
	e, err := g.leerEstado(id)
	if err != nil || e.Baja {
		return
	}
	_ = g.con(id, func(c *cambio) error {
		hay := false
		poner := func(nivel, causa, texto string) { hay = c.encolar(nivel, causa, texto) || hay }
		g.derivar(c, poner)
		if hay {
			return c.guardar()
		}
		return nil
	})
	g.despachar(id)
}

// derivar son los avisos que salen de cómo está el agente.
func (g Gestor) derivar(c *cambio, poner func(nivel, causa, texto string)) {
	e := c.e
	if e.Frenado != "" && e.Frenado != causaAuditoria {
		poner(NivelProblema, "frenado:"+e.Frenado+":"+e.FrenadoEn, "quedó frenado ("+e.Frenado+"): "+e.FrenoMotivo)
	}
	if c.m.VenceEn == "" {
		return
	}
	switch {
	case e.relojAtras(c.ahora):
		poner(NivelProblema, "reloj_atras:"+e.Hora, "no corre: el reloj del nodo está atrás de "+e.Hora)
		return
	case !c.ahora.Before(c.m.Vence()):
		poner(NivelProblema, "vencido", "venció el "+c.m.VenceEn+" y ya no corre")
		return
	case c.m.Vence().Sub(c.ahora) <= PorVencer:
		poner(NivelProblema, "por_vencer", "vence el "+c.m.VenceEn)
	}
	for _, t := range e.TopesHoy {
		poner(NivelProblema, "tope:"+t+":"+e.Hoy.Dia, "llegó al tope diario de "+t)
	}
	for _, seq := range e.Apartados {
		poner(NivelProblema, fmt.Sprintf("apartado:%d", seq), fmt.Sprintf("el evento %d falló %d veces y se apartó", seq, IntentosMax))
	}
	todas, err := g.acciones(e.ID)
	if err != nil {
		return
	}
	var esperan []Accion
	for _, a := range todas {
		if a.Estado == EsperaOK {
			esperan = append(esperan, a)
		}
	}
	ordenar(esperan)
	for _, a := range esperan {
		campos, _ := json.Marshal(a.Campos)
		poner(NivelDecision, "decision:"+a.Clave, strings.Join([]string{"espera OK:", a.Tipo, "accion", a.Clave, "hash", a.Hash, "campos", string(campos)}, " "))
	}
}
