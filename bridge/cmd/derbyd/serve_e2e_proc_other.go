//go:build derby_e2e && !linux && !darwin

package main

import "os/exec"

func configureExternalPooProcess(*exec.Cmd) {}
