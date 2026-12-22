package reloj

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCerrarConPRMergeadoYWorktreeBorrado(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	os.RemoveAll(wt)
	reg := &Registro{PRs: `[{"pullRequestId": 1144, "status": "completed", "sourceRefName": "refs/heads/feature/123", "lastMergeSourceCommit": {"commitId": "x"}, "repository": {"webUrl": "u"}}]`}
	w, url, err := Cerrar(context.Background(), st, "123", reg, headFijo("y"), true, ahoraFijo())
	if err != nil || w.Fase != Cerrado || url != "u/pullrequest/1144" {
		t.Fatalf("%v %+v", err, w)
	}
	if llamadasCon(reg, "pr create") != 0 || llamadasCon(reg, "work-item") != 0 {
		t.Fatalf("cerrar no escribe afuera: %v", reg.Llamadas)
	}
	// Terminado: paso y publicar no lo tocan, reabrir lo devuelve.
	if inf, _ := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: Bash{}, Sonda: SondaVacia{}, Salida: reg}); inf.Codigo != "ya_listo" {
		t.Fatalf("publicar sobre cerrado: %+v", inf)
	}
	if w, err := Reabrir(st, "123", ahoraFijo()); err != nil || w.Fase != Trabajando {
		t.Fatal(err)
	}
}

func TestCerrarSeNiega(t *testing.T) {
	st, _ := preparar(t, cfgBueno)
	abierto := &Registro{PRs: `[{"pullRequestId": 2, "status": "active", "sourceRefName": "refs/heads/feature/123"}, {"pullRequestId": 1, "status": "completed", "sourceRefName": "refs/heads/feature/123"}]`}
	if _, _, err := Cerrar(context.Background(), st, "123", abierto, nil, true, ahoraFijo()); err == nil || !strings.Contains(err.Error(), "pr_abierto") {
		t.Fatal(err)
	}
	if _, _, err := Cerrar(context.Background(), st, "123", &Registro{}, nil, true, ahoraFijo()); err == nil || !strings.Contains(err.Error(), "sin_pr") {
		t.Fatal(err)
	}
	// Worktree vivo con commits que no estan en el PR mergeado.
	st2, wt := preparar(t, cfgBueno)
	gitRepo(t, wt)
	viejo := &Registro{PRs: `[{"pullRequestId": 1, "status": "completed", "sourceRefName": "refs/heads/feature/123", "lastMergeSourceCommit": {"commitId": "viejo"}}]`}
	if _, _, err := Cerrar(context.Background(), st2, "123", viejo, GitCLI{}, true, ahoraFijo()); err == nil || !strings.Contains(err.Error(), "commits_sin_mergear") {
		t.Fatal(err)
	}
}

func TestOlvidarMueveYNoBorra(t *testing.T) {
	st, _ := preparar(t, cfgBueno)
	if _, err := Olvidar(st, "123", true, true); err == nil || !strings.Contains(err.Error(), "caja_viva") {
		t.Fatal(err)
	}
	dest, err := Olvidar(st, "123", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dest); err != nil || filepath.Dir(dest) != filepath.Join(st.Dir, "olvidados") {
		t.Fatalf("%s %v", dest, err)
	}
	if l, _ := st.Lista(); len(l) != 0 {
		t.Fatalf("sigue en la lista: %v", l)
	}
}

// sinRama deja el estado como el de un WI viejo publicado a mano: sin rama guardada.
func sinRama(t *testing.T, st Store) {
	t.Helper()
	w, _ := st.Load("123")
	w.Rama = ""
	if err := st.Save(w); err != nil {
		t.Fatal(err)
	}
}

