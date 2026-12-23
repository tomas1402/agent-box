package reloj

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Runner interface {
	Run(ctx context.Context, dir, nombre, cmd string) (exit int, cola string, err error)
}

// Memoria aplica el techo. highAplicado es falso si el backend solo pudo
// escribir memory.max (docker update).
type Memoria interface {
	Aplicar(id string, maxMB, highMB int) (highAplicado bool, err error)
}

// Salida escribe el WI y abre el PR. Corte A no ejecuta az: el registro
// guarda los argv para revisarlos. El exec queda afuera hasta tener un WI de prueba.
type Salida interface {
	Comentar(ctx context.Context, argv []string) error
	AbrirPR(ctx context.Context, argv []string) (url string, err error)
	// BuscarPR corre el comando que lista los PR de la rama y devuelve su stdout.
	BuscarPR(ctx context.Context, argv []string) (string, error)
	// Empujar sube un commit exacto a la rama del remoto, solo fast-forward (nunca force).
	Empujar(ctx context.Context, p Empuje) error
}

// Empuje es el push de publicar: el commit certificado, desde el repo de boxd, a la URL
// registrada en el alta. Nada de esto sale del worktree del agente.
type Empuje struct {
	Repo string // el repo de boxd del WI
	URL  string // RemotoDeWI
	// Tracker: contra él se valida la URL antes de empujar.
	Tracker Tracker
	SHA     string
	Rama    string
	// Worktree solo decide con qué usuario sale el push cuando boxd corre como root sin sudo.
	Worktree string
}

type Opciones struct {
	// Entrega trae el trabajo de la caja al repo de boxd. Con ella publicar fija el commit
	// antes de los gates, lo recompara antes del push y empuja ese commit. Sin ella (los
	// tests de la librería) no hay commit fijado y una salida real se niega a empujar.
	Entrega Entregador
	Aplicar bool
	Perfil  Perfil
	Vivas   []CajaViva
	Runner  Runner
	Mem     Memoria
	Sonda   Sonda
	Salida  Salida
	// Git es opcional: con él, al terminar la corrida la etapa vuelve a salir
	// de los archivos del worktree.
	Git   Git
	Ahora func() time.Time
	// Ensayo: corre todo y arma los argv, pero no deja el WI listo. Un ensayo
	// verde no puede tapar la publicación de verdad.
	Ensayo bool
	// Descripcion es el texto del PR (qué cambió, cómo se valida). La escribe el
	// orquestador en el host; el reloj le agrega al final el resultado de los gates.
	Descripcion string
	// Urgente: solo los gates del carril urgente, y el PR sale en borrador.
	Urgente bool
	// Preflight lo corre preparar antes de tocar la caja. SinPreflight lo saltea (solo
	// tests u offline) y queda anotado en los eventos del WI. Sin ninguno de los dos no
	// se chequea nada: es lo que usan los tests de la librería.
	Preflight    func(context.Context, WI) ResultadoPreflight
	SinPreflight bool
	// Robustez: admisión por memoria real, techo por gate, pico y reintento de
	// infraestructura. Nil: el presupuesto por reservas de siempre (CabeBurst).
	Robustez *Robustez
}

type GateInforme struct {
	Nombre       string `json:"nombre"`
	Exit         int    `json:"exit"`
	Preexisting  bool   `json:"preexisting"`
	Cola         string `json:"cola,omitempty"`
	MS           int64  `json:"ms"`
	Reemplazado  bool   `json:"reemplazado,omitempty"`
	SinEvidencia bool   `json:"sinEvidencia,omitempty"`
}

type Informe struct {
	WI        string        `json:"wi"`
	Fase      Fase          `json:"fase"`
	Codigo    string        `json:"codigo,omitempty"`
	Gates     []GateInforme `json:"gates"`
	E2ERuta   string        `json:"e2eRuta,omitempty"`
	E2EFresco bool          `json:"e2eFresco"`
	Detalle   string        `json:"detalle,omitempty"`
	Publico   bool          `json:"publico"`
	PR        string        `json:"pr,omitempty"`
	Memoria   MemInforme    `json:"memoria"`
}

type MemInforme struct {
	Subio        bool `json:"subio"`
	Bajo         bool `json:"bajo"`
	BurstMB      int  `json:"burstMB"`
	HighAplicado bool `json:"highAplicado"`
}

func (o Opciones) ahora() time.Time {
	if o.Ahora != nil {
		return o.Ahora()
	}
	return time.Now()
}

