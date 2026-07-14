package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/lifecycle"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func seedStage6ProjectState(t *testing.T) (string, projects.ProjectRecord) {
	t.Helper()
	root := seedCatalogState(t, seedOptions{})
	project := seedRegisteredProject(t, root)
	version := mustReadJSON[store.VersionStore](t, filepath.Join(root, "version.json"))
	header := domain.StoreHeader{DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}
	mustWriteJSON(t, filepath.Join(root, "tasks.json"), store.TaskCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.TasksSchema, DeploymentID: header.DeploymentID, ActivationEpoch: header.ActivationEpoch, UpdatedAt: header.UpdatedAt}, Tasks: []projects.TaskRecord{
		{TaskID: "task_20260712aa01bb02", ProjectID: project.ProjectID, Title: "Second", State: projects.TaskStateDone, Priority: projects.TaskPriorityLow, CreatedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt},
		{TaskID: "task_20260712aa01bb01", ProjectID: project.ProjectID, Title: "First", State: projects.TaskStateOpen, Priority: projects.TaskPriorityHigh, CreatedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt},
	}})
	mustWriteJSON(t, filepath.Join(root, "automations.json"), store.AutomationCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.AutomationsSchema, DeploymentID: header.DeploymentID, ActivationEpoch: header.ActivationEpoch, UpdatedAt: header.UpdatedAt}, Automations: []projects.AutomationRecord{{AutomationID: "auto_20260712aa01bb01", ProjectID: project.ProjectID, Name: "Daily summary", Mode: projects.AutomationModePaused, CreatedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt}}})
	projectLedger, _ := ledger.New(root, project.ProjectID, ledger.Options{Now: func() time.Time { return time.Date(2026, 7, 12, 23, 0, 0, 0, time.UTC) }})
	if err := projectLedger.Append(ledger.Entry{ProjectID: project.ProjectID, OccurredAt: "2026-07-12T22:10:00Z", Objective: "First objective", Changes: []string{"one"}}); err != nil {
		t.Fatal(err)
	}
	if err := projectLedger.Append(ledger.Entry{ProjectID: project.ProjectID, OccurredAt: "2026-07-12T22:20:00Z", Objective: "Latest objective", Verification: []string{"green"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return root, project
}

func TestProjectReadRoutesMatchFrozenShapes(t *testing.T) {
	t.Parallel()
	root, project := seedStage6ProjectState(t)
	server, _ := newCatalogTestServer(t, root, nil)

	unauth := jsonRequest(t, server, false, http.MethodGet, "/api/v1/projects", nil, nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth=%d", unauth.Code)
	}

	list := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects?page_size=1", nil, nil)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"source_path_display"`) {
		t.Fatalf("list=%d %s", list.Code, list.Body.String())
	}
	detail := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID, nil, nil)
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `"source_path_display"`) {
		t.Fatalf("detail=%d %s", detail.Code, detail.Body.String())
	}
	status := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/status", nil, nil)
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"priority":"medium"`) {
		t.Fatalf("status=%d %s", status.Code, status.Body.String())
	}
	refs := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/ledger", nil, nil)
	if refs.Code != http.StatusOK || !strings.Contains(refs.Body.String(), `"objective":"Latest objective"`) {
		t.Fatalf("refs=%d %s", refs.Code, refs.Body.String())
	}
	day := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/ledger/2026-07-12", nil, nil)
	if day.Code != http.StatusOK || !strings.Contains(day.Body.String(), "First objective") || !strings.Contains(day.Body.String(), "Latest objective") {
		t.Fatalf("day=%d %s", day.Code, day.Body.String())
	}
	tasks := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/tasks?page_size=1", nil, nil)
	if tasks.Code != http.StatusOK || !strings.Contains(tasks.Body.String(), `"title":"First"`) || !strings.Contains(tasks.Body.String(), "next_page_token") {
		t.Fatalf("tasks=%d %s", tasks.Code, tasks.Body.String())
	}
	automations := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/automations", nil, nil)
	if automations.Code != http.StatusOK || !strings.Contains(automations.Body.String(), `"mode":"display_only"`) || !strings.Contains(automations.Body.String(), `"status":"paused"`) {
		t.Fatalf("autos=%d %s", automations.Code, automations.Body.String())
	}
	for _, path := range []string{"/api/v1/projects/missing", "/api/v1/projects/missing/status", "/api/v1/projects/missing/ledger", "/api/v1/projects/missing/tasks", "/api/v1/projects/missing/automations", "/api/v1/projects/" + project.ProjectID + "/ledger/2026-07-11"} {
		response := authedJSONRequest(t, server, http.MethodGet, path, nil, nil)
		if response.Code != http.StatusNotFound {
			t.Fatalf("%s=%d %s", path, response.Code, response.Body.String())
		}
	}
	badPage := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects?page_token=bad", nil, nil)
	if badPage.Code != http.StatusBadRequest {
		t.Fatalf("bad page=%d", badPage.Code)
	}
}

func TestProjectStartupCrossReferencesAndLedgerSafetyFailClosed(t *testing.T) {
	t.Parallel()
	t.Run("dangling task", func(t *testing.T) {
		root := seedCatalogState(t, seedOptions{})
		version := mustReadJSON[store.VersionStore](t, filepath.Join(root, "version.json"))
		mustWriteJSON(t, filepath.Join(root, "tasks.json"), store.TaskCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.TasksSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Tasks: []projects.TaskRecord{{TaskID: "task_20260712aa01bb01", ProjectID: "missing", Title: "dangling", State: projects.TaskStateOpen, Priority: projects.TaskPriorityHigh, CreatedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt}}})
		cfg, _ := config.Default(filepath.Join(t.TempDir(), "home"))
		cfg.Roots.StateRoot = root
		if err := os.Chmod(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Token: testToken}); err == nil || !strings.Contains(err.Error(), "unknown project") {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("stale backend project binding", func(t *testing.T) {
		root, _ := seedStage6ProjectState(t)
		backends := mustReadJSON[store.BackendCatalog](t, filepath.Join(root, "backends.json"))
		backends.Instances[0].ProjectRootHash = strings.Repeat("0", 64)
		mustWriteJSON(t, filepath.Join(root, "backends.json"), backends)
		cfg, _ := config.Default(filepath.Join(t.TempDir(), "home"))
		cfg.Roots.StateRoot = root
		if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Token: testToken}); err == nil || !strings.Contains(err.Error(), "invalid project binding") {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("unsafe status", func(t *testing.T) {
		root, project := seedStage6ProjectState(t)
		if err := os.Chmod(filepath.Join(root, "ledger", "projects", project.ProjectID, ledger.StatusFilename), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, _ := config.Default(filepath.Join(t.TempDir(), "home"))
		cfg.Roots.StateRoot = root
		if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Token: testToken}); err == nil {
			t.Fatal("unsafe ledger served")
		}
	})
}

func TestProjectLedgerCorruptionDegradesHealthAfterStartup(t *testing.T) {
	root, project := seedStage6ProjectState(t)
	_, service := newCatalogTestServer(t, root, nil)
	if err := os.Chmod(filepath.Join(root, "ledger", "projects", project.ProjectID, ledger.StatusFilename), 0o644); err != nil {
		t.Fatal(err)
	}
	status, apiErr := service.Health(context.Background())
	if apiErr == nil || !status.Degraded || status.StoreReady {
		t.Fatalf("status=%+v err=%v", status, apiErr)
	}
}

func TestProjectJobPersistsAndLaunchesExactContextAndRetryRefreshes(t *testing.T) {
	root, project := seedStage6ProjectState(t)
	fake := derbyruntime.NewFakeRuntime()
	instances := &fakeManagedInstances{record: lifecycle.InstanceRecord{InstanceID: "bki_20260712aa01bb01", ProjectID: project.ProjectID, ProjectRoot: project.RootPath, ProjectRootHash: project.RootHash, ServerURL: "http://127.0.0.1:47831"}}
	server, service := newRuntimeCatalogServerWithInstances(t, root, fake, instances, 1)
	blockerConversation := createConversationForTest(t, server, presetPiChat, nil, "stage6-context-blocker-conversation")
	blockerJob := createJobForTest(t, server, blockerConversation, "stage6-context-blocker-job")
	blockerRun := waitFakeRun(t, fake, blockerJob)
	projectID := project.ProjectID
	conversation := createConversationForTest(t, server, presetOpenCodeExec, &projectID, "stage6-context-conversation")
	jobID := createJobForTest(t, server, conversation, "stage6-context-job-0001")
	messages := mustReadJSON[messageCatalog](t, service.Paths().Messages)
	stored, ok := findProjectContextMessage(messages.Messages, jobID)
	if !ok || stored.Text == nil {
		t.Fatal("context message missing")
	}
	if err := validateProjectContextText(*stored.Text); err != nil {
		t.Fatal(err)
	}
	projectLedger, _ := ledger.New(root, projectID)
	status, err := projectLedger.Status()
	if err != nil {
		t.Fatal(err)
	}
	focus := "Changed after first submission"
	status.Focus = &focus
	status.UpdatedAt = "2026-07-12T23:10:00Z"
	if err := projectLedger.UpdateStatus(status); err != nil {
		t.Fatal(err)
	}
	blockerRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, blockerJob, jobs.StateCompleted)
	run := waitFakeRun(t, fake, jobID)
	if !strings.Contains(run.Request().Prompt, *stored.Text) || !strings.Contains(run.Request().Prompt, "test prompt") || strings.Contains(run.Request().Prompt, focus) {
		t.Fatalf("runtime prompt did not preserve queued context: %q", run.Request().Prompt)
	}
	run.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, jobID, jobs.StateCompleted)

	retry := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+jobID+"/retry", nil, map[string]string{"Idempotency-Key": "stage6-context-retry-001"})
	if retry.Code != http.StatusAccepted {
		t.Fatalf("retry=%d %s", retry.Code, retry.Body.String())
	}
	var payload struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(retry.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	retryRun := waitFakeRun(t, fake, payload.Data.ID)
	if !strings.Contains(retryRun.Request().Prompt, focus) {
		t.Fatalf("retry context stale: %q", retryRun.Request().Prompt)
	}
	updatedMessages := mustReadJSON[messageCatalog](t, service.Paths().Messages)
	retryContext, ok := findProjectContextMessage(updatedMessages.Messages, payload.Data.ID)
	if !ok || retryContext.Text == nil || *retryContext.Text == *stored.Text {
		t.Fatal("retry did not persist fresh context")
	}
	retryRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	_ = server.Shutdown(context.Background())
}

func TestParseGitStatus(t *testing.T) {
	parsed, err := parseGitStatus("# branch.oid 0123456789abcdef0123456789abcdef01234567\n# branch.head main\n1 .M N... 100644 100644 100644 abc abc file.go\n? new.go\n")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.HeadSHA == "" || parsed.Branch != "main" || !parsed.Dirty {
		t.Fatalf("parsed=%+v", parsed)
	}
	if _, err := parseGitStatus("unexpected\n"); err == nil {
		t.Fatal("unknown git record accepted")
	}
}

func TestGitContextUsesSanitizedApprovedRunner(t *testing.T) {
	gitExecutable, err := fixedGitExecutable()
	if err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	if output, err := exec.Command(gitExecutable, "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, output)
	}
	marker := filepath.Join(root, "fsmonitor-ran")
	if output, err := exec.Command(gitExecutable, "-C", root, "config", "core.fsmonitor", "touch "+marker).CombinedOutput(); err != nil {
		t.Fatalf("git config: %v %s", err, output)
	}
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("dirty"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateRoot := t.TempDir()
	if err := os.Chmod(stateRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	snapshot, err := snapshotGitState(root, stateRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.Repository || !snapshot.Dirty {
		t.Fatalf("snapshot=%+v", snapshot)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("configured fsmonitor executed: %v", err)
	}
}
