package reloj

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// GitCLI es cómo boxd mira el trabajo de una caja. No corre git sobre el clon del agente ni
// abre su directorio de objetos: lee HEAD y los refs como archivos (confinado), recibe los
// commits como bundle (Entrega) y hace las cuentas en su repo. Lo sin commitear sale de un
// índice propio de boxd con el worktree como directorio de trabajo: ahí el git de boxd lee
// los archivos del worktree, no los del .git.
//
// Docker y Usuario dicen cómo pedirle el bundle a la caja; sin ellos no hay caja (ensayo,
// tests) y los objetos se copian a un espejo. Con Calentar, una caja apagada se arranca;
// sin él, apagada es "sin datos".
type GitCLI struct {
	Store    Store
	Docker   *Docker
	Usuario  string
	Calentar func(ctx context.Context, id string) error
}

func (g GitCLI) entrega() Entrega {
	return Entrega{Store: g.Store, Docker: g.Docker, Usuario: g.Usuario, Calentar: g.Calentar}
}

// wiDe es el WI dueño del worktree. Uno que todavía no es de ninguno (el alta) se trata
// como un clon propio sin caja.
func (g GitCLI) wiDe(worktree string) WI {
	wt := filepath.Clean(worktree)
	if g.Store.Dir != "" {
		todos, _ := g.Store.Lista()
		for _, w := range todos {
			if !w.Quemada && w.Worktree != "" && filepath.Clean(w.Worktree) == wt {
				return w
			}
		}
	}
	return WI{Worktree: wt, Modelo: ModeloClon}
}

type cambio struct{ xy, ruta string }

// excluirDe copia al repo de boxd los patrones de info/exclude del clon (un dato) y devuelve
// la ruta de la copia. El git de boxd no abre el archivo del agente.
func excluirDe(repo string, u ubicGit) string {
	dst := filepath.Join(repo, "excluir-caja")
	txt, _ := u.leer(filepath.Join(u.comun, "info", "exclude"), 1<<20)
	if !strings.Contains(txt, ".caja") {
		txt += "\n.caja/\n"
	}
	if previo, err := os.ReadFile(dst); err != nil || string(previo) != txt {
		_ = os.WriteFile(dst, []byte(txt), 0o644)
	}
	return dst
}

// estadoArbol compara el worktree con el commit, usando el repo de boxd como .git y un índice
// propio (que guarda los stat: después de la primera vez solo se releen los archivos que
// cambiaron). sha vacío: rama sin commits, todo cuenta como nuevo.
func estadoArbol(ctx context.Context, repo, worktree, sha string, sinTrackear bool, excluir string) ([]cambio, error) {
	indice := filepath.Join(repo, "indice-caja")
	env := "GIT_INDEX_FILE=" + indice
	git := func(args ...string) ([]byte, error) {
		c := comandoArgv(ctx, gitNeutro("", append([]string{"-c", "core.bare=false", "-c", "submodule.recurse=false",
			"-c", "core.excludesFile=" + o(excluir, "/dev/null"), "--git-dir=" + repo, "--work-tree=" + worktree}, args...)...))
		c.Env = append(c.Env, env)
		return c.Output()
	}
	marca := o(sha, "vacio")
	if previa, _ := os.ReadFile(indice + ".de"); strings.TrimSpace(string(previa)) != marca {
		leer := []string{"read-tree", sha}
		if sha == "" {
			leer = []string{"read-tree", "--empty"}
		}
		if _, err := git(leer...); err != nil {
			return nil, &Error{Codigo: "git", Mensaje: "no se pudo armar el índice de boxd para " + worktree}
		}
		_ = os.WriteFile(indice+".de", []byte(marca+"\n"), 0o644)
	}
	// No se usa `git status`: compararía además contra el HEAD del repo de boxd, que no es
	// el de la caja. Índice (= el commit) contra los archivos, y aparte lo sin trackear.
	_, _ = git("update-index", "-q", "--refresh", "--ignore-submodules")
	out, err := git("diff-files", "--name-only", "-z", "--ignore-submodules=all", "--no-ext-diff")
	if err != nil {
		return nil, &Error{Codigo: "git", Mensaje: "no se pudo comparar " + worktree + " con su commit"}
	}
	var lista []cambio
	for _, c := range bytes.Split(out, []byte{0}) {
		if len(c) > 0 {
			lista = append(lista, cambio{" M", string(c)})
		}
	}
	if sinTrackear {
		out, err := git("ls-files", "--others", "--exclude-standard", "-z")
		if err != nil {
			return nil, &Error{Codigo: "git", Mensaje: "no se pudieron listar los archivos nuevos de " + worktree}
		}
		for _, c := range bytes.Split(out, []byte{0}) {
			if len(c) > 0 {
				lista = append(lista, cambio{"??", string(c)})
			}
		}
	}
	// Un archivo bajo un filtro (LFS, por ejemplo) figura siempre como modificado: boxd no
	// corre el filtro. Se cuenta igual: descartarlo dejaría esconder un cambio sin commitear
	// detrás de un atributo.
	return lista, nil
}

