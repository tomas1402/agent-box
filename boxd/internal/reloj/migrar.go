package reloj

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Recreador es lo que migrar necesita de docker.
type Recreador interface {
	EstadoCaja(ctx context.Context, id string) string
	Arrancar(ctx context.Context, id string, dns []string) error
	Parar(ctx context.Context, id string) error
	Renombrar(ctx context.Context, de, a string) error
	Quitar(ctx context.Context, id string) error
	Crear(ctx context.Context, s Spec) error
	Montajes(id string) ([]string, error)
}

// Migracion pasa una caja del modelo viejo (un `git worktree` con el .git del clon montado
// con escritura) al de clon propio. No es un alta: conserva el estado entero (historial,
// plan, veredicto, commit del alta, rama, PR) y lo que haya sin commitear en el worktree.
// Si algo falla, deja todo como estaba: el worktree y la caja.
type Migracion struct {
	Docker Recreador
	// Entrega le pide a la caja el bundle con el commit y el índice. Tiene que tener Docker.
	Entrega Entrega
	// Spec arma la caja nueva con lo del nodo (imagen, red, DNS, herramientas). Sin el
	// montaje del .git del clon.
	Spec  func(w WI) (Spec, error)
	DNS   []string
	Ahora func() time.Time
}

// MigracionRota queda en el estado cuando migrar falló y no pudo deshacer todo.
type MigracionRota struct {
	Detalle string `json:"detalle"`
	TS      string `json:"ts"`
}

type ResultadoMigracion struct {
	WI     string `json:"wi"`
	Modelo string `json:"modelo"`
	Codigo string `json:"codigo,omitempty"`
	// Convertir: el worktree es un `git worktree` y se convierte en un clon propio, en el lugar.
	Convertir bool `json:"convertir"`
	// Clon: el .git del clon del que colgaba el worktree, según el inventario de boxd. No
	// se toca; queda con la entrada del worktree hasta un `git worktree prune`.
	Clon     string   `json:"clon,omitempty"`
	Commit   string   `json:"commit,omitempty"`
	Remoto   string   `json:"remoto,omitempty"`
	Montajes []string `json:"montajes,omitempty"`
	Recreada bool     `json:"recreada"`
	// Deshecho: la migración falló y se volvió atrás (worktree y caja como estaban).
	Deshecho bool     `json:"deshecho,omitempty"`
	Avisos   []string `json:"avisos,omitempty"`
}

func (m Migracion) ahora() time.Time {
	if m.Ahora != nil {
		return m.Ahora()
	}
	return time.Now()
}

func errMigrar(cod, msj string) error { return &Error{Codigo: cod, Mensaje: msj} }

const sufijoPrevia = "-previa"

// fotoDeLaCaja es lo que se leyó con la caja detenida: es lo que se convierte.
type fotoDeLaCaja struct {
	git    gitLeido
	indice []byte
	enlace []byte // el archivo .git original, para volver atrás
}

