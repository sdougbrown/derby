package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/testutil"
)

type jsonCounter struct {
	Count int `json:"count"`
}

type ndjsonRecord struct {
	Value int `json:"value"`
}

func TestWriteJSONAtomicAndUpdateJSONUsePrivatePermissionsAndRMWLock(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "state", "counter.json")
	if err := WriteJSONAtomic(path, jsonCounter{Count: 1}); err != nil {
		t.Fatalf("WriteJSONAtomic returned error: %v", err)
	}
	if err := CheckMode(path, 0o600); err != nil {
		t.Fatalf("CheckMode returned error: %v", err)
	}

	var wg sync.WaitGroup
	for range 25 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := UpdateJSON(path, jsonCounter{}, func(counter *jsonCounter) error {
				counter.Count++
				return nil
			}); err != nil {
				t.Errorf("UpdateJSON returned error: %v", err)
			}
		}()
	}
	wg.Wait()

	counter, err := ReadJSON[jsonCounter](path)
	if err != nil {
		t.Fatalf("ReadJSON returned error: %v", err)
	}
	if counter.Count != 26 {
		t.Fatalf("count = %d, want 26", counter.Count)
	}
}

func TestAppendNDJSONRecoversPartialFinalLineAndRepairsFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "events.ndjson")
	if err := os.WriteFile(path, []byte("{\"value\":1}\n{\"value\":2}\n{\"value\":"), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	result, err := RecoverNDJSON[ndjsonRecord](path)
	if err != nil {
		t.Fatalf("RecoverNDJSON returned error: %v", err)
	}
	if !result.Recovered {
		t.Fatal("expected recovery to report a repaired partial line")
	}
	if len(result.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(result.Records))
	}
	if err := AppendNDJSON(path, ndjsonRecord{Value: 3}); err != nil {
		t.Fatalf("AppendNDJSON returned error: %v", err)
	}
	loaded, err := ReadNDJSON[ndjsonRecord](path)
	if err != nil {
		t.Fatalf("ReadNDJSON returned error: %v", err)
	}
	if loaded.Recovered {
		t.Fatal("expected repaired file to load cleanly")
	}
	if got := []int{loaded.Records[0].Value, loaded.Records[1].Value, loaded.Records[2].Value}; got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("records = %#v", loaded.Records)
	}
	if err := CheckMode(path, 0o600); err != nil {
		t.Fatalf("CheckMode returned error: %v", err)
	}
}

func TestAppendValidatedNDJSONPreservesInodeAndRefusesPartialTail(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "journal.ndjson")
	if err := WriteNDJSONAtomic(path, []ndjsonRecord{{Value: 1}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := AppendValidatedNDJSON(path, ndjsonRecord{Value: 2}); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("validated append rewrote retained history")
	}
	if err := os.WriteFile(path, []byte("{\"value\":1}\n{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AppendValidatedNDJSON(path, ndjsonRecord{Value: 3}); !errors.Is(err, ErrNDJSONCorrupt) {
		t.Fatalf("expected partial-tail refusal, got %v", err)
	}
}

func TestReadNDJSONFailsClosedOnCorruption(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "events.ndjson")
	if err := os.WriteFile(path, []byte("{\"value\":1}\nnot-json\n"), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	_, err := ReadNDJSON[ndjsonRecord](path)
	if !errors.Is(err, ErrNDJSONCorrupt) {
		t.Fatalf("err = %v", err)
	}
}

func TestAcquireStateRootLockRejectsSymlinkedLockFile(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("Mkdir returned error: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside-lock")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".derby.lock")); err != nil {
		t.Fatalf("Symlink returned error: %v", err)
	}
	if _, err := AcquireStateRootLock(root); err == nil {
		t.Fatal("AcquireStateRootLock accepted a symlinked lock file")
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "outside" {
		t.Fatalf("outside lock was changed: data=%q err=%v", data, err)
	}
}

func TestAcquireStateRootLockRejectsSecondLock(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "state")
	first, err := AcquireStateRootLock(root)
	if err != nil {
		t.Fatalf("AcquireStateRootLock returned error: %v", err)
	}
	defer first.Close()
	second, err := AcquireStateRootLock(root)
	if second != nil {
		defer second.Close()
	}
	if !errors.Is(err, ErrLockHeld) {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckModeAndRepairMode(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	if err := CheckMode(path, 0o600); err == nil {
		t.Fatal("expected permission mismatch")
	}
	if err := RepairMode(path, 0o600); err != nil {
		t.Fatalf("RepairMode returned error: %v", err)
	}
}

func TestValidateStartupCatalogs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	paths := StartupCatalogPaths{
		Version:       copyFixture(t, root, "version.json", "contracts/fixtures/stores/v1/version.valid.json"),
		Backends:      copyFixture(t, root, "backends.json", "contracts/fixtures/stores/v1/backends.valid.json"),
		RunPresets:    copyFixture(t, root, "run-presets.json", "contracts/fixtures/stores/v1/run-presets.valid.json"),
		Conversations: copyFixture(t, root, "conversations.json", "contracts/fixtures/stores/v1/conversations.valid.json"),
		Work:          copyFixture(t, root, "work.json", "contracts/fixtures/stores/v1/work.valid.json"),
		Projects:      copyFixture(t, root, "projects.json", "contracts/fixtures/stores/v1/projects.valid.json"),
		Tasks:         copyFixture(t, root, "tasks.json", "contracts/fixtures/stores/v1/tasks.valid.json"),
		Automations:   copyFixture(t, root, "automations.json", "contracts/fixtures/stores/v1/automations.valid.json"),
		Approvals:     copyFixture(t, root, "approvals.json", "contracts/fixtures/stores/v1/approvals.valid.json"),
	}
	if err := ValidateStartupCatalogs(paths); err != nil {
		t.Fatalf("ValidateStartupCatalogs returned error: %v", err)
	}

	copyFixture(t, root, "projects.json", "contracts/fixtures/stores/v1/projects.refuse-relative-root.json")
	if err := ValidateStartupCatalogs(paths); err == nil {
		t.Fatal("expected invalid catalog to fail startup validation")
	}
}

func copyFixture(t *testing.T, root, name, fixture string) string {
	t.Helper()
	path := filepath.Join(root, name)
	data, err := os.ReadFile(filepath.Join(testutil.RepoRoot(t), fixture))
	if err != nil {
		t.Fatalf("ReadFile returned error: %v", err)
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("Unmarshal returned error: %v", err)
	}
	formatted, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("Marshal returned error: %v", err)
	}
	if err := os.WriteFile(path, append(formatted, '\n'), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	return path
}