func Publicar(ctx context.Context, st Store, id string, opt Opciones) (inf Informe, err error) {
	w, err := st.Load(id)
	if err != nil {
		return Informe{}, err
	}
	inf.WI = id
	inf.Fase = w.Fase
	if w.Fase == Escalado {
		inf.Codigo = "escalado"
		return inf, nil
	}
	if Terminado(w.Fase) {
		inf.Codigo = "ya_listo"
		return inf, nil
	}
	if !opt.Aplicar {
		inf.Codigo = "seco"
		for _, g := range gatesDuros(w.Gates) {
			inf.Gates = append(inf.Gates, GateInforme{Nombre: g.Nombre, Exit: -1})
		}
		return inf, nil
	}
	if err := sondaLimpia(opt.Sonda, id); err != nil {
		if er, ok := err.(*Error); ok {
			inf.Codigo = er.Codigo
			return inf, nil
		}
		return inf, err
	}
	if err := opt.Perfil.validar(); err != nil {
		inf.Codigo = "perfil"
		return inf, nil
	}
	if opt.Robustez == nil && !CabeBurst(opt.Perfil, opt.Vivas, id) {
		inf.Codigo = "presupuesto"
		return inf, nil
	}
	if opt.Runner == nil {
		inf.Codigo = "runner_ausente"
		return inf, nil
	}
	soltar, ocupado, err := st.Trabar(id, false)
	if err != nil {
		return inf, err
	}
	if ocupado {
		inf.Codigo = "en_curso"
		return inf, nil
	}
	defer soltar()
	if w, err = st.Load(id); err != nil {
		return inf, err
	}
	if sinDependencias(w) {
		inf.Codigo, inf.Detalle = "sin_dependencias", detalleSinDependencias(w)
		return inf, nil
	}
	if w.MigracionRota != nil {
		inf.Codigo, inf.Detalle = "migracion_rota", w.MigracionRota.Detalle
		return inf, nil
	}
	// La rama de salida la decide boxd, y nunca es una protegida.
	rama, errRama := RamaDestino(w)
	if errRama != nil && !sinProveedor(w.Tracker) {
		er := errRama.(*Error)
		inf.Codigo, inf.Detalle = er.Codigo, er.Mensaje
		return inf, nil
	}
	// El commit se fija acá: es el que se revisa, el que corren los gates y el que se empuja.
	var fijo *commitFijo
	if opt.Entrega != nil {
		if w.Modelo == ModeloClon {
			if cod, det := montajesDeClon(opt.Sonda, w); cod != "" {
				inf.Codigo, inf.Detalle = cod, det
				return inf, nil
			}
		}
		// Un estado anterior a que el alta registrara la URL: sale del tracker pineado.
		w.Remoto = RemotoDeWI(w)
		sha, e := opt.Entrega.Importar(ctx, w)
		if e != nil {
			inf.Codigo, inf.Detalle = "entrega", mensajeDe(e)
			return inf, nil
		}
		if sha != "" {
			fijo = &commitFijo{SHA: sha}
			fijo.Autor, fijo.Mail, fijo.AutorOK = opt.Entrega.Autor(ctx, w, sha)
			if w.Reglas.TestsConCodigo {
				fijo.Cambios, fijo.ErrCambios = opt.Entrega.Cambios(ctx, w, sha)
			}
		}
	}
	// Los gates corren sobre los archivos del worktree, y lo que se empuja es el commit. Si
	// hay archivos versionados modificados sin commitear, los gates certificarían otra cosa.
	if s, ok := opt.Git.(interface {
		Sucios(context.Context, string) ([]string, error)
	}); ok && fijo != nil {
		sucios, e := s.Sucios(ctx, w.Worktree)
		if e != nil {
			inf.Codigo, inf.Detalle = codReglasGit, "could not compare the worktree with commit "+corto(fijo.SHA)+": "+mensajeDe(e)
			return inf, nil
		}
		if len(sucios) > 0 {
			inf.Codigo = "arbol_sucio"
			inf.Detalle = fmt.Sprintf("%d tracked files are modified and uncommitted (the first: %s). publish pushes commit %s: commit or discard those changes so the gates run on what goes out", len(sucios), sucios[0], corto(fijo.SHA))
			return inf, nil
		}
	}
	// Las reglas de proceso van antes que los gates: no gastan RAM y no cuentan como fallo.
	reglas := w
	if opt.Urgente {
		if w.Urgente == nil {
			inf.Codigo, inf.Detalle = "no_urgente", "the box was not created with --urgent"
			return inf, nil
		}
		if sinProveedor(w.Tracker) {
			inf.Codigo, inf.Detalle = "tracker_incompleto", "the urgent lane ends in a draft PR and the harness has no tracker"
			return inf, nil
		}
		reglas.Reglas.Veredicto = false // la revisión llega con el PR en borrador
	}
	if cod, det := chequearReglas(ctx, reglas, opt.Git, opt.ahora(), fijo); cod != "" {
		inf.Codigo, inf.Detalle = cod, det
		return inf, nil
	}
	// El proveedor se valida antes de correr: no tiene sentido una suite de cinco
	// minutos para descubrir al final que el harness no dice a dónde va el PR.
	prov, hayProv := ProveedorDe(w.Tracker)
	if !sinProveedor(w.Tracker) {
		if !hayProv {
			inf.Codigo, inf.Detalle = "tracker_desconocido", "tracker.provider has to be azure, github or ninguno"
			return inf, nil
		}
		if falta := o(prov.Falta(w), map[bool]string{true: "prTarget"}[w.PRTarget == ""]); falta != "" {
			inf.Codigo, inf.Detalle = "tracker_incompleto", "the harness is missing "+falta
			return inf, nil
		}
	}

	// Con Robustez el techo lo sube cada gate a lo que pide; acá solo se baja al final.
	if opt.Mem != nil && opt.Robustez == nil {
		highBurst := opt.Perfil.BurstMB * 8 / 10
		highOK, e := opt.Mem.Aplicar(id, opt.Perfil.BurstMB, highBurst)
		if e != nil {
			inf.Codigo = "memoria_subir"
			return inf, nil
		}
		inf.Memoria.Subio = true
		inf.Memoria.BurstMB = opt.Perfil.BurstMB
		inf.Memoria.HighAplicado = highOK
	}
	if opt.Mem != nil {
		defer func() {
			if _, e := opt.Mem.Aplicar(id, opt.Perfil.EdicionMaxMB, opt.Perfil.EdicionHighMB); e == nil {
				inf.Memoria.Bajo = true
			}
		}()
	}

	inicio := opt.ahora()
	t0 := time.Now()
	tiempos := map[string]int64{}
	tipo, gates := "publicar", gatesDuros(w.Gates)
	if opt.Urgente {
		tipo, gates = "urgente", gatesUrgentes(w)
	}
	vv := &vivo{st: st, w: &w, dentro: opt.Runner, ahora: opt.ahora, tiempos: tiempos, rob: opt.Robustez, mem: opt.Mem, tipo: tipo}
	opt.Runner = vv
	defer func() {
		if vv.pedido > 0 {
			inf.Memoria.Subio, inf.Memoria.BurstMB = true, vv.pedido
		}
		cerrarCorrida(context.WithoutCancel(ctx), &w, &inf, tipo, inicio, t0, tiempos, opt.Git, opt.ahora())
		if fijo != nil && w.Corrida != nil {
			w.Corrida.SHA = fijo.SHA
		}
		if e := st.Save(w); e != nil && err == nil {
			err = e
		}
	}()
	for _, g := range gates {
		exit, cola, e := opt.Runner.Run(ctx, w.Worktree, g.Nombre, g.Cmd)
		if e != nil {
			exit = -1
		}
		res := GateInforme{Nombre: g.Nombre, Exit: exit, Cola: cola}
		if vv.excusado(g.Nombre, exit) {
			res.Preexisting = true
		}
		inf.Gates = append(inf.Gates, res)
		if ctx.Err() != nil {
			break
		}
	}
	// Told to stop: nothing is written outside and it does not count as a failed publish.
	if ctx.Err() != nil {
		inf.Codigo, inf.Detalle, inf.Fase = CausaCancelada, "boxd was told to stop: nothing was published", w.Fase
		return inf, nil
	}
	if opt.Urgente {
		if primerFallo(inf.Gates) != "" || !commitCambio(ctx, &w, &inf, opt, fijo, opt.ahora()) {
			publicarBorrador(ctx, &w, &inf, opt, prov, rama, shaDe(ctx, w, opt, fijo))
		}
		return inf, nil
	}
	codigoViaje, err := aplicarViajes(ctx, &w, &inf, opt, inicio)
	if err != nil {
		return inf, err
	}
	primero := primerFallo(inf.Gates)
	if primero != "" && inf.Codigo == "" && sinEvidencia(inf.Gates, primero) {
		inf.Codigo = "viaje_sin_evidencia"
	}
	if primero == "" && codigoViaje != "" && codigoViaje != "esperando-persona" {
		primero = codigoViaje
		inf.Codigo = codigoViaje
	}

	if ctx.Err() != nil {
		inf.Codigo, inf.Detalle, inf.Fase = CausaCancelada, "boxd was told to stop: nothing was published", w.Fase
		return inf, nil
	}

	ruta, e2eCodigo := chequearE2E(w, inicio)
	inf.E2ERuta = ruta
	inf.E2EFresco = e2eCodigo == ""
	if primero == "" && e2eCodigo != "" {
		primero = "e2e"
		inf.Codigo = e2eCodigo
	}
	if primero == "" && e2eCodigo == "" && w.Reglas.PlanE2E && w.Plan != nil {
		if falta := acsSinVerde(w, ruta); len(falta) > 0 {
			primero, inf.Codigo, inf.Detalle = "e2e", "ac_sin_verde", strings.Join(falta, ", ")+": no green test in the final e2e report"
		}
	}
	if primero == "" && w.Reglas.PlanE2E {
		if cod, det := chequearCarga(w, inicio); cod != "" {
			primero, inf.Codigo, inf.Detalle = "carga", cod, det
		}
	}
	if primero == "" && w.Reglas.Informe {
		if cod, det := chequearEvidenciaInforme(w); cod != "" {
			primero, inf.Codigo, inf.Detalle = "informe", cod, det
		} else if _, e := escribirInformeHTML(st, w, inf); e != nil {
			primero, inf.Codigo, inf.Detalle = "informe", "informe_escribir", e.Error()
		}
	}
	// Browse no tapa un gate rojo ni un e2e viejo, y no suma fallos.
	if codigoViaje == "esperando-persona" && primero == "" {
		inf.Codigo = codigoViaje
		inf.Fase = w.Fase
		return inf, nil
	}

	ahora := opt.ahora()
	if primero != "" {
		if inf.Codigo == "" {
			inf.Codigo = "gates_rojos"
		}
		// El informe se completa en varios intentos. No es un gate rojo y no escala.
		if !strings.HasPrefix(inf.Codigo, "informe_") {
			anotarFallo(&w, primero, ahora)
		}
		inf.Fase = w.Fase
		if err := st.Save(w); err != nil {
			return inf, err
		}
		return inf, nil
	}

	if commitCambio(ctx, &w, &inf, opt, fijo, ahora) {
		return inf, st.Save(w)
	}
	if sinProveedor(w.Tracker) {
		// Sin tracker: los gates deciden y no se escribe afuera.
		if opt.Ensayo {
			cerrarEnsayoVerde(&w, &inf, ahora)
			return inf, nil
		}
		marcarListo(&w, ahora)
		inf.Publico, inf.Fase = true, Listo
		return inf, st.Save(w)
	}
	if opt.Salida == nil {
		anotarFallo(&w, "credencial", ahora)
		inf.Codigo = "credencial_ausente"
		inf.Fase = w.Fase
		if err := st.Save(w); err != nil {
			return inf, err
		}
		return inf, nil
	}

	w.Rama = rama
	w.ponerEtapa(EtapaPublicando, "push, PR and comment on the WI", ahora)
	_ = st.Save(w)
	head := shaDe(ctx, w, opt, fijo)
	descripcion := "Clock: hard gates exit zero. Nothing was merged."
	ticket := w.NumeroTicket()
	if opt.Descripcion != "" {
		descripcion = strings.TrimSpace(opt.Descripcion) + "\n\n" + resumenGates(inf.Gates)
	} else if ticket == "" {
		// Sin work item no hay comentario: el resultado de los gates queda en el PR.
		descripcion = resumenGates(inf.Gates)
	}
	// El orden importa: sin la rama arriba el PR no tiene esos commits, y el comentario
	// va recien cuando hay PR, para que un reintento no lo duplique.
	frenar := func(paso string, e error) (Informe, error) {
		if ctx.Err() != nil {
			inf.Codigo, inf.Detalle, inf.Fase = CausaCancelada, canceledAt(paso), w.Fase
		} else {
			anotarFallo(&w, paso, ahora)
			inf.Codigo, inf.Detalle, inf.Fase = paso, mensajeDe(e), w.Fase
		}
		w.evento(ahora, "salida", paso, inf.Detalle)
		if err := st.Save(w); err != nil {
			return inf, err
		}
		return inf, nil
	}
	if !opt.Ensayo {
		if err := opt.Salida.Empujar(ctx, empujeDe(w, opt, rama, head)); err != nil {
			return frenar("push", err)
		}
	}
	url, yaMergeado, borrador := "", false, false
	if salidaLista, err := opt.Salida.BuscarPR(ctx, prov.PRsDeRama(w, rama)); err != nil {
		return frenar("pr", err)
	} else {
		for _, p := range prov.LeerPRs(salidaLista) {
			if p.Estado == "abierto" {
				// Un PR abierto se reusa solo si muestra el commit certificado. Después del
				// push la punta de la rama es ese commit; si el PR dice otro, alguien empujó
				// a la rama por fuera del reloj (o el tracker todavía no lo refrescó).
				if fijo != nil && !opt.Ensayo && p.Head != fijo.SHA {
					return frenar("pr_otro_commit", &Error{Mensaje: "the open PR " + p.URL + " is at " + o(corto(p.Head), "a commit the tracker does not report") + " and the certified commit is " + corto(fijo.SHA) + ". If the push just went out, repeat publish; if not, someone pushed to " + rama + " outside the clock"})
				}
				url, borrador = p.URL, p.Borrador
				break
			}
			if p.Estado == "mergeado" && head != "" && p.Head == head && url == "" {
				url, yaMergeado = p.URL, true
			}
		}
	}
	if url != "" {
		w.evento(ahora, "salida", "pr", map[bool]string{true: "already merged: ", false: "reusing the open PR: "}[yaMergeado]+url)
	} else {
		salidaPR, err := opt.Salida.AbrirPR(ctx, prov.PR(w, rama, tituloPR(w), descripcion))
		if err != nil {
			return frenar("pr", err)
		}
		url = o(prov.URL(salidaPR), salidaPR)
		// El PR recién abierto también tiene que mostrar el commit certificado: entre el push
		// y el alta del PR alguien pudo empujar otra cosa a la rama.
		if fijo != nil && !opt.Ensayo {
			lista, err := opt.Salida.BuscarPR(ctx, prov.PRsDeRama(w, rama))
			if err != nil {
				return frenar("pr", err)
			}
			// Se busca ese PR, por el número que devolvió su creación: otro PR abierto de la
			// misma rama no dice nada del que se acaba de abrir.
			id := idDePR(url)
			visto, hay := "", false
			for _, p := range prov.LeerPRs(lista) {
				if id != "" && p.ID == id {
					hay, visto = p.Estado == "abierto", p.Head
					break
				}
			}
			if !hay || visto != fijo.SHA {
				w.PR = url
				return frenar("pr_otro_commit", &Error{Mensaje: "PR " + url + " was opened, but the tracker shows it at " + o(corto(visto), "a commit it does not report") + " and the certified commit is " + corto(fijo.SHA) + ": someone pushed to " + rama + " outside the clock. Not marked ready"})
			}
		}
	}
	// Un PR ya mergeado con este commit ya tuvo su comentario (antes se comentaba antes de
	// abrir el PR): volver a comentar solo duplica.
	// El reporte e2e se adjunta antes del comentario: si falla, el reintento no duplica
	// el comentario (Comentado sigue vacío) y si sale, no se vuelve a subir (Adjuntado).
	if ticket != "" && !yaMergeado && (head == "" || w.Adjuntado != head) {
		nombre, err := adjuntarE2E(ctx, w, prov, opt.Salida, inf.E2ERuta, head)
		if err != nil {
			return frenar("adjunto", err)
		}
		if nombre != "" {
			w.evento(ahora, "salida", "adjunto", nombre)
			if !opt.Ensayo {
				w.Adjuntado = head
			}
		}
	}
	if ticket != "" && !yaMergeado && (head == "" || w.Comentado != head) {
		if err := opt.Salida.Comentar(ctx, prov.Comentario(w, armarDiscusion(ctx, w, inf, opt))); err != nil {
			return frenar("wi", err)
		}
		if !opt.Ensayo {
			w.Comentado = head
		}
	}
	// Un borrador que no abrió el carril urgente lo puso una persona: se deja como está.
	if borrador && w.Urgente != nil {
		pb, ok := prov.(ProveedorBorrador)
		ej, ok2 := opt.Salida.(EjecutorCLI)
		if !ok || !ok2 {
			return frenar("pr", &Error{Codigo: "sin_borrador", Mensaje: "there is no way to take the PR out of draft: " + url})
		}
		for _, argv := range pb.SacarBorrador(w, url, descripcion) {
			if _, err := ej.Correr(ctx, argv); err != nil {
				return frenar("pr", err)
			}
		}
		w.evento(ahora, "urgente", "completo", "the PR left draft")
	}
	w.PR = url
	if opt.Ensayo {
		cerrarEnsayoVerde(&w, &inf, ahora)
		return inf, nil
	}
	marcarListo(&w, ahora)
	if err := st.Save(w); err != nil {
		return inf, err
	}
	inf.Publico = true
	inf.PR = url
	inf.Fase = Listo
	inf.Codigo = ""
	return inf, nil
}

