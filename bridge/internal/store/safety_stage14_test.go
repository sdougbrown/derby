package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/approvals"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

type stage14Header struct {
	SchemaVersion   string `json:"schema_version"`
	DeploymentID    string `json:"deployment_id"`
	ActivationEpoch int    `json:"activation_epoch"`
	UpdatedAt       string `json:"updated_at"`
}

type stage14OwnerCredential struct {
	SchemaVersion       string `json:"schema_version"`
	DeploymentID        string `json:"deployment_id"`
	ActivationEpoch     int    `json:"activation_epoch"`
	Generation          int    `json:"generation"`
	TokenSHA256         string `json:"token_sha256"`
	PreviousTokenSHA256 string `json:"previous_token_sha256,omitempty"`
	UpdatedAt           string `json:"updated_at"`
}

func TestStage14RestoreActivatesAndInvalidatesApprovals(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedStage14State(t)
	snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	targetRoot := filepath.Join(t.TempDir(), "restored")
	restoreResult, err := RestoreSnapshotWithResult(RestoreOptions{SnapshotRoot: snapshot.Root, TargetRoot: targetRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("RestoreSnapshotWithResult returned error: %v", err)
	}
	if restoreResult.InvalidatedApprovals != 2 || restoreResult.InvalidatedOwnerships != 1 {
		t.Fatalf("unexpected invalidation report: %+v", restoreResult)
	}

	version := mustReadJSON[VersionStore](t, filepath.Join(targetRoot, "version.json"))
	if version.ActivationEpoch != 2 {
		t.Fatalf("activation_epoch = %d, want 2", version.ActivationEpoch)
	}

	approvalsCatalog := mustReadJSON[ApprovalCatalog](t, filepath.Join(targetRoot, "approvals.json"))
	if approvalsCatalog.ActivationEpoch != 2 {
		t.Fatalf("approvals header = %+v version=%+v", approvalsCatalog.StoreHeader, version)
	}
	if got := approvalsCatalog.Approvals[0]; got.State != approvals.StateInvalidated || got.InvalidationReason == nil || *got.InvalidationReason != approvals.ReasonActivationEpochMismatch || got.ActivationEpoch != 1 {
		t.Fatalf("requested approval = %+v", got)
	}
	if got := approvalsCatalog.Approvals[1]; got.State != approvals.StateInvalidated || got.InvalidationReason == nil || *got.InvalidationReason != approvals.ReasonActivationEpochMismatch || got.ActivationEpoch != 1 {
		t.Fatalf("approved approval = %+v", got)
	}
	if got := approvalsCatalog.Approvals[2]; got.State != approvals.StateExecuted || got.InvalidationReason != nil {
		t.Fatalf("executed approval mutated = %+v", got)
	}

	owner := mustReadJSON[stage14OwnerCredential](t, filepath.Join(targetRoot, "owner-credential.json"))
	if owner.DeploymentID != version.DeploymentID || owner.ActivationEpoch != version.ActivationEpoch || owner.Generation != version.OwnerCredentialGeneration {
		t.Fatalf("owner credential = %+v version=%+v", owner, version)
	}

	for _, name := range []string{"backends.json", "messages.json", "idempotency.json", "approval-payloads.json"} {
		header := readStage14Header(t, filepath.Join(targetRoot, name))
		if header.DeploymentID != version.DeploymentID || header.ActivationEpoch != version.ActivationEpoch {
			t.Fatalf("header(%s) = %+v version=%+v", name, header, version)
		}
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "manifest.json")); !os.IsNotExist(err) {
		t.Fatalf("backup manifest was published as runtime state: %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetRoot, "events", "job.ownership.json")); !os.IsNotExist(err) {
		t.Fatalf("stale process ownership survived activation: %v", err)
	}
	artifact := mustReadJSON[map[string]any](t, filepath.Join(targetRoot, "artifacts", "job-1", "version.json"))
	if artifact["activation_epoch"] != float64(99) {
		t.Fatalf("nested artifact JSON was rewritten: %#v", artifact)
	}
	if report, err := InspectPermissions(targetRoot); err != nil || report.HasChanges() {
		t.Fatalf("restored target is not usable managed state: report=%+v err=%v", report, err)
	}
}

func TestStage14PlanDryRunDoesNotMutateOrFlush(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedManagedState(t)
	called := false
	result, err := PlanSnapshot(SnapshotOptions{
		StateRoot:  stateRoot,
		BackupRoot: backupRoot,
		Timeout:    time.Second,
		Flush: func() error {
			called = true
			return nil
		},
	})
	if err != nil {
		t.Fatalf("PlanSnapshot returned error: %v", err)
	}
	if called {
		t.Fatal("PlanSnapshot invoked Flush")
	}
	if _, err := os.Stat(filepath.Join(stateRoot, ".derby.lock")); !os.IsNotExist(err) {
		t.Fatalf("unexpected lock file after PlanSnapshot: %v", err)
	}
	if result.Root != "" || result.ManifestPath != "" {
		t.Fatalf("unexpected dry-run result: %+v", result)
	}
	if got := mustReadJSON[VersionStore](t, filepath.Join(stateRoot, "version.json")); got.ActivationEpoch != 1 {
		t.Fatalf("state root mutated during plan: %+v", got)
	}
}

func TestStage14SnapshotRefusesPendingTransactionAndPartialJournal(t *testing.T) {
	t.Parallel()

	t.Run("pending transaction", func(t *testing.T) {
		stateRoot, backupRoot := seedManagedState(t)
		if err := os.WriteFile(filepath.Join(stateRoot, "catalog-transaction.json"), []byte(`{"schema_version":"derby.catalog-transaction.v1","files":[{"name":"work.json","data":{}}]}
`), 0o600); err != nil {
			t.Fatalf("WriteFile returned error: %v", err)
		}
		_, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
		if !errors.Is(err, ErrInvalidSnapshot) || !strings.Contains(err.Error(), "catalog-transaction") {
			t.Fatalf("err = %v, want pending transaction refusal", err)
		}
	})

	t.Run("partial journal", func(t *testing.T) {
		stateRoot, backupRoot := seedManagedState(t)
		if err := os.WriteFile(filepath.Join(stateRoot, "journals", "events.ndjson"), []byte(`{"type":"ok"}
{"type":`), 0o600); err != nil {
			t.Fatalf("WriteFile returned error: %v", err)
		}
		_, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
		if !errors.Is(err, ErrInvalidSnapshot) || !strings.Contains(err.Error(), "incomplete NDJSON") {
			t.Fatalf("err = %v, want incomplete NDJSON refusal", err)
		}
	})
}

func TestStage14RestoreRollbackOnCopyAndActivationFailure(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedStage14State(t)
	snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}

	t.Run("stage copy failure", func(t *testing.T) {
		targetRoot := filepath.Join(t.TempDir(), "target")
		err := RestoreSnapshot(RestoreOptions{
			SnapshotRoot: snapshot.Root,
			TargetRoot:   targetRoot,
			Timeout:      time.Second,
			FailureInjector: func(step string) error {
				if step == "copy-file:work.json" {
					return fmt.Errorf("boom")
				}
				return nil
			},
		})
		if err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("err = %v, want injected failure", err)
		}
		assertStage14TargetClean(t, targetRoot)
		assertNoStage14RestoreTemps(t, filepath.Dir(targetRoot))
	})

	t.Run("activation failure", func(t *testing.T) {
		targetRoot := filepath.Join(t.TempDir(), "target")
		err := RestoreSnapshot(RestoreOptions{
			SnapshotRoot: snapshot.Root,
			TargetRoot:   targetRoot,
			Timeout:      time.Second,
			FailureInjector: func(step string) error {
				if step == "rename:version.json" {
					return fmt.Errorf("boom")
				}
				return nil
			},
		})
		if err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("err = %v, want injected failure", err)
		}
		assertStage14TargetClean(t, targetRoot)
		assertNoStage14RestoreTemps(t, filepath.Dir(targetRoot))
	})

	t.Run("post-publication failure", func(t *testing.T) {
		targetRoot := filepath.Join(t.TempDir(), "target")
		err := RestoreSnapshot(RestoreOptions{
			SnapshotRoot: snapshot.Root,
			TargetRoot:   targetRoot,
			Timeout:      time.Second,
			FailureInjector: func(step string) error {
				if step == "restore:finalize" {
					return fmt.Errorf("boom after atomic publish")
				}
				return nil
			},
		})
		if err == nil || !strings.Contains(err.Error(), "boom after atomic publish") {
			t.Fatalf("err = %v, want injected failure", err)
		}
		assertStage14TargetClean(t, targetRoot)
		assertNoStage14RestoreTemps(t, filepath.Dir(targetRoot))
	})
}

