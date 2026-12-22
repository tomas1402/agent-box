package reloj

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cfgUrgente = `{
  "gates":[{"name":"lint","cmd":"true","hard":true},{"name":"suite","cmd":"mkdir -p test-results && echo ok > test-results/e2e.txt && touch corrio-suite","hard":true}],
  "e2e":{"artifact":"test-results/e2e.txt"},
  "prTarget":"qa","branchPrefix":"fix/",
  "reglas":{"planE2E":true,"informe":true},
  "urgente":{"gates":["lint"],"repro":{"name":"repro","cmd":"test -f arreglado"},"excluir":["facturador"]},
  "tracker":{"provider":"azure","repo":"r","orgUrl":"https://dev.azure.com/o"}}`

type gitUrgente struct{ tocados []string }

func (g *gitUrgente) Tocados(context.Context, string, string) ([]string, error) {
	return g.tocados, nil
}
func (g *gitUrgente) Commiteados(context.Context, WI) ([]string, error) { return g.tocados, nil }
func (g *gitUrgente) Autor(context.Context, string) (string, string, bool) {
	return "autora", "autora@example.com", true
}
func (g *gitUrgente) Head(context.Context, string) string {
	return "abcdef1234567890abcdef1234567890abcdef12"
}
func (g *gitUrgente) Rama(context.Context, string) string { return "fix/123" }

func urgente(t *testing.T) (Store, string, *gitUrgente, func(*Registro, bool) Informe) {
	t.Helper()
	raiz := t.TempDir()
	wt := filepath.Join(raiz, "wt")
	conf := filepath.Join(raiz, "harness.json")
	_ = os.MkdirAll(wt, 0o755)
	if err := os.WriteFile(conf, []byte(cfgUrgente), 0o644); err != nil {
		t.Fatal(err)
	}
	st := Store{Dir: filepath.Join(raiz, "estado")}
	if _, err := Alta(st, "123", wt, conf, "", PerfilPorDefecto(), ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	if err := HacerUrgente(st, "123", conf); err != nil {
		t.Fatal(err)
	}
	g := &gitUrgente{tocados: []string{"src/precio.ts", "src/precio.spec.ts"}}
	return st, wt, g, func(reg *Registro, urg bool) Informe {
		inf, err := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(),
			Runner: Bash{}, Mem: &memFake{}, Sonda: SondaVacia{}, Salida: reg, Git: g, Urgente: urg})
		if err != nil {
			t.Fatal(err)
		}
		return inf
	}
}

func verRojo(t *testing.T, st Store, g Git) {
	t.Helper()
	if _, err := Paso(context.Background(), st, "123", "repro", Bash{}, g, ahoraFijo()); err != nil {
		t.Fatal(err)
	}
}

