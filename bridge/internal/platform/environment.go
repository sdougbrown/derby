package platform

import (
	"os"
	"path/filepath"
	"strings"
)

// SubprocessEnvironment removes bridge-only secrets while preserving the host
// environment required by fixed child executables.
func SubprocessEnvironment(environment []string) []string {
	result := make([]string, 0, len(environment))
	for _, entry := range environment {
		key, _, ok := strings.Cut(entry, "=")
		if ok && key == "DERBY_OWNER_TOKEN" {
			continue
		}
		result = append(result, entry)
	}
	return result
}

// AugmentPath adds the usual per-user and package-manager binary directories to
// a service manager's minimal PATH, so profile manifest commands and spawned
// tools resolve the owner's tools.
func AugmentPath(current, home string) string {
	separator := string(os.PathListSeparator)
	var wanted []string
	if home != "" {
		wanted = append(wanted,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".local", "share", "mise", "shims"),
			filepath.Join(home, "bin"),
		)
	}
	wanted = append(wanted, "/opt/homebrew/bin", "/usr/local/bin")
	wanted = append(wanted, "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	seen := make(map[string]bool)
	out := make([]string, 0, len(wanted))
	add := func(entry string) {
		if entry == "" || seen[entry] {
			return
		}
		seen[entry] = true
		out = append(out, entry)
	}
	for _, entry := range wanted[:len(wanted)-4] {
		add(entry)
	}
	for _, entry := range strings.Split(current, separator) {
		add(entry)
	}
	for _, entry := range wanted[len(wanted)-4:] {
		add(entry)
	}
	return strings.Join(out, separator)
}
