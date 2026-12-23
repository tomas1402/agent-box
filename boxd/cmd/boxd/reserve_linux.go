package main

import (
	"os/exec"
	"syscall"
)

// dieWithParent stops CMD if boxd is killed: without boxd its memory is no longer counted.
func dieWithParent(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}
