//go:build darwin

package platform

import "path/filepath"

func defaultRoots(home string, lookup LookupEnv) Roots {
	configBase := envOr(lookup, "XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	stateBase := envOr(lookup, "XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	cacheBase := envOr(lookup, "XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	derbyState := filepath.Join(stateBase, "derby")
	return Roots{
		Workspace: filepath.Join(home, "Code"),
		Config:    filepath.Join(configBase, "derby"),
		State:     derbyState,
		Backups:   filepath.Join(derbyState, "backups"),
		Cache:     filepath.Join(cacheBase, "derby"),
		Log:       filepath.Join(derbyState, "log"),
	}
}
