//go:build linux

package reloj

import (
	"syscall"
	"unsafe"
)

const atRemoveDir = 0x200

func openat(dirfd int, nombre string, flags int, modo uint32) (int, error) {
	return syscall.Openat(dirfd, nombre, flags|syscall.O_CLOEXEC, modo)
}

func mkdirat(dirfd int, nombre string, modo uint32) error {
	return syscall.Mkdirat(dirfd, nombre, modo)
}

func renameat(dirfd int, de string, dirfd2 int, a string) error {
	return syscall.Renameat(dirfd, de, dirfd2, a)
}

func unlinkat(dirfd int, nombre string, flags int) error {
	p, err := syscall.BytePtrFromString(nombre)
	if err != nil {
		return err
	}
	if _, _, e := syscall.Syscall(syscall.SYS_UNLINKAT, uintptr(dirfd), uintptr(unsafe.Pointer(p)), uintptr(flags)); e != 0 {
		return e
	}
	return nil
}
