package api

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestStage14RestoredCatalogRootBootstrapsAndServes(t *testing.T) {
	t.Parallel()
	sourceRoot := seedCatalogState(t, seedOptions{})
	if err := os.Chmod(sourceRoot, 0o700); err != nil {
		t.Fatalf("Chmod source root: %v", err)
	}
	backupRoot := filepath.Join(t.TempDir(), "backups")
	snapshot, err := store.SnapshotState(store.SnapshotOptions{StateRoot: sourceRoot, BackupRoot: backupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("SnapshotState returned error: %v", err)
	}
	targetRoot := filepath.Join(t.TempDir(), "restored")
	if err := store.RestoreSnapshot(store.RestoreOptions{SnapshotRoot: snapshot.Root, TargetRoot: targetRoot, Timeout: time.Second}); err != nil {
		t.Fatalf("RestoreSnapshot returned error: %v", err)
	}

	server, _ := newCatalogTestServer(t, targetRoot, nil)
	response := authedJSONRequest(t, server, http.MethodGet, "/api/v1/system", nil, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("restored server status = %d body=%s", response.Code, response.Body.String())
	}
	version := mustReadJSON[store.VersionStore](t, filepath.Join(targetRoot, "version.json"))
	if version.ActivationEpoch != snapshot.Manifest.ActivationEpoch+1 {
		t.Fatalf("target activation epoch = %d, want %d", version.ActivationEpoch, snapshot.Manifest.ActivationEpoch+1)
	}
}
