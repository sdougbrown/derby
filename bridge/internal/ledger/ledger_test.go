package ledger

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const testProjectID = "demo-app"

func fixedNow() time.Time { return time.Date(2026, 7, 12, 22, 30, 0, 0, time.UTC) }

func testStatus(root string) Status {
	focus := "Ship Stage 6"
	return Status{ProjectID: testProjectID, State: "active", Priority: "high", SourcePath: root, Focus: &focus, NextActions: []string{"verify"}, Risks: []string{}, Blockers: []string{}, UpdatedAt: "2026-07-12T22:00:00Z"}
}

func testEntry(at, objective string) Entry {
	return Entry{ProjectID: testProjectID, OccurredAt: at, Objective: objective, Changes: []string{"changed"}, Decisions: []string{"decided"}, Verification: []string{"passed"}, Commits: []string{"abc123"}, Artifacts: []string{"report"}, NextAction: "continue"}
}

func initializedLedger(t *testing.T) (*Ledger, string, string) {
	t.Helper()
	stateRoot := t.TempDir()
	sourceRoot := filepath.Join(t.TempDir(), "source")
	if err := os.Mkdir(sourceRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	canonical, err := CanonicalRoot(sourceRoot)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := New(stateRoot, testProjectID, Options{Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Initialize(testStatus(canonical), RootHash(canonical)); err != nil {
		t.Fatal(err)
	}
	return ledger, stateRoot, canonical
}

func TestStatusDeterministicRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	status := testStatus(root)
	first, err := RenderStatus(status)
	if err != nil {
		t.Fatal(err)
	}
	second, err := RenderStatus(status)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatal("status rendering is not deterministic")
	}
	parsed, err := ParseStatus(first)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.ProjectID != status.ProjectID || parsed.SourcePath != status.SourcePath || parsed.Focus == nil || *parsed.Focus != *status.Focus {
		t.Fatalf("parsed=%+v", parsed)
	}
	if _, err := ParseStatus([]byte("# unstructured")); err == nil {
		t.Fatal("accepted unstructured status")
	}
	unknown := strings.Replace(string(first), `"state":"active"`, `"state":"active","unknown":true`, 1)
	if _, err := ParseStatus([]byte(unknown)); err == nil {
		t.Fatal("accepted unknown status field")
	}
}

func TestInitializeCreatesPrivateDeterministicState(t *testing.T) {
	ledger, stateRoot, _ := initializedLedger(t)
	for path, mode := range map[string]os.FileMode{
		filepath.Join(stateRoot, "ledger"):             0o700,
		filepath.Join(stateRoot, "ledger", "projects"): 0o700,
		ledger.Path(): 0o700,
		filepath.Join(ledger.Path(), StatusFilename):               0o600,
		filepath.Join(ledger.Path(), metadataName):                 0o600,
		filepath.Join(stateRoot, "ledger", "project-audit.ndjson"): 0o600,
	} {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Fatalf("%s mode=%04o want=%04o", path, info.Mode().Perm(), mode)
		}
	}
	refs, err := ledger.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 0 {
		t.Fatalf("refs=%v", refs)
	}
	if err := ledger.Initialize(testStatus("/tmp/other"), strings.Repeat("a", 64)); err == nil {
		t.Fatal("duplicate initialize succeeded")
	}
}

func TestAppendSameDayIsStrictAndAppendOnly(t *testing.T) {
	ledger, _, _ := initializedLedger(t)
	first := testEntry("2026-07-12T22:01:00Z", "first")
	second := testEntry("2026-07-12T22:02:00Z", "second")
	if err := ledger.Append(first); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(ledger.Path(), "2026-07-12.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(second); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(ledger.Path(), "2026-07-12.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(after), string(before)) {
		t.Fatal("second append rewrote retained bytes")
	}
	entries, markdown, err := ledger.Day("2026-07-12")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Objective != "first" || entries[1].Objective != "second" {
		t.Fatalf("entries=%+v", entries)
	}
	if markdown != string(after) {
		t.Fatal("day did not return exact markdown")
	}
	refs, err := ledger.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0].Objective != "second" || refs[0].UpdatedAt != second.OccurredAt {
		t.Fatalf("refs=%+v", refs)
	}
}

