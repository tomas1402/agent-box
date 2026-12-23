package reloj

import (
	"context"
	_ "embed"
	"os"
	"strings"
	"time"
)

// PlazoClonPropio alcanza para copiar los objetos de un repo de varios GB.
const PlazoClonPropio = 5 * time.Minute

//go:embed clonpropio.sh
var guionClonPropio string

// ClonPropio pasa un `git worktree` a clon propio en el mismo directorio, para que
// `caja alta` acepte los dos. Conserva HEAD, la rama, lo que está en stage y lo que está sin
// commitear. Es solo para la primera alta: una caja que ya existe se pasa con Migracion.
//
// Corre git sobre un directorio que boxd no controla, así que nunca lo hace como root: va
// en el contenedor donde los agentes clonan, o en el host como el dueño del worktree.
type ClonPropio struct {
	Exec       Ejecutor
	Contenedor string
	Usuario    string
}

func (c ClonPropio) argv(worktree string) ([]string, error) {
	if c.Contenedor != "" {
		a := []string{"docker", "exec"}
		if c.Usuario != "" {
			a = append(a, "-u", c.Usuario)
		}
		return append(a, c.Contenedor), nil
	}
	if os.Geteuid() == 0 && dueño(worktree) <= 0 {
		return nil, &Error{Codigo: "worktree_enlazado", Mensaje: worktree + " is a `git worktree` owned by root and boxd does not run git as root on someone else's repo. Use its own clone (`git clone URL " + worktree + "`)"}
	}
	pre, _ := prefijoDueño(worktree)
	return append([]string{}, pre...), nil
}

// Convertir hace el cambio. Si algo falla, el worktree queda como estaba.
func (c ClonPropio) Convertir(ctx context.Context, w WI) error {
	argv, err := c.argv(w.Worktree)
	if err != nil {
		return err
	}
	exe := c.Exec
	if exe == nil {
		exe = EjecutorReal
	}
	destino := ""
	if ramaValida(w.PRTarget) {
		destino = w.PRTarget
	}
	ctx, cancel := context.WithTimeout(ctx, PlazoClonPropio)
	defer cancel()
	out, err := exe(ctx, nil, append(argv, "sh", "-c", guionClonPropio, "clon-propio", w.Worktree, destino, RemotoDeWI(w)))
	if err != nil {
		return &Error{Codigo: "worktree_enlazado", Mensaje: w.Worktree + " is a `git worktree` and could not be turned into its own clone: " + Saneado(o(strings.TrimSpace(out), err.Error())) + ". Use its own clone (`git clone URL " + w.Worktree + "`)"}
	}
	if Enlazado(w.Worktree) {
		return &Error{Codigo: "worktree_enlazado", Mensaje: w.Worktree + " is still a `git worktree` after converting it: the container does not see the same directory as boxd"}
	}
	return nil
}
