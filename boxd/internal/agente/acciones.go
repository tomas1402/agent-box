package agente

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sort"
	"time"
)

// Estados de una acción. En esta versión nada sale a otro sistema.
const (
	Simulada  = "simulada"
	EsperaOK  = "espera_ok"
	Rechazada = "rechazada"
)

const (
	// propuestasMax: cuántas acciones de un turno se miran; el resto se descarta junto.
	propuestasMax = 100
	// ultimasMax: cuántas acciones pasadas recibe el agente.
	ultimasMax = 20
)

// Propuesta es lo que contesta el turno. No es de confianza.
type Propuesta struct {
	Tipo   string            `json:"tipo"`
	Campos map[string]string `json:"campos"`
}

// Accion es una propuesta ya juzgada.
type Accion struct {
	Clave  string            `json:"clave,omitempty"`
	Tipo   string            `json:"tipo"`
	Campos map[string]string `json:"campos,omitempty"`
	Estado string            `json:"estado"`
	Codigo string            `json:"codigo,omitempty"`
	// Hash cubre el contenido completo: es lo que una persona aprueba.
	Hash  string `json:"hash,omitempty"`
	Turno int    `json:"turno"`
	TS    string `json:"ts"`
	Quien string `json:"quien,omitempty"`
}

// acciones son las aceptadas y las que rechazó una persona, por clave. Las rechazadas por
// un tope o por el mandato no se guardan: pueden volver a proponerse.
func (g Gestor) acciones(id string) (map[string]Accion, error) {
	out := map[string]Accion{}
	b, err := os.ReadFile(g.ruta(id, "acciones.json"))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(b, &out)
}

// claveDe es el sha256 del tipo y los valores de identidad en JSON canónico (las claves de un
// mapa salen ordenadas). No la elige el agente.
func claveDe(t TipoAccion, campos map[string]string) string {
	id := map[string]string{}
	for _, c := range t.Identidad {
		id[c] = campos[c]
	}
	b, _ := json.Marshal([]any{t.Tipo, id})
	return sumar(b)
}

func hashDe(agente, clave, tipo string, campos map[string]string) string {
	b, _ := json.Marshal([]any{agente, clave, tipo, campos})
	return sumar(b)
}

func limpios(campos map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range campos {
		out[limpio(k)] = limpio(v)
	}
	return out
}

// delMandato dice por qué una propuesta no entra en el mandato, o "".
func delMandato(m Mandato, p Propuesta) (TipoAccion, string) {
	t, ok := m.tipo(p.Tipo)
	if !ok {
		return t, "tipo_no_declarado"
	}
	nombres := make([]string, 0, len(p.Campos))
	for k := range p.Campos {
		nombres = append(nombres, k)
	}
	sort.Strings(nombres)
	for _, k := range nombres {
		if !slices.Contains(t.Campos, k) {
			return t, "campo_no_declarado"
		}
		// Lo que se hashea y se aprueba no se recorta: si es muy grande, no entra.
		if len(p.Campos[k]) > textoMax {
			return t, "campo_grande"
		}
	}
	for _, c := range t.Campos {
		if _, ok := p.Campos[c]; !ok {
			return t, "campo_faltante"
		}
	}
	return t, ""
}

func (c *cambio) tocarTope(cual string) {
	if !slices.Contains(c.e.TopesHoy, cual) {
		c.e.TopesHoy = append(c.e.TopesHoy, cual)
	}
}

