package store

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestV2RootRestartsAfterMarkerWriteCrash(t *testing.T) {
	const crashRoot = "DERBY_TEST_CRASH_MARKER_ROOT"
	const crashExit = 31
	if root := os.Getenv(crashRoot); root != "" {
		if _, err := AcquireStateRootLock(root); err != nil {
			t.Fatal(err)
		}
		err := writeAtomicWithRename(filepath.Join(root, "version.json"), []byte(`{"schema_version":"derby.version.v2"}`), func(_, _ string) error {
			os.Exit(crashExit)
			return nil
		})
		t.Fatalf("marker writer did not reach rename: %v", err)
	}
	root := filepath.Join(t.TempDir(), "state")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestV2RootRestartsAfterMarkerWriteCrash$")
	cmd.Env = append(os.Environ(), crashRoot+"="+root)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != crashExit {
		t.Fatalf("writer did not crash before rename: %v\n%s", err, out)
	}
	marker := filepath.Join(root, "version.json")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker already visible: %v", err)
	}
	if entries, err := filepath.Glob(filepath.Join(root, ".tmp-*")); err != nil || len(entries) != 1 {
		t.Fatalf("crash did not leave an atomic-write temporary file: %v, %v", entries, err)
	}
	lock, err := AcquireStateRootLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := PrepareV2Root(root); err != nil {
		t.Fatalf("restart refused the interrupted marker write: %v", err)
	}
	version, err := ReadJSON[VersionStore](marker)
	if err != nil || version.ValidateV2() != nil {
		t.Fatalf("restart did not publish a valid v2 marker: %+v, %v", version, err)
	}
}

func TestV2RootRefusesForeignContentAndCorruptMarkers(t *testing.T) {
	for _, tc := range []struct{ name, path string }{
		{"foreign file", "foreign.json"},
		{"foreign tmp name", ".tmp-not-a-writer-file"},
		{"corrupt marker", "version.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "state")
			lock, err := AcquireStateRootLock(root)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			path := filepath.Join(root, tc.path)
			if err := os.WriteFile(path, []byte("foreign or corrupt"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := PrepareV2Root(root); err == nil {
				t.Fatal("accepted foreign or corrupt state")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "foreign or corrupt" {
				t.Fatalf("refusal changed the file: %q, %v", got, err)
			}
		})
	}
}
