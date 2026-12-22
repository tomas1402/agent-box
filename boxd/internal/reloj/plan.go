package reloj

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"regexp"
	"strings"
	"time"
)

// RutaPlan es donde la caja escribe el plan, relativa al worktree.
const RutaPlan = ".caja/e2e-plan.json"

var clasesJourney = map[string]bool{"funcional": true, "compuesta": true, "carga": true}

var reTituloAC = regexp.MustCompile(`^\s*(?i:ac)\s*\d+\s*:\s*\S`)

// EffortProp es el Effort corregido que propone el plan. boxd no lo escribe en el
// tracker: lo decide una persona en el planning.
type EffortProp struct {
	Actual    float64 `json:"actual,omitempty"`
	Propuesto float64 `json:"propuesto"`
	Motivo    string  `json:"motivo,omitempty"`
}

// CargaOverride pisa los defaults de carga. Puntero: nil es "no dice nada", y un 0% de
// errores es un valor válido.
type CargaOverride struct {
	P95Ms     *float64 `json:"p95Ms,omitempty"`
	ErrorPct  *float64 `json:"errorPct,omitempty"`
	Tenants   *int     `json:"tenants,omitempty"`
	Registros *int     `json:"registros,omitempty"`
}

// CargaEfectiva es lo que rige para las pruebas de carga de un WI.
type CargaEfectiva struct {
	Umbrales  Umbrales
	Tenants   int
	Registros int
}

// Default de boxd cuando ni la US ni el harness dicen nada: p95 < 1 s, 0% de errores,
// 3 tenants x 100.000 registros.
var cargaPorDefecto = CargaEfectiva{Umbrales: Umbrales{P95Ms: 1000, ErrorPct: 0}, Tenants: 3, Registros: 100000}

// efectiva aplica, de menor a mayor prioridad: default de boxd, harness del repo, US.
func (w WI) cargaEfectiva() CargaEfectiva {
	e := cargaPorDefecto
	for _, o := range []*CargaOverride{w.CargaRepo, w.CargaUS} {
		if o == nil {
			continue
		}
		if o.P95Ms != nil {
			e.Umbrales.P95Ms = *o.P95Ms
		}
		if o.ErrorPct != nil {
			e.Umbrales.ErrorPct = *o.ErrorPct
		}
		if o.Tenants != nil {
			e.Tenants = *o.Tenants
		}
		if o.Registros != nil {
			e.Registros = *o.Registros
		}
	}
	return e
}

type acsArchivo struct {
	ACs   []string       `json:"acs"`
	Carga *CargaOverride `json:"carga,omitempty"`
}

// Refinar guarda los criterios de la US y los umbrales de carga que traiga. Los pasa el
// host (quien leyó la US): si el plan declarara sus propios AC se certificaría solo.
// Cambiar los AC invalida un plan ya validado.
func Refinar(st Store, id, archivo string, ahora time.Time) (WI, error) {
	b, err := os.ReadFile(archivo)
	if err != nil {
		return WI{}, &Error{Codigo: "acs", Mensaje: "no se pudo leer el archivo de criterios"}
	}
	var a acsArchivo
	if json.Unmarshal(b, &a) != nil || len(a.ACs) == 0 {
		return WI{}, &Error{Codigo: "acs", Mensaje: `el archivo es {"acs": ["AC1: ...", ...], "carga": {...}} y trae al menos un criterio`}
	}
	vistos := map[string]bool{}
	for _, ac := range a.ACs {
		k := ClaveAC(ac)
		if k == "" || !reTituloAC.MatchString(ac) {
			return WI{}, &Error{Codigo: "acs", Mensaje: "cada criterio empieza con AC<n>: y trae texto: " + recortar(ac, 60)}
		}
		if vistos[k] {
			return WI{}, &Error{Codigo: "acs", Mensaje: k + " está repetido"}
		}
		vistos[k] = true
	}
	soltar, _, err := st.Trabar(id, true)
	if err != nil {
		return WI{}, err
	}
	defer soltar()
	w, err := st.Load(id)
	if err != nil {
		return WI{}, err
	}
	w.Plan = &Plan{ACs: a.ACs}
	w.CargaUS = a.Carga
	w.Historial = nil
	w.evento(ahora, "plan", "criterios", fmt.Sprintf("%d AC", len(a.ACs)))
	w.Actualizado = ahora.Format(time.RFC3339)
	return w, st.Save(w)
}

func hashArchivo(path string) (string, []byte, error) {
	b, err := leerArtefacto(path)
	if err != nil {
		return "", nil, err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), b, nil
}

