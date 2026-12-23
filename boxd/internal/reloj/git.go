package reloj

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// Todo git que boxd corre en el host pasa por este archivo, y ninguno corre sobre el clon del
// agente: su config (filtros, diff externo, fsmonitor, hooks, ssh, gpg) puede ejecutar lo que
// quiera y no hay lista de opciones que la apague entera. Del clon del agente boxd solo lee
// archivos (HEAD, refs, config como dato) y objetos, desde un repo propio (gitobs.go). Hay
// dos modos:
//
//   - neutro (gitNeutro): para el repo de boxd, cuyos objetos vienen de la caja, con cinturón
//     y tirantes: sin hooks, sin fsmonitor, sin helper de credenciales, sin el gitconfig del
//     sistema ni el del usuario.
//   - con credencial (gitConCredencial): solo para hablar con el remoto (push, ls-remote) por
//     URL y desde un directorio que el agente no escribe. Usa el gitconfig de quien lo corre,
//     que es donde está su credencial; hooks y fsmonitor siguen apagados.
//
// El entorno viaja en el argv (`env ...`) porque estos comandos también salen por sudo, que
// borra las variables.

var gitEnvNeutro = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0"}

var gitFlagsNeutros = []string{
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.fsmonitor=",
	"-c", "credential.helper=",
	"-c", "core.pager=cat",
	"-c", "core.sshCommand=false",
	"-c", "protocol.ext.allow=never",
}

// gitNeutro arma el argv de un git que no obedece la config del repo en nada que ejecute.
// dir es el repo (se pasa con -C y como safe.directory: boxd puede correr como root sobre
// el clon de otro usuario); vacío si los args ya traen --git-dir o -C.
func gitNeutro(dir string, args ...string) []string {
	argv := append([]string{"env"}, gitEnvNeutro...)
	argv = append(argv, "git")
	argv = append(argv, gitFlagsNeutros...)
	if dir != "" {
		argv = append(argv, "-c", "safe.directory="+dir, "-C", dir)
	} else {
		// Desde /: el directorio desde el que se invocó boxd puede ser un repo del agente.
		argv = append(argv, "-c", "safe.directory=*", "-C", "/")
	}
	return append(argv, args...)
}

// gitConCredencial arma un git que habla con el remoto con la credencial de quien lo corre.
// dir tiene que ser un directorio que el agente no escribe (el repo de boxd, o / para un
// ls-remote por URL): es el único git del host que lee el gitconfig del usuario.
func gitConCredencial(dir string, args ...string) []string {
	argv := []string{"env", "GIT_TERMINAL_PROMPT=0", "git",
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=", "-c", "protocol.ext.allow=never",
		"-c", "safe.directory=" + dir, "-C", dir}
	return append(argv, args...)
}

func comandoArgv(ctx context.Context, argv []string) *exec.Cmd {
	// `env` adelante sirve para sudo; acá las variables se pasan directo.
	env := os.Environ()
	i := 0
	if len(argv) > 0 && argv[0] == "env" {
		for i = 1; i < len(argv) && strings.Contains(argv[i], "="); i++ {
			env = append(env, argv[i])
		}
	}
	c := exec.CommandContext(ctx, argv[i], argv[i+1:]...)
	c.Env = env
	return c
}

var (
	reSHA  = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	reRama = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
)

func esSHA(s string) bool { return reSHA.MatchString(s) }

// ramaValida: un nombre de rama que se puede pasar a git y a la CLI del tracker sin sorpresas.
func ramaValida(r string) bool {
	return reRama.MatchString(r) && !strings.Contains(r, "..") && !strings.Contains(r, "//") &&
		!strings.HasSuffix(r, "/") && !strings.HasSuffix(r, ".lock") && !strings.HasSuffix(r, ".")
}

// RamaDestino es la rama a la que publica el WI. La decide boxd: la registrada en el alta o
// branchPrefix+ID. Nunca sale del HEAD del worktree, que lo mueve el agente. Se niega si es
// una rama protegida, la rama destino del PR o un nombre que no es de rama.
func RamaDestino(w WI) (string, error) {
	rama := strings.TrimPrefix(o(w.Rama, w.BranchPrefix+w.ID), "refs/heads/")
	if !ramaValida(rama) {
		return "", &Error{Codigo: "rama_invalida", Mensaje: "output branch " + strconvQuote(rama) + " is not a valid branch name"}
	}
	if ramasProtegidas[rama] || ramasProtegidas[strings.ToLower(rama)] || rama == w.PRTarget {
		return "", &Error{Codigo: "rama_protegida", Mensaje: "boxd does not publish to " + rama + ": it is a protected branch or the PR target. The output branch is branchPrefix+ID (" + w.BranchPrefix + w.ID + ") or the one registered when the box was created"}
	}
	return rama, nil
}

func strconvQuote(s string) string { return "\"" + strings.ReplaceAll(s, "\"", "'") + "\"" }

// argvLsRemote arma el ls-remote por URL, desde /: con la credencial de quien lo corre y sin
// entrar a ningún repo.
func argvLsRemote(url string, args ...string) []string {
	argv := gitConCredencial("/", "ls-remote")
	for _, a := range args {
		if strings.HasPrefix(a, "--") {
			argv = append(argv, a)
		}
	}
	argv = append(argv, "--", url)
	for _, a := range args {
		if !strings.HasPrefix(a, "--") {
			argv = append(argv, a)
		}
	}
	return argv
}

// urlRemoto es la URL a la que habla boxd para este WI (RemotoDeWI). Los parámetros quedan
// por los llamadores: ya no se le pregunta nada al clon.
func urlRemoto(_ context.Context, _ Ejecutor, w WI) string { return RemotoDeWI(w) }
