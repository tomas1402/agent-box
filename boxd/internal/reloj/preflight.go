package reloj

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// PreflightTimeout es el plazo de cada chequeo. Corren en paralelo: el peor caso es este.
const PreflightTimeout = 15 * time.Second

// FinPreflight cierra el mensaje de una credencial rota o una red caída. Lo lee un agente:
// tiene que parar y avisar, no buscar otro camino.
const FinPreflight = "PARA. No sigas: avisale a quien opera el nodo que renueve la credencial."

const finPreflightOtro = "PARA. No sigas: avisale a quien opera el nodo, con este mensaje."

// Códigos estables del preflight.
const (
	CredencialVencida = "credencial_vencida"
	CredencialAusente = "credencial_ausente"
	RedCaida          = "red_caida"
	PreflightError    = "preflight_error"
)

// EsCodigoPreflight dice si el código lo dejó el preflight.
func EsCodigoPreflight(c string) bool {
	switch c {
	case CredencialVencida, CredencialAusente, RedCaida, PreflightError:
		return true
	}
	return false
}

// Ejecutor corre un comando con env extra y devuelve stdout+stderr juntos. Se reemplaza en los tests.
type Ejecutor func(ctx context.Context, env []string, argv []string) (string, error)

// EjecutorReal corre el comando en su propio grupo de procesos: al vencer el plazo se mata
// el árbol entero (sudo, git, git-remote-https), no solo el primero.
func EjecutorReal(ctx context.Context, env []string, argv []string) (string, error) {
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Env = append(append(os.Environ(), env...), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
	out, err := c.CombinedOutput()
	return string(out), err
}

type ChequeoPreflight struct {
	Nombre  string `json:"nombre"` // clon, push o tracker
	Como    string `json:"como"`   // qué comando y con qué identidad, sin secretos
	OK      bool   `json:"ok"`
	Codigo  string `json:"codigo,omitempty"`
	Detalle string `json:"detalle,omitempty"`
	MS      int64  `json:"ms"`
	// Aviso: falló pero no frena (hoy: push que no es de credencial, p. ej. el usuario que
	// corre sudo no puede entrar al worktree; publicar puede correr desde otra máquina).
	Aviso bool `json:"aviso,omitempty"`
}

type ResultadoPreflight struct {
	OK       bool               `json:"ok"`
	Codigo   string             `json:"codigo,omitempty"`
	Mensaje  string             `json:"mensaje,omitempty"`
	TS       string             `json:"ts"`
	WI       string             `json:"wi,omitempty"`
	Chequeos []ChequeoPreflight `json:"chequeos"`
	// NoGuardar: el resultado depende de quién lo corrió (sin sudo no se lee el env del
	// supervisor) y no tiene que pisar el último bueno.
	NoGuardar bool `json:"-"`
}

// Error lo devuelve como error del reloj, con el mensaje para el agente.
func (r ResultadoPreflight) Error() *Error {
	if r.OK {
		return nil
	}
	return &Error{Codigo: r.Codigo, Mensaje: r.Mensaje}
}

// Preflight chequea, antes de crear o preparar una caja, que las credenciales que va a
// usar publicar sirven hoy. Solo lecturas: ls-remote y el listado de PR de la rama.
type Preflight struct {
	Exec     Ejecutor
	EnvFile  string // env del supervisor, el mismo de publicar
	PushComo string // el mismo --push-como de publicar
	Timeout  time.Duration
	Ahora    func() time.Time
	// ContenedorClon: el contenedor donde los agentes clonan y hacen fetch
	// (el que tiene el PAT). Vacío: el clon se chequea en el host
	// como el dueño del worktree. UsuarioClon es el usuario adentro de ese contenedor.
	ContenedorClon string
	UsuarioClon    string
}

type chequeo struct {
	nombre, como string
	env          []string
	argv         []string
	errPrevio    *Error // no se corre: ya se sabe que falla
}

func (p Preflight) Correr(ctx context.Context, w WI) ResultadoPreflight {
	ahora := time.Now
	if p.Ahora != nil {
		ahora = p.Ahora
	}
	res := ResultadoPreflight{OK: true, TS: ahora().Format(time.RFC3339), WI: w.ID, Chequeos: []ChequeoPreflight{}}
	if sinProveedor(w.Tracker) {
		// publicar no empuja ni escribe afuera: no hay credencial que chequear.
		return res
	}
	prov, ok := ProveedorDe(w.Tracker)
	if !ok {
		return p.cerrar(res, []ChequeoPreflight{{Nombre: "tracker", Codigo: PreflightError, Detalle: "proveedor desconocido: " + w.Tracker.Provider}})
	}

	// El chequeo va por URL y desde /: el git que lleva la credencial no entra al repo que
	// escribe el agente. La URL es la registrada en el alta; en un estado anterior se lee de
	// origin con el git neutro. Sin URL no hay nada que chequear y no se inventa un camino.
	exe := p.Exec
	if exe == nil {
		exe = EjecutorReal
	}
	url := RemotoDeWI(w)
	if url == "" {
		e := ValidarRemoto(RemotoDelTracker(w.Tracker), w.Tracker)
		return p.cerrar(res, []ChequeoPreflight{{Nombre: "remoto", Codigo: PreflightError, Detalle: mensajeDe(e)}})
	}
	w.Remoto = url
	ls := argvLsRemote(url, "--exit-code", "HEAD")
	pc, clonQuien := prefijoDueño(w.Worktree)
	pp, pushQuien := prefijoPush(w.Worktree, p.PushComo)
	clonArgv, pushArgv := conPrefijo(pc, ls), conPrefijo(pp, ls)
	cs := []chequeo{{nombre: "clon", como: "git ls-remote origin HEAD como " + clonQuien, argv: clonArgv}}
	if p.ContenedorClon != "" {
		cs[0] = p.clonEnContenedor(ctx, w)
	}
	if strings.Join(pushArgv, "\x00") != strings.Join(cs[0].argv, "\x00") {
		cs = append(cs, chequeo{nombre: "push", como: "git ls-remote origin HEAD como " + pushQuien, argv: pushArgv})
	}
	rama, err := RamaDestino(w)
	if err != nil {
		return p.cerrar(res, []ChequeoPreflight{{Nombre: "rama", Codigo: PreflightError, Detalle: mensajeDe(err)}})
	}
	trk := chequeo{nombre: "tracker", argv: prov.PRsDeRama(w, rama)}
	trk.como = nombreCmd(trk.argv) + " con el env del supervisor"
	if env, err := LeerEnvFile(p.EnvFile); err != nil {
		e := &Error{Codigo: CredencialAusente, Mensaje: "no se pudo leer " + p.EnvFile}
		if errors.Is(errSys(p.EnvFile), fs.ErrPermission) {
			e.Mensaje += " (permiso denegado: boxd tiene que correr con sudo para leerlo)"
			res.NoGuardar = true
		}
		trk.errPrevio = e
	} else {
		trk.env = env
	}
	cs = append(cs, trk)

	out := make([]ChequeoPreflight, len(cs))
	var wg sync.WaitGroup
	for i := range cs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out[i] = p.uno(ctx, cs[i])
		}(i)
	}
	wg.Wait()
	return p.cerrar(res, out)
}

