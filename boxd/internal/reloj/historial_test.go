package reloj

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func reporteAC(ac1, ac2 string) string {
	fall := 0
	if ac1 == "failed" || ac2 == "failed" {
		fall = 1
	}
	pas := 2 - fall
	return `{"numTotalTests":2,"numPassedTests":` + string(rune('0'+pas)) + `,"numFailedTests":` + string(rune('0'+fall)) +
		`,"numPendingTests":0,"numTodoTests":0,"numFailedTestSuites":0,"testResults":[{"name":"/x/a.spec.ts","assertionResults":[` +
		`{"title":"AC1: ve sus pedidos","status":"` + ac1 + `"},{"title":"AC2: no ve otro tenant","status":"` + ac2 + `"}]}]}`
}

const cfgRojo = `{
  "gates": [{"name": "e2e", "cmd": "mkdir -p e2e && cp fuente.json e2e/report.json", "hard": true}],
  "reglas": {"planE2E": true}, "e2e": {"artifact": "e2e/report.json"},
  "prTarget": "main", "tracker": {"provider": "ninguno"}
}`

const planDos = `{"journeys": [
 {"titulo": "AC1: ve sus pedidos", "clase": "funcional", "stack": ["api"], "datos": {"fixtures": ["a"]}},
 {"titulo": "AC2: no ve otro tenant", "clase": "funcional", "stack": ["api"], "datos": {"fixtures": ["a", "b"]}}]}`

func listoConPlan(t *testing.T) (Store, string) {
	t.Helper()
	st, wt := preparar(t, cfgRojo)
	conAcs(t, st, wt, `{"acs": ["AC1: ve sus pedidos", "AC2: no ve otro tenant"]}`)
	escribirEn(t, filepath.Join(wt, RutaPlan), planDos)
	if _, _, err := ValidarPlan(st, "123", ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	if _, err := AnotarPlanVeredicto(st, "123", true, "rev", "", ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	return st, wt
}

func paso(t *testing.T, st Store, wt, reporte string) {
	t.Helper()
	escribirEn(t, filepath.Join(wt, "fuente.json"), reporte)
	if inf, err := Paso(context.Background(), st, "123", "e2e", Bash{}, nil, ahoraFijo()); err != nil || inf.Codigo != "" {
		t.Fatalf("%+v %v", inf, err)
	}
}

func TestPublicarSeNiegaSiUnJourneyNuncaFallo(t *testing.T) {
	st, wt := listoConPlan(t)
	// AC1 rojo y luego verde; AC2 siempre verde: nunca se vio fallar.
	paso(t, st, wt, reporteAC("failed", "passed"))
	paso(t, st, wt, reporteAC("passed", "passed"))
	w, _ := st.Load("123")
	if !w.Historial["AC1"].Rojo || w.Historial["AC2"].Rojo || w.Historial["AC1"].Pasos != 2 {
		t.Fatalf("historial %+v %+v", w.Historial["AC1"], w.Historial["AC2"])
	}
	inf := publicarCon(t, st, &Registro{}, nil)
	if inf.Codigo != "sin_rojo_inicial" || !strings.Contains(inf.Detalle, "AC2") || strings.Contains(inf.Detalle, "AC1") {
		t.Fatalf("%+v", inf)
	}
}

func TestPublicarConRojoEnTodosLosACSale(t *testing.T) {
	st, wt := listoConPlan(t)
	paso(t, st, wt, reporteAC("failed", "failed"))
	paso(t, st, wt, reporteAC("passed", "passed"))
	escribirEn(t, filepath.Join(wt, "fuente.json"), reporteAC("passed", "passed"))
	inf := publicarCon(t, st, &Registro{}, nil)
	if !inf.Publico || inf.Fase != Listo {
		t.Fatalf("%+v", inf)
	}
}

func TestPublicarSinVerdeFinalEnUnACFrena(t *testing.T) {
	st, wt := listoConPlan(t)
	paso(t, st, wt, reporteAC("failed", "failed"))
	escribirEn(t, filepath.Join(wt, "fuente.json"), reporteAC("passed", "skipped"))
	inf := publicarCon(t, st, &Registro{}, nil)
	if inf.Codigo != "ac_sin_verde" || !strings.Contains(inf.Detalle, "AC2") {
		t.Fatalf("%+v", inf)
	}
}

func TestUnReporteViejoNoCuentaComoRojoDeEstePaso(t *testing.T) {
	st, wt := listoConPlan(t)
	escribirEn(t, filepath.Join(wt, "e2e", "report.json"), reporteAC("failed", "failed"))
	old := ahoraFijo().Add(-48 * 3600e9)
	if err := os.Chtimes(filepath.Join(wt, "e2e", "report.json"), old, old); err != nil {
		t.Fatal(err)
	}
	escribirEn(t, filepath.Join(wt, "fuente.json"), "{}")
	// el gate pisa el reporte con "{}": sin AC, no hay historial
	Paso(context.Background(), st, "123", "e2e", Bash{}, nil, ahoraFijo())
	w, _ := st.Load("123")
	if len(w.Historial) != 0 {
		t.Fatalf("%+v", w.Historial)
	}
}
