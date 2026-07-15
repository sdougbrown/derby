package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/testutil"
)

const (
	testToken          = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	presetPiChat       = "preset_20260712aa01c001"
	presetOpenCodeExec = "preset_20260712aa01c003"
	projectDemoApp     = "demo-app"
	profileChatSafe    = "profile_20260712aa01b001"
	failedJobFixtureID = "job_20260712aa01bb01"
)

func TestCatalogAPIAuthAndSystem(t *testing.T) {
	t.Parallel()

	server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)

	unauth := httptest.NewRequest(http.MethodGet, "/api/v1/system", nil)
	unauthRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(unauthRec, unauth)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d", unauthRec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/system", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("system status = %d body=%s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Data struct {
			Service            string `json:"service"`
			APIVersion         string `json:"api_version"`
			DeploymentID       string `json:"deployment_id"`
			CapabilityRevision string `json:"capability_revision"`
			ConfigRevision     string `json:"config_revision"`
		} `json:"data"`
	}
	decodeJSONResponse(t, rec, &envelope)
	if envelope.Data.Service != "derby" || envelope.Data.APIVersion != "v1" {
		t.Fatalf("unexpected system payload: %+v", envelope.Data)
	}
	if envelope.Data.CapabilityRevision == "" || envelope.Data.ConfigRevision == "" {
		t.Fatalf("missing revision ids: %+v", envelope.Data)
	}
}

func TestForwardedIdentityHeadersNeverAuthenticate(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t, seedOptions{})
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = root
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	server, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown(context.Background())

	request := httptest.NewRequest(http.MethodGet, "/api/v1/system", nil)
	request.Header.Set("Tailscale-User-Login", "owner@example.invalid")
	request.Header.Set("X-Forwarded-User", "owner@example.invalid")
	request.Header.Set("X-Forwarded-For", "100.64.0.1")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized || !strings.Contains(recorder.Body.String(), "unauthenticated") {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestNewCatalogServerProtectsAPIRoutesWithoutToken(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t, seedOptions{})
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	cfg.Roots.StateRoot = root
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatalf("Chmod root returned error: %v", err)
	}
	server, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: ""})
	if err != nil {
		t.Fatalf("NewCatalogServer returned error: %v", err)
	}
	defer server.Shutdown(context.Background())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/system", nil)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestNewCatalogServerRejectsSymlinkedStateRoot(t *testing.T) {
	t.Parallel()

	realRoot := seedCatalogState(t, seedOptions{})
	link := filepath.Join(t.TempDir(), "state-link")
	if err := os.Symlink(realRoot, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatalf("config.Default: %v", err)
	}
	cfg.Roots.StateRoot = link
	if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken}); !errors.Is(err, store.ErrSymlinkEncountered) {
		t.Fatalf("error = %v, want %v", err, store.ErrSymlinkEncountered)
	}
}

func TestNewCatalogServerRejectsInsecureStateRootPermissions(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t, seedOptions{})
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatalf("Chmod root returned error: %v", err)
	}
	if err := os.Chmod(filepath.Join(root, "version.json"), 0o644); err != nil {
		t.Fatalf("Chmod returned error: %v", err)
	}
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	cfg.Roots.StateRoot = root
	if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken}); err == nil {
		t.Fatal("expected NewCatalogServer to reject insecure permissions")
	} else if !strings.Contains(err.Error(), "repair-permissions --dry-run") || !strings.Contains(err.Error(), "repair-permissions --apply") {
		t.Fatalf("unexpected bootstrap error: %v", err)
	}
}

func TestNewCatalogServerLocksStateRootUntilShutdown(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t, seedOptions{})
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatalf("Chmod root returned error: %v", err)
	}
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	cfg.Roots.StateRoot = root

	first, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken})
	if err != nil {
		t.Fatalf("first NewCatalogServer returned error: %v", err)
	}
	if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken}); err == nil {
		t.Fatalf("expected second NewCatalogServer to fail while lock is held")
	}
	if err := first.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}
	second, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken})
	if err != nil {
		t.Fatalf("second NewCatalogServer returned error: %v", err)
	}
	if err := second.Shutdown(context.Background()); err != nil {
		t.Fatalf("second Shutdown returned error: %v", err)
	}
}

func TestNewCatalogServerCreatesPrivateRootButRefusesMissingCatalogs(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "missing-state-root")
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	cfg.Roots.StateRoot = root
	if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken}); err == nil || !strings.Contains(err.Error(), "validate startup catalogs") {
		t.Fatalf("expected missing startup catalogs to be refused, got %v", err)
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatalf("Stat returned error: %v", err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("state root mode = %04o, want %04o", info.Mode().Perm(), 0o700)
	}
	lock, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatalf("startup failure leaked state lock: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("close state lock: %v", err)
	}
}

