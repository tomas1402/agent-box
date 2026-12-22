package reloj

import "context"

// Registro anota los argv que se le habrían pasado a az. No ejecuta nada.
type Registro struct {
	Llamadas [][]string
	FallarEn string // "wi", "pr", "push" o "buscar"
	// PRs es lo que devuelve BuscarPR (stdout del listado); vacío = ningún PR.
	PRs string
}

func (r *Registro) BuscarPR(_ context.Context, argv []string) (string, error) {
	r.Llamadas = append(r.Llamadas, append([]string(nil), argv...))
	if r.FallarEn == "buscar" {
		return "", &Error{Codigo: "cli", Mensaje: "listar PR rechazado"}
	}
	if r.PRs == "" {
		return "[]", nil
	}
	return r.PRs, nil
}

func (r *Registro) Empujar(_ context.Context, worktree, rama string) error {
	r.Llamadas = append(r.Llamadas, []string{"git", "push", "origin", "HEAD:refs/heads/" + rama})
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