// enStage lista lo que el índice de la caja tiene distinto de su commit. El índice se lee
// como un dato (una copia, confinada) y se compara en el repo de boxd, sin directorio de
// trabajo: alcanza con los ids de los objetos.
func enStage(ctx context.Context, repo string, u ubicGit, sha string) ([]string, error) {
	b, err := leerConfinado(u.raiz, filepath.Join(u.dir, "index"), 1<<30)
	if err != nil {
		if os.IsNotExist(err) && sha == "" {
			return nil, nil
		}
		return nil, &Error{Codigo: "git", Mensaje: "no se pudo leer el índice de la caja: " + err.Error()}
	}
	copia := filepath.Join(repo, "indice-agente")
	if err := os.WriteFile(copia, b, 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(copia)
	args := []string{"--git-dir=" + repo, "diff-index", "--cached", "--name-only", "-z", "--no-ext-diff", "--ignore-submodules=none", sha}
	c := comandoArgv(ctx, gitNeutro("", args...))
	c.Env = append(c.Env, "GIT_INDEX_FILE="+copia)
	out, err := c.Output()
	if err != nil {
		return nil, &Error{Codigo: "git", Mensaje: "no se pudo comparar el índice de la caja con su commit (¿índice partido o dañado?)"}
	}
	var lista []string
	for _, x := range bytes.Split(out, []byte{0}) {
		if len(x) > 0 {
			lista = append(lista, string(x))
		}
	}
	return lista, nil
}

// mirar trae el commit de la caja al repo de boxd.
func (g GitCLI) mirar(ctx context.Context, worktree string) (WI, string, string, error) {
	w := g.wiDe(worktree)
	e := g.entrega()
	repo := e.repoDe(w)
	sha, err := e.importar(ctx, w, false)
	if err != nil {
		if errorsEs(err, errSinCommits) {
			if e2 := asegurarRepo(ctx, repo); e2 != nil {
				return w, repo, "", e2
			}
			return w, repo, "", nil
		}
		if er, ok := err.(*Error); ok && er.Codigo == "sin_datos" {
			return w, repo, "", err
		}
		return w, repo, "", &Error{Codigo: "git", Mensaje: mensajeDe(err)}
	}
	return w, repo, sha, nil
}

func errorsEs(err, objetivo error) bool {
	for e := err; e != nil; {
		if e == objetivo {
			return true
		}
		u, ok := e.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		e = u.Unwrap()
	}
	return false
}

// Tocados junta lo sin commitear con lo commiteado desde la base. Sirve para mostrar en
// qué está la caja; las reglas de publicar no lo usan (ver Commiteados).
func (g GitCLI) Tocados(ctx context.Context, worktree, base string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	w, repo, sha, err := g.mirar(ctx, worktree)
	if err != nil {
		return nil, err
	}
	excluir := ""
	if u, err := g.Store.ubicar(w); err == nil {
		excluir = excluirDe(repo, u)
	}
	vistos := map[string]bool{}
	cambios, err := estadoArbol(ctx, repo, w.Worktree, sha, true, excluir)
	if err != nil {
		return nil, err
	}
	for _, c := range cambios {
		vistos[c.ruta] = true
	}
	b := ""
	switch {
	case esSHA(base) && tieneCommit(ctx, repo, base):
		b = base
	case base != "" && !esSHA(base):
		b = refDe(ctx, repo, refDestino)
	}
	if b != "" && sha != "" {
		// Sin historia en común el diff falla: para mostrar la etapa alcanza con lo demás.
		if out, err := comandoArgv(ctx, gitNeutro(repo, "diff", "--no-ext-diff", "--no-textconv", "--name-only", "-z", b+"..."+sha)).Output(); err == nil {
			for _, c := range bytes.Split(out, []byte{0}) {
				if len(c) > 0 {
					vistos[string(c)] = true
				}
			}
		}
	}
	lista := make([]string, 0, len(vistos))
	for r := range vistos {
		// .caja/ es de la caja (reportes, evidencia): no es trabajo de la rama.
		if r == ".caja" || strings.HasPrefix(r, ".caja/") {
			continue
		}
		lista = append(lista, r)
	}
	sort.Strings(lista)
	return lista, nil
}

// Commiteados lista lo que el commit de la caja cambia desde el commit del alta. Es lo
// que miran las reglas: nada que no esté commiteado.
func (g GitCLI) Commiteados(ctx context.Context, w WI) ([]string, error) {
	e := g.entrega()
	sha, err := e.Importar(ctx, w)
	if err != nil {
		return nil, err
	}
	if sha == "" {
		return nil, &Error{Codigo: "git", Mensaje: "el worktree " + w.Worktree + " no es un repo git"}
	}
	return e.Cambios(ctx, w, sha)
}

// Sucios lista los archivos versionados que difieren del commit. Los no trackeados no
// cuentan: los gates dejan reportes y evidencia.
func (g GitCLI) Sucios(ctx context.Context, worktree string) ([]string, error) {
	w, repo, sha, err := g.mirar(ctx, worktree)
	if err != nil {
		return nil, err
	}
	cambios, err := estadoArbol(ctx, repo, w.Worktree, sha, false, "")
	if err != nil {
		return nil, err
	}
	var lista []string
	for _, c := range cambios {
		lista = append(lista, c.ruta)
	}
	return lista, nil
}

// Head devuelve el commit del worktree, o vacío.
func (g GitCLI) Head(ctx context.Context, worktree string) string {
	leido, err := g.entrega().cabeza(ctx, g.wiDe(worktree))
	if err != nil {
		return ""
	}
	return leido.SHA
}

// Rama devuelve la rama del worktree, o vacío si no se puede leer o HEAD está suelto.
func (g GitCLI) Rama(ctx context.Context, worktree string) string {
	leido, err := g.entrega().cabeza(ctx, g.wiDe(worktree))
	if err != nil {
		return ""
	}
	return leido.Rama
}

// Autor es el nombre y el mail del último commit. ok es falso si no se pudo leer.
func (g GitCLI) Autor(ctx context.Context, worktree string) (string, string, bool) {
	w, _, sha, err := g.mirar(ctx, worktree)
	if err != nil || sha == "" {
		return "", "", false
	}
	return g.entrega().Autor(ctx, w, sha)
}

// ExcluirCaja agrega `.caja/` al info/exclude de un clon propio: los reportes y la galería
// de evidencias no aparecen en git status ni pueden entrar al PR. Es idempotente, no toca
// ningún .gitignore versionado, no corre git y escribe confinado al worktree. En un
// `git worktree` (modelo viejo) no se toca el clon: boxd ya ignora .caja por su cuenta.
func ExcluirCaja(_ context.Context, worktree string) error {
	if Enlazado(worktree) {
		return nil
	}
	r, err := abrirRaiz(worktree)
	if err != nil {
		return &Error{Codigo: "git", Mensaje: "no pude abrir " + worktree}
	}
	defer r.Cerrar()
	const rel = ".git/info/exclude"
	previo, err := r.Leer(rel, 1<<20)
	if err != nil && !os.IsNotExist(err) {
		return &Error{Codigo: "git", Mensaje: "no pude leer " + rel + " de " + worktree + ": " + err.Error()}
	}
	for _, l := range strings.Split(string(previo), "\n") {
		if t := strings.TrimSpace(l); t == ".caja/" || t == ".caja" || t == "/.caja/" {
			return nil
		}
	}
	sep := ""
	if len(previo) > 0 && !bytes.HasSuffix(previo, []byte("\n")) {
		sep = "\n"
	}
	return r.Escribir(rel, append(previo, []byte(sep+"# agent-box: reportes y evidencia de la caja\n.caja/\n")...), 0o644)
}

// borrarRamaLocal saca refs/heads/<rama> de un clon editando archivos (el ref suelto, su
// línea en packed-refs y su reflog), confinado al clon. No corre git ahí.
func borrarRamaLocal(clon, rama string) error {
	if !ramaValida(rama) {
		return &Error{Codigo: "rama_invalida", Mensaje: rama}
	}
	r, err := abrirRaiz(clon)
	if err != nil {
		return err
	}
	defer r.Cerrar()
	ref := "refs/heads/" + rama
	if err := r.Borrar(ref); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = r.Borrar("logs/" + ref)
	txt, err := r.Leer("packed-refs", 64<<20)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var queda []string
	saltar, cambio := false, false
	for _, l := range strings.Split(string(txt), "\n") {
		if saltar && strings.HasPrefix(l, "^") {
			continue
		}
		saltar = false
		if c := strings.Fields(l); len(c) == 2 && c[1] == ref {
			saltar, cambio = true, true
			continue
		}
		queda = append(queda, l)
	}
	if !cambio {
		return nil
	}
	// Temporal exclusivo de nombre al azar en el mismo directorio, y rename: nunca se
	// escribe a través de un archivo que ya esté (o de un enlace plantado).
	return r.Escribir("packed-refs", []byte(strings.Join(queda, "\n")), 0o644)
}