func TestStage14RestoreRejectsExistingEmptyTarget(t *testing.T) {
	t.Parallel()
	stateRoot, backupRoot := seedStage14State(t)
	snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatalf("Mkdir target: %v", err)
	}
	if _, err := PlanRestoreSnapshot(RestoreOptions{SnapshotRoot: snapshot.Root, TargetRoot: target}); err == nil || !strings.Contains(err.Error(), "must not exist") {
		t.Fatalf("PlanRestoreSnapshot error = %v, want absent-target refusal", err)
	}
	if err := RestoreSnapshot(RestoreOptions{SnapshotRoot: snapshot.Root, TargetRoot: target}); err == nil || !strings.Contains(err.Error(), "must not exist") {
		t.Fatalf("RestoreSnapshot error = %v, want absent-target refusal", err)
	}
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 0 {
		t.Fatalf("existing target changed: entries=%v err=%v", entries, err)
	}
}

func TestStage14RestoreRepeatsActivationCheckImmediatelyBeforePublish(t *testing.T) {
	t.Parallel()
	stateRoot, backupRoot := seedStage14State(t)
	snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	target := filepath.Join(t.TempDir(), "target")
	calls := 0
	err = RestoreSnapshot(RestoreOptions{
		SnapshotRoot: snapshot.Root,
		TargetRoot:   target,
		ActivationCheck: func() error {
			calls++
			if calls == 2 {
				return fmt.Errorf("source returned")
			}
			return nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "final activation check failed") {
		t.Fatalf("err = %v, want final activation-check failure", err)
	}
	if calls != 2 {
		t.Fatalf("activation checks = %d, want 2", calls)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("target exists after final activation-check rollback: %v", err)
	}
}

func TestStage14RestoreRejectsSymlinkedTargetLock(t *testing.T) {
	t.Parallel()
	stateRoot, backupRoot := seedStage14State(t)
	snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatalf("Mkdir target returned error: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside-lock")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatalf("WriteFile outside lock returned error: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(target, ".derby.lock")); err != nil {
		t.Fatalf("Symlink target lock returned error: %v", err)
	}
	if _, err := PlanRestoreSnapshot(RestoreOptions{SnapshotRoot: snapshot.Root, TargetRoot: target}); !errors.Is(err, ErrSymlinkEncountered) {
		t.Fatalf("PlanRestoreSnapshot error = %v, want ErrSymlinkEncountered", err)
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "outside" {
		t.Fatalf("outside lock was changed: data=%q err=%v", data, err)
	}
}

func TestStage14CorruptionSymlinkPrivateModesAndBounds(t *testing.T) {
	t.Parallel()

	stateRoot, backupRoot := seedStage14State(t)
	snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}

	t.Run("symlink refused", func(t *testing.T) {
		stateRoot2, backupRoot2 := seedStage14State(t)
		snapshot2, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot2, BackupRoot: backupRoot2, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		rogueTarget := filepath.Join(t.TempDir(), "rogue")
		if err := os.WriteFile(rogueTarget, []byte("x"), 0o600); err != nil {
			t.Fatalf("WriteFile returned error: %v", err)
		}
		if err := os.Symlink(rogueTarget, filepath.Join(snapshot2.Root, "rogue-link")); err != nil {
			t.Fatalf("Symlink returned error: %v", err)
		}
		if _, err := VerifySnapshot(snapshot2.Root); !errors.Is(err, ErrSymlinkEncountered) {
			t.Fatalf("err = %v, want %v", err, ErrSymlinkEncountered)
		}
	})

	t.Run("private modes refused", func(t *testing.T) {
		stateRoot2, backupRoot2 := seedStage14State(t)
		snapshot2, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot2, BackupRoot: backupRoot2, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		if err := os.Chmod(filepath.Join(snapshot2.Root, "work.json"), 0o644); err != nil {
			t.Fatalf("Chmod returned error: %v", err)
		}
		if _, err := VerifySnapshot(snapshot2.Root); !errors.Is(err, ErrInvalidSnapshot) {
			t.Fatalf("err = %v, want %v", err, ErrInvalidSnapshot)
		}
	})

	t.Run("bounds honored", func(t *testing.T) {
		if _, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: t.TempDir(), Timeout: time.Second, MaxFiles: 1}); err == nil {
			t.Fatal("expected MaxFiles snapshot refusal")
		}
		if _, err := PlanRestoreSnapshot(RestoreOptions{SnapshotRoot: snapshot.Root, TargetRoot: filepath.Join(t.TempDir(), "target"), Timeout: time.Second, MaxFileBytes: 1}); err == nil {
			t.Fatal("expected MaxFileBytes restore refusal")
		}
	})
}

