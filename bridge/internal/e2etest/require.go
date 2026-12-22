// Package e2etest holds shared prerequisites for the derby_e2e tests.
package e2etest

import (
	"fmt"
	"os"
	"testing"
)

// SkipOrFailf skips a test whose prerequisite is missing, or fails it when
// DERBY_E2E_REQUIRE=1 expects the prerequisite to be present.
func SkipOrFailf(t *testing.T, format string, args ...any) {
	t.Helper()
	message := fmt.Sprintf(format, args...)
	if os.Getenv("DERBY_E2E_REQUIRE") == "1" {
		t.Fatal(message)
	}
	t.Skip(message)
}
