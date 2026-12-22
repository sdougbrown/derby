//go:build derby_e2e && darwin

package main

import (
	"os/exec"
	"syscall"
)

func configureExternalPooProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
