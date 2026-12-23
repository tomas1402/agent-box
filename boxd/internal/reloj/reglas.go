package reloj

import (
	"context"
	"strings"
	"time"
)

// Reglas son las condiciones de proceso que el harness puede exigir además de
// los gates. Se chequean antes de correr nada: son baratas y no gastan RAM.
type Reglas struct {
	// TestsConCodigo: una rama que toca código tiene que tocar también tests o e2e.
	TestsConCodigo bool `json:"testsConCodigo,omitempty"`
	// Veredicto: alguien que no es el autor aprobó exactamente este commit.
	Veredicto bool `json:"veredicto,omitempty"`
	// PlanE2E: hay un plan de e2e (un journey por AC) validado por boxd y aprobado por un
	// revisor, y cada journey falló antes de pasar. Apagada por default: los harness
	// existentes no cambian.
	PlanE2E bool `json:"planE2E,omitempty"`
	// Informe: publicar escribe .caja/informe.html y no sale si falta la nota de un
	// revisor que no sea el autor del commit, o la evidencia de cada criterio.
	Informe bool `json:"informe,omitempty"`
}

// Veredicto es la revisión de un commit. Lo anota quien revisa, desde el host;
// la caja no tiene cómo escribirlo. Vale para un solo commit: un push nuevo lo vence.
type Veredicto struct {
	SHA      string `json:"sha"`
	Aprobado bool   `json:"aprobado"`
	Quien    string `json:"quien"`
	Nota     string `json:"nota,omitempty"`
	TS       string `json:"ts"`
}

type conHead interface {
	Head(context.Context, string) string
}

// AnotarVeredicto guarda la revisión del commit actual del worktree.
func AnotarVeredicto(ctx context.Context, st Store, g Git, id string, aprobado bool, quien, nota string, ahora time.Time) (WI, error) {
	if strings.TrimSpace(quien) == "" {
		return WI{}, &Error{Codigo: "veredicto_sin_autor", Mensaje: "say who reviewed with --by"}
	}
	soltar, ocupado, err := st.Trabar(id, true)
	if err != nil {
		return WI{}, err
	}
	_ = ocupado
	defer soltar()
	w, err := st.Load(id)
	if err != nil {
		return WI{}, err
	}
	h, ok := g.(conHead)
	sha := ""
	if ok {
		sha = h.Head(ctx, w.Worktree)
	}
	if sha == "" {
		return WI{}, &Error{Codigo: "git", Mensaje: "could not read the worktree commit"}
	}
	if nom, mail, ok := leerAutor(ctx, g, w.Worktree); ok && mismoAutor(quien, nom, mail) {
		return WI{}, &Error{Codigo: "veredicto_autor", Mensaje: "the reviewer is the author of the commit (" + nom + "). Someone else has to sign."}
	}
	w.Veredicto = &Veredicto{SHA: sha, Aprobado: aprobado, Quien: quien, Nota: nota, TS: ahora.Format(time.RFC3339)}
	valor := "aprobado"
	if !aprobado {
		valor = "rechazado"
	}
	w.evento(ahora, "veredicto", valor, quien)
	w.Actualizado = ahora.Format(time.RFC3339)
	return w, st.Save(w)
}

// commitFijo es el commit que publicar importó al repo de boxd, con su autor leído de ahí.
type commitFijo struct {
	SHA, Autor, Mail string
	AutorOK          bool
	// Cambios: lo que el commit cambia desde el commit del alta (y el error, si no se pudo).
	Cambios    []string
	ErrCambios error
}

// conCommiteados lo cumple un Git que sabe listar lo commiteado desde el alta.
type conCommiteados interface {
	Commiteados(ctx context.Context, w WI) ([]string, error)
}

const codReglasGit = "reglas_git"