func TestCerrarSinRamaBuscaPorID(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	sinRama(t, st)
	os.RemoveAll(wt)
	reg := &Registro{PRs: `[
	  {"pullRequestId": 3, "status": "completed", "sourceRefName": "refs/heads/feature/1123-otra"},
	  {"pullRequestId": 4, "status": "completed", "sourceRefName": "refs/heads/feature/123-fix", "repository": {"webUrl": "u"}}]`}
	w, url, err := Cerrar(context.Background(), st, "123", reg, nil, true, ahoraFijo())
	if err != nil || url != "u/pullrequest/4" || w.Rama != "feature/123-fix" || w.Fase != Cerrado {
		t.Fatalf("%v %q %+v", err, url, w)
	}
	if !strings.Contains(strings.Join(reg.Llamadas[0], " "), "--top 400") {
		t.Fatalf("%v", reg.Llamadas)
	}
	st2, _ := preparar(t, cfgBueno)
	sinRama(t, st2)
	dos := &Registro{PRs: `[{"pullRequestId": 5, "status": "completed", "sourceRefName": "refs/heads/feature/123-a"},
	  {"pullRequestId": 6, "status": "completed", "sourceRefName": "refs/heads/fix/123-b"}]`}
	// Dos ramas mergeadas: cierra con el PR mas nuevo.
	if w, url, err := Cerrar(context.Background(), st2, "123", dos, nil, true, ahoraFijo()); err != nil || w.Fase != Cerrado || url != "PR 6" {
		t.Fatal(err, url)
	}
	// Dos ramas y una con PR abierto: no se cierra.
	st3, _ := preparar(t, cfgBueno)
	sinRama(t, st3)
	unaAbierta := &Registro{PRs: `[{"pullRequestId": 7, "status": "active", "sourceRefName": "refs/heads/fix/123-b"},
	  {"pullRequestId": 5, "status": "completed", "sourceRefName": "refs/heads/feature/123-a"}]`}
	if _, _, err := Cerrar(context.Background(), st3, "123", unaAbierta, nil, true, ahoraFijo()); err == nil || !strings.Contains(err.Error(), "pr_abierto") {
		t.Fatal(err)
	}
}

func TestCerrarUnListoAnotaElCommitMergeado(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	gitRepo(t, wt)
	head := GitCLI{}.Head(context.Background(), wt)
	w, _ := st.Load("123")
	w.Fase = Listo
	st.Save(w)
	reg := &Registro{PRs: `[{"pullRequestId": 7, "status": "completed", "sourceRefName": "refs/heads/feature/123", "lastMergeSourceCommit": {"commitId": "` + head + `"}, "repository": {"webUrl": "u"}}]`}
	w, _, err := Cerrar(context.Background(), st, "123", reg, GitCLI{}, true, ahoraFijo())
	if err != nil || w.Fase != Cerrado || w.HeadMergeado != head {
		t.Fatalf("%v %+v", err, w)
	}
	if _, _, err := Cerrar(context.Background(), st, "123", reg, GitCLI{}, true, ahoraFijo()); err == nil || !strings.Contains(err.Error(), "ya_terminado") {
		t.Fatal(err)
	}
}

// salidaPorConsulta contesta distinto según se pregunte por una rama o por todo el repo.
type salidaPorConsulta struct {
	*Registro
	porRama, todos string
}

func (s salidaPorConsulta) BuscarPR(ctx context.Context, argv []string) (string, error) {
	s.Registro.Llamadas = append(s.Registro.Llamadas, argv)
	if strings.Contains(strings.Join(argv, " "), "--source-branch") {
		return s.porRama, nil
	}
	return s.todos, nil
}

func TestCerrarBuscaPorIDSiLaRamaDelAltaNoTienePR(t *testing.T) {
	// El alta registró feature/123, pero el trabajo salió a mano por feature/123-fix.
	st, wt := preparar(t, cfgBueno)
	os.RemoveAll(wt)
	sal := salidaPorConsulta{Registro: &Registro{}, porRama: "[]",
		todos: `[{"pullRequestId": 4, "status": "completed", "sourceRefName": "refs/heads/feature/123-fix", "repository": {"webUrl": "u"}}]`}
	w, url, err := Cerrar(context.Background(), st, "123", sal, nil, true, ahoraFijo())
	if err != nil || url != "u/pullrequest/4" || w.Rama != "feature/123-fix" || w.Fase != Cerrado {
		t.Fatalf("%v %q rama=%q fase=%s", err, url, w.Rama, w.Fase)
	}
	// Si boxd ya publicó (hay PR en el estado), la rama del estado manda: no se busca por id.
	st2, wt2 := preparar(t, cfgBueno)
	os.RemoveAll(wt2)
	w2, _ := st2.Load("123")
	w2.PR = "https://pr/1"
	st2.Save(w2)
	if _, _, err := Cerrar(context.Background(), st2, "123", sal, nil, true, ahoraFijo()); err == nil || !strings.Contains(err.Error(), "sin_pr") {
		t.Fatalf("%v", err)
	}
}
