package reloj

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Modelo de una caja. En el viejo la caja tiene montado, con escritura, el .git común del
// clon (un `git worktree`). En el de clon propio la caja solo ve su worktree, con su .git
// adentro, y el trabajo sale por un bundle que boxd importa a un repo suyo.
const (
	ModeloClon  = "clon"
	ModeloViejo = "viejo"
)

// Entregador trae el trabajo de la caja al repo de boxd.
type Entregador interface {
	// Importar deja en el repo de boxd el commit que la caja tiene en HEAD y lo devuelve.
	// Vacío y sin error si el worktree no es un repo git: ahí no hay nada que empujar.
	Importar(ctx context.Context, w WI) (sha string, err error)
	// Head es el commit que la caja tiene ahora, sin importar nada. Para recomparar.
	Head(ctx context.Context, w WI) (string, error)
	// Autor es el autor del commit ya importado.
	Autor(ctx context.Context, w WI, sha string) (nombre, mail string, ok bool)
	// Cambios son los archivos que el commit cambia respecto del commit del alta.
	Cambios(ctx context.Context, w WI, sha string) ([]string, error)
	// Repo es el repo de boxd del WI: de ahí sale el push.
	Repo(id string) string
}

// Entrega es el Entregador real. Los objetos del clon del agente no se leen nunca en el
// lugar (ni como alternativa de otro repo: git seguiría sus alternates y sus enlaces). Llegan
// siempre como un `git bundle`, que el git de boxd verifica antes de importar:
//
//   - con Docker, el bundle lo arma la caja (docker exec). Si está apagada, Calentar la
//     arranca; sin Calentar no hay datos.
//   - sin Docker no hay caja (el ensayo en la máquina de una persona, los tests): boxd copia
//     los archivos de objetos, confinado y sin enlaces, a un espejo suyo y arma el bundle ahí.
type Entrega struct {
	Store   Store
	Docker  *Docker
	Usuario string
	// Calentar arranca la caja apagada. Nil: una caja apagada es "sin datos".
	Calentar func(ctx context.Context, id string) error
}

// Repo: el repo de boxd vive en el directorio de estado, que nunca se monta en la caja.
func (s Store) Repo(id string) string { return filepath.Join(s.Dir, "repos", id+".git") }

func (e Entrega) Repo(id string) string { return e.Store.Repo(id) }

// repoDe es el repo de boxd de un WI. Un worktree que todavía no es de ningún WI (el alta)
// usa uno aparte, por ruta.
func (e Entrega) repoDe(w WI) string {
	if w.ID != "" && e.Store.Dir != "" {
		return e.Store.Repo(w.ID)
	}
	h := sha1.Sum([]byte(filepath.Clean(w.Worktree)))
	base := filepath.Join(os.TempDir(), "boxd-repos-"+strconv.Itoa(os.Getuid()))
	if e.Store.Dir != "" {
		base = filepath.Join(e.Store.Dir, "repos")
	}
	return filepath.Join(base, "wt-"+hex.EncodeToString(h[:8])+".git")
}

const (
	refEntrega  = "refs/cajas/entrega"
	refLlegando = "refs/cajas/llegando"
	refDestino  = "refs/cajas/destino"
	refIndice   = "refs/cajas/indice"
	// refIndiceCaja lo escribe migrar adentro de la caja: un commit con el árbol del índice.
	refIndiceCaja = "refs/boxd/indice"
)

func errEntrega(msj string) error { return &Error{Codigo: "entrega", Mensaje: msj} }

var errSinCommits = errors.New("the branch has no commits")

func salidaGit(ctx context.Context, argv []string, env ...string) (string, error) {
	c := comandoArgv(ctx, argv)
	c.Env = append(c.Env, env...)
	var errb strings.Builder
	c.Stderr = &errb
	out, err := c.Output()
	if err != nil {
		return strings.TrimSpace(string(out)), &Error{Codigo: "git", Mensaje: Saneado(errb.String())}
	}
	return strings.TrimSpace(string(out)), nil
}

func asegurarRepo(ctx context.Context, repo string) error {
	if _, err := os.Stat(filepath.Join(repo, "HEAD")); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(repo), 0o755); err != nil {
		return err
	}
	if _, err := salidaGit(ctx, gitNeutro("", "init", "-q", "--bare", repo)); err != nil {
		return errEntrega("could not create the boxd repo at " + repo + ": " + mensajeDe(err))
	}
	return nil
}

