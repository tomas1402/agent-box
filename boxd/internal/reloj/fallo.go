package reloj

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Causas de un gate rojo. Las tres primeras son de infraestructura; memoria y red se
// reintentan una vez solas, timeout no.
const (
	CausaMemoria     = "memoria"
	CausaRed         = "red"
	CausaTimeout     = "timeout"
	CausaCredencial  = "credencial"
	CausaCodigo      = "codigo"
	CausaDesconocida = "desconocida"
	// CausaDetenida: the box was stopped or removed from outside while the gate ran.
	CausaDetenida = "detenida"
	// CausaCancelada: boxd was told to stop (Ctrl-C, kill, the ssh session closed) during the gate.
	CausaCancelada = "cancelada"
)

// LineasFallo es cuánto de la salida de un gate rojo queda en el estado.
const LineasFallo = 60

// colaRunner es cuánto de la salida guardan los runners (colaCircular): alcanza para 60
// líneas largas.
const colaRunner = 16 * 1024

// Fallo es el último gate rojo de la caja, legible sin entrar al nodo. Lo lee el plugin
// de avisos en `boxd latido --json` (ver docs/contract.md).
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

// EsInfra dice si la causa es del nodo y no del código.
func EsInfra(causa string) bool {
	return causa == CausaMemoria || causa == CausaRed || causa == CausaTimeout
}

// SeReintenta dice si boxd vuelve a correr el gate solo, una vez. Un timeout no: repetir
// un gate que ya gastó su plazo entero duplica la espera y casi nunca cambia el resultado.
func SeReintenta(causa string) bool {
	return causa == CausaMemoria || causa == CausaRed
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

// Marcas de memoria y de red: patrones con forma (un errno, la línea que escribe el runtime
// o el kernel), no palabras sueltas. Una URL del registro de paquetes en la salida, o un
// test que se llama "killed process", no dicen nada de la infraestructura.
var (
	reMemoriaGate = regexp.MustCompile(`javascript heap out of memory|fatal error: runtime: out of memory|` +
		`system\.outofmemoryexception|java\.lang\.outofmemoryerror|std::bad_alloc|\benomem\b|cannot allocate memory|` +
		`out of memory: killed process \d+|memory cgroup out of memory|invoked oom-killer`)
	reRedGate = regexp.MustCompile(`getaddrinfo (enotfound|eai_again)|\b(eai_again|econnreset|etimedout|err_socket_timeout|eproto)\b|` +
		`socket hang up|network timeout at|temporary failure in name resolution|could not resolve host|` +
		`name or service not known|network is unreachable|tls handshake timeout|unable to load the service index|\bnu1301\b`)
)

var (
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

// MarcaPlazo es la línea que los runners agregan a la salida cuando cortan un gate por plazo.
// MarcaSinConfirmar la acompaña si boxd no pudo confirmar que los procesos del gate terminaron.
const (
	MarcaPlazo        = "[boxd] the gate exceeded its time limit"
	MarcaSinConfirmar = "could NOT confirm that its processes ended"
)

// ClasificarGate dice por qué falló un gate. oom es la evidencia de afuera del gate: docker
// inspect dice que el contenedor murió por memoria, o el cgroup contó un oom_kill. Lo que
// boxd ve desde afuera (su corte por plazo, esa evidencia) va antes que el texto de la salida.
func ClasificarGate(exit int, salida string, oom bool) (string, []string) {
	b := strings.ToLower(salida)
	tests := TestsFallidos(salida)
	switch {
	// La evidencia de memoria va antes que el exit 124 y que la marca de plazo en la salida:
	// las dos las puede producir el propio gate. El plazo que boxd confirmó por su reloj lo
	// impone quien llama (vivo), no este texto.
	case oom:
		return CausaMemoria, tests
	case exit == 124 || strings.Contains(salida, MarcaPlazo):
		return CausaTimeout, tests
	case exit == 137 || reMemoriaGate.MatchString(b):
		return CausaMemoria, tests
	case len(tests) > 0 || reExitCodigo.MatchString(b):
		return CausaCodigo, tests
	case contieneAlguna(b, marcasCredGate):
		return CausaCredencial, nil
	case reRedGate.MatchString(b):
		return CausaRed, nil
	case exit > 0 && contieneAlguna(b, marcasCodigo):
		return CausaCodigo, nil
	}
	return CausaDesconocida, nil
}

// gb muestra megas como gigas: 5324 -> "5.2 GB".
func gb(mb int) string {
	return strconv.FormatFloat(float64(mb)/1024, 'f', 1, 64) + " GB"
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
	return "no output"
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
				nombres, resto = f.Tests[:3], fmt.Sprintf(" and %d more", n-3)
			}
			if n == 1 {
				return "1 test failed: " + nombres[0]
			}
			return fmt.Sprintf("%d tests failed: %s%s", n, strings.Join(nombres, ", "), resto)
		}
		return fmt.Sprintf("Gate %s failed because of the code (exit %d): %s", f.Gate, f.Exit, ultimaUtil(f.Salida))
	case CausaMemoria:
		pide := ""
		if f.PedidoMB > 0 {
			pide = " the gate asks for " + gb(f.PedidoMB)
		}
		libres := ""
		if libresMB > 0 {
			libres = " and the node has " + strings.TrimSuffix(gb(libresMB), " GB") + " free"
		}
		if dos {
			return strings.TrimSpace("Ran out of memory twice:" + pide + libres)
		}
		return strings.TrimSpace("Ran out of memory:" + pide + libres)
	case CausaTimeout:
		d := "Exceeded its time limit (" + strconv.FormatInt(f.DuracionMS/60000, 10) + " min) and is not retried: " + ultimaUtil(f.Salida)
		if strings.Contains(f.Salida, MarcaSinConfirmar) {
			d += ". " + MarcaSinConfirmar + ": memory may still be held in the box"
		}
		return d
	case CausaRed:
		if dos {
			return "The network failed twice (DNS or package registry): " + ultimaUtil(f.Salida)
		}
		return "The network failed (DNS or package registry): " + ultimaUtil(f.Salida)
	case CausaCredencial:
		return "Credential rejected: " + ultimaUtil(f.Salida) + ". The node credential has to be renewed"
	}
	d := fmt.Sprintf("Gate %s ended with exit %d with no recognizable cause: %s", f.Gate, f.Exit, ultimaUtil(f.Salida))
	return d + pistaDesconocida(f.Salida)
}

