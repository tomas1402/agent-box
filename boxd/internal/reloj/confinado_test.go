package reloj

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfinadoNoSigueEnlacesEnNingunTramo(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	raiz := filepath.Join(base, "wt")
	afuera := filepath.Join(base, "afuera")
	os.MkdirAll(filepath.Join(raiz, "dir", "sub"), 0o755)
	os.MkdirAll(afuera, 0o755)
	secreto := filepath.Join(afuera, "secreto")
	os.WriteFile(secreto, []byte("del host"), 0o600)
	os.WriteFile(filepath.Join(raiz, "dir", "sub", "ok.txt"), []byte("hola"), 0o644)
	os.Symlink(secreto, filepath.Join(raiz, "enlace"))         // el archivo final es un enlace
	os.Symlink(afuera, filepath.Join(raiz, "dir", "puente"))   // un tramo intermedio es un enlace
	os.Symlink(afuera, filepath.Join(raiz, "dir", "sub", "d")) // directorio enlazado
	r, err := abrirRaiz(raiz)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Cerrar()
	if b, err := r.Leer("dir/sub/ok.txt", 100); err != nil || string(b) != "hola" {
		t.Fatalf("%q %v", b, err)
	}
	for _, rel := range []string{"enlace", "dir/puente/secreto", "dir/sub/d/secreto", "../afuera/secreto", "/etc/hosts", "dir/../../afuera/secreto"} {
		if b, err := r.Leer(rel, 100); err == nil {
			t.Fatalf("Leer(%q) devolvió %q", rel, b)
		}
		if _, err := r.Stat(rel); err == nil {
			t.Fatalf("Stat(%q) tenía que fallar", rel)
		}
	}
	if _, err := r.Leer("dir/puente/secreto", 100); !errors.Is(err, errEnlace) {
		t.Fatalf("el motivo tiene que ser el enlace: %v", err)
	}
	// Escribir a través de un tramo enlazado no toca el host.
	if err := r.Escribir("dir/puente/pisado", []byte("x"), 0o644); err == nil {
		t.Fatal("escribir por un enlace tenía que fallar")
	}
	if _, err := os.Stat(filepath.Join(afuera, "pisado")); err == nil {
		t.Fatal("se escribió fuera de la raíz")
	}
	// Escribir sobre un enlace lo reemplaza; el destino queda intacto.
	if err := r.Escribir("enlace", []byte("nuevo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(secreto); string(b) != "del host" {
		t.Fatalf("se pisó el archivo del host: %q", b)
	}
	if st, _ := os.Lstat(filepath.Join(raiz, "enlace")); st.Mode()&os.ModeSymlink != 0 {
		t.Fatal("el enlace tenía que quedar reemplazado por un archivo")
	}
	// Crear no pisa nada que exista, ni un enlace colgado.
	os.Symlink(filepath.Join(afuera, "no-existe"), filepath.Join(raiz, "colgado"))
	if err := r.Crear("colgado", []byte("x"), 0o644); err == nil {
		t.Fatal("crear sobre un enlace colgado tenía que fallar")
	}
	if _, err := os.Stat(filepath.Join(afuera, "no-existe")); err == nil {
		t.Fatal("se creó un archivo fuera de la raíz")
	}
	// BorrarArbol borra el enlace, no lo que apunta.
	os.WriteFile(filepath.Join(afuera, "queda"), []byte("x"), 0o644)
	if err := r.BorrarArbol("dir"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(raiz, "dir")); err == nil {
		t.Fatal("dir tenía que borrarse")
	}
	for _, f := range []string{"queda", "secreto"} {
		if _, err := os.Stat(filepath.Join(afuera, f)); err != nil {
			t.Fatalf("se borró %s de afuera", f)
		}
	}
	// No quedan temporales.
	ents, _ := os.ReadDir(raiz)
	for _, e := range ents {
		if len(e.Name()) > 6 && e.Name()[:6] == ".boxd-" {
			t.Fatalf("quedó un temporal: %s", e.Name())
		}
	}
}

func TestLeerArtefactoConfinaALaRaizConocida(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	wt := filepath.Join(base, "wt")
	os.MkdirAll(filepath.Join(wt, "e2e"), 0o755)
	host := filepath.Join(base, "host.json")
	os.WriteFile(host, []byte(`{"ok":true,"pasos":[{"ok":true}]}`), 0o644)
	os.Symlink(host, filepath.Join(wt, "e2e", "report.json"))
	registrarRaiz(wt)
	if _, err := leerArtefacto(filepath.Join(wt, "e2e", "report.json")); err == nil {
		t.Fatal("un reporte que es un enlace hacia afuera no se lee")
	}
	if _, err := statArtefacto(filepath.Join(wt, "e2e", "report.json")); err == nil {
		t.Fatal("ni cuenta como archivo")
	}
	if journeyPasoOk(filepath.Join(wt, "e2e", "report.json")) || esReporteConocido(filepath.Join(wt, "e2e", "report.json")) {
		t.Fatal("el reporte enlazado no puede dar verde")
	}
	// Un archivo del operador, fuera de cualquier worktree, se lee normal.
	if b, err := leerArtefacto(host); err != nil || len(b) == 0 {
		t.Fatal(err)
	}
}

func TestInformeNoLeeNiPisaArchivosDelHostPorEnlaces(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	base := filepath.Dir(wt)
	secreto := filepath.Join(base, "secreto.txt")
	os.WriteFile(secreto, []byte("CLAVE-DEL-HOST"), 0o600)
	victima := filepath.Join(base, "victima.html")
	os.WriteFile(victima, []byte("intacto"), 0o644)
	// La evidencia de AC1 es un enlace a un archivo del host, y hay una carpeta enlazada.
	os.MkdirAll(filepath.Join(wt, DirEvidencia), 0o755)
	os.Symlink(secreto, filepath.Join(wt, DirEvidencia, "AC1-respuesta.json"))
	os.Symlink(base, filepath.Join(wt, DirEvidencia, "carpeta"))
	if lista, err := listarEvidencia(wt); err != nil || len(lista) != 0 {
		t.Fatalf("un enlace no es evidencia: %v %v", lista, err)
	}
	w, _ := st.Load("123")
	w.Reglas.Informe = true
	w.Plan = &Plan{Journeys: []Journey{{Titulo: "AC1: responde", Clase: "funcional", Stack: []string{"api"}}}}
	if cod, _ := chequearEvidenciaInforme(w); cod != "informe_sin_evidencia" {
		t.Fatalf("la evidencia enlazada no cuenta: %q", cod)
	}
	// Con evidencia real, el informe se escribe; si informe.html es un enlace, no se pisa el destino.
	os.Remove(filepath.Join(wt, DirEvidencia, "AC1-respuesta.json"))
	os.WriteFile(filepath.Join(wt, DirEvidencia, "AC1-respuesta.json"), []byte(`{"ok":true}`), 0o644)
	os.Symlink(victima, filepath.Join(wt, RutaInforme))
	if err := volcarInforme(w, []piezaInforme{{w: w}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victima); string(b) != "intacto" {
		t.Fatalf("el informe pisó un archivo del host: %.40q", b)
	}
	b, _ := os.ReadFile(filepath.Join(wt, RutaInforme))
	if len(b) == 0 || strings.Contains(string(b), "CLAVE-DEL-HOST") {
		t.Fatal("el informe tiene que quedar en el worktree y sin contenido del host")
	}
	// Con .caja entera enlazada hacia afuera, no se escribe nada.
	os.RemoveAll(filepath.Join(wt, ".caja"))
	afuera := filepath.Join(base, "afuera")
	os.MkdirAll(afuera, 0o755)
	os.Symlink(afuera, filepath.Join(wt, ".caja"))
	if err := volcarInforme(w, []piezaInforme{{w: w}}); err == nil {
		t.Fatal("con .caja enlazada tenía que fallar")
	}
	if ents, _ := os.ReadDir(afuera); len(ents) != 0 {
		t.Fatalf("se escribió fuera del worktree: %v", ents)
	}
}

func TestE2EEnlazadoNoEsEvidencia(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	host := filepath.Join(filepath.Dir(wt), "verde.json")
	os.WriteFile(host, []byte(`{"ok":true,"pasos":[{"ok":true}]}`), 0o644)
	os.MkdirAll(filepath.Join(wt, "e2e"), 0o755)
	os.Symlink(host, filepath.Join(wt, "e2e", "report.json"))
	w, _ := st.Load("123")
	if _, cod := chequearE2E(w, time.Now().Add(-time.Hour)); cod != "e2e_ausente" {
		t.Fatalf("%q", cod)
	}
	// Tampoco con el directorio e2e enlazado.
	os.RemoveAll(filepath.Join(wt, "e2e"))
	os.Symlink(filepath.Dir(host), filepath.Join(wt, "e2e"))
	os.Rename(host, filepath.Join(filepath.Dir(host), "report.json"))
	if _, cod := chequearE2E(w, time.Now().Add(-time.Hour)); cod != "e2e_ausente" {
		t.Fatalf("directorio enlazado: %q", cod)
	}
}