func TestNewCatalogServerRefusesCorruptStartupCatalog(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t, seedOptions{})
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatalf("chmod root: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "backends.json"), []byte(`{"schema_version":"unknown"}`), 0o600); err != nil {
		t.Fatalf("write corrupt catalog: %v", err)
	}
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	cfg.Roots.StateRoot = root
	if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken}); err == nil || !strings.Contains(err.Error(), "validate startup catalogs") {
		t.Fatalf("expected corrupt startup catalog refusal, got %v", err)
	}
}

func TestNewCatalogServerRefusesCorruptOptionalAndStaleCatalogs(t *testing.T) {
	t.Parallel()

	t.Run("corrupt optional project catalog", func(t *testing.T) {
		root := seedCatalogState(t, seedOptions{})
		projectsPath := filepath.Join(root, "projects.json")
		if err := os.WriteFile(projectsPath, []byte(`{"schema_version":"unknown"}`), 0o600); err != nil {
			t.Fatalf("write projects catalog: %v", err)
		}
		if err := os.Chmod(projectsPath, 0o600); err != nil {
			t.Fatalf("chmod projects catalog: %v", err)
		}
		if err := os.Chmod(root, 0o700); err != nil {
			t.Fatalf("chmod state root: %v", err)
		}
		cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
		if err != nil {
			t.Fatalf("config.Default: %v", err)
		}
		cfg.Roots.StateRoot = root
		if report, inspectErr := store.InspectPermissions(root); inspectErr != nil || report.HasChanges() {
			t.Fatalf("unexpected permission report before startup: %+v err=%v", report, inspectErr)
		}
		if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken}); err == nil || !strings.Contains(err.Error(), "projects") {
			t.Fatalf("expected corrupt project catalog refusal, got %v", err)
		}
	})

	t.Run("stale deployment identity", func(t *testing.T) {
		root := seedCatalogState(t, seedOptions{})
		backends := mustReadJSON[store.BackendCatalog](t, filepath.Join(root, "backends.json"))
		backends.DeploymentID = "dep_aaaaaaaaaaaaaaaa"
		backendsPath := filepath.Join(root, "backends.json")
		mustWriteJSON(t, backendsPath, backends)
		if err := os.Chmod(backendsPath, 0o600); err != nil {
			t.Fatalf("chmod backends catalog: %v", err)
		}
		if err := os.Chmod(root, 0o700); err != nil {
			t.Fatalf("chmod state root: %v", err)
		}
		cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
		if err != nil {
			t.Fatalf("config.Default: %v", err)
		}
		cfg.Roots.StateRoot = root
		if report, inspectErr := store.InspectPermissions(root); inspectErr != nil || report.HasChanges() {
			t.Fatalf("unexpected permission report before startup: %+v err=%v", report, inspectErr)
		}
		if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken}); err == nil || !strings.Contains(err.Error(), "deployment identity") {
			t.Fatalf("expected stale catalog refusal, got %v", err)
		}
	})
}

func TestNewCatalogServerEnforcesConfiguredTokenStrength(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t, seedOptions{})
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatalf("chmod root: %v", err)
	}
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	cfg.Roots.StateRoot = root
	if _, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: "c2hvcnQ"}); err == nil || !strings.Contains(err.Error(), "256-bit minimum") {
		t.Fatalf("expected weak token refusal, got %v", err)
	}
}

func TestStage2ReadRouteStatusAndEnvelopeMatrix(t *testing.T) {
	t.Parallel()

	server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{fixtures: true}), nil)
	successPaths := []string{
		"/health",
		"/api/v1/system",
		"/api/v1/runtime-capabilities",
		"/api/v1/backend-instances",
		"/api/v1/backend-instances/bki_20260712aa01bb01",
		"/api/v1/run-presets",
		"/api/v1/run-presets/" + presetPiChat,
		"/api/v1/conversations",
		"/api/v1/conversations/conv_20260712aa01bb01",
		"/api/v1/conversations/conv_20260712aa01bb01/messages",
		"/api/v1/conversations/conv_20260712aa01bb01/jobs",
		"/api/v1/jobs",
		"/api/v1/jobs/" + failedJobFixtureID,
	}
	for _, path := range successPaths {
		t.Run("success "+path, func(t *testing.T) {
			assertRouteOutcome(t, server, path, true, http.StatusOK, "")
		})
	}
	for _, path := range successPaths[1:] {
		t.Run("unauthenticated "+path, func(t *testing.T) {
			assertRouteOutcome(t, server, path, false, http.StatusUnauthorized, "unauthenticated")
		})
	}
	for _, path := range []string{
		"/api/v1/backend-instances/bki_aaaaaaaaaaaaaaaa",
		"/api/v1/run-presets/preset_aaaaaaaaaaaaaaaa",
		"/api/v1/conversations/conv_aaaaaaaaaaaaaaaa",
		"/api/v1/conversations/conv_aaaaaaaaaaaaaaaa/messages",
		"/api/v1/conversations/conv_aaaaaaaaaaaaaaaa/jobs",
		"/api/v1/jobs/job_aaaaaaaaaaaaaaaa",
	} {
		t.Run("not found "+path, func(t *testing.T) {
			assertRouteOutcome(t, server, path, true, http.StatusNotFound, "not_found")
		})
	}
	for _, path := range []string{
		"/api/v1/backend-instances",
		"/api/v1/run-presets",
		"/api/v1/conversations",
		"/api/v1/conversations/conv_20260712aa01bb01/messages",
		"/api/v1/conversations/conv_20260712aa01bb01/jobs",
		"/api/v1/jobs",
	} {
		t.Run("invalid request "+path, func(t *testing.T) {
			assertRouteOutcome(t, server, path+"?page_size=not-an-integer", true, http.StatusBadRequest, "invalid_request")
		})
		t.Run("invalid pagination "+path, func(t *testing.T) {
			assertRouteOutcome(t, server, path+"?page_token=-1", true, http.StatusBadRequest, "invalid_pagination")
		})
	}

	corruptRoot := seedCatalogState(t, seedOptions{})
	corruptServer, _ := newCatalogTestServer(t, corruptRoot, nil)
	if err := os.Remove(filepath.Join(corruptRoot, "version.json")); err != nil {
		t.Fatalf("remove version catalog: %v", err)
	}
	for _, path := range []string{"/health", "/api/v1/system", "/api/v1/runtime-capabilities"} {
		t.Run("service unavailable "+path, func(t *testing.T) {
			assertRouteOutcome(t, corruptServer, path, path != "/health", http.StatusServiceUnavailable, "service_unavailable")
		})
	}
}

