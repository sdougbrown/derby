package store

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStateCoordinatorSnapshotUsesExactLockOrderWithoutDeadlock(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedManagedState(t)
	coordinator := NewStateCoordinator()
	lease, err := coordinator.Begin(ActivityCatalogMutation)
	if err != nil {
		t.Fatalf("Begin returned error: %v", err)
	}
	defer lease.Close()

	locked := []string{}
	coordinator.lockHook = func(name string) {
		locked = append(locked, name)
	}
	go func() {
		time.Sleep(25 * time.Millisecond)
		_ = lease.Close()
	}()

	_, err = SnapshotState(SnapshotOptions{
		StateRoot:   stateRoot,
		BackupRoot:  backupRoot,
		Coordinator: coordinator,
		Timeout:     time.Second,
	})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	want := []string{"admission", "jobs/uploads", "catalogs", "journals/artifacts"}
	if !reflect.DeepEqual(locked, want) {
		t.Fatalf("lock order = %#v, want %#v", locked, want)
	}
	if !coordinator.Admitting() {
		t.Fatal("expected admission to resume after snapshot")
	}
}

func TestStateCoordinatorSnapshotTimeoutAbortsAndResumesAdmission(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedManagedState(t)
	coordinator := NewStateCoordinator()
	lease, err := coordinator.Begin(ActivityJob)
	if err != nil {
		t.Fatalf("Begin returned error: %v", err)
	}
	defer lease.Close()

	_, err = SnapshotState(SnapshotOptions{
		StateRoot:   stateRoot,
		BackupRoot:  backupRoot,
		Coordinator: coordinator,
		Timeout:     20 * time.Millisecond,
	})
	if !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("err = %v, want %v", err, ErrDrainTimeout)
	}
	if !coordinator.Admitting() {
		t.Fatal("expected admission to resume after timeout")
	}
	if _, err := coordinator.Begin(ActivityUploadPUT); err != nil {
		t.Fatalf("Begin after timeout returned error: %v", err)
	}
}

func TestSnapshotStateWritesVerifiedManifest(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedManagedState(t)
	result, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	if result.Manifest.SchemaVersion != SnapshotManifestSchema {
		t.Fatalf("schema_version = %q", result.Manifest.SchemaVersion)
	}
	if len(result.Manifest.Files) < 4 {
		t.Fatalf("snapshot files = %d, want at least 4", len(result.Manifest.Files))
	}
	paths := make([]string, 0, len(result.Manifest.Files))
	for _, file := range result.Manifest.Files {
		paths = append(paths, file.Path)
	}
	if !slices.Contains(paths, "version.json") || !slices.Contains(paths, "work.json") || !slices.Contains(paths, "events/events.ndjson") || !slices.Contains(paths, "journals/events.ndjson") || !slices.Contains(paths, "artifacts/job-1/output.txt") || !slices.Contains(paths, "conversations/conversations.ndjson") || !slices.Contains(paths, "uploads/uploads.ndjson") || !slices.Contains(paths, "ledger/ledger.ndjson") {
		t.Fatalf("unexpected manifest paths: %#v", paths)
	}
	if slices.Contains(paths, ".derby.lock") {
		t.Fatalf("lock file leaked into snapshot: %#v", paths)
	}
	verified, err := VerifySnapshot(result.Root)
	if err != nil {
		t.Fatalf("VerifySnapshot returned error: %v", err)
	}
	if !reflect.DeepEqual(verified, result.Manifest) {
		t.Fatalf("verified manifest mismatch: got %#v want %#v", verified, result.Manifest)
	}
}

func TestSnapshotStateFlushesBeforeScanningAndReadingVersion(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedManagedState(t)
	result, err := SnapshotState(SnapshotOptions{
		StateRoot:  stateRoot,
		BackupRoot: backupRoot,
		Timeout:    time.Second,
		Flush: func() error {
			version := mustReadJSON[VersionStore](t, filepath.Join(stateRoot, "version.json"))
			version.ActivationEpoch = 2
			version.ActivatedAt = "2026-07-13T00:01:00Z"
			if err := WriteJSONAtomic(filepath.Join(stateRoot, "version.json"), version); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(stateRoot, "journals", "flushed.ndjson"), []byte("{\"type\":\"flushed\"}\n"), 0o600)
		},
	})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	if result.Manifest.ActivationEpoch != 2 {
		t.Fatalf("manifest activation epoch = %d, want 2", result.Manifest.ActivationEpoch)
	}
	paths := make([]string, 0, len(result.Manifest.Files))
	for _, file := range result.Manifest.Files {
		paths = append(paths, file.Path)
	}
	if !slices.Contains(paths, "journals/flushed.ndjson") {
		t.Fatalf("flush-created file missing from snapshot: %#v", paths)
	}
}