func TestStage14RestoreConcurrentActivationAndEpochOverflow(t *testing.T) {
	t.Parallel()

	t.Run("concurrent activation refused", func(t *testing.T) {
		stateRoot, backupRoot := seedStage14State(t)
		snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		targetRoot := filepath.Join(t.TempDir(), "target")
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		firstErr := make(chan error, 1)
		go func() {
			firstErr <- RestoreSnapshot(RestoreOptions{
				SnapshotRoot: snapshot.Root,
				TargetRoot:   targetRoot,
				Timeout:      time.Second,
				FailureInjector: func(step string) error {
					if step == "hold-target-lock" {
						once.Do(func() { close(started) })
						<-release
					}
					return nil
				},
			})
		}()
		<-started
		if err := RestoreSnapshot(RestoreOptions{SnapshotRoot: snapshot.Root, TargetRoot: targetRoot, Timeout: time.Second}); !errors.Is(err, ErrStateActive) {
			t.Fatalf("err = %v, want %v", err, ErrStateActive)
		}
		close(release)
		if err := <-firstErr; err != nil {
			t.Fatalf("first restore err = %v", err)
		}
	})

	t.Run("epoch overflow", func(t *testing.T) {
		stateRoot, backupRoot := seedManagedState(t)
		version := mustReadJSON[VersionStore](t, filepath.Join(stateRoot, "version.json"))
		version.ActivationEpoch = int(^uint(0) >> 1)
		version.ActivatedAt = "2026-07-13T00:02:00Z"
		if err := WriteJSONAtomic(filepath.Join(stateRoot, "version.json"), version); err != nil {
			t.Fatalf("WriteJSONAtomic returned error: %v", err)
		}
		snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		err = RestoreSnapshot(RestoreOptions{SnapshotRoot: snapshot.Root, TargetRoot: filepath.Join(t.TempDir(), "target"), Timeout: time.Second})
		if err == nil || !strings.Contains(err.Error(), "overflow") {
			t.Fatalf("err = %v, want overflow refusal", err)
		}
	})
}

