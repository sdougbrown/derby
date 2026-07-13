package fakeavenor

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/platform"
)

func TestNewProcessDefaultsToTemporaryRoots(t *testing.T) {
	t.Parallel()

	proc, err := NewProcess(Options{})
	if err != nil {
		t.Fatalf("NewProcess returned error: %v", err)
	}
	t.Cleanup(func() { _ = proc.Cleanup() })

	if !strings.HasPrefix(proc.StateRoot, os.TempDir()) {
		t.Fatalf("state root %q is not under os.TempDir() %q", proc.StateRoot, os.TempDir())
	}
	if !strings.HasPrefix(proc.ProjectRoot, os.TempDir()) {
		t.Fatalf("project root %q is not under os.TempDir() %q", proc.ProjectRoot, os.TempDir())
	}

	assertNotInProductionRoots(t, proc.StateRoot)
	assertNotInProductionRoots(t, proc.ProjectRoot)

	if _, err := os.Stat(proc.ManifestPath); err != nil {
		t.Fatalf("expected manifest at %q: %v", proc.ManifestPath, err)
	}

	if err := proc.EmitEvent(`{"type":"session.start"}`); err != nil {
		t.Fatalf("EmitEvent returned error: %v", err)
	}
	data, err := os.ReadFile(proc.EventsPath)
	if err != nil {
		t.Fatalf("expected events file at %q: %v", proc.EventsPath, err)
	}
	if string(data) != "{\"type\":\"session.start\"}\n" {
		t.Fatalf("unexpected events payload: %q", data)
	}
}

func assertNotInProductionRoots(t *testing.T, candidate string) {
	t.Helper()

	currentUser, err := user.Current()
	if err != nil {
		t.Fatalf("user.Current failed: %v", err)
	}

	defaults, err := platform.ResolveRoots(currentUser.HomeDir, nil)
	if err != nil {
		t.Fatalf("ResolveRoots failed: %v", err)
	}

	roots := []string{defaults.Workspace, defaults.Config, defaults.State, defaults.Backups, defaults.Cache, defaults.Log}
	for _, root := range roots {
		relative, err := filepath.Rel(root, candidate)
		if err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			t.Fatalf("candidate path %q unexpectedly fell under production root %q", candidate, root)
		}
		if candidate == root {
			t.Fatalf("candidate path %q unexpectedly matched production root %q", candidate, root)
		}
	}
}
