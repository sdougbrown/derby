package platform

import (
	"slices"
	"testing"
)

func TestSubprocessEnvironmentRemovesOwnerTokenOnly(t *testing.T) {
	t.Parallel()

	environment := []string{
		"HOME=/Users/test",
		"DERBY_OWNER_TOKEN=secret",
		"DERBY_OWNER_TOKEN_EXTRA=preserved",
		"PATH=/usr/bin:/bin",
	}
	got := SubprocessEnvironment(environment)
	want := []string{
		"HOME=/Users/test",
		"DERBY_OWNER_TOKEN_EXTRA=preserved",
		"PATH=/usr/bin:/bin",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("environment=%q", got)
	}
	if environment[1] != "DERBY_OWNER_TOKEN=secret" {
		t.Fatalf("input was mutated: %q", environment)
	}
}
