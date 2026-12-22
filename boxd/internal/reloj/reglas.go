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

// Head devuelve el commit del worktree.
func (GitCLI) Head(ctx context.Context, worktree string) string {
	out, err := comandoGit(ctx, worktree, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

type conHead interface {
	Head(context.Context, string) string
}

// AnotarVeredicto guarda la revisión del commit actual del worktree.
func AnotarVeredicto(ctx context.Context, st Store, g Git, id string, aprobado bool, quien, nota string, ahora time.Time) (WI, error) {
	if strings.TrimSpace(quien) == "" {
		return WI{}, &Error{Codigo: "veredicto_sin_autor", Mensaje: "decí quién revisó con --quien"}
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
		return WI{}, &Error{Codigo: "git", Mensaje: "no se pudo leer el commit del worktree"}
	}
	if nom, mail, ok := leerAutor(ctx, g, w.Worktree); ok && mismoAutor(quien, nom, mail) {
		return WI{}, &Error{Codigo: "veredicto_autor", Mensaje: "quien revisó es el autor del commit (" + nom + "). Tiene que firmar otro."}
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

func cuentaTocados(ctx context.Context, g Git, worktree, base string) (codigo, tests, e2e int, ok bool) {
	tocados, err := g.Tocados(ctx, worktree, base)
	if err != nil {
		return 0, 0, 0, false
	}
	for _, rel := range tocados {
		switch Clasificar(rel) {
		case EtapaCodigo:
			codigo++
		case EtapaTests:
			tests++
		case EtapaE2E:
			e2e++
		}
	}
	return codigo, tests, e2e, true
}

// chequearReglas devuelve el código de la primera regla que no se cumple, o vacío.
func chequearReglas(ctx context.Context, w WI, g Git, ahora time.Time) (codigo, detalle string) {
	if w.Reglas.TestsConCodigo && g != nil {
		cod, tests, e2e, ok := 0, 0, 0, false
		if a, err := Observar(ctx, g, w, ahora); err == nil {
			ok = true
			cod = a.Archivos[EtapaCodigo]
			tests = a.Archivos[EtapaTests]
			e2e = a.Archivos[EtapaE2E]
		}
		// origin/prTarget...HEAD es vacío si el commit está en esa rama.
		// Desde el alta igual se ve el archivo.
		if ok && w.BaseSHA != "" {
			if c2, t2, e2, ok2 := cuentaTocados(ctx, g, w.Worktree, w.BaseSHA); ok2 {
				cod += c2
				tests += t2
				e2e += e2
			}
		}
		if ok && cod > 0 && tests == 0 && e2e == 0 {
			return "sin_tests", "la rama cambia código y no toca ningún test ni e2e"
		}
	}
	if cod, det := chequearUrgente(ctx, w, g); cod != "" {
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
			return "sin_veredicto", "falta la revisión de alguien que no sea el autor: boxd veredicto --wi " + w.ID + " --aprueba --quien NOMBRE --nota \"qué miró\""
		}
		if !v.Aprobado {
			return "veredicto_rechazado", "la revisión de " + v.Quien + " rechazó este cambio: " + v.Nota
		}
		if h, ok := g.(conHead); ok {
			if sha := h.Head(ctx, w.Worktree); sha != "" && sha != v.SHA {
				return "veredicto_viejo", "la revisión es de otro commit (" + corto(v.SHA) + "); el actual es " + corto(sha)
			}
		}
		if nom, mail, ok := leerAutor(ctx, g, w.Worktree); ok && mismoAutor(v.Quien, nom, mail) {
			return "veredicto_autor", "quien revisó es el autor del commit (" + nom + "). Tiene que firmar otro."
		}
		if w.Reglas.Informe && len([]rune(strings.TrimSpace(v.Nota))) < 20 {
			return "veredicto_sin_nota", "la nota tiene que decir qué se miró, en una oración"
		}
	}
	if w.Reglas.Informe && (w.Plan == nil || len(w.Plan.Journeys) == 0) {
		return "informe_sin_plan", "la regla informe exige un plan validado, con un journey por criterio"
	}
	return "", ""
}

// Autor es el nombre y el mail del último commit. ok es falso si git no responde.
func (GitCLI) Autor(ctx context.Context, worktree string) (string, string, bool) {
	out, err := comandoGit(ctx, worktree, "log", "-1", "--format=%an%x00%ae").Output()
	if err != nil {
		return "", "", false
	}
	p := strings.SplitN(strings.TrimRight(string(out), "\n"), "\x00", 2)
	if len(p) != 2 || strings.TrimSpace(p[0]) == "" {
		return "", "", false
	}
	return p[0], strings.TrimSpace(p[1]), true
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