func TestStage14RestoreRejectsPreflightCorruptionAndSnapshotRaces(t *testing.T) {
	t.Parallel()

	t.Run("catalog corruption is rejected before target mutation", func(t *testing.T) {
		stateRoot, backupRoot := seedStage14State(t)
		snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		catalogPath := filepath.Join(snapshot.Root, "backends.json")
		if err := os.WriteFile(catalogPath, []byte(`{"schema_version":"derby.backends.v1"}`+"\n"), 0o600); err != nil {
			t.Fatalf("write corrupt catalog: %v", err)
		}
		manifest := mustReadJSON[SnapshotManifest](t, snapshot.ManifestPath)
		hash, _, err := stage14HashFileBounded(catalogPath, defaultMaxFileBytes)
		if err != nil {
			t.Fatalf("hash corrupt catalog: %v", err)
		}
		for index := range manifest.Files {
			if manifest.Files[index].Path == "backends.json" {
				manifest.Files[index].SHA256 = hash
			}
		}
		if err := WriteJSONAtomic(snapshot.ManifestPath, manifest); err != nil {
			t.Fatalf("rewrite manifest: %v", err)
		}
		target := filepath.Join(t.TempDir(), "target")
		if err := RestoreSnapshot(RestoreOptions{SnapshotRoot: snapshot.Root, TargetRoot: target}); !errors.Is(err, ErrInvalidSnapshot) {
			t.Fatalf("err = %v, want %v", err, ErrInvalidSnapshot)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("target mutated during preflight: %v", err)
		}
	})

	t.Run("source mutation after preflight is hash fenced", func(t *testing.T) {
		stateRoot, backupRoot := seedStage14State(t)
		snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		target := filepath.Join(t.TempDir(), "target")
		mutated := false
		err = RestoreSnapshot(RestoreOptions{
			SnapshotRoot: snapshot.Root,
			TargetRoot:   target,
			FailureInjector: func(step string) error {
				if step == "hold-target-lock" && !mutated {
					mutated = true
					return os.WriteFile(filepath.Join(snapshot.Root, "work.json"), []byte(`{"jobs":[{"unexpected":true}],"uploads":[]}`+"\n"), 0o600)
				}
				return nil
			},
		})
		if !errors.Is(err, ErrHashMismatch) {
			t.Fatalf("err = %v, want %v", err, ErrHashMismatch)
		}
		assertStage14TargetClean(t, target)
	})
}

