package fakenotify

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/platform"
)

func TestNewServiceDefaultsToTemporaryRoot(t *testing.T) {
	t.Parallel()

	service, err := NewService("")
	if err != nil {
		t.Fatalf("NewService returned error: %v", err)
	}
	t.Cleanup(func() { _ = service.Cleanup() })

	if !strings.HasPrefix(service.Root, os.TempDir()) {
		t.Fatalf("root %q is not under os.TempDir() %q", service.Root, os.TempDir())
	}

	if err := service.Notify(platform.Notification{Title: "Derby", Body: "Stage 0 scaffold"}); err != nil {
		t.Fatalf("Notify returned error: %v", err)
	}
	data, err := os.ReadFile(service.ArchivePath)
	if err != nil {
		t.Fatalf("expected archive file at %q: %v", service.ArchivePath, err)
	}
	if !strings.Contains(string(data), "\"title\":\"Derby\"") {
		t.Fatalf("expected archive payload to contain title, got %q", data)
	}

	assertNotInProductionRoots(t, service.Root)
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
