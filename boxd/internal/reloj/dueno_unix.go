//go:build unix

package reloj

import (
	"os"
	"syscall"
)

// dueño devuelve el uid del dueño del directorio, o -1.
func dueño(dir string) int {
	st, err := os.Stat(dir)
	if err != nil {
		return -1
	}
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return int(s.Uid)
	}
	return -1
}
