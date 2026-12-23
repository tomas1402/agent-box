package reloj

import (
	"reflect"
	"strings"
	"testing"
)

func TestClasificarGate(t *testing.T) {
	jest := `FAIL src/a.spec.ts
  ● Pedido › rechaza sin cantidad

    expect(received).toBe(expected)

  ● Pedido › calcula el total
  ● Console

Tests:       2 failed, 40 passed, 42 total`
	vitest := ` FAIL  src/b.test.ts > Carrito > suma el total
 FAIL  src/b.test.ts > Carrito > vacia
 Test Files  1 failed (3)`
	dotnet := `  Failed Acme.Tests.OrderTests.PlacesOrder [12 ms]
  Error Message:
   Assert.Equal() Failure
Failed!  - Failed:     1, Passed:   120`
	pw := `  1) [chromium] › e2e/pedido.spec.ts:12:3 › AC1 confirma el pedido ──────────
    Error: expect(locator).toBeVisible() failed
  1 failed`
	casos := []struct {
		nombre string
		exit   int
		salida string
		oom    bool
		causa  string
		tests  []string
	}{
		{"oom del cgroup", 1, "algo", true, CausaMemoria, nil},
		{"exit 137", 137, "Killed", false, CausaMemoria, nil},
		{"heap de node", 134, "FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory", false, CausaMemoria, nil},
		{"plazo", 124, "corriendo\n[boxd] the gate exceeded its time limit and was cut off", false, CausaTimeout, nil},
		{"jest", 1, jest, false, CausaCodigo, []string{"Pedido › rechaza sin cantidad", "Pedido › calcula el total"}},
		{"vitest", 1, vitest, false, CausaCodigo, []string{"src/b.test.ts > Carrito > suma el total", "src/b.test.ts > Carrito > vacia"}},
		{"dotnet", 1, dotnet, false, CausaCodigo, []string{"Acme.Tests.OrderTests.PlacesOrder"}},
		{"playwright", 1, pw, false, CausaCodigo, []string{"e2e/pedido.spec.ts:12:3 › AC1 confirma el pedido"}},
		{"go test", 1, "--- FAIL: TestX (0.00s)\nFAIL", false, CausaCodigo, []string{"TestX"}},
		{"tsc", 2, "src/a.ts(3,1): error TS2304: Cannot find name 'x'.", false, CausaCodigo, nil},
		{"dns", 1, "npm ERR! request to https://registry.npmjs.org/x failed, reason: getaddrinfo EAI_AGAIN registry.npmjs.org", false, CausaRed, nil},
		{"reset", 1, "Error: read ECONNRESET", false, CausaRed, nil},
		{"credencial npm", 1, "npm ERR! code E401\nnpm ERR! Unable to authenticate", false, CausaCredencial, nil},
		{"credencial git", 128, "fatal: Authentication failed for 'https://dev.azure.com/x'", false, CausaCredencial, nil},
		{"un test que dice unauthorized es código", 1, "  ● Login › devuelve 401 unauthorized\n", false, CausaCodigo, []string{"Login › devuelve 401 unauthorized"}},
		{"nada reconocible", 3, "chau", false, CausaDesconocida, nil},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			causa, tests := ClasificarGate(c.exit, c.salida, c.oom)
			if causa != c.causa {
				t.Fatalf("causa %q, quería %q", causa, c.causa)
			}
			if c.tests != nil && !reflect.DeepEqual(tests, c.tests) {
				t.Fatalf("tests %q, quería %q", tests, c.tests)
			}
		})
	}
}

func TestDiagnosticoEnCastellano(t *testing.T) {
	f := Fallo{Gate: "test", Causa: CausaCodigo, Tests: []string{"A", "B", "C", "D"}}
	if d := Diagnosticar(f, 0); d != "4 tests failed: A, B, C and 1 more" {
		t.Fatal(d)
	}
	f = Fallo{Gate: "test", Causa: CausaCodigo, Tests: []string{"A", "B", "C"}}
	if d := Diagnosticar(f, 0); d != "3 tests failed: A, B, C" {
		t.Fatal(d)
	}
	f = Fallo{Gate: "test", Causa: CausaMemoria, Reintentos: 1, PedidoMB: 5324}
	if d := Diagnosticar(f, 4198); d != "Ran out of memory twice: the gate asks for 5.2 GB and the node has 4.1 free" {
		t.Fatal(d)
	}
	f = Fallo{Gate: "build", Causa: CausaCodigo, Exit: 2, Salida: "x\nerror TS2304: Cannot find name 'y'.\n"}
	if d := Diagnosticar(f, 0); !strings.Contains(d, "build") || !strings.Contains(d, "TS2304") {
		t.Fatal(d)
	}
}

func TestRedactarYColaDeLineas(t *testing.T) {
	sal := strings.Repeat("linea\n", 100) + "remote: https://usuario:ghp_abcdefghijklmnopqrstuvwxyz0123456789ABCD@github.com/x\n" +
		"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefghijk\n" +
		"AZURE_DEVOPS_EXT_PAT=abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmn\n" +
		"at Object.<anonymous> (/home/agent/workspace/wt/12399/node_modules/jest-worker/build/workers/processChild.js:1:1)\n" +
		"SyntaxError: Unexpected token '<'\n"
	r := Redactar(ColaLineas(sal, LineasFallo))
	if n := len(strings.Split(r, "\n")); n != LineasFallo {
		t.Fatalf("%d líneas", n)
	}
	for _, secreto := range []string{"ghp_abc", "eyJhbGci", "abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmn"} {
		if strings.Contains(r, secreto) {
			t.Fatalf("quedó %q en:\n%s", secreto, r)
		}
	}
	for _, util := range []string{"node_modules/jest-worker/build/workers/processChild.js", "Unexpected token '<'"} {
		if !strings.Contains(r, util) {
			t.Fatalf("se perdió %q en:\n%s", util, r)
		}
	}
}