// DestinoNoLocal dice si un destino de stack (servicio, host o URL) apunta afuera de la
// máquina: el stack es siempre local, nunca QA ni un ambiente compartido. Local es
// localhost, loopback, host.docker.internal o un nombre de servicio sin punto (el de
// docker compose). Cualquier otro nombre con punto, o una IP no loopback, no lo es.
func DestinoNoLocal(destino string) bool {
	d := strings.TrimSpace(destino)
	if i := strings.Index(d, "://"); i >= 0 {
		d = d[i+3:]
	}
	if i := strings.IndexAny(d, "/?#"); i >= 0 {
		d = d[:i]
	}
	if i := strings.LastIndex(d, "@"); i >= 0 {
		d = d[i+1:]
	}
	if h, _, err := net.SplitHostPort(d); err == nil {
		d = h
	}
	d = strings.Trim(strings.ToLower(d), "[]")
	if d == "" {
		return false
	}
	if d == "localhost" || d == "host.docker.internal" || strings.HasSuffix(d, ".localhost") {
		return false
	}
	if ip := net.ParseIP(d); ip != nil {
		return !ip.IsLoopback()
	}
	return strings.Contains(d, ".")
}

type planArchivo struct {
	Journeys []Journey   `json:"journeys"`
	Effort   *EffortProp `json:"effort,omitempty"`
}

// problemasDePlan es la validación mecánica: no juzga si el plan es bueno, solo que no
// tenga huecos. Devuelve todos los problemas juntos.
func problemasDePlan(acs []string, p planArchivo, servicios []string) []string {
	var pr []string
	if len(p.Journeys) == 0 {
		return []string{"el plan no tiene journeys"}
	}
	porAC := map[string]int{}
	titulos := map[string]bool{}
	for i, j := range p.Journeys {
		nom := fmt.Sprintf("journey %d", i+1)
		if t := strings.TrimSpace(j.Titulo); t != "" {
			nom = recortar(t, 50)
		}
		if strings.TrimSpace(j.Titulo) == "" {
			pr = append(pr, nom+": sin título")
			continue
		}
		k := ClaveAC(j.Titulo)
		if !reTituloAC.MatchString(j.Titulo) {
			pr = append(pr, nom+": el título tiene que ser AC<n>: <texto>")
		} else {
			porAC[k]++
			if porAC[k] > 1 {
				pr = append(pr, k+": tiene más de un journey (los casos negativos van dentro del mismo journey)")
			}
		}
		norm := strings.ToLower(strings.Join(strings.Fields(j.Titulo), " "))
		if titulos[norm] {
			pr = append(pr, nom+": título duplicado")
		}
		titulos[norm] = true
		if !clasesJourney[j.Clase] {
			pr = append(pr, nom+": clase tiene que ser funcional, compuesta o carga")
		}
		stackOK := false
		for _, s := range j.Stack {
			if strings.TrimSpace(s) != "" {
				stackOK = true
			}
			if len(servicios) > 0 && !DestinoNoLocal(s) && !contiene(servicios, s) {
				pr = append(pr, nom+": el servicio "+recortar(s, 40)+" no está en stack.servicios del harness")
			}
			if DestinoNoLocal(s) {
				pr = append(pr, nom+": el stack tiene que ser local, "+recortar(s, 40)+" no lo es")
			}
		}
		if !stackOK {
			pr = append(pr, nom+": sin stack")
		}
		if j.Clase == "compuesta" && len(j.Stack) < 2 {
			pr = append(pr, nom+": un journey compuesto cruza al menos dos servicios")
		}
		if len(j.Datos.Fixtures) == 0 && j.Datos.Volumen <= 0 && j.Datos.Tenants <= 0 {
			pr = append(pr, nom+": sin datos (fixtures, volumen o tenants)")
		}
		if j.Clase == "carga" && j.Umbrales != nil && (j.Umbrales.P95Ms <= 0 || j.Umbrales.ErrorPct < 0) {
			pr = append(pr, nom+": umbrales inválidos (p95Ms > 0, errorPct >= 0)")
		}
	}
	for _, ac := range acs {
		if k := ClaveAC(ac); porAC[k] == 0 {
			pr = append(pr, k+": no tiene journey")
		}
	}
	conocidos := map[string]bool{}
	for _, ac := range acs {
		conocidos[ClaveAC(ac)] = true
	}
	for k := range porAC {
		if !conocidos[k] {
			pr = append(pr, k+": el journey es de un criterio que la US no tiene")
		}
	}
	if p.Effort != nil && (p.Effort.Propuesto <= 0 || strings.TrimSpace(p.Effort.Motivo) == "") {
		pr = append(pr, "effort: la corrección lleva propuesto > 0 y el motivo")
	}
	return pr
}

