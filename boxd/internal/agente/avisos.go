package agente

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Niveles de un aviso.
const (
	NivelDecision = "decision"
	NivelProblema = "problema"
	NivelResumen  = "resumen"
)

// PorVencer: con cuánta anticipación se avisa que un agente vence.
const PorVencer = 72 * time.Hour

// topeSinMandato: con el mandato alterado no se le cree el tope, y el aviso tiene que salir.
const topeSinMandato = 5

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

// El texto llega ya limpio: lo del agente se guarda redactado, y redactar de nuevo taparía la
// clave y el hash, que son de boxd y hacen falta para aprobar.
//
// avisar manda un aviso una sola vez por causa y dentro del tope diario. El último lugar del
// tope se usa para avisar que se llegó. Que falle no rompe nada, pero queda auditado y la
// causa se vuelve a intentar.
func (g Gestor) avisar(id, nivel, causa, texto string) {
	if g.AvisoCmd == "" {
		return
	}
	var a *Aviso
	err := g.con(id, func(c *cambio) error {
		tope := c.m.Topes.AvisosPorDia
		if tope == 0 {
			tope = topeSinMandato
		}
		if slices.Contains(c.e.Avisadas, causa) || c.e.Hoy.Avisos >= tope {
			return nil
		}
		if c.e.Hoy.Avisos+1 == tope {
			texto = fmt.Sprintf("llegó al tope de %d avisos de hoy (UTC): no salen más hasta mañana. El último era: %s", tope, texto)
			nivel, causa = NivelProblema, "tope:avisos:"+c.e.Hoy.Dia
		}
		x := Aviso{Agente: id, Duenio: c.m.Duenio, Nivel: nivel, Causa: causa, Texto: texto, TS: c.ahora.UTC().Format(time.RFC3339)}
		if err := c.anotar("aviso", map[string]any{"nivel": x.Nivel, "causa": x.Causa, "texto": x.Texto}); err != nil {
			return err
		}
		c.e.Hoy.Avisos++
		c.e.Avisadas = ultimos(append(c.e.Avisadas, causa), 500)
		a = &x
		return c.guardar()
	})
	if err != nil || a == nil {
		return
	}
	if err := g.enviar(*a); err != nil {
		_ = g.con(id, func(c *cambio) error {
			if err := c.anotar("aviso_fallo", map[string]any{"causa": a.Causa, "error": limpio(err.Error())}); err != nil {
				return err
			}
			c.e.Avisadas = slices.DeleteFunc(c.e.Avisadas, func(x string) bool { return x == a.Causa })
			return c.guardar()
		})
	}
}

// avisarPendientes mira el estado y avisa lo que todavía no se avisó.
func (g Gestor) avisarPendientes(id string) {
	if g.AvisoCmd == "" {
		return
	}
	e, err := g.leerEstado(id)
	if err != nil || e.Baja {
		return
	}
	// Con la auditoría rota el aviso ya salió al frenar.
	if _, err := g.integra(e); err != nil {
		return
	}
	m, err := g.mandato(e)
	if e.Frenado != "" {
		g.avisar(id, NivelProblema, "frenado:"+e.Frenado+":"+e.FrenadoEn, "quedó frenado ("+e.Frenado+"): "+e.FrenoMotivo)
	}
	if err != nil {
		return
	}
	ahora := g.ahora()
	switch {
	case !ahora.Before(m.Vence()):
		g.avisar(id, NivelProblema, "vencido", "venció el "+m.VenceEn+" y ya no corre")
		return
	case m.Vence().Sub(ahora) <= PorVencer:
		g.avisar(id, NivelProblema, "por_vencer", "vence el "+m.VenceEn)
	}
	e.rodar(ahora)
	if len(e.TopesHoy) > 0 {
		for _, t := range e.TopesHoy {
			g.avisar(id, NivelProblema, "tope:"+t+":"+e.Hoy.Dia, "llegó al tope diario de "+t)
		}
	}
	for _, seq := range e.Apartados {
		g.avisar(id, NivelProblema, fmt.Sprintf("apartado:%d", seq), fmt.Sprintf("el evento %d falló %d veces y se apartó", seq, IntentosMax))
	}
	todas, err := g.acciones(id)
	if err != nil {
		return
	}
	var claves []string
	for k, a := range todas {
		if a.Estado == EsperaOK {
			claves = append(claves, k)
		}
	}
	slices.Sort(claves)
	for _, k := range claves {
		a := todas[k]
		campos, _ := json.Marshal(a.Campos)
		g.avisar(id, NivelDecision, "decision:"+k, strings.Join([]string{"espera OK:", a.Tipo, "accion", k, "hash", a.Hash, "campos", string(campos)}, " "))
	}
}
