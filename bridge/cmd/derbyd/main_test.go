package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestRunRepairPermissionsDryRunDoesNotMutate(t *testing.T) {
	t.Parallel()

	stateRoot := filepath.Join(t.TempDir(), "state")
	backupRoot := filepath.Join(t.TempDir(), "backups")
	if err := os.MkdirAll(stateRoot, 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	version := store.VersionStore{
		SchemaVersion:             store.V2VersionSchema,
		DeploymentID:              "dep_20260713aa01a001",
		ActivationEpoch:           1,
		ActivatedAt:               "2026-07-13T00:00:00Z",
		OwnerCredentialGeneration: 1,
	}
	if err := store.WriteJSONAtomic(filepath.Join(stateRoot, "version.json"), version); err != nil {
		t.Fatalf("WriteJSONAtomic returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stateRoot, "projects.json"), []byte(`{"jobs":[],"uploads":[]}
`), 0o644); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	if err := os.Chmod(stateRoot, 0o755); err != nil {
		t.Fatalf("Chmod returned error: %v", err)
	}

	cfg := config.Config{Roots: config.RootsConfig{StateRoot: stateRoot, BackupRoot: backupRoot}}
	var stdout, stderr bytes.Buffer
	code := runRepairPermissions(cfg, []string{"--dry-run", "--timeout", (50 * time.Millisecond).String()}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("code = %d stderr=%s", code, stderr.String())
	}
	var report struct {
		Changes []map[string]any `json:"changes"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal returned error: %v", err)
	}
	if len(report.Changes) == 0 {
		t.Fatalf("expected dry-run changes, got %s", stdout.String())
	}
	info, err := os.Stat(filepath.Join(stateRoot, "projects.json"))
	if err != nil {
		t.Fatalf("Stat returned error: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("dry-run mutated projects.json mode to %04o", info.Mode().Perm())
	}
}

func ownerCLIConfig(t *testing.T) config.Config {
	t.Helper()
	root := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.PrepareV2Root(root); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	cfg.Roots.StateRoot = root
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatalf("Chmod state root returned error: %v", err)
	}
	return cfg
}

func writeJSONFile(t *testing.T, path string, value any) error {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
