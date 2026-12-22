package reloj

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExcluirCajaYTocadosIgnoranLaCaja(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sin git")
	}
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "a@b"}, {"config", "user.name", "a"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	os.MkdirAll(filepath.Join(dir, ".caja", "evidencia"), 0o755)
	os.WriteFile(filepath.Join(dir, ".caja", "evidencia", "AC1.png"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "app.go"), []byte("package x"), 0o644)
	ctx := context.Background()

	tocados, err := GitCLI{}.Tocados(ctx, dir, "")
	if err != nil || strings.Join(tocados, ",") != "app.go" {
		t.Fatalf("tocados = %v, %v; .caja/ no es trabajo de la rama", tocados, err)
	}
	if err := ExcluirCaja(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if err := ExcluirCaja(ctx, dir); err != nil { // idempotente
		t.Fatal(err)
	}
	ex, _ := os.ReadFile(filepath.Join(dir, ".git", "info", "exclude"))
	if strings.Count(string(ex), ".caja/") != 1 {
		t.Fatalf("exclude = %q", ex)
	}
	out, _ := exec.Command("git", "-C", dir, "status", "--porcelain", "--untracked-files=all").Output()
	if strings.Contains(string(out), ".caja") {
		t.Fatalf("git status sigue viendo .caja: %s", out)
	}
}
