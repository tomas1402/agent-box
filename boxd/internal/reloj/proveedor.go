package reloj

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// Proveedor es la integración con donde viven el ticket y el PR. boxd arma los
// comandos y los ejecuta con la CLI de cada uno (az, gh), que es la que tiene
// la sesión. Sumar otro es implementar esta interfaz y registrarlo abajo.
type Proveedor interface {
	// Comentario devuelve el comando que deja el comentario en el work item.
	Comentario(w WI, html string) []string
	// PR devuelve el comando que abre el pull request.
	PR(w WI, rama, titulo, descripcion string) []string
	// URL saca del stdout del comando de PR la dirección del pull request.
	URL(stdout string) string
	// PRsDeRama devuelve el comando que lista los PR de esa rama hacia el destino, en
	// cualquier estado; LeerPRs lo interpreta (el mas nuevo primero).
	PRsDeRama(w WI, rama string) []string
	LeerPRs(stdout string) []PRVisto
	// Falta dice qué dato del harness le falta a este proveedor, o vacío.
	Falta(w WI) string
}

var proveedores = map[string]Proveedor{
	"azure":  azure{},
	"github": github{},
}

// ProveedorDe devuelve la integración del harness. "ninguno" (o vacío) no tiene:
// los gates deciden y nadie escribe afuera.
func ProveedorDe(t Tracker) (Proveedor, bool) {
	p, ok := proveedores[t.Provider]
	return p, ok
}

func sinProveedor(t Tracker) bool { return t.Provider == "" || t.Provider == "ninguno" }

// PRVisto es un PR que ya existe para la rama. Estado: abierto, mergeado o cerrado.
type PRVisto struct {
	URL, Estado, Head, Origen string
	Borrador                  bool
	// ID es el número del PR en el tracker.
	ID string
}

// ---------- Azure DevOps (CLI az) ----------

type azure struct{}

func (azure) Falta(w WI) string {
	if w.Tracker.Repo == "" {
		return "tracker.repo"
	}
	return ""
}

func (azure) Comentario(w WI, html string) []string {
	return append([]string{"az", "boards", "work-item", "update", "--id", w.NumeroTicket(), "--discussion", html},
		append(argsDestino(w.Tracker, false), "--output", "none")...)
}

func (azure) PR(w WI, rama, titulo, descripcion string) []string {
	argv := []string{
		"az", "repos", "pr", "create",
		"--repository", w.Tracker.Repo,
		"--source-branch", rama,
		"--target-branch", w.PRTarget,
		"--title", titulo,
	}
	if t := w.NumeroTicket(); t != "" {
		argv = append(argv, "--work-items", t)
	}
	argv = append(argv, "--description", descripcion)
	return append(argv, append(argsDestino(w.Tracker, true), "--output", "json")...)
}

// PRsDeRama con rama vacia lista los ultimos PR hacia el destino (para buscar por id).
func (azure) PRsDeRama(w WI, rama string) []string {
	argv := []string{"az", "repos", "pr", "list", "--repository", w.Tracker.Repo}
	if rama != "" {
		argv = append(argv, "--source-branch", rama, "--target-branch", w.PRTarget, "--status", "all", "--top", "20")
	} else {
		argv = append(argv, "--target-branch", w.PRTarget, "--status", "all", "--top", "400")
	}
	return append(argv, append(argsDestino(w.Tracker, true), "--output", "json")...)
}

func (azure) LeerPRs(stdout string) []PRVisto {
	var prs []struct {
		ID         int    `json:"pullRequestId"`
		Status     string `json:"status"`
		Repository struct {
			WebURL string `json:"webUrl"`
		} `json:"repository"`
		Fuente struct {
			ID string `json:"commitId"`
		} `json:"lastMergeSourceCommit"`
		Origen   string `json:"sourceRefName"`
		Borrador bool   `json:"isDraft"`
	}
	if json.Unmarshal([]byte(stdout), &prs) != nil {
		return nil
	}
	sort.SliceStable(prs, func(i, j int) bool { return prs[i].ID > prs[j].ID })
	out := make([]PRVisto, 0, len(prs))
	for _, p := range prs {
		est := map[string]string{"active": "abierto", "completed": "mergeado"}[p.Status]
		if est == "" {
			est = "cerrado"
		}
		u := "PR " + itoa(p.ID)
		if p.Repository.WebURL != "" {
			u = p.Repository.WebURL + "/pullrequest/" + itoa(p.ID)
		}
		out = append(out, PRVisto{URL: u, ID: itoa(p.ID), Estado: est, Head: p.Fuente.ID, Origen: strings.TrimPrefix(p.Origen, "refs/heads/"), Borrador: p.Borrador})
	}
	return out
}

