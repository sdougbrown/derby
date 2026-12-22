//go:build derby_e2e && linux

package main

import (
	"os/exec"
	"syscall"
)

func configureExternalPooProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
