package reloj

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"strings"
)

// recursoAzureDevOps es el id de aplicación de Azure DevOps para `az rest`.
// Es un id publico de Microsoft, el mismo para toda organizacion.
const recursoAzureDevOps = "499b84ac-1321-427f-aa17-267ca6975798"

// ProveedorAdjuntos lo implementa el proveedor que sabe subir un archivo al work
// item. Es opcional (como conHead): GitHub no lo tiene y publicar sigue igual.
type ProveedorAdjuntos interface {
	// AdjuntoSubir devuelve el comando que sube el archivo y deja en stdout la url
	// del adjunto. Nil si el harness no trae lo necesario.
	AdjuntoSubir(w WI, nombre, archivo string) []string
	// AdjuntoVincular devuelve el comando que cuelga el adjunto subido del work item.
	AdjuntoVincular(w WI, urlAdjunto, nombre string) []string
}

// EjecutorCLI lo implementa la salida que puede correr un comando y devolver su
// stdout (hace falta para leer la url del adjunto). Opcional, como conHead.
type EjecutorCLI interface {
	Correr(ctx context.Context, argv []string) (string, error)
}

// PayloadVinculo es el JSON Patch que agrega la relación AttachedFile.
func PayloadVinculo(urlAdjunto, nombre string) string {
	b, _ := json.Marshal([]map[string]any{{
		"op": "add", "path": "/relations/-",
		"value": map[string]any{
			"rel": "AttachedFile", "url": urlAdjunto,
			"attributes": map[string]string{"name": nombre, "comment": "reporte e2e del reloj"},
		},
	}})
	return string(b)
}

func (azure) AdjuntoSubir(w WI, nombre, archivo string) []string {
	if w.Tracker.OrgURL == "" {
		return nil
	}
	uri := strings.TrimRight(w.Tracker.OrgURL, "/") + "/_apis/wit/attachments?fileName=" + escaparQuery(nombre) + "&api-version=7.1"
	return []string{"az", "rest", "--method", "POST", "--resource", recursoAzureDevOps, "--uri", uri,
		"--headers", "Content-Type=application/octet-stream", "--body", "@" + archivo, "--query", "url", "-o", "tsv"}
}

func (azure) AdjuntoVincular(w WI, urlAdjunto, nombre string) []string {
	if w.Tracker.OrgURL == "" {
		return nil
	}
	uri := strings.TrimRight(w.Tracker.OrgURL, "/") + "/_apis/wit/workitems/" + w.NumeroTicket() + "?api-version=7.1"
	return []string{"az", "rest", "--method", "PATCH", "--resource", recursoAzureDevOps, "--uri", uri,
		"--headers", "Content-Type=application/json-patch+json", "--body", PayloadVinculo(urlAdjunto, nombre), "-o", "none"}
}

func escaparQuery(s string) string {
	r := strings.NewReplacer("%", "%25", " ", "%20", "&", "%26", "#", "%23", "+", "%2B", "?", "%3F")
	return r.Replace(s)
}

// nombreAdjunto identifica el reporte por WI y commit: reintentos del mismo commit
// no se confunden con el reporte de otro.
func nombreAdjunto(w WI, head string) string {
	return fmt.Sprintf("evidencia-%s-%s-e2e.json", w.ID, o(corto(head), "sin-commit"))
}

// adjuntarE2E sube el reporte e2e al work item. Devuelve el nombre subido, o vacío
// si el proveedor o la salida no saben adjuntar (no es un error: publicar sigue).
func adjuntarE2E(ctx context.Context, w WI, prov Proveedor, sal Salida, ruta, head string) (string, error) {
	pa, ok := prov.(ProveedorAdjuntos)
	ej, ok2 := sal.(EjecutorCLI)
	if !ok || !ok2 || ruta == "" {
		return "", nil
	}
	nombre := nombreAdjunto(w, head)
	if pa.AdjuntoSubir(w, nombre, ruta) == nil {
		return "", nil
	}
	// La CLI del tracker abre el archivo por su ruta. La del worktree no se le pasa: entre
	// que boxd la validó y que la CLI la abre, la caja puede cambiarla por un enlace a un
	// archivo del host. Se leen los bytes una vez, confinado, y se sube una copia de boxd.
	datos, err := leerArtefacto(ruta)
	if err != nil {
		return "", &Error{Codigo: "adjunto", Mensaje: "el reporte e2e no se pudo leer como archivo del worktree: " + err.Error()}
	}
	tmp, err := os.CreateTemp("", "boxd-adjunto-*.json")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(datos)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", err
	}
	subir := pa.AdjuntoSubir(w, nombre, tmp.Name())
	url, err := ej.Correr(ctx, subir)
	url = strings.TrimSpace(url)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(url, "http") {
		return "", &Error{Codigo: "adjunto", Mensaje: "la subida no devolvió una url"}
	}
	if _, err := ej.Correr(ctx, pa.AdjuntoVincular(w, url, nombre)); err != nil {
		return "", err
	}
	return nombre, nil
}

// tablaPorAC arma la tabla AC | journey | rojo inicial | verde final con lo que boxd
// vio: el plan (journeys por AC), el historial de pasos y el reporte final. Sin plan
// no hay tabla.
func tablaPorAC(w WI, final map[string]string) string {
	if w.Plan == nil || len(w.Plan.Journeys) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<p><b>Criterios de aceptación</b></p><table><tr><th>AC</th><th>Journey</th><th>Rojo inicial</th><th>Verde final</th></tr>")
	for _, j := range w.Plan.Journeys {
		k := ClaveAC(j.Titulo)
		rojo := "no"
		if h := w.Historial[k]; h != nil && h.Rojo {
			rojo = "sí"
		}
		verde := "no"
		if final[k] == "passed" {
			verde = "sí"
		}
		fmt.Fprintf(&b, "<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>",
			html.EscapeString(k), html.EscapeString(recortar(j.Titulo, 160)), rojo, verde)
	}
	b.WriteString("</table>")
	return b.String()
}
