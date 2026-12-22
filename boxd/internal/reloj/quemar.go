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
	WI         string `json:"wi"`
	Fase       Fase   `json:"fase"`
	Contenedor string `json:"contenedor,omitempty"`
	Worktree   string `json:"worktree,omitempty"`
	Clon       string `json:"clon,omitempty"`
	Rama       string `json:"rama,omitempty"`
	// Repo: el repo de boxd del WI (lo que importó de la caja). Vive en el estado.
	Repo   string   `json:"repo,omitempty"`
	Restos []string `json:"restos,omitempty"`
	// RestosNoReconocidos: cosas del workspace con el id en el nombre que boxd no creó.
	// Se listan para que una persona decida; quemar no las borra nunca.
	RestosNoReconocidos []string      `json:"restosNoReconocidos,omitempty"`
	Verificado          string        `json:"verificado,omitempty"`
	Bloqueo             *BloqueoQuema `json:"bloqueo,omitempty"`
	Aplicado            bool          `json:"aplicado"`
	Errores             []string      `json:"errores,omitempty"`
	// enlace: la entrada del worktree adentro del clon, relativa a él (worktrees/<nombre>).
	enlace string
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
	// Entrega trae el commit de la caja si boxd todavía no lo tiene. Nil: sin caja (espejo).
	Entrega *Entrega
	Ahora   func() time.Time
}

var ramasProtegidas = map[string]bool{"main": true, "master": true, "qa": true, "develop": true, "dev": true, "HEAD": true}

func (q Quemador) entrega(st Store) Entrega {
	if q.Entrega != nil {
		e := *q.Entrega
		e.Store = st
		return e
	}
	return Entrega{Store: st}
}

// contenidoEnDestino dice si el commit ya está en la rama destino del remoto. La punta se
// le pregunta al remoto (ls-remote); la cuenta se hace en el repo de boxd, y solo si boxd
// tiene ese commit: un id de commit no se puede falsificar, un ref del clon sí.
func contenidoEnDestino(ctx context.Context, q Quemador, repo string, w WI, sha string) string {
	if q.Remoto == nil || !esSHA(sha) || w.PRTarget == "" || !ramaValida(w.PRTarget) {
		return ""
	}
	punta := q.Remoto(ctx, w, w.PRTarget)
	if !esSHA(punta) || !tieneCommit(ctx, repo, punta) || !tieneCommit(ctx, repo, sha) {
		return ""
	}
	if comandoArgv(ctx, gitNeutro(repo, "merge-base", "--is-ancestor", sha, punta)).Run() != nil {
		return ""
	}
	return "HEAD está contenido en origin/" + w.PRTarget + " (ls-remote)"
}

