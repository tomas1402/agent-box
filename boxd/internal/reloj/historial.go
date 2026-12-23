package reloj

import (
	"sort"
	"strings"
	"time"
)

// anotarHistorial mira el reporte e2e que dejó un paso de boxd y anota, por AC, si
// alguno de sus tests falló (rojo) o pasó. Solo cuenta un reporte reescrito en este
// paso: uno viejo no dice nada de esta corrida. El historial vive en el estado del
// host; el agente no lo escribe.
func anotarHistorial(w *WI, desde, ahora time.Time) {
	if !w.Reglas.PlanE2E || w.Plan == nil || w.E2E == "" {
		return
	}
	full, err := rutaDentro(w.Worktree, w.E2E)
	if err != nil {
		return
	}
	estado := map[string]string{}
	if artefactoFresco(w.Worktree, w.E2E, desde) {
		estado = estadoPorAC(resultadosDe(full))
	}
	// Los journeys de carga se miran contra su reporte: rojo si no cumple los umbrales.
	if porAC, cod, _ := evaluarCarga(*w, desde); cod == "" {
		for k, pr := range porAC {
			estado[k] = map[bool]string{true: "failed", false: "passed"}[len(pr) > 0]
		}
	}
	if len(estado) == 0 {
		return
	}
	if w.Historial == nil {
		w.Historial = map[string]*HistAC{}
	}
	for _, k := range clavesOrdenadas(estado) {
		h := w.Historial[k]
		if h == nil {
			h = &HistAC{}
			w.Historial[k] = h
		}
		h.Pasos++
		switch estado[k] {
		case "failed":
			if !h.Rojo {
				h.RojoTS = ahora.Format(time.RFC3339)
			}
			h.Rojo = true
		case "passed":
			h.Verde = true
		}
	}
}

// journeysSinRojo son los AC del plan que boxd nunca vio fallar antes de pasar.
func journeysSinRojo(w WI) []string {
	var falta []string
	for _, j := range w.Plan.Journeys {
		if k := ClaveAC(j.Titulo); w.Historial[k] == nil || !w.Historial[k].Rojo {
			falta = append(falta, k)
		}
	}
	sort.Slice(falta, func(i, k int) bool { return numAC(falta[i]) < numAC(falta[k]) })
	return falta
}

// chequearRojo: con la regla planE2E, publicar se niega si algún journey nunca falló
// antes de pasar. Un e2e que nunca falló no prueba nada.
func chequearRojo(w WI) (codigo, detalle string) {
	if !w.Reglas.PlanE2E || w.Plan == nil {
		return "", ""
	}
	if falta := journeysSinRojo(w); len(falta) > 0 {
		return "sin_rojo_inicial", strings.Join(falta, ", ") + ": they never failed in a boxd step before passing; run the e2e before implementing and show the red"
	}
	return "", ""
}

// acsSinVerde son los journeys funcionales y compuestos que no pasaron en el reporte
// final. Los de carga se validan contra su reporte propio.
func acsSinVerde(w WI, reporte string) []string {
	final := estadoPorAC(resultadosDe(reporte))
	var falta []string
	for _, j := range w.Plan.Journeys {
		if k := ClaveAC(j.Titulo); j.Clase != "carga" && final[k] != "passed" {
			falta = append(falta, k)
		}
	}
	return falta
}
