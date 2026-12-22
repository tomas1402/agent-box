package reloj

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Causas de un gate rojo. Las tres primeras son de infraestructura: boxd las reintenta
// una vez sola, sin que nadie lo pida.
const (
	CausaMemoria     = "memoria"
	CausaRed         = "red"
	CausaTimeout     = "timeout"
	CausaCredencial  = "credencial"
	CausaCodigo      = "codigo"
	CausaDesconocida = "desconocida"
)

// LineasFallo es cuánto de la salida de un gate rojo queda en el estado.
const LineasFallo = 60

// colaRunner es cuánto de la salida guardan los runners: alcanza para 60 líneas largas.
const colaRunner = 16 * 1024

// Fallo es el último gate rojo de la caja, legible sin entrar al nodo. Lo lee el plugin
// de avisos en `boxd latido --json` (ver docs/contrato.md, "Contrato del latido").
type Fallo struct {
	Gate string `json:"gate"`
	// Corrida: paso, publicar o preparar. Un rojo de paso puede ser buscado (rojo antes de
	// verde por AC): el plugin de avisos filtra por esto.
	Corrida     string `json:"corrida,omitempty"`
	Causa       string `json:"causa"`
	Diagnostico string `json:"diagnostico"`
	// Salida: las últimas LineasFallo líneas, con las credenciales tapadas.
	Salida     string `json:"salida"`
	Exit       int    `json:"exit"`
	DuracionMS int64  `json:"duracionMs"`
	PicoMB     int    `json:"picoMb,omitempty"`
	TS         string `json:"ts"`
	// Reintentos: cuántas veces boxd lo volvió a correr solo (0 o 1).
	Reintentos int `json:"reintentos"`
	// PedidoMB: la memoria que boxd le dio al gate en el último intento.
	PedidoMB int `json:"pedidoMb,omitempty"`
	// Tests: los que fallaron, si la salida es de jest, vitest, dotnet test, playwright o go test.
	Tests []string `json:"tests,omitempty"`
	// Escalado: no se arregla solo. Código roto, credencial, causa desconocida o una causa
	// de infraestructura que falló dos veces. No cambia la fase del WI.
	Escalado bool `json:"escalado,omitempty"`
}

// EsInfra dice si la causa se reintenta sola.
func EsInfra(causa string) bool {
	return causa == CausaMemoria || causa == CausaRed || causa == CausaTimeout
}

// ColaLineas devuelve las últimas n líneas de s.
func ColaLineas(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	lineas := strings.Split(s, "\n")
	if len(lineas) > n {
		lineas = lineas[len(lineas)-n:]
	}
	return strings.Join(lineas, "\n")
}

// colaBytes recorta por el final, para los runners.
func colaBytes(s string) string {
	if len(s) > colaRunner {
		return s[len(s)-colaRunner:]
	}
	return s
}

