package main

import (
	"fmt"
	"os"
	"testing"
)

// TestMain clears XDG_CONFIG_HOME, so a service definition resolves under the
// temporary home each test passes in rather than a real user's config root.
// A test that needs an explicit root sets XDG_CONFIG_HOME with t.Setenv.
func TestMain(m *testing.M) {
	if err := os.Unsetenv("XDG_CONFIG_HOME"); err != nil {
		fmt.Fprintln(os.Stderr, "derbyd tests: unset XDG_CONFIG_HOME:", err)
		os.Exit(1)
	}
	// Tests must not reach the host's systemd user manager and create
	// transient poo units. Tests that exercise the systemd path inject their
	// own runner.
	pooCommands = offlinePooCommandRunner{}
	defaultSocket, err := platformDefaultPooSocket()
	if err != nil {
		fmt.Fprintln(os.Stderr, "derbyd tests: resolve platform default poo socket:", err)
		os.Exit(1)
	}
	testPlatformDefaultPooSocket = defaultSocket
	pooSocketGuard = rejectDefaultPooSocket
	os.Exit(m.Run())
}
