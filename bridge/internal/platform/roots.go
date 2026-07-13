package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type LookupEnv func(string) (string, bool)

type Roots struct {
	Workspace string
	Config    string
	State     string
	Backups   string
	Cache     string
	Log       string
}

func ResolveDefaultRoots(home string) (Roots, error) {
	cleanedHome := filepath.Clean(strings.TrimSpace(home))
	if cleanedHome == "." || cleanedHome == "" {
		return Roots{}, fmt.Errorf("home is required")
	}
	if !filepath.IsAbs(cleanedHome) {
		return Roots{}, fmt.Errorf("home must be absolute")
	}
	return defaultRoots(cleanedHome, nil), nil
}

func ResolveRoots(home string, lookup LookupEnv) (Roots, error) {
	cleanedHome := filepath.Clean(strings.TrimSpace(home))
	if _, err := ResolveDefaultRoots(cleanedHome); err != nil {
		return Roots{}, err
	}
	if lookup == nil {
		lookup = os.LookupEnv
	}
	roots := defaultRoots(cleanedHome, lookup)

	applyOverride := func(current *string, key string) {
		if value, ok := lookup(key); ok && strings.TrimSpace(value) != "" {
			*current = filepath.Clean(value)
		}
	}

	applyOverride(&roots.Workspace, "DERBY_WORKSPACE_ROOT")
	applyOverride(&roots.Config, "DERBY_CONFIG_ROOT")
	applyOverride(&roots.State, "DERBY_STATE_ROOT")
	applyOverride(&roots.Backups, "DERBY_BACKUP_ROOT")
	applyOverride(&roots.Cache, "DERBY_CACHE_ROOT")
	applyOverride(&roots.Log, "DERBY_LOG_ROOT")

	for name, root := range map[string]string{
		"workspace": roots.Workspace,
		"config":    roots.Config,
		"state":     roots.State,
		"backups":   roots.Backups,
		"cache":     roots.Cache,
		"log":       roots.Log,
	} {
		if !filepath.IsAbs(root) {
			return Roots{}, fmt.Errorf("%s root must be absolute", name)
		}
	}

	return roots, nil
}

func envOr(lookup LookupEnv, key, fallback string) string {
	if lookup == nil {
		return fallback
	}
	if value, ok := lookup(key); ok && strings.TrimSpace(value) != "" {
		return filepath.Clean(value)
	}
	return fallback
}
