package agente

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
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
	case e.relojAtras(ahora):
		v.Fase, v.Causa, v.Motivo = "frenado", "reloj_atras", "el reloj del nodo está atrás de "+e.Hora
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
	cola, err := g.pendientes(id)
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
	if e.Frenado != "" || e.relojAtras(ahora) || !ahora.Before(m.Vence()) {
		return false
	}
	if cola, err := g.pendientes(e.ID); err != nil || len(cola) > 0 {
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

// latidoCada: cada cuánto un tic que sigue corriendo lo vuelve a marcar.
var latidoCada = time.Minute

// sinAvanceMax: pasado este tiempo sin terminar nada, el tic deja de marcarse y el vigía avisa.
// Es el plazo máximo de un turno (30 min) más lo que tarda en cerrarse.
var sinAvanceMax = 35 * time.Minute

// latir marca que el tic anda. El vigía del nodo mira la fecha de este archivo.
func (g Gestor) latir() error {
	dir := filepath.Join(g.raiz(), ".nodo")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "ultimo-tic"), []byte(g.ahora().UTC().Format(time.RFC3339)+"\n"), 0o600)
}

// barrer borra los contenedores de un agente que no tiene un turno vivo (también de baja,
// frenado o vencido). La traba del turno dice si hay alguien.
func (g Gestor) barrer(id string) error {
	soltar, ocupado, err := trabar(g.ruta(id, "turno.lock"), false)
	if err != nil || ocupado {
		return err
	}
	defer soltar()
	return g.borrar(id, "")
}

// Tic recorre todos los agentes, completa lo que haya quedado a medias y corre los turnos que
// tocan, hasta Paralelos a la vez.
func (g Gestor) Tic(ctx context.Context) ([]Paso, error) {
	if err := g.latir(); err != nil {
		return nil, err
	}
	// Tic no vuelve hasta que la marca periódica terminó.
	parar, parado := make(chan struct{}), make(chan struct{})
	var avance atomic.Int64
	avanzar := func() { avance.Store(time.Now().UnixNano()) }
	avanzar()
	t := time.NewTicker(latidoCada)
	defer func() { t.Stop(); close(parar); <-parado }()
	go func() {
		defer close(parado)
		for {
			select {
			case <-parar:
				return
			case <-t.C:
				if time.Since(time.Unix(0, avance.Load())) < sinAvanceMax {
					_ = g.latir()
				}
			}
		}
	}()
	ids, err := g.IDs()
	if err != nil {
		return nil, err
	}
	pasos := make([]Paso, len(ids))
	lugar := make(chan struct{}, max(g.Paralelos, 1))
	var wg sync.WaitGroup
	anotarError := func(p *Paso, err error) {
		var er *reloj.Error
		if errors.As(err, &er) {
			p.Codigo, p.Mensaje = er.Codigo, er.Mensaje
		} else if err != nil {
			p.Codigo, p.Mensaje = "interno", err.Error()
		}
	}
	for i, id := range ids {
		avanzar()
		p := &pasos[i]
		p.ID = id
		// Reconcilia, escribe las líneas debidas y frena lo que haya que frenar.
		errCon := g.con(id, func(*cambio) error { return nil })
		errBarrer := g.barrer(id)
		g.avisarAuditoria(id)
		e, err := g.leerEstado(id)
		if err != nil {
			anotarError(p, err)
			continue
		}
		if e.Baja {
			p.Codigo = "baja"
			anotarError(p, errBarrer)
			continue
		}
		if errCon != nil {
			anotarError(p, errCon)
			continue
		}
		m, errM := g.mandato(e)
		if errM == nil {
			p.Atrasado = e.Frenado == "" && !e.relojAtras(g.ahora()) && g.ahora().Before(m.Vence()) && atrasado(e, m, g.ahora())
			if p.Atrasado {
				g.avisar(id, NivelProblema, "atrasado:"+e.UltimoTurno, "está atrasado: no despierta desde "+o(e.UltimoTurno, e.Alta))
			}
			g.resumen(id)
		}
		if errM != nil || !g.toca(e, m) {
			g.avisarPendientes(id)
			p.Codigo = "no_toca"
			if _, err := g.puede(id); err != nil {
				anotarError(p, err)
			}
			continue
		}
		lugar <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { avanzar(); <-lugar; wg.Done() }()
			res, err := g.Turno(ctx, p.ID)
			p.Resultado = res
			anotarError(p, err)
		}()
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

// Auditoria verifica la cadena entera, leyéndola por líneas, y devuelve cuántas tiene y las
// últimas n.
func (g Gestor) Auditoria(id string, n int) (int, []Entrada, error) {
	e, err := g.leerEstado(id)
	if err != nil {
		return 0, nil, err
	}
	total, ultimas, err := Verificar(g.auditoria(id), n, e.AudSeq, e.AudHash)
	if err != nil {
		return total, ultimas, fallo("auditoria", err.Error())
	}
	return total, ultimas, nil
}
