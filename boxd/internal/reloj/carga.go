package reloj

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// StackCfg es el stack local que levanta el gate de e2e compuesto o de carga: docker
// compose (o la arquitectura equivalente) con fixtures o datos generados. boxd no lo
// levanta: lo declara el harness, boxd valida que sea local y lo usa para validar el plan.
// Nunca QA ni un ambiente compartido.
type StackCfg struct {
	// Compose es el archivo de compose, relativo al repo.
	Compose string `json:"compose,omitempty"`
	// Servicios son los nombres que un journey puede nombrar en su stack.
	Servicios []string `json:"servicios,omitempty"`
	// Destinos son las URLs o hosts a los que pegan los gates (todos locales).
	Destinos []string `json:"destinos,omitempty"`
}

var reURLCmd = regexp.MustCompile(`https?://[^\s'"` + "`" + `)]+`)

// validarStack falla si el stack declarado, o un gate de e2e/carga/stack, apunta afuera.
func validarStack(s *StackCfg, gates []Gate) error {
	if s == nil {
		return nil
	}
	if s.Compose != "" {
		if _, err := rutaDentro("/x", s.Compose); err != nil {
			return &Error{Codigo: "stack_invalido", Mensaje: "stack.compose has to be relative to the repo"}
		}
	}
	for _, d := range append(append([]string(nil), s.Servicios...), s.Destinos...) {
		if DestinoNoLocal(d) {
			return &Error{Codigo: "stack_no_local", Mensaje: "the stack is always local; " + recortar(d, 60) + " is not"}
		}
	}
	for _, g := range gates {
		if g.Nombre != "carga" && g.Nombre != "stack" && !strings.HasPrefix(g.Nombre, "e2e") {
			continue
		}
		for _, u := range reURLCmd.FindAllString(g.Cmd, -1) {
			if DestinoNoLocal(u) {
				return &Error{Codigo: "stack_no_local", Mensaje: "gate " + g.Nombre + " hits " + recortar(u, 60) + ", which is not local"}
			}
		}
	}
	return nil
}

// ReporteCarga es el resumen que valida boxd, normalizado. El formato propio es:
//
//	{"p95Ms": 640, "errorPct": 0, "throughput": 410, "tenants": 3, "registros": 100000}
//
// También se acepta el resumen de k6 (--summary-export) con "tenants" y "registros" agregados
// al nivel raíz por quien genera los datos (k6 no los conoce). La forma de k6 está leída de
// la documentación y no se probó contra una corrida real: ante la duda, el formato propio.
type ReporteCarga struct {
	P95Ms      float64 `json:"p95Ms"`
	ErrorPct   float64 `json:"errorPct"`
	Throughput float64 `json:"throughput"`
	Tenants    int     `json:"tenants"`
	Registros  int     `json:"registros"`
}

func LeerReporteCarga(path string) (ReporteCarga, error) {
	b, err := leerArtefacto(path)
	if err != nil {
		return ReporteCarga{}, err
	}
	var raiz map[string]json.RawMessage
	if json.Unmarshal(b, &raiz) != nil {
		return ReporteCarga{}, &Error{Codigo: "carga_no_json", Mensaje: "the load report is not JSON"}
	}
	var r ReporteCarga
	if _, ok := raiz["p95Ms"]; ok {
		if json.Unmarshal(b, &r) != nil {
			return r, &Error{Codigo: "carga_no_json", Mensaje: "the load report has fields with an invalid type"}
		}
		return r, nil
	}
	var k struct {
		Tenants   int                        `json:"tenants"`
		Registros int                        `json:"registros"`
		Metrics   map[string]json.RawMessage `json:"metrics"`
	}
	if json.Unmarshal(b, &k) != nil || k.Metrics == nil {
		return r, &Error{Codigo: "carga_formato", Mensaje: "the report is neither the native summary (p95Ms, errorPct, throughput) nor a k6 summary"}
	}
	r.Tenants, r.Registros = k.Tenants, k.Registros
	dur := metricaK6(k.Metrics["http_req_duration"])
	p95, ok := dur["p(95)"]
	if !ok {
		return r, &Error{Codigo: "carga_formato", Mensaje: "the k6 summary has no http_req_duration p(95)"}
	}
	r.P95Ms = p95
	fall := metricaK6(k.Metrics["http_req_failed"])
	switch {
	case hay(fall, "value"):
		r.ErrorPct = fall["value"] * 100
	case hay(fall, "rate"):
		r.ErrorPct = fall["rate"] * 100
	case hay(fall, "passes") && hay(fall, "fails") && fall["passes"]+fall["fails"] > 0:
		// en http_req_failed, "passes" cuenta las requests que fallaron
		r.ErrorPct = fall["passes"] / (fall["passes"] + fall["fails"]) * 100
	default:
		return r, &Error{Codigo: "carga_formato", Mensaje: "the k6 summary has no http_req_failed"}
	}
	r.Throughput = metricaK6(k.Metrics["http_reqs"])["rate"]
	return r, nil
}