func TestStage14CompetingPublisherWinsWithoutRollbackDeletion(t *testing.T) {
	t.Parallel()
	stateRoot, backupRoot := seedStage14State(t)
	snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	target := filepath.Join(t.TempDir(), "target")
	err = RestoreSnapshot(RestoreOptions{
		SnapshotRoot: snapshot.Root,
		TargetRoot:   target,
		FailureInjector: func(step string) error {
			if step != "restore:pre-publish" {
				return nil
			}
			if err := os.Mkdir(target, 0o700); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(target, "winner"), []byte("other restore\n"), 0o600)
		},
	})
	if err == nil || !strings.Contains(err.Error(), "atomically activate staged root") {
		t.Fatalf("err = %v, want competing publication failure", err)
	}
	data, readErr := os.ReadFile(filepath.Join(target, "winner"))
	if readErr != nil || string(data) != "other restore\n" {
		t.Fatalf("competing target changed: data=%q err=%v", data, readErr)
	}
	assertNoStage14RestoreTemps(t, filepath.Dir(target))
}

func TestStage14RollbackErrorsAndClockSkewFailSafely(t *testing.T) {
	t.Parallel()

	t.Run("rollback cleanup errors are classified", func(t *testing.T) {
		stateRoot, backupRoot := seedStage14State(t)
		snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		target := filepath.Join(t.TempDir(), "target")
		_, err = RestoreSnapshotWithResult(RestoreOptions{
			SnapshotRoot: snapshot.Root,
			TargetRoot:   target,
			FailureInjector: func(step string) error {
				switch step {
				case "copy-file:work.json":
					return fmt.Errorf("copy failed")
				case "restore:rollback":
					return fmt.Errorf("cleanup report failed")
				default:
					return nil
				}
			},
		})
		if !errors.Is(err, ErrRestoreRollback) {
			t.Fatalf("err = %v, want %v", err, ErrRestoreRollback)
		}
		assertStage14TargetClean(t, target)
	})

	t.Run("activation timestamps do not move backward", func(t *testing.T) {
		stateRoot, backupRoot := seedStage14State(t)
		snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Timeout: time.Second})
		if err != nil {
			t.Fatalf("SnapshotState returned error: %v", err)
		}
		target := filepath.Join(t.TempDir(), "target")
		if err := RestoreSnapshot(RestoreOptions{SnapshotRoot: snapshot.Root, TargetRoot: target, Now: func() time.Time { return time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC) }}); err != nil {
			t.Fatalf("RestoreSnapshot returned error: %v", err)
		}
		version := mustReadJSON[VersionStore](t, filepath.Join(target, "version.json"))
		if version.ActivatedAt <= "2026-07-13T00:00:00Z" {
			t.Fatalf("activation timestamp regressed: %s", version.ActivatedAt)
		}
	})
}

func TestStage14BackupTimeoutAbortsNoisyJobsAndUploads(t *testing.T) {
	t.Parallel()
	for _, kind := range []ActivityKind{ActivityJob, ActivityUploadPUT, ActivityArtifactWriter} {
		kind := kind
		t.Run(string(kind), func(t *testing.T) {
			stateRoot, backupRoot := seedManagedState(t)
			coordinator := NewStateCoordinator()
			lease, err := coordinator.Begin(kind)
			if err != nil {
				t.Fatalf("Begin returned error: %v", err)
			}
			defer lease.Close()
			_, err = SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot, Coordinator: coordinator, Timeout: 10 * time.Millisecond})
			if !errors.Is(err, ErrDrainTimeout) {
				t.Fatalf("err = %v, want %v", err, ErrDrainTimeout)
			}
			entries, readErr := os.ReadDir(backupRoot)
			if readErr != nil && !os.IsNotExist(readErr) {
				t.Fatalf("ReadDir backup root: %v", readErr)
			}
			if len(entries) != 0 {
				t.Fatalf("timed-out backup published output: %v", entries)
			}
			if !coordinator.Admitting() {
				t.Fatal("admission did not resume after timeout")
			}
		})
	}
}

