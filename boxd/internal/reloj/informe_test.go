package reloj

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEvidenciaDistingueAC1DeAC10YPideCapturaEnUI(t *testing.T) {
	if len(deEsteAC([]string{"AC10-alta.png", "AC1-alta.png"}, "AC1")) != 1 {
		t.Fatal("AC10 no es AC1")
	}
	st, wt := preparar(t, cfgBueno)
	w, err := st.Load("123")
	if err != nil {
		t.Fatal(err)
	}
	w.Plan = &Plan{Journeys: []Journey{
		{Titulo: "AC1: el alta se ve", Clase: "funcional", Stack: []string{"front"}},
		{Titulo: "AC2: la API responde 201", Clase: "funcional", Stack: []string{"api"}},
	}}
	if cod, _ := chequearEvidenciaInforme(w); cod != "informe_sin_evidencia" {
		t.Fatal(cod)
	}
	dir := filepath.Join(wt, DirEvidencia)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "AC2-respuesta.json"), []byte(`{"ok":true}`), 0o644)
	os.WriteFile(filepath.Join(dir, "AC1-alta.json"), []byte(`{}`), 0o644)
	w.Worktree = wt
	if _, det := chequearEvidenciaInforme(w); !strings.Contains(det, "AC1:no-screenshot") {
		t.Fatal(det)
	}
	os.WriteFile(filepath.Join(dir, "AC1-alta.png"), []byte("png"), 0o644)
	if cod, det := chequearEvidenciaInforme(w); cod != "" {
		t.Fatal(cod, det)
	}
}

func TestPublicarConInformeNoSaleSinCapturaYEscribeElHTML(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	w, _ := st.Load("123")
	w.Reglas.Informe = true
	w.Tracker.Provider = "ninguno"
	nota := "Vi la pantalla de alta y el 201 de la API."
	w.Veredicto = &Veredicto{SHA: "abc123", Aprobado: true, Quien: "qa", Nota: nota}
	w.Plan = &Plan{Journeys: []Journey{
		{Titulo: "AC1: el alta se ve", Clase: "funcional", Stack: []string{"front"}},
	}}
	if err := st.Save(w); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	inf, err := Publicar(ctx, st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Git: gitAutor{}, Ahora: time.Now})
	if err != nil || inf.Codigo != "informe_sin_evidencia" || inf.Publico {
		t.Fatalf("%+v %v", inf, err)
	}
	w, _ = st.Load("123")
	if w.FallosSeguidos != 0 || w.Fase == Frenado {
		t.Fatalf("el informe no es un gate: fase=%s fallos=%d", w.Fase, w.FallosSeguidos)
	}
	os.MkdirAll(filepath.Join(wt, DirEvidencia), 0o755)
	os.WriteFile(filepath.Join(wt, DirEvidencia, "AC1-alta.png"), []byte("png"), 0o644)
	inf, err = Publicar(ctx, st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Git: gitAutor{}, Ahora: time.Now})
	if err != nil || !inf.Publico {
		t.Fatalf("%+v %v", inf, err)
	}
	b, err := os.ReadFile(filepath.Join(wt, RutaInforme))
	if err != nil || !strings.Contains(string(b), "AC1-alta.png") || !strings.Contains(string(b), nota) {
		t.Fatalf("informe: %v %s", err, b)
	}
	if !strings.Contains(string(b), `src="evidencia/AC1-alta.png"`) {
		t.Fatal("la captura tiene que resolverse desde .caja/informe.html")
	}
	if !strings.Contains(string(b), "<h1>") || strings.Contains(string(b), "font:16px") || !strings.Contains(string(b), "overflow:hidden") {
		t.Fatal("el informe sigue en la plantilla plana")
	}
}

