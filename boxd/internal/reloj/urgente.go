package reloj

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"
)

// El carril urgente es para un bug que no puede esperar la suite completa. No saca controles:
// los corre de este lado del PR o del otro.
//
//	publicar --urgente   gates cortos y el test que reproduce el bug; abre el PR en BORRADOR.
//	publicar             todos los gates duros, e2e fresco y revisión de otro; recién ahí
//	                     saca el PR de borrador y el WI queda listo.
//
// Lo que reemplaza es el plan de e2e y el informe por criterio: a cambio boxd tiene que haber
// visto fallar el test que reproduce el bug. No entra lo que toca áreas sensibles.

// Urgente es el carril fijado en el alta, y lo que boxd vio. Vive en el host.
type Urgente struct {
	Gates   []string `json:"gates"`
	Repro   string   `json:"repro"`
	Excluir []string `json:"excluir,omitempty"`
	// RojoTS: cuándo boxd vio fallar el test que reproduce el bug.
	RojoTS     string `json:"rojoTs,omitempty"`
	BorradorTS string `json:"borradorTs,omitempty"`
}

// ProveedorBorrador lo implementa el proveedor que sabe abrir un PR en borrador y sacarlo.
type ProveedorBorrador interface {
	PRBorrador(w WI, rama, titulo, descripcion string) []string
	// SacarBorrador devuelve los comandos que dejan el PR listo para mergear, con su
	// descripción definitiva.
	SacarBorrador(w WI, url, descripcion string) [][]string
}

func (a azure) PRBorrador(w WI, rama, titulo, descripcion string) []string {
	return append(a.PR(w, rama, titulo, descripcion), "--draft", "true")
}

func (azure) SacarBorrador(w WI, url, descripcion string) [][]string {
	return [][]string{append([]string{"az", "repos", "pr", "update", "--id", numeroPR(url), "--draft", "false",
		"--description", descripcion}, append(argsDestino(w.Tracker, false), "--output", "none")...)}
}

func (g github) PRBorrador(w WI, rama, titulo, descripcion string) []string {
	return append(g.PR(w, rama, titulo, descripcion), "--draft")
}

func (github) SacarBorrador(w WI, url, descripcion string) [][]string {
	n := numeroPR(url)
	return [][]string{
		{"gh", "pr", "edit", n, "--repo", w.Tracker.Repo, "--body", cuerpoGitHub(w, descripcion)},
		{"gh", "pr", "ready", n, "--repo", w.Tracker.Repo},
	}
}

// numeroPR saca el número de ".../pullrequest/7", ".../pull/7" o "PR 7".
func numeroPR(url string) string {
	return url[strings.LastIndexAny(url, "/ ")+1:]
}