// clonEnContenedor lee la URL de origin en el host y hace el ls-remote adentro del
// contenedor de los agentes: no depende de que el worktree esté montado en el mismo path.
func (p Preflight) clonEnContenedor(ctx context.Context, w WI) chequeo {
	worktree := w.Worktree
	c := chequeo{nombre: "clon", como: "git ls-remote origin HEAD en el contenedor " + p.ContenedorClon}
	ctx, cancel := context.WithTimeout(ctx, PreflightTimeout)
	defer cancel()
	exe := p.Exec
	if exe == nil {
		exe = EjecutorReal
	}
	url := urlRemoto(ctx, exe, w)
	if url == "" {
		c.errPrevio = &Error{Codigo: PreflightError, Mensaje: "no se pudo leer la URL de origin del worktree " + worktree}
		return c
	}
	c.argv = []string{"docker", "exec"}
	if p.UsuarioClon != "" {
		c.argv = append(c.argv, "-u", p.UsuarioClon)
		c.como += " como " + p.UsuarioClon
	}
	c.argv = append(c.argv, p.ContenedorClon, "env", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "git", "ls-remote", "--exit-code", "--", url, "HEAD")
	return c
}

func errSys(path string) error {
	f, err := os.Open(path)
	if err == nil {
		f.Close()
	}
	return err
}

