package platform

import "strings"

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