func TestConcurrentSameDayAppendAndReindex(t *testing.T) {
	ledger, stateRoot, _ := initializedLedger(t)
	const count = 20
	var wg sync.WaitGroup
	errs := make(chan error, count*2)
	for i := 0; i < count; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			at := fmt.Sprintf("2026-07-12T22:%02d:00Z", i)
			errs <- ledger.Append(testEntry(at, fmt.Sprintf("entry-%02d", i)))
		}()
	}
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := ledger.Reindex(); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	reopened, _ := New(stateRoot, testProjectID, Options{Now: fixedNow})
	entries, _, err := reopened.Day("2026-07-12")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != count {
		t.Fatalf("len=%d", len(entries))
	}
	objectives := make([]string, 0, count)
	for _, entry := range entries {
		objectives = append(objectives, entry.Objective)
	}
	sort.Strings(objectives)
	for i, value := range objectives {
		if value != fmt.Sprintf("entry-%02d", i) {
			t.Fatalf("objectives=%v", objectives)
		}
	}
	if _, err := reopened.List(); err != nil {
		t.Fatal(err)
	}
}

func TestTamperAndUnknownEntriesFailClosedUntilExplicitReindex(t *testing.T) {
	ledger, _, _ := initializedLedger(t)
	if err := ledger.Append(testEntry("2026-07-12T22:01:00Z", "first")); err != nil {
		t.Fatal(err)
	}
	metadataPath := filepath.Join(ledger.Path(), metadataName)
	var metadata Metadata
	data, err := os.ReadFile(metadataPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &metadata); err != nil {
		t.Fatal(err)
	}
	metadata.Days[0].SHA256 = strings.Repeat("f", 64)
	encoded, _ := json.Marshal(metadata)
	if err := os.WriteFile(metadataPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.List(); err == nil {
		t.Fatal("metadata tamper accepted")
	}
	if err := ledger.Reindex(); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.List(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ledger.Path(), "unexpected.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Reindex(); err == nil {
		t.Fatal("unknown entry accepted")
	}
}

func TestCorruptDayAndUnsafeModeFailClosed(t *testing.T) {
	ledger, _, _ := initializedLedger(t)
	if err := ledger.Append(testEntry("2026-07-12T22:01:00Z", "first")); err != nil {
		t.Fatal(err)
	}
	day := filepath.Join(ledger.Path(), "2026-07-12.md")
	if err := os.WriteFile(day, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ledger.Day("2026-07-12"); err == nil {
		t.Fatal("corrupt day accepted")
	}
	if err := os.Chmod(filepath.Join(ledger.Path(), StatusFilename), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Status(); err == nil {
		t.Fatal("unsafe status mode accepted")
	}
}

func TestSymlinksAreRefused(t *testing.T) {
	ledger, _, _ := initializedLedger(t)
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	day := filepath.Join(ledger.Path(), "2026-07-12.md")
	if err := os.Symlink(target, day); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(testEntry("2026-07-12T22:01:00Z", "first")); err == nil {
		t.Fatal("symlink day accepted")
	}
}

func TestStatusUpdateAndAuditSurviveRestart(t *testing.T) {
	ledger, stateRoot, root := initializedLedger(t)
	updated := testStatus(root)
	updated.State = "working"
	updated.UpdatedAt = "2026-07-12T22:02:00Z"
	if err := ledger.UpdateStatus(updated); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(testEntry("2026-07-12T22:03:00Z", "objective")); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Reindex(); err != nil {
		t.Fatal(err)
	}
	reopened, _ := New(stateRoot, testProjectID, Options{Now: fixedNow})
	got, err := reopened.Status()
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "working" {
		t.Fatalf("status=%+v", got)
	}
	audit, err := store.ReadNDJSON[AuditRecord](filepath.Join(stateRoot, "ledger", "project-audit.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if len(audit.Records) != 4 {
		t.Fatalf("audit=%+v", audit.Records)
	}
	for _, record := range audit.Records {
		if err := record.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRemoveAssociationPreservesSource(t *testing.T) {
	ledger, stateRoot, source := initializedLedger(t)
	marker := filepath.Join(source, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	tombstone, err := ledger.RemoveAssociation(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("source changed: %v", err)
	}
	if _, err := os.Stat(ledger.Path()); !os.IsNotExist(err) {
		t.Fatalf("active ledger remains: %v", err)
	}
	if info, err := os.Stat(tombstone); err != nil || !info.IsDir() {
		t.Fatalf("tombstone=%s err=%v", tombstone, err)
	}
	if err := ValidateAll(stateRoot, store.ProjectCatalog{}, store.TaskCatalog{}, store.AutomationCatalog{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(tombstone, StatusFilename), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateAll(stateRoot, store.ProjectCatalog{}, store.TaskCatalog{}, store.AutomationCatalog{}); err == nil {
		t.Fatal("unsafe archived ledger accepted")
	}
}

func TestValidateAllChecksRootsLedgersAndReferences(t *testing.T) {
	ledger, stateRoot, root := initializedLedger(t)
	_ = ledger
	header := domain.StoreHeader{SchemaVersion: store.ProjectsSchema, DeploymentID: "dep_20260712aa01bbcc", ActivationEpoch: 7, UpdatedAt: "2026-07-12T22:00:00Z"}
	catalog := store.ProjectCatalog{StoreHeader: header, Projects: []projects.ProjectRecord{{ProjectID: testProjectID, Name: "Demo", RootPath: root, RootHash: RootHash(root), CreatedAt: "2026-07-12T21:00:00Z", UpdatedAt: "2026-07-12T22:00:00Z"}}}
	tasks := store.TaskCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.TasksSchema, DeploymentID: header.DeploymentID, ActivationEpoch: 7, UpdatedAt: header.UpdatedAt}, Tasks: []projects.TaskRecord{{TaskID: "task_20260712aa01bb01", ProjectID: testProjectID, Title: "Test", State: projects.TaskStateOpen, Priority: projects.TaskPriorityHigh, CreatedAt: header.UpdatedAt, UpdatedAt: header.UpdatedAt}}}
	autos := store.AutomationCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.AutomationsSchema, DeploymentID: header.DeploymentID, ActivationEpoch: 7, UpdatedAt: header.UpdatedAt}, Automations: []projects.AutomationRecord{{AutomationID: "auto_20260712aa01bb01", ProjectID: testProjectID, Name: "Display", Mode: projects.AutomationModePaused, CreatedAt: header.UpdatedAt, UpdatedAt: header.UpdatedAt}}}
	if err := ValidateAll(stateRoot, catalog, tasks, autos); err != nil {
		t.Fatal(err)
	}
	tasks.Tasks[0].ProjectID = "missing"
	if err := ValidateAll(stateRoot, catalog, tasks, autos); err == nil {
		t.Fatal("dangling task accepted")
	}
	tasks.Tasks = nil
	catalog.Projects[0].RootHash = strings.Repeat("a", 64)
	if err := ValidateAll(stateRoot, catalog, tasks, autos); err == nil {
		t.Fatal("root hash mismatch accepted")
	}
}

func TestValidateAllEmptyCatalogAllowsAbsentLedger(t *testing.T) {
	header := domain.StoreHeader{DeploymentID: "dep_20260712aa01bbcc", ActivationEpoch: 7, UpdatedAt: "2026-07-12T22:00:00Z"}
	if err := ValidateAll(t.TempDir(), store.ProjectCatalog{StoreHeader: header}, store.TaskCatalog{StoreHeader: header}, store.AutomationCatalog{StoreHeader: header}); err != nil {
		t.Fatal(err)
	}
}

func TestValidateAllRefusesCorruptAuditTail(t *testing.T) {
	_, stateRoot, root := initializedLedger(t)
	header := domain.StoreHeader{SchemaVersion: store.ProjectsSchema, DeploymentID: "dep_20260712aa01bbcc", ActivationEpoch: 7, UpdatedAt: "2026-07-12T22:00:00Z"}
	catalog := store.ProjectCatalog{StoreHeader: header, Projects: []projects.ProjectRecord{{ProjectID: testProjectID, Name: "Demo", RootPath: root, RootHash: RootHash(root), CreatedAt: header.UpdatedAt, UpdatedAt: header.UpdatedAt}}}
	audit := filepath.Join(stateRoot, "ledger", "project-audit.ndjson")
	file, err := os.OpenFile(audit, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("{partial"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ValidateAll(stateRoot, catalog, store.TaskCatalog{}, store.AutomationCatalog{}); err == nil {
		t.Fatal("corrupt audit accepted")
	}
	recovered, err := RecoverAudit(stateRoot)
	if err != nil || !recovered {
		t.Fatalf("recovered=%v err=%v", recovered, err)
	}
	if err := ValidateAll(stateRoot, catalog, store.TaskCatalog{}, store.AutomationCatalog{}); err != nil {
		t.Fatal(err)
	}
}