// chequearReglas devuelve el código de la primera regla que no se cumple, o vacío.
// Falla cerrado: si una regla necesita a git y git no contesta, la regla no se saltea;
// publicar se niega con reglas_git.
func chequearReglas(ctx context.Context, w WI, g Git, ahora time.Time, fijo *commitFijo) (codigo, detalle string) {
	if w.Reglas.TestsConCodigo {
		// Solo cuenta lo commiteado: el diff del commit que sale contra el commit del alta.
		// Un test sin trackear en el worktree no llega al PR.
		var cambios []string
		var err error
		switch {
		case fijo != nil:
			cambios, err = fijo.Cambios, fijo.ErrCambios
		default:
			c, ok := g.(conCommiteados)
			if !ok || g == nil {
				return codReglasGit, "the testsConCodigo rule needs to read the branch commits and no git is available"
			}
			cambios, err = c.Commiteados(ctx, w)
		}
		if err != nil {
			return codReglasGit, "the testsConCodigo rule could not list what the commit changes: " + mensajeDe(err)
		}
		cod, tests, e2e := 0, 0, 0
		for _, rel := range cambios {
			switch Clasificar(rel) {
			case EtapaCodigo:
				cod++
			case EtapaTests:
				tests++
			case EtapaE2E:
				e2e++
			}
		}
		if cod > 0 && tests == 0 && e2e == 0 {
			return "sin_tests", "the commit changes code and brings no test or e2e (uncommitted files do not count)"
		}
	}
	if cod, det := chequearUrgente(ctx, w, g, fijo); cod != "" {
		return cod, det
	}
	if cod, det := chequearPlan(w); cod != "" {
		return cod, det
	}
	if cod, det := chequearRojo(w); cod != "" {
		return cod, det
	}
	if w.Reglas.Veredicto || w.Reglas.Informe {
		v := w.Veredicto
		if v == nil {
			return "sin_veredicto", "a review by someone other than the author is missing: boxd verdict --wi " + w.ID + " --approve --by NAME --note \"what you looked at\""
		}
		if !v.Aprobado {
			return "veredicto_rechazado", "the review by " + v.Quien + " rejected this change: " + v.Nota
		}
		sha, nom, mail, autorOK := "", "", "", false
		if fijo != nil {
			sha, nom, mail, autorOK = fijo.SHA, fijo.Autor, fijo.Mail, fijo.AutorOK
		} else {
			if h, ok := g.(conHead); ok {
				sha = h.Head(ctx, w.Worktree)
			}
			nom, mail, autorOK = leerAutor(ctx, g, w.Worktree)
		}
		if sha == "" {
			return codReglasGit, "could not read the commit to publish: without it there is no knowing whether the review is for this commit"
		}
		if sha != v.SHA {
			return "veredicto_viejo", "the review is for another commit (" + corto(v.SHA) + "); the current one is " + corto(sha)
		}
		if !autorOK {
			return codReglasGit, "could not read the author of commit " + corto(sha) + ": without it there is no knowing whether the reviewer is someone else"
		}
		if mismoAutor(v.Quien, nom, mail) {
			return "veredicto_autor", "the reviewer is the author of the commit (" + nom + "). Someone else has to sign."
		}
		if w.Reglas.Informe && len([]rune(strings.TrimSpace(v.Nota))) < 20 {
			return "veredicto_sin_nota", "the note has to say what was looked at, in one sentence"
		}
	}
	if w.Reglas.Informe && (w.Plan == nil || len(w.Plan.Journeys) == 0) {
		return "informe_sin_plan", "the informe rule requires a validated plan, with one journey per criterion"
	}
	return "", ""
}

func leerAutor(ctx context.Context, g Git, worktree string) (string, string, bool) {
	a, ok := g.(interface {
		Autor(context.Context, string) (string, string, bool)
	})
	if !ok || g == nil {
		return "", "", false
	}
	return a.Autor(ctx, worktree)
}

func mismoAutor(quien, nombre, email string) bool {
	q := strings.ToLower(strings.TrimSpace(quien))
	if q == "" {
		return false
	}
	n := strings.ToLower(strings.TrimSpace(nombre))
	e := strings.ToLower(strings.TrimSpace(email))
	if n != "" && q == n {
		return true
	}
	if e != "" && (q == e || q == n+" <"+e+">") {
		return true
	}
	return false
}

func corto(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}
