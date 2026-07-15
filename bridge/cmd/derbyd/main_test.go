package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/testutil"
)

func TestRequiredExecutableAllowsConfiguredRelativePath(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd returned error: %v", err)
	}
	root := t.TempDir()
	if err := os.Chdir(root); err != nil {
		t.Fatalf("Chdir returned error: %v", err)
	}
	defer func() { _ = os.Chdir(cwd) }()

	relative := filepath.Join("bin", "avenor")
	writeExecutable(t, filepath.Join(root, relative))
	path, err := requiredExecutable(func(key string) (string, bool) {
		if key == "DERBY_AVENOR_BINARY" {
			return relative, true
		}
		return "", false
	}, "DERBY_AVENOR_BINARY", "avenor")
	if err != nil {
		t.Fatalf("requiredExecutable returned error: %v", err)
	}
	if path != relative {
		t.Fatalf("path = %q, want %q", path, relative)
	}
}

func TestRunRepairPermissionsDryRunDoesNotMutate(t *testing.T) {
	t.Parallel()

	stateRoot := filepath.Join(t.TempDir(), "state")
	backupRoot := filepath.Join(t.TempDir(), "backups")
	if err := os.MkdirAll(stateRoot, 0o755); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	version := store.VersionStore{
		SchemaVersion:             store.VersionSchema,
		DeploymentID:              "dep_20260713aa01a001",
		ActivationEpoch:           1,
		ActivatedAt:               "2026-07-13T00:00:00Z",
		OwnerCredentialGeneration: 1,
	}
	if err := store.WriteJSONAtomic(filepath.Join(stateRoot, "version.json"), version); err != nil {
		t.Fatalf("WriteJSONAtomic returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stateRoot, "work.json"), []byte(`{"jobs":[],"uploads":[]}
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
	info, err := os.Stat(filepath.Join(stateRoot, "work.json"))
	if err != nil {
		t.Fatalf("Stat returned error: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("dry-run mutated work.json mode to %04o", info.Mode().Perm())
	}
}

func TestRunPresetsTemplateDoesNotRequireInitializedState(t *testing.T) {
	t.Parallel()

	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	cfg.Roots.StateRoot = filepath.Join(t.TempDir(), "missing-state")
	var stdout, stderr bytes.Buffer
	if code := runPresets(context.Background(), cfg, "test", []string{"add", "--template"}, &stdout, &stderr); code != 0 {
		t.Fatalf("template code = %d stderr=%s", code, stderr.String())
	}
	var template map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &template); err != nil {
		t.Fatalf("decode template: %v", err)
	}
	if template["schema_version"] != "derby.run-preset-input.v1" {
		t.Fatalf("unexpected template: %s", stdout.String())
	}
	if _, err := os.Stat(cfg.Roots.StateRoot); !os.IsNotExist(err) {
		t.Fatalf("template command mutated state root: %v", err)
	}
}

func TestRunPresetsCommandsRespectExclusiveStateRootLock(t *testing.T) {
	t.Parallel()

	cfg := presetCLIConfig(t)
	server, _, err := api.NewCatalogServer(api.CatalogServerOptions{Config: cfg, Version: "test", Token: "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"})
	if err != nil {
		t.Fatalf("NewCatalogServer returned error: %v", err)
	}
	defer func() {
		_ = server.Shutdown(context.Background())
	}()

	tmpInput := filepath.Join(t.TempDir(), "preset.json")
	preset := api.PresetTemplate()
	preset.Preset.PresetID = "preset_20260713aa01e001"
	if err := writeJSONFile(t, tmpInput, preset); err != nil {
		t.Fatalf("write preset input returned error: %v", err)
	}

	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "add", args: []string{"add", "--file", tmpInput}},
		{name: "list", args: []string{"list"}},
		{name: "show", args: []string{"show", "preset_20260712aa01c001"}},
		{name: "remove", args: []string{"remove", "preset_20260712aa01c001"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := runPresets(context.Background(), cfg, "test", tc.args, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("expected non-zero code, got %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), "acquire state root lock") {
				t.Fatalf("expected lock contention error, got: %s", stderr.String())
			}
		})
	}
}

func TestRunPresetsReleasesStateRootLockAfterCommand(t *testing.T) {
	t.Parallel()

	cfg := presetCLIConfig(t)
	tmpInput := filepath.Join(t.TempDir(), "preset.json")
	preset := api.PresetTemplate()
	preset.Preset.PresetID = "preset_20260713aa01e002"
	if err := writeJSONFile(t, tmpInput, preset); err != nil {
		t.Fatalf("write preset input returned error: %v", err)
	}
	var addStdout, addStderr bytes.Buffer
	addCode := runPresets(context.Background(), cfg, "test", []string{"add", "--file", tmpInput}, &addStdout, &addStderr)
	if addCode != 0 {
		t.Fatalf("runPresets add returned %d stdout=%s stderr=%s", addCode, addStdout.String(), addStderr.String())
	}
	lock, err := store.AcquireStateRootLock(cfg.Roots.StateRoot)
	if err != nil {
		t.Fatalf("expected released state root lock after add command return: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("close lock returned error: %v", err)
	}

	var listStdout, listStderr bytes.Buffer
	listCode := runPresets(context.Background(), cfg, "test", []string{"list"}, &listStdout, &listStderr)
	if listCode != 0 {
		t.Fatalf("runPresets list returned %d stdout=%s stderr=%s", listCode, listStdout.String(), listStderr.String())
	}
	lock, err = store.AcquireStateRootLock(cfg.Roots.StateRoot)
	if err != nil {
		t.Fatalf("expected released state root lock after list command return: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("close lock returned error: %v", err)
	}
}

func presetCLIConfig(t *testing.T) config.Config {
	t.Helper()
	root := filepath.Join(t.TempDir(), "state")
	writeFixtureFile(t, root, "version.json", "contracts/fixtures/stores/v1/version.valid.json")
	writeFixtureFile(t, root, "backends.json", "contracts/fixtures/stores/v1/backends.valid.json")
	writeFixtureFile(t, root, "run-presets.json", "contracts/fixtures/stores/v1/run-presets.valid.json")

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

func writeFixtureFile(t *testing.T, root string, name, fixture string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(testutil.RepoRoot(t), fixture))
	if err != nil {
		t.Fatalf("read fixture %s returned error: %v", fixture, err)
	}
	if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
		t.Fatalf("write %s returned error: %v", name, err)
	}
}

func writeJSONFile(t *testing.T, path string, value any) error {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