func TestCatalogCreateConversationIdempotencyReplayAndConflict(t *testing.T) {
	t.Parallel()

	server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
	body := map[string]any{
		"title": "Demo conversation",
		"selection": map[string]any{
			"preset_id":       presetPiChat,
			"agent_profile":   profileChatSafe,
			"model":           "runtime-default",
			"reasoning_level": "standard",
		},
	}
	first := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", body, map[string]string{"Idempotency-Key": "idem-create-conv-0001"})
	if first.Code != http.StatusCreated {
		t.Fatalf("first create status = %d body=%s", first.Code, first.Body.String())
	}
	var created struct {
		Data struct {
			ID   string `json:"id"`
			Lock struct {
				Status string `json:"status"`
			} `json:"lock"`
		} `json:"data"`
	}
	decodeJSONResponse(t, first, &created)
	if created.Data.ID == "" || created.Data.Lock.Status != "configurable" {
		t.Fatalf("unexpected create payload: %+v", created.Data)
	}

	replayed := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", body, map[string]string{"Idempotency-Key": "idem-create-conv-0001"})
	if replayed.Code != http.StatusCreated {
		t.Fatalf("replay status = %d body=%s", replayed.Code, replayed.Body.String())
	}
	if replayed.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("expected replay header, got %q", replayed.Header().Get("Idempotency-Replayed"))
	}

	conflict := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
		"title":     "Different title",
		"selection": body["selection"],
	}, map[string]string{"Idempotency-Key": "idem-create-conv-0001"})
	if conflict.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d body=%s", conflict.Code, conflict.Body.String())
	}
	var errEnvelope ErrorEnvelope
	decodeJSONResponse(t, conflict, &errEnvelope)
	if errEnvelope.Error.Code != "idempotency_key_conflict" {
		t.Fatalf("unexpected conflict error: %+v", errEnvelope.Error)
	}
}

