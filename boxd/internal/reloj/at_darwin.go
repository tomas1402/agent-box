//go:build darwin

package reloj

import (
	"syscall"
	"unsafe"
)

// El paquete syscall de darwin no trae las variantes *at: se llaman por número.
const (
	atRemoveDir = 0x80
	sysOpenat   = 463
	sysRenameat = 465
	sysUnlinkat = 472
	sysMkdirat  = 475
)

func openat(dirfd int, nombre string, flags int, modo uint32) (int, error) {
	p, err := syscall.BytePtrFromString(nombre)
	if err != nil {
		return -1, err
	}
	r, _, e := syscall.Syscall6(sysOpenat, uintptr(dirfd), uintptr(unsafe.Pointer(p)), uintptr(flags|syscall.O_CLOEXEC), uintptr(modo), 0, 0)
	if e != 0 {
		return -1, e
	}
	return int(r), nil
}

func mkdirat(dirfd int, nombre string, modo uint32) error {
	p, err := syscall.BytePtrFromString(nombre)
	if err != nil {
		return err
	}
	if _, _, e := syscall.Syscall(sysMkdirat, uintptr(dirfd), uintptr(unsafe.Pointer(p)), uintptr(modo)); e != 0 {
		return e
	}
	return nil
}

func renameat(dirfd int, de string, dirfd2 int, a string) error {
	p1, err := syscall.BytePtrFromString(de)
	if err != nil {
		return err
	}
	p2, err := syscall.BytePtrFromString(a)
	if err != nil {
		return err
	}
	if _, _, e := syscall.Syscall6(sysRenameat, uintptr(dirfd), uintptr(unsafe.Pointer(p1)), uintptr(dirfd2), uintptr(unsafe.Pointer(p2)), 0, 0); e != 0 {
		return e
	}
	return nil
}

func unlinkat(dirfd int, nombre string, flags int) error {
	p, err := syscall.BytePtrFromString(nombre)
	if err != nil {
		return err
	}
	if _, _, e := syscall.Syscall(sysUnlinkat, uintptr(dirfd), uintptr(unsafe.Pointer(p)), uintptr(flags)); e != 0 {
		return e
	}
	return nil
}
