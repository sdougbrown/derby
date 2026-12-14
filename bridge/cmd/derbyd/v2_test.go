package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
	pooconfig "github.com/sdougbrown/poo/config"
	"github.com/sdougbrown/poo/core"
)

func TestSQLiteRejectsDSNDelimitersInStateRoot(t *testing.T) {
	for _, name := range []string{"state?one", "state#one"} {
		t.Run(name, func(t *testing.T) {
			parent := privateTestRoot(t)
			root := filepath.Join(parent, name)
			cfg := config.Config{Roots: config.RootsConfig{StateRoot: root}}
			settings := &pooconfig.Settings{Version: 1}
			lock, err := openV2(cfg, func(dir string) error {
				return openSessionDatabase(dir, settings, core.BuildInfo{})
			})
			if lock != nil {
				defer lock.Close()
			}
			if !errors.Is(err, errInvalidSQLitePath) {
				t.Errorf("openV2(%q): %v, want typed SQLite path refusal", root, err)
			}
			if err := checkpointSessions(filepath.Join(root, "sessions")); !errors.Is(err, errInvalidSQLitePath) {
				t.Errorf("checkpoint(%q): %v, want the same refusal", root, err)
			}
			if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
				t.Errorf("SQLite path refusal left state behind: %v, %v", entries, err)
			}
		})
	}
}

func privateTestRoot(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "state")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestV2RefusesV1BeforeOpeningStores(t *testing.T) {
	root := privateTestRoot(t)
	if err := store.WriteJSONAtomic(filepath.Join(root, "version.json"), store.VersionStore{SchemaVersion: store.VersionSchema}); err != nil {
		t.Fatal(err)
	}
	_, err := openV2(config.Config{Roots: config.RootsConfig{StateRoot: root}}, func(string) error {
		t.Fatal("opened a store on a v1 state root")
		return nil
	})
	if !errors.Is(err, store.ErrV1StateRoot) {
		t.Fatalf("openV2: %v, want typed v1 refusal", err)
	}
	lock, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatalf("v1 refusal left the lock held: %v", err)
	}
	t.Cleanup(func() { _ = lock.Close() })
}

func TestV2LocksBeforeOpeningStores(t *testing.T) {
	root := privateTestRoot(t)
	cfg := config.Config{Roots: config.RootsConfig{StateRoot: root}}
	held, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	_, err = openV2(cfg, func(string) error {
		t.Fatal("opened a store while another process held the lock")
		return nil
	})
	if !errors.Is(err, store.ErrLockHeld) {
		t.Fatalf("openV2: %v, want lock held", err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	lock, err := openV2(cfg, func(dir string) error {
		other, err := store.AcquireStateRootLock(root)
		if err == nil {
			_ = other.Close()
		}
		if !errors.Is(err, store.ErrLockHeld) {
			t.Fatalf("root wasn't locked at store open: %v", err)
		}
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Fatalf("session directory is not private: %v", info.Mode())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
}
