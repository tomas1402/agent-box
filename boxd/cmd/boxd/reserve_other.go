//go:build !linux

package main

import "os/exec"

// dieWithParent needs Linux. Elsewhere CMD outlives a boxd stopped with kill -9.
func dieWithParent(*exec.Cmd) {}
