package avenor

import (
	"os"
	"testing"
)

// shortSocketsDir returns a short temporary directory, because a Unix socket
// path is bounded to about a hundred bytes.
func shortSocketsDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dav")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