var (
	// Para la salida de un gate. Las mismas familias que Saneado (URL con credencial, JWT,
	// clave=valor, cadenas largas), pero línea por línea y sin comerse rutas ni mensajes
	// de error comunes: "Unexpected token" no es un secreto.
	reSecretoGate = regexp.MustCompile(`(?i)\b(token|pat|password|passwd|authorization|bearer|secret|api[_-]?key|access[_-]?key)\b(["']?\s*[:=]\s*["']?)[^\s"',;]+`)
	reBearerGate  = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=\-]{12,}`)
)

// Redactar tapa credenciales en la salida de un gate sin recortarla.
func Redactar(s string) string {
	s = reCredURL.ReplaceAllString(s, "${1}***@")
	s = reJWT.ReplaceAllString(s, "***")
	s = reBearerGate.ReplaceAllString(s, "${1} ***")
	s = reSecretoGate.ReplaceAllString(s, "${1}${2}***")
	s = reLargo.ReplaceAllStringFunc(s, func(m string) string {
		// Una ruta larga (node_modules/.../x.js) no es un token.
		if strings.Count(m, "/") >= 2 {
			return m
		}
		return "***"
	})
	return s
}

var (
	marcasMemoria = []string{"out of memory", "javascript heap out of memory", "cannot allocate memory", "enomem",
		"oomkilled", "oom-kill", "oom killer", "killed process", "memory limit", "allocation failed",
		"system.outofmemoryexception", "fatal error: runtime: out of memory", "signal: killed"}
	marcasRedGate = []string{"getaddrinfo enotfound", "getaddrinfo eai_again", "eai_again", "econnreset",
		"socket hang up", "network timeout", "etimedout", "temporary failure in name resolution",
		"could not resolve host", "name or service not known", "err_socket_timeout", "network is unreachable",
		"tls handshake timeout", "unable to load the service index", "registry.npmjs.org", "api.nuget.org",
		"failed to download", "request to https://", "connect etimedout", "eproto"}
	marcasCredGate = []string{"authentication failed", "could not read username", "terminal prompts disabled",
		"tf400813", "bad credentials", "npm err! code e401", "npm error code e401", "npm err! code e403",
		"npm error code e403", "401 unauthorized", "403 forbidden", "response status code does not indicate success: 401"}
	marcasCodigo = []string{"error ts", "error cs", "syntaxerror", "assertionerror", "expect(", "tests:",
		"build failed", "compilation failed", "failed!", "test failed", "type error", "typeerror", "referenceerror",
		"error:", "eslint", "✖", "× "}
	reExitCodigo = regexp.MustCompile(`(?m)^\s*(tests?|test suites):\s+\d+ failed`)

	reJest       = regexp.MustCompile(`^\s*●\s+(.+?)\s*$`)
	reVitest     = regexp.MustCompile(`^\s*(?:FAIL|×|✗)\s+(\S+\.[cm]?[jt]sx?\s+>\s+.+?)(?:\s+\d+m?s)?\s*$`)
	reDotnet     = regexp.MustCompile(`^\s*Failed\s+([A-Za-z_][\w.<>\[\],` + "`" + `]*(?:\(.*\))?)\s*(?:\[[^\]]*\])?\s*$`)
	rePlaywright = regexp.MustCompile(`^\s*\d+\)\s+(?:\[[^\]]+\]\s+›\s+)?(.+?)\s*─*\s*$`)
	reGoTest     = regexp.MustCompile(`^\s*--- FAIL:\s+(\S+)`)
)

// TestsFallidos saca los nombres de los tests rojos de la salida de jest, vitest,
// dotnet test, playwright o go test. Sin duplicados, en el orden en que aparecen.
func TestsFallidos(salida string) []string {
	var out []string
	visto := map[string]bool{}
	sumar := func(n string) {
		n = strings.TrimSpace(n)
		if n == "" || visto[n] || len(out) >= 50 {
			return
		}
		visto[n] = true
		out = append(out, n)
	}
	for _, l := range strings.Split(salida, "\n") {
		switch {
		case reJest.MatchString(l):
			n := reJest.FindStringSubmatch(l)[1]
			// "● Console" y "● Test suite failed to run" no son tests.
			if n != "Console" && !strings.HasPrefix(n, "Test suite failed to run") {
				sumar(n)
			}
		case reVitest.MatchString(l):
			sumar(reVitest.FindStringSubmatch(l)[1])
		case reDotnet.MatchString(l):
			sumar(reDotnet.FindStringSubmatch(l)[1])
		case reGoTest.MatchString(l):
			sumar(reGoTest.FindStringSubmatch(l)[1])
		case rePlaywright.MatchString(l) && strings.Contains(l, "›"):
			sumar(rePlaywright.FindStringSubmatch(l)[1])
		}
	}
	return out
}

func contieneAlguna(b string, ms []string) bool {
	for _, m := range ms {
		if strings.Contains(b, m) {
			return true
		}
	}
	return false
}

// ClasificarGate dice por qué falló un gate. oom es lo que vio el cgroup de la caja
// (memory.events: oom_kill subió durante el gate).
func ClasificarGate(exit int, salida string, oom bool) (string, []string) {
	b := strings.ToLower(salida)
	tests := TestsFallidos(salida)
	switch {
	case oom || exit == 137 || contieneAlguna(b, marcasMemoria):
		return CausaMemoria, tests
	case exit == 124 || strings.Contains(b, "[boxd] el gate pasó su plazo"):
		return CausaTimeout, tests
	case len(tests) > 0 || reExitCodigo.MatchString(b):
		return CausaCodigo, tests
	case contieneAlguna(b, marcasCredGate):
		return CausaCredencial, nil
	case contieneAlguna(b, marcasRedGate):
		return CausaRed, nil
	case exit > 0 && contieneAlguna(b, marcasCodigo):
		return CausaCodigo, nil
	}
	return CausaDesconocida, nil
}

// gb muestra megas como gigas con coma decimal: 5324 -> "5,2 GB".
func gb(mb int) string {
	return strings.Replace(strconv.FormatFloat(float64(mb)/1024, 'f', 1, 64), ".", ",", 1) + " GB"
}

// ultimaUtil es la última línea con algo, recortada, para el diagnóstico.
func ultimaUtil(s string) string {
	lineas := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lineas) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lineas[i]); t != "" && !strings.HasPrefix(t, "[boxd]") {
			if len(t) > 160 {
				t = t[:160] + "…"
			}
			return t
		}
	}
	return "sin salida"
}