func TestInformeJuntaElStackYSeparaLaEvidencia(t *testing.T) {
	st, wt1 := preparar(t, cfgBueno)
	wt2 := t.TempDir()
	w1, err := st.Load("123")
	if err != nil {
		t.Fatal(err)
	}
	w1.Feature = "alta"
	w1.Orden = 1
	w1.Titulo = "el saludo"
	w1.Reglas.Informe = true
	w1.Veredicto = &Veredicto{SHA: "aaa1111", Aprobado: true, Quien: "qa", Nota: "miré el saludo en la pantalla"}
	w1.Plan = &Plan{Journeys: []Journey{{Titulo: "AC1: el saludo", Clase: "funcional", Stack: []string{"front"}}}}
	if err := st.Save(w1); err != nil {
		t.Fatal(err)
	}
	w2 := w1
	w2.ID = "124"
	w2.Orden = 2
	w2.Worktree = wt2
	w2.Titulo = "el vacío"
	w2.Veredicto = &Veredicto{SHA: "bbb2222", Aprobado: true, Quien: "dev-revisor", Nota: "el nombre vacío no saluda"}
	w2.Plan = &Plan{Journeys: []Journey{{Titulo: "AC1: el vacío", Clase: "funcional", Stack: []string{"front"}}}}
	if err := st.Save(w2); err != nil {
		t.Fatal(err)
	}
	ponerPNG(t, filepath.Join(wt1, DirEvidencia, "AC1-saludo.png"), 960, 540, 0x2B, 0x66, 0xE0)
	ponerPNG(t, filepath.Join(wt2, DirEvidencia, "AC1-vacio.png"), 960, 540, 0xEE, 0x8A, 0x2B)
	inf := Informe{Gates: []GateInforme{{Nombre: "test", Exit: 0}, {Nombre: "e2e", Exit: 0}}}
	if _, err := escribirInformeHTML(st, w1, inf); err != nil {
		t.Fatal(err)
	}
	b1, err := os.ReadFile(filepath.Join(wt1, RutaInforme))
	if err != nil {
		t.Fatal(err)
	}
	s1 := string(b1)
	for _, quiero := range []string{
		"alta", "el saludo", "el vacío", "AC1-saludo.png", "AC1-vacio.png",
		"miré el saludo en la pantalla", "el nombre vacío no saluda",
		"overflow:hidden", `id="p0a0"`, `id="p1a0"`,
	} {
		if !strings.Contains(s1, quiero) {
			t.Fatalf("falta %q", quiero)
		}
	}
	if strings.Contains(s1, `src="evidencia/AC1-vacio.png"`) {
		t.Fatal("la evidencia del otro PR no puede colgarse de la carpeta de este")
	}
	b2, err := os.ReadFile(filepath.Join(wt2, RutaInforme))
	if err != nil || !strings.Contains(string(b2), "AC1-saludo.png") || !strings.Contains(string(b2), ">this one<") {
		t.Fatalf("el otro PR no tiene su tablero: %v", err)
	}
	if os.Getenv("INFORME_PREVIEW") != "" {
		raiz := "/tmp/informe-preview/stack"
		os.RemoveAll(raiz)
		copiar(t, filepath.Join(wt1, DirEvidencia, "AC1-saludo.png"), filepath.Join(raiz, "a", DirEvidencia, "AC1-saludo.png"))
		copiar(t, filepath.Join(wt2, DirEvidencia, "AC1-vacio.png"), filepath.Join(raiz, "b", ".caja", "evidencia", "AC1-vacio.png"))
		html := strings.ReplaceAll(s1, rutaDesdeInforme(wt1, wt2, "AC1-vacio.png"), "../../b/.caja/evidencia/AC1-vacio.png")
		if err := os.MkdirAll(filepath.Join(raiz, "a", ".caja"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(raiz, "a", ".caja", "informe.html"), []byte(html), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

type gitAutor struct{ gitFalso }

func (gitAutor) Autor(context.Context, string) (string, string, bool) {
	return "Dev Trucho", "dev@ejemplo.test", true
}
func (gitAutor) Head(context.Context, string) string { return "abc123" }

func TestVeredictoDelAutorNoEntra(t *testing.T) {
	st, _ := preparar(t, cfgBueno)
	w, _ := st.Load("123")
	w.Reglas.Veredicto = true
	st.Save(w)
	g := gitAutor{}
	if _, err := AnotarVeredicto(context.Background(), st, g, "123", true, "Dev Trucho", "me lo revisé yo mismo y está bien", time.Now()); err == nil || err.(*Error).Codigo != "veredicto_autor" {
		t.Fatal(err)
	}
	if _, err := AnotarVeredicto(context.Background(), st, g, "123", true, "qa", "miré el alta y el rechazo", time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestEnsayoVerdeSueltaElFrenado(t *testing.T) {
	cfg := strings.Replace(cfgBueno, `"provider": "azure"`, `"provider": "ninguno"`, 1)
	st, _ := preparar(t, cfg)
	w, err := st.Load("123")
	if err != nil {
		t.Fatal(err)
	}
	w.Fase = Frenado
	w.FallosSeguidos = 2
	w.UltimoGate = "informe"
	if err := st.Save(w); err != nil {
		t.Fatal(err)
	}
	run := &cuenta{fn: func(dir string) {
		os.MkdirAll(filepath.Join(dir, "e2e"), 0o755)
		os.WriteFile(filepath.Join(dir, "e2e", "report.json"), []byte("ok"), 0o644)
	}}
	inf, err := Publicar(context.Background(), st, "123", Opciones{
		Aplicar: true, Ensayo: true, Perfil: PerfilPorDefecto(), Runner: run, Sonda: SondaVacia{}, Git: gitFalso{}, Ahora: time.Now,
	})
	if err != nil || inf.Codigo != "ensayo_verde" || inf.Publico || inf.Fase != Trabajando {
		t.Fatalf("%+v %v", inf, err)
	}
	w, _ = st.Load("123")
	if w.Fase != Trabajando || w.FallosSeguidos != 0 || w.UltimoGate != "" {
		t.Fatalf("fase=%s fallos=%d gate=%s", w.Fase, w.FallosSeguidos, w.UltimoGate)
	}
}

func copiar(t *testing.T, desde, hasta string) {
	t.Helper()
	b, err := os.ReadFile(desde)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(hasta), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hasta, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func llenar(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	b := img.Bounds()
	if x0 < b.Min.X {
		x0 = b.Min.X
	}
	if y0 < b.Min.Y {
		y0 = b.Min.Y
	}
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

func ponerPNG(t *testing.T, path string, w, h int, r, g, b uint8) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	acento := color.RGBA{R: r, G: g, B: b, A: 255}
	tinta := color.RGBA{14, 26, 45, 255}
	porcelana := color.RGBA{228, 233, 240, 255}
	llenar(img, 0, 0, w, h, color.RGBA{255, 255, 255, 255})
	llenar(img, 0, 0, w, 64, tinta)
	llenar(img, 28, 22, 168, 42, acento)
	llenar(img, 0, 64, 210, h, porcelana)
	llenar(img, 28, 92, 168, 116, color.RGBA{255, 255, 255, 255})
	llenar(img, 28, 132, 168, 156, acento)
	llenar(img, 248, 96, w-36, 250, porcelana)
	llenar(img, 272, 128, 520, 168, acento)
	llenar(img, 248, 278, w-36, h-36, color.RGBA{244, 247, 251, 255})
	llenar(img, 272, 310, 360, 338, tinta)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestCommitEnMainNoEscondeSinTests(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Dev Trucho", "GIT_AUTHOR_EMAIL=dev@ejemplo.test",
			"GIT_COMMITTER_NAME=Dev Trucho", "GIT_COMMITTER_EMAIL=dev@ejemplo.test")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	git("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	git("commit", "-m", "base")
	base := (GitCLI{}).Head(context.Background(), dir)
	if base == "" {
		t.Fatal("sin base")
	}
	if err := os.WriteFile(filepath.Join(dir, "alta.js"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "alta.js")
	git("commit", "-m", "solo codigo")
	w := WI{Worktree: dir, PRTarget: "main", BaseSHA: base, Reglas: Reglas{TestsConCodigo: true}}
	if cod, _ := chequearReglas(context.Background(), w, GitCLI{}, time.Now(), nil); cod != "sin_tests" {
		t.Fatal(cod)
	}
	if err := os.WriteFile(filepath.Join(dir, "alta.test.js"), []byte("t\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "alta.test.js")
	git("commit", "-m", "con test")
	if cod, _ := chequearReglas(context.Background(), w, GitCLI{}, time.Now(), nil); cod != "" {
		t.Fatal(cod)
	}
}