func hay(m map[string]float64, k string) bool { _, ok := m[k]; return ok }

// metricaK6 acepta los valores sueltos o dentro de "values".
func metricaK6(raw json.RawMessage) map[string]float64 {
	out := map[string]float64{}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return out
	}
	vuelca := func(m map[string]json.RawMessage) {
		for k, v := range m {
			var f float64
			if json.Unmarshal(v, &f) == nil {
				out[k] = f
			}
		}
	}
	vuelca(m)
	if v, ok := m["values"]; ok {
		var in map[string]json.RawMessage
		if json.Unmarshal(v, &in) == nil {
			vuelca(in)
		}
	}
	return out
}

// ProblemasDeCarga compara el reporte con los umbrales y el volumen que declara el plan.
func ProblemasDeCarga(r ReporteCarga, u Umbrales, tenants, registros int) []string {
	var pr []string
	if r.P95Ms >= u.P95Ms {
		pr = append(pr, fmt.Sprintf("p95 %.0f ms is not below %.0f ms", r.P95Ms, u.P95Ms))
	}
	if r.ErrorPct > u.ErrorPct {
		pr = append(pr, fmt.Sprintf("errors %.2f%% above %.2f%%", r.ErrorPct, u.ErrorPct))
	}
	if u.ThroughputMin > 0 && r.Throughput < u.ThroughputMin {
		pr = append(pr, fmt.Sprintf("throughput %.0f/s below %.0f/s", r.Throughput, u.ThroughputMin))
	}
	if r.Tenants < tenants {
		pr = append(pr, fmt.Sprintf("ran with %d tenants and the plan asks for %d", r.Tenants, tenants))
	}
	if r.Registros < registros {
		pr = append(pr, fmt.Sprintf("ran with %d records and the plan asks for %d", r.Registros, registros))
	}
	return pr
}

func journeysDeCarga(w WI) []Journey {
	var out []Journey
	if w.Plan != nil {
		for _, j := range w.Plan.Journeys {
			if j.Clase == "carga" && j.Umbrales != nil {
				out = append(out, j)
			}
		}
	}
	return out
}

// evaluarCarga lee el reporte (fresco desde `desde`) y lo compara con cada journey de
// carga. Devuelve, por AC, los problemas; un código si no se pudo evaluar.
func evaluarCarga(w WI, desde time.Time) (porAC map[string][]string, codigo, detalle string) {
	js := journeysDeCarga(w)
	if len(js) == 0 {
		return nil, "", ""
	}
	if w.CargaReporte == "" {
		return nil, "carga_sin_gate", "the plan has load journeys and the harness does not declare carga.reporte"
	}
	full, err := rutaDentro(w.Worktree, w.CargaReporte)
	if err != nil {
		return nil, "carga_sin_reporte", "carga.reporte is outside the worktree"
	}
	if _, err := statArtefacto(full); err != nil {
		return nil, "carga_sin_reporte", "the load gate did not leave " + filepath.ToSlash(w.CargaReporte)
	}
	if !artefactoFresco(w.Worktree, w.CargaReporte, desde) {
		return nil, "carga_vieja", "the load report was not rewritten in this run"
	}
	rep, err := LeerReporteCarga(full)
	if err != nil {
		return nil, "carga_formato", mensajeDe(err)
	}
	porAC = map[string][]string{}
	for _, j := range js {
		porAC[ClaveAC(j.Titulo)] = ProblemasDeCarga(rep, *j.Umbrales, j.Datos.Tenants, j.Datos.Volumen)
	}
	return porAC, "", ""
}

// chequearCarga es lo que publicar exige de los journeys de carga.
func chequearCarga(w WI, desde time.Time) (codigo, detalle string) {
	if !w.Reglas.PlanE2E {
		return "", ""
	}
	porAC, cod, det := evaluarCarga(w, desde)
	if cod != "" {
		return cod, det
	}
	var malos []string
	for _, j := range journeysDeCarga(w) {
		k := ClaveAC(j.Titulo)
		if len(porAC[k]) > 0 {
			malos = append(malos, k+": "+strings.Join(porAC[k], ", "))
		}
	}
	if len(malos) > 0 {
		return "carga_umbral", strings.Join(malos, "; ")
	}
	return "", ""
}
