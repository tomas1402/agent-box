package agente

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// Vista es un agente como lo muestran estado y lista.
type Vista struct {
	ID       string `json:"id"`
	Duenio   string `json:"duenio,omitempty"`
	VenceEn  string `json:"venceEn,omitempty"`
	Fase     string `json:"estado"`
	Causa    string `json:"causa,omitempty"`
	Motivo   string `json:"motivo,omitempty"`
	Atrasado bool   `json:"atrasado"`
	Eventos  int    `json:"eventosEnCola"`
	Esperan  int    `json:"esperanOk"`

	UltimoTurno    string     `json:"ultimoTurno,omitempty"`
	Turnos         int        `json:"turnos"`
	FallosSeguidos int        `json:"fallosSeguidos"`
	Hoy            Contadores `json:"hoy"`
	// Pendientes: las acciones que esperan OK, con la clave y el hash para aprobarlas.
	Pendientes []Accion `json:"pendientes,omitempty"`
	Ultimas    []Accion `json:"ultimas,omitempty"`
}

// atrasado: debía despertar hace más de dos cadencias.
func atrasado(e Estado, m Mandato, ahora time.Time) bool {
	desde := e.UltimoTurno
	if desde == "" {
		desde = e.Alta
	}
	t, err := time.Parse(time.RFC3339, desde)
	if err != nil {
		return false
	}
	return ahora.Sub(t.Add(m.cadencia())) > 2*m.cadencia()
}

// Ver lee un agente sin cambiar nada.
func (g Gestor) Ver(id string) (Vista, error) {
	e, err := g.leerEstado(id)
	if err != nil {
		return Vista{}, err
	}
	ahora := g.ahora()
	e.rodar(ahora)
	v := Vista{ID: id, Fase: "activo", UltimoTurno: e.UltimoTurno, Turnos: e.Turnos, FallosSeguidos: e.FallosSeguidos, Hoy: e.Hoy, Ultimas: e.Ultimas}
	m, errM := g.mandato(e)
	v.Duenio, v.VenceEn = m.Duenio, m.VenceEn
	switch {
	case e.Baja:
		v.Fase = "baja"
	case e.Frenado != "":
		v.Fase, v.Causa, v.Motivo = "frenado", e.Frenado, e.FrenoMotivo
	case errM != nil:
		v.Fase, v.Causa = "frenado", "mandato_alterado"
	case !ahora.Before(m.Vence()):
		v.Fase = "vencido"
	}
	if _, err := g.integra(e); err != nil {
		v.Fase, v.Causa, v.Motivo = "frenado", causaAuditoria, err.Error()
		if e.Baja {
			v.Fase = "baja"
		}
	}
	v.Atrasado = v.Fase == "activo" && atrasado(e, m, ahora)
	cola, err := g.cola(id)
	if err != nil {
		return v, err
	}
	v.Eventos = len(cola)
	todas, err := g.acciones(id)
	if err != nil {
		return v, err
	}
	for _, a := range todas {
		if a.Estado == EsperaOK {
			v.Pendientes = append(v.Pendientes, a)
		}
	}
	ordenar(v.Pendientes)
	v.Esperan = len(v.Pendientes)
	return v, nil
}

// Paso es lo que hizo tic con un agente.
type Paso struct {
	ID        string     `json:"id"`
	Atrasado  bool       `json:"atrasado,omitempty"`
	Codigo    string     `json:"codigo,omitempty"`
	Mensaje   string     `json:"mensaje,omitempty"`
	Resultado *Resultado `json:"resultado,omitempty"`
}

// toca dice si el agente tiene algo para hacer ahora.
func (g Gestor) toca(e Estado, m Mandato) bool {
	if e.EnCurso != nil {
		return true
	}
	ahora := g.ahora()
	if e.Frenado != "" || !ahora.Before(m.Vence()) {
		return false
	}
	if cola, err := g.cola(e.ID); err != nil || len(cola) > 0 {
		return true
	}
	t, err := time.Parse(time.RFC3339, e.UltimoTurno)
	return err != nil || !ahora.Before(t.Add(m.cadencia()))
}

// resumen manda, una vez, lo que pasó el último día con actividad.
func (g Gestor) resumen(id string) {
	e, err := g.leerEstado(id)
	if err != nil {
		return
	}
	e.rodar(g.ahora())
	a := e.Anterior
	if a.Dia == "" {
		return
	}
	g.avisar(id, NivelResumen, "resumen:"+a.Dia, fmt.Sprintf("el %s (UTC): %d turnos (%d fallidos), %d acciones aceptadas y %d rechazadas", a.Dia, a.Turnos, a.Fallidos, a.Aceptadas, a.Rechazadas))
}

// Tic recorre todos los agentes y corre los turnos que tocan, hasta Paralelos a la vez.
func (g Gestor) Tic(ctx context.Context) ([]Paso, error) {
	ids, err := g.IDs()
	if err != nil {
		return nil, err
	}
	pasos := make([]Paso, len(ids))
	lugar := make(chan struct{}, max(g.Paralelos, 1))
	var wg sync.WaitGroup
	for i, id := range ids {
		pasos[i] = Paso{ID: id}
		e, err := g.leerEstado(id)
		if err != nil {
			pasos[i].Codigo, pasos[i].Mensaje = "interno", err.Error()
			continue
		}
		if e.Baja {
			pasos[i].Codigo = "baja"
			continue
		}
		m, errM := g.mandato(e)
		if _, errA := g.integra(e); errM != nil || errA != nil {
			// Turno los frena y devuelve el código.
		} else {
			pasos[i].Atrasado = e.Frenado == "" && g.ahora().Before(m.Vence()) && atrasado(e, m, g.ahora())
			if pasos[i].Atrasado {
				g.avisar(id, NivelProblema, "atrasado:"+e.UltimoTurno, "está atrasado: no despierta desde "+o(e.UltimoTurno, e.Alta))
			}
			g.resumen(id)
			if !g.toca(e, m) {
				g.avisarPendientes(id)
				pasos[i].Codigo = "no_toca"
				var er *reloj.Error
				if _, err := g.puede(id); errors.As(err, &er) {
					pasos[i].Codigo, pasos[i].Mensaje = er.Codigo, er.Mensaje
				}
				continue
			}
		}
		lugar <- struct{}{}
		wg.Add(1)
		go func(p *Paso) {
			defer func() { <-lugar; wg.Done() }()
			res, err := g.Turno(ctx, p.ID)
			p.Resultado = res
			var er *reloj.Error
			if errors.As(err, &er) {
				p.Codigo, p.Mensaje = er.Codigo, er.Mensaje
			} else if err != nil {
				p.Codigo, p.Mensaje = "interno", err.Error()
			}
		}(&pasos[i])
	}
	wg.Wait()
	return pasos, nil
}

func o(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Auditoria verifica la cadena entera y la devuelve.
func (g Gestor) Auditoria(id string) ([]Entrada, error) {
	e, err := g.leerEstado(id)
	if err != nil {
		return nil, err
	}
	entradas, err := Cadena(g.auditoria(id))
	if err == nil && (len(entradas) < e.AudSeq || (e.AudSeq > 0 && entradas[e.AudSeq-1].Hash != e.AudHash)) {
		err = rota("le faltan líneas al final")
	}
	if err != nil {
		return entradas, fallo("auditoria", err.Error())
	}
	return entradas, nil
}
