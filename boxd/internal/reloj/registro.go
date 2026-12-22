package reloj

import "context"

// Registro anota los argv que se le habrían pasado a az. No ejecuta nada.
type Registro struct {
	Llamadas [][]string
	FallarEn string // "wi", "pr", "push" o "buscar"
	// PRs es lo que devuelve BuscarPR (stdout del listado); vacío = ningún PR.
	PRs string
	// HeadDelPRNuevo: el commit con el que el tracker muestra el PR que abre AbrirPR. Vacío:
	// el que se empujó.
	HeadDelPRNuevo string
	// PRsTrasAbrir: lo que devuelve BuscarPR después de AbrirPR (el PR nuevo es el 1).
	PRsTrasAbrir string
	empujado     string
	abierto      bool
}

func (r *Registro) BuscarPR(_ context.Context, argv []string) (string, error) {
	r.Llamadas = append(r.Llamadas, append([]string(nil), argv...))
	if r.FallarEn == "buscar" {
		return "", &Error{Codigo: "cli", Mensaje: "listar PR rechazado"}
	}
	if r.PRsTrasAbrir != "" && r.abierto {
		return r.PRsTrasAbrir, nil
	}
	if r.PRs == "" && r.abierto {
		head := o(r.HeadDelPRNuevo, r.empujado)
		if len(argv) > 0 && argv[0] == "gh" {
			return `[{"number": 1, "url": "https://github.com/ejemplo/pr/1", "state": "OPEN", "headRefOid": "` + head + `"}]`, nil
		}
		return `[{"pullRequestId": 1, "status": "active", "lastMergeSourceCommit": {"commitId": "` + head + `"}}]`, nil
	}
	if r.PRs == "" {
		return "[]", nil
	}
	return r.PRs, nil
}

func (r *Registro) Empujar(_ context.Context, p Empuje) error {
	r.Llamadas = append(r.Llamadas, []string{"git", "push", o(p.URL, "origin"), o(p.SHA, "HEAD") + ":refs/heads/" + p.Rama})
	r.empujado = p.SHA
	if r.FallarEn == "push" {
		return &Error{Codigo: "cli", Mensaje: "git push: ! [rejected] (non-fast-forward)"}
	}
	return nil
}

func (r *Registro) Comentar(_ context.Context, argv []string) error {
	r.Llamadas = append(r.Llamadas, append([]string(nil), argv...))
	if r.FallarEn == "wi" {
		return &Error{Codigo: "wi", Mensaje: "comentario rechazado"}
	}
	return nil
}

func (r *Registro) AbrirPR(_ context.Context, argv []string) (string, error) {
	r.Llamadas = append(r.Llamadas, append([]string(nil), argv...))
	if r.FallarEn == "pr" {
		return "", &Error{Codigo: "pr", Mensaje: "pr rechazado"}
	}
	r.abierto = true
	return "https://dev.azure.com/ejemplo/pr/1", nil
}

// Correr anota el comando (subir o vincular un adjunto) y devuelve la url que
// devolvería la subida. No ejecuta nada.
func (r *Registro) Correr(_ context.Context, argv []string) (string, error) {
	r.Llamadas = append(r.Llamadas, append([]string(nil), argv...))
	if r.FallarEn == "adjunto" {
		return "", &Error{Codigo: "cli", Mensaje: "adjunto rechazado"}
	}
	return "https://dev.azure.com/ejemplo/_apis/wit/attachments/abc123\n", nil
}