// Migrar convierte la caja. Sin aplicar devuelve lo que haría.
//
// El commit y el índice se le piden a la caja como bundle. Después se detiene la caja y,
// recién con ella detenida, se releen HEAD, la rama y el índice: si no son los del bundle
// (alguien commiteó en el medio), se vuelve a pedir. Se convierte lo que se leyó detenido.
// La caja vieja no se borra: se renombra, y solo se quita cuando la nueva existe y sus
// montajes reales no exponen ningún .git ajeno. Cualquier falla deshace todo.
func (m Migracion) Migrar(ctx context.Context, st Store, id string, aplicar bool) (res ResultadoMigracion, err error) {
	res = ResultadoMigracion{WI: id}
	suelta, ocupado, err := st.Trabar(id, false)
	if err != nil {
		return res, err
	}
	if ocupado {
		return res, &Error{Codigo: "en_curso", Mensaje: "boxd is running something on " + id}
	}
	defer suelta()
	w, err := st.Load(id)
	if err != nil {
		return res, err
	}
	res.Modelo = w.Modelo
	switch {
	case w.Quemada:
		return res, errMigrar("ya_quemada", "box "+id+" has already been burned")
	case w.Modelo == ModeloClon:
		return res, errMigrar("ya_migrada", "box "+id+" is already an own clone")
	case w.MigracionRota != nil:
		return res, errMigrar("migracion_rota", w.MigracionRota.Detalle+". Once it is solved by hand: `boxd migrate --wi "+id+" --resolved`")
	}
	if _, err := os.Lstat(filepath.Join(w.Worktree, ".git")); err != nil {
		return res, errMigrar("migrar_sin_repo", "worktree "+w.Worktree+" does not exist or is not a git repo")
	}
	// El clon sale del inventario de boxd y el worktree tiene que ser suyo (ubicar).
	previo, u, err := st.leerGit(w)
	if err != nil {
		return res, err
	}
	res.Commit = previo.SHA
	res.Convertir = Enlazado(w.Worktree)
	if res.Convertir {
		res.Clon = u.raiz
	}
	// La URL del remoto sale del harness pineado, no del clon.
	res.Remoto = RemotoDeWI(w)
	if !aplicar {
		res.Codigo = "seco"
		return res, nil
	}
	if m.Docker == nil || m.Spec == nil {
		return res, errMigrar("uso", "migrate requires --docker --apply: it has to recreate the box and check its mounts")
	}
	spec, err := m.Spec(w)
	if err != nil {
		return res, err
	}
	if x := montajeDeGitAjeno(spec.Montajes, w.Worktree); x != "" {
		return res, errMigrar("migrar_montajes", "the new box would mount "+x)
	}
	estadoPrevio := m.Docker.EstadoCaja(ctx, id)
	if m.Docker.EstadoCaja(ctx, id+sufijoPrevia) != "" {
		return res, errMigrar("migrar_a_medias", "box-"+id+sufijoPrevia+" exists from a previous migration: check it and delete it before repeating")
	}
	raiz, err := abrirRaiz(w.Worktree)
	if err != nil {
		return res, err
	}
	defer raiz.Cerrar()

	// Lo que hay que deshacer si algo falla, en orden inverso. Cada paso dice si pudo: una
	// vuelta atrás a medias no se informa como "deshecho".
	var deshacer []func() error
	defer func() {
		if err == nil {
			return
		}
		var rotos []string
		for i := len(deshacer) - 1; i >= 0; i-- {
			if e := deshacer[i](); e != nil {
				rotos = append(rotos, mensajeDe(e))
			}
		}
		res.Recreada, res.Modelo = false, ModeloViejo
		if len(rotos) == 0 {
			res.Deshecho = true
			return
		}
		detalle := "migrate failed (" + mensajeDe(err) + ") and could not be rolled back: " + strings.Join(rotos, "; ")
		res.Codigo = "migracion_rota"
		if roto, e := st.Load(id); e == nil {
			ahora := m.ahora()
			roto.MigracionRota = &MigracionRota{Detalle: detalle, TS: ahora.Format(time.RFC3339)}
			roto.evento(ahora, "migrar", "migracion_rota", detalle)
			roto.Actualizado = ahora.Format(time.RFC3339)
			if e := st.Save(roto); e != nil {
				detalle += "; and it could not be recorded in the state: " + e.Error()
			}
		}
		err = &Error{Codigo: "migracion_rota", Mensaje: detalle + ". Check by hand the .git of " + w.Worktree + " and the boxes box-" + id + " and box-" + id + sufijoPrevia + "; then `boxd migrate --wi " + id + " --resolved`"}
	}()
	volverAArrancar := func() error {
		// EstadoCaja devuelve vacío tanto si la caja no existe como si docker no contestó:
		// vacío no es "apagada". Se actúa igual y después se confirma; sin confirmación la
		// vuelta atrás no se da por hecha.
		ahora := m.Docker.EstadoCaja(ctx, id)
		switch {
		case estadoPrevio == "":
			return nil // no había caja: la nueva, si se creó, la borra otro paso
		case estadoPrevio == "running":
			if ahora != "running" {
				if e := m.Docker.Arrancar(ctx, id, m.DNS); e != nil {
					return errMigrar("migrar_git", "could not start box-"+id+": "+mensajeDe(e))
				}
			}
			if fin := m.Docker.EstadoCaja(ctx, id); fin != "running" {
				return errMigrar("migrar_git", "could not confirm that box-"+id+" is running again (state: "+o(fin, "unknown")+")")
			}
		default:
			// Estaba apagada y migrar la pudo haber arrancado para pedirle el bundle.
			var errParar error
			if ahora == "running" || ahora == "" {
				errParar = m.Docker.Parar(ctx, id)
			}
			if fin := m.Docker.EstadoCaja(ctx, id); fin == "" || fin == "running" {
				detalle := "box-" + id + " was off and it could not be confirmed that it was left off again (state: " + o(fin, "unknown") + ")"
				if errParar != nil {
					detalle += ": " + mensajeDe(errParar)
				}
				return errMigrar("migrar_git", detalle)
			}
		}
		return nil
	}
	deshacer = append(deshacer, volverAArrancar)

	var foto fotoDeLaCaja
	nombre, mail := "", ""
	if res.Convertir {
		if estadoPrevio == "" {
			return res, errMigrar("caja_ausente", "there is no box-"+id+": the commit and the index are requested from the box. `boxd --docker --apply box create` recreates it")
		}
		if m.Entrega.Docker == nil {
			return res, errMigrar("uso", "migrate needs the box to ask it for the bundle")
		}
		foto, nombre, mail, err = m.fotografiar(ctx, st, w, u)
		if err != nil {
			return res, err
		}
		res.Commit = foto.git.SHA
	} else if estadoPrevio == "running" {
		if err = m.Docker.Parar(ctx, id); err != nil {
			return res, err
		}
	}

	if res.Convertir {
		tmp := st.Repo(id) + ".migrando"
		_ = os.RemoveAll(tmp)
		defer os.RemoveAll(tmp)
		if err = armarClon(ctx, st.Repo(id), tmp, w, foto, res.Remoto, nombre, mail); err != nil {
			return res, err
		}
		// Al worktree entra una copia de archivos, confinada: nada de lo que hay ahí se sigue.
		_ = raiz.BorrarArbol(".git.migrando")
		deshacer = append(deshacer, func() error { return raiz.BorrarArbol(".git.migrando") })
		if err = copiarArbol(filepath.Join(tmp, ".git"), raiz, ".git.migrando"); err != nil {
			return res, errMigrar("migrar_copia", "could not copy the new .git to the worktree: "+err.Error())
		}
		if err = raiz.Borrar(".git"); err != nil {
			return res, errMigrar("migrar_copia", "could not move the old .git out: "+err.Error())
		}
		deshacer = append(deshacer, func() error {
			if e := raiz.BorrarArbol(".git"); e != nil {
				return errMigrar("migrar_git", "could not move the new .git out: "+e.Error())
			}
			if e := raiz.Crear(".git", foto.enlace, 0o644); e != nil {
				return errMigrar("migrar_git", "could not restore the original .git file: "+e.Error())
			}
			return nil
		})
		if err = raiz.Renombrar(".git.migrando", ".git"); err != nil {
			return res, errMigrar("migrar_copia", "could not put the new .git in place: "+err.Error())
		}
		darDueño(w.Worktree)
		// Lo que quedó en el worktree es lo que se leyó con la caja detenida.
		if g, _, e := st.leerGit(WI{Worktree: w.Worktree}); e != nil || g != foto.git {
			err = errMigrar("migrar_verificacion", "HEAD was not left on the same commit and branch after converting")
			return res, err
		}
		if b, e := raiz.Leer(".git/index", 1<<30); e != nil || !bytes.Equal(b, foto.indice) {
			err = errMigrar("migrar_verificacion", "the index was not left the same after converting")
			return res, err
		}
		res.Avisos = append(res.Avisos, "the new clone brings the current branch, "+o(w.PRTarget, "the target branch")+" and what was uncommitted; the stash and the other local branches stay in "+u.raiz)
	}

	// La caja vieja se guarda con otro nombre hasta que la nueva esté verificada.
	if estadoPrevio != "" {
		if err = m.Docker.Renombrar(ctx, id, id+sufijoPrevia); err != nil {
			return res, err
		}
		deshacer = append(deshacer, func() error {
			if e := m.Docker.Renombrar(ctx, id+sufijoPrevia, id); e != nil {
				return errMigrar("migrar_git", "the old box was kept as box-"+id+sufijoPrevia+": "+mensajeDe(e))
			}
			return nil
		})
	}
	deshacer = append(deshacer, func() error {
		if e := m.Docker.Quitar(ctx, id); e != nil {
			return errMigrar("migrar_git", "could not delete the new box box-"+id+": "+mensajeDe(e))
		}
		return nil
	})
	if err = m.Docker.Crear(ctx, spec); err != nil {
		return res, err
	}
	mont, e := m.Docker.Montajes(id)
	if e != nil {
		err = errMigrar("migrar_montajes", "could not read the mounts of the new box: "+mensajeDe(e))
		return res, err
	}
	res.Montajes = mont
	if x := montajeDeGitAjeno(mont, w.Worktree); x != "" {
		err = errMigrar("migrar_montajes", "the new box has "+x+" mounted: a .git outside its worktree")
		return res, err
	}
	ahora := m.ahora()
	w.Modelo = ModeloClon
	w.Remoto = res.Remoto
	w.Clon = ""
	// La rama de salida no se toma del HEAD: a esta altura lo pudo mover el agente. Si el
	// estado no traía una, vale branchPrefix+ID.
	w.Enfriada, w.EnfriadaDesde = false, ""
	w.evento(ahora, "migrar", ModeloClon, map[bool]string{true: "worktree converted to its own clone; ", false: ""}[res.Convertir]+"box recreated without the clone's .git")
	w.Actualizado = ahora.Format(time.RFC3339)
	if err = st.Save(w); err != nil {
		return res, err
	}
	// Ya no hay vuelta atrás que hacer: la caja vieja se va.
	if estadoPrevio != "" {
		if e := m.Docker.Quitar(ctx, id+sufijoPrevia); e != nil {
			res.Avisos = append(res.Avisos, "could not delete box-"+id+sufijoPrevia+": delete it by hand ("+mensajeDe(e)+")")
		}
	}
	res.Recreada, res.Modelo = true, w.Modelo
	res.Avisos = append(res.Avisos, "the box is new: what was installed inside is lost, run `boxd --docker --apply prepare --wi "+id+"`")
	return res, nil
}