func (azure) URL(stdout string) string {
	var pr struct {
		ID         int `json:"pullRequestId"`
		Repository struct {
			WebURL string `json:"webUrl"`
		} `json:"repository"`
	}
	if json.Unmarshal([]byte(stdout), &pr) != nil || pr.ID == 0 {
		return ""
	}
	if pr.Repository.WebURL == "" {
		return "PR " + itoa(pr.ID)
	}
	return pr.Repository.WebURL + "/pullrequest/" + itoa(pr.ID)
}

// ---------- GitHub (CLI gh) ----------
// tracker.repo es "dueño/repo". El work item es un issue de ese repo.

type github struct{}

func (github) Falta(w WI) string {
	if !strings.Contains(w.Tracker.Repo, "/") {
		return "tracker.repo como dueño/repo"
	}
	return ""
}

func (github) Comentario(w WI, html string) []string {
	// GitHub muestra bien el HTML simple del comentario (b, p, ul, li, code).
	return []string{"gh", "issue", "comment", w.NumeroTicket(), "--repo", w.Tracker.Repo, "--body", html}
}

func (github) PR(w WI, rama, titulo, descripcion string) []string {
	return []string{"gh", "pr", "create", "--repo", w.Tracker.Repo, "--head", rama, "--base", w.PRTarget,
		"--title", titulo, "--body", cuerpoGitHub(w, descripcion)}
}

func cuerpoGitHub(w WI, descripcion string) string {
	cuerpo := strings.TrimSpace(descripcion)
	if t := w.NumeroTicket(); t != "" {
		cuerpo += "\n\nRefs #" + t
	}
	return cuerpo
}

func (github) PRsDeRama(w WI, rama string) []string {
	argv := []string{"gh", "pr", "list", "--repo", w.Tracker.Repo, "--base", w.PRTarget, "--state", "all"}
	if rama != "" {
		argv = append(argv, "--head", rama, "--limit", "20")
	} else {
		argv = append(argv, "--limit", "400")
	}
	return append(argv, "--json", "number,url,state,headRefOid,headRefName,isDraft")
}

func (github) LeerPRs(stdout string) []PRVisto {
	var prs []struct {
		Number   int    `json:"number"`
		URL      string `json:"url"`
		State    string `json:"state"`
		Head     string `json:"headRefOid"`
		Origen   string `json:"headRefName"`
		Borrador bool   `json:"isDraft"`
	}
	if json.Unmarshal([]byte(stdout), &prs) != nil {
		return nil
	}
	sort.SliceStable(prs, func(i, j int) bool { return prs[i].Number > prs[j].Number })
	out := make([]PRVisto, 0, len(prs))
	for _, p := range prs {
		est := map[string]string{"OPEN": "abierto", "MERGED": "mergeado"}[p.State]
		if est == "" {
			est = "cerrado"
		}
		out = append(out, PRVisto{URL: p.URL, ID: itoa(p.Number), Estado: est, Head: p.Head, Origen: p.Origen, Borrador: p.Borrador})
	}
	return out
}

func (github) URL(stdout string) string {
	lineas := strings.Split(strings.TrimSpace(stdout), "\n")
	u := strings.TrimSpace(lineas[len(lineas)-1])
	if strings.HasPrefix(u, "http") {
		return u
	}
	return ""
}

var reIDdePR = regexp.MustCompile(`(\d+)/?$`)

// idDePR saca el número del PR de lo que devolvió su creación (una URL o "PR 12").
func idDePR(url string) string {
	m := reIDdePR.FindStringSubmatch(strings.TrimSpace(url))
	if m == nil {
		return ""
	}
	return m[1]
}
