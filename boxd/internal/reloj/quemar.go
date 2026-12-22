package reloj

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Quemar: cuando una caja termina de verdad (PR mergeado y confirmado por el tracker),
// en el nodo no queda nada de ella. El trabajo es remoto: el código vive en el remoto y
// en el PR, no en la máquina de los agentes.
//
// Se borra: el contenedor box-<id> con sus volúmenes anónimos, el worktree (git worktree
// remove --force y, si quedó algo, el directorio), la rama local en el clon, y los restos
// por WI del workspace (_capturas/<id> y lo que tenga el id como palabra en el nombre en
// la raíz del workspace). El estado queda como lápida: id, fase, PR, fechas.
//
// No se borra nada si: falta la raíz de los worktrees, el worktree no es hijo directo de
// esa raíz, otro WI vivo usa el mismo worktree, hay cambios sin commitear, o el HEAD no
// está publicado (no es el commit mergeado que vio el tracker, no está en ninguna rama
// remota conocida y el remoto no lo tiene). En esos casos queda quemaBloqueada y se avisa.

// BloqueoQuema dice por qué boxd no quemó una caja terminada: hay trabajo sin publicar.
type BloqueoQuema struct {
	Codigo string `json:"codigo"`
	Motivo string `json:"motivo"`
	TS     string `json:"ts"`
}

// PlanQuema es lo que quemar borraría (ensayo) o borró (con --aplicar).
type PlanQuema struct {
	WI         string   `json:"wi"`
	Fase       Fase     `json:"fase"`
	Contenedor string   `json:"contenedor,omitempty"`
	Worktree   string   `json:"worktree,omitempty"`
	Clon       string   `json:"clon,omitempty"`
	Rama       string   `json:"rama,omitempty"`
	Restos     []string `json:"restos,omitempty"`
	// RestosNoReconocidos: cosas del workspace con el id en el nombre que boxd no creó.
	// Se listan para que una persona decida; quemar no las borra nunca.
	RestosNoReconocidos []string      `json:"restosNoReconocidos,omitempty"`
	Verificado          string        `json:"verificado,omitempty"`
	Bloqueo             *BloqueoQuema `json:"bloqueo,omitempty"`
	Aplicado            bool          `json:"aplicado"`
	Errores             []string      `json:"errores,omitempty"`
}

// Quitador es lo que quemar necesita de docker.
type Quitador interface {
	EstadoCaja(ctx context.Context, id string) string
	Quitar(ctx context.Context, id string) error
}

type Quemador struct {
	// Raiz: el directorio de los worktrees (/home/agent/workspace/wt). Obligatoria.
	Raiz string
	// Workspace: el WORKSPACE del nodo (box.env). Solo con él, y si la raíz cuelga de él, se
	// barren los restos por WI (_capturas/<id>, <algo>-<id>.<ext>). Vacío: no se barre nada
	// fuera del worktree; una raiz-worktrees cualquiera no autoriza a borrar en su padre.
	Workspace string
	Docker    Quitador
	Exec      Ejecutor
	// Remoto devuelve el commit de la rama en el remoto (ls-remote), o vacío. Opcional.
	Remoto func(ctx context.Context, w WI, rama string) string
	Ahora  func() time.Time
}

var ramasProtegidas = map[string]bool{"main": true, "master": true, "qa": true, "develop": true, "dev": true, "HEAD": true}

func (q Quemador) ahora() time.Time {
	if q.Ahora != nil {
		return q.Ahora()
	}
	return time.Now()
}