// fotografiar le pide a la caja el commit y el índice, la detiene, y relee con ella
// detenida. Repite si en el medio cambió algo. Devuelve la caja detenida.
func (m Migracion) fotografiar(ctx context.Context, st Store, w WI, u ubicGit) (fotoDeLaCaja, string, string, error) {
	var foto fotoDeLaCaja
	e := m.Entrega
	e.Store = st
	e.Calentar = nil
	repo := st.Repo(w.ID)
	nombre, mail := "", ""
	enlace, err := leerConfinado(w.Worktree, ".git", 4096)
	if err != nil {
		return foto, "", "", errMigrar("migrar_git", "could not read the .git of "+w.Worktree)
	}
	foto.enlace = enlace
	const intentos = 3
	for i := 0; i < intentos; i++ {
		if m.Docker.EstadoCaja(ctx, w.ID) != "running" {
			if err := m.Docker.Arrancar(ctx, w.ID, m.DNS); err != nil {
				return foto, "", "", err
			}
		}
		// El índice viaja como un commit: así llegan también los archivos que solo están en stage.
		if _, err := e.enCaja(ctx, w, nil, "sh", "-c",
			`set -e; t=$(git write-tree); c=$(git -c user.name=boxd -c user.email=boxd@localhost commit-tree "$t" -p HEAD -m "boxd: indice"); git update-ref `+refIndiceCaja+` "$c"`); err != nil {
			return foto, "", "", errMigrar("migrar_indice", "the box could not save the index (is there an unresolved merge?): "+mensajeDe(err))
		}
		nombre, _ = e.enCaja(ctx, w, nil, "git", "config", "user.name")
		mail, _ = e.enCaja(ctx, w, nil, "git", "config", "user.email")
		importado, err := e.importar(ctx, w, true)
		if err != nil {
			return foto, "", "", err
		}
		if err := m.Docker.Parar(ctx, w.ID); err != nil {
			return foto, "", "", err
		}
		// Con la caja detenida nadie más escribe: esto es lo que vale.
		g, _, err := st.leerGit(w)
		if err != nil {
			return foto, "", "", err
		}
		indice, err := leerConfinado(u.raiz, filepath.Join(u.dir, "index"), 1<<30)
		if err != nil {
			return foto, "", "", errMigrar("migrar_git", "could not read the box index: "+err.Error())
		}
		if g.SHA == importado && indiceEs(ctx, repo, indice, refIndice) {
			foto.git, foto.indice = g, indice
			return foto, limpiarIdentidad(nombre), limpiarIdentidad(mail), nil
		}
	}
	return foto, "", "", errMigrar("migrar_en_movimiento", "the box kept committing while it was being stopped ("+itoa(intentos)+" attempts): stop the agent and repeat")
}