func TestUrgenteAbreBorradorSinSuiteYPublicarLoCompleta(t *testing.T) {
	st, wt, g, pub := urgente(t)
	verRojo(t, st, g)
	_ = os.WriteFile(filepath.Join(wt, "arreglado"), nil, 0o644)

	reg := &Registro{}
	inf := pub(reg, true)
	if inf.Codigo != "borrador_abierto" || inf.Publico || inf.Fase == Listo || inf.PR == "" {
		t.Fatalf("%+v", inf)
	}
	if llamadasCon(reg, "--draft true") != 1 || llamadasCon(reg, "git push") != 1 || llamadasCon(reg, "work-item update") != 0 {
		t.Fatalf("%v", reg.Llamadas)
	}
	if _, err := os.Stat(filepath.Join(wt, "corrio-suite")); err == nil {
		t.Fatal("la suite completa no va antes del borrador")
	}
	w, _ := st.Load("123")
	if Terminado(w.Fase) || w.Comentado != "" || w.Adjuntado != "" {
		t.Fatalf("el borrador no termina nada: %+v", w)
	}

	const borrador = `[{"pullRequestId": 7, "status": "active", "isDraft": true, "repository": {"webUrl": "https://dev.azure.com/o/p/_git/r"}}]`
	// Sin la revisión de otro, el PR sigue en borrador.
	reg = &Registro{PRs: borrador}
	if inf := pub(reg, false); inf.Codigo != "sin_veredicto" || len(reg.Llamadas) != 0 {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
	if _, err := AnotarVeredicto(context.Background(), st, g, "123", true, "revisor", "miré el cálculo y su test", ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	inf = pub(reg, false)
	if !inf.Publico || inf.Fase != Listo {
		t.Fatalf("%+v", inf)
	}
	if _, err := os.Stat(filepath.Join(wt, "corrio-suite")); err != nil {
		t.Fatal("publicar corre todos los gates duros")
	}
	if llamadasCon(reg, "pr update --id 7 --draft false") != 1 || llamadasCon(reg, "pr create") != 0 || llamadasCon(reg, "work-item update") != 1 {
		t.Fatalf("%v", reg.Llamadas)
	}
}

func TestUrgenteExigeHaberVistoElRojo(t *testing.T) {
	st, wt, g, pub := urgente(t)
	_ = os.WriteFile(filepath.Join(wt, "arreglado"), nil, 0o644)
	verRojo(t, st, g) // ya está arreglado: pasa en verde y no cuenta
	for _, urg := range []bool{true, false} {
		if inf := pub(&Registro{}, urg); inf.Codigo != "sin_rojo" {
			t.Fatalf("urgente=%v %+v", urg, inf)
		}
	}
	// Un rojo sin ningún test tocado no reproduce nada.
	_ = os.Remove(filepath.Join(wt, "arreglado"))
	g.tocados = []string{"src/precio.ts"}
	verRojo(t, st, g)
	if w, _ := st.Load("123"); w.Urgente.RojoTS != "" {
		t.Fatal("rojo sin test")
	}
}

func TestUrgenteNoVaConAreasSensibles(t *testing.T) {
	st, _, g, pub := urgente(t)
	verRojo(t, st, g)
	for _, r := range []string{"src/modules/auth/x.ts", "src/LoginModal.tsx", "db/migrations/1.ts", "src/user.schema.ts",
		"api/PaymentController.cs", "src/tenant/a.ts", "sql/x.sql", "src/facturador/a.ts"} {
		g.tocados = []string{r, "src/a.spec.ts"}
		reg := &Registro{}
		if inf := pub(reg, true); inf.Codigo != "urgente_excluido" || !strings.Contains(inf.Detalle, r) || len(reg.Llamadas) != 0 {
			t.Fatalf("%s: %+v", r, inf)
		}
	}
	for _, r := range []string{"src/precio.ts", "src/guardar-pedido.ts", "docs/a.md"} {
		if a := areaSensible(r, nil); a != "" {
			t.Fatalf("%s cayó por %s", r, a)
		}
	}
}

func TestUrgenteNoEmpujaSobreUnPRYaListoParaMergear(t *testing.T) {
	st, wt, g, pub := urgente(t)
	verRojo(t, st, g)
	_ = os.WriteFile(filepath.Join(wt, "arreglado"), nil, 0o644)
	reg := &Registro{PRs: `[{"pullRequestId": 7, "status": "active", "isDraft": false}]`}
	if inf := pub(reg, true); inf.Codigo != "pr_abierto" || llamadasCon(reg, "git push") != 0 {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
}

func TestUrgenteEnRojoNoSaleYConciliarNoLoDaPorListo(t *testing.T) {
	st, wt, g, pub := urgente(t)
	verRojo(t, st, g)
	reg := &Registro{}
	if inf := pub(reg, true); inf.Codigo != "gates_rojos" || len(reg.Llamadas) != 0 {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
	_ = os.WriteFile(filepath.Join(wt, "arreglado"), nil, 0o644)
	if inf := pub(&Registro{FallarEn: "push"}, true); inf.Codigo != "push" {
		t.Fatalf("%+v", inf)
	}
	reg = &Registro{PRs: `[{"pullRequestId": 7, "status": "active", "isDraft": true}]`}
	if _, _, err := Conciliar(context.Background(), st, "123", reg, g, true, ahoraFijo()); err == nil {
		t.Fatal("un borrador no se concilia a listo")
	}
}

func TestConciliarNoDaPorListoUnBorradorConLaSuiteVerde(t *testing.T) {
	st, wt, g, pub := urgente(t)
	verRojo(t, st, g)
	_ = os.WriteFile(filepath.Join(wt, "arreglado"), nil, 0o644)
	if _, err := AnotarVeredicto(context.Background(), st, g, "123", true, "revisor", "miré el cálculo y su test", ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	const borrador = `[{"pullRequestId": 7, "status": "active", "isDraft": true}]`
	if inf := pub(&Registro{PRs: borrador, FallarEn: "wi"}, false); inf.Codigo != "wi" {
		t.Fatalf("%+v", inf)
	}
	// Con repo de boxd la corrida anota el commit que certificó.
	w, _ := st.Load("123")
	w.Corrida.SHA = g.Head(context.Background(), wt)
	if err := st.Save(w); err != nil {
		t.Fatal(err)
	}
	_, _, err := Conciliar(context.Background(), st, "123", &Registro{PRs: borrador}, g, true, ahoraFijo())
	if e, ok := err.(*Error); !ok || e.Codigo != "pr_borrador" {
		t.Fatalf("%v", err)
	}
}

func TestUrgenteSinDeclararSeNiega(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	conf := filepath.Join(filepath.Dir(wt), "harness.json")
	if err := HacerUrgente(st, "123", conf); err == nil {
		t.Fatal("el harness no declara urgente")
	}
	inf, err := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Mem: &memFake{}, Sonda: SondaVacia{}, Salida: &Registro{}, Urgente: true})
	if err != nil || inf.Codigo != "no_urgente" {
		t.Fatalf("%+v %v", inf, err)
	}
	for _, malo := range []string{`{"gates":["x"],"repro":{"name":"r","cmd":"c"}}`, `{"gates":["lint"]}`, `{"gates":["lint"],"repro":{"name":"lint","cmd":"c"}}`} {
		p := filepath.Join(t.TempDir(), "h.json")
		_ = os.WriteFile(p, []byte(`{"gates":[{"name":"lint","cmd":"true","hard":true}],"urgente":`+malo+`}`), 0o644)
		if _, _, err := LeerUrgente(p); err == nil {
			t.Fatalf("tenía que rechazar %s", malo)
		}
	}
}

func TestBorradorEnGitHub(t *testing.T) {
	w := WI{ID: "9", PRTarget: "main", Tracker: Tracker{Provider: "github", Repo: "a/b"}}
	if s := strings.Join(github{}.PRBorrador(w, "r", "t", "d"), " "); !strings.HasSuffix(s, "--draft") {
		t.Fatal(s)
	}
	c := github{}.SacarBorrador(w, "https://github.com/a/b/pull/42", "d")
	if len(c) != 2 || strings.Join(c[1], " ") != "gh pr ready 42 --repo a/b" {
		t.Fatalf("%v", c)
	}
}

// Con la entrega real, el borrador empuja el commit fijado, y no sale si la caja lo mueve
// mientras corren los gates cortos. El área sensible se mira en lo commiteado.
func TestUrgenteSaleConElCommitFijado(t *testing.T) {
	cfg := strings.Replace(cfgUrgente, `"repo":"r","orgUrl":"https://dev.azure.com/o"`, `"repo": "repo-demo"`, 1)
	cfg = strings.Replace(cfg, "test -f arreglado", "test -f src/arreglado.ts", 1)
	st, wt, _ := cajaConClon(t, cfg)
	if err := HacerUrgente(st, "123", filepath.Join(filepath.Dir(wt), "harness.json")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	git := GitCLI{Store: st}
	commitear(t, wt, "src/precio.spec.ts", "test que reproduce")
	verRojo(t, st, git)
	sha := commitear(t, wt, "src/arreglado.ts", "arreglo")
	pub := func(r Runner, reg *Registro) Informe {
		inf, err := Publicar(ctx, st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: r,
			Sonda: SondaVacia{}, Salida: reg, Git: git, Entrega: Entrega{Store: st}, Urgente: true})
		if err != nil {
			t.Fatal(err)
		}
		return inf
	}
	reg := &Registro{}
	if inf := pub(Bash{}, reg); inf.Codigo != "borrador_abierto" {
		t.Fatalf("%+v", inf)
	}
	if llamadasCon(reg, sha+":refs/heads/fix/123") != 1 || llamadasCon(reg, "--draft true") != 1 {
		t.Fatalf("%v", reg.Llamadas)
	}
	reg = &Registro{}
	n := 0
	mueve := &cuenta{fn: func(dir string) {
		if n++; n == 1 {
			commitear(t, dir, "src/colado.ts", "colado durante los gates")
		}
	}}
	if inf := pub(mueve, reg); inf.Codigo != "sha_cambio" || len(reg.Llamadas) != 0 {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
	commitear(t, wt, "src/auth/x.ts", "toca autenticacion")
	reg = &Registro{}
	if inf := pub(Bash{}, reg); inf.Codigo != "urgente_excluido" || len(reg.Llamadas) != 0 {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
}
