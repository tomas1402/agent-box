package reloj

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitClon(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimRight(string(out), "\n")
}

// worktreeSucio deja un clon con un `git worktree` colgado: un commit propio, algo en stage,
// algo modificado sin stage y un archivo nuevo.
func worktreeSucio(t *testing.T) (clon, wt string) {
	t.Helper()
	raiz, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	origen, clon, wt := filepath.Join(raiz, "origen"), filepath.Join(raiz, "clon"), filepath.Join(raiz, "wt", "7")
	escribir := func(dir, f, s string) {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(origen, 0o755)
	gitClon(t, origen, "init", "-q", "-b", "main")
	escribir(origen, "a", "1\n")
	escribir(origen, "b", "1\n")
	gitClon(t, origen, "add", ".")
	gitClon(t, origen, "commit", "-qm", "uno")
	gitClon(t, raiz, "clone", "-q", origen, clon)
	gitClon(t, clon, "worktree", "add", "-q", "-b", "feature/7", wt, "origin/main")
	escribir(wt, "a", "2\n")
	gitClon(t, wt, "commit", "-qam", "dos")
	escribir(wt, "enstage", "x\n")
	gitClon(t, wt, "add", "enstage")
	escribir(wt, "b", "2\n")
	escribir(wt, "nuevo", "x\n")
	return clon, wt
}

func TestClonPropioConservaTodo(t *testing.T) {
	clon, wt := worktreeSucio(t)
	objetos := gitClon(t, clon, "count-objects", "-v")
	sha, estado := gitClon(t, wt, "rev-parse", "HEAD"), gitClon(t, wt, "status", "--porcelain")
	w := WI{ID: "7", Worktree: wt, PRTarget: "main", Tracker: Tracker{Provider: "ninguno"}}
	if err := (ClonPropio{}).Convertir(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if Enlazado(wt) {
		t.Fatal("sigue enlazado")
	}
	// Sin el clon del que salió, el repo tiene que seguir entero.
	if err := os.Rename(clon, clon+".no"); err != nil {
		t.Fatal(err)
	}
	if g := gitClon(t, wt, "rev-parse", "HEAD"); g != sha {
		t.Fatalf("HEAD %s, quería %s", g, sha)
	}
	if g := gitClon(t, wt, "status", "--porcelain"); g != estado {
		t.Fatalf("status:\n%s\nquería:\n%s", g, estado)
	}
	if g := gitClon(t, wt, "symbolic-ref", "--short", "HEAD"); g != "feature/7" {
		t.Fatal(g)
	}
	gitClon(t, wt, "rev-parse", "origin/main")
	gitClon(t, wt, "fsck", "--full")
	gitClon(t, clon+".no", "checkout", "-q", "feature/7") // la rama ya no está tomada
	if g := gitClon(t, clon+".no", "count-objects", "-v"); g != objetos {
		t.Fatalf("escribió en el clon principal:\n%s\n%s", objetos, g)
	}
	if g := gitClon(t, wt, "for-each-ref", "--format=%(refname)"); g != "refs/heads/feature/7\nrefs/remotes/origin/main" {
		t.Fatal(g)
	}
}

func TestClonPropioFallidoNoTocaNada(t *testing.T) {
	_, wt := worktreeSucio(t)
	enlace, _ := os.ReadFile(filepath.Join(wt, ".git"))
	estado := gitClon(t, wt, "status", "--porcelain")
	gitdir := gitClon(t, wt, "rev-parse", "--git-dir")
	os.WriteFile(filepath.Join(gitdir, "MERGE_HEAD"), []byte(gitClon(t, wt, "rev-parse", "HEAD")+"\n"), 0o644)
	err := (ClonPropio{}).Convertir(context.Background(), WI{ID: "7", Worktree: wt})
	if err == nil || !strings.Contains(err.Error(), "half-done") || !strings.Contains(err.Error(), "worktree_enlazado") {
		t.Fatalf("%v", err)
	}
	os.Remove(filepath.Join(gitdir, "MERGE_HEAD"))
	if b, _ := os.ReadFile(filepath.Join(wt, ".git")); string(b) != string(enlace) {
		t.Fatal("cambió el .git")
	}
	if g := gitClon(t, wt, "status", "--porcelain"); g != estado {
		t.Fatal(g)
	}
}

// Si lo que quedó no es igual a lo que había, vuelve atrás aunque ya haya cambiado el .git.
func TestClonPropioVuelveAtrasDespuesDelCambio(t *testing.T) {
	clon, wt := worktreeSucio(t)
	gitClon(t, clon, "config", "status.showUntrackedFiles", "no") // el clon nuevo no la hereda
	enlace, _ := os.ReadFile(filepath.Join(wt, ".git"))
	err := (ClonPropio{}).Convertir(context.Background(), WI{ID: "7", Worktree: wt})
	if err == nil || !strings.Contains(err.Error(), "git status does not give the same") {
		t.Fatalf("%v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, ".git")); string(b) != string(enlace) {
		t.Fatal("no volvió el .git")
	}
	for _, f := range []string{".git.nuevo", ".git.viejo"} {
		if _, err := os.Lstat(filepath.Join(wt, f)); err == nil {
			t.Fatal("quedó " + f)
		}
	}
	gitClon(t, wt, "status")
}

func TestClonPropioCorreEnElContenedorDeLosAgentes(t *testing.T) {
	var visto []string
	falso := func(_ context.Context, _ []string, argv []string) (string, error) { visto = argv; return "", nil }
	_, wt := worktreeSucio(t)
	err := ClonPropio{Exec: falso, Contenedor: "agentes", Usuario: "agent"}.Convertir(context.Background(), WI{ID: "7", Worktree: wt, PRTarget: "main"})
	if got := strings.Join(visto[:7], " "); got != "docker exec -u agent agentes sh -c" {
		t.Fatal(got)
	}
	// El contenedor dijo que sí pero el directorio no cambió.
	if err == nil || !strings.Contains(err.Error(), "does not see the same directory") {
		t.Fatalf("%v", err)
	}
}

// En un nodo el clon principal puede ser de otro usuario: alcanza con poder leerlo.
func TestClonPropioConElClonPrincipalDeSoloLectura(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root escribe igual")
	}
	clon, wt := worktreeSucio(t)
	estado := gitClon(t, wt, "status", "--porcelain")
	exec.Command("chmod", "-R", "a-w", filepath.Join(clon, ".git")).Run()
	defer exec.Command("chmod", "-R", "u+w", filepath.Join(clon, ".git")).Run()
	if err := (ClonPropio{}).Convertir(context.Background(), WI{ID: "7", Worktree: wt, PRTarget: "main"}); err != nil {
		t.Fatal(err)
	}
	if g := gitClon(t, wt, "status", "--porcelain"); g != estado {
		t.Fatal(g)
	}
}

func TestClonPropioSinRama(t *testing.T) {
	_, wt := worktreeSucio(t)
	gitClon(t, wt, "checkout", "-q", "--detach")
	sha := gitClon(t, wt, "rev-parse", "HEAD")
	if err := (ClonPropio{}).Convertir(context.Background(), WI{ID: "7", Worktree: wt}); err != nil {
		t.Fatal(err)
	}
	if g := gitClon(t, wt, "rev-parse", "HEAD"); g != sha {
		t.Fatal(g)
	}
}