func limpiarIdentidad(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 || strings.ContainsAny(s, "\n\r\x00") {
		return ""
	}
	return s
}

// indiceEs dice si ese índice (bytes) es el del commit de índice que boxd importó.
func indiceEs(ctx context.Context, repo string, indice []byte, ref string) bool {
	tmp := repo + ".indice"
	if err := os.WriteFile(tmp, indice, 0o600); err != nil {
		return false
	}
	defer os.Remove(tmp)
	arbol, err := salidaGit(ctx, gitNeutro("", "--git-dir="+repo, "write-tree"), "GIT_INDEX_FILE="+tmp)
	if err != nil {
		return false
	}
	quiero, err := salidaGit(ctx, gitNeutro(repo, "rev-parse", "--verify", "-q", ref+"^{tree}"))
	return err == nil && arbol == quiero
}

// armarClon construye el repo nuevo en el estado de boxd, con los objetos del repo de boxd
// (los que llegaron por bundle): el commit, la rama destino y lo que estaba en stage.
func armarClon(ctx context.Context, repo, tmp string, w WI, foto fotoDeLaCaja, remoto, nombre, mail string) error {
	if _, err := salidaGit(ctx, gitNeutro("", "init", "-q", tmp)); err != nil {
		return errMigrar("migrar_git", "could not create the new repo: "+mensajeDe(err))
	}
	nuevo := filepath.Join(tmp, ".git")
	git := func(args ...string) error {
		_, err := salidaGit(ctx, gitNeutro("", append([]string{"--git-dir=" + nuevo}, args...)...))
		return err
	}
	cabeza := "refs/boxd/cabeza"
	if foto.git.Rama != "" {
		cabeza = "refs/heads/" + foto.git.Rama
	}
	traer := []string{"fetch", "-q", "--no-tags", "--no-write-fetch-head", repo, "+" + refLlegando + ":" + cabeza, "+" + refIndice + ":refs/boxd/indice"}
	if w.PRTarget != "" && ramaValida(w.PRTarget) && refDe(ctx, repo, refDestino) != "" {
		traer = append(traer, "+"+refDestino+":refs/remotes/origin/"+w.PRTarget)
	}
	pasos := [][]string{traer}
	if foto.git.Rama != "" {
		pasos = append(pasos, []string{"symbolic-ref", "HEAD", cabeza})
	} else {
		pasos = append(pasos, []string{"update-ref", "--no-deref", "HEAD", foto.git.SHA}, []string{"update-ref", "-d", cabeza})
	}
	pasos = append(pasos, []string{"update-ref", "-d", "refs/boxd/indice"})
	if remoto != "" {
		pasos = append(pasos, []string{"config", "remote.origin.url", remoto},
			[]string{"config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"})
	}
	if nombre != "" {
		pasos = append(pasos, []string{"config", "user.name", nombre})
	}
	if mail != "" {
		pasos = append(pasos, []string{"config", "user.email", mail})
	}
	for _, p := range pasos {
		if err := git(p...); err != nil {
			return errMigrar("migrar_git", "git "+p[0]+" failed in the new repo: "+mensajeDe(err))
		}
	}
	if err := os.WriteFile(filepath.Join(nuevo, "index"), foto.indice, 0o644); err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Join(nuevo, "info"), 0o755)
	if err := os.WriteFile(filepath.Join(nuevo, "info", "exclude"), []byte("# agent-box: reports and evidence of the box\n.caja/\n"), 0o644); err != nil {
		return err
	}
	// Entero y autosuficiente antes de entrar al worktree: el commit, y cada archivo del índice.
	if g, err := salidaGit(ctx, gitNeutro("", "--git-dir="+nuevo, "rev-parse", "HEAD")); err != nil || g != foto.git.SHA {
		return errMigrar("migrar_verificacion", "the new repo was not left at commit "+corto(foto.git.SHA))
	}
	if err := git("rev-list", "--objects", "--quiet", foto.git.SHA); err != nil {
		return errMigrar("migrar_verificacion", "the new repo is missing objects of the commit")
	}
	if !indiceEs(ctx, nuevo, foto.indice, "HEAD") {
		// El índice no es el del commit (hay cosas en stage): alcanza con que sus objetos estén.
		tmpIdx := nuevo + ".indice-chequeo"
		_ = os.WriteFile(tmpIdx, foto.indice, 0o600)
		_, err := salidaGit(ctx, gitNeutro("", "--git-dir="+nuevo, "write-tree"), "GIT_INDEX_FILE="+tmpIdx)
		os.Remove(tmpIdx)
		if err != nil {
			return errMigrar("migrar_verificacion", "the new repo is missing objects of what was staged")
		}
	}
	return nil
}

