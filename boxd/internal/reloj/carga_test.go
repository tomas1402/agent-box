package reloj

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestReporteDeCargaPropio(t *testing.T) {
	f := filepath.Join(t.TempDir(), "c.json")
	escribirEn(t, f, `{"p95Ms": 640, "errorPct": 0, "throughput": 410, "tenants": 3, "registros": 100000}`)
	r, err := LeerReporteCarga(f)
	if err != nil || r.P95Ms != 640 || r.Throughput != 410 || r.Tenants != 3 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestReporteDeCargaDeK6EnLasDosFormas(t *testing.T) {
	for nombre, cuerpo := range map[string]string{
		"values": `{"tenants":3,"registros":100000,"metrics":{"http_req_duration":{"values":{"p(95)":812.5}},"http_req_failed":{"values":{"rate":0.0123}},"http_reqs":{"values":{"rate":250.5,"count":9}}}}`,
		"plano":  `{"tenants":3,"registros":100000,"metrics":{"http_req_duration":{"p(95)":812.5},"http_req_failed":{"passes":123,"fails":9877},"http_reqs":{"rate":250.5,"count":10000}}}`,
	} {
		f := filepath.Join(t.TempDir(), "k.json")
		escribirEn(t, f, cuerpo)
		r, err := LeerReporteCarga(f)
		if err != nil || r.P95Ms != 812.5 || r.Throughput != 250.5 || r.ErrorPct < 1.22 || r.ErrorPct > 1.24 || r.Registros != 100000 {
			t.Fatalf("%s: %+v %v", nombre, r, err)
		}
	}
}

func TestReporteDeCargaDesconocidoSeRechaza(t *testing.T) {
	f := filepath.Join(t.TempDir(), "x.json")
	for _, c := range []string{`{"hola":1}`, `[]`, `{"metrics":{"http_req_duration":{"avg":1}}}`} {
		escribirEn(t, f, c)
		if _, err := LeerReporteCarga(f); err == nil {
			t.Errorf("tendría que rechazar %s", c)
		}
	}
}

func TestProblemasDeCarga(t *testing.T) {
	u := Umbrales{P95Ms: 1000, ErrorPct: 0, ThroughputMin: 100}
	if pr := ProblemasDeCarga(ReporteCarga{P95Ms: 900, Throughput: 150, Tenants: 3, Registros: 100000}, u, 3, 100000); len(pr) != 0 {
		t.Fatalf("%v", pr)
	}
	pr := ProblemasDeCarga(ReporteCarga{P95Ms: 1000, ErrorPct: 0.1, Throughput: 50, Tenants: 1, Registros: 10}, u, 3, 100000)
	if len(pr) != 5 {
		t.Fatalf("%v", pr)
	}
}

func TestStackNoLocalSeRechazaEnLaConfig(t *testing.T) {
	for nombre, cfg := range map[string]string{
		"servicio": `{"gates":[],"stack":{"servicios":["api","api.qa.example.com"]}}`,
		"destino":  `{"gates":[],"stack":{"destinos":["https://qa.example.com"]}}`,
		"gate":     `{"gates":[{"name":"carga","cmd":"k6 run -e URL=https://api.qa.example.com carga.js","hard":true}],"stack":{"servicios":["api"]}}`,
		"compose":  `{"gates":[],"stack":{"compose":"../afuera.yml"}}`,
	} {
		f := filepath.Join(t.TempDir(), "h.json")
		escribirEn(t, f, cfg)
		if _, err := LeerConfig(f); err == nil || !(strings.Contains(err.Error(), "stack_no_local") || strings.Contains(err.Error(), "stack_invalido")) {
			t.Errorf("%s: %v", nombre, err)
		}
	}
	f := filepath.Join(t.TempDir(), "h.json")
	escribirEn(t, f, `{"gates":[{"name":"carga","cmd":"k6 run -e URL=http://localhost:3000 carga.js","hard":true}],"stack":{"compose":"docker-compose.e2e.yml","servicios":["front","api","core"],"destinos":["http://localhost:3000"]}}`)
	if w, err := LeerConfig(f); err != nil || w.Stack == nil || len(w.Stack.Servicios) != 3 {
		t.Fatalf("%v", err)
	}
}

func TestPlanNombraSoloServiciosDelStackDelHarness(t *testing.T) {
	pa := planArchivo{Journeys: []Journey{
		{Titulo: "AC1: a", Clase: "compuesta", Stack: []string{"front"}, Datos: Datos{Volumen: 1}},
		{Titulo: "AC2: b", Clase: "funcional", Stack: []string{"mongo"}, Datos: Datos{Volumen: 1}},
	}}
	pr := strings.Join(problemasDePlan([]string{"AC1: a", "AC2: b"}, pa, []string{"front", "api"}), "\n")
	if !strings.Contains(pr, "composite journey crosses at least two") || !strings.Contains(pr, "mongo is not in the harness stack.servicios") {
		t.Fatal(pr)
	}
}

const cfgCarga = `{
  "gates": [{"name": "e2e", "cmd": "mkdir -p e2e .caja && cp fuente.json e2e/report.json && cp carga-fuente.json .caja/carga.json", "hard": true}],
  "reglas": {"planE2E": true}, "e2e": {"artifact": "e2e/report.json"},
  "carga": {"reporte": ".caja/carga.json"},
  "prTarget": "main", "tracker": {"provider": "ninguno"}
}`

const planCarga = `{"journeys": [
 {"titulo": "AC1: ve sus pedidos", "clase": "funcional", "stack": ["api"], "datos": {"fixtures": ["a"]}},
 {"titulo": "AC2: lista 100000 pedidos", "clase": "carga", "stack": ["api"], "datos": {"fixtures": ["generador"]}}]}`

func listoConCarga(t *testing.T) (Store, string) {
	t.Helper()
	st, wt := preparar(t, cfgCarga)
	conAcs(t, st, wt, `{"acs": ["AC1: ve sus pedidos", "AC2: lista 100000 pedidos"]}`)
	escribirEn(t, filepath.Join(wt, RutaPlan), planCarga)
	if _, _, err := ValidarPlan(st, "123", ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	AnotarPlanVeredicto(st, "123", true, "rev", "", ahoraFijo())
	return st, wt
}

func reporteSoloAC1(estado string) string {
	return `{"numTotalTests":1,"numPassedTests":1,"numFailedTests":0,"numPendingTests":0,"numTodoTests":0,"numFailedTestSuites":0,` +
		`"testResults":[{"name":"/x/a.spec.ts","assertionResults":[{"title":"AC1: ve sus pedidos","status":"` + estado + `"}]}]}`
}

func TestCargaRojaEsRojoInicialYPublicarExigeLosUmbrales(t *testing.T) {
	st, wt := listoConCarga(t)
	// el plan completo hereda los defaults: 3 tenants x 100000, p95 < 1 s, 0% de errores
	escribirEn(t, filepath.Join(wt, "fuente.json"), reporteSoloAC1("failed"))
	escribirEn(t, filepath.Join(wt, "carga-fuente.json"), `{"p95Ms": 2300, "errorPct": 0, "throughput": 90, "tenants": 3, "registros": 100000}`)
	if inf, err := Paso(context.Background(), st, "123", "e2e", Bash{}, nil, ahoraFijo()); err != nil || inf.Codigo != "" {
		t.Fatalf("%+v %v", inf, err)
	}
	w, _ := st.Load("123")
	if !w.Historial["AC1"].Rojo || !w.Historial["AC2"].Rojo {
		t.Fatalf("historial %+v %+v", w.Historial["AC1"], w.Historial["AC2"])
	}
	// final: AC1 verde pero la carga sigue por encima del umbral
	escribirEn(t, filepath.Join(wt, "fuente.json"), reporteSoloAC1("passed"))
	inf := publicarCon(t, st, &Registro{}, nil)
	if inf.Codigo != "carga_umbral" || !strings.Contains(inf.Detalle, "p95 2300") {
		t.Fatalf("%+v", inf)
	}
	// y con la carga en regla sale
	escribirEn(t, filepath.Join(wt, "carga-fuente.json"), `{"p95Ms": 640, "errorPct": 0, "throughput": 410, "tenants": 3, "registros": 100000}`)
	inf = publicarCon(t, st, &Registro{}, nil)
	if !inf.Publico {
		t.Fatalf("%+v", inf)
	}
}
