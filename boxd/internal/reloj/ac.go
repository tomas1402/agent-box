package reloj

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
)

// reAC saca la clave de un criterio de aceptación del título de un test o de un journey:
// "AC2: el usuario no ve pedidos de otro tenant" -> "AC2".
var reAC = regexp.MustCompile(`^\s*(?i:ac)\s*(\d+)\b`)

// ClaveAC devuelve "AC<n>" para un título que empieza con AC<n>, o vacío.
func ClaveAC(titulo string) string {
	m := reAC.FindStringSubmatch(titulo)
	if m == nil {
		return ""
	}
	return "AC" + strings.TrimLeft(m[1], "0")
}

// ResultadoTest es un test del reporte e2e. Estado: passed, failed o skipped.
type ResultadoTest struct {
	Titulo string
	Estado string
}

// resultadosDe lee los tests de un reporte de jest o de Playwright. De otros
// formatos devuelve nada: sin títulos no hay forma de atribuir nada a un AC.
func resultadosDe(path string) []ResultadoTest {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var j struct {
		Jest []struct {
			Casos []struct {
				Titulo string `json:"title"`
				Estado string `json:"status"`
			} `json:"assertionResults"`
		} `json:"testResults"`
		Suites []suitePW `json:"suites"`
	}
	if json.Unmarshal(b, &j) != nil {
		return nil
	}
	var out []ResultadoTest
	for _, r := range j.Jest {
		for _, c := range r.Casos {
			est := "skipped"
			switch c.Estado {
			case "passed":
				est = "passed"
			case "failed":
				est = "failed"
			}
			out = append(out, ResultadoTest{Titulo: c.Titulo, Estado: est})
		}
	}
	for _, s := range j.Suites {
		out = s.juntar(out)
	}
	return out
}

type suitePW struct {
	Specs []struct {
		Titulo string `json:"title"`
		OK     bool   `json:"ok"`
		Tests  []struct {
			Estado string `json:"status"`
		} `json:"tests"`
	} `json:"specs"`
	Suites []suitePW `json:"suites"`
}

func (s suitePW) juntar(out []ResultadoTest) []ResultadoTest {
	for _, sp := range s.Specs {
		est := "failed"
		if sp.OK {
			est = "passed"
		}
		for _, t := range sp.Tests {
			if t.Estado == "skipped" {
				est = "skipped"
			}
		}
		out = append(out, ResultadoTest{Titulo: sp.Titulo, Estado: est})
	}
	for _, h := range s.Suites {
		out = h.juntar(out)
	}
	return out
}

// estadoPorAC resume los tests de un reporte por criterio: "failed" si alguno
// falló, "passed" si hay al menos uno y todos pasaron, "skipped" si no.
func estadoPorAC(rs []ResultadoTest) map[string]string {
	out := map[string]string{}
	for _, r := range rs {
		k := ClaveAC(r.Titulo)
		if k == "" {
			continue
		}
		switch {
		case r.Estado == "failed":
			out[k] = "failed"
		case r.Estado == "passed" && out[k] != "failed" && out[k] != "skipped":
			out[k] = "passed"
		case r.Estado == "skipped" && out[k] != "failed":
			out[k] = "skipped"
		}
	}
	return out
}

func clavesOrdenadas(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Slice(ks, func(i, j int) bool { return numAC(ks[i]) < numAC(ks[j]) })
	return ks
}

func numAC(k string) int {
	n := 0
	for _, c := range strings.TrimPrefix(k, "AC") {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// Plan es el plan de e2e del work item: un journey por criterio de aceptación. Lo
// escribe la caja en .caja/e2e-plan.json; boxd guarda su copia validada acá.
type Plan struct {
	// SHA es el hash del archivo del plan al validarlo. La aprobación vale para ese hash.
	SHA string `json:"sha,omitempty"`
	// ACs son los criterios de la US, tal como los pasó el host. El plan no los declara.
	ACs      []string  `json:"acs,omitempty"`
	Journeys []Journey `json:"journeys,omitempty"`
	// Aprobado es la revisión automática (otro agente) contra los AC.
	Aprobado *PlanVeredicto `json:"aprobado,omitempty"`
	// Effort es la corrección de tamaño que propone el plan. Solo informa.
	Effort *EffortProp `json:"effort,omitempty"`
}

type Journey struct {
	Titulo   string    `json:"titulo"`
	Clase    string    `json:"clase"`
	Stack    []string  `json:"stack"`
	Datos    Datos     `json:"datos"`
	Umbrales *Umbrales `json:"umbrales,omitempty"`
	Costo    Costo     `json:"costo"`
}

type Datos struct {
	Fixtures []string `json:"fixtures,omitempty"`
	Volumen  int      `json:"volumen,omitempty"`
	Tenants  int      `json:"tenants,omitempty"`
}

// Umbrales de una prueba de carga. ErrorPct es porcentaje (0 = ningún error).
type Umbrales struct {
	P95Ms         float64 `json:"p95Ms"`
	ErrorPct      float64 `json:"errorPct"`
	ThroughputMin float64 `json:"throughputMin,omitempty"`
}

type Costo struct {
	Horas  float64 `json:"horas,omitempty"`
	Tokens int     `json:"tokens,omitempty"`
}

// PlanVeredicto es la revisión del plan. Vale para un solo hash del archivo.
type PlanVeredicto struct {
	SHA      string `json:"sha"`
	Aprobado bool   `json:"aprobado"`
	Quien    string `json:"quien"`
	Nota     string `json:"nota,omitempty"`
	TS       string `json:"ts"`
}

// HistAC es lo que boxd vio de un criterio en los pasos que corrió él.
type HistAC struct {
	// Rojo: algún test de ese AC falló en un paso de boxd. Un e2e que nunca falló no prueba nada.
	Rojo   bool   `json:"rojo"`
	RojoTS string `json:"rojoTs,omitempty"`
	Verde  bool   `json:"verde"`
	Pasos  int    `json:"pasos"`
}
