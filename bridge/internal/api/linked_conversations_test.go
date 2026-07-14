package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestLinkedForkUsesOnlyAuthoritativeSelectedContext(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, service := newRuntimeCatalogServer(t, root, fake, 2)
	source := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-fork-source-conversation")
	job := createJobForTest(t, server, source, "idem-fork-source-job-00001")
	run := waitFakeRun(t, fake, job)
	_ = run.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: "authoritative answer"})
	run.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, job, jobs.StateCompleted)
	service.mu.RLock()
	snapshot, err := service.loadSnapshot()
	service.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	sourceMessages := messagesForConversation(snapshot.Messages.Messages, source)
	if len(sourceMessages) < 2 {
		t.Fatalf("messages=%#v", sourceMessages)
	}
	selected := sourceMessages[len(sourceMessages)-2:]
	excerpt, ids := renderContext(selected)
	contextHash := hashJSON(struct {
		Mode       string   `json:"mode"`
		MessageIDs []string `json:"message_ids"`
		Excerpt    string   `json:"excerpt"`
	}{"selected_messages", ids, excerpt})
	body := map[string]any{"selection": map[string]any{"preset_id": "preset_20260712aa01c001"}, "context": map[string]any{"mode": "selected_messages", "message_ids": ids, "message_count": len(ids), "context_sha256": contextHash}}
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+source+"/forks", body, map[string]string{"Idempotency-Key": "idem-fork-create-00000001"})
	if response.Code != http.StatusCreated {
		t.Fatalf("fork=%d %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), contextHash) || !strings.Contains(response.Body.String(), "authoritative answer") {
		t.Fatalf("fork context mismatch: %s", response.Body.String())
	}
	var forked struct {
		Data struct {
			Conversation struct {
				ID string `json:"id"`
			} `json:"conversation"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &forked); err != nil {
		t.Fatal(err)
	}
	forkJob := createJobForTest(t, server, forked.Data.Conversation.ID, "idem-fork-child-job-000001")
	forkRun := waitFakeRun(t, fake, forkJob)
	if !strings.Contains(forkRun.Request().Prompt, "authoritative answer") || strings.Contains(forkRun.Request().Prompt, strings.Repeat("f", 64)) {
		t.Fatalf("fork runtime prompt = %q", forkRun.Request().Prompt)
	}
	forkRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	body["context"].(map[string]any)["context_sha256"] = strings.Repeat("f", 64)
	bad := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+source+"/forks", body, map[string]string{"Idempotency-Key": "idem-fork-create-00000002"})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("tampered fork=%d %s", bad.Code, bad.Body.String())
	}
}

func TestPromotionPreviewAndCreateRecomputeExactContext(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	version := mustReadJSON[store.VersionStore](t, filepath.Join(root, "version.json"))
	projectRoot, err := ledger.CanonicalRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rootHash := ledger.RootHash(projectRoot)
	mustWriteJSON(t, filepath.Join(root, "projects.json"), store.ProjectCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.ProjectsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Projects: []projects.ProjectRecord{{ProjectID: "demo-app", Name: "Demo", RootPath: projectRoot, RootHash: rootHash, CreatedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt}}})
	backends := mustReadJSON[store.BackendCatalog](t, filepath.Join(root, "backends.json"))
	backends.Instances[0].ProjectRootHash = rootHash
	mustWriteJSON(t, filepath.Join(root, "backends.json"), backends)
	projectLedger, _ := ledger.New(root, "demo-app")
	if err := projectLedger.Initialize(ledger.Status{ProjectID: "demo-app", State: "active", Priority: "medium", SourcePath: projectRoot, UpdatedAt: version.ActivatedAt}, rootHash); err != nil {
		t.Fatal(err)
	}
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 2)
	source := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-promotion-source-conv")
	job := createJobForTest(t, server, source, "idem-promotion-source-job1")
	run := waitFakeRun(t, fake, job)
	_ = run.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: "reviewed context"})
	run.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, job, jobs.StateCompleted)
	selection := map[string]any{"preset_id": "preset_20260712aa01c003", "project_id": "demo-app"}
	objective := "Implement the reviewed work"
	previewResponse := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+source+"/promotions/preview", map[string]any{"selection": selection, "objective": objective}, nil)
	if previewResponse.Code != http.StatusOK {
		t.Fatalf("preview=%d %s", previewResponse.Code, previewResponse.Body.String())
	}
	var preview struct {
		Data promotionPreviewView `json:"data"`
	}
	if err := json.Unmarshal(previewResponse.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Data.ContextSHA256 == "" || preview.Data.ProjectSnapshot.ProjectRootHash != rootHash {
		t.Fatalf("preview=%#v", preview.Data)
	}
	createBody := map[string]any{"selection": selection, "objective": objective, "context_sha256": preview.Data.ContextSHA256}
	created := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+source+"/promotions", createBody, map[string]string{"Idempotency-Key": "idem-promotion-create-001"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", created.Code, created.Body.String())
	}
	if !strings.Contains(created.Body.String(), preview.Data.ContextSHA256) || !strings.Contains(created.Body.String(), objective) {
		t.Fatalf("promotion=%s", created.Body.String())
	}
	createBody["context_sha256"] = strings.Repeat("e", 64)
	stale := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+source+"/promotions", createBody, map[string]string{"Idempotency-Key": "idem-promotion-create-002"})
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale=%d %s", stale.Code, stale.Body.String())
	}
	selectedPreview := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+source+"/promotions/preview", map[string]any{"selection": selection, "objective": objective, "message_ids": []string{"msg_20260712aa01bb01"}}, nil)
	if selectedPreview.Code != http.StatusBadRequest {
		t.Fatalf("selected preview=%d %s", selectedPreview.Code, selectedPreview.Body.String())
	}
}
