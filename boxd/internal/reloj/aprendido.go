package reloj

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Picos guarda lo que boxd aprendió de la memoria de cada gate, por repo y no por WI: un WI
// nuevo del mismo repo ya arranca pidiendo lo que de verdad usa.
// Vive en <estado-dir>/aprendido/picos.json (subdirectorio: Store.Lista no lo lee).
type Picos struct {
	Dir string
}

// Aprendido es la entrada de un gate en picos.json. Son datos separados: el pico es una
// medida, los techos son lo que boxd le dio a la caja.
type Aprendido struct {
	// PicoMB: el mayor pico medido en una corrida verde, de todas. No baja solo.
	PicoMB int `json:"picoMb,omitempty"`
	// UltimoMB: el pico de la última corrida verde.
	UltimoMB int `json:"ultimoMb,omitempty"`
	// TechoMB: el techo de la caja con el que el gate pasó la última vez.
	TechoMB int `json:"techoMb,omitempty"`
	// OOMMB: el mayor techo con el que el gate murió por falta de memoria.
	OOMMB int `json:"oomMb,omitempty"`
}

// UnmarshalJSON acepta también el formato viejo, donde la entrada era solo el pico (un número).
func (a *Aprendido) UnmarshalJSON(b []byte) error {
	var n int
	if json.Unmarshal(b, &n) == nil {
		*a = Aprendido{PicoMB: n, UltimoMB: n}
		return nil
	}
	type plano Aprendido
	var p plano
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*a = Aprendido(p)
	return nil
}

func (p Picos) ruta() string { return filepath.Join(p.Dir, "picos.json") }

// projectKey tells apart the projects whose harness names no repo, by title prefix and hard gates.
// Gates a single box adds (repro, journeys) are left out. With no hard gate there is nothing to
// recognize the project by, and the box learns alone.
func projectKey(w WI) string {
	h, n := sha256.New(), 0
	fmt.Fprintf(h, "%q\n", w.PRTitlePrefix)
	for _, g := range w.Gates {
		if g.Hard && !strings.HasPrefix(g.Nombre, "viaje:") {
			fmt.Fprintf(h, "%q %q\n", g.Nombre, g.Cmd)
			n++
		}
	}
	if n == 0 {
		return "-" + w.ID
	}
	return fmt.Sprintf("-%x", h.Sum(nil)[:4])
}

func claveGate(w WI, gate string) string {
	repo := w.Tracker.Repo
	if repo == "" {
		repo = w.Tracker.Remote
	}
	if repo == "" {
		repo = w.Remoto
	}
	if repo == "" {
		repo = projectKey(w)
	}
	return repo + "|" + gate
}

// leerTodo lee el archivo entrada por entrada: una entrada ilegible se saltea sola y no
// hace perder el resto.
func (p Picos) leerTodo() map[string]Aprendido {
	m := map[string]Aprendido{}
	if p.Dir == "" {
		return m
	}
	b, err := os.ReadFile(p.ruta())
	if err != nil {
		return m
	}
	var crudo map[string]json.RawMessage
	if json.Unmarshal(b, &crudo) != nil {
		return m
	}
	for k, v := range crudo {
		var a Aprendido
		if json.Unmarshal(v, &a) == nil {
			m[k] = a
		}
	}
	return m
}

// Leer devuelve el mayor pico aprendido en MB, o 0.
func (p Picos) Leer(w WI, gate string) int {
	return p.Entrada(w, gate).PicoMB
}

// Entrada devuelve todo lo aprendido de un gate.
func (p Picos) Entrada(w WI, gate string) Aprendido {
	return p.leerTodo()[claveGate(w, gate)]
}

func (p Picos) cambiar(w WI, gate string, f func(*Aprendido)) error {
	if p.Dir == "" {
		return nil
	}
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return err
	}
	l, err := os.OpenFile(filepath.Join(p.Dir, "picos.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(l.Fd()), syscall.LOCK_UN)
	m := p.leerTodo()
	a := m[claveGate(w, gate)]
	f(&a)
	m[claveGate(w, gate)] = a
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(p.ruta()+".tmp", append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(p.ruta()+".tmp", p.ruta())
}

// Anotar guarda el pico de una corrida verde, sin techo (no se sabe con cuál corrió).
func (p Picos) Anotar(w WI, gate string, mb int) error {
	return p.AnotarVerde(w, gate, mb, 0)
}

// AnotarVerde guarda una corrida verde: su pico (el máximo histórico solo sube) y el techo
// de la caja con el que pasó.
func (p Picos) AnotarVerde(w WI, gate string, picoMB, techoMB int) error {
	if picoMB <= 0 && techoMB <= 0 {
		return nil
	}
	return p.cambiar(w, gate, func(a *Aprendido) {
		if picoMB > 0 {
			a.UltimoMB = picoMB
			a.PicoMB = maxInt(a.PicoMB, picoMB)
		}
		if techoMB > 0 {
			a.TechoMB = techoMB
		}
	})
}

// AnotarOOM guarda el techo con el que el gate murió por memoria. Es lo que corrige un pico
// aprendido bajo: una corrida que muere no llega a medir lo que necesitaba.
func (p Picos) AnotarOOM(w WI, gate string, techoMB int) error {
	if techoMB <= 0 {
		return nil
	}
	return p.cambiar(w, gate, func(a *Aprendido) { a.OOMMB = maxInt(a.OOMMB, techoMB) })
}

// redondeo256 sube al múltiplo de 256 MB siguiente.
func redondeo256(mb int) int {
	return (mb + 255) / 256 * 256
}

// pedidoAprendido es lo que boxd pide por lo que aprendió, o 0 si no aprendió nada:
//
//   - el mayor pico más un 30 %, sin pasar del techo con el que el gate ya pasó (si pasó con
//     eso, no hace falta más: un pico inflado por la cache de archivos no hace crecer el
//     pedido corrida a corrida);
//   - si alguna vez murió por memoria: el techo con el que después pasó, o, si todavía no
//     pasó con más que eso, el doble del techo con el que murió.
func pedidoAprendido(a Aprendido) int {
	n := 0
	if a.PicoMB > 0 {
		n = redondeo256(a.PicoMB * 13 / 10)
		if a.TechoMB > 0 && n > a.TechoMB {
			n = a.TechoMB
		}
	}
	if a.OOMMB > 0 {
		if a.TechoMB > a.OOMMB {
			n = maxInt(n, a.TechoMB)
		} else {
			n = maxInt(n, redondeo256(a.OOMMB*2))
		}
	}
	return n
}

// Necesidad es la memoria que boxd le pide al nodo para un gate: el mayor entre lo que
// declara el harness (memMb) y lo aprendido (pedidoAprendido). Sin ninguno de los dos,
// el burst del nodo. Nunca menos que el techo de edición (la caja ya tiene eso).
func Necesidad(w WI, gate string, burstMB, pisoMB int, p Picos) int {
	harness := 0
	for _, g := range w.Gates {
		if g.Nombre == gate {
			harness = g.MemMB
		}
	}
	n := maxInt(harness, pedidoAprendido(p.Entrada(w, gate)))
	if n == 0 {
		n = burstMB
	}
	return maxInt(n, pisoMB)
}
