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

func lookupFromMap(values map[string]string) LookupEnv {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}
