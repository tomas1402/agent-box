package agente

import (
	"bytes"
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

// Evento es un archivo de eventos/. Datos es el JSON del archivo, compacto, o su texto como
// cadena.
type Evento struct {
	Seq      int             `json:"seq"`
	Clave    string          `json:"clave"`
	Datos    json.RawMessage `json:"datos"`
	Intentos int             `json:"intentos,omitempty"`
}

// sufijoNuevo marca un evento escrito que todavía no está en la cola.
const sufijoNuevo = ".nuevo"

// profundidadMax es cuánto se pueden anidar los datos de un evento.
const profundidadMax = 32

func (g Gestor) rutaEvento(id string, seq int) string {
	return filepath.Join(g.dir(id), "eventos", fmt.Sprintf("%012d.json", seq))
}

// pendientes son los números de los eventos en cola, el más viejo primero. No los lee.
func (g Gestor) pendientes(id string) ([]int, error) {
	ents, err := os.ReadDir(g.ruta(id, "eventos"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []int
	for _, d := range ents {
		if n, ok := strings.CutSuffix(d.Name(), ".json"); ok {
			if seq, err := strconv.Atoi(n); err == nil {
				out = append(out, seq)
			}
		}
	}
	sort.Ints(out)
	return out, nil
}

func (g Gestor) leerEvento(id string, seq int) (Evento, error) {
	var e Evento
	b, err := os.ReadFile(g.rutaEvento(id, seq))
	if err != nil {
		return e, err
	}
	if err := json.Unmarshal(b, &e); err != nil {
		return e, fmt.Errorf("evento %d ilegible: %v", seq, err)
	}
	return e, nil
}

// compacto es JSON sin indentar y sin escapar <, > ni &: lo escrito no crece respecto de lo
// que entró.
func compacto(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), err
}

// profundo dice si el JSON anida más que profundidadMax.
func profundo(b []byte) bool {
	nivel, cadena := 0, false
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case cadena && c == '\\':
			i++
		case c == '"':
			cadena = !cadena
		case cadena:
		case c == '{' || c == '[':
			if nivel++; nivel > profundidadMax {
				return true
			}
		case c == '}' || c == ']':
			nivel--
		}
	}
	return false
}

// datosDe prepara los datos que se guardan.
func datosDe(b []byte) (json.RawMessage, error) {
	t := bytes.TrimSpace(b)
	if len(t) > 0 && (t[0] == '{' || t[0] == '[') && profundo(t) {
		return nil, fallo("evento_profundo", fmt.Sprintf("los datos anidan más de %d niveles", profundidadMax))
	}
	var out []byte
	if json.Valid(t) {
		var c bytes.Buffer
		if err := json.Compact(&c, t); err != nil {
			return nil, err
		}
		out = c.Bytes()
	} else {
		var err error
		if out, err = compacto(string(b)); err != nil {
			return nil, err
		}
	}
	if len(out) > EventoMax {
		return nil, fallo("evento_grande", "guardado, el evento pasa los 64 KB")
	}
	return out, nil
}

func (g Gestor) escribirEvento(ruta string, e Evento) error {
	b, err := compacto(e)
	if err != nil {
		return err
	}
	return escribirSeguro(ruta, b)
}

func (g Gestor) claves(id string) ([]string, error) {
	var claves []string
	b, err := os.ReadFile(g.ruta(id, "claves.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return claves, json.Unmarshal(b, &claves)
}

// encolado recuerda la clave y pasa el archivo preparado a la cola. Se puede repetir.
func (g Gestor) encolado(id string, ev Evento) error {
	claves, err := g.claves(id)
	if err != nil {
		return err
	}
	if h := sumar([]byte(ev.Clave)); !slices.Contains(claves, h) {
		if err := guardar(g.ruta(id, "claves.json"), ultimos(append(claves, h), clavesMax)); err != nil {
			return err
		}
	}
	ruta := g.rutaEvento(id, ev.Seq)
	return os.Rename(ruta+sufijoNuevo, ruta)
}

// Evento encola un evento. descartado: la clave ya había llegado.
func (g Gestor) Evento(id, clave string, datos []byte) (descartado bool, err error) {
	if clave == "" || len(clave) > 200 {
		return false, fallo("uso", "--clave va de 1 a 200 bytes")
	}
	if len(datos) > EventoMax {
		return false, fallo("evento_grande", "el evento pasa los 64 KB")
	}
	guardados, err := datosDe(datos)
	if err != nil {
		return false, err
	}
	err = g.con(id, func(c *cambio) error {
		// Frenado o con el reloj atrás se encola igual: se atiende después.
		if n := c.negativa(); n != nil {
			if cod := n.(*reloj.Error).Codigo; cod != "frenado" && cod != "reloj_atras" {
				return n
			}
		}
		cola, err := g.pendientes(id)
		if err != nil {
			return err
		}
		claves, err := g.claves(id)
		if err != nil {
			return err
		}
		base := map[string]any{"clave": limpio(clave), "sha256": sumar(datos), "bytes": len(datos)}
		if slices.Contains(claves, sumar([]byte(clave))) {
			descartado = true
			c.e.Hoy.Duplicados++
			if c.e.Hoy.Duplicados <= auditadasPorDia {
				if err := c.anotar("evento_duplicado", base); err != nil {
					return err
				}
			}
			return c.guardar()
		}
		if len(cola) >= c.m.Topes.EventosEnCola {
			c.e.Hoy.ColaLlena++
			if c.e.Hoy.ColaLlena <= auditadasPorDia {
				if err := c.anotar("cola_llena", base); err != nil {
					return err
				}
			}
			c.tocarTope("eventos")
			if err := c.guardar(); err != nil {
				return err
			}
			return fallo("cola_llena", fmt.Sprintf("la cola ya tiene %d eventos", len(cola)))
		}
		// Primero el archivo aparte, después la auditoría y el estado, y recién entonces a la
		// cola: una caída en el medio se completa (o se descarta) en la pasada siguiente.
		ev := Evento{Seq: c.e.Eventos + 1, Clave: clave, Datos: guardados}
		if err := os.MkdirAll(g.ruta(id, "eventos"), 0o700); err != nil {
			return err
		}
		nuevo := g.rutaEvento(id, ev.Seq) + sufijoNuevo
		if err := g.escribirEvento(nuevo, ev); err != nil {
			return err
		}
		base["seq"] = ev.Seq
		if err := c.anotar("evento", base); err != nil {
			os.Remove(nuevo)
			return err
		}
		c.e.Eventos = ev.Seq
		if err := c.guardar(); err != nil {
			return err
		}
		return g.encolado(id, ev)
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
	ev, err := c.g.leerEvento(c.e.ID, seq)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	ev.Intentos++
	ruta := c.g.rutaEvento(c.e.ID, seq)
	if ev.Intentos < IntentosMax {
		return c.g.escribirEvento(ruta, ev)
	}
	if err := c.anotar("evento_apartado", map[string]any{"evento": seq, "clave": limpio(ev.Clave), "intentos": ev.Intentos}); err != nil {
		return err
	}
	c.e.Apartados = ultimos(append(c.e.Apartados, seq), 50)
	if err := os.MkdirAll(c.g.ruta(c.e.ID, "apartados"), 0o700); err != nil {
		return err
	}
	if err := c.g.escribirEvento(ruta, ev); err != nil {
		return err
	}
	return os.Rename(ruta, filepath.Join(c.g.ruta(c.e.ID, "apartados"), filepath.Base(ruta)))
}

func ultimos[T any](s []T, n int) []T {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