func tieneCommit(ctx context.Context, repo, sha string) bool {
	if !esSHA(sha) {
		return false
	}
	_, err := salidaGit(ctx, gitNeutro(repo, "cat-file", "-e", sha+"^{commit}"))
	return err == nil
}

func refDe(ctx context.Context, repo, ref string) string {
	s, err := salidaGit(ctx, gitNeutro(repo, "rev-parse", "--verify", "-q", ref+"^{commit}"))
	if err != nil || !esSHA(s) {
		return ""
	}
	return s
}

// Enlazado dice si el worktree es un `git worktree` (su .git es un archivo que apunta al clon).
func Enlazado(worktree string) bool {
	st, err := os.Lstat(filepath.Join(worktree, ".git"))
	return err == nil && !st.IsDir()
}

// ubicGit dice dónde están los archivos de git de un worktree: una raíz de confianza y
// rutas relativas a ella. Todo se abre confinado a esa raíz.
type ubicGit struct {
	raiz  string
	dir   string // el gitdir de este worktree
	comun string // el .git del clon (igual a dir si no es un worktree enlazado)
}

// ClonDe es el .git del clon del que cuelga el worktree de una caja de modelo viejo. Sale
// del inventario de boxd: lo que registró el operador en el estado, o <workspace>/<repo>/.git
// del nodo. Nunca del archivo .git del worktree, que escribe el agente.
func (s Store) ClonDe(w WI) string {
	if w.Clon != "" && filepath.IsAbs(w.Clon) {
		return filepath.Clean(w.Clon)
	}
	if s.Workspace == "" {
		return ""
	}
	return clonDelRepo(s.Workspace, w.Tracker.Repo)
}

func errClon(msj string) error { return &Error{Codigo: "clon_no_confiable", Mensaje: msj} }

// ubicar resuelve el git del worktree. Clon propio: el .git es un directorio de verdad
// adentro del worktree. Enlazado: el clon sale del inventario, y el worktree tiene que ser
// uno de los suyos (el enlace de ida y el de vuelta coinciden).
func (s Store) ubicar(w WI) (ubicGit, error) {
	wt := filepath.Clean(w.Worktree)
	st, err := os.Lstat(filepath.Join(wt, ".git"))
	if err != nil {
		return ubicGit{}, errEntrega("worktree " + wt + " has no .git")
	}
	if st.IsDir() {
		return ubicGit{raiz: wt, dir: ".git", comun: ".git"}, nil
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return ubicGit{}, errClon("the .git of " + wt + " is a symbolic link")
	}
	clon := s.ClonDe(w)
	if clon == "" {
		return ubicGit{}, errClon(wt + " is a `git worktree` and boxd does not know from which clone: register it with `boxd box create --clone PATH/.git` (or WORKSPACE in box.env), or migrate the box")
	}
	if cst, err := os.Stat(clon); err != nil || !cst.IsDir() {
		return ubicGit{}, errClon("clone " + clon + " does not exist")
	}
	txt, err := leerConfinado(wt, ".git", 4096)
	d, okP := strings.CutPrefix(strings.TrimSpace(string(txt)), "gitdir:")
	if err != nil || !okP {
		return ubicGit{}, errClon("cannot understand the .git of " + wt)
	}
	// El clon y el worktree son rutas de confianza (salen del estado): se comparan también
	// resueltas, porque git escribe en esos archivos la ruta real.
	clonReal, wtReal := clon, wt
	if r, err := filepath.EvalSymlinks(clon); err == nil {
		clonReal = r
	}
	if r, err := filepath.EvalSymlinks(wt); err == nil {
		wtReal = r
	}
	d = filepath.Clean(strings.TrimSpace(d))
	nombre := filepath.Base(d)
	padre := filepath.Dir(d)
	if (padre != filepath.Join(clon, "worktrees") && padre != filepath.Join(clonReal, "worktrees")) || nombre == "." || nombre == ".." || strings.ContainsAny(nombre, "/\\\x00") {
		return ubicGit{}, errClon("the .git of " + wt + " points to " + d + ", which is not a worktree of clone " + clon)
	}
	rel := filepath.Join("worktrees", nombre)
	vuelta, err := leerConfinado(clon, filepath.Join(rel, "gitdir"), 4096)
	v := filepath.Clean(strings.TrimSpace(string(vuelta)))
	if err != nil || (v != filepath.Join(wt, ".git") && v != filepath.Join(wtReal, ".git")) {
		return ubicGit{}, errClon("clone " + clon + " does not recognize " + wt + " as one of its worktrees")
	}
	return ubicGit{raiz: clon, dir: rel, comun: "."}, nil
}