func TestCatalogConversationJobLockAndImmutableResolvedConfig(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t, seedOptions{})
	seedRegisteredProject(t, root)
	server, service := newCatalogTestServer(t, root, nil)

	created := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
		"title": "Exec lane",
		"selection": map[string]any{
			"preset_id":  presetOpenCodeExec,
			"project_id": projectDemoApp,
		},
	}, map[string]string{"Idempotency-Key": "idem-create-exec-0001"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create conversation status = %d body=%s", created.Code, created.Body.String())
	}
	var conversation struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, created, &conversation)
	if conversation.Data.ID == "" {
		t.Fatalf("create conversation returned empty id: %s", created.Body.String())
	}
	persistedConversations := mustReadJSON[store.ConversationCatalog](t, service.Paths().Conversations)
	if len(persistedConversations.Conversations) != 1 || persistedConversations.Conversations[0].ConversationID != conversation.Data.ID {
		t.Fatalf("persisted conversations = %#v", persistedConversations.Conversations)
	}

	job1 := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversation.Data.ID+"/jobs", map[string]any{
		"prompt": "first pass",
	}, map[string]string{"Idempotency-Key": "idem-job-0001"})
	if job1.Code != http.StatusAccepted {
		t.Fatalf("job1 status = %d body=%s", job1.Code, job1.Body.String())
	}
	var firstJob struct {
		Data struct {
			ID                string `json:"id"`
			State             string `json:"state"`
			ResolvedRunConfig struct {
				Model *string `json:"model"`
			} `json:"resolved_run_config"`
		} `json:"data"`
	}
	decodeJSONResponse(t, job1, &firstJob)
	if firstJob.Data.State != "queued" {
		t.Fatalf("job1 state = %q", firstJob.Data.State)
	}

	gotConversation := authedJSONRequest(t, server, http.MethodGet, "/api/v1/conversations/"+conversation.Data.ID, nil, nil)
	if gotConversation.Code != http.StatusOK {
		t.Fatalf("get conversation status = %d body=%s", gotConversation.Code, gotConversation.Body.String())
	}
	var locked struct {
		Data struct {
			Lock struct {
				Status       string   `json:"status"`
				LockedFields []string `json:"locked_fields"`
			} `json:"lock"`
		} `json:"data"`
	}
	decodeJSONResponse(t, gotConversation, &locked)
	if locked.Data.Lock.Status != "locked" {
		t.Fatalf("conversation lock status = %q", locked.Data.Lock.Status)
	}
	if len(locked.Data.Lock.LockedFields) < 2 || locked.Data.Lock.LockedFields[0] != "backend_kind" {
		t.Fatalf("unexpected locked fields: %#v", locked.Data.Lock.LockedFields)
	}

	cancelled := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+firstJob.Data.ID+"/cancel", nil, map[string]string{"Idempotency-Key": "idem-cancel-0001"})
	if cancelled.Code != http.StatusAccepted {
		t.Fatalf("cancel status = %d body=%s", cancelled.Code, cancelled.Body.String())
	}

	job2 := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversation.Data.ID+"/jobs", map[string]any{
		"prompt": "second pass",
		"overrides": map[string]any{
			"model": "runtime-default",
		},
	}, map[string]string{"Idempotency-Key": "idem-job-0002"})
	if job2.Code != http.StatusAccepted {
		t.Fatalf("job2 status = %d body=%s", job2.Code, job2.Body.String())
	}
	var secondJob struct {
		Data struct {
			ID                string `json:"id"`
			ResolvedRunConfig struct {
				Model *string `json:"model"`
			} `json:"resolved_run_config"`
		} `json:"data"`
	}
	decodeJSONResponse(t, job2, &secondJob)
	if secondJob.Data.ResolvedRunConfig.Model == nil || *secondJob.Data.ResolvedRunConfig.Model != "runtime-default" {
		t.Fatalf("job2 model = %#v", secondJob.Data.ResolvedRunConfig.Model)
	}

	persisted := mustReadJSON[store.WorkCatalog](t, service.Paths().Work)
	if len(persisted.Jobs) != 2 {
		t.Fatalf("persisted jobs = %d", len(persisted.Jobs))
	}
	if persisted.Jobs[0].ResolvedRunConfig.Model == nil || *persisted.Jobs[0].ResolvedRunConfig.Model != "openai/gpt-5.4-mini" {
		t.Fatalf("job1 persisted model = %#v", persisted.Jobs[0].ResolvedRunConfig.Model)
	}
	if persisted.Jobs[1].ResolvedRunConfig.Model == nil || *persisted.Jobs[1].ResolvedRunConfig.Model != "runtime-default" {
		t.Fatalf("job2 persisted model = %#v", persisted.Jobs[1].ResolvedRunConfig.Model)
	}

	messages := authedJSONRequest(t, server, http.MethodGet, "/api/v1/conversations/"+conversation.Data.ID+"/messages", nil, nil)
	if messages.Code != http.StatusOK {
		t.Fatalf("messages status = %d body=%s", messages.Code, messages.Body.String())
	}
	var messagePage struct {
		Data struct {
			Items []struct {
				Role       string `json:"role"`
				Text       string `json:"text"`
				StatusCode string `json:"status_code"`
			} `json:"items"`
		} `json:"data"`
	}
	decodeJSONResponse(t, messages, &messagePage)
	if len(messagePage.Data.Items) != 4 || messagePage.Data.Items[0].Text != "first pass" || messagePage.Data.Items[1].StatusCode != projectContextStatusCode || messagePage.Data.Items[2].Text != "second pass" || messagePage.Data.Items[3].StatusCode != projectContextStatusCode {
		t.Fatalf("unexpected message page: %#v", messagePage.Data.Items)
	}
}

func TestRemovePresetRefusesConversationReferences(t *testing.T) {
	t.Parallel()

	_, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{fixtures: true}), nil)
	if _, err := service.RemovePreset(presetPiChat); err == nil || !strings.Contains(err.Error(), "referenced by conversations") {
		t.Fatalf("RemovePreset error = %v", err)
	}
	if _, err := service.ShowPresetInput(presetPiChat); err != nil {
		t.Fatalf("referenced preset was removed: %v", err)
	}
}

