package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/approvals"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func clearStage8Approvals(t *testing.T, root string) {
	t.Helper()
	version := mustReadJSON[store.VersionStore](t, filepath.Join(root, "version.json"))
	mustWriteJSON(t, filepath.Join(root, "approvals.json"), store.ApprovalCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.ApprovalsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, OwnerCredentialGeneration: 4, Approvals: []approvals.Record{}})
}
func shaText(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func decodeApprovalResponse(t *testing.T, body []byte) approvalView {
	t.Helper()
	var envelope struct {
		Data approvalView `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

func TestOwnerDirectSourceEditIsOptimisticAuditedAndIdempotent(t *testing.T) {
	root, project := seedStage7Repository(t)
	clearStage8Approvals(t, root)
	path := filepath.Join(project.RootPath, "README.md")
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	server, _ := newCatalogTestServer(t, root, nil)
	endpoint := "/api/v1/projects/" + project.ProjectID + "/source/file"
	request := map[string]any{"path": "README.md", "original_sha256": shaText("# Demo\nsearch needle\n"), "new_text": "# Updated\n"}
	headers := map[string]string{"Idempotency-Key": "stage8-direct-edit-0001"}
	response := authedJSONRequest(t, server, http.MethodPatch, endpoint, request, headers)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"audit_record_id":"audit_`) {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "# Updated\n" {
		t.Fatalf("data=%q err=%v", data, err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("mode=%o", info.Mode().Perm())
	}
	var editEnvelope struct {
		Data sourceEditResultView `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &editEnvelope); err != nil {
		t.Fatal(err)
	}
	projectLedger, _ := ledger.New(root, project.ProjectID)
	refs, err := projectLedger.List()
	if err != nil || len(refs) == 0 {
		t.Fatalf("refs=%v err=%v", refs, err)
	}
	entries, _, err := projectLedger.Day(refs[len(refs)-1].Date)
	if err != nil {
		t.Fatal(err)
	}
	foundAudit := false
	for _, entry := range entries {
		for _, artifact := range entry.Artifacts {
			if artifact == editEnvelope.Data.AuditRecordID {
				foundAudit = true
			}
		}
	}
	if !foundAudit {
		t.Fatal("source edit audit missing from ledger")
	}
	replay := authedJSONRequest(t, server, http.MethodPatch, endpoint, request, headers)
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay=%d %s", replay.Code, replay.Body.String())
	}
	conflictRequest := map[string]any{"path": "README.md", "original_sha256": request["original_sha256"], "new_text": "different"}
	if conflict := authedJSONRequest(t, server, http.MethodPatch, endpoint, conflictRequest, headers); conflict.Code != http.StatusConflict {
		t.Fatalf("conflict=%d %s", conflict.Code, conflict.Body.String())
	}
	stale := authedJSONRequest(t, server, http.MethodPatch, endpoint, request, map[string]string{"Idempotency-Key": "stage8-direct-edit-0002"})
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "stale_content") {
		t.Fatalf("stale=%d %s", stale.Code, stale.Body.String())
	}
}

func TestSourceApprovalRequiresApproveThenExplicitExecute(t *testing.T) {
	root, project := seedStage7Repository(t)
	clearStage8Approvals(t, root)
	server, _ := newCatalogTestServer(t, root, nil)
	original := "# Demo\nsearch needle\n"
	createBody := map[string]any{"operation_kind": "source_edit", "project_id": project.ProjectID, "path": "README.md", "original_sha256": shaText(original), "new_text": "approved edit\n", "context": map[string]any{"request_source": "owner"}}
	created := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/requests", createBody, map[string]string{"Idempotency-Key": "stage8-source-approval-create"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", created.Code, created.Body.String())
	}
	approval := decodeApprovalResponse(t, created.Body.Bytes())
	if replayCreate := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/requests", createBody, map[string]string{"Idempotency-Key": "stage8-source-approval-create"}); replayCreate.Code != http.StatusCreated || replayCreate.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("create replay=%d", replayCreate.Code)
	}
	if got := authedJSONRequest(t, server, http.MethodGet, "/api/v1/approvals/"+approval.ID, nil, nil); got.Code != http.StatusOK {
		t.Fatalf("get=%d %s", got.Code, got.Body.String())
	}
	if list := authedJSONRequest(t, server, http.MethodGet, "/api/v1/approvals?state=requested", nil, nil); list.Code != http.StatusOK || !strings.Contains(list.Body.String(), approval.ID) {
		t.Fatalf("list=%d %s", list.Code, list.Body.String())
	}
	if bad := authedJSONRequest(t, server, http.MethodGet, "/api/v1/approvals?state=bad", nil, nil); bad.Code != http.StatusBadRequest {
		t.Fatalf("bad state=%d", bad.Code)
	}
	if missing := authedJSONRequest(t, server, http.MethodGet, "/api/v1/approvals/apr_aaaaaaaaaaaaaaaa", nil, nil); missing.Code != http.StatusNotFound {
		t.Fatalf("missing=%d", missing.Code)
	}
	if unauth := jsonRequest(t, server, false, http.MethodGet, "/api/v1/approvals", nil, nil); unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth=%d", unauth.Code)
	}
	approve := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+approval.ID+"/approve", nil, map[string]string{"Idempotency-Key": "stage8-source-approve"})
	if approve.Code != http.StatusOK || !strings.Contains(approve.Body.String(), `"state":"approved"`) {
		t.Fatalf("approve=%d %s", approve.Code, approve.Body.String())
	}
	if again := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+approval.ID+"/approve", nil, map[string]string{"Idempotency-Key": "stage8-source-approve-again"}); again.Code != http.StatusOK {
		t.Fatalf("approve again=%d %s", again.Code, again.Body.String())
	}
	if data, _ := os.ReadFile(filepath.Join(project.RootPath, "README.md")); string(data) != original {
		t.Fatal("approve executed mutation")
	}
	wrong := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+approval.ID+"/execute", map[string]any{"execute_nonce": "nonce_0000000000000000"}, map[string]string{"Idempotency-Key": "stage8-source-execute-wrong"})
	if wrong.Code != http.StatusConflict {
		t.Fatalf("wrong=%d %s", wrong.Code, wrong.Body.String())
	}
	executeBody := map[string]any{"execute_nonce": approval.ExecuteNonce}
	executeHeaders := map[string]string{"Idempotency-Key": "stage8-source-execute"}
	executed := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+approval.ID+"/execute", executeBody, executeHeaders)
	if executed.Code != http.StatusOK || !strings.Contains(executed.Body.String(), `"state":"executed"`) {
		t.Fatalf("execute=%d %s", executed.Code, executed.Body.String())
	}
	if data, _ := os.ReadFile(filepath.Join(project.RootPath, "README.md")); string(data) != "approved edit\n" {
		t.Fatalf("data=%q", data)
	}
	replay := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+approval.ID+"/execute", executeBody, executeHeaders)
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay=%d", replay.Code)
	}
	consumed := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+approval.ID+"/execute", executeBody, map[string]string{"Idempotency-Key": "stage8-source-execute-again"})
	if consumed.Code != http.StatusUnprocessableEntity || !strings.Contains(consumed.Body.String(), "approval_consumed") {
		t.Fatalf("consumed=%d %s", consumed.Code, consumed.Body.String())
	}
}

func TestApprovalRejectAndStaleContentMakeNoMutation(t *testing.T) {
	root, project := seedStage7Repository(t)
	clearStage8Approvals(t, root)
	server, _ := newCatalogTestServer(t, root, nil)
	create := func(key, newText string) approvalView {
		body := map[string]any{"operation_kind": "source_edit", "project_id": project.ProjectID, "path": "README.md", "original_sha256": shaText("# Demo\nsearch needle\n"), "new_text": newText, "context": map[string]any{"request_source": "owner"}}
		response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/requests", body, map[string]string{"Idempotency-Key": key})
		if response.Code != http.StatusCreated {
			t.Fatalf("create=%d %s", response.Code, response.Body.String())
		}
		return decodeApprovalResponse(t, response.Body.Bytes())
	}
	rejected := create("stage8-reject-create", "rejected\n")
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+rejected.ID+"/reject", nil, map[string]string{"Idempotency-Key": "stage8-reject"})
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"state":"rejected"`) {
		t.Fatalf("reject=%d %s", response.Code, response.Body.String())
	}
	execute := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+rejected.ID+"/execute", map[string]any{"execute_nonce": rejected.ExecuteNonce}, map[string]string{"Idempotency-Key": "stage8-reject-execute"})
	if execute.Code != http.StatusConflict {
		t.Fatalf("execute=%d", execute.Code)
	}
	stale := create("stage8-stale-create", "stale\n")
	if err := os.WriteFile(filepath.Join(project.RootPath, "README.md"), []byte("external\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	approve := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+stale.ID+"/approve", nil, map[string]string{"Idempotency-Key": "stage8-stale-approve"})
	if approve.Code != http.StatusUnprocessableEntity || !strings.Contains(approve.Body.String(), "approval_stale") {
		t.Fatalf("approve=%d %s", approve.Code, approve.Body.String())
	}
	if data, _ := os.ReadFile(filepath.Join(project.RootPath, "README.md")); string(data) != "external\n" {
		t.Fatal("stale approval mutated source")
	}
}

func TestApprovalExpiryAndCredentialRotationPersistTerminalRefusal(t *testing.T) {
	root, project := seedStage7Repository(t)
	clearStage8Approvals(t, root)
	now := time.Date(2026, 7, 12, 23, 0, 0, 0, time.UTC)
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = root
	server, service, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Token: testToken, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	create := func(key string) approvalView {
		body := map[string]any{"operation_kind": "source_edit", "project_id": project.ProjectID, "path": "README.md", "original_sha256": shaText("# Demo\nsearch needle\n"), "new_text": "later\n", "context": map[string]any{"request_source": "owner"}}
		response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/requests", body, map[string]string{"Idempotency-Key": key})
		if response.Code != http.StatusCreated {
			t.Fatalf("create=%d %s", response.Code, response.Body.String())
		}
		return decodeApprovalResponse(t, response.Body.Bytes())
	}
	expired := create("stage8-expiry-create")
	now = now.Add(16 * time.Minute)
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+expired.ID+"/approve", nil, map[string]string{"Idempotency-Key": "stage8-expiry-approve"})
	if response.Code != http.StatusGone || !strings.Contains(response.Body.String(), "approval_expired") {
		t.Fatalf("expired=%d %s", response.Code, response.Body.String())
	}
	now = now.Add(-16 * time.Minute)
	rotated := create("stage8-rotation-create")
	catalog := mustReadJSON[store.ApprovalCatalog](t, service.Paths().Approvals)
	catalog.OwnerCredentialGeneration++
	mustWriteJSON(t, service.Paths().Approvals, catalog)
	response = authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+rotated.ID+"/approve", nil, map[string]string{"Idempotency-Key": "stage8-rotation-approve"})
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "approval_stale") {
		t.Fatalf("rotated=%d %s", response.Code, response.Body.String())
	}
	stored := mustReadJSON[store.ApprovalCatalog](t, service.Paths().Approvals)
	record, index := findApproval(stored.Approvals, rotated.ID)
	if index < 0 || record.State != approvals.StateInvalidated || record.InvalidationReason == nil {
		t.Fatalf("record=%+v", record)
	}
}

func TestOwnerTokenRotationAutomaticallyInvalidatesPendingApprovals(t *testing.T) {
	root, project := seedStage7Repository(t)
	clearStage8Approvals(t, root)
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = root
	server, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"operation_kind": "source_edit", "project_id": project.ProjectID, "path": "README.md", "original_sha256": shaText("# Demo\nsearch needle\n"), "new_text": "rotate\n", "context": map[string]any{"request_source": "owner"}}
	created := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/requests", body, map[string]string{"Idempotency-Key": "stage8-token-rotate-create"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", created.Code, created.Body.String())
	}
	approval := decodeApprovalResponse(t, created.Body.Bytes())
	if err := server.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	rotatedToken := base64.RawURLEncoding.EncodeToString([]byte("another-owner-token-with-32-bytes!"))
	server, service, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Token: rotatedToken})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown(t.Context())
	catalog := mustReadJSON[store.ApprovalCatalog](t, service.Paths().Approvals)
	record, index := findApproval(catalog.Approvals, approval.ID)
	if index < 0 || record.State != approvals.StateInvalidated || record.InvalidationReason == nil || *record.InvalidationReason != approvals.ReasonCredentialGenerationMismatch {
		t.Fatalf("record=%+v", record)
	}
}

