package reloj

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
)

// Picos guarda el pico de memoria de la última corrida verde de cada gate, por repo y no
// por WI: un WI nuevo del mismo repo ya arranca pidiendo lo que de verdad usa.
// Vive en <estado-dir>/aprendido/picos.json (subdirectorio: Store.Lista no lo lee).
type Picos struct {
	Dir string
}

func (p Picos) ruta() string { return filepath.Join(p.Dir, "picos.json") }

func claveGate(w WI, gate string) string {
	repo := w.Tracker.Repo
	if repo == "" {
		repo = "-"
	}
	return repo + "|" + gate
}

func (p Picos) leerTodo() map[string]int {
	m := map[string]int{}
	if p.Dir == "" {
		return m
	}
	b, err := os.ReadFile(p.ruta())
	if err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// Leer devuelve el pico aprendido en MB, o 0.
func (p Picos) Leer(w WI, gate string) int {
	return p.leerTodo()[claveGate(w, gate)]
}

// Anotar guarda el pico de una corrida verde.
func (p Picos) Anotar(w WI, gate string, mb int) error {
	if p.Dir == "" || mb <= 0 {
		return nil
	}
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(p.Dir, "picos.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	m := p.leerTodo()
	m[claveGate(w, gate)] = mb
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(p.ruta()+".tmp", append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(p.ruta()+".tmp", p.ruta())
}

// redondeo256 sube al múltiplo de 256 MB siguiente.
func redondeo256(mb int) int {
	return (mb + 255) / 256 * 256
}

// Necesidad es la memoria que boxd le pide al nodo para un gate: el mayor entre lo que
// declara el harness (memMb) y el pico aprendido más un 30 %. Sin ninguno de los dos,
// el burst del nodo. Nunca menos que el techo de edición (la caja ya tiene eso).
func Necesidad(w WI, gate string, burstMB, pisoMB int, p Picos) int {
	harness := 0
	for _, g := range w.Gates {
		if g.Nombre == gate {
			harness = g.MemMB
		}
	}
	aprendido := 0
	if pico := p.Leer(w, gate); pico > 0 {
		aprendido = redondeo256(pico * 13 / 10)
	}
	n := maxInt(harness, aprendido)
	if n == 0 {
		n = burstMB
	}
	return maxInt(n, pisoMB)
}