func TestVerifySnapshotFailsOnTamperedFileAndManifest(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedManagedState(t)
	result, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}

	t.Run("tampered file", func(t *testing.T) {
		path := filepath.Join(result.Root, "work.json")
		if err := os.WriteFile(path, []byte("tampered\n"), 0o600); err != nil {
			t.Fatalf("WriteFile returned error: %v", err)
		}
		_, err := VerifySnapshot(result.Root)
		if !errors.Is(err, ErrHashMismatch) {
			t.Fatalf("err = %v, want %v", err, ErrHashMismatch)
		}
	})

	t.Run("tampered manifest", func(t *testing.T) {
		stateRoot2, backupRoot2 := seedManagedState(t)
		result2, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot2, BackupRoot: backupRoot2, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		manifest := mustReadJSON[SnapshotManifest](t, filepath.Join(result2.Root, "manifest.json"))
		manifest.Files[0].SHA256 = "bad"
		if err := WriteJSONAtomic(filepath.Join(result2.Root, "manifest.json"), manifest); err != nil {
			t.Fatalf("WriteJSONAtomic returned error: %v", err)
		}
		_, err = VerifySnapshot(result2.Root)
		if !errors.Is(err, ErrInvalidSnapshot) {
			t.Fatalf("err = %v, want %v", err, ErrInvalidSnapshot)
		}
	})

	t.Run("manifest identity mismatch", func(t *testing.T) {
		stateRoot2, backupRoot2 := seedManagedState(t)
		result2, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot2, BackupRoot: backupRoot2, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		manifest := mustReadJSON[SnapshotManifest](t, filepath.Join(result2.Root, "manifest.json"))
		manifest.DeploymentID = "dep_20260713aa01ffff"
		if err := WriteJSONAtomic(filepath.Join(result2.Root, "manifest.json"), manifest); err != nil {
			t.Fatalf("WriteJSONAtomic returned error: %v", err)
		}
		_, err = VerifySnapshot(result2.Root)
		if !errors.Is(err, ErrInvalidSnapshot) {
			t.Fatalf("err = %v, want %v", err, ErrInvalidSnapshot)
		}
	})

	t.Run("extra snapshot entry", func(t *testing.T) {
		stateRoot2, backupRoot2 := seedManagedState(t)
		result2, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot2, BackupRoot: backupRoot2, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		if err := os.WriteFile(filepath.Join(result2.Root, "extra.txt"), []byte("rogue\n"), 0o600); err != nil {
			t.Fatalf("WriteFile returned error: %v", err)
		}
		_, err = VerifySnapshot(result2.Root)
		if !errors.Is(err, ErrInvalidSnapshot) {
			t.Fatalf("err = %v, want %v", err, ErrInvalidSnapshot)
		}
	})
}

func TestSnapshotStateSupportsManagedNestedBackupRootWithoutRecursion(t *testing.T) {
	t.Parallel()

	stateRoot, _ := seedManagedState(t)
	backupRoot := filepath.Join(stateRoot, "backups")
	logRoot := filepath.Join(stateRoot, "log")
	if err := os.MkdirAll(logRoot, 0o700); err != nil {
		t.Fatalf("MkdirAll log root: %v", err)
	}
	if err := os.WriteFile(filepath.Join(logRoot, "derby.log"), []byte("not durable state\n"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	first, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("first SnapshotState returned error: %v", err)
	}
	second, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("second SnapshotState returned error: %v", err)
	}
	if first.Root == second.Root {
		t.Fatalf("snapshots reused root %q", first.Root)
	}
	for _, manifest := range []SnapshotManifest{first.Manifest, second.Manifest} {
		for _, file := range manifest.Files {
			if strings.HasPrefix(file.Path, "backups/") || strings.HasPrefix(file.Path, "log/") {
				t.Fatalf("excluded operational file entered snapshot: %q", file.Path)
			}
		}
	}
}

