package avenor

import (
	"path/filepath"
	"testing"
)

func TestSupervisorSocketMatchesAvenor(t *testing.T) {
	// Vector produced by avenor supervisor.ConversationSocket("poo",
	// "ses_test_vector_123") at internal/supervisor/lifecycle.go:85-94.
	got := SupervisorSocket("/sockets", "poo", "ses_test_vector_123")
	want := filepath.Join("/sockets", "avenor-conv-3c1adabb987566644b3d.sock")
	if got != want {
		t.Fatalf("SupervisorSocket = %q, want %q", got, want)
	}

	t.Setenv("HOME", "/home/tester")
	if got, want := DefaultSocketsDir(), "/home/tester/.avenor/sockets"; got != want {
		t.Fatalf("DefaultSocketsDir = %q, want %q", got, want)
	}
}