func TestFirstDurableOwnerCredentialRotationAdvancesGeneration(t *testing.T) {
	root, _ := seedStage7Repository(t)
	clearStage8Approvals(t, root)
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = root
	service, err := NewCatalogService(CatalogOptions{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	before := mustReadJSON[store.ApprovalCatalog](t, service.Paths().Approvals)
	token, generation, err := service.RotateOwnerCredential()
	if err != nil {
		t.Fatal(err)
	}
	if token == "" || generation != before.OwnerCredentialGeneration+1 {
		t.Fatalf("token length=%d generation=%d before=%d", len(token), generation, before.OwnerCredentialGeneration)
	}
	after := mustReadJSON[store.ApprovalCatalog](t, service.Paths().Approvals)
	credential := mustReadJSON[ownerCredentialRecord](t, service.Paths().OwnerCredential)
	if after.OwnerCredentialGeneration != generation || credential.Generation != generation || credential.PreviousTokenSHA256 != "" {
		t.Fatalf("after generation=%d credential=%+v", after.OwnerCredentialGeneration, credential)
	}
}

func TestDurableOwnerCredentialRotationAndRollback(t *testing.T) {
	root, project := seedStage7Repository(t)
	clearStage8Approvals(t, root)
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = root
	server, service, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"operation_kind": "source_edit", "project_id": project.ProjectID, "path": "README.md", "original_sha256": shaText("# Demo\nsearch needle\n"), "new_text": "rotate\n", "context": map[string]any{"request_source": "owner"}}
	created := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/requests", body, map[string]string{"Idempotency-Key": "stage13-token-rotate-create"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", created.Code, created.Body.String())
	}
	approval := decodeApprovalResponse(t, created.Body.Bytes())
	rotatedToken, generation, err := service.RotateOwnerCredential()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(rotatedToken)
	if err != nil || len(decoded) < 32 {
		t.Fatalf("rotated token is not canonical 256-bit base64url: len=%d err=%v", len(decoded), err)
	}
	credential := mustReadJSON[ownerCredentialRecord](t, service.Paths().OwnerCredential)
	credentialBytes, err := os.ReadFile(service.Paths().OwnerCredential)
	if err != nil {
		t.Fatal(err)
	}
	if credential.Generation != generation || credential.TokenSHA256 == "" || credential.PreviousTokenSHA256 == "" || strings.Contains(string(credentialBytes), rotatedToken) {
		t.Fatalf("credential=%+v", credential)
	}
	catalog := mustReadJSON[store.ApprovalCatalog](t, service.Paths().Approvals)
	record, index := findApproval(catalog.Approvals, approval.ID)
	if index < 0 || record.State != approvals.StateInvalidated || record.InvalidationReason == nil || *record.InvalidationReason != approvals.ReasonCredentialGenerationMismatch {
		t.Fatalf("record=%+v", record)
	}
	if err := server.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}

	server, service, err = NewCatalogServer(CatalogServerOptions{Config: cfg, UsePersistedCredential: true})
	if err != nil {
		t.Fatal(err)
	}
	if response := authedJSONRequestWithToken(t, server, http.MethodGet, "/api/v1/system", nil, nil, testToken); response.Code != http.StatusUnauthorized {
		t.Fatalf("old token status=%d body=%s", response.Code, response.Body.String())
	}
	if response := authedJSONRequestWithToken(t, server, http.MethodGet, "/api/v1/system", nil, nil, rotatedToken); response.Code != http.StatusOK {
		t.Fatalf("rotated token status=%d body=%s", response.Code, response.Body.String())
	}
	rollbackGeneration, err := service.RollbackOwnerCredential()
	if err != nil || rollbackGeneration <= generation {
		t.Fatalf("rollback generation=%d err=%v", rollbackGeneration, err)
	}
	if err := server.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}

	server, _, err = NewCatalogServer(CatalogServerOptions{Config: cfg, UsePersistedCredential: true})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown(t.Context())
	if response := authedJSONRequestWithToken(t, server, http.MethodGet, "/api/v1/system", nil, nil, testToken); response.Code != http.StatusOK {
		t.Fatalf("rolled-back token status=%d body=%s", response.Code, response.Body.String())
	}
	if response := authedJSONRequestWithToken(t, server, http.MethodGet, "/api/v1/system", nil, nil, rotatedToken); response.Code != http.StatusUnauthorized {
		t.Fatalf("replaced token status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestGitApprovalStaleWorktreeMakesNoIndexMutation(t *testing.T) {
	root, project := seedStage7Repository(t)
	clearStage8Approvals(t, root)
	if err := os.WriteFile(filepath.Join(project.RootPath, "README.md"), []byte("approved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(stage7GitOutput(t, project.RootPath, "rev-parse", "HEAD"))
	before := stage7GitOutputAllowError(t, project.RootPath, "diff", "--cached")
	server, _ := newCatalogTestServer(t, root, nil)
	body := map[string]any{"operation_kind": "git_stage", "project_id": project.ProjectID, "paths": []string{"README.md"}, "expected_head_sha": head, "context": map[string]any{"request_source": "owner"}}
	created := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/requests", body, map[string]string{"Idempotency-Key": "stage8-stale-git-create"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create=%d %s", created.Code, created.Body.String())
	}
	approval := decodeApprovalResponse(t, created.Body.Bytes())
	approved := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+approval.ID+"/approve", nil, map[string]string{"Idempotency-Key": "stage8-stale-git-approve"})
	if approved.Code != http.StatusOK {
		t.Fatalf("approve=%d %s", approved.Code, approved.Body.String())
	}
	if err := os.WriteFile(filepath.Join(project.RootPath, "README.md"), []byte("changed after approval\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	executed := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+approval.ID+"/execute", map[string]any{"execute_nonce": approval.ExecuteNonce}, map[string]string{"Idempotency-Key": "stage8-stale-git-execute"})
	if executed.Code != http.StatusConflict || !strings.Contains(executed.Body.String(), "stale_content") {
		t.Fatalf("execute=%d %s", executed.Code, executed.Body.String())
	}
	after := stage7GitOutputAllowError(t, project.RootPath, "diff", "--cached")
	if after != before {
		t.Fatal("stale approval changed index")
	}
}

func TestGitStageUnstageCommitApprovalFlow(t *testing.T) {
	root, project := seedStage7Repository(t)
	clearStage8Approvals(t, root)
	if err := os.WriteFile(filepath.Join(project.RootPath, "README.md"), []byte("approved git content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(stage7GitOutput(t, project.RootPath, "rev-parse", "HEAD"))
	server, _ := newCatalogTestServer(t, root, nil)
	create := func(key, kind string, body map[string]any) approvalView {
		body["operation_kind"] = kind
		body["project_id"] = project.ProjectID
		body["expected_head_sha"] = head
		body["context"] = map[string]any{"request_source": "owner"}
		response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/requests", body, map[string]string{"Idempotency-Key": key})
		if response.Code != http.StatusCreated {
			t.Fatalf("create %s=%d %s", kind, response.Code, response.Body.String())
		}
		return decodeApprovalResponse(t, response.Body.Bytes())
	}
	decide := func(approval approvalView, key string) {
		response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+approval.ID+"/approve", nil, map[string]string{"Idempotency-Key": key})
		if response.Code != http.StatusOK {
			t.Fatalf("approve=%d %s", response.Code, response.Body.String())
		}
	}
	stage := create("stage8-git-stage-create", "git_stage", map[string]any{"paths": []string{"README.md"}})
	decide(stage, "stage8-git-stage-approve")
	if cached := stage7GitOutputAllowError(t, project.RootPath, "diff", "--cached", "--name-only"); strings.TrimSpace(cached) != "" {
		t.Fatal("approve staged content")
	}
	stageResponse := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+stage.ID+"/execute", map[string]any{"execute_nonce": stage.ExecuteNonce}, map[string]string{"Idempotency-Key": "stage8-git-stage-execute"})
	if stageResponse.Code != http.StatusOK || !strings.Contains(stageResponse.Body.String(), `"staged_paths":["README.md"]`) {
		t.Fatalf("stage=%d %s", stageResponse.Code, stageResponse.Body.String())
	}
	unstage := create("stage8-git-unstage-create", "git_unstage", map[string]any{"paths": []string{"README.md"}})
	decide(unstage, "stage8-git-unstage-approve")
	unstageResponse := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+unstage.ID+"/execute", map[string]any{"execute_nonce": unstage.ExecuteNonce}, map[string]string{"Idempotency-Key": "stage8-git-unstage-execute"})
	if unstageResponse.Code != http.StatusOK {
		t.Fatalf("unstage=%d %s", unstageResponse.Code, unstageResponse.Body.String())
	}
	stage = create("stage8-git-restage-create", "git_stage", map[string]any{"paths": []string{"README.md"}})
	decide(stage, "stage8-git-restage-approve")
	stageResponse = authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+stage.ID+"/execute", map[string]any{"execute_nonce": stage.ExecuteNonce}, map[string]string{"Idempotency-Key": "stage8-git-restage-execute"})
	if stageResponse.Code != http.StatusOK {
		t.Fatalf("restage=%d %s", stageResponse.Code, stageResponse.Body.String())
	}
	commit := create("stage8-git-commit-create", "git_commit", map[string]any{"message": "approved local commit"})
	decide(commit, "stage8-git-commit-approve")
	commitResponse := authedJSONRequest(t, server, http.MethodPost, "/api/v1/approvals/"+commit.ID+"/execute", map[string]any{"execute_nonce": commit.ExecuteNonce}, map[string]string{"Idempotency-Key": "stage8-git-commit-execute"})
	if commitResponse.Code != http.StatusOK || !strings.Contains(commitResponse.Body.String(), `"git_commit_sha"`) {
		t.Fatalf("commit=%d %s", commitResponse.Code, commitResponse.Body.String())
	}
	if subject := strings.TrimSpace(stage7GitOutput(t, project.RootPath, "log", "-1", "--format=%s")); subject != "approved local commit" {
		t.Fatalf("subject=%q", subject)
	}
	projectLedger, _ := ledger.New(root, project.ProjectID)
	refs, err := projectLedger.List()
	if err != nil {
		t.Fatal(err)
	}
	foundCommit := false
	for _, ref := range refs {
		entries, _, err := projectLedger.Day(ref.Date)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if len(entry.Commits) > 0 {
				foundCommit = true
			}
		}
	}
	if !foundCommit {
		t.Fatal("Git commit outcome missing from ledger")
	}
}

func stage7GitOutput(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := exec.Command("/usr/bin/git", append([]string{"-C", root}, args...)...)
	command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, output)
	}
	return string(output)
}
func stage7GitOutputAllowError(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := exec.Command("/usr/bin/git", append([]string{"-C", root}, args...)...)
	output, _ := command.CombinedOutput()
	return string(output)
}