func TestSnapshotStateRejectsPublicBackupAndSnapshotRoots(t *testing.T) {
	t.Parallel()

	stateRoot, _ := seedManagedState(t)
	publicBackup := filepath.Join(t.TempDir(), "public-backup")
	if err := os.MkdirAll(publicBackup, 0o755); err != nil {
		t.Fatalf("MkdirAll public backup: %v", err)
	}
	if err := os.Chmod(publicBackup, 0o755); err != nil {
		t.Fatalf("Chmod public backup: %v", err)
	}
	if _, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: publicBackup, Timeout: time.Second}); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("public backup err = %v, want %v", err, ErrInvalidSnapshot)
	}

	realParent := t.TempDir()
	symlinkParent := filepath.Join(t.TempDir(), "backup-link")
	if err := os.Symlink(realParent, symlinkParent); err != nil {
		t.Fatalf("Symlink backup parent: %v", err)
	}
	if _, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: symlinkParent, Timeout: time.Second}); !errors.Is(err, ErrSymlinkEncountered) {
		t.Fatalf("symlinked backup err = %v, want %v", err, ErrSymlinkEncountered)
	}

	publicSnapshot := filepath.Join(t.TempDir(), "public-snapshot")
	if err := os.MkdirAll(publicSnapshot, 0o755); err != nil {
		t.Fatalf("MkdirAll public snapshot: %v", err)
	}
	if err := os.Chmod(publicSnapshot, 0o755); err != nil {
		t.Fatalf("Chmod public snapshot: %v", err)
	}
	if _, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, SnapshotRoot: publicSnapshot, Timeout: time.Second}); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("public snapshot err = %v, want %v", err, ErrInvalidSnapshot)
	}
}