// juzgar pasa las propuestas de un turno por el mandato y los topes. Cada decisión se audita
// antes de guardarse.
func (c *cambio) juzgar(turno int, props []Propuesta) ([]Accion, error) {
	guardadas, err := c.g.acciones(c.e.ID)
	if err != nil {
		return nil, err
	}
	sobran := 0
	if len(props) > propuestasMax {
		sobran, props = len(props)-propuestasMax, props[:propuestasMax]
	}
	out := []Accion{}
	enTurno := 0
	for _, p := range props {
		a := Accion{Tipo: limpio(p.Tipo), Campos: limpios(p.Campos), Turno: turno, TS: c.ahora.UTC().Format(time.RFC3339)}
		t, codigo := delMandato(c.m, p)
		repetida := false
		if codigo == "" {
			a.Clave = claveDe(t, p.Campos)
			a.Hash = hashDe(c.e.ID, a.Clave, a.Tipo, a.Campos)
			_, repetida = guardadas[a.Clave]
		}
		switch {
		case codigo != "":
		case repetida:
			codigo = "repetida"
		case enTurno >= c.m.Topes.AccionesPorTurno:
			codigo = "tope_turno"
		case c.e.Hoy.Aceptadas >= c.m.Topes.AccionesPorDia:
			codigo = "tope_dia"
			c.tocarTope("acciones")
		case c.e.Hoy.PorTipo[t.Tipo] >= t.PorDia:
			codigo = "tope_tipo"
			c.tocarTope("acciones:" + t.Tipo)
		}
		switch {
		case codigo != "":
			a.Estado, a.Codigo = Rechazada, codigo
		case t.Modo == ModoAprobar:
			a.Estado = EsperaOK
		default:
			a.Estado = Simulada
		}
		if err := c.anotar("accion", map[string]any{"turno": turno, "tipo": a.Tipo, "campos": a.Campos, "clave": a.Clave, "hash": a.Hash, "estado": a.Estado, "codigo": a.Codigo}); err != nil {
			return out, err
		}
		if a.Estado == Rechazada {
			c.e.Hoy.Rechazadas++
		} else {
			enTurno++
			c.e.Hoy.Aceptadas++
			if c.e.Hoy.PorTipo == nil {
				c.e.Hoy.PorTipo = map[string]int{}
			}
			c.e.Hoy.PorTipo[t.Tipo]++
			guardadas[a.Clave] = a
			if err := guardar(c.g.ruta(c.e.ID, "acciones.json"), guardadas); err != nil {
				return out, err
			}
		}
		c.e.Ultimas = ultimos(append(c.e.Ultimas, a), ultimasMax)
		if err := c.guardar(); err != nil {
			return out, err
		}
		out = append(out, a)
	}
	if sobran > 0 {
		if err := c.anotar("acciones_descartadas", map[string]any{"turno": turno, "cantidad": sobran}); err != nil {
			return out, err
		}
	}
	return out, nil
}

// Resolver aprueba o rechaza una acción que espera OK. hash es el del contenido que la
// persona vio.
func (g Gestor) Resolver(id, clave, hash, quien string, aprobar bool) (Accion, error) {
	var a Accion
	if quien == "" || clave == "" || hash == "" {
		return a, fallo("uso", "faltan --accion, --hash y --quien")
	}
	err := g.con(id, func(c *cambio) error {
		if n := c.negativa(); n != nil && (aprobar || c.e.Baja) {
			return n
		}
		todas, err := g.acciones(id)
		if err != nil {
			return err
		}
		var ok bool
		if a, ok = todas[clave]; !ok {
			return fallo("accion_no_existe", "no hay una acción con esa clave")
		}
		if a.Estado != EsperaOK {
			return fallo("accion_no_espera", "la acción está "+a.Estado)
		}
		// El hash se recalcula: un acciones.json editado no hereda la aprobación.
		if hash != a.Hash || hash != hashDe(id, a.Clave, a.Tipo, a.Campos) {
			return fallo("hash_distinto", "el hash no es el del contenido de la acción: mirala de nuevo con agente estado")
		}
		a.Quien = limpio(quien)
		if aprobar {
			a.Estado = Simulada
		} else {
			a.Estado, a.Codigo = Rechazada, "persona"
		}
		if err := c.anotar("decision", map[string]any{"clave": clave, "hash": hash, "quien": a.Quien, "estado": a.Estado}); err != nil {
			return err
		}
		todas[clave] = a
		for i := range c.e.Ultimas {
			if c.e.Ultimas[i].Clave == clave && c.e.Ultimas[i].Estado == EsperaOK {
				c.e.Ultimas[i] = a
			}
		}
		if err := guardar(g.ruta(id, "acciones.json"), todas); err != nil {
			return err
		}
		return c.guardar()
	})
	return a, err
}

// ordenar deja las acciones por turno y clave.
func ordenar(a []Accion) {
	sort.Slice(a, func(i, j int) bool {
		if a[i].Turno != a[j].Turno {
			return a[i].Turno < a[j].Turno
		}
		return a[i].Clave < a[j].Clave
	})
}
