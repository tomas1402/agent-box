package agente

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

const (
	// EventoMax es el tamaño máximo de los datos de un evento.
	EventoMax = 64 * 1024
	// IntentosMax: a la tercera vez que falla el turno de un evento, se aparta.
	IntentosMax = 3
	// clavesMax es la ventana de duplicados: las últimas claves recibidas.
	clavesMax = 5000
)

// Evento es un archivo de eventos/. Datos es el JSON del archivo, o su texto como cadena.
type Evento struct {
	Seq      int             `json:"seq"`
	Clave    string          `json:"clave"`
	Datos    json.RawMessage `json:"datos"`
	Intentos int             `json:"intentos,omitempty"`
}

func (g Gestor) rutaEvento(id string, seq int) string {
	return filepath.Join(g.dir(id), "eventos", fmt.Sprintf("%012d.json", seq))
}

// cola devuelve los eventos pendientes, el más viejo primero.
func (g Gestor) cola(id string) ([]Evento, error) {
	ents, err := os.ReadDir(g.ruta(id, "eventos"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Evento
	for _, d := range ents {
		seq, err := strconv.Atoi(strings.TrimSuffix(d.Name(), ".json"))
		if err != nil || !strings.HasSuffix(d.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(g.rutaEvento(id, seq))
		if err != nil {
			return nil, err
		}
		var e Evento
		if err := json.Unmarshal(b, &e); err != nil {
			return nil, fmt.Errorf("evento %d ilegible: %v", seq, err)
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, nil
}

// Evento encola un evento. descartado: la clave ya había llegado.
func (g Gestor) Evento(id, clave string, datos []byte) (descartado bool, err error) {
	if clave == "" || len(clave) > 200 {
		return false, fallo("uso", "--clave va de 1 a 200 bytes")
	}
	if len(datos) > EventoMax {
		return false, fallo("evento_grande", "el evento pasa los 64 KB")
	}
	err = g.con(id, func(c *cambio) error {
		// Frenado se encola igual: se atiende cuando lo reanuden.
		if n := c.negativa(); n != nil && n.(*reloj.Error).Codigo != "frenado" {
			return n
		}
		cola, err := g.cola(id)
		if err != nil {
			return err
		}
		h := sumar([]byte(clave))
		var claves []string
		if b, err := os.ReadFile(g.ruta(id, "claves.json")); err == nil {
			if err := json.Unmarshal(b, &claves); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		repetido := slices.Contains(claves, h)
		for _, e := range cola {
			repetido = repetido || e.Clave == clave
		}
		base := map[string]any{"clave": limpio(clave), "sha256": sumar(datos), "bytes": len(datos)}
		if repetido {
			descartado = true
			if err := c.anotar("evento_duplicado", base); err != nil {
				return err
			}
			return c.guardar()
		}
		if len(cola) >= c.m.Topes.EventosEnCola {
			if err := c.anotar("cola_llena", base); err != nil {
				return err
			}
			c.tocarTope("eventos")
			if err := c.guardar(); err != nil {
				return err
			}
			return fallo("cola_llena", fmt.Sprintf("la cola ya tiene %d eventos", len(cola)))
		}
		ev := Evento{Seq: c.e.Eventos + 1, Clave: clave, Datos: datos}
		if !json.Valid(datos) {
			ev.Datos, _ = json.Marshal(string(datos))
		}
		if err := c.anotar("evento", base); err != nil {
			return err
		}
		c.e.Eventos = ev.Seq
		if err := c.guardar(); err != nil {
			return err
		}
		if err := os.MkdirAll(g.ruta(id, "eventos"), 0o700); err != nil {
			return err
		}
		if err := guardar(g.rutaEvento(id, ev.Seq), ev); err != nil {
			return err
		}
		claves = append(claves, h)
		if len(claves) > clavesMax {
			claves = claves[len(claves)-clavesMax:]
		}
		return guardar(g.ruta(id, "claves.json"), claves)
	})
	var e *reloj.Error
	if errors.As(err, &e) && e.Codigo == "cola_llena" {
		g.avisarPendientes(id)
	}
	return descartado, err
}

// falloEvento cuenta un intento fallido y, al tercero, aparta el evento.
func (c *cambio) falloEvento(seq int) error {
	if seq == 0 {
		return nil
	}
	cola, err := c.g.cola(c.e.ID)
	if err != nil {
		return err
	}
	for _, ev := range cola {
		if ev.Seq != seq {
			continue
		}
		ev.Intentos++
		ruta := c.g.rutaEvento(c.e.ID, seq)
		if ev.Intentos < IntentosMax {
			return guardar(ruta, ev)
		}
		if err := c.anotar("evento_apartado", map[string]any{"evento": seq, "clave": limpio(ev.Clave), "intentos": ev.Intentos}); err != nil {
			return err
		}
		c.e.Apartados = ultimos(append(c.e.Apartados, seq), 50)
		if err := os.MkdirAll(c.g.ruta(c.e.ID, "apartados"), 0o700); err != nil {
			return err
		}
		if err := guardar(ruta, ev); err != nil {
			return err
		}
		return os.Rename(ruta, filepath.Join(c.g.ruta(c.e.ID, "apartados"), filepath.Base(ruta)))
	}
	return nil
}

func ultimos[T any](s []T, n int) []T {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
