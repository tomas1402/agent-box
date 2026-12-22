package reloj

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cfgPlan = `{
  "gates": [{"name": "test", "cmd": "true", "hard": true}],
  "reglas": {"planE2E": true},
  "e2e": {"artifact": "e2e/report.json"},
  "prTarget": "main", "tracker": {"provider": "ninguno"}
}`

func escribirEn(t *testing.T, ruta, txt string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ruta, []byte(txt), 0o644); err != nil {
		t.Fatal(err)
	}
}

const acsDeLaUS = `{"acs": ["AC1: el usuario ve sus pedidos", "AC2: no ve los de otro tenant", "AC3: lista 100000 pedidos en menos de 1 s"]}`

const planBueno = `{"journeys": [
 {"titulo": "AC1: el usuario ve sus pedidos", "clase": "funcional", "stack": ["api"], "datos": {"fixtures": ["usuario-a"]}},
 {"titulo": "AC2: no ve los de otro tenant", "clase": "compuesta", "stack": ["front", "api", "core"], "datos": {"fixtures": ["tenant-a", "tenant-b"], "tenants": 2}},
 {"titulo": "AC3: lista 100000 pedidos en menos de 1 s", "clase": "carga", "stack": ["api", "core"], "datos": {"fixtures": ["generador"]}}
], "effort": {"actual": 3, "propuesto": 8, "motivo": "el plan cruza tres servicios y carga"}}`

func conAcs(t *testing.T, st Store, wt, acs string) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "acs.json")
	escribirEn(t, f, acs)
	if _, err := Refinar(st, "123", f, ahoraFijo()); err != nil {
		t.Fatal(err)
	}
}

func TestPlanValidoSeGuardaConUmbralesPorDefectoYSeAprueba(t *testing.T) {
	st, wt := preparar(t, cfgPlan)
	conAcs(t, st, wt, acsDeLaUS)
	escribirEn(t, filepath.Join(wt, RutaPlan), planBueno)
	w, pr, err := ValidarPlan(st, "123", ahoraFijo())
	if err != nil || len(pr) != 0 {
		t.Fatalf("%v %v", err, pr)
	}
	c := w.Plan.Journeys[2]
	if c.Umbrales == nil || c.Umbrales.P95Ms != 1000 || c.Umbrales.ErrorPct != 0 || c.Datos.Tenants != 3 || c.Datos.Volumen != 100000 {
		t.Fatalf("defaults de carga: %+v", c)
	}
	if w.Plan.Effort == nil || w.Plan.Effort.Propuesto != 8 {
		t.Fatalf("effort %+v", w.Plan.Effort)
	}
	if cod, _ := chequearPlan(w); cod != "plan_sin_veredicto" {
		t.Fatalf("antes de la revisión: %s", cod)
	}
	w, err = AnotarPlanVeredicto(st, "123", true, "agente-revisor", "", ahoraFijo())
	if err != nil {
		t.Fatal(err)
	}
	if cod, det := chequearPlan(w); cod != "" {
		t.Fatalf("%s %s", cod, det)
	}
}

func TestPlanConHuecosListaTodosLosProblemas(t *testing.T) {
	st, wt := preparar(t, cfgPlan)
	conAcs(t, st, wt, acsDeLaUS)
	escribirEn(t, filepath.Join(wt, RutaPlan), `{"journeys": [
 {"titulo": "AC1: uno", "clase": "funcional", "stack": ["api"], "datos": {"fixtures": ["x"]}},
 {"titulo": "AC1: uno otra vez", "clase": "funcional", "stack": [], "datos": {}},
 {"titulo": "", "clase": "funcional", "stack": ["api"], "datos": {"volumen": 1}},
 {"titulo": "AC9: de otra US", "clase": "carga", "stack": ["https://api.qa.example.com"], "datos": {"volumen": 5}}
]}`)
	_, pr, err := ValidarPlan(st, "123", ahoraFijo())
	if err == nil || !strings.HasPrefix(err.Error(), "plan_invalido") {
		t.Fatalf("%v", err)
	}
	j := strings.Join(pr, "\n")
	for _, q := range []string{"AC1: tiene más de un journey", "sin stack", "sin datos", "sin título", "AC2: no tiene journey",
		"AC3: no tiene journey", "AC9: el journey es de un criterio que la US no tiene", "el stack tiene que ser local"} {
		if !strings.Contains(j, q) {
			t.Errorf("falta %q en:\n%s", q, j)
		}
	}
}

func TestPlanDuplicadoPorTituloYVacio(t *testing.T) {
	pr := problemasDePlan([]string{"AC1: a"}, planArchivo{}, nil)
	if len(pr) != 1 || !strings.Contains(pr[0], "no tiene journeys") {
		t.Fatalf("%v", pr)
	}
}