// copiarArbol copia un directorio de boxd adentro de la raíz confinada.
func copiarArbol(origen string, r *raizConf, destino string) error {
	return filepath.Walk(origen, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(origen, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(destino, rel)
		switch {
		case info.IsDir():
			return r.CrearDirs(dst)
		case info.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return r.Escribir(dst, b, info.Mode().Perm())
		}
		return nil
	})
}

// darDueño deja el .git nuevo a nombre del dueño del worktree, que es quien trabaja ahí.
func darDueño(wt string) {
	uid := dueño(wt)
	if uid < 0 || os.Geteuid() != 0 {
		return
	}
	gid := -1
	if st, err := os.Stat(wt); err == nil {
		if s, ok := st.Sys().(*syscall.Stat_t); ok {
			gid = int(s.Gid)
		}
	}
	_ = filepath.Walk(filepath.Join(wt, ".git"), func(p string, _ os.FileInfo, err error) error {
		if err == nil {
			_ = os.Lchown(p, uid, gid)
		}
		return nil
	})
}

// ResolverMigracion la corre una persona después de arreglar a mano una migración rota:
// saca la marca del estado. No toca nada más.
func ResolverMigracion(st Store, id string, ahora time.Time) (WI, error) {
	suelta, ocupado, err := st.Trabar(id, false)
	if err != nil {
		return WI{}, err
	}
	if ocupado {
		return WI{}, &Error{Codigo: "en_curso", Mensaje: "boxd is running something on " + id}
	}
	defer suelta()
	w, err := st.Load(id)
	if err != nil {
		return w, err
	}
	if w.MigracionRota == nil {
		return w, errMigrar("uso", "box "+id+" has no broken migration")
	}
	w.evento(ahora, "migrar", "resuelta", w.MigracionRota.Detalle)
	w.MigracionRota = nil
	w.Actualizado = ahora.Format(time.RFC3339)
	return w, st.Save(w)
}
