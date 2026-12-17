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

func TestAugmentPathAddsUserAndPackageDirectoriesWithoutDuplicates(t *testing.T) {
	t.Parallel()
	got := AugmentPath("/usr/bin:/Users/test/.local/bin:/bin", "/Users/test")
	want := "/Users/test/.local/bin:/Users/test/.local/share/mise/shims:/Users/test/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	if got != want {
		t.Fatalf("PATH=%q want %q", got, want)
	}
	if got := AugmentPath("", "/Users/test"); got != "/Users/test/.local/bin:/Users/test/.local/share/mise/shims:/Users/test/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin" {
		t.Fatalf("empty PATH became %q", got)
	}
	if got := AugmentPath("/custom/bin", ""); got != "/opt/homebrew/bin:/usr/local/bin:/custom/bin:/usr/bin:/bin:/usr/sbin:/sbin" {
		t.Fatalf("home-less PATH became %q", got)
	}
}
