package reloj

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Terminado: el WI salio del trabajo en curso (publicado por el reloj, o cerrado porque
// su PR se mergeo por fuera). latido, paso y publicar no lo tocan; reabrir lo devuelve.
func Terminado(f Fase) bool { return f == Listo || f == Cerrado }

// Cerrar pasa a `cerrado` un WI cuyo PR ya se mergeo aunque no haya salido por publicar.
// Lee los PR de la rama en el tracker: tiene que haber uno mergeado y ninguno abierto. Si
// el worktree sigue y su HEAD no es el commit mergeado, se niega (hay trabajo sin mergear).
// No escribe afuera.
func Cerrar(ctx context.Context, st Store, id string, sal Salida, g interface {
	Head(context.Context, string) string
}, aplicar bool, ahora time.Time, ramaDada ...string) (WI, string, error) {
	w, err := st.Load(id)
	if err != nil {
		return w, "", err
	}
	// Un listo (PR abierto por publicar) se cierra cuando ese PR se mergea: es el camino
	// normal para quemar la caja.
	if w.Fase == Cerrado {
		return w, "", &Error{Codigo: "ya_terminado", Mensaje: "el WI ya esta " + string(w.Fase)}
	}
	prov, ok := ProveedorDe(w.Tracker)
	if !ok || sal == nil {
		return w, "", &Error{Codigo: "tracker_desconocido", Mensaje: "sin proveedor para leer el PR"}
	}
	// La rama: la dada, la del estado, o (publicado a mano, sin rama guardada) la de los PR
	// hacia el destino cuyo nombre trae el id del WI.
	rama := w.Rama
	if len(ramaDada) > 0 && ramaDada[0] != "" {
		rama = ramaDada[0]
	}
	out, err := sal.BuscarPR(ctx, prov.PRsDeRama(w, rama))
	if err != nil {
		return w, "", err
	}
	prs := prov.LeerPRs(out)
	porID := false
	// La rama del estado la fija el alta. Si boxd nunca publicó y esa rama no tiene ningún
	// PR, el trabajo salió a mano por otra rama: se busca por el id, como sin rama guardada.
	if len(prs) == 0 && rama != "" && rama == w.Rama && w.PR == "" && len(ramaDada) == 0 {
		if out, err = sal.BuscarPR(ctx, prov.PRsDeRama(w, "")); err != nil {
			return w, "", err
		}
		prs, rama, porID = prov.LeerPRs(out), "", true
	}
	if rama == "" {
		re := regexp.MustCompile(`(^|[/_-])` + regexp.QuoteMeta(w.ID) + `([/_-]|$)`)
		ramas := map[string]bool{}
		var propios []PRVisto
		for _, p := range prs {
			if re.MatchString(p.Origen) {
				propios = append(propios, p)
				ramas[p.Origen] = true
			}
		}
		// Varias ramas con el id (el trabajo salio en mas de un PR): se cierra solo si
		// ninguna tiene PR abierto (lo chequea el bucle de abajo), con el mergeado mas nuevo.
		nombres := make([]string, 0, len(ramas))
		for r := range ramas {
			nombres = append(nombres, r)
		}
		sort.Strings(nombres)
		prs = propios
		rama = strings.Join(nombres, ", ")
		if rama == "" {
			rama = "(ninguna rama con el id " + w.ID + ")"
		}
	}
	var mergeado *PRVisto
	for _, p := range prs {
		p := p
		if p.Estado == "abierto" {
			return w, "", &Error{Codigo: "pr_abierto", Mensaje: "la rama " + rama + " tiene un PR abierto (" + p.URL + "): no se cierra"}
		}
		if p.Estado == "mergeado" && mergeado == nil {
			mergeado = &p
		}
	}
	if mergeado == nil {
		return w, "", &Error{Codigo: "sin_pr", Mensaje: "la rama " + rama + " no tiene PR mergeado hacia " + w.PRTarget}
	}
	nota := "worktree borrado; ramas: " + rama
	// El commit que el tracker confirmó mergeado: quemar lo usa para saber que la rama
	// local (con o sin worktree) no tiene nada que no esté en el remoto.
	headMergeado := mergeado.Head
	if _, e := os.Stat(filepath.Join(w.Worktree, ".git")); e == nil && g != nil {
		head := g.Head(ctx, w.Worktree)
		if head != "" && mergeado.Head != "" && head != mergeado.Head {
			return w, "", &Error{Codigo: "commits_sin_mergear", Mensaje: "el worktree esta en " + head + " y el PR mergeado en " + mergeado.Head}
		}
		nota = "worktree en el commit mergeado"
	}
	if !aplicar {
		return w, mergeado.URL, nil
	}
	w.PR = mergeado.URL
	w.HeadMergeado = headMergeado
	if (w.Rama == "" || porID) && mergeado.Origen != "" {
		w.Rama = mergeado.Origen
	}
	w.Actividad = nil
	w.evento(ahora, "cerrar", "mergeado", mergeado.URL+"; "+nota)
	w.ponerFase(Cerrado, ahora, "PR mergeado por fuera del reloj")
	return w, mergeado.URL, st.Save(w)
}

// Olvidar saca un WI del estado (una medicion, una caja de prueba). No borra: mueve el
// archivo a <estado>/olvidados/, de donde se puede devolver a mano. Se niega si la caja
// sigue viva.
func Olvidar(st Store, id string, viva bool, aplicar bool) (string, error) {
	p, err := st.path(id)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(p); err != nil {
		return "", &Error{Codigo: "wi_no_admitido", Mensaje: "no hay estado para " + id}
	}
	if viva {
		return "", &Error{Codigo: "caja_viva", Mensaje: "la caja box-" + id + " sigue viva: caja baja primero"}
	}
	dest := filepath.Join(st.Dir, "olvidados", id+"."+time.Now().Format("20060102-150405")+".json")
	if !aplicar {
		return dest, nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return "", err
	}
	return dest, os.Rename(p, dest)
}
