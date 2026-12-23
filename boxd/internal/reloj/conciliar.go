package reloj

import (
	"context"
	"time"
)

// Conciliar deja `listo` un WI que ya paso los gates en una corrida de publicar y freno
// recien al salir (push, PR o comentario), cuando el PR de su rama ya existe: abierto, o
// mergeado con el mismo commit que tiene el worktree. No corre gates ni escribe afuera:
// solo lee los PR. Sirve para cajas cuyo contenedor ya no esta.
func Conciliar(ctx context.Context, st Store, id string, sal Salida, g interface {
	Head(context.Context, string) string
}, aplicar bool, ahora time.Time) (WI, string, error) {
	w, err := st.Load(id)
	if err != nil {
		return w, "", err
	}
	if Terminado(w.Fase) {
		return w, "", &Error{Codigo: "ya_listo", Mensaje: "the WI is already " + string(w.Fase)}
	}
	c := w.Corrida
	if c == nil || c.Tipo != "publicar" || len(c.Gates) == 0 {
		return w, "", &Error{Codigo: "sin_corrida", Mensaje: "the last run is not a publish: run publish"}
	}
	for _, gt := range c.Gates {
		if !gt.Verde {
			return w, "", &Error{Codigo: "gates_rojos", Mensaje: "the last publish run had " + gt.Nombre + " failing"}
		}
	}
	if c.Codigo != "pr" && c.Codigo != "wi" && c.Codigo != "push" {
		return w, "", &Error{Codigo: "no_conciliable", Mensaje: "publish did not stop at the output (code " + o(c.Codigo, "empty") + ")"}
	}
	prov, ok := ProveedorDe(w.Tracker)
	if !ok || sal == nil {
		return w, "", &Error{Codigo: "tracker_desconocido", Mensaje: "no provider to read the PR"}
	}
	// El commit certificado es el que publicar fijó en esa corrida. Un PR de la rama solo
	// concilia si muestra exactamente ese commit; cualquier otro (alguien empujó por fuera,
	// o el agente siguió commiteando) no pasó por los gates.
	if !esSHA(c.SHA) {
		return w, "", &Error{Codigo: "no_conciliable", Mensaje: "the run did not record the commit it certified: run publish"}
	}
	if g != nil {
		if head := g.Head(ctx, w.Worktree); head != "" && head != c.SHA {
			return w, "", &Error{Codigo: "no_conciliable", Mensaje: "the worktree is at " + corto(head) + " and the run certified " + corto(c.SHA) + ": run publish"}
		}
	}
	rama, err := RamaDestino(w)
	if err != nil {
		return w, "", err
	}
	out, err := sal.BuscarPR(ctx, prov.PRsDeRama(w, rama))
	if err != nil {
		return w, "", err
	}
	url, otro := "", ""
	for _, p := range prov.LeerPRs(out) {
		// El borrador del carril urgente lo saca publicar, después de comentar y adjuntar.
		if p.Borrador && w.Urgente != nil {
			return w, "", &Error{Codigo: "pr_borrador", Mensaje: p.URL + " is still a draft: run publish"}
		}
		if p.Estado != "abierto" && p.Estado != "mergeado" {
			continue
		}
		if p.Head == c.SHA {
			url = p.URL
			break
		}
		if p.Estado == "abierto" && otro == "" {
			otro = p.URL + " (at " + o(corto(p.Head), "a commit the tracker does not report") + ")"
		}
	}
	if url == "" {
		if otro != "" {
			return w, "", &Error{Codigo: "pr_otro_commit", Mensaje: "the open PR " + otro + " does not show the certified commit " + corto(c.SHA) + ": not reconciling"}
		}
		return w, "", &Error{Codigo: "sin_pr", Mensaje: "there is no open or merged PR with commit " + corto(c.SHA) + " for " + rama}
	}
	if !aplicar {
		return w, url, nil
	}
	w.PR = url
	w.evento(ahora, "conciliar", "listo", "green gates in the run of "+c.Inicio+"; PR "+url)
	marcarListo(&w, ahora)
	return w, url, st.Save(w)
}
