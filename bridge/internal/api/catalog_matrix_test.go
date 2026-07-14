package api

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestStage2MutationRequestStatusMatrix(t *testing.T) {
	t.Parallel()

	t.Run("create conversation request errors", func(t *testing.T) {
		server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
		body := map[string]any{"selection": map[string]any{"preset_id": presetPiChat}}
		assertSuccessRecorder(t, authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", body, map[string]string{"Idempotency-Key": "matrix-conversation-success"}), http.StatusCreated)
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", body, map[string]string{"Idempotency-Key": "bad"}), http.StatusBadRequest, "invalid_idempotency_key")
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{}, map[string]string{"Idempotency-Key": "matrix-conversation-invalid"}), http.StatusBadRequest, "invalid_request")
		for index, model := range []string{"", strings.Repeat("m", 257)} {
			assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{"selection": map[string]any{"preset_id": presetPiChat, "model": model}}, map[string]string{"Idempotency-Key": fmt.Sprintf("matrix-conversation-model-%d", index)}), http.StatusBadRequest, "invalid_request")
		}
		assertErrorRecorder(t, jsonRequest(t, server, false, http.MethodPost, "/api/v1/conversations", body, map[string]string{"Idempotency-Key": "matrix-conversation-unauth"}), http.StatusUnauthorized, "unauthenticated")
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{"selection": map[string]any{"preset_id": presetPiChat}, "title": "different"}, map[string]string{"Idempotency-Key": "matrix-conversation-success"}), http.StatusConflict, "idempotency_key_conflict")
	})

	t.Run("create conversation service unavailable", func(t *testing.T) {
		root := seedCatalogState(t, seedOptions{})
		server, service := newCatalogTestServer(t, root, nil)
		if err := os.Remove(service.Paths().Version); err != nil {
			t.Fatalf("remove version: %v", err)
		}
		response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{"selection": map[string]any{"preset_id": presetPiChat}}, map[string]string{"Idempotency-Key": "matrix-conversation-unavailable"})
		assertErrorRecorder(t, response, http.StatusServiceUnavailable, "service_unavailable")
	})

	t.Run("create job request errors", func(t *testing.T) {
		server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
		conversationID := createConversationForTest(t, server, presetPiChat, nil, "matrix-job-conversation")
		path := "/api/v1/conversations/" + conversationID + "/jobs"
		assertSuccessRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, map[string]any{"prompt": "first"}, map[string]string{"Idempotency-Key": "matrix-job-success"}), http.StatusAccepted)
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, map[string]any{"prompt": "second"}, map[string]string{"Idempotency-Key": "matrix-job-active"}), http.StatusConflict, "state_conflict")
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, map[string]any{}, map[string]string{"Idempotency-Key": "matrix-job-invalid"}), http.StatusBadRequest, "invalid_request")
		for index, model := range []string{"", strings.Repeat("m", 257)} {
			assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, map[string]any{"prompt": "x", "overrides": map[string]any{"model": model}}, map[string]string{"Idempotency-Key": fmt.Sprintf("matrix-job-model-%d", index)}), http.StatusBadRequest, "invalid_request")
		}
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, map[string]any{"prompt": "x"}, map[string]string{"Idempotency-Key": "bad"}), http.StatusBadRequest, "invalid_idempotency_key")
		assertErrorRecorder(t, jsonRequest(t, server, false, http.MethodPost, path, map[string]any{"prompt": "x"}, map[string]string{"Idempotency-Key": "matrix-job-unauth"}), http.StatusUnauthorized, "unauthenticated")
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/conv_aaaaaaaaaaaaaaaa/jobs", map[string]any{"prompt": "x"}, map[string]string{"Idempotency-Key": "matrix-job-missing"}), http.StatusNotFound, "not_found")
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, map[string]any{"prompt": "x"}, map[string]string{"Idempotency-Key": "matrix-job-conversation"}), http.StatusConflict, "idempotency_key_conflict")
	})

	t.Run("create job locked and capability errors", func(t *testing.T) {
		t.Run("conversation locked", func(t *testing.T) {
			server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
			conversationID := createConversationForTest(t, server, presetPiChat, nil, "matrix-locked-conversation")
			jobID := createJobForTest(t, server, conversationID, "matrix-locked-first-job")
			assertSuccessRecorder(t, authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+jobID+"/cancel", nil, map[string]string{"Idempotency-Key": "matrix-locked-cancel"}), http.StatusAccepted)
			response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationID+"/jobs", map[string]any{"prompt": "change model", "overrides": map[string]any{"model": "anthropic/claude-sonnet-4"}}, map[string]string{"Idempotency-Key": "matrix-locked-second-job"})
			assertErrorRecorder(t, response, http.StatusConflict, "conversation_locked")
		})

		t.Run("capability unavailable", func(t *testing.T) {
			root := seedCatalogState(t, seedOptions{})
			seedRegisteredProject(t, root)
			server, service := newCatalogTestServer(t, root, nil)
			projectID := projectDemoApp
			conversationID := createConversationForTest(t, server, presetOpenCodeExec, &projectID, "matrix-capability-conversation")
			backends := mustReadJSON[store.BackendCatalog](t, service.Paths().Backends)
			backends.Instances = nil
			mustWriteJSON(t, service.Paths().Backends, backends)
			response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationID+"/jobs", map[string]any{"prompt": "missing instance"}, map[string]string{"Idempotency-Key": "matrix-capability-job"})
			assertErrorRecorder(t, response, http.StatusUnprocessableEntity, "capability_unavailable")
		})

		t.Run("incompatible selection", func(t *testing.T) {
			server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
			conversationID := createConversationForTest(t, server, presetPiChat, nil, "matrix-incompatible-conversation")
			response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationID+"/jobs", map[string]any{"prompt": "bad model", "overrides": map[string]any{"model": "unsupported/model"}}, map[string]string{"Idempotency-Key": "matrix-incompatible-job"})
			assertErrorRecorder(t, response, http.StatusUnprocessableEntity, "incompatible_selection")
		})

		t.Run("backend unavailable", func(t *testing.T) {
			server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
			conversationID := createConversationForTest(t, server, presetPiChat, nil, "matrix-backend-conversation")
			backends := mustReadJSON[store.BackendCatalog](t, service.Paths().Backends)
			backends.Backends[0].Availability = "unavailable"
			mustWriteJSON(t, service.Paths().Backends, backends)
			response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationID+"/jobs", map[string]any{"prompt": "backend unavailable"}, map[string]string{"Idempotency-Key": "matrix-backend-job"})
			assertErrorRecorder(t, response, http.StatusServiceUnavailable, "backend_unavailable")
		})

		t.Run("service unavailable", func(t *testing.T) {
			server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
			conversationID := createConversationForTest(t, server, presetPiChat, nil, "matrix-service-conversation")
			if err := os.Remove(service.Paths().Version); err != nil {
				t.Fatalf("remove version: %v", err)
			}
			response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationID+"/jobs", map[string]any{"prompt": "service unavailable"}, map[string]string{"Idempotency-Key": "matrix-service-job"})
			assertErrorRecorder(t, response, http.StatusServiceUnavailable, "service_unavailable")
		})
	})

	t.Run("cancel outcomes", func(t *testing.T) {
		server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
		conversationID := createConversationForTest(t, server, presetPiChat, nil, "matrix-cancel-conversation")
		jobID := createJobForTest(t, server, conversationID, "matrix-cancel-job")
		path := "/api/v1/jobs/" + jobID + "/cancel"
		assertSuccessRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, nil, map[string]string{"Idempotency-Key": "matrix-cancel-success"}), http.StatusAccepted)
		assertSuccessRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, nil, map[string]string{"Idempotency-Key": "matrix-cancel-terminal"}), http.StatusOK)
		assertErrorRecorder(t, jsonRequest(t, server, false, http.MethodPost, path, nil, map[string]string{"Idempotency-Key": "matrix-cancel-unauth"}), http.StatusUnauthorized, "unauthenticated")
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/job_aaaaaaaaaaaaaaaa/cancel", nil, map[string]string{"Idempotency-Key": "matrix-cancel-missing"}), http.StatusNotFound, "not_found")
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, nil, map[string]string{"Idempotency-Key": "matrix-cancel-conversation"}), http.StatusConflict, "idempotency_key_conflict")
	})

	t.Run("retry request errors", func(t *testing.T) {
		server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{fixtures: true}), nil)
		path := "/api/v1/jobs/" + failedJobFixtureID + "/retry"
		assertErrorRecorder(t, jsonRequest(t, server, false, http.MethodPost, path, nil, map[string]string{"Idempotency-Key": "matrix-retry-unauth"}), http.StatusUnauthorized, "unauthenticated")
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/job_aaaaaaaaaaaaaaaa/retry", nil, map[string]string{"Idempotency-Key": "matrix-retry-missing"}), http.StatusNotFound, "not_found")
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, nil, map[string]string{"Idempotency-Key": "bad"}), http.StatusBadRequest, "invalid_idempotency_key")
		createConversationForTest(t, server, presetPiChat, nil, "matrix-retry-conflict")
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, nil, map[string]string{"Idempotency-Key": "matrix-retry-conflict"}), http.StatusConflict, "idempotency_key_conflict")
		backends := mustReadJSON[store.BackendCatalog](t, service.Paths().Backends)
		backends.CapabilityRevision++
		mustWriteJSON(t, service.Paths().Backends, backends)
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, nil, map[string]string{"Idempotency-Key": "matrix-retry-capability"}), http.StatusUnprocessableEntity, "capability_unavailable")
		backends.CapabilityRevision--
		mustWriteJSON(t, service.Paths().Backends, backends)
		assertSuccessRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, nil, map[string]string{"Idempotency-Key": "matrix-retry-success"}), http.StatusAccepted)
		assertErrorRecorder(t, authedJSONRequest(t, server, http.MethodPost, path, nil, map[string]string{"Idempotency-Key": "matrix-retry-active"}), http.StatusConflict, "state_conflict")
	})
}