// gitLeido es lo que boxd saca de los archivos de git de un worktree, sin correr git.
type gitLeido struct {
	SHA  string
	Rama string // vacío con HEAD suelto
}

func (u ubicGit) leer(rel string, tope int64) (string, bool) {
	b, err := leerConfinado(u.raiz, rel, tope)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// ref resuelve un ref suelto o empaquetado. Vacío si no está.
func (u ubicGit) ref(ref string) string {
	if !strings.HasPrefix(ref, "refs/") || strings.Contains(ref, "..") {
		return ""
	}
	for _, d := range []string{u.dir, u.comun} {
		if s, ok := u.leer(filepath.Join(d, filepath.FromSlash(ref)), 4096); ok && esSHA(strings.TrimSpace(s)) {
			return strings.TrimSpace(s)
		}
	}
	if txt, ok := u.leer(filepath.Join(u.comun, "packed-refs"), 64<<20); ok {
		for _, l := range strings.Split(txt, "\n") {
			if c := strings.Fields(l); len(c) == 2 && c[1] == ref && esSHA(c[0]) {
				return c[0]
			}
		}
	}
	return ""
}

func (u ubicGit) cabeza() (gitLeido, error) {
	var g gitLeido
	head, ok := u.leer(filepath.Join(u.dir, "HEAD"), 4096)
	if !ok {
		return g, errEntrega("could not read HEAD of " + u.raiz)
	}
	head = strings.TrimSpace(head)
	ref, esRef := strings.CutPrefix(head, "ref:")
	if !esRef {
		if !esSHA(head) {
			return g, errEntrega("HEAD of " + u.raiz + " is not a commit")
		}
		g.SHA = head
		return g, nil
	}
	ref = strings.TrimSpace(ref)
	rama, esRama := strings.CutPrefix(ref, "refs/heads/")
	if !esRama || !ramaValida(rama) {
		return g, errEntrega("HEAD of " + u.raiz + " points to something that is not a branch")
	}
	g.Rama = rama
	if s := u.ref(ref); s != "" {
		g.SHA = s
		return g, nil
	}
	if r, err := abrirRaiz(u.raiz); err == nil {
		_, e := r.Stat(filepath.Join(u.comun, "reftable"))
		r.Cerrar()
		if e == nil {
			return g, errEntrega("the repo of " + u.raiz + " uses reftable, a ref format boxd does not read")
		}
	}
	return g, errSinCommits
}

// leerGit lee HEAD y la rama del worktree de un WI, de archivos y confinado.
func (s Store) leerGit(w WI) (gitLeido, ubicGit, error) {
	u, err := s.ubicar(w)
	if err != nil {
		return gitLeido{}, u, err
	}
	g, err := u.cabeza()
	return g, u, err
}

// enCaja corre un comando adentro de la caja y devuelve su salida.
func (e Entrega) enCaja(ctx context.Context, w WI, salida *os.File, argv ...string) (string, error) {
	args := []string{"exec", "-w", w.Worktree}
	if e.Usuario != "" {
		args = append(args, "-u", e.Usuario)
	}
	args = append(append(args, "box-"+w.ID), argv...)
	correr := func() (string, string, error) {
		c := exec.CommandContext(ctx, e.Docker.bin(), args...)
		var outb, errb bytes.Buffer
		c.Stderr = &errb
		if salida != nil {
			if err := salida.Truncate(0); err != nil {
				return "", "", err
			}
			if _, err := salida.Seek(0, 0); err != nil {
				return "", "", err
			}
			c.Stdout = salida
		} else {
			c.Stdout = &outb
		}
		err := c.Run()
		return strings.TrimSpace(outb.String()), errb.String(), err
	}
	out, errTxt, err := correr()
	if err != nil && e.Docker.EstadoCaja(ctx, w.ID) != "running" {
		if e.Calentar == nil {
			return "", &Error{Codigo: "sin_datos", Mensaje: "box box-" + w.ID + " is not running: there is no git data (boxd does not run git on the host over the agent's clone)"}
		}
		if e := e.Calentar(ctx, w.ID); e != nil {
			return "", e
		}
		out, errTxt, err = correr()
	}
	if err != nil {
		return out, &Error{Codigo: "entrega", Mensaje: "inside the box, " + strings.Join(argv[:min(3, len(argv))], " ") + " failed: " + Saneado(errTxt)}
	}
	return out, nil
}

// cabeza es el commit y la rama que la caja tiene ahora. Se lee de los archivos; si no se
// puede (un formato de refs que boxd no lee, un clon sin inventario) y hay caja, se le pregunta.
func (e Entrega) cabeza(ctx context.Context, w WI) (gitLeido, error) {
	g, _, err := e.Store.leerGit(w)
	if err == nil || errors.Is(err, errSinCommits) || e.Docker == nil || w.ID == "" {
		return g, err
	}
	sha, e2 := e.enCaja(ctx, w, nil, "git", "rev-parse", "--verify", "HEAD^{commit}")
	if e2 != nil || !esSHA(sha) {
		if e2 != nil {
			return g, e2
		}
		return g, err
	}
	rama, _ := e.enCaja(ctx, w, nil, "git", "symbolic-ref", "-q", "--short", "HEAD")
	if !ramaValida(rama) {
		rama = ""
	}
	return gitLeido{SHA: sha, Rama: rama}, nil
}

func (e Entrega) Head(ctx context.Context, w WI) (string, error) {
	g, err := e.cabeza(ctx, w)
	return g.SHA, err
}

func (e Entrega) Autor(ctx context.Context, w WI, sha string) (string, string, bool) {
	if !esSHA(sha) {
		return "", "", false
	}
	out, err := salidaGit(ctx, gitNeutro(e.repoDe(w), "log", "-1", "--format=%an%x00%ae", sha))
	p := strings.SplitN(out, "\x00", 2)
	if err != nil || len(p) != 2 || strings.TrimSpace(p[0]) == "" {
		return "", "", false
	}
	return p[0], strings.TrimSpace(p[1]), true
}

// Cambios lista lo que el commit cambia desde el commit del alta, que está en el estado de
// boxd. No mira el worktree: un archivo sin commitear no llega al PR y no cuenta.
func (e Entrega) Cambios(ctx context.Context, w WI, sha string) ([]string, error) {
	repo := e.repoDe(w)
	if !esSHA(w.BaseSHA) {
		return nil, &Error{Codigo: "git", Mensaje: "the state does not have the box-creation commit: pass it with `boxd box create ... --base-commit SHA`"}
	}
	if !tieneCommit(ctx, repo, sha) || !tieneCommit(ctx, repo, w.BaseSHA) {
		return nil, &Error{Codigo: "git", Mensaje: "the box-creation commit (" + corto(w.BaseSHA) + ") is not in the history of " + corto(sha)}
	}
	c := comandoArgv(ctx, gitNeutro(repo, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", w.BaseSHA+"..."+sha))
	out, err := c.Output()
	if err != nil {
		return nil, &Error{Codigo: "git", Mensaje: "could not compare " + corto(sha) + " with the box-creation commit (" + corto(w.BaseSHA) + "): they have no common history"}
	}
	var lista []string
	for _, x := range bytes.Split(out, []byte{0}) {
		if r := string(x); r != "" && r != ".caja" && !strings.HasPrefix(r, ".caja/") {
			lista = append(lista, r)
		}
	}
	return lista, nil
}

func (e Entrega) Importar(ctx context.Context, w WI) (string, error) {
	if _, err := os.Lstat(filepath.Join(w.Worktree, ".git")); err != nil {
		return "", nil
	}
	return e.importar(ctx, w, false)
}

// importar trae al repo de boxd el HEAD de la caja y la punta de la rama destino que la
// caja conoce. conIndice suma el commit del índice que deja migrar (refIndiceCaja).
func (e Entrega) importar(ctx context.Context, w WI, conIndice bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	repo := e.repoDe(w)
	if err := asegurarRepo(ctx, repo); err != nil {
		return "", err
	}
	g, err := e.cabeza(ctx, w)
	if err != nil {
		return "", err
	}
	// Lo que boxd ya tiene no se pide (y si se pidiera, las exclusiones lo sacarían del
	// bundle): alcanza con anotar el ref.
	type pedido struct{ nombre, destino string }
	var pedir []pedido
	pideHead := !tieneCommit(ctx, repo, g.SHA)
	if pideHead {
		pedir = append(pedir, pedido{"HEAD", refLlegando})
	} else if _, err := salidaGit(ctx, gitNeutro(repo, "update-ref", refLlegando, g.SHA)); err != nil {
		return "", errEntrega("could not record the commit: " + mensajeDe(err))
	}
	if conIndice {
		pedir = append(pedir, pedido{refIndiceCaja, refIndice})
	}
	if w.PRTarget != "" && ramaValida(w.PRTarget) {
		nombre := "refs/remotes/origin/" + w.PRTarget
		if u, err := e.Store.ubicar(w); err == nil {
			if s := u.ref(nombre); s != "" && refDe(ctx, repo, refDestino) != s {
				if tieneCommit(ctx, repo, s) {
					_, _ = salidaGit(ctx, gitNeutro(repo, "update-ref", refDestino, s))
				} else {
					pedir = append(pedir, pedido{nombre, refDestino})
				}
			}
		}
	}
	sha := g.SHA
	if len(pedir) > 0 {
		archivo := repo + ".bundle"
		defer os.Remove(archivo)
		var nombres []string
		for _, p := range pedir {
			nombres = append(nombres, p.nombre)
		}
		if err := e.bundle(ctx, w, archivo, nombres); err != nil {
			return "", err
		}
		// El bundle es un dato: se verifica contra el repo de boxd antes de traer nada.
		if _, err := salidaGit(ctx, gitNeutro(repo, "bundle", "verify", "-q", archivo)); err != nil {
			return "", errEntrega("the box bundle does not pass `git bundle verify`: " + mensajeDe(err))
		}
		args := []string{"fetch", "-q", "--no-tags", "--no-write-fetch-head", archivo}
		for _, p := range pedir {
			args = append(args, "+"+p.nombre+":"+p.destino)
		}
		if _, err := salidaGit(ctx, gitNeutro(repo, args...)); err != nil {
			return "", errEntrega("the box bundle could not be imported: " + mensajeDe(err))
		}
		// El commit sale de lo que quedó en el repo de boxd, no de lo que dijo la caja.
		if pideHead {
			if sha = refDe(ctx, repo, refLlegando); sha == "" {
				return "", errEntrega("the box bundle does not carry a commit at HEAD")
			}
		}
	}
	if !tieneCommit(ctx, repo, sha) {
		return "", errEntrega("commit " + corto(sha) + " did not reach the boxd repo")
	}
	if _, err := salidaGit(ctx, gitNeutro(repo, "update-ref", refEntrega, sha)); err != nil {
		return "", errEntrega("could not record the imported commit: " + mensajeDe(err))
	}
	return sha, nil
}

// conocidos son las exclusiones del bundle: lo que boxd ya tiene no viaja de nuevo.
func conocidos(ctx context.Context, repo string) []string {
	var excluir []string
	if out, err := salidaGit(ctx, gitNeutro(repo, "for-each-ref", "--format=%(objectname)", "refs/cajas/")); err == nil {
		vistos := map[string]bool{}
		for _, s := range strings.Fields(out) {
			if esSHA(s) && !vistos[s] {
				vistos[s] = true
				excluir = append(excluir, "^"+s)
			}
		}
	}
	return excluir
}

func (e Entrega) bundle(ctx context.Context, w WI, archivo string, nombres []string) error {
	excluir := conocidos(ctx, e.repoDe(w))
	if e.Docker == nil || w.ID == "" {
		return e.bundleDeEspejo(ctx, w, archivo, nombres, excluir)
	}
	f, err := os.OpenFile(archivo, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	pedir := func(excl []string) error {
		argv := append([]string{"git", "bundle", "create", "-"}, nombres...)
		_, err := e.enCaja(ctx, w, f, append(argv, excl...)...)
		return err
	}
	err = pedir(excluir)
	if err != nil && len(excluir) > 0 {
		if er, ok := err.(*Error); !ok || er.Codigo != "sin_datos" {
			err = pedir(nil)
		}
	}
	return err
}

// bundleDeEspejo es el camino sin caja. Copia los archivos de objetos del clon a un repo de
// boxd (confinado, sin seguir enlaces, y negándose si el clon declara alternates) y arma el
// bundle ahí: el git de boxd nunca abre el directorio de objetos del agente.
func (e Entrega) bundleDeEspejo(ctx context.Context, w WI, archivo string, nombres, excluir []string) error {
	g, u, err := e.Store.leerGit(w)
	if err != nil {
		return err
	}
	espejo := strings.TrimSuffix(e.repoDe(w), ".git") + ".espejo.git"
	if err := asegurarRepo(ctx, espejo); err != nil {
		return err
	}
	if err := copiarObjetos(u, filepath.Join(espejo, "objects")); err != nil {
		return err
	}
	for _, n := range nombres {
		sha := g.SHA
		if n != "HEAD" {
			sha = u.ref(n)
		}
		if !esSHA(sha) {
			return errEntrega("the clone does not have " + n)
		}
		if _, err := salidaGit(ctx, gitNeutro(espejo, "update-ref", "--no-deref", n, sha)); err != nil {
			return errEntrega("the objects of " + corto(sha) + " are not complete in the clone (shallow, partial or with alternates?): " + mensajeDe(err))
		}
	}
	var excl []string
	for _, x := range excluir {
		if tieneCommit(ctx, espejo, strings.TrimPrefix(x, "^")) {
			excl = append(excl, x)
		}
	}
	args := append(append([]string{"bundle", "create", "-q", archivo}, nombres...), excl...)
	if _, err := salidaGit(ctx, gitNeutro(espejo, args...)); err != nil {
		return errEntrega("could not build the bundle: " + mensajeDe(err))
	}
	return nil
}

// copiarObjetos copia objects/ del clon al espejo: solo archivos comunes, tramo por tramo
// sin enlaces. Los objetos y los packs no cambian de contenido: lo que ya está no se recopia.
func copiarObjetos(u ubicGit, destino string) error {
	r, err := abrirRaiz(u.raiz)
	if err != nil {
		return err
	}
	defer r.Cerrar()
	objetos := filepath.Join(u.comun, "objects")
	for _, alt := range []string{"info/alternates", "info/http-alternates"} {
		if b, err := r.Leer(filepath.Join(objetos, alt), 1<<20); err == nil && len(bytes.TrimSpace(b)) > 0 {
			return &Error{Codigo: "alternates", Mensaje: "the clone declares objects in another directory (objects/" + alt + "): boxd does not follow them. Make a full clone"}
		} else if err != nil && !os.IsNotExist(err) {
			return &Error{Codigo: "alternates", Mensaje: "objects/" + alt + " cannot be read as a regular file: " + err.Error()}
		}
	}
	var andar func(rel string, nivel int) error
	andar = func(rel string, nivel int) error {
		ents, err := r.Listar(filepath.Join(objetos, rel))
		if err != nil {
			return errEntrega("could not read objects/" + rel + " of the clone: " + err.Error())
		}
		for _, x := range ents {
			hijo := filepath.Join(rel, x.Name())
			switch {
			case x.IsDir():
				if nivel == 0 && x.Name() == "info" {
					continue
				}
				if nivel >= 2 {
					continue
				}
				if err := andar(hijo, nivel+1); err != nil {
					return err
				}
			case x.Type().IsRegular():
				if strings.HasPrefix(x.Name(), "tmp_") || strings.HasSuffix(x.Name(), ".lock") {
					continue
				}
				dst := filepath.Join(destino, hijo)
				info, err := x.Info()
				if err != nil {
					continue
				}
				if st, e := os.Stat(dst); e == nil && st.Size() == info.Size() {
					continue
				}
				b, err := r.Leer(filepath.Join(objetos, hijo), 8<<30)
				if err != nil {
					return errEntrega("could not copy objects/" + hijo + ": " + err.Error())
				}
				if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(dst+".tmp", b, 0o444); err != nil {
					return err
				}
				if err := os.Rename(dst+".tmp", dst); err != nil {
					return err
				}
			}
			// Un enlace simbólico no se copia: no es un objeto.
		}
		return nil
	}
	return andar("", 0)
}

// ClonParaMontar es el .git del clon que hay que montarle a una caja de modelo viejo. Sale
// del inventario de boxd y se verifica que el worktree sea de ese clon: lo que diga el
// archivo .git del worktree, solo, no alcanza para montar nada con escritura.
func (s Store) ClonParaMontar(w WI) (string, error) {
	u, err := s.ubicar(w)
	if err != nil {
		return "", err
	}
	if u.comun == u.dir {
		return "", nil
	}
	return u.raiz, nil
}