// cerrarEnsayoVerde anota el ensayo. Si el WI estaba frenado por un intento
// anterior, vuelve a trabajando y el contador de fallos queda en cero. No lo
// deja listo: el ensayo no publica.
func cerrarEnsayoVerde(w *WI, inf *Informe, ahora time.Time) {
	w.evento(ahora, "ensayo", "verde", "")
	if w.Fase == Frenado {
		w.FallosSeguidos = 0
		w.UltimoGate = ""
		w.ponerFase(Trabajando, ahora, "")
	}
	inf.Codigo = "ensayo_verde"
	inf.Fase = w.Fase
}

func sinEvidencia(gates []GateInforme, nombre string) bool {
	for _, g := range gates {
		if g.Nombre == nombre && g.SinEvidencia {
			return true
		}
	}
	return false
}

func chequearE2E(w WI, inicio time.Time) (string, string) {
	if w.E2E == "" {
		return "", "e2e_sin_declarar"
	}
	full, err := rutaDentro(w.Worktree, w.E2E)
	if err != nil {
		return "", "e2e_fuera"
	}
	// Un enlace no es evidencia: el reporte es un archivo común adentro del worktree.
	st, err := statArtefacto(full)
	if err != nil || !st.Mode().IsRegular() {
		return full, "e2e_ausente"
	}
	limite := inicio.Add(-time.Second)
	if st.ModTime().Before(limite) {
		return full, "e2e_viejo"
	}
	if esReporteConocido(full) && !journeyPasoOk(full) {
		return full, "e2e_rojo"
	}
	return full, ""
}

