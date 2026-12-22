package main

import (
	"os/exec"
)

// harnessReady reports whether the node has both the harness binary and the
// Avenor supervisor the engine drives.
func (d derbyExtension) harnessReady() bool {
	if d.harnessAvailable != nil {
		return d.harnessAvailable()
	}
	if _, err := exec.LookPath("agy"); err != nil {
		return false
	}
	if _, err := exec.LookPath("avenor"); err != nil {
		return false
	}
	return true
}