func TestStage14SnapshotFailureCleansOnlyPreparedOutput(t *testing.T) {
	t.Parallel()
	stateRoot, _ := seedStage14State(t)
	snapshotRoot := filepath.Join(t.TempDir(), "snapshot")
	if err := os.Mkdir(snapshotRoot, 0o700); err != nil {
		t.Fatalf("Mkdir snapshot root: %v", err)
	}
	_, err := SnapshotState(SnapshotOptions{
		StateRoot:    stateRoot,
		SnapshotRoot: snapshotRoot,
		FailureInjector: func(step string) error {
			if step == "snapshot:copy:work.json" {
				return fmt.Errorf("copy failed")
			}
			return nil
		},
	})
	if err == nil {
		t.Fatal("expected injected snapshot failure")
	}
	entries, readErr := os.ReadDir(snapshotRoot)
	if readErr != nil {
		t.Fatalf("ReadDir snapshot root: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("partial snapshot entries survived rollback: %v", entries)
	}
}

func TestStage14DiskFullAndReadOnlyInjectionRollsBack(t *testing.T) {
	t.Parallel()
	stateRoot, backupRoot := seedStage14State(t)
	explicit := filepath.Join(t.TempDir(), "snapshot")
	if err := os.Mkdir(explicit, 0o700); err != nil {
		t.Fatalf("Mkdir snapshot: %v", err)
	}
	_, err := SnapshotState(SnapshotOptions{
		StateRoot:    stateRoot,
		SnapshotRoot: explicit,
		FailureInjector: func(step string) error {
			if strings.HasPrefix(step, "snapshot:copy:") {
				return syscall.ENOSPC
			}
			return nil
		},
	})
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("snapshot err = %v, want ENOSPC", err)
	}
	if entries, err := os.ReadDir(explicit); err != nil || len(entries) != 0 {
		t.Fatalf("disk-full snapshot rollback: entries=%v err=%v", entries, err)
	}

	snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	target := filepath.Join(t.TempDir(), "target")
	err = RestoreSnapshot(RestoreOptions{
		SnapshotRoot: snapshot.Root,
		TargetRoot:   target,
		FailureInjector: func(step string) error {
			if strings.HasPrefix(step, "restore:stage-copy:") {
				return os.ErrPermission
			}
			return nil
		},
	})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("restore err = %v, want permission error", err)
	}
	assertStage14TargetClean(t, target)
}

func TestStage14VerifySnapshotBoundsManifestRead(t *testing.T) {
	t.Parallel()
	stateRoot, backupRoot := seedManagedState(t)
	snapshot, err := SnapshotState(SnapshotOptions{StateRoot: stateRoot, BackupRoot: backupRoot})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	oversized := strings.Repeat(" ", int(defaultMaxManifestBytes)+1)
	if err := os.WriteFile(snapshot.ManifestPath, []byte(oversized), 0o600); err != nil {
		t.Fatalf("write oversized manifest: %v", err)
	}
	if _, err := VerifySnapshot(snapshot.Root); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("err = %v, want bounded invalid snapshot", err)
	}
}

