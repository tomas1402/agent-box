package reloj

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// CambioHarness es una diferencia entre el harness del archivo y el pin de la caja.
type CambioHarness struct {
	Gate    string `json:"gate"`
	Campo   string `json:"campo"`
	Antes   string `json:"antes"`
	Despues string `json:"despues"`
}

// ResultadoHarness es lo que `boxd harness` muestra: qué cambiaría (o cambió) y qué
// diferencias vio pero no toca.
type ResultadoHarness struct {
	WI       string          `json:"wi"`
	Hash     string          `json:"hash"`
	Cambios  []CambioHarness `json:"cambios"`
	NoTocado []string        `json:"noTocado"`
	Aplicado bool            `json:"aplicado"`
}

// dentroDe dice si ruta cae adentro de raiz, resolviendo symlinks de las dos.
func dentroDe(raiz, ruta string) bool {
	real := func(p string) string {
		if a, err := filepath.Abs(p); err == nil {
			p = a
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		return filepath.Clean(p)
	}
	r, p := real(raiz), real(ruta)
	return p == r || strings.HasPrefix(p, r+string(filepath.Separator))
}

// AplicarHarness lleva a una caja viva un cambio del harness sin baja y alta: solo el cmd y
// el memMb de los gates que la caja ya tiene (por nombre). Lo demás (gates nuevos o
// quitados, hard, timeoutSec, setup, reglas, destino del PR) se informa y no se toca: eso
// sigue pidiendo un alta. Sin aplicar muestra la diferencia.
//
// El archivo no puede estar adentro del worktree: ahí escribe el agente, y el pin existe
// justamente para que el agente no elija sus gates.
func AplicarHarness(st Store, id, configPath string, aplicar bool, ahora time.Time) (ResultadoHarness, error) {
	res := ResultadoHarness{WI: id, Cambios: []CambioHarness{}, NoTocado: []string{}}
	if aplicar {
		soltar, ocupado, err := st.Trabar(id, false)
		if err != nil {
			return res, err
		}
		if ocupado {
			return res, &Error{Codigo: "en_curso", Mensaje: "a gate is running on this WI: try again when it finishes"}
		}
		defer soltar()
	}
	w, err := st.Load(id)
	if err != nil {
		return res, err
	}
	if Terminado(w.Fase) || w.Quemada {
		return res, &Error{Codigo: "ya_listo", Mensaje: "the WI already published or was closed: there is no box to apply the harness to"}
	}
	if w.Worktree != "" && dentroDe(w.Worktree, configPath) {
		return res, &Error{Codigo: "harness_en_worktree", Mensaje: "the harness has to be outside the box worktree (the agent writes there)"}
	}
	crudo, err := leerArchivo(configPath)
	if err != nil {
		return res, &Error{Codigo: "config", Mensaje: "could not read " + configPath}
	}
	suma := sha256.Sum256(crudo)
	res.Hash = hex.EncodeToString(suma[:])[:12]
	// El hash y los gates salen de la misma lectura: lo que se anota es lo que se aplicó.
	pin, err := LeerConfigBytes(crudo)
	if err != nil {
		return res, err
	}
	nuevos := map[string]Gate{}
	for _, g := range pin.Gates {
		nuevos[g.Nombre] = g
	}
	var detalle []string
	for i := range w.Gates {
		g := &w.Gates[i]
		n, ok := nuevos[g.Nombre]
		if !ok {
			res.NoTocado = append(res.NoTocado, "gate "+g.Nombre+": not in the new harness; the box keeps it")
			continue
		}
		delete(nuevos, g.Nombre)
		if n.Cmd != g.Cmd {
			res.Cambios = append(res.Cambios, CambioHarness{Gate: g.Nombre, Campo: "cmd", Antes: Redactar(g.Cmd), Despues: Redactar(n.Cmd)})
			detalle = append(detalle, g.Nombre+".cmd")
			g.Cmd = n.Cmd
			// El rojo de la base era de otro comando: con el nuevo ya no excusa nada.
			if _, hay := w.Baseline[g.Nombre]; hay {
				delete(w.Baseline, g.Nombre)
				detalle = append(detalle, g.Nombre+": removed from the baseline")
				res.NoTocado = append(res.NoTocado, "gate "+g.Nombre+": its baseline red was from the previous command and was removed; a red from the new command stops it")
			}
		}
		if n.MemMB != g.MemMB {
			res.Cambios = append(res.Cambios, CambioHarness{Gate: g.Nombre, Campo: "memMb", Antes: fmt.Sprint(g.MemMB), Despues: fmt.Sprint(n.MemMB)})
			detalle = append(detalle, fmt.Sprintf("%s.memMb %d->%d", g.Nombre, g.MemMB, n.MemMB))
			g.MemMB = n.MemMB
		}
		if n.Hard != g.Hard {
			res.NoTocado = append(res.NoTocado, "gate "+g.Nombre+": hard changed; this verb only applies cmd and memMb")
		}
		if n.TimeoutSec != g.TimeoutSec {
			res.NoTocado = append(res.NoTocado, "gate "+g.Nombre+": timeoutSec changed; this verb only applies cmd and memMb")
		}
	}
	for _, g := range pin.Gates {
		if _, sigue := nuevos[g.Nombre]; sigue {
			res.NoTocado = append(res.NoTocado, "gate "+g.Nombre+": it is new in the harness; it is not added to a live box")
		}
	}
	if !aplicar || len(res.Cambios) == 0 {
		return res, nil
	}
	w.evento(ahora, "harness", res.Hash, strings.Join(detalle, "; "))
	w.Actualizado = ahora.Format(time.RFC3339)
	if err := st.Save(w); err != nil {
		return res, err
	}
	res.Aplicado = true
	return res, nil
}

// DiasQuieta dice hace cuántos días enteros una caja no tiene actividad real (ni archivos
// tocados, ni corridas, ni eventos). 0 si no se sabe, o si el WI ya terminó o se quemó: esas
// cajas tienen su propio camino (cerrar, quemar). Solo informa: nada se borra por esto.
func DiasQuieta(w WI, ahora time.Time) int {
	if Terminado(w.Fase) || w.Quemada {
		return 0
	}
	t := UltimaActividad(w)
	if t.IsZero() {
		t, _ = time.Parse(time.RFC3339, w.Actualizado)
	}
	if t.IsZero() || !ahora.After(t) {
		return 0
	}
	return int(ahora.Sub(t).Hours() / 24)
}