func (q Quemador) git(ctx context.Context, comoDueño string, args ...string) (string, error) {
	exe := q.Exec
	if exe == nil {
		exe = EjecutorReal
	}
	argv := append([]string{"git", "-c", "safe.directory=*"}, args...)
	if comoDueño != "" {
		pref, _ := prefijoDueño(comoDueño)
		argv = conPrefijo(pref, argv)
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	out, err := exe(ctx, nil, argv)
	return strings.TrimRight(out, "\n"), err
}

// raiz valida la raíz: absoluta, al menos dos niveles (nunca / ni /home) y real.
func (q Quemador) raiz() (string, error) {
	r := strings.TrimSpace(q.Raiz)
	if r == "" {
		return "", &Error{Codigo: "sin_raiz", Mensaje: "falta raiz-worktrees (o WORKSPACE en /etc/agent-box/box.env): sin ella boxd no borra nada"}
	}
	r = filepath.Clean(r)
	if !filepath.IsAbs(r) || strings.Count(r, string(os.PathSeparator)) < 2 {
		return "", &Error{Codigo: "raiz_invalida", Mensaje: "la raíz de los worktrees tiene que ser absoluta y de al menos dos niveles: " + r}
	}
	real, err := filepath.EvalSymlinks(r)
	if err != nil {
		return "", &Error{Codigo: "raiz_invalida", Mensaje: "no existe la raíz de los worktrees " + r}
	}
	return real, nil
}

// hijoDirecto dice si p (ya resuelto) es un hijo directo de raiz.
func hijoDirecto(raiz, p string) bool {
	rel, err := filepath.Rel(raiz, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) &&
		!strings.Contains(rel, string(os.PathSeparator))
}

func reToken(id string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[-_.])` + regexp.QuoteMeta(id) + `([-_.]|$)`)
}

// Planear arma la lista de lo que se borraría y verifica que se pueda. permitirFase deja
// quemar un WI que no está cerrado (olvidar): igual exige que todo esté publicado.
func (q Quemador) Planear(ctx context.Context, st Store, w WI, permitirFase bool) (PlanQuema, error) {
	p := PlanQuema{WI: w.ID, Fase: w.Fase}
	if w.Quemada {
		return p, &Error{Codigo: "ya_quemada", Mensaje: "la caja " + w.ID + " ya se quemó el " + w.QuemadaTS}
	}
	if !permitirFase && w.Fase != Cerrado {
		return p, &Error{Codigo: "no_cerrada", Mensaje: "solo se quema una caja cerrada (PR mergeado confirmado por el tracker): `boxd cerrar --wi " + w.ID + "` primero"}
	}
	raiz, err := q.raiz()
	if err != nil {
		return p, err
	}
	todos, _ := st.Lista()
	bloquear := func(cod, mot string) {
		p.Bloqueo = &BloqueoQuema{Codigo: cod, Motivo: mot, TS: q.ahora().Format(time.RFC3339)}
	}
	if q.Docker != nil && q.Docker.EstadoCaja(ctx, w.ID) != "" {
		p.Contenedor = "box-" + w.ID
	}
	wt := ""
	if w.Worktree != "" {
		limpio := filepath.Clean(w.Worktree)
		if _, err := os.Lstat(limpio); err == nil {
			real, err := filepath.EvalSymlinks(limpio)
			if err != nil || !hijoDirecto(raiz, real) {
				return p, &Error{Codigo: "fuera_de_raiz", Mensaje: "el worktree " + limpio + " no es un hijo directo de " + raiz + ": no se borra"}
			}
			for _, o := range todos {
				if o.ID != w.ID && !o.Quemada && filepath.Clean(o.Worktree) == limpio {
					return p, &Error{Codigo: "worktree_compartido", Mensaje: "el worktree " + limpio + " también es del WI " + o.ID + ": no se borra"}
				}
			}
			wt = real
			p.Worktree = real
		}
	}
	if wt != "" {
		if _, err := os.Stat(filepath.Join(wt, ".git")); err == nil {
			status, err := q.git(ctx, "", "-C", wt, "status", "--porcelain", "--untracked-files=all")
			if err != nil {
				bloquear("git", "git status falló en el worktree: "+Saneado(status))
				return p, nil
			}
			var sucio []string
			for _, l := range strings.Split(status, "\n") {
				if len(l) < 4 {
					continue
				}
				r := strings.TrimSpace(l[3:])
				if r == ".caja" || strings.HasPrefix(r, ".caja/") {
					continue
				}
				sucio = append(sucio, r)
			}
			if len(sucio) > 0 {
				bloquear("cambios_sin_publicar", "hay "+strconv.Itoa(len(sucio))+" archivos sin commitear en el worktree (el primero: "+sucio[0]+")")
				return p, nil
			}
			head, _ := q.git(ctx, "", "-C", wt, "rev-parse", "HEAD")
			head = strings.TrimSpace(head)
			p.Clon, _ = q.git(ctx, "", "-C", wt, "rev-parse", "--path-format=absolute", "--git-common-dir")
			p.Clon = strings.TrimSpace(p.Clon)
			rama, _ := q.git(ctx, "", "-C", wt, "rev-parse", "--abbrev-ref", "HEAD")
			rama = strings.TrimSpace(rama)
			if rama != "HEAD" {
				p.Rama = rama
			}
			switch {
			case head != "" && head == w.HeadMergeado:
				p.Verificado = "HEAD es el commit del PR mergeado que confirmó el tracker"
			default:
				if out, err := q.git(ctx, "", "-C", wt, "branch", "-r", "--contains", head); err == nil && strings.TrimSpace(out) != "" {
					p.Verificado = "HEAD está en una rama remota (" + strings.Fields(out)[0] + ")"
				} else if q.Remoto != nil && p.Rama != "" && q.Remoto(ctx, w, p.Rama) == head {
					p.Verificado = "HEAD es la punta de origin/" + p.Rama + " (ls-remote)"
				}
			}
			if p.Verificado == "" {
				bloquear("rama_sin_publicar", "el commit "+recortarSHA(head)+" del worktree no está en el remoto ni es el del PR mergeado")
				return p, nil
			}
		}
	}
	// Sin worktree (ya se borró a mano) puede quedar la rama local en el clon del repo.
	if p.Worktree == "" && w.Rama != "" && !ramasProtegidas[w.Rama] && w.Rama != w.PRTarget {
		if clon := clonDelRepo(filepath.Dir(raiz), w.Tracker.Repo); clon != "" {
			if punta, err := q.git(ctx, "", "--git-dir="+clon, "rev-parse", "--verify", "-q", "refs/heads/"+w.Rama); err == nil && strings.TrimSpace(punta) != "" {
				punta = strings.TrimSpace(punta)
				p.Rama, p.Clon = w.Rama, clon
				switch {
				case punta == w.HeadMergeado:
					p.Verificado = "la rama local apunta al commit del PR mergeado que confirmó el tracker"
				default:
					if out, err := q.git(ctx, "", "--git-dir="+clon, "branch", "-r", "--contains", punta); err == nil && strings.TrimSpace(out) != "" {
						p.Verificado = "la punta de la rama local está en una rama remota (" + strings.Fields(out)[0] + ")"
					} else if q.Remoto != nil && q.Remoto(ctx, WI{ID: w.ID, Worktree: filepath.Dir(clon)}, w.Rama) == punta {
						p.Verificado = "la rama local es la punta de origin/" + w.Rama + " (ls-remote)"
					}
				}
				if p.Verificado == "" {
					bloquear("rama_sin_publicar", "el worktree ya no está, pero la rama local "+w.Rama+" de "+w.Tracker.Repo+" está en "+recortarSHA(punta)+", que no está en el remoto ni es el commit del PR mergeado")
					return p, nil
				}
			}
		}
	}
	p.Restos, p.RestosNoReconocidos = q.restos(raiz, w)
	return p, nil
}

// clonDelRepo es el .git del clon del repo en la raíz del workspace (<workspace>/<repo>/.git),
// o vacío. El nombre sale del tracker: sin barras ni puntos al principio.
func clonDelRepo(ws, repo string) string {
	if repo == "" || strings.ContainsAny(repo, "/\\") || strings.HasPrefix(repo, ".") {
		return ""
	}
	d := filepath.Join(ws, repo, ".git")
	if st, err := os.Stat(d); err == nil && st.IsDir() {
		return d
	}
	return ""
}

func recortarSHA(s string) string {
	if len(s) > 10 {
		return s[:10]
	}
	return o(s, "(sin HEAD)")
}

// restosConocidos es la lista CERRADA de lo que se borra fuera del worktree. boxd mismo no
// crea nada por WI fuera del worktree (sus reportes y evidencia van a <worktree>/.caja/, que
// se va con el worktree, y su estado vive en el estado-dir). Lo único reconocido es la
// carpeta de capturas que dejan los e2e de la caja en el workspace del nodo. Agregar un
// patrón acá es la única forma de que quemar borre algo más.
var restosConocidos = []func(ws, id string) string{
	func(ws, id string) string { return filepath.Join(ws, "_capturas", id) },
}

// restos separa lo que se borra (patrones de restosConocidos que existen) de lo que solo se
// lista: cualquier otra entrada de la raíz del workspace con el id como palabra en el nombre
// (descripcion-<id>.md, e2e-<id>, <repo>-<id>.bundle). Esas las creó otra cosa (el agente, una
// persona) y pueden ser de otro trabajo: no se tocan.
func (q Quemador) restos(raiz string, w WI) (borrar, noReconocidos []string) {
	ws := filepath.Dir(raiz)
	if q.Workspace == "" {
		return nil, nil
	}
	if real, err := filepath.EvalSymlinks(q.Workspace); err != nil || real != ws {
		return nil, nil
	}
	for _, f := range restosConocidos {
		if c := f(ws, w.ID); esDirReal(c) {
			borrar = append(borrar, c)
		}
	}
	if len(w.ID) < 4 {
		return borrar, nil
	}
	re := reToken(w.ID)
	ents, _ := os.ReadDir(ws)
	for _, e := range ents {
		if p := filepath.Join(ws, e.Name()); re.MatchString(e.Name()) && p != raiz {
			noReconocidos = append(noReconocidos, p)
		}
	}
	return borrar, noReconocidos
}

func esDirReal(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.IsDir()
}

// Quemar borra todo lo de la caja. Sin aplicar devuelve el plan (ensayo). Si el plan
// trae un bloqueo, no borra nada: deja quemaBloqueada en el estado y devuelve el código.
func (q Quemador) Quemar(ctx context.Context, st Store, id string, aplicar, permitirFase bool) (PlanQuema, error) {
	w, err := st.Load(id)
	if err != nil {
		return PlanQuema{WI: id}, err
	}
	suelta, ocupado, err := st.Trabar(id, false)
	if err != nil {
		return PlanQuema{WI: id}, err
	}
	if ocupado {
		return PlanQuema{WI: id}, &Error{Codigo: "en_curso", Mensaje: "boxd está corriendo algo sobre " + id}
	}
	defer suelta()
	p, err := q.Planear(ctx, st, w, permitirFase)
	if err != nil {
		return p, err
	}
	if p.Bloqueo != nil {
		if aplicar {
			w.QuemaBloqueada = p.Bloqueo
			w.evento(q.ahora(), "quemar", "bloqueada", p.Bloqueo.Motivo)
			_ = st.Save(w)
		}
		return p, &Error{Codigo: p.Bloqueo.Codigo, Mensaje: "no se quema " + id + ": " + p.Bloqueo.Motivo + ". Queda cerrable con cambios sin publicar: publicalos o descartalos a mano"}
	}
	if !aplicar {
		return p, nil
	}
	raiz, err := q.raiz()
	if err != nil {
		return p, err
	}
	if p.Contenedor != "" {
		if err := q.Docker.Quitar(ctx, id); err != nil {
			p.Errores = append(p.Errores, "contenedor: "+err.Error())
		}
	}
	if p.Worktree != "" {
		if p.Clon != "" {
			if out, err := q.git(ctx, p.Worktree, "--git-dir="+p.Clon, "worktree", "remove", "--force", p.Worktree); err != nil {
				p.Errores = append(p.Errores, "git worktree remove: "+Saneado(out))
			}
		}
		// Lo que git dejó (ignorados, node_modules): el directorio, revalidado.
		if real, err := filepath.EvalSymlinks(p.Worktree); err == nil {
			if hijoDirecto(raiz, real) {
				if err := os.RemoveAll(real); err != nil {
					p.Errores = append(p.Errores, "borrar worktree: "+err.Error())
				}
			}
		}
		if p.Clon != "" {
			_, _ = q.git(ctx, p.Clon, "--git-dir="+p.Clon, "worktree", "prune")
		}
	}
	if p.Rama != "" && p.Clon != "" && !ramasProtegidas[p.Rama] && p.Rama != w.PRTarget {
		if out, err := q.git(ctx, p.Clon, "--git-dir="+p.Clon, "branch", "-D", p.Rama); err != nil {
			p.Errores = append(p.Errores, "rama local: "+Saneado(out))
		}
	}
	ws := filepath.Dir(raiz)
	for _, r := range p.Restos {
		rel, err := filepath.Rel(ws, r)
		ok := err == nil && rel == filepath.Join("_capturas", id)
		if !ok {
			p.Errores = append(p.Errores, "resto fuera del workspace, no se borra: "+r)
			continue
		}
		if err := os.RemoveAll(r); err != nil {
			p.Errores = append(p.Errores, "resto: "+err.Error())
		}
	}
	ts := q.ahora().Format(time.RFC3339)
	lapida := WI{ID: w.ID, Fase: w.Fase, PR: w.PR, Quemada: true, QuemadaTS: ts, Actualizado: ts}
	detalle := "contenedor, worktree, rama local y restos borrados"
	if len(p.Errores) > 0 {
		detalle += "; con errores: " + strings.Join(p.Errores, "; ")
	}
	lapida.evento(q.ahora(), "quemar", "quemada", detalle)
	if err := st.Save(lapida); err != nil {
		return p, err
	}
	p.Aplicado = true
	return p, nil
}

// RaizDeBoxEnv lee WORKSPACE de /etc/agent-box/box.env y devuelve WORKSPACE/wt.
func RaizDeBoxEnv(ruta string) string {
	if ws := WorkspaceDeBoxEnv(ruta); ws != "" {
		return filepath.Join(ws, "wt")
	}
	return ""
}

// WorkspaceDeBoxEnv lee WORKSPACE de box.env: absoluto y distinto de /, o vacío.
func WorkspaceDeBoxEnv(ruta string) string {
	f, err := os.Open(ruta)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if v, ok := strings.CutPrefix(l, "WORKSPACE="); ok {
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if v == "" || !filepath.IsAbs(v) || filepath.Clean(v) == "/" {
				return ""
			}
			return filepath.Clean(v)
		}
	}
	return ""
}

// LsRemote arma el Remoto de un Quemador: el commit de la rama en origin, leído como lo
// hace el preflight (en el contenedor de los agentes si hay uno, si no como el dueño del
// worktree). Vacío si no se pudo leer.
func LsRemote(contenedor, usuario string, exe Ejecutor) func(context.Context, WI, string) string {
	if exe == nil {
		exe = EjecutorReal
	}
	return func(ctx context.Context, w WI, rama string) string {
		ctx, cancel := context.WithTimeout(ctx, PreflightTimeout)
		defer cancel()
		ref := "refs/heads/" + rama
		var argv []string
		if contenedor != "" {
			url, err := exe(ctx, nil, []string{"git", "-c", "safe.directory=" + w.Worktree, "-C", w.Worktree, "remote", "get-url", "origin"})
			url = strings.TrimSpace(url)
			if err != nil || url == "" {
				return ""
			}
			argv = []string{"docker", "exec"}
			if usuario != "" {
				argv = append(argv, "-u", usuario)
			}
			argv = append(argv, contenedor, "env", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "git", "ls-remote", url, ref)
		} else {
			pref, _ := prefijoDueño(w.Worktree)
			argv = conPrefijo(pref, []string{"git", "-c", "safe.directory=" + w.Worktree, "-C", w.Worktree, "ls-remote", "origin", ref})
		}
		out, err := exe(ctx, nil, argv)
		if err != nil {
			return ""
		}
		for _, l := range strings.Split(out, "\n") {
			c := strings.Fields(l)
			if len(c) == 2 && c[1] == ref {
				return c[0]
			}
		}
		return ""
	}
}