// ValidarPlan lee el plan de la caja, lo valida contra los AC que pasó el host y deja en
// el estado la copia que vale (con los umbrales de carga resueltos) y su hash. Cualquier
// cambio posterior del archivo invalida la aprobación.
func ValidarPlan(st Store, id string, ahora time.Time) (WI, []string, error) {
	soltar, _, err := st.Trabar(id, true)
	if err != nil {
		return WI{}, nil, err
	}
	defer soltar()
	w, err := st.Load(id)
	if err != nil {
		return WI{}, nil, err
	}
	if w.Plan == nil || len(w.Plan.ACs) == 0 {
		return w, nil, &Error{Codigo: "plan_sin_criterios", Mensaje: "primero boxd refinar --wi " + id + " --acs ARCHIVO con los criterios de la US"}
	}
	full, err := rutaDentro(w.Worktree, RutaPlan)
	if err != nil {
		return w, nil, err
	}
	sha, b, err := hashArchivo(full)
	if err != nil {
		return w, nil, &Error{Codigo: "plan_ausente", Mensaje: "la caja no escribió " + RutaPlan}
	}
	var pa planArchivo
	if json.Unmarshal(b, &pa) != nil {
		return w, nil, &Error{Codigo: "plan_no_json", Mensaje: RutaPlan + " no es JSON válido"}
	}
	ce := w.cargaEfectiva()
	if pr := problemasDePlan(w.Plan.ACs, pa, serviciosDe(w)); len(pr) > 0 {
		w.evento(ahora, "plan", "invalido", fmt.Sprintf("%d problemas", len(pr)))
		_ = st.Save(w)
		return w, pr, &Error{Codigo: "plan_invalido", Mensaje: strings.Join(pr, "; ")}
	}
	for i := range pa.Journeys {
		j := &pa.Journeys[i]
		if j.Clase != "carga" {
			continue
		}
		if j.Umbrales == nil {
			u := ce.Umbrales
			j.Umbrales = &u
		}
		if j.Datos.Tenants <= 0 {
			j.Datos.Tenants = ce.Tenants
		}
		if j.Datos.Volumen <= 0 {
			j.Datos.Volumen = ce.Registros
		}
	}
	w.Plan.SHA, w.Plan.Journeys, w.Plan.Aprobado, w.Plan.Effort = sha, pa.Journeys, nil, pa.Effort
	w.evento(ahora, "plan", "validado", corto(sha))
	w.Actualizado = ahora.Format(time.RFC3339)
	return w, nil, st.Save(w)
}

// AnotarPlanVeredicto guarda la revisión del plan contra los AC. Vale para el hash del
// archivo que se validó; la anota quien revisa, desde el host.
func AnotarPlanVeredicto(st Store, id string, aprobado bool, quien, nota string, ahora time.Time) (WI, error) {
	if strings.TrimSpace(quien) == "" {
		return WI{}, &Error{Codigo: "veredicto_sin_autor", Mensaje: "decí quién revisó con --quien"}
	}
	soltar, _, err := st.Trabar(id, true)
	if err != nil {
		return WI{}, err
	}
	defer soltar()
	w, err := st.Load(id)
	if err != nil {
		return WI{}, err
	}
	if w.Plan == nil || w.Plan.SHA == "" {
		return WI{}, &Error{Codigo: "plan_sin_validar", Mensaje: "boxd plan validar --wi " + id + " antes de revisar"}
	}
	if cod, det := hashVigente(w); cod != "" {
		return WI{}, &Error{Codigo: cod, Mensaje: det}
	}
	w.Plan.Aprobado = &PlanVeredicto{SHA: w.Plan.SHA, Aprobado: aprobado, Quien: quien, Nota: nota, TS: ahora.Format(time.RFC3339)}
	valor := "aprobado"
	if !aprobado {
		valor = "rechazado"
	}
	w.evento(ahora, "plan", valor, quien)
	w.Actualizado = ahora.Format(time.RFC3339)
	return w, st.Save(w)
}

func hashVigente(w WI) (codigo, detalle string) {
	full, err := rutaDentro(w.Worktree, RutaPlan)
	if err != nil {
		return "plan_ausente", RutaPlan + " fuera del worktree"
	}
	sha, _, err := hashArchivo(full)
	if err != nil {
		return "plan_ausente", "la caja ya no tiene " + RutaPlan
	}
	if sha != w.Plan.SHA {
		return "plan_cambiado", "el plan cambió después de validarlo (" + corto(w.Plan.SHA) + " -> " + corto(sha) + "): boxd plan validar y nueva revisión"
	}
	return "", ""
}

// chequearPlan es la regla planE2E: sin plan validado, aprobado por un revisor y sin
// cambios desde esa aprobación, no se corre ningún paso ni se publica.
func chequearPlan(w WI) (codigo, detalle string) {
	if !w.Reglas.PlanE2E {
		return "", ""
	}
	if w.Plan == nil || w.Plan.SHA == "" {
		return "plan_sin_validar", "falta el plan de e2e: refinar (boxd refinar), escribir " + RutaPlan + " y boxd plan validar --wi " + w.ID
	}
	v := w.Plan.Aprobado
	if v == nil {
		return "plan_sin_veredicto", "falta la revisión del plan: boxd plan veredicto --wi " + w.ID + " --aprueba --quien NOMBRE"
	}
	if !v.Aprobado {
		return "plan_rechazado", "la revisión de " + v.Quien + " rechazó el plan: " + v.Nota
	}
	if v.SHA != w.Plan.SHA {
		return "plan_viejo", "la revisión es de otra versión del plan"
	}
	return hashVigente(w)
}

func serviciosDe(w WI) []string {
	if w.Stack == nil {
		return nil
	}
	return w.Stack.Servicios
}

func contiene(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