func TestSinPlanAprobadoPasoYPublicarFrenan(t *testing.T) {
	st, wt := preparar(t, cfgPlan)
	inf, err := Paso(context.Background(), st, "123", "test", Bash{}, nil, ahoraFijo())
	if err != nil || inf.Codigo != "plan_sin_validar" || len(inf.Gates) != 0 {
		t.Fatalf("%+v %v", inf, err)
	}
	conAcs(t, st, wt, acsDeLaUS)
	escribirEn(t, filepath.Join(wt, RutaPlan), planBueno)
	if _, _, err := ValidarPlan(st, "123", ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	inf, _ = Paso(context.Background(), st, "123", "test", Bash{}, nil, ahoraFijo())
	if inf.Codigo != "plan_sin_veredicto" {
		t.Fatalf("%+v", inf)
	}
	pub := publicarCon(t, st, &Registro{}, nil)
	if pub.Codigo != "plan_sin_veredicto" {
		t.Fatalf("publicar: %+v", pub)
	}
	if _, err := AnotarPlanVeredicto(st, "123", true, "rev", "", ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	inf, _ = Paso(context.Background(), st, "123", "test", Bash{}, nil, ahoraFijo())
	if inf.Codigo != "" || len(inf.Gates) != 1 {
		t.Fatalf("con el plan aprobado el paso corre: %+v", inf)
	}
}

func TestPlanQueCambiaDespuesDeAprobadoInvalidaLaAprobacion(t *testing.T) {
	st, wt := preparar(t, cfgPlan)
	conAcs(t, st, wt, acsDeLaUS)
	ruta := filepath.Join(wt, RutaPlan)
	escribirEn(t, ruta, planBueno)
	ValidarPlan(st, "123", ahoraFijo())
	AnotarPlanVeredicto(st, "123", true, "rev", "", ahoraFijo())
	escribirEn(t, ruta, strings.Replace(planBueno, "usuario-a", "otro", 1))
	inf, _ := Paso(context.Background(), st, "123", "test", Bash{}, nil, ahoraFijo())
	if inf.Codigo != "plan_cambiado" {
		t.Fatalf("%+v", inf)
	}
	if _, err := AnotarPlanVeredicto(st, "123", true, "rev", "", ahoraFijo()); err == nil || !strings.Contains(err.Error(), "plan_cambiado") {
		t.Fatalf("no se revisa un plan que cambió: %v", err)
	}
}

func TestPlanRechazadoFrena(t *testing.T) {
	st, wt := preparar(t, cfgPlan)
	conAcs(t, st, wt, acsDeLaUS)
	escribirEn(t, filepath.Join(wt, RutaPlan), planBueno)
	ValidarPlan(st, "123", ahoraFijo())
	AnotarPlanVeredicto(st, "123", false, "rev", "AC2 no cubre el caso negativo", ahoraFijo())
	inf, _ := Paso(context.Background(), st, "123", "test", Bash{}, nil, ahoraFijo())
	if inf.Codigo != "plan_rechazado" || !strings.Contains(inf.Detalle, "caso negativo") {
		t.Fatalf("%+v", inf)
	}
}

func TestReglaApagadaNoCambiaNada(t *testing.T) {
	st, _ := preparar(t, strings.Replace(cfgPlan, `"reglas": {"planE2E": true},`, "", 1))
	inf, _ := Paso(context.Background(), st, "123", "test", Bash{}, nil, ahoraFijo())
	if inf.Codigo != "" {
		t.Fatalf("%+v", inf)
	}
}

func TestCargaEfectivaUSPisaRepoPisaDefault(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	n := func(v int) *int { return &v }
	w := WI{CargaRepo: &CargaOverride{P95Ms: f(500), Tenants: n(5)}, CargaUS: &CargaOverride{P95Ms: f(250), ErrorPct: f(0.5)}}
	e := w.cargaEfectiva()
	if e.Umbrales.P95Ms != 250 || e.Umbrales.ErrorPct != 0.5 || e.Tenants != 5 || e.Registros != 100000 {
		t.Fatalf("%+v", e)
	}
	if d := (WI{}).cargaEfectiva(); d.Umbrales.P95Ms != 1000 || d.Umbrales.ErrorPct != 0 || d.Tenants != 3 || d.Registros != 100000 {
		t.Fatalf("default %+v", d)
	}
}

func TestDestinoNoLocal(t *testing.T) {
	for d, noLocal := range map[string]bool{
		"api": false, "core": false, "localhost:3000": false, "http://127.0.0.1:8080/api": false,
		"http://host.docker.internal:9000": false, "[::1]:80": false,
		"api.qa.example.com": true, "https://qa.example.com/x": true, "10.0.0.5": true,
		"172.16.4.20:5432": true, "mongodb+srv://u@cluster0.example.mongodb.net/db": true,
	} {
		if DestinoNoLocal(d) != noLocal {
			t.Errorf("%q: esperaba noLocal=%v", d, noLocal)
		}
	}
}

func TestRefinarRechazaCriteriosMalFormados(t *testing.T) {
	st, _ := preparar(t, cfgPlan)
	for _, malo := range []string{`{}`, `{"acs": ["sin clave"]}`, `{"acs": ["AC1: a", "AC1: b"]}`, `no json`} {
		f := filepath.Join(t.TempDir(), "a.json")
		escribirEn(t, f, malo)
		if _, err := Refinar(st, "123", f, ahoraFijo()); err == nil {
			t.Errorf("tendría que rechazar %s", malo)
		}
	}
}

func TestLeerConfigTomaLosDefaultsDeCargaDelRepo(t *testing.T) {
	f := filepath.Join(t.TempDir(), "h.json")
	escribirEn(t, f, `{"gates":[],"carga":{"defaults":{"p95Ms":300,"tenants":10}}}`)
	w, err := LeerConfig(f)
	if err != nil || w.CargaRepo == nil || *w.CargaRepo.P95Ms != 300 || *w.CargaRepo.Tenants != 10 {
		t.Fatalf("%+v %v", w.CargaRepo, err)
	}
}
