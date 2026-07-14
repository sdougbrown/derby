package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestProjectAdminRegistrationLedgerTasksRestartAndRemoval(t *testing.T) {
	t.Parallel()
	root := seedCatalogState(t, seedOptions{})
	home := t.TempDir()
	workspace := filepath.Join(home, "Code")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(workspace, "Demo")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(source, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = root
	cfg.Roots.WorkspaceRoot = workspace
	now := func() time.Time { return time.Date(2026, 7, 12, 22, 0, 0, 0, time.UTC) }
	service, err := NewCatalogService(CatalogOptions{Config: cfg, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.RecoverPendingCatalogTransaction(); err != nil {
		t.Fatal(err)
	}
	record, err := service.RegisterProject("demo-app", source, "Demo App")
	if err != nil {
		t.Fatal(err)
	}
	if record.RootPath == source && strings.Contains(source, "..") {
		t.Fatal("root was not canonicalized")
	}
	if _, err := service.RegisterProject("Demo-App", source, "duplicate"); err == nil {
		t.Fatal("case-normalized slug accepted")
	}
	other := filepath.Join(workspace, "alias")
	if err := os.Symlink(source, other); err != nil {
		t.Fatal(err)
	}
	if _, err := service.RegisterProject("other", other, "duplicate root"); err == nil {
		t.Fatal("duplicate canonical root accepted")
	}
	status, err := service.SetProjectStatus(record.ProjectID, ProjectStatusInput{SchemaVersion: ProjectStatusInputSchema, State: "working", Priority: "high", UpdatedAt: "2026-07-12T22:10:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "working" {
		t.Fatalf("status=%+v", status)
	}
	if _, err := service.AppendProjectLedger(record.ProjectID, LedgerAppendInput{SchemaVersion: LedgerAppendInputSchema, OccurredAt: "2026-07-12T22:11:00Z", Objective: "Implement Stage 6"}); err != nil {
		t.Fatal(err)
	}
	taskInput := TaskInput{SchemaVersion: TaskInputSchema, TaskID: "task_20260712aa01bb01", ProjectID: record.ProjectID, Title: "Verify", State: projects.TaskStateOpen, Priority: projects.TaskPriorityHigh, CreatedAt: "2026-07-12T22:12:00Z", UpdatedAt: "2026-07-12T22:12:00Z"}
	if _, err := service.PutTask(taskInput); err != nil {
		t.Fatal(err)
	}
	taskInput.Title = "Verify restart"
	taskInput.UpdatedAt = "2026-07-12T22:13:00Z"
	updated, err := service.PutTask(taskInput)
	if err != nil {
		t.Fatal(err)
	}
	if updated.CreatedAt != "2026-07-12T22:12:00Z" {
		t.Fatalf("created_at changed: %+v", updated)
	}

	reopened, err := NewCatalogService(CatalogOptions{Config: cfg, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.ValidateProjectState(); err != nil {
		t.Fatal(err)
	}
	registered, err := reopened.RegisteredProjects()
	if err != nil || len(registered) != 1 {
		t.Fatalf("projects=%+v err=%v", registered, err)
	}
	tasks, err := reopened.Tasks()
	if err != nil || len(tasks) != 1 || tasks[0].Title != "Verify restart" {
		t.Fatalf("tasks=%+v err=%v", tasks, err)
	}
	removed, err := reopened.RemoveRegisteredProject(record.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if removed.ProjectID != record.ProjectID {
		t.Fatalf("removed=%+v", removed)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "keep" {
		t.Fatalf("source changed data=%q err=%v", data, err)
	}
	if projectsAfter, _ := reopened.RegisteredProjects(); len(projectsAfter) != 0 {
		t.Fatalf("projects=%+v", projectsAfter)
	}
	if tasksAfter, _ := reopened.Tasks(); len(tasksAfter) != 0 {
		t.Fatalf("tasks=%+v", tasksAfter)
	}
	if err := reopened.ValidateProjectState(); err != nil {
		t.Fatal(err)
	}
}

func TestProjectAdminExplicitlyRecoversInterruptedAddAndRemove(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	home := t.TempDir()
	workspace := filepath.Join(home, "Code")
	source := filepath.Join(workspace, "Demo")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot, cfg.Roots.WorkspaceRoot = root, workspace
	now := func() time.Time { return time.Date(2026, 7, 12, 22, 0, 0, 0, time.UTC) }
	canonicalSource, err := ledger.CanonicalRoot(source)
	if err != nil {
		t.Fatal(err)
	}
	orphan, _ := ledger.New(root, "demo-app", ledger.Options{Now: now})
	if err := orphan.Initialize(ledger.Status{ProjectID: "demo-app", State: "active", Priority: "medium", SourcePath: canonicalSource, NextActions: []string{}, Risks: []string{}, Blockers: []string{}, UpdatedAt: now().Format(time.RFC3339)}, ledger.RootHash(canonicalSource)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(root, "ledger", "project-audit.ndjson"), filepath.Join(orphan.Path(), "metadata.json")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	service, err := NewCatalogService(CatalogOptions{Config: cfg, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	record, err := service.RegisterProject("demo-app", source, "Demo")
	if err != nil {
		t.Fatal(err)
	}
	catalog := mustReadJSON[store.ProjectCatalog](t, service.Paths().Projects)
	catalog.Projects = []projects.ProjectRecord{}
	mustWriteJSON(t, service.Paths().Projects, catalog)
	backends := mustReadJSON[store.BackendCatalog](t, service.Paths().Backends)
	backends.Instances = nil
	mustWriteJSON(t, service.Paths().Backends, backends)
	if _, err := service.RemoveRegisteredProject(record.ProjectID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(orphan.Path()); !os.IsNotExist(err) {
		t.Fatalf("orphan ledger remains: %v", err)
	}
}

func TestAdminInputLoadersAreBoundedStrictAndRejectSymlinks(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "status.json")
	if err := os.WriteFile(path, []byte(`{"schema_version":"derby.project-status-input.v1","state":"active","priority":"medium","updated_at":"2026-07-12T22:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProjectStatusInput(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"schema_version":"derby.project-status-input.v1","state":"active","priority":"medium","updated_at":"2026-07-12T22:00:00Z","unknown":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProjectStatusInput(path); err == nil {
		t.Fatal("unknown field accepted")
	}
	target := filepath.Join(t.TempDir(), "target.json")
	if err := os.WriteFile(target, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProjectStatusInput(link); err == nil {
		t.Fatal("symlink input accepted")
	}
}