var (
	rePasaron    = regexp.MustCompile(`(?im)^\s*(?:tests:\s+)?(\d+) passed\b|passed!\s+-\s+failed:\s+0,\s+passed:\s+(\d+)`)
	reRojos      = regexp.MustCompile(`(?i)\b[1-9]\d* (failed|flaky|interrupted|did not run)\b|\bfailed:\s+[1-9]`)
	reSinReporte = regexp.MustCompile(`(?im)^.*(sin reporte\b.*|\.trx\b.*(no existe|not found|no se encontr)|no se encontr.*\.trx).*$`)
	rePrimerErr  = regexp.MustCompile(`(?im)^.*\b(error|exception|fatal|panic|no such file|not found|permission denied)\b.*$`)
)

// pistaDesconocida suma al diagnóstico de una causa desconocida lo que la salida sí dice,
// sin inventar una causa: que los tests pasaron y el exit vino de otro lado, que el comando
// avisa que no hay reporte, y la primera línea con forma de error.
func pistaDesconocida(salida string) string {
	var out string
	if m := rePasaron.FindStringSubmatch(salida); m != nil && !reRojos.MatchString(salida) {
		n := m[1]
		if n == "" {
			n = m[2]
		}
		out += ". The output says " + n + " passed and no failing test: the non-zero exit does not come from a test (check what else the gate command runs: coverage, report, steps after the tests)"
	}
	if l := reSinReporte.FindString(salida); l != "" {
		out += ". The gate command warns that the test report is missing (the message is from the harness script, not from boxd): " + recortar(strings.TrimSpace(l), 160)
	}
	if l := strings.TrimSpace(rePrimerErr.FindString(salida)); l != "" && !strings.Contains(out, recortar(l, 160)) && recortar(l, 160) != ultimaUtil(salida) {
		out += ". First line with an error: " + recortar(l, 160)
	}
	return out
}
