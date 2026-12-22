package avenor

import (
	"testing"
)

// shortSocketsDir returns a temporary directory for Unix sockets.
func shortSocketsDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}