func (q Quemador) ahora() time.Time {
	if q.Ahora != nil {
		return q.Ahora()
	}
	return time.Now()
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
		if _, err := os.Lstat(filepath.Join(wt, ".git")); err != nil {
			// Sin .git no hay forma de saber si hay trabajo sin publicar: no se supone que no.
			// Solo se deja borrar un directorio vacío (o con nada más que .caja).
			ents, e := os.ReadDir(wt)
			if e != nil {
				bloquear("git", "no se pudo leer el worktree: "+e.Error())
				return p, nil
			}
			for _, x := range ents {
				if x.Name() != ".caja" {
					bloquear("git", "el worktree no tiene .git y tiene archivos (el primero: "+x.Name()+"): boxd no puede saber si hay trabajo sin publicar")
					return p, nil
				}
			}
		} else {
			// Nada de esto corre git en el worktree: HEAD, la rama y el índice se leen como
			// archivos (confinado) y se comparan en el repo de boxd.
			if st.Workspace == "" {
				st.Workspace = q.Workspace
			}
			ent := q.entrega(st)
			leido, u, err := st.leerGit(w)
			if err != nil {
				bloquear("git", "no se pudo leer el repo del worktree: "+mensajeDe(err))
				return p, nil
			}
			repoObs := ent.repoDe(w)
			if _, err := ent.importar(ctx, w, false); err != nil {
				bloquear("git", "boxd no tiene el commit "+recortarSHA(leido.SHA)+" de la caja y no lo pudo traer: "+mensajeDe(err))
				return p, nil
			}
			cambios, err := estadoArbol(ctx, repoObs, wt, leido.SHA, true, excluirDe(repoObs, u))
			if err != nil {
				bloquear("git", "no se pudo comparar el worktree con su commit: "+mensajeDe(err))
				return p, nil
			}
			var sucio []string
			for _, c := range cambios {
				if c.ruta == ".caja" || strings.HasPrefix(c.ruta, ".caja/") {
					continue
				}
				sucio = append(sucio, c.ruta)
			}
			if len(sucio) > 0 {
				bloquear("cambios_sin_publicar", "hay "+strconv.Itoa(len(sucio))+" archivos sin commitear en el worktree (el primero: "+sucio[0]+")")
				return p, nil
			}
			// Lo que está solo en stage (el archivo del worktree volvió a ser el del commit)
			// no aparece arriba: se mira el índice de la caja contra su commit.
			staged, err := enStage(ctx, repoObs, u, leido.SHA)
			if err != nil {
				bloquear("git", mensajeDe(err))
				return p, nil
			}
			if len(staged) > 0 {
				bloquear("cambios_sin_publicar", "hay "+strconv.Itoa(len(staged))+" archivos con cambios en stage sin commitear (el primero: "+staged[0]+")")
				return p, nil
			}
			head := leido.SHA
			// Clon propio: el .git vive adentro del worktree y se va con él. No hay
			// entrada de worktree ni rama local que borrar en otro lado. En el modelo viejo
			// el clon es el del inventario de boxd (ubicar), no el que diga el worktree.
			if u.comun != u.dir {
				p.Clon, p.enlace = u.raiz, u.dir
			}
			p.Rama = leido.Rama
			switch {
			case head != "" && head == w.HeadMergeado:
				p.Verificado = "HEAD es el commit del PR mergeado que confirmó el tracker"
			default:
				// La prueba sale del remoto de verdad (ls-remote a la URL del harness), no de
				// los refs/remotes del clon, que escribe el agente.
				if q.Remoto != nil && p.Rama != "" && q.Remoto(ctx, w, p.Rama) == head {
					p.Verificado = "HEAD es la punta de origin/" + p.Rama + " (ls-remote)"
				} else if q.Remoto != nil && w.Rama != "" && w.Rama != p.Rama && q.Remoto(ctx, w, w.Rama) == head {
					// El push salió del repo de boxd a la rama del estado: el clon de la
					// caja no se entera, y su rama local puede llamarse distinto.
					p.Verificado = "HEAD es la punta de origin/" + w.Rama + " (ls-remote)"
				} else if d := contenidoEnDestino(ctx, q, repoObs, w, head); d != "" {
					p.Verificado = d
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
			u := ubicGit{raiz: clon, dir: ".", comun: "."}
			if punta := u.ref("refs/heads/" + w.Rama); esSHA(punta) {
				p.Rama, p.Clon = w.Rama, clon
				switch {
				case punta == w.HeadMergeado:
					p.Verificado = "la rama local apunta al commit del PR mergeado que confirmó el tracker"
				default:
					if d := contenidoEnDestino(ctx, q, st.Repo(w.ID), w, punta); d != "" {
						p.Verificado = "la punta de la rama local: " + d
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
	if repo := st.Repo(w.ID); esDirReal(repo) {
		p.Repo = repo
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
		// El directorio entero (con ignorados y node_modules), revalidado.
		if real, err := filepath.EvalSymlinks(p.Worktree); err == nil {
			if hijoDirecto(raiz, real) {
				if err := os.RemoveAll(real); err != nil {
					p.Errores = append(p.Errores, "borrar worktree: "+err.Error())
				}
			}
		}
		// La entrada del worktree en el clon (lo que haría `git worktree prune`), sin
		// correr git en ese clon: en el modelo viejo la caja lo tuvo montado con escritura.
		if p.Clon != "" && filepath.Dir(p.enlace) == "worktrees" {
			if r, err := abrirRaiz(p.Clon); err != nil {
				p.Errores = append(p.Errores, "entrada del worktree en el clon: "+err.Error())
			} else {
				if err := r.BorrarArbol(p.enlace); err != nil {
					p.Errores = append(p.Errores, "entrada del worktree en el clon: "+err.Error())
				}
				r.Cerrar()
			}
		}
	}
	if p.Rama != "" && p.Clon != "" && !ramasProtegidas[p.Rama] && p.Rama != w.PRTarget {
		if err := borrarRamaLocal(p.Clon, p.Rama); err != nil {
			p.Errores = append(p.Errores, "rama local: "+err.Error())
		}
	}
	if p.Repo != "" && p.Repo == st.Repo(id) {
		if err := os.RemoveAll(p.Repo); err != nil {
			p.Errores = append(p.Errores, "repo de boxd: "+err.Error())
		}
		_ = os.Remove(p.Repo + ".bundle")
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
	lapida := WI{ID: w.ID, Fase: w.Fase, PR: w.PR, Modelo: w.Modelo, Quemada: true, QuemadaTS: ts, Actualizado: ts}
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
		url := urlRemoto(ctx, exe, w)
		if url == "" || !ramaValida(rama) {
			return ""
		}
		var argv []string
		if contenedor != "" {
			argv = []string{"docker", "exec"}
			if usuario != "" {
				argv = append(argv, "-u", usuario)
			}
			argv = append(argv, contenedor, "env", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "git", "ls-remote", "--", url, ref)
		} else {
			pref, _ := prefijoDueño(w.Worktree)
			argv = conPrefijo(pref, argvLsRemote(url, ref))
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