func TestCatalogCapabilityErrors(t *testing.T) {
	t.Parallel()

	t.Run("backend unavailable", func(t *testing.T) {
		root := seedCatalogState(t, seedOptions{})
		backends := mustReadJSON[store.BackendCatalog](t, filepath.Join(root, "backends.json"))
		backends.Backends[0].Availability = "unavailable"
		mustWriteJSON(t, filepath.Join(root, "backends.json"), backends)
		server, _ := newCatalogTestServer(t, root, nil)
		resp := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
			"selection": map[string]any{"preset_id": presetPiChat},
		}, map[string]string{"Idempotency-Key": "idem-cap-0001"})
		if resp.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d body=%s", resp.Code, resp.Body.String())
		}
		var errEnvelope ErrorEnvelope
		decodeJSONResponse(t, resp, &errEnvelope)
		if errEnvelope.Error.Code != "backend_unavailable" {
			t.Fatalf("unexpected error: %+v", errEnvelope.Error)
		}
	})

	t.Run("capability unavailable missing instance", func(t *testing.T) {
		root := seedCatalogState(t, seedOptions{})
		backends := mustReadJSON[store.BackendCatalog](t, filepath.Join(root, "backends.json"))
		backends.Instances = nil
		mustWriteJSON(t, filepath.Join(root, "backends.json"), backends)
		server, _ := newCatalogTestServer(t, root, nil)
		resp := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
			"selection": map[string]any{"preset_id": presetOpenCodeExec, "project_id": projectDemoApp},
		}, map[string]string{"Idempotency-Key": "idem-cap-0002"})
		if resp.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d body=%s", resp.Code, resp.Body.String())
		}
		var errEnvelope ErrorEnvelope
		decodeJSONResponse(t, resp, &errEnvelope)
		if errEnvelope.Error.Code != "capability_unavailable" {
			t.Fatalf("unexpected error: %+v", errEnvelope.Error)
		}
	})

	t.Run("incompatible selection", func(t *testing.T) {
		server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
		resp := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
			"selection": map[string]any{
				"preset_id":     presetOpenCodeExec,
				"project_id":    projectDemoApp,
				"agent_profile": profileChatSafe,
			},
		}, map[string]string{"Idempotency-Key": "idem-cap-0003"})
		if resp.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d body=%s", resp.Code, resp.Body.String())
		}
		var errEnvelope ErrorEnvelope
		decodeJSONResponse(t, resp, &errEnvelope)
		if errEnvelope.Error.Code != "incompatible_selection" {
			t.Fatalf("unexpected error: %+v", errEnvelope.Error)
		}
	})
}

func TestCatalogRetryReplayAndStateConflict(t *testing.T) {
	t.Parallel()

	server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{fixtures: true}), nil)
	persisted := mustReadJSON[store.WorkCatalog](t, service.Paths().Work)
	if len(persisted.Jobs) == 0 || persisted.Jobs[0].JobID != failedJobFixtureID {
		t.Fatalf("unexpected seeded jobs: %#v", persisted.Jobs)
	}

	first := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+failedJobFixtureID+"/retry", nil, map[string]string{"Idempotency-Key": "idem-retry-0001"})
	if first.Code != http.StatusAccepted {
		t.Fatalf("retry status = %d body=%s", first.Code, first.Body.String())
	}
	var retried struct {
		Data struct {
			ID      string  `json:"id"`
			RetryOf *string `json:"retry_of"`
			State   string  `json:"state"`
			Prompt  string  `json:"prompt"`
		} `json:"data"`
	}
	decodeJSONResponse(t, first, &retried)
	if retried.Data.RetryOf == nil || *retried.Data.RetryOf != failedJobFixtureID || retried.Data.State != "queued" {
		t.Fatalf("unexpected retry payload: %+v", retried.Data)
	}

	replayed := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+failedJobFixtureID+"/retry", nil, map[string]string{"Idempotency-Key": "idem-retry-0001"})
	if replayed.Code != http.StatusAccepted || replayed.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("retry replay status/header = %d/%q body=%s", replayed.Code, replayed.Header().Get("Idempotency-Replayed"), replayed.Body.String())
	}

	conflict := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+failedJobFixtureID+"/retry", nil, map[string]string{"Idempotency-Key": "idem-retry-0002"})
	if conflict.Code != http.StatusConflict {
		t.Fatalf("retry conflict status = %d body=%s", conflict.Code, conflict.Body.String())
	}
	var errEnvelope ErrorEnvelope
	decodeJSONResponse(t, conflict, &errEnvelope)
	if errEnvelope.Error.Code != "state_conflict" {
		t.Fatalf("unexpected conflict error: %+v", errEnvelope.Error)
	}
}