func TestRepairPermissionsDryRunApplyAndIdempotence(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedManagedState(t)
	setInsecureModes(t, stateRoot)

	report, err := InspectPermissions(stateRoot)
	if err != nil {
		t.Fatalf("InspectPermissions returned error: %v", err)
	}
	if !report.HasChanges() {
		t.Fatal("expected dry-run report to include changes")
	}
	if mode := modeOf(t, filepath.Join(stateRoot, "work.json")); mode != 0o644 {
		t.Fatalf("dry-run mutated work.json mode to %04o", mode)
	}

	applied, err := RepairPermissions(PermissionRepairOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("RepairPermissions returned error: %v", err)
	}
	if !applied.Applied || applied.HasChanges() {
		t.Fatalf("unexpected applied report: %#v", applied)
	}
	assertMode(t, stateRoot, 0o700)
	assertMode(t, filepath.Join(stateRoot, "work.json"), 0o600)
	assertMode(t, filepath.Join(stateRoot, "journals"), 0o700)
	assertMode(t, filepath.Join(stateRoot, "journals", "events.ndjson"), 0o600)
	assertMode(t, filepath.Join(stateRoot, "events"), 0o700)
	assertMode(t, filepath.Join(stateRoot, "events", "events.ndjson"), 0o600)
	assertMode(t, filepath.Join(stateRoot, "conversations"), 0o700)
	assertMode(t, filepath.Join(stateRoot, "conversations", "conversations.ndjson"), 0o600)
	assertMode(t, filepath.Join(stateRoot, "uploads"), 0o700)
	assertMode(t, filepath.Join(stateRoot, "uploads", "uploads.ndjson"), 0o600)
	assertMode(t, filepath.Join(stateRoot, "ledger"), 0o700)
	assertMode(t, filepath.Join(stateRoot, "ledger", "ledger.ndjson"), 0o600)
	entries, err := os.ReadDir(backupRoot)
	if err != nil {
		t.Fatalf("ReadDir returned error: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("backup entries = %d, want 1", len(entries))
	}
	if applied.SnapshotRoot == "" {
		t.Fatal("expected snapshot root in applied report")
	}

	again, err := RepairPermissions(PermissionRepairOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("second RepairPermissions returned error: %v", err)
	}
	if again.Applied || again.HasChanges() {
		t.Fatalf("expected idempotent no-op report, got %#v", again)
	}
	entries, err = os.ReadDir(backupRoot)
	if err != nil {
		t.Fatalf("ReadDir returned error: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("backup entries after idempotent apply = %d, want 1", len(entries))
	}
}

func TestRepairPermissionsFailsClosedOnUnknownEntries(t *testing.T) {
	t.Parallel()

	t.Run("unknown directory", func(t *testing.T) {
		stateRoot, backupRoot := seedManagedState(t)
		rogue := filepath.Join(stateRoot, "rogue")
		if err := os.MkdirAll(rogue, 0o755); err != nil {
			t.Fatalf("MkdirAll returned error: %v", err)
		}
		if _, err := InspectPermissions(stateRoot); err == nil {
			t.Fatal("expected InspectPermissions to reject unknown directory")
		}
		if _, err := RepairPermissions(PermissionRepairOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second}); err == nil {
			t.Fatal("expected RepairPermissions to reject unknown directory")
		}
	})

	t.Run("symlink", func(t *testing.T) {
		stateRoot, _ := seedManagedState(t)
		rogueTarget := filepath.Join(t.TempDir(), "target")
		if err := os.WriteFile(rogueTarget, []byte("outside\n"), 0o600); err != nil {
			t.Fatalf("WriteFile returned error: %v", err)
		}
		rogueLink := filepath.Join(stateRoot, "rogue-link")
		if err := os.Symlink(rogueTarget, rogueLink); err != nil {
			t.Fatalf("Symlink returned error: %v", err)
		}
		_, err := InspectPermissions(stateRoot)
		if !errors.Is(err, ErrSymlinkEncountered) {
			t.Fatalf("err = %v, want %v", err, ErrSymlinkEncountered)
		}
	})
}

func TestRestoreSnapshotRequiresQuiescence(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedManagedState(t)
	result, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}

	t.Run("active target", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "target")
		lock, err := AcquireStateRootLock(target)
		if err != nil {
			t.Fatalf("AcquireStateRootLock returned error: %v", err)
		}
		defer lock.Close()
		err = RestoreSnapshot(RestoreOptions{SnapshotRoot: result.Root, TargetRoot: target, Timeout: time.Second})
		if !errors.Is(err, ErrStateActive) {
			t.Fatalf("err = %v, want %v", err, ErrStateActive)
		}
	})

	t.Run("active source", func(t *testing.T) {
		stateRoot2, backupRoot2 := seedManagedState(t)
		result2, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot2, BackupRoot: backupRoot2, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		lock, err := AcquireStateRootLock(result2.Root)
		if err != nil {
			t.Fatalf("AcquireStateRootLock returned error: %v", err)
		}
		defer lock.Close()
		err = RestoreSnapshot(RestoreOptions{SnapshotRoot: result2.Root, TargetRoot: filepath.Join(t.TempDir(), "target"), Timeout: time.Second})
		if !errors.Is(err, ErrStateActive) {
			t.Fatalf("err = %v, want %v", err, ErrStateActive)
		}
	})

	t.Run("non-empty target rejected", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "target")
		if err := os.MkdirAll(target, 0o700); err != nil {
			t.Fatalf("MkdirAll returned error: %v", err)
		}
		stale := filepath.Join(target, "stale.txt")
		if err := os.WriteFile(stale, []byte("stale\n"), 0o600); err != nil {
			t.Fatalf("WriteFile returned error: %v", err)
		}
		err := RestoreSnapshot(RestoreOptions{SnapshotRoot: result.Root, TargetRoot: target, Timeout: time.Second})
		if err == nil {
			t.Fatal("expected RestoreSnapshot to reject non-empty target")
		}
		if _, err := os.Stat(stale); err != nil {
			t.Fatalf("stale file missing after failed restore: %v", err)
		}
	})

	t.Run("overlapping roots rejected", func(t *testing.T) {
		for name, target := range map[string]string{
			"target inside snapshot":   filepath.Join(result.Root, "restore-target"),
			"target contains snapshot": filepath.Dir(result.Root),
		} {
			t.Run(name, func(t *testing.T) {
				err := RestoreSnapshot(RestoreOptions{SnapshotRoot: result.Root, TargetRoot: target, Timeout: time.Second})
				if err == nil || !strings.Contains(err.Error(), "must not overlap") {
					t.Fatalf("err = %v, want overlap refusal", err)
				}
			})
		}
	})

	t.Run("symlinked target ancestor rejected", func(t *testing.T) {
		realTargetParent := t.TempDir()
		linkedTargetParent := filepath.Join(t.TempDir(), "target-link")
		if err := os.Symlink(realTargetParent, linkedTargetParent); err != nil {
			t.Fatalf("Symlink target parent: %v", err)
		}
		err := RestoreSnapshot(RestoreOptions{SnapshotRoot: result.Root, TargetRoot: linkedTargetParent, Timeout: time.Second})
		if !errors.Is(err, ErrSymlinkEncountered) {
			t.Fatalf("err = %v, want %v", err, ErrSymlinkEncountered)
		}
	})

	t.Run("quiesced restore succeeds", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "target")
		if err := RestoreSnapshot(RestoreOptions{SnapshotRoot: result.Root, TargetRoot: target, Timeout: time.Second}); err != nil {
			t.Fatalf("RestoreSnapshot returned error: %v", err)
		}
		if got := mustReadJSON[VersionStore](t, filepath.Join(target, "version.json")); got.DeploymentID != "dep_20260713aa01a001" {
			t.Fatalf("restored deployment_id = %q", got.DeploymentID)
		}
		if mode := modeOf(t, filepath.Join(target, "work.json")); mode != 0o600 {
			t.Fatalf("restored work.json mode = %04o, want 0600", mode)
		}
	})
}

