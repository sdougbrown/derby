package platform

import (
	"path/filepath"
	"testing"
)

func TestResolveRootsRequiresHome(t *testing.T) {
	t.Parallel()

	if _, err := ResolveRoots("", nil); err == nil {
		t.Fatal("expected an error when home is empty")
	}
}

func TestResolveRootsRejectsRelativeHome(t *testing.T) {
	t.Parallel()

	if _, err := ResolveRoots("relative/home", lookupFromMap(nil)); err == nil {
		t.Fatal("expected an error when home is relative")
	}
}

func TestResolveRootsRejectsRelativeOverride(t *testing.T) {
	t.Parallel()

	if _, err := ResolveRoots(filepath.Join(string(filepath.Separator), "tmp", "user"), lookupFromMap(map[string]string{
		"DERBY_STATE_ROOT": "relative/state",
	})); err == nil {
		t.Fatal("expected an error when an override is relative")
	}
}

func TestResolveRootsAppliesOverrides(t *testing.T) {
	t.Parallel()

	roots, err := ResolveRoots(filepath.Join(string(filepath.Separator), "tmp", "user"), lookupFromMap(map[string]string{
		"DERBY_WORKSPACE_ROOT": filepath.Join(string(filepath.Separator), "tmp", "workspace"),
		"DERBY_CONFIG_ROOT":    filepath.Join(string(filepath.Separator), "tmp", "config"),
		"DERBY_STATE_ROOT":     filepath.Join(string(filepath.Separator), "tmp", "state"),
		"DERBY_BACKUP_ROOT":    filepath.Join(string(filepath.Separator), "tmp", "backups"),
		"DERBY_CACHE_ROOT":     filepath.Join(string(filepath.Separator), "tmp", "cache"),
		"DERBY_LOG_ROOT":       filepath.Join(string(filepath.Separator), "tmp", "log"),
	}))
	if err != nil {
		t.Fatalf("ResolveRoots returned error: %v", err)
	}

	if roots.Workspace != filepath.Join(string(filepath.Separator), "tmp", "workspace") ||
		roots.Config != filepath.Join(string(filepath.Separator), "tmp", "config") ||
		roots.State != filepath.Join(string(filepath.Separator), "tmp", "state") ||
		roots.Backups != filepath.Join(string(filepath.Separator), "tmp", "backups") ||
		roots.Cache != filepath.Join(string(filepath.Separator), "tmp", "cache") ||
		roots.Log != filepath.Join(string(filepath.Separator), "tmp", "log") {
		t.Fatalf("ResolveRoots did not apply overrides: %#v", roots)
	}
}

func TestResolveLocalRootsDefaultsToDerbyV2AndHonorsOverrides(t *testing.T) {
	t.Parallel()

	home := filepath.Join(string(filepath.Separator), "home", "example")
	roots, err := ResolveLocalRoots(home, lookupFromMap(map[string]string{
		"XDG_CONFIG_HOME": "/xdg/config",
	}))
	if err != nil {
		t.Fatalf("ResolveLocalRoots returned error: %v", err)
	}
	base := filepath.Join(home, ".derby-v2")
	want := Roots{
		Workspace: filepath.Join(home, "Code"),
		Config:    filepath.Join(base, "config"),
		State:     filepath.Join(base, "state"),
		Backups:   filepath.Join(base, "backups"),
		Cache:     filepath.Join(base, "cache"),
		Log:       filepath.Join(base, "log"),
	}
	if roots != want {
		t.Fatalf("ResolveLocalRoots = %#v, want %#v", roots, want)
	}
	override := filepath.Join(string(filepath.Separator), "tmp", "state")
	roots, err = ResolveLocalRoots(home, lookupFromMap(map[string]string{
		"DERBY_STATE_ROOT": override,
	}))
	if err != nil {
		t.Fatalf("ResolveLocalRoots override returned error: %v", err)
	}
	if roots.State != override || roots.Log != want.Log {
		t.Fatalf("ResolveLocalRoots override = %#v, want state %q and log %q", roots, override, want.Log)
	}
}

func lookupFromMap(values map[string]string) LookupEnv {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}