func TestCatalogTransactionRecoveryPreservesCancelReplay(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t, seedOptions{})
	server, service := newCatalogTestServer(t, root, nil)
	created := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
		"selection": map[string]any{"preset_id": presetPiChat},
	}, map[string]string{"Idempotency-Key": "idem-tx-conversation-0001"})
	if created.Code != http.StatusCreated {
		t.Fatalf("create conversation status = %d body=%s", created.Code, created.Body.String())
	}
	var conversation struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, created, &conversation)
	jobResponse := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversation.Data.ID+"/jobs", map[string]any{
		"prompt": "recover this cancellation",
	}, map[string]string{"Idempotency-Key": "idem-tx-job-0001"})
	if jobResponse.Code != http.StatusAccepted {
		t.Fatalf("create job status = %d body=%s", jobResponse.Code, jobResponse.Body.String())
	}
	var queued struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, jobResponse, &queued)

	snapshot, err := service.loadSnapshot()
	if err != nil {
		t.Fatalf("loadSnapshot: %v", err)
	}
	job, index := findJobIndex(snapshot.Work.Jobs, queued.Data.ID)
	if index < 0 {
		t.Fatalf("queued job %q missing", queued.Data.ID)
	}
	job.State = jobs.StateCancelled
	job.UpdatedAt = "2026-07-13T00:02:00Z"
	snapshot.Work.Jobs[index] = job
	cancelKey := "idem-tx-cancel-0001"
	canonicalHash, err := canonicalRequestHash("cancelJob", job.JobID, struct{}{})
	if err != nil {
		t.Fatalf("canonicalRequestHash: %v", err)
	}
	responseBody, err := marshalSuccessEnvelope(mapJob(job, jobPrompt(snapshot.Messages.Messages, job.JobID)))
	if err != nil {
		t.Fatalf("marshalSuccessEnvelope: %v", err)
	}
	snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: cancelKey, CanonicalHash: canonicalHash, Status: http.StatusAccepted, Response: responseBody, StoredAt: "2026-07-13T00:02:00Z"})
	snapshot.Work.UpdatedAt = "2026-07-13T00:02:00Z"
	snapshot.Idempotency.UpdatedAt = "2026-07-13T00:02:00Z"
	transaction := catalogTransaction{SchemaVersion: catalogTransactionSchema, Files: []catalogTransactionFile{
		{Name: "idempotency.json", Data: mustMarshalJSON(t, snapshot.Idempotency)},
		{Name: "work.json", Data: mustMarshalJSON(t, snapshot.Work)},
	}}
	if err := store.WriteJSONAtomic(service.Paths().Transaction, transaction); err != nil {
		t.Fatalf("write pending transaction: %v", err)
	}
	// Simulate a crash after one target reached disk but before the idempotency
	// target and transaction cleanup completed.
	if err := store.WriteJSONAtomic(service.Paths().Work, snapshot.Work); err != nil {
		t.Fatalf("write partial work target: %v", err)
	}
	if err := server.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	restarted, _ := newCatalogTestServer(t, root, nil)
	defer restarted.Shutdown(context.Background())
	if _, err := os.Stat(service.Paths().Transaction); !os.IsNotExist(err) {
		t.Fatalf("pending transaction was not removed after recovery: %v", err)
	}
	replayed := authedJSONRequest(t, restarted, http.MethodPost, "/api/v1/jobs/"+job.JobID+"/cancel", nil, map[string]string{"Idempotency-Key": cancelKey})
	if replayed.Code != http.StatusAccepted || replayed.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("cancel replay status/header = %d/%q body=%s", replayed.Code, replayed.Header().Get("Idempotency-Replayed"), replayed.Body.String())
	}
}

