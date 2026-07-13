package platform

import (
	"runtime"
	"testing"
)

func TestResolveRootsLinuxDefaults(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-only defaults")
	}

	roots, err := ResolveRoots("/home/example", lookupFromMap(map[string]string{
		"XDG_CONFIG_HOME": "/xdg/config",
		"XDG_STATE_HOME":  "/xdg/state",
		"XDG_CACHE_HOME":  "/xdg/cache",
	}))
	if err != nil {
		t.Fatalf("ResolveRoots returned error: %v", err)
	}

	if roots.Workspace != "/home/example/Code" {
		t.Fatalf("unexpected workspace root: %q", roots.Workspace)
	}
	if roots.Config != "/xdg/config/derby" {
		t.Fatalf("unexpected config root: %q", roots.Config)
	}
	if roots.State != "/xdg/state/derby" {
		t.Fatalf("unexpected state root: %q", roots.State)
	}
	if roots.Backups != "/xdg/state/derby/backups" {
		t.Fatalf("unexpected backup root: %q", roots.Backups)
	}
	if roots.Cache != "/xdg/cache/derby" {
		t.Fatalf("unexpected cache root: %q", roots.Cache)
	}
	if roots.Log != "/xdg/state/derby/log" {
		t.Fatalf("unexpected log root: %q", roots.Log)
	}
}
