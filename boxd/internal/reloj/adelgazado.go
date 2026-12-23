package reloj

import (
	"os"
	"path/filepath"
)

// La limpieza de disco (boxctl gc) borra las dependencias de los worktrees quietos y deja
// esta marca. Correr un gate así da rojo por algo que no es del cambio y cuenta como fallo:
// se frena antes y se dice qué correr. Preparar en verde la saca.
func marcaAdelgazado(w WI) string { return filepath.Join(w.Worktree, ".caja", "adelgazado") }

func sinDependencias(w WI) bool {
	_, err := os.Lstat(marcaAdelgazado(w))
	return err == nil
}

func detalleSinDependencias(w WI) string {
	return "disk cleanup deleted the dependencies of this idle worktree; the code is intact. Run: boxd prepare --wi " + w.ID
}
