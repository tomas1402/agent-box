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
		return w, "", &Error{Codigo: "ya_listo", Mensaje: "el WI ya esta " + string(w.Fase)}
	}
	c := w.Corrida
	if c == nil || c.Tipo != "publicar" || len(c.Gates) == 0 {
		return w, "", &Error{Codigo: "sin_corrida", Mensaje: "la ultima corrida no es un publicar: correr publicar"}
	}
	for _, gt := range c.Gates {
		if !gt.Verde {
			return w, "", &Error{Codigo: "gates_rojos", Mensaje: "la ultima corrida de publicar tuvo " + gt.Nombre + " en rojo"}
		}
	}
	if c.Codigo != "pr" && c.Codigo != "wi" && c.Codigo != "push" {
		return w, "", &Error{Codigo: "no_conciliable", Mensaje: "publicar no freno en la salida (codigo " + o(c.Codigo, "vacio") + ")"}
	}
	prov, ok := ProveedorDe(w.Tracker)
	if !ok || sal == nil {
		return w, "", &Error{Codigo: "tracker_desconocido", Mensaje: "sin proveedor para leer el PR"}
	}
	// El commit certificado es el que publicar fijó en esa corrida. Un PR de la rama solo
	// concilia si muestra exactamente ese commit; cualquier otro (alguien empujó por fuera,
	// o el agente siguió commiteando) no pasó por los gates.
	if !esSHA(c.SHA) {
		return w, "", &Error{Codigo: "no_conciliable", Mensaje: "la corrida no dejó anotado el commit que certificó: correr publicar"}
	}
	if g != nil {
		if head := g.Head(ctx, w.Worktree); head != "" && head != c.SHA {
			return w, "", &Error{Codigo: "no_conciliable", Mensaje: "el worktree está en " + corto(head) + " y la corrida certificó " + corto(c.SHA) + ": correr publicar"}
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
			return w, "", &Error{Codigo: "pr_borrador", Mensaje: p.URL + " sigue en borrador: correr publicar"}
		}
		if p.Estado != "abierto" && p.Estado != "mergeado" {
			continue
		}
		if p.Head == c.SHA {
			url = p.URL
			break
		}
		if p.Estado == "abierto" && otro == "" {
			otro = p.URL + " (en " + o(corto(p.Head), "un commit que el tracker no informa") + ")"
		}
	}
	if url == "" {
		if otro != "" {
			return w, "", &Error{Codigo: "pr_otro_commit", Mensaje: "el PR abierto " + otro + " no muestra el commit certificado " + corto(c.SHA) + ": no se concilia"}
		}
		return w, "", &Error{Codigo: "sin_pr", Mensaje: "no hay PR abierto ni mergeado con el commit " + corto(c.SHA) + " para " + rama}
	}
	if !aplicar {
		return w, url, nil
	}
	w.PR = url
	w.evento(ahora, "conciliar", "listo", "gates verdes en la corrida del "+c.Inicio+"; PR "+url)
	marcarListo(&w, ahora)
	return w, url, st.Save(w)
}
