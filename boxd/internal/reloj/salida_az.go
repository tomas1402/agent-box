package reloj

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SalidaAz ejecuta de verdad el comando del proveedor (az, gh), con las credenciales del supervisor. Ese
// archivo vive en el host (600, root) y nunca se monta en la caja.
type SalidaAz struct {
	EnvFile string
	// PushComo es el usuario que corre `git push`: vacío = el dueño del worktree; "actual" =
	// el que corre boxd. Es el que tiene que tener la credencial de git del remoto.
	PushComo string
	// Exec se reemplaza en los tests. Devuelve stdout.
	Exec func(ctx context.Context, env []string, argv []string) (string, error)
}

// LeerEnvFile lee líneas CLAVE=valor. Ignora vacías y comentarios.
func LeerEnvFile(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, &Error{Codigo: "credencial_ausente", Mensaje: "no se pudo leer el env del supervisor"}
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") || !strings.Contains(l, "=") {
			continue
		}
		out = append(out, strings.TrimPrefix(l, "export "))
	}
	return out, sc.Err()
}

func (s SalidaAz) correr(ctx context.Context, argv []string) (string, error) {
	env, err := LeerEnvFile(s.EnvFile)
	if err != nil {
		return "", err
	}
	if s.Exec != nil {
		return s.Exec(ctx, env, argv)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Env = append(os.Environ(), env...)
	var errb strings.Builder
	c.Stderr = &errb
	out, err := c.Output()
	if err != nil {
		return "", &Error{Codigo: "cli", Mensaje: nombreCmd(argv) + " falló: " + Saneado(errb.String())}
	}
	return string(out), nil
}

func nombreCmd(argv []string) string {
	n := 4
	if len(argv) < n {
		n = len(argv)
	}
	return strings.Join(argv[:n], " ")
}

var (
	reCredURL = regexp.MustCompile(`(?i)(https?://)[^/\s@]+@`)
	reSecreto = regexp.MustCompile(`(?i)(token|pat|password|authorization|bearer|secret)(["']?\s*[:=]\s*["']?|\s+)\S+`)
	reLargo   = regexp.MustCompile(`[A-Za-z0-9+/_\-]{40,}={0,2}`)
	reJWT     = regexp.MustCompile(`eyJ[A-Za-z0-9_\-]+(\.[A-Za-z0-9_\-]+){1,2}`)
)

// Saneado deja del stderr de una CLI las ultimas lineas utiles, sin credenciales:
// lo que una persona necesita para saber por que fallo, nada que sirva para entrar.
func Saneado(stderr string) string {
	var lineas []string
	for _, l := range strings.Split(stderr, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			lineas = append(lineas, t)
		}
	}
	if len(lineas) > 3 {
		lineas = lineas[len(lineas)-3:]
	}
	s := strings.Join(lineas, " | ")
	s = reCredURL.ReplaceAllString(s, "${1}***@")
	s = reJWT.ReplaceAllString(s, "***")
	s = reSecreto.ReplaceAllString(s, "${1}=***")
	s = reLargo.ReplaceAllString(s, "***")
	if len(s) > 400 {
		s = s[:400] + "…"
	}
	if s == "" {
		return "sin detalle en stderr"
	}
	return s
}

// BuscarPR corre el listado de PR de la rama con las credenciales del supervisor.
func (s SalidaAz) BuscarPR(ctx context.Context, argv []string) (string, error) {
	return s.correr(ctx, argv)
}

// Empujar sube el commit certificado a la rama remota, sin force. Sale del repo de boxd y va
// a la URL registrada en el alta: no corre nada en el worktree del agente ni lee su config.
// Corre con la identidad de prefijoPush (quien invocó sudo boxd), que es quien tiene la
// credencial de git del remoto; el repo de boxd solo se lee.
func (s SalidaAz) Empujar(ctx context.Context, p Empuje) error {
	switch {
	case !esSHA(p.SHA) || p.Repo == "":
		return &Error{Codigo: "sin_commit", Mensaje: "no hay un commit importado al repo de boxd: publicar no empuja lo que no fijó"}
	case ValidarRemoto(p.URL, p.Tracker) != nil:
		return ValidarRemoto(p.URL, p.Tracker)
	case !ramaValida(p.Rama) || ramasProtegidas[p.Rama]:
		return &Error{Codigo: "rama_protegida", Mensaje: "boxd no empuja a " + p.Rama}
	}
	argv := gitConCredencial(p.Repo, "push", "--porcelain", "--", p.URL, p.SHA+":refs/heads/"+p.Rama)
	if s.Exec != nil {
		_, err := s.Exec(ctx, nil, argv)
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	prefijo, _ := prefijoPush(p.Worktree, s.PushComo)
	argv = conPrefijo(prefijo, argv)
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var errb strings.Builder
	c.Stderr = &errb
	if out, err := c.Output(); err != nil {
		msj := Saneado(errb.String() + "\n" + string(out))
		if strings.Contains(msj, "could not read Username") || strings.Contains(msj, "Authentication failed") {
			msj = "el usuario del push no tiene credencial de git para este remoto (ver --push-como): " + msj
		}
		return &Error{Codigo: "cli", Mensaje: "git push falló (solo fast-forward): " + msj}
	}
	return nil
}

func (s SalidaAz) Comentar(ctx context.Context, argv []string) error {
	_, err := s.correr(ctx, argv)
	return err
}

// AbrirPR devuelve el stdout del comando. Cada proveedor sabe sacar de ahí la URL.
func (s SalidaAz) AbrirPR(ctx context.Context, argv []string) (string, error) {
	return s.correr(ctx, argv)
}

func itoa(n int) string { return strconv.Itoa(n) }

func mensajeDe(err error) string {
	if e, ok := err.(*Error); ok {
		return e.Mensaje
	}
	return err.Error()
}

// Correr ejecuta un comando de la CLI con las credenciales del supervisor y
// devuelve su stdout. Lo usa el adjunto, que necesita la url que devuelve la subida.
func (s SalidaAz) Correr(ctx context.Context, argv []string) (string, error) {
	return s.correr(ctx, argv)
}