func (p Preflight) uno(ctx context.Context, c chequeo) ChequeoPreflight {
	ch := ChequeoPreflight{Nombre: c.nombre, Como: c.como}
	if c.errPrevio != nil {
		ch.Codigo, ch.Detalle = c.errPrevio.Codigo, c.errPrevio.Mensaje
		return ch
	}
	plazo := p.Timeout
	if plazo <= 0 {
		plazo = PreflightTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, plazo)
	defer cancel()
	exe := p.Exec
	if exe == nil {
		exe = EjecutorReal
	}
	t0 := time.Now()
	salida, err := exe(ctx, c.env, c.argv)
	ch.MS = time.Since(t0).Milliseconds()
	if err == nil {
		ch.OK = true
		return ch
	}
	if ctx.Err() == context.DeadlineExceeded {
		ch.Codigo, ch.Detalle = RedCaida, "no respondió en "+strconv.Itoa(int(plazo/time.Second))+" s"
		return ch
	}
	ch.Codigo = ClasificarFallo(salida)
	ch.Detalle = Saneado(salida)
	if ch.Detalle == "sin detalle en stderr" {
		ch.Detalle = Saneado(err.Error())
	}
	return ch
}

func (p Preflight) cerrar(res ResultadoPreflight, cs []ChequeoPreflight) ResultadoPreflight {
	res.Chequeos = cs
	var partes []string
	for i, c := range cs {
		if c.OK {
			continue
		}
		if c.Nombre == "push" && c.Codigo == PreflightError {
			cs[i].Aviso = true
			continue
		}
		res.OK = false
		if res.Codigo == "" || prioridad(c.Codigo) < prioridad(res.Codigo) {
			res.Codigo = c.Codigo
		}
		partes = append(partes, c.Nombre+" ("+c.Como+"): "+c.Codigo+": "+c.Detalle)
	}
	if res.OK {
		return res
	}
	fin := FinPreflight
	if res.Codigo == PreflightError {
		fin = finPreflightOtro
	}
	res.Mensaje = "el preflight de credenciales falló, " + strings.Join(partes, "; ") + ". " + fin
	return res
}

// prioridad elige el código del resultado cuando fallan varios: la credencial primero.
func prioridad(c string) int {
	switch c {
	case CredencialVencida:
		return 0
	case CredencialAusente:
		return 1
	case RedCaida:
		return 2
	}
	return 3
}

var (
	marcasRed = []string{"could not resolve host", "temporary failure in name resolution", "name or service not known",
		"failed to connect", "connection timed out", "operation timed out", "network is unreachable", "connection refused",
		"failed to establish a new connection", "max retries exceeded", "no route to host", "getaddrinfo", "tls handshake timeout"}
	marcasVencida = []string{"authentication failed", "tf400813", "unauthorized", "expired", "aadsts",
		"bad credentials", "access denied", "not authorized"}
	// 401/403 solos: un path como /wt/14013 no es un código HTTP.
	reHTTPAuth    = regexp.MustCompile(`(^|[^0-9/])40[13]([^0-9]|$)`)
	marcasAusente = []string{"could not read username", "could not read password", "terminal prompts disabled",
		"az login", "az devops login", "gh auth login", "no se pudo leer el env", "no credentials"}
)