func TestCatalogBodySizeErrorMappings(t *testing.T) {
	t.Parallel()

	maxBodyBytes := 1024
	serverWithLimitedBody := func(t *testing.T) *Server {
		server, _ := newCatalogTestServerWithConfig(t, seedCatalogState(t, seedOptions{}), nil, func(cfg *config.Config) {
			cfg.Limits.HTTP.MaxJSONBodyBytes = maxBodyBytes
		})
		return server
	}

	t.Run("createConversation oversized body maps to invalid_request", func(t *testing.T) {
		t.Parallel()
		server := serverWithLimitedBody(t)
		requestID := "request-id-create-conversation"
		resp := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
			"selection": map[string]any{"preset_id": presetPiChat},
			"title":     strings.Repeat("x", maxBodyBytes+200),
		}, map[string]string{"Idempotency-Key": "idem-size-conversation-0001", "X-Request-ID": requestID})
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", resp.Code, resp.Body.String())
		}
		var errEnvelope ErrorEnvelope
		decodeJSONResponse(t, resp, &errEnvelope)
		if errEnvelope.Error.Code != "invalid_request" {
			t.Fatalf("unexpected error code: %+v", errEnvelope.Error.Code)
		}
		if errEnvelope.Error.RequestID != requestID {
			t.Fatalf("response request id = %q, want %q", errEnvelope.Error.RequestID, requestID)
		}
		if resp.Header().Get("X-Request-ID") != requestID {
			t.Fatalf("response header request id = %q, want %q", resp.Header().Get("X-Request-ID"), requestID)
		}
	})

	t.Run("createConversationJob oversized body maps to request_too_large", func(t *testing.T) {
		t.Parallel()
		server := serverWithLimitedBody(t)
		createResp := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{"selection": map[string]any{"preset_id": presetPiChat}}, map[string]string{"Idempotency-Key": "idem-size-conversation-0002"})
		if createResp.Code != http.StatusCreated {
			t.Fatalf("create status = %d body=%s", createResp.Code, createResp.Body.String())
		}
		var created struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		decodeJSONResponse(t, createResp, &created)
		if created.Data.ID == "" {
			t.Fatalf("create body = %s", createResp.Body.String())
		}

		requestID := "request-id-create-job"
		jobResp := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+created.Data.ID+"/jobs", map[string]any{
			"prompt": strings.Repeat("x", maxBodyBytes+200),
		}, map[string]string{"Idempotency-Key": "idem-size-job-0001", "X-Request-ID": requestID})
		if jobResp.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("job status = %d body=%s", jobResp.Code, jobResp.Body.String())
		}
		var errEnvelope ErrorEnvelope
		decodeJSONResponse(t, jobResp, &errEnvelope)
		if errEnvelope.Error.Code != "request_too_large" {
			t.Fatalf("unexpected error code: %+v", errEnvelope.Error.Code)
		}
		if errEnvelope.Error.RequestID != requestID {
			t.Fatalf("response request id = %q, want %q", errEnvelope.Error.RequestID, requestID)
		}
		if jobResp.Header().Get("X-Request-ID") != requestID {
			t.Fatalf("response header request id = %q, want %q", jobResp.Header().Get("X-Request-ID"), requestID)
		}
	})
}

type seedOptions struct {
	fixtures bool
	mutate   func(*store.BackendCatalog, *store.RunPresetCatalog)
}

func newCatalogTestServer(t *testing.T, stateRoot string, now func() time.Time) (*Server, *CatalogService) {
	return newCatalogTestServerWithConfig(t, stateRoot, now, nil)
}

func newCatalogTestServerWithConfig(t *testing.T, stateRoot string, now func() time.Time, mutateConfig func(*config.Config)) (*Server, *CatalogService) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatalf("config.Default: %v", err)
	}
	if mutateConfig != nil {
		mutateConfig(&cfg)
	}
	cfg.Roots.StateRoot = stateRoot
	if err := os.Chmod(stateRoot, 0o700); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	server, service, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken, Now: now})
	if err != nil {
		t.Fatalf("NewCatalogServer: %v", err)
	}
	t.Cleanup(func() {
		_ = server.Shutdown(context.Background())
	})
	return server, service
}

func seedCatalogState(t *testing.T, opts seedOptions) string {
	t.Helper()
	root := t.TempDir()
	copyFixture(t, root, "version.json", "contracts/fixtures/stores/v1/version.valid.json")
	copyFixture(t, root, "backends.json", "contracts/fixtures/stores/v1/backends.valid.json")
	copyFixture(t, root, "run-presets.json", "contracts/fixtures/stores/v1/run-presets.valid.json")
	if opts.fixtures {
		copyFixture(t, root, "conversations.json", "contracts/fixtures/stores/v1/conversations.valid.json")
		copyFixture(t, root, "work.json", "contracts/fixtures/stores/v1/work.valid.json")
		// The frozen catalog fixture intentionally uses illustrative hashes and
		// has no companion binary-content fixture. Server tests keep its jobs but
		// remove those synthetic upload records rather than fabricating content
		// identity that production startup must verify.
		work := mustReadJSON[store.WorkCatalog](t, filepath.Join(root, "work.json"))
		work.Uploads = work.Uploads[:0]
		mustWriteJSON(t, filepath.Join(root, "work.json"), work)
	}
	if opts.mutate != nil {
		backends := mustReadJSON[store.BackendCatalog](t, filepath.Join(root, "backends.json"))
		presets := mustReadJSON[store.RunPresetCatalog](t, filepath.Join(root, "run-presets.json"))
		opts.mutate(&backends, &presets)
		mustWriteJSON(t, filepath.Join(root, "backends.json"), backends)
		mustWriteJSON(t, filepath.Join(root, "run-presets.json"), presets)
	}
	return root
}

