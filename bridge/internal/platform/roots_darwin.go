//go:build darwin

package platform

import "path/filepath"

func defaultRoots(home string, _ LookupEnv) Roots {
	appSupport := filepath.Join(home, "Library", "Application Support", "Derby")
	return Roots{
		Workspace: filepath.Join(home, "Code"),
		Config:    filepath.Join(appSupport, "config"),
		State:     filepath.Join(appSupport, "state"),
		Backups:   filepath.Join(appSupport, "backups"),
		Cache:     filepath.Join(home, "Library", "Caches", "Derby"),
		Log:       filepath.Join(home, "Library", "Logs", "Derby"),
	}
}