// Diagnosticar arma la línea en castellano que lee una persona. libresMB es la memoria
// disponible del nodo cuando se cerró el fallo (0 si no se sabe).
func Diagnosticar(f Fallo, libresMB int) string {
	dos := f.Reintentos > 0
	switch f.Causa {
	case CausaCodigo:
		if n := len(f.Tests); n > 0 {
			nombres := f.Tests
			resto := ""
			if n > 3 {
				nombres, resto = f.Tests[:3], fmt.Sprintf(" y %d más", n-3)
			}
			if n == 1 {
				return "Falló 1 test: " + nombres[0]
			}
			return fmt.Sprintf("Fallaron %d tests: %s%s", n, strings.Join(nombres, ", "), resto)
		}
		return fmt.Sprintf("El gate %s falló por el código (exit %d): %s", f.Gate, f.Exit, ultimaUtil(f.Salida))
	case CausaMemoria:
		pide := ""
		if f.PedidoMB > 0 {
			pide = " el gate pide " + gb(f.PedidoMB)
		}
		libres := ""
		if libresMB > 0 {
			libres = " y el nodo tiene " + strings.TrimSuffix(gb(libresMB), " GB") + " libres"
		}
		if dos {
			return strings.TrimSpace("Se quedó sin memoria dos veces:" + pide + libres)
		}
		return strings.TrimSpace("Se quedó sin memoria:" + pide + libres)
	case CausaTimeout:
		if dos {
			return "Pasó su plazo dos veces (" + strconv.FormatInt(f.DuracionMS/60000, 10) + " min la última): " + ultimaUtil(f.Salida)
		}
		return "Pasó su plazo: " + ultimaUtil(f.Salida)
	case CausaRed:
		if dos {
			return "Falló la red dos veces (DNS o registro de paquetes): " + ultimaUtil(f.Salida)
		}
		return "Falló la red (DNS o registro de paquetes): " + ultimaUtil(f.Salida)
	case CausaCredencial:
		return "Credencial rechazada: " + ultimaUtil(f.Salida) + ". Hay que renovar la credencial del nodo"
	}
	return fmt.Sprintf("El gate %s salió con exit %d sin causa reconocible: %s", f.Gate, f.Exit, ultimaUtil(f.Salida))
}
