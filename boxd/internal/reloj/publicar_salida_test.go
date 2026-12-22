package reloj

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func publicarCon(t *testing.T, st Store, reg *Registro, g Git) Informe {
	t.Helper()
	inf, err := Publicar(context.Background(), st, "123", Opciones{
		Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Mem: &memFake{}, Sonda: SondaVacia{}, Salida: reg, Git: g,
	})
	if err != nil {
		t.Fatal(err)
	}
	return inf
}

func llamadasCon(reg *Registro, s string) int {
	n := 0
	for _, l := range reg.Llamadas {
		if strings.Contains(strings.Join(l, " "), s) {
			n++
		}
	}
	return n
}

func TestPushQueFallaFrenaConDetalleSinPRNiComentario(t *testing.T) {
	st, _ := preparar(t, cfgBueno)
	reg := &Registro{FallarEn: "push"}
	inf := publicarCon(t, st, reg, nil)
	if inf.Codigo != "push" || inf.Fase != Frenado || !strings.Contains(inf.Detalle, "non-fast-forward") {
		t.Fatalf("%+v", inf)
	}
	if len(reg.Llamadas) != 1 {
		t.Fatalf("despues de un push rechazado no se busca PR ni se comenta: %v", reg.Llamadas)
	}
	w, _ := st.Load("123")
	ult := w.Eventos[len(w.Eventos)-1]
	for _, e := range w.Eventos {
		if e.Que == "salida" {
			ult = e
		}
	}
	if ult.Que != "salida" || ult.Valor != "push" || !strings.Contains(ult.Detalle, "non-fast-forward") {
		t.Fatalf("el motivo tiene que quedar en los eventos: %+v", w.Eventos)
	}
}

func TestPRAbiertoSeReusa(t *testing.T) {
	st, _ := preparar(t, cfgBueno)
	reg := &Registro{PRs: `[{"pullRequestId": 1136, "status": "active", "repository": {"webUrl": "https://dev.azure.com/o/p/_git/r"}}]`}
	inf := publicarCon(t, st, reg, nil)
	if !inf.Publico || inf.Fase != Listo {
		t.Fatalf("%+v", inf)
	}
	if llamadasCon(reg, "pr create") != 0 || llamadasCon(reg, "git push") != 1 || llamadasCon(reg, "work-item update") != 1 {
		t.Fatalf("llamadas %v", reg.Llamadas)
	}
	w, _ := st.Load("123")
	if w.PR != "https://dev.azure.com/o/p/_git/r/pullrequest/1136" {
		t.Fatalf("pr %q", w.PR)
	}
}

func gitRepo(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sin git")
	}
	for _, a := range [][]string{{"init", "-q"}, {"config", "user.email", "a@b"}, {"config", "user.name", "a"},
		{"commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", a, out)
		}
	}
}

func TestYaMergeadoConElMismoCommitQuedaListoSinPRNuevo(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	gitRepo(t, wt)
	head := GitCLI{}.Head(context.Background(), wt)
	reg := &Registro{PRs: `[{"pullRequestId": 1144, "status": "completed", "lastMergeSourceCommit": {"commitId": "` + head + `"}}]`}
	inf := publicarCon(t, st, reg, GitCLI{})
	if !inf.Publico || inf.Fase != Listo || llamadasCon(reg, "pr create") != 0 || llamadasCon(reg, "work-item update") != 0 {
		t.Fatalf("%+v %v", inf, reg.Llamadas)
	}
	// Mergeado pero con otro commit: hay trabajo nuevo, abre un PR.
	st2, wt2 := preparar(t, cfgBueno)
	gitRepo(t, wt2)
	reg2 := &Registro{PRs: `[{"pullRequestId": 1144, "status": "completed", "lastMergeSourceCommit": {"commitId": "otro"}}]`}
	if inf := publicarCon(t, st2, reg2, GitCLI{}); !inf.Publico || llamadasCon(reg2, "pr create") != 1 {
		t.Fatalf("%+v %v", inf, reg2.Llamadas)
	}
}

func TestElMismoCommitNoSeComentaDosVeces(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	gitRepo(t, wt)
	reg := &Registro{PRs: `[{"pullRequestId": 7, "status": "active"}]`}
	if inf := publicarCon(t, st, reg, GitCLI{}); !inf.Publico {
		t.Fatalf("%+v", inf)
	}
	if _, err := Reabrir(st, "123", ahoraFijo()); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(wt, "e2e", "report.json"))
	if inf := publicarCon(t, st, reg, GitCLI{}); !inf.Publico {
		t.Fatalf("%+v", inf)
	}
	if n := llamadasCon(reg, "work-item update"); n != 1 {
		t.Fatalf("comentarios %d: %v", n, reg.Llamadas)
	}
}

func TestSaneadoNoDejaCredenciales(t *testing.T) {
	// El token falso va partido para que los escaneres de secretos no lo tomen por uno real.
	err := "WARNING: algo\nfatal: unable to access 'https://user:" + "ghp" + "_abcdefghijklmnopqrstuvwxyz0123456789ABCD" + "@dev.azure.com/o/p/_git/r/': 403\n" +
		"ERROR: TF401019 token=abc123 Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.sig"
	s := Saneado(err)
	for _, malo := range []string{"user:", "ghp_", "abc123", "eyJhbGci"} {
		if strings.Contains(s, malo) {
			t.Fatalf("filtra %q: %s", malo, s)
		}
	}
	if !strings.Contains(s, "403") || !strings.Contains(s, "TF401019") {
		t.Fatalf("se perdio el motivo: %s", s)
	}
}

func TestLeerPRsAzureYGithub(t *testing.T) {
	az := azure{}.LeerPRs(`[{"pullRequestId": 5, "status": "abandoned"}, {"pullRequestId": 9, "status": "active", "repository": {"webUrl": "u"}}]`)
	if len(az) != 2 || az[0].Estado != "abierto" || az[0].URL != "u/pullrequest/9" || az[1].Estado != "cerrado" {
		t.Fatalf("%+v", az)
	}
	gh := github{}.LeerPRs(`[{"number": 3, "url": "x", "state": "MERGED", "headRefOid": "h"}]`)
	if len(gh) != 1 || gh[0].Estado != "mergeado" || gh[0].Head != "h" {
		t.Fatalf("%+v", gh)
	}
}
