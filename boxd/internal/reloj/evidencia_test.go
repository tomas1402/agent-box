package reloj

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const reporteJest = `{"numTotalTests":2,"numPassedTests":2,"numFailedTests":0,"numPendingTests":0,"numTodoTests":0,"numFailedTestSuites":0,` +
	`"testResults":[{"name":"/x/e2e/a.spec.ts","assertionResults":[` +
	`{"title":"AC1: el usuario ve sus pedidos","status":"passed"},{"title":"AC2: no ve los de otro tenant","status":"passed"}]}]}`

func cfgConReporte(reporte string) string {
	cmd, _ := json.Marshal("mkdir -p e2e && printf '%s' '" + reporte + "' > e2e/report.json")
	return `{
  "gates": [{"name": "test", "cmd": ` + string(cmd) + `, "hard": true}],
  "e2e": {"artifact": "e2e/report.json"},
  "prTarget": "main", "branchPrefix": "feature/",
  "tracker": {"provider": "azure", "repo": "repo-demo", "orgUrl": "https://dev.azure.com/org"}
}`
}

func conPlan(t *testing.T, st Store, historial map[string]*HistAC) {
	t.Helper()
	w, _ := st.Load("123")
	w.Plan = &Plan{Journeys: []Journey{{Titulo: "AC1: el usuario ve sus pedidos"}, {Titulo: "AC2: no ve los de otro tenant"}}}
	w.Historial = historial
	if err := st.Save(w); err != nil {
		t.Fatal(err)
	}
}

func TestPublicarAdjuntaElReporteYComentaTablaPorAC(t *testing.T) {
	st, _ := preparar(t, cfgConReporte(reporteJest))
	conPlan(t, st, map[string]*HistAC{"AC1": {Rojo: true}})
	reg := &Registro{}
	inf := publicarCon(t, st, reg, nil)
	if !inf.Publico {
		t.Fatalf("%+v", inf)
	}
	var orden []string
	for _, l := range reg.Llamadas {
		j := strings.Join(l, " ")
		switch {
		case strings.Contains(j, "attachments?fileName=evidencia-123-"):
			orden = append(orden, "subir")
		case strings.Contains(j, "PATCH") && strings.Contains(j, "AttachedFile"):
			orden = append(orden, "vincular")
		case strings.Contains(j, "--discussion"):
			orden = append(orden, "comentar")
		}
	}
	if strings.Join(orden, ",") != "subir,vincular,comentar" {
		t.Fatalf("orden %v en %v", orden, reg.Llamadas)
	}
	var txt string
	for _, l := range reg.Llamadas {
		for i, a := range l {
			if a == "--discussion" {
				txt = l[i+1]
			}
		}
	}
	// Las dos frases son contrato: herramientas de afuera las buscan en el comentario.
	if !strings.Contains(txt, "Reloj 123: gates en verde") || !strings.Contains(txt, "E2E: 2 pasaron, ninguno salteado") {
		t.Fatalf("frases rotas: %s", txt)
	}
	for _, quiero := range []string{
		"<th>AC</th><th>Journey</th><th>Rojo inicial</th><th>Verde final</th>",
		"<td>AC1</td><td>AC1: el usuario ve sus pedidos</td><td>sí</td><td>sí</td>",
		"<td>AC2</td><td>AC2: no ve los de otro tenant</td><td>no</td><td>sí</td>",
	} {
		if !strings.Contains(txt, quiero) {
			t.Fatalf("falta %q en %s", quiero, txt)
		}
	}
}

func TestPublicarSinPlanNoLlevaTabla(t *testing.T) {
	st, _ := preparar(t, cfgConReporte(reporteJest))
	reg := &Registro{}
	publicarCon(t, st, reg, nil)
	for _, l := range reg.Llamadas {
		if strings.Contains(strings.Join(l, " "), "<table>") {
			t.Fatal("sin plan no hay tabla")
		}
	}
}

func TestAdjuntoQueFallaFrenaYElReintentoNoDuplicaElComentario(t *testing.T) {
	st, _ := preparar(t, cfgConReporte(reporteJest))
	reg := &Registro{FallarEn: "adjunto"}
	inf := publicarCon(t, st, reg, nil)
	if inf.Codigo != "adjunto" || inf.Fase != Frenado {
		t.Fatalf("%+v", inf)
	}
	if llamadasCon(reg, "--discussion") != 0 {
		t.Fatal("si el adjunto falla no se comenta")
	}
}

func TestPayloadVinculoEsJSONPatchDeAttachedFile(t *testing.T) {
	var ops []struct {
		Op    string `json:"op"`
		Path  string `json:"path"`
		Value struct {
			Rel  string            `json:"rel"`
			URL  string            `json:"url"`
			Attr map[string]string `json:"attributes"`
		} `json:"value"`
	}
	if err := json.Unmarshal([]byte(PayloadVinculo("https://x/adj/1", "r.json")), &ops); err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 || ops[0].Op != "add" || ops[0].Path != "/relations/-" || ops[0].Value.Rel != "AttachedFile" ||
		ops[0].Value.URL != "https://x/adj/1" || ops[0].Value.Attr["name"] != "r.json" {
		t.Fatalf("%+v", ops)
	}
}

func TestAzureSinOrgURLNoAdjunta(t *testing.T) {
	w := WI{ID: "1", Tracker: Tracker{Provider: "azure", Repo: "r"}}
	if (azure{}).AdjuntoSubir(w, "n", "/f") != nil || (azure{}).AdjuntoVincular(w, "u", "n") != nil {
		t.Fatal("sin orgUrl no hay uri completa")
	}
}

func TestResultadosYEstadoPorACConPlaywright(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/pw.json"
	pw := `{"stats":{"expected":1,"unexpected":1},"suites":[{"specs":[{"title":"AC1: ok","ok":true,"tests":[{"status":"expected"}]}],` +
		`"suites":[{"specs":[{"title":"AC2: falla","ok":false,"tests":[{"status":"unexpected"}]}]}]}]}`
	if err := writeFile(p, pw); err != nil {
		t.Fatal(err)
	}
	m := estadoPorAC(resultadosDe(p))
	if m["AC1"] != "passed" || m["AC2"] != "failed" {
		t.Fatalf("%v", m)
	}
}

func writeFile(p, s string) error { return os.WriteFile(p, []byte(s), 0o644) }