// ClasificarFallo traduce la salida de git, az o gh a un código estable. Lo que no se
// reconoce no es culpa de la credencial: preflight_error.
func ClasificarFallo(salida string) string {
	b := strings.ToLower(salida)
	tiene := func(ms []string) bool {
		for _, m := range ms {
			if strings.Contains(b, m) {
				return true
			}
		}
		return false
	}
	switch {
	case tiene(marcasRed):
		return RedCaida
	case tiene(marcasVencida) || reHTTPAuth.MatchString(b):
		return CredencialVencida
	case tiene(marcasAusente):
		return CredencialAusente
	}
	return PreflightError
}

// prefijoDueño es el sudo para correr como el dueño del worktree: quien tiene el clon y
// hace fetch. Vacío si boxd no es root o el dueño es root.
func prefijoDueño(worktree string) ([]string, string) {
	if os.Geteuid() == 0 {
		if uid := dueño(worktree); uid > 0 {
			return []string{"sudo", "-u", "#" + strconv.Itoa(uid), "-H", "--"}, "uid " + strconv.Itoa(uid) + " (dueño del worktree)"
		}
	}
	return nil, "el usuario que corre boxd"
}

// prefijoPush es la identidad del git push de publicar. Empujar y el preflight usan esta
// misma función para que no puedan separarse.
func prefijoPush(worktree, pushComo string) ([]string, string) {
	como := pushComo
	if como == "" {
		// boxd corre con sudo desde la sesion de una persona (o de su agente): el push sale
		// con su identidad, la misma que abre el PR. Sin sudo, el dueño del worktree.
		if u := os.Getenv("SUDO_USER"); u != "" && u != "root" && os.Geteuid() == 0 {
			como = u
		}
	}
	switch {
	case como == "actual":
		return nil, "el usuario que corre boxd"
	case como != "":
		return []string{"sudo", "-u", como, "-H", "--"}, "el usuario " + como
	}
	return prefijoDueño(worktree)
}

// conPrefijo arma el comando final. Con sudo, sin prompt (-n) y pasando por env las
// variables que sudo borraría.
func conPrefijo(prefijo, argv []string) []string {
	if len(prefijo) == 0 {
		return argv
	}
	out := append([]string{prefijo[0], "-n"}, prefijo[1:]...)
	return append(append(out, "env", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0"), argv...)
}

// El último resultado vive al lado del estado, con un nombre que Lista no lee como WI.
const archivoPreflight = "preflight.ultimo"

func GuardarPreflight(dir string, r ResultadoPreflight) error {
	if r.NoGuardar {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(dir, archivoPreflight)
	if err := os.WriteFile(p+".tmp", append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// UltimoPreflight devuelve el último resultado guardado, o nil si nunca corrió.
func UltimoPreflight(dir string) *ResultadoPreflight {
	b, err := os.ReadFile(filepath.Join(dir, archivoPreflight))
	if err != nil {
		return nil
	}
	var r ResultadoPreflight
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

// AnotarPreflight deja el resultado (o que se salteó) en los eventos del WI, que es lo que
// muestran el panel y `boxd estado`.
func AnotarPreflight(st Store, id string, r *ResultadoPreflight, ahora time.Time) error {
	w, err := st.Load(id)
	if err != nil {
		return err
	}
	anotarPreflight(&w, r, ahora)
	return st.Save(w)
}

func anotarPreflight(w *WI, r *ResultadoPreflight, ahora time.Time) {
	switch {
	case r == nil:
		w.evento(ahora, "preflight", "omitido", "--sin-preflight: no se chequearon las credenciales")
	case r.OK:
		w.evento(ahora, "preflight", "ok", "")
	default:
		w.evento(ahora, "preflight", r.Codigo, r.Mensaje)
	}
}
