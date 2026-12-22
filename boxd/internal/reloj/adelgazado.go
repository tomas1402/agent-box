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
	return "la limpieza de disco borró las dependencias de este worktree quieto; el código está intacto. Correr: boxd preparar --wi " + w.ID
}
