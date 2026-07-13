package platform

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveRootsDarwinDefaults(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only defaults")
	}

	roots, err := ResolveRoots(filepath.Join(string(filepath.Separator), "Users", "example"), lookupFromMap(nil))
	if err != nil {
		t.Fatalf("ResolveRoots returned error: %v", err)
	}

	if roots.Workspace != "/Users/example/Code" {
		t.Fatalf("unexpected workspace root: %q", roots.Workspace)
	}
	if roots.Config != "/Users/example/Library/Application Support/Derby/config" {
		t.Fatalf("unexpected config root: %q", roots.Config)
	}
	if roots.State != "/Users/example/Library/Application Support/Derby/state" {
		t.Fatalf("unexpected state root: %q", roots.State)
	}
	if roots.Backups != "/Users/example/Library/Application Support/Derby/backups" {
		t.Fatalf("unexpected backup root: %q", roots.Backups)
	}
	if roots.Cache != "/Users/example/Library/Caches/Derby" {
		t.Fatalf("unexpected cache root: %q", roots.Cache)
	}
	if roots.Log != "/Users/example/Library/Logs/Derby" {
		t.Fatalf("unexpected log root: %q", roots.Log)
	}
}