func rutaDentro(raiz, rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) {
		return "", &Error{Codigo: "e2e_fuera"}
	}
	clean := filepath.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", &Error{Codigo: "e2e_fuera"}
	}
	full := filepath.Join(raiz, clean)
	back, err := filepath.Rel(raiz, full)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(os.PathSeparator)) {
		return "", &Error{Codigo: "e2e_fuera"}
	}
	return full, nil
}

// resumenGates es la línea que el reloj agrega al PR: lo que corrió él, no lo que dice el agente.
func resumenGates(gates []GateInforme) string {
	var b strings.Builder
	b.WriteString("Gates run by the clock, outside the agent session: ")
	for i, g := range gates {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s %d (%d s)", g.Nombre, g.Exit, g.MS/1000)
	}
	b.WriteString(". Nothing was merged.")
	return b.String()
}

func o(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// argsDestino agrega la organización y el proyecto si el harness los trae.
// Sin ellos az usa los defaults de quien lo corre, que en el host pueden no existir.
func argsDestino(t Tracker, conProyecto bool) []string {
	var out []string
	if t.OrgURL != "" {
		out = append(out, "--org", t.OrgURL)
	}
	if conProyecto && t.Project != "" {
		out = append(out, "--project", t.Project)
	}
	return out
}

// tituloPR usa el título del work item, con el prefijo del harness una sola vez.
func tituloPR(w WI) string {
	if w.Titulo == "" {
		if w.NumeroTicket() == "" {
			return w.PRTitlePrefix + w.ID
		}
		return w.PRTitlePrefix + "WI " + w.ID
	}
	if strings.HasPrefix(w.Titulo, strings.TrimSpace(w.PRTitlePrefix)) {
		return w.Titulo
	}
	return w.PRTitlePrefix + w.Titulo
}

// Alta copia el config al estado. No crea el contenedor.
func Alta(st Store, id, worktree, configPath, baselinePath string, p Perfil, ahora time.Time, titulo ...string) (Spec, error) {
	opc := OpcAlta{}
	if len(titulo) > 0 {
		opc.Titulo = titulo[0]
	}
	return AltaCon(st, id, worktree, configPath, baselinePath, p, ahora, opc)
}

// OpcAlta es lo que el operador le pasa al alta por la línea de comandos.
type OpcAlta struct {
	Titulo string
	// Remoto pisa la URL que sale del harness. Se valida igual.
	Remoto string
	// CommitBase pisa el commit del alta: contra él se mide qué cambió la rama.
	CommitBase string
	// Clon: el .git del clon del que cuelga un `git worktree` (solo cajas de modelo viejo).
	Clon string
}

func AltaCon(st Store, id, worktree, configPath, baselinePath string, p Perfil, ahora time.Time, opc OpcAlta) (Spec, error) {
	titulo := []string{opc.Titulo}
	spec, err := PlanCaja(id, worktree, p)
	if err != nil {
		return Spec{}, err
	}
	var previo *WI
	if prev, err := st.Load(id); err == nil && Terminado(prev.Fase) {
		return Spec{}, &Error{Codigo: "ya_listo", Mensaje: "the WI already published"}
	} else if err != nil {
		if er, ok := err.(*Error); !ok || er.Codigo != "wi_no_admitido" {
			return Spec{}, err
		}
	} else {
		previo = &prev
	}
	// Una caja nueva trabaja sobre un clon propio. Un `git worktree` obliga a montarle el
	// .git común del clon con escritura: eso solo sigue valiendo para las cajas que ya
	// estaban dadas de alta así, hasta que se migren.
	if Enlazado(worktree) && (previo == nil || previo.Modelo != ModeloViejo || filepath.Clean(previo.Worktree) != filepath.Clean(worktree)) {
		return Spec{}, &Error{Codigo: "worktree_enlazado", Mensaje: worktree + " is a `git worktree`: the box would need the clone's .git mounted writable. Use its own clone (`git clone URL " + worktree + "`)" +
			map[bool]string{true: "", false: "; if the box already existed with the old model, `boxd migrate --wi " + id + "`"}[previo == nil]}
	}
	pin, err := LeerConfig(configPath)
	if err != nil {
		return Spec{}, err
	}
	base, err := LeerBaseline(baselinePath)
	if err != nil {
		return Spec{}, err
	}
	w := pin
	w.ID = id
	if len(titulo) > 0 {
		w.Titulo = titulo[0]
	}
	w.Worktree = worktree
	w.Baseline = base
	w.Modelo = ModeloClon
	ctx := context.Background()
	hayGit := false
	if _, e := os.Lstat(filepath.Join(worktree, ".git")); e == nil {
		hayGit = true
	}
	if previo != nil && filepath.Clean(previo.Worktree) == filepath.Clean(worktree) {
		// Repetir el alta no vuelve a leer del repo lo que el agente ya pudo tocar, ni
		// cambia de modelo: para eso está `boxd migrar`.
		w.Modelo, w.Rama, w.BaseSHA, w.Clon = previo.Modelo, previo.Rama, previo.BaseSHA, previo.Clon
	}
	if previo != nil {
		// Una migración rota no se borra repitiendo el alta: solo `migrar --resuelta`.
		w.MigracionRota = previo.MigracionRota
	}
	if w.BaseSHA == "" && previo == nil {
		// Solo en la primera alta. Una caja que ya existía y no tiene commit del alta (un
		// estado viejo) no adopta el HEAD de ahora, que lo mueve el agente: la regla
		// testsConCodigo quedaría midiendo contra el propio trabajo. Hace falta --commit-base.
		// En el alta el clon lo preparó la persona: HEAD se lee del archivo, confinado.
		if g, _, e := st.leerGit(WI{Worktree: worktree, Clon: w.Clon, Tracker: w.Tracker}); e == nil {
			w.BaseSHA = g.SHA
		}
	}
	// La URL del remoto sale del harness o del operador, y se valida. Nunca del clon.
	if opc.Remoto != "" || w.Tracker.Remote != "" {
		u := o(opc.Remoto, w.Tracker.Remote)
		if err := ValidarRemoto(u, w.Tracker); err != nil {
			return Spec{}, err
		}
		w.Remoto = u
		if opc.Remoto != "" {
			w.RemotoOrigen = RemotoDelOperador
		}
	} else {
		w.Remoto = RemotoDeWI(w)
	}
	if opc.Clon != "" {
		w.Clon = opc.Clon
	}
	if opc.CommitBase != "" {
		if !esSHA(opc.CommitBase) {
			return Spec{}, &Error{Codigo: "uso", Mensaje: "--base-commit has to be a full commit (40 hex)"}
		}
		w.BaseSHA = opc.CommitBase
	}
	if w.Rama == "" && hayGit && previo == nil {
		// La rama en la que la persona dejó el clon, si sirve de rama de salida. Solo en la
		// primera alta: después el HEAD ya lo pudo mover el agente.
		if g, _, e := st.leerGit(WI{Worktree: worktree, Clon: w.Clon, Tracker: w.Tracker}); e == nil && g.Rama != "" {
			if _, e := RamaDestino(WI{ID: id, Rama: g.Rama, PRTarget: w.PRTarget}); e == nil {
				w.Rama = g.Rama
			}
		}
	}
	if !sinProveedor(w.Tracker) {
		rama, err := RamaDestino(w)
		if err != nil {
			return Spec{}, err
		}
		w.Rama = rama
	}
	// Sin repo git (tests, demos) no hay nada que excluir.
	if hayGit {
		if err := ExcluirCaja(ctx, worktree); err != nil {
			return Spec{}, err
		}
	}
	w.ponerFase(Admitido, ahora, "")
	if err := st.Save(w); err != nil {
		return Spec{}, err
	}
	return spec, nil
}

// Paso corre un gate para ver el avance. No publica y no cuenta como salida.
func Paso(ctx context.Context, st Store, id, gate string, run Runner, g Git, ahora time.Time) (Informe, error) {
	return PasoCon(ctx, st, id, gate, run, g, ahora, nil, nil)
}

// PasoCon es Paso con admisión y techo por gate (rob) sobre la caja (mem).
func PasoCon(ctx context.Context, st Store, id, gate string, run Runner, g Git, ahora time.Time, rob *Robustez, mem Memoria) (Informe, error) {
	// Primero la traba, después leer: el gate (su cmd, su memMb) se elige del estado que
	// nadie más puede estar cambiando, no de una copia leída antes.
	soltar, ocupado, err := st.Trabar(id, false)
	if err != nil {
		return Informe{}, err
	}
	if ocupado {
		w, err := st.Load(id)
		if err != nil {
			return Informe{}, err
		}
		// Otro boxd corre un gate sobre esta caja: acá no se toca nada, tampoco su techo.
		return Informe{WI: id, Fase: w.Fase, Codigo: "en_curso"}, nil
	}
	defer soltar()
	w, err := st.Load(id)
	if err != nil {
		return Informe{}, err
	}
	if w.Fase == Escalado || Terminado(w.Fase) {
		return Informe{WI: id, Fase: w.Fase, Codigo: "paso_cerrado"}, nil
	}
	var elegido *Gate
	for i := range w.Gates {
		if w.Gates[i].Nombre == gate {
			elegido = &w.Gates[i]
			break
		}
	}
	if elegido == nil {
		return Informe{}, &Error{Codigo: "gate_desconocido", Mensaje: gate}
	}
	if cod, det := chequearPlan(w); cod != "" {
		return Informe{WI: id, Fase: w.Fase, Codigo: cod, Detalle: det}, nil
	}
	if run == nil {
		return Informe{}, &Error{Codigo: "runner_ausente"}
	}
	if sinDependencias(w) {
		return Informe{WI: id, Fase: w.Fase, Codigo: "sin_dependencias", Detalle: detalleSinDependencias(w)}, nil
	}
	nombre, cmd := elegido.Nombre, elegido.Cmd
	// La caja vuelve al techo de edición al terminar, con la traba todavía tomada: quien no
	// la tiene no le baja la memoria a un gate ajeno.
	if rob != nil && mem != nil && rob.PisoMB > 0 {
		defer func() { _, _ = mem.Aplicar(id, rob.PisoMB, rob.PisoMB*2/3) }()
	}
	t0 := time.Now()
	tiempos := map[string]int64{}
	v := &vivo{st: st, w: &w, dentro: run, ahora: func() time.Time { return ahora }, tiempos: tiempos, rob: rob, mem: mem, tipo: "paso"}
	exit, cola, e := v.Run(ctx, w.Worktree, nombre, cmd)
	if e != nil {
		exit = -1
	}
	if w.Fase == Admitido {
		w.ponerFase(Trabajando, ahora, "first step")
	}
	w.UltimoPaso = gate
	anotarHistorial(&w, t0, ahora)
	anotarRojoUrgente(ctx, &w, gate, exit, g, ahora)
	w.Actualizado = ahora.Format(time.RFC3339)
	inf := Informe{
		WI: id, Fase: w.Fase,
		Gates: []GateInforme{{Nombre: gate, Exit: exit, Cola: cola, Preexisting: v.excusado(gate, exit)}},
	}
	cerrarCorrida(context.WithoutCancel(ctx), &w, &inf, "paso", ahora, t0, tiempos, g, ahora)
	if err := st.Save(w); err != nil {
		return Informe{}, err
	}
	return inf, nil
}

// Preparar corre los comandos de setup del harness adentro de la caja, con el
// techo de RAM del burst: un npm ci no entra en el perfil de edición.
func Preparar(ctx context.Context, st Store, id string, opt Opciones) (inf Informe, err error) {
	soltar, ocupado, err := st.Trabar(id, false)
	if err != nil {
		return Informe{}, err
	}
	w, err := st.Load(id)
	if err != nil {
		if soltar != nil {
			soltar()
		}
		return Informe{}, err
	}
	inf = Informe{WI: id, Fase: w.Fase}
	if ocupado {
		inf.Codigo = "en_curso"
		return inf, nil
	}
	defer soltar()
	switch {
	case opt.SinPreflight:
		anotarPreflight(&w, nil, opt.ahora())
		if err := st.Save(w); err != nil {
			return inf, err
		}
	case opt.Preflight != nil:
		r := opt.Preflight(ctx, w)
		anotarPreflight(&w, &r, opt.ahora())
		if err := st.Save(w); err != nil {
			return inf, err
		}
		if !r.OK {
			inf.Codigo, inf.Detalle = r.Codigo, r.Mensaje
			return inf, nil
		}
	}
	if opt.Runner == nil {
		inf.Codigo = "runner_ausente"
		return inf, nil
	}
	if opt.Robustez == nil && !CabeBurst(opt.Perfil, opt.Vivas, id) {
		inf.Codigo = "presupuesto"
		return inf, nil
	}
	if opt.Mem != nil && opt.Robustez == nil {
		if _, e := opt.Mem.Aplicar(id, opt.Perfil.BurstMB, opt.Perfil.BurstMB*8/10); e != nil {
			inf.Codigo = "memoria_subir"
			return inf, nil
		}
		inf.Memoria.Subio, inf.Memoria.BurstMB = true, opt.Perfil.BurstMB
	}
	if opt.Mem != nil {
		defer func() {
			if _, e := opt.Mem.Aplicar(id, opt.Perfil.EdicionMaxMB, opt.Perfil.EdicionHighMB); e == nil {
				inf.Memoria.Bajo = true
			}
		}()
	}
	t0 := time.Now()
	tiempos := map[string]int64{}
	v := &vivo{st: st, w: &w, dentro: opt.Runner, ahora: opt.ahora, tiempos: tiempos, rob: opt.Robustez, mem: opt.Mem, tipo: "preparar"}
	for i, cmd := range w.Setup {
		nombre := fmt.Sprintf("setup:%d", i+1)
		exit, cola, e := v.Run(ctx, w.Worktree, nombre, cmd)
		if e != nil {
			exit = -1
		}
		inf.Gates = append(inf.Gates, GateInforme{Nombre: nombre, Exit: exit, Cola: cola})
		if exit != 0 {
			inf.Codigo = "setup_rojo"
			if ctx.Err() != nil {
				inf.Codigo, inf.Detalle = CausaCancelada, "boxd was told to stop during "+nombre
			}
			break
		}
	}
	if inf.Codigo == "" {
		_ = os.Remove(marcaAdelgazado(w))
	}
	cerrarCorrida(context.WithoutCancel(ctx), &w, &inf, "preparar", opt.ahora(), t0, tiempos, opt.Git, opt.ahora())
	return inf, st.Save(w)
}

// canceledAt is the detail of a publish told to stop while writing outside. It is not a failure.
func canceledAt(step string) string {
	return "boxd was told to stop during " + step + ": what already went out stays there, repeat publish to finish"
}

// commitCambio recompara antes de salir: si la caja movió HEAD mientras corrían los gates, lo
// que los pasó no es el commit fijado y no sale nada, tampoco un borrador.
func commitCambio(ctx context.Context, w *WI, inf *Informe, opt Opciones, fijo *commitFijo, ahora time.Time) bool {
	if fijo == nil {
		return false
	}
	actual, e := opt.Entrega.Head(ctx, *w)
	if e == nil && actual == fijo.SHA {
		return false
	}
	if ctx.Err() != nil {
		inf.Codigo, inf.Detalle, inf.Fase = CausaCancelada, "boxd was told to stop: nothing was published", w.Fase
		return true
	}
	inf.Codigo = "sha_cambio"
	inf.Detalle = "the commit pinned at the start is " + corto(fijo.SHA) + " and the worktree is now at " + o(corto(actual), "a state that could not be read") + ": the gates did not run on what was going to be published. Repeat publish (and the verdict, if the rule asks for it)"
	w.evento(ahora, "salida", inf.Codigo, inf.Detalle)
	inf.Fase = w.Fase
	return true
}

// shaDe es el commit que sale: el fijado o, sin repo de boxd, el HEAD del worktree.
func shaDe(ctx context.Context, w WI, opt Opciones, fijo *commitFijo) string {
	if fijo != nil {
		return fijo.SHA
	}
	if h, ok := opt.Git.(interface {
		Head(context.Context, string) string
	}); ok && opt.Entrega == nil {
		return h.Head(ctx, w.Worktree)
	}
	return ""
}
