package reloj

import (
	"net/url"
	"strings"
)

// A qué remoto empuja boxd lo decide el operador, nunca el clon: la URL sale del harness
// (tracker.remote, o tracker.orgUrl + project + repo) o de `caja alta --remoto`, queda en el
// estado y se valida contra una lista cerrada: https, un servidor del proveedor declarado y
// el repo declarado. El origin del clon lo puede reescribir el agente, y un push con la
// credencial del host a una URL suya es la credencial regalada.

// RemotoDelTracker arma la URL de git del repo que declara el harness, o vacío si no alcanza.
func RemotoDelTracker(t Tracker) string {
	if t.Remote != "" {
		return t.Remote
	}
	switch t.Provider {
	case "azure":
		if t.OrgURL == "" || t.Project == "" || t.Repo == "" {
			return ""
		}
		return strings.TrimRight(t.OrgURL, "/") + "/" + url.PathEscape(t.Project) + "/_git/" + url.PathEscape(t.Repo)
	case "github":
		if t.Repo == "" {
			return ""
		}
		return strings.TrimRight(o(t.OrgURL, "https://github.com"), "/") + "/" + t.Repo + ".git"
	}
	return ""
}

func servidoresDe(t Tracker) []string {
	var out []string
	switch t.Provider {
	case "azure":
		out = append(out, "dev.azure.com")
	case "github":
		out = append(out, "github.com")
	}
	if u, err := url.Parse(t.OrgURL); err == nil && u.Scheme == "https" && u.Hostname() != "" {
		out = append(out, strings.ToLower(u.Hostname()))
	}
	return out
}

func errRemoto(msj string) error {
	return &Error{Codigo: "remoto_no_permitido", Mensaje: msj}
}

// ValidarRemoto dice si boxd puede hablar con esa URL usando la credencial del host.
func ValidarRemoto(crudo string, t Tracker) error {
	if crudo == "" {
		return &Error{Codigo: "sin_remoto", Mensaje: "the harness does not say which repo to publish to: it needs tracker.orgUrl and tracker.project (azure), tracker.repo as owner/repo (github), or tracker.remote with the https URL"}
	}
	for _, r := range crudo {
		if r <= ' ' || r == 0x7f {
			return errRemoto("the remote URL has spaces or control characters")
		}
	}
	u, err := url.Parse(crudo)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.Opaque != "" {
		return errRemoto("the remote has to be an https://server/... URL: " + Saneado(crudo))
	}
	if _, conClave := u.User.Password(); conClave || u.RawQuery != "" || u.Fragment != "" {
		return errRemoto("the remote URL must not carry a password, query or fragment")
	}
	host := strings.ToLower(u.Hostname())
	permitido := false
	for _, s := range servidoresDe(t) {
		permitido = permitido || host == s
	}
	if t.Provider == "azure" && strings.HasSuffix(host, ".visualstudio.com") {
		permitido = true
	}
	if !permitido {
		return errRemoto("server " + host + " is not the one of the harness tracker (" + strings.Join(servidoresDe(t), ", ") + ")")
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	ultimo := strings.TrimSuffix(segs[len(segs)-1], ".git")
	repo := t.Repo
	if i := strings.LastIndexByte(repo, '/'); i >= 0 {
		repo = repo[i+1:]
	}
	if repo == "" || !strings.EqualFold(ultimo, repo) {
		return errRemoto("the URL is not the one of repo " + t.Repo + " declared by the harness")
	}
	switch t.Provider {
	case "azure":
		if len(segs) < 3 || segs[len(segs)-2] != "_git" {
			return errRemoto("an Azure DevOps URL ends in <project>/_git/" + repo)
		}
		// El mismo nombre de repo existe en otras organizaciones y proyectos: tienen que
		// ser los del harness. Sin orgUrl/project no hay contra qué comparar y la URL solo
		// vale si la declaró el operador (tracker.remote o --remoto), que es quien la valida.
		org, proyecto := orgYProyecto(host, segs)
		if quiero := orgDe(t.OrgURL); quiero != "" && !strings.EqualFold(org, quiero) {
			return errRemoto("the URL belongs to organization " + o(org, "(none)") + " and the harness declares " + quiero)
		}
		if t.Project != "" && !strings.EqualFold(proyecto, t.Project) {
			return errRemoto("the URL belongs to project " + o(proyecto, "(none)") + " and the harness declares " + t.Project)
		}
	case "github":
		if !strings.EqualFold(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"), strings.Trim(t.Repo, "/")) {
			return errRemoto("the URL is not the one of " + t.Repo)
		}
	}
	return nil
}

// orgDe saca la organización de un orgUrl de Azure DevOps (https://dev.azure.com/<org> o
// https://<org>.visualstudio.com).
func orgDe(orgURL string) string {
	u, err := url.Parse(orgURL)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if org, ok := strings.CutSuffix(host, ".visualstudio.com"); ok {
		return org
	}
	if segs := strings.Split(strings.Trim(u.Path, "/"), "/"); segs[0] != "" {
		return segs[0]
	}
	return ""
}

// orgYProyecto lee la organización y el proyecto de la ruta de una URL de git de Azure:
// dev.azure.com/<org>/<proyecto>/_git/<repo> o <org>.visualstudio.com/[DefaultCollection/]<proyecto>/_git/<repo>.
func orgYProyecto(host string, segs []string) (string, string) {
	antes := segs[:len(segs)-2] // lo que hay antes de _git/<repo>
	if org, ok := strings.CutSuffix(host, ".visualstudio.com"); ok {
		if len(antes) == 0 {
			return org, ""
		}
		return org, antes[len(antes)-1]
	}
	if len(antes) != 2 {
		return "", ""
	}
	return antes[0], antes[1]
}

// RemotoDeWI es la URL a la que habla boxd para este WI. Si el tracker pineado alcanza para
// armarla (o la trae en tracker.remote), es esa. La del estado solo vale si la registró el
// operador en el alta (RemotoOrigen): un remoto que quedó en el estado sin saberse de dónde
// salió no se hereda. Vacío si no hay o no pasa la validación. Nunca se lee del config del clon.
func RemotoDeWI(w WI) string {
	u := RemotoDelTracker(w.Tracker)
	if w.Remoto != "" && w.RemotoOrigen == RemotoDelOperador {
		u = w.Remoto
	}
	if ValidarRemoto(u, w.Tracker) != nil {
		return ""
	}
	return u
}

// RemotoDelOperador marca en el estado un remoto pasado con `caja alta --remoto`.
const RemotoDelOperador = "operador"