func TestSnapshotManifestValidateRejectsDuplicatePaths(t *testing.T) {
	t.Parallel()

	manifest := SnapshotManifest{
		SchemaVersion:   SnapshotManifestSchema,
		DeploymentID:    "dep_20260713aa01a001",
		ActivationEpoch: 1,
		Directories:     []SnapshotDirectory{{Path: "artifacts"}},
		Files: []SnapshotFile{
			{Path: "work.json", SHA256: repeatedHex("a")},
			{Path: "work.json", SHA256: repeatedHex("b")},
		},
	}
	if err := manifest.Validate(); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("err = %v, want %v", err, ErrInvalidSnapshot)
	}
}

func seedManagedState(t *testing.T) (string, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "state")
	backup := filepath.Join(t.TempDir(), "backups")
	if err := os.MkdirAll(filepath.Join(root, "journals"), 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "artifacts", "job-1"), 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "events"), 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "conversations"), 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "uploads"), 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "ledger"), 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	version := VersionStore{
		SchemaVersion:             VersionSchema,
		DeploymentID:              "dep_20260713aa01a001",
		ActivationEpoch:           1,
		ActivatedAt:               "2026-07-13T00:00:00Z",
		OwnerCredentialGeneration: 1,
	}
	if err := WriteJSONAtomic(filepath.Join(root, "version.json"), version); err != nil {
		t.Fatalf("WriteJSONAtomic returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "work.json"), []byte(`{"jobs":[],"uploads":[]}
`), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "journals", "events.ndjson"), []byte(`{"type":"job.snapshot"}
`), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "artifacts", "job-1", "output.txt"), []byte("artifact\n"), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "events", "events.ndjson"), []byte(`{"type":"event"}
`), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "conversations", "conversations.ndjson"), []byte(`{"type":"conversation"}
`), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "uploads", "uploads.ndjson"), []byte(`{"type":"upload"}
`), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "ledger", "ledger.ndjson"), []byte(`{"type":"ledger"}
`), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	return root, backup
}

func setInsecureModes(t *testing.T, stateRoot string) {
	t.Helper()
	for _, path := range []string{
		stateRoot,
		filepath.Join(stateRoot, "version.json"),
		filepath.Join(stateRoot, "work.json"),
		filepath.Join(stateRoot, "journals"),
		filepath.Join(stateRoot, "journals", "events.ndjson"),
		filepath.Join(stateRoot, "artifacts"),
		filepath.Join(stateRoot, "artifacts", "job-1"),
		filepath.Join(stateRoot, "artifacts", "job-1", "output.txt"),
		filepath.Join(stateRoot, "events"),
		filepath.Join(stateRoot, "events", "events.ndjson"),
		filepath.Join(stateRoot, "conversations"),
		filepath.Join(stateRoot, "conversations", "conversations.ndjson"),
		filepath.Join(stateRoot, "uploads"),
		filepath.Join(stateRoot, "uploads", "uploads.ndjson"),
		filepath.Join(stateRoot, "ledger"),
		filepath.Join(stateRoot, "ledger", "ledger.ndjson"),
	} {
		mode := os.FileMode(0o644)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat returned error: %v", err)
		}
		if info.IsDir() {
			mode = 0o755
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatalf("Chmod returned error: %v", err)
		}
	}
}

func mustReadJSON[T any](t *testing.T, path string) T {
	t.Helper()
	value, err := ReadJSON[T](path)
	if err != nil {
		t.Fatalf("ReadJSON returned error: %v", err)
	}
	return value
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat returned error: %v", err)
	}
	return info.Mode().Perm()
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if got := modeOf(t, path); got != want {
		t.Fatalf("mode(%s) = %04o, want %04o", path, got, want)
	}
}

func repeatedHex(digit string) string {
	return strings.Repeat(digit, 64)
}