// LeerUrgente lee la sección `urgente` del harness y el gate que reproduce el bug.
func LeerUrgente(configPath string) (Urgente, Gate, error) {
	malo := func(m string) (Urgente, Gate, error) {
		return Urgente{}, Gate{}, &Error{Codigo: "urgente_config", Mensaje: m}
	}
	b, err := os.ReadFile(configPath)
	if err != nil {
		return Urgente{}, Gate{}, err
	}
	var c struct {
		Gates []struct {
			Name string `json:"name"`
		} `json:"gates"`
		Urgente *struct {
			Gates []string `json:"gates"`
			Repro struct {
				Name       string `json:"name"`
				Cmd        string `json:"cmd"`
				TimeoutSec int    `json:"timeoutSec"`
				MemMB      int    `json:"memMb"`
			} `json:"repro"`
			Excluir []string `json:"excluir"`
		} `json:"urgente"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return malo(err.Error())
	}
	if c.Urgente == nil {
		return malo("the harness does not declare the urgente section: use a normal box")
	}
	r := c.Urgente.Repro
	if r.Name == "" || r.Cmd == "" {
		return malo("urgente.repro needs name and cmd: the tests the branch touches")
	}
	hay := map[string]bool{}
	for _, g := range c.Gates {
		hay[g.Name] = true
	}
	if hay[r.Name] {
		return malo("urgente.repro cannot be named like a gate: " + r.Name)
	}
	for _, g := range c.Urgente.Gates {
		if !hay[g] {
			return malo("urgente.gates names a gate that does not exist: " + g)
		}
	}
	return Urgente{Gates: c.Urgente.Gates, Repro: r.Name, Excluir: c.Urgente.Excluir},
		Gate{Nombre: r.Name, Cmd: r.Cmd, TimeoutSec: r.TimeoutSec, MemMB: r.MemMB}, nil
}

// HacerUrgente pone en el carril a una caja recién admitida.
func HacerUrgente(st Store, id, configPath string) error {
	u, repro, err := LeerUrgente(configPath)
	if err != nil {
		return err
	}
	w, err := st.Load(id)
	if err != nil {
		return err
	}
	w.Urgente = &u
	w.Gates = append(w.Gates, repro) // no es duro: la suite completa ya incluye ese test
	w.Reglas = Reglas{TestsConCodigo: true, Veredicto: true}
	return st.Save(w)
}

// areasSensibles son los pedazos de ruta que no van por el carril urgente. Peca de más a
// propósito: lo que cae acá va por una caja normal.
var areasSensibles = []string{"auth", "login", "guards/", ".guard.", "tenant", "permis", "crypt", "secret",
	"payment", "pago", "cobran", "billing", "migra", "schema", ".sql", "prisma"}

func areaSensible(rel string, extra []string) string {
	p := strings.ToLower(strings.ReplaceAll(rel, "\\", "/"))
	for _, a := range append(append([]string(nil), areasSensibles...), extra...) {
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" && strings.Contains(p, a) {
			return a
		}
	}
	return ""
}

// chequearUrgente vale para el borrador y para el publicar final: el carril relaja el plan
// de e2e, y saltearse el borrador no puede ser la forma de esquivar las dos cosas.
func chequearUrgente(ctx context.Context, w WI, g Git, fijo *commitFijo) (codigo, detalle string) {
	if w.Urgente == nil {
		return "", ""
	}
	// Cuenta lo que trae el commit que sale; sin repo de boxd, lo que toca el worktree.
	var tocados []string
	var err error
	if fijo != nil {
		tocados, err = fijo.Cambios, fijo.ErrCambios
	} else if g == nil {
		return codReglasGit, "the urgent lane needs to read which files the branch touches"
	} else {
		base := ""
		if w.PRTarget != "" {
			base = "origin/" + w.PRTarget
		}
		tocados, err = g.Tocados(ctx, w.Worktree, base)
	}
	if err != nil {
		return codReglasGit, "the urgent lane could not read what the branch touches: " + mensajeDe(err)
	}
	for _, rel := range tocados {
		if c := Clasificar(rel); c == EtapaTests || c == EtapaE2E || c == EtapaDocs {
			continue
		}
		if a := areaSensible(rel, w.Urgente.Excluir); a != "" {
			return "urgente_excluido", rel + " is a sensitive area (" + a + "): it goes through a normal box (repeat box create without --urgent)"
		}
	}
	if w.Urgente.RojoTS == "" {
		return "sin_rojo", "boxd did not see the test that reproduces the bug fail: with the test written and without the fix, boxd step --wi " + w.ID + " --gate " + w.Urgente.Repro
	}
	return "", ""
}

// anotarRojoUrgente registra que el test que reproduce el bug falló. Solo cuenta si la rama ya
// toca un test y el comando terminó por su cuenta: 124 o más es un corte (timeout, OOM, señal)
// o un comando que no existe. No distingue un test que falla de uno que no compila.
func anotarRojoUrgente(ctx context.Context, w *WI, gate string, exit int, g Git, ahora time.Time) {
	if w.Urgente == nil || w.Urgente.Repro != gate || w.Urgente.RojoTS != "" || exit < 1 || exit >= 124 || g == nil {
		return
	}
	if !tocaTests(ctx, *w, g, ahora) {
		return
	}
	w.Urgente.RojoTS = ahora.Format(time.RFC3339)
	w.evento(ahora, "urgente", "rojo", gate+" failed before the fix")
}

func gatesUrgentes(w WI) []Gate {
	var out []Gate
	for _, n := range append([]string{w.Urgente.Repro}, w.Urgente.Gates...) {
		for _, g := range w.Gates {
			if g.Nombre == n {
				out = append(out, g)
			}
		}
	}
	return out
}

// publicarBorrador es la salida corta: con los gates urgentes en verde, sube la rama y abre el
// PR en borrador. No comenta ni adjunta en el WI y no lo deja listo: eso es de publicar.
func publicarBorrador(ctx context.Context, w *WI, inf *Informe, opt Opciones, prov Proveedor, rama, sha string) {
	ahora := opt.ahora()
	frenar := func(paso, codigo, detalle string) {
		if ctx.Err() != nil {
			inf.Codigo, inf.Detalle, inf.Fase = CausaCancelada, canceledAt(paso), w.Fase
			return
		}
		anotarFallo(w, paso, ahora)
		inf.Codigo, inf.Detalle, inf.Fase = codigo, detalle, w.Fase
	}
	if rojo := primerFallo(inf.Gates); rojo != "" {
		frenar(rojo, "gates_rojos", rojo)
		return
	}
	pb, ok := prov.(ProveedorBorrador)
	if !ok {
		inf.Codigo, inf.Detalle = "sin_borrador", "provider "+w.Tracker.Provider+" does not open draft PRs"
		return
	}
	if opt.Salida == nil {
		frenar("credencial", "credencial_ausente", "")
		return
	}
	w.Rama = rama
	// Se mira antes de subir nada: si el PR ya no es borrador, un push le metería commits sin
	// la suite a algo que se puede mergear.
	lista, err := opt.Salida.BuscarPR(ctx, prov.PRsDeRama(*w, rama))
	if err != nil {
		frenar("pr", "pr", mensajeDe(err))
		return
	}
	url := ""
	for _, p := range prov.LeerPRs(lista) {
		if p.Estado != "abierto" {
			continue
		}
		if !p.Borrador {
			inf.Codigo, inf.Detalle = "pr_abierto", p.URL+" is no longer a draft: use publish without --urgent"
			return
		}
		url = p.URL
	}
	if !opt.Ensayo {
		if err := opt.Salida.Empujar(ctx, empujeDe(*w, opt, rama, sha)); err != nil {
			w.evento(ahora, "salida", "push", mensajeDe(err))
			frenar("push", "push", mensajeDe(err))
			return
		}
	}
	if url == "" {
		desc := "DRAFT from the urgent lane: the full suite, the e2e and the review are missing. Do not merge.\n\n"
		if d := strings.TrimSpace(opt.Descripcion); d != "" {
			desc += d + "\n\n"
		}
		out, err := opt.Salida.AbrirPR(ctx, pb.PRBorrador(*w, rama, tituloPR(*w), desc+resumenGates(inf.Gates)))
		if err != nil {
			frenar("pr", "pr", mensajeDe(err))
			return
		}
		url = o(prov.URL(out), out)
	}
	if opt.Ensayo {
		cerrarEnsayoVerde(w, inf, ahora)
		return
	}
	w.PR, inf.PR = url, url
	w.Urgente.BorradorTS = ahora.Format(time.RFC3339)
	w.evento(ahora, "urgente", "borrador", url)
	w.FallosSeguidos, w.UltimoGate = 0, ""
	if w.Fase != Trabajando {
		w.ponerFase(Trabajando, ahora, "draft opened")
	}
	inf.Codigo, inf.Fase = "borrador_abierto", w.Fase
	inf.Detalle = "missing: review by someone else (boxd verdict) and boxd publish --wi " + w.ID + ", which runs everything and takes it out of draft"
}

// empujeDe arma el push de la rama de salida. Con repo de boxd sale el commit fijado.
func empujeDe(w WI, opt Opciones, rama, sha string) Empuje {
	emp := Empuje{URL: RemotoDeWI(w), Tracker: w.Tracker, SHA: sha, Rama: rama, Worktree: w.Worktree}
	if opt.Entrega != nil {
		emp.Repo = opt.Entrega.Repo(w.ID)
	}
	return emp
}

// tocaTests dice si la rama toca un test, sin commitear o ya commiteado desde el alta.
func tocaTests(ctx context.Context, w WI, g Git, ahora time.Time) bool {
	if a, err := Observar(ctx, g, w, ahora); err == nil && a.Archivos[EtapaTests]+a.Archivos[EtapaE2E] > 0 {
		return true
	}
	c, ok := g.(conCommiteados)
	if !ok {
		return false
	}
	rutas, err := c.Commiteados(ctx, w)
	if err != nil {
		return false
	}
	for _, r := range rutas {
		if e := Clasificar(r); e == EtapaTests || e == EtapaE2E {
			return true
		}
	}
	return false
}