func seedRegisteredProject(t *testing.T, root string) projects.ProjectRecord {
	t.Helper()
	version := mustReadJSON[store.VersionStore](t, filepath.Join(root, "version.json"))
	sourceRoot := filepath.Join(t.TempDir(), "demo-app")
	if err := os.Mkdir(sourceRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	canonical, err := ledger.CanonicalRoot(sourceRoot)
	if err != nil {
		t.Fatal(err)
	}
	rootHash := ledger.RootHash(canonical)
	record := projects.ProjectRecord{ProjectID: projectDemoApp, Name: "Demo App", RootPath: canonical, RootHash: rootHash, CreatedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt}
	mustWriteJSON(t, filepath.Join(root, "projects.json"), store.ProjectCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.ProjectsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Projects: []projects.ProjectRecord{record}})
	backends := mustReadJSON[store.BackendCatalog](t, filepath.Join(root, "backends.json"))
	for index := range backends.Instances {
		if backends.Instances[index].ProjectID == projectDemoApp {
			backends.Instances[index].ProjectRootHash = rootHash
		}
	}
	mustWriteJSON(t, filepath.Join(root, "backends.json"), backends)
	projectLedger, err := ledger.New(root, projectDemoApp, ledger.Options{Now: func() time.Time { parsed, _ := time.Parse(domain.TimestampLayout, version.ActivatedAt); return parsed }})
	if err != nil {
		t.Fatal(err)
	}
	if err := projectLedger.Initialize(ledger.Status{ProjectID: projectDemoApp, State: "active", Priority: "medium", SourcePath: canonical, UpdatedAt: version.ActivatedAt}, rootHash); err != nil {
		t.Fatal(err)
	}
	return record
}

func copyFixture(t *testing.T, root, name, fixture string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(testutil.RepoRoot(t), fixture))
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixture, err)
	}
	if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func authedJSONRequest(t *testing.T, server *Server, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return jsonRequest(t, server, true, method, path, body, headers)
}

func authedJSONRequestWithToken(t *testing.T, server *Server, method, path string, body any, headers map[string]string, token string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, nil)
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		request = httptest.NewRequest(method, path, bytes.NewReader(data))
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	return recorder
}

func jsonRequest(t *testing.T, server *Server, authenticated bool, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if authenticated {
		req.Header.Set("Authorization", "Bearer "+testToken)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	return rec
}

func createConversationForTest(t *testing.T, server *Server, presetID string, projectID *string, key string) string {
	t.Helper()
	selection := map[string]any{"preset_id": presetID}
	if projectID != nil {
		selection["project_id"] = *projectID
	}
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{"selection": selection}, map[string]string{"Idempotency-Key": key})
	if response.Code != http.StatusCreated {
		t.Fatalf("create conversation status = %d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, response, &envelope)
	return envelope.Data.ID
}

func createJobForTest(t *testing.T, server *Server, conversationID, key string) string {
	t.Helper()
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationID+"/jobs", map[string]any{"prompt": "test prompt"}, map[string]string{"Idempotency-Key": key})
	if response.Code != http.StatusAccepted {
		t.Fatalf("create job status = %d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, response, &envelope)
	return envelope.Data.ID
}

func assertSuccessRecorder(t *testing.T, recorder *httptest.ResponseRecorder, status int) {
	t.Helper()
	if recorder.Code != status {
		t.Fatalf("status = %d, want %d body=%s", recorder.Code, status, recorder.Body.String())
	}
	var envelope SuccessEnvelope
	decodeJSONResponse(t, recorder, &envelope)
	if envelope.Data == nil || recorder.Header().Get("X-Request-ID") == "" {
		t.Fatalf("invalid success envelope: %s", recorder.Body.String())
	}
}

func assertErrorRecorder(t *testing.T, recorder *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if recorder.Code != status {
		t.Fatalf("status = %d, want %d body=%s", recorder.Code, status, recorder.Body.String())
	}
	var envelope ErrorEnvelope
	decodeJSONResponse(t, recorder, &envelope)
	if envelope.Error.Code != code || envelope.Error.RequestID == "" {
		t.Fatalf("error = %+v, want code %q with request id", envelope.Error, code)
	}
}

func assertRouteOutcome(t *testing.T, server *Server, path string, authenticated bool, wantStatus int, wantCode string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authenticated {
		req.Header.Set("Authorization", "Bearer "+testToken)
	}
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	if rec.Header().Get("X-Request-ID") == "" {
		t.Fatal("response omitted X-Request-ID")
	}
	if wantCode == "" {
		var envelope SuccessEnvelope
		decodeJSONResponse(t, rec, &envelope)
		if envelope.Data == nil {
			t.Fatalf("success envelope omitted data: %s", rec.Body.String())
		}
		return
	}
	var envelope ErrorEnvelope
	decodeJSONResponse(t, rec, &envelope)
	if envelope.Error.Code != wantCode || envelope.Error.RequestID == "" {
		t.Fatalf("error = %+v, want code %q with request id", envelope.Error, wantCode)
	}
}

func decodeJSONResponse(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("unmarshal %s: %v", rec.Body.String(), err)
	}
}

func mustReadJSON[T any](t *testing.T, path string) T {
	t.Helper()
	value, err := store.ReadJSON[T](path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return value
}

func mustMarshalJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal JSON: %v", err)
	}
	return data
}

func mustWriteJSON(t *testing.T, path string, value any) {
	t.Helper()
	if err := store.WriteJSONAtomic(path, value); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

var _ jobs.Record