func seedStage14State(t *testing.T) (string, string) {
	t.Helper()
	root, backup := seedManagedState(t)
	version := mustReadJSON[VersionStore](t, filepath.Join(root, "version.json"))
	header := domain.StoreHeader{SchemaVersion: BackendsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}
	if err := WriteJSONAtomic(filepath.Join(root, "backends.json"), BackendCatalog{StoreHeader: header, CapabilityRevision: 1, Backends: []runconfig.BackendAvailabilityRecord{}, Instances: []runconfig.BackendInstanceRecord{}}); err != nil {
		t.Fatalf("WriteJSONAtomic backends: %v", err)
	}
	approvalsHeader := domain.StoreHeader{SchemaVersion: ApprovalsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}
	requestSource := approvals.RequestSourceOwner
	requested := approvals.Record{ApprovalID: "apr_stage14requested01", State: approvals.StateRequested, RequestedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt, ExpiresAt: "2026-07-13T01:00:00Z", ActivationEpoch: version.ActivationEpoch, CredentialGeneration: version.OwnerCredentialGeneration, ProjectID: "demo-app", OperationKind: approvals.OperationSourceEdit, RequestSource: requestSource, Nonce: "nonce_stage14_requested_0001"}
	approved := approvals.Record{ApprovalID: "apr_stage14approved001", State: approvals.StateApproved, RequestedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt, ExpiresAt: "2026-07-13T01:00:00Z", ActivationEpoch: version.ActivationEpoch, CredentialGeneration: version.OwnerCredentialGeneration, ProjectID: "demo-app", OperationKind: approvals.OperationGitCommit, RequestSource: requestSource, Nonce: "nonce_stage14_approved__0002", HeadSHA: ptrString(strings.Repeat("a", 40))}
	executed := approvals.Record{ApprovalID: "apr_stage14executed001", State: approvals.StateExecuted, RequestedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt, ExpiresAt: "2026-07-13T01:00:00Z", ActivationEpoch: version.ActivationEpoch, CredentialGeneration: version.OwnerCredentialGeneration, ProjectID: "demo-app", OperationKind: approvals.OperationSourceEdit, RequestSource: requestSource, Nonce: "nonce_stage14_executed__003", ContentSHA256: ptrString(repeatedHex("c"))}
	if err := WriteJSONAtomic(filepath.Join(root, "approvals.json"), ApprovalCatalog{StoreHeader: approvalsHeader, OwnerCredentialGeneration: version.OwnerCredentialGeneration, Approvals: []approvals.Record{requested, approved, executed}}); err != nil {
		t.Fatalf("WriteJSONAtomic approvals: %v", err)
	}
	if err := WriteJSONAtomic(filepath.Join(root, "owner-credential.json"), stage14OwnerCredential{SchemaVersion: ownerCredentialSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, Generation: version.OwnerCredentialGeneration, TokenSHA256: repeatedHex("d"), PreviousTokenSHA256: repeatedHex("e"), UpdatedAt: version.ActivatedAt}); err != nil {
		t.Fatalf("WriteJSONAtomic owner credential: %v", err)
	}
	if err := WriteJSONAtomic(filepath.Join(root, "events", "job.ownership.json"), map[string]any{"job_id": "job_fixture"}); err != nil {
		t.Fatalf("WriteJSONAtomic ownership: %v", err)
	}
	if err := WriteJSONAtomic(filepath.Join(root, "artifacts", "job-1", "version.json"), map[string]any{"schema_version": "artifact.fixture", "deployment_id": "artifact", "activation_epoch": 99, "updated_at": "artifact"}); err != nil {
		t.Fatalf("WriteJSONAtomic nested artifact: %v", err)
	}
	for name, fixture := range map[string]struct {
		schema string
		key    string
	}{
		"messages.json":          {schema: "derby.messages.v1", key: "messages"},
		"idempotency.json":       {schema: "derby.idempotency.v1", key: "records"},
		"approval-payloads.json": {schema: "derby.approval-payloads.v1", key: "payloads"},
	} {
		if err := WriteJSONAtomic(filepath.Join(root, name), map[string]any{"schema_version": fixture.schema, "deployment_id": version.DeploymentID, "activation_epoch": version.ActivationEpoch, "updated_at": version.ActivatedAt, fixture.key: []any{}}); err != nil {
			t.Fatalf("WriteJSONAtomic %s: %v", name, err)
		}
	}
	return root, backup
}

func assertStage14TargetClean(t *testing.T, targetRoot string) {
	t.Helper()
	entries, err := os.ReadDir(targetRoot)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", targetRoot, err)
	}
	for _, entry := range entries {
		if entry.Name() != ".derby.lock" {
			t.Fatalf("unexpected target entry after rollback: %s", entry.Name())
		}
	}
}

func assertNoStage14RestoreTemps(t *testing.T, parent string) {
	t.Helper()
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", parent, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".derby-restore-") {
			t.Fatalf("staging directory leaked: %s", entry.Name())
		}
	}
}

func readStage14Header(t *testing.T, path string) stage14Header {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("Unmarshal(%s): %v", path, err)
	}
	var header stage14Header
	for key, dst := range map[string]any{
		"schema_version":   &header.SchemaVersion,
		"deployment_id":    &header.DeploymentID,
		"activation_epoch": &header.ActivationEpoch,
		"updated_at":       &header.UpdatedAt,
	} {
		value, ok := raw[key]
		if !ok {
			continue
		}
		if err := json.Unmarshal(value, dst); err != nil {
			t.Fatalf("Unmarshal(%s:%s): %v", path, key, err)
		}
	}
	return header
}

func ptrString(value string) *string {
	return &value
}
