package api

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/jobs"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

func TestSupportedAttachmentClassesUploadClaimAndAuthenticatedRead(t *testing.T) {
	t.Parallel()

	fixtures := []struct {
		name      string
		mediaType string
		content   []byte
	}{
		{name: "notes.txt", mediaType: "text/plain", content: []byte("plain text attachment")},
		{name: "photo.png", mediaType: "image/png", content: append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, 512)...)},
		{name: "scan.pdf", mediaType: "application/pdf", content: append([]byte("%PDF-1.4\n"), make([]byte, 512)...)},
		{name: "audio.wav", mediaType: "audio/wave", content: append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 512)...)},
		{name: "video.mp4", mediaType: "video/mp4", content: append([]byte("\x00\x00\x00\x18ftypmp42"), make([]byte, 512)...)},
	}
	server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
	conversationID := createAttachmentConversation(t, server, "key-attachment-conversation-classes")
	uploadIDs := make([]string, 0, len(fixtures))
	for index, fixture := range fixtures {
		uploadID := reserveUploadForTest(t, server, service, fixture.name, fixture.mediaType, int64(len(fixture.content)), fmt.Sprintf("key-attachment-class-upload-%d", index))
		if response := putUploadContentForTest(t, server, uploadID, fixture.content); response.Code != http.StatusCreated {
			t.Fatalf("PUT %s status=%d body=%s", fixture.name, response.Code, response.Body.String())
		}
		uploadIDs = append(uploadIDs, uploadID)
	}
	jobID := createAttachmentJob(t, server, conversationID, uploadIDs, "key-attachment-class-job")
	for index, uploadID := range uploadIDs {
		assertUploadState(t, service, uploadID, uploads.StateClaimed)
		response := getMediaForTest(t, server, deterministicMediaID(uploadID), "")
		if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), fixtures[index].content) {
			t.Fatalf("GET %s status=%d body-length=%d", fixtures[index].name, response.Code, response.Body.Len())
		}
	}
	prompt := jobPrompt(mustReadJSON[messageCatalog](t, service.Paths().Messages).Messages, jobID)
	if len(prompt.Attachments) != len(fixtures) {
		t.Fatalf("job attachments=%d, want %d", len(prompt.Attachments), len(fixtures))
	}
}

func TestAttachmentClaimPreparationAndCompletionConsumption(t *testing.T) {
	t.Parallel()

	server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
	conversationID := createAttachmentConversation(t, server, "key-attachment-conversation-1")
	content := []byte{0, 1, 2, 3, 4}
	uploadID := reserveUploadForTest(t, server, service, "scan.bin", "application/octet-stream", int64(len(content)), "key-attachment-upload-1")
	if response := putUploadContentForTest(t, server, uploadID, content); response.Code != http.StatusCreated {
		t.Fatalf("PUT status=%d body=%s", response.Code, response.Body.String())
	}
	jobID := createAttachmentJob(t, server, conversationID, []string{uploadID}, "key-attachment-job-1")

	prompt := jobPrompt(mustReadJSON[messageCatalog](t, service.Paths().Messages).Messages, jobID)
	paths, err := service.prepareAttachmentPaths(jobID, prompt.Attachments)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != service.uploadContentPath(uploadID) {
		t.Fatalf("attachment paths=%v", paths)
	}

	work := mustReadJSON[store.WorkCatalog](t, service.Paths().Work)
	for index := range work.Jobs {
		if work.Jobs[index].JobID == jobID {
			work.Jobs[index].State = "working"
		}
	}
	if err := store.WriteJSONAtomic(service.Paths().Work, work); err != nil {
		t.Fatal(err)
	}
	state, _, err := service.finalizeRuntimeSuccess(jobID)
	if err != nil || state != "completed" {
		t.Fatalf("state=%s err=%v", state, err)
	}
	work = mustReadJSON[store.WorkCatalog](t, service.Paths().Work)
	for _, upload := range work.Uploads {
		if upload.UploadID != uploadID {
			continue
		}
		if upload.State != uploads.StateConsumed || upload.ConsumedAt == nil || upload.ClaimedJobID == nil || *upload.ClaimedJobID != jobID {
			t.Fatalf("consumed upload=%+v", upload)
		}
		return
	}
	t.Fatal("upload not found")
}

func TestAttachmentClaimIsAtomicAndRuntimeBoundaryFailsBeforeClaim(t *testing.T) {
	t.Parallel()

	t.Run("missing attachment rolls back all claims", func(t *testing.T) {
		server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
		conversationID := createAttachmentConversation(t, server, "key-attachment-conversation-atomic")
		uploadID := reserveUploadForTest(t, server, service, "one.bin", "application/octet-stream", 1, "key-attachment-upload-atomic")
		if response := putUploadContentForTest(t, server, uploadID, []byte{0}); response.Code != http.StatusCreated {
			t.Fatalf("PUT status=%d", response.Code)
		}
		response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationID+"/jobs", map[string]any{
			"prompt": "inspect", "attachments": []string{uploadID, "upl_aaaaaaaaaaaaaaaa"},
		}, map[string]string{"Idempotency-Key": "key-attachment-job-atomic"})
		assertErrorRecorder(t, response, http.StatusBadRequest, "invalid_request")
		assertUploadState(t, service, uploadID, uploads.StateClaimable)
	})

	t.Run("installed runtime boundary refuses before claim", func(t *testing.T) {
		fake := derbyruntime.NewFakeRuntime()
		server, service := newRuntimeCatalogServer(t, seedCatalogState(t, seedOptions{}), fake, 1)
		conversationID := createAttachmentConversation(t, server, "key-attachment-conversation-boundary")
		uploadID := reserveUploadForTest(t, server, service, "one.bin", "application/octet-stream", 1, "key-attachment-upload-boundary")
		if response := putUploadContentForTest(t, server, uploadID, []byte{0}); response.Code != http.StatusCreated {
			t.Fatalf("PUT status=%d body=%s", response.Code, response.Body.String())
		}
		response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationID+"/jobs", map[string]any{
			"prompt": "inspect", "attachments": []string{uploadID},
		}, map[string]string{"Idempotency-Key": "key-attachment-job-boundary"})
		assertErrorRecorder(t, response, http.StatusUnprocessableEntity, "capability_unavailable")
		assertUploadState(t, service, uploadID, uploads.StateClaimable)
		if len(fake.Attempts()) != 0 {
			t.Fatalf("runtime attempts=%d, want zero", len(fake.Attempts()))
		}
	})
}

func TestFailedAttachmentJobRetryTransfersClaimAtomically(t *testing.T) {
	t.Parallel()

	server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
	conversationID := createAttachmentConversation(t, server, "key-attachment-conversation-retry")
	uploadID := reserveUploadForTest(t, server, service, "retry.bin", "application/octet-stream", 1, "key-attachment-upload-retry")
	if response := putUploadContentForTest(t, server, uploadID, []byte{0}); response.Code != http.StatusCreated {
		t.Fatalf("PUT status=%d body=%s", response.Code, response.Body.String())
	}
	sourceJobID := createAttachmentJob(t, server, conversationID, []string{uploadID}, "key-attachment-source-retry")
	work := mustReadJSON[store.WorkCatalog](t, service.Paths().Work)
	for index := range work.Jobs {
		if work.Jobs[index].JobID == sourceJobID {
			work.Jobs[index].State = "failed"
		}
	}
	if err := store.WriteJSONAtomic(service.Paths().Work, work); err != nil {
		t.Fatal(err)
	}
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+sourceJobID+"/retry", nil, map[string]string{"Idempotency-Key": "key-attachment-retry-job"})
	if response.Code != http.StatusAccepted {
		t.Fatalf("retry status=%d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, response, &envelope)
	work = mustReadJSON[store.WorkCatalog](t, service.Paths().Work)
	for _, upload := range work.Uploads {
		if upload.UploadID != uploadID {
			continue
		}
		if upload.State != uploads.StateClaimed || upload.ClaimedJobID == nil || *upload.ClaimedJobID != envelope.Data.ID {
			t.Fatalf("retried claim=%+v target=%s", upload, envelope.Data.ID)
		}
		return
	}
	t.Fatal("upload not found")
}

func TestPersistedAttachmentJobPreparesPathsAtInternalRuntimeBoundary(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t, seedOptions{})
	firstServer, service := newCatalogTestServer(t, root, nil)
	conversationID := createAttachmentConversation(t, firstServer, "key-attachment-conversation-restart")
	uploadID := reserveUploadForTest(t, firstServer, service, "restart.bin", "application/octet-stream", 5, "key-attachment-upload-restart")
	if response := putUploadContentForTest(t, firstServer, uploadID, []byte{0, 1, 2, 3, 4}); response.Code != http.StatusCreated {
		t.Fatalf("PUT status=%d body=%s", response.Code, response.Body.String())
	}
	jobID := createAttachmentJob(t, firstServer, conversationID, []string{uploadID}, "key-attachment-job-restart")
	if err := firstServer.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	fake := derbyruntime.NewFakeRuntime()
	secondServer, secondService := newRuntimeCatalogServer(t, root, fake, 1)
	run := waitFakeRun(t, fake, jobID)
	request := run.Request()
	if len(request.AttachmentPaths) != 1 || request.AttachmentPaths[0] != secondService.uploadContentPath(uploadID) {
		t.Fatalf("launch attachment paths=%v", request.AttachmentPaths)
	}
	run.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn, StopReason: "end_turn"})
	waitJobState(t, secondServer, jobID, jobs.StateCompleted)
	assertUploadState(t, secondService, uploadID, uploads.StateConsumed)
}

func TestAttachmentPreparationRefusesContentIdentityChange(t *testing.T) {
	t.Parallel()

	server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
	conversationID := createAttachmentConversation(t, server, "key-attachment-conversation-tamper")
	uploadID := reserveUploadForTest(t, server, service, "tamper.bin", "application/octet-stream", 5, "key-attachment-upload-tamper")
	if response := putUploadContentForTest(t, server, uploadID, []byte{0, 1, 2, 3, 4}); response.Code != http.StatusCreated {
		t.Fatalf("PUT status=%d", response.Code)
	}
	jobID := createAttachmentJob(t, server, conversationID, []string{uploadID}, "key-attachment-job-tamper")
	if err := os.WriteFile(service.uploadContentPath(uploadID), []byte{4, 3, 2, 1, 0}, 0o600); err != nil {
		t.Fatal(err)
	}
	prompt := jobPrompt(mustReadJSON[messageCatalog](t, service.Paths().Messages).Messages, jobID)
	if _, err := service.prepareAttachmentPaths(jobID, prompt.Attachments); err == nil {
		t.Fatal("expected attachment hash mismatch refusal")
	}
}

func createAttachmentConversation(t *testing.T, server *Server, key string) string {
	t.Helper()
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
		"selection": map[string]any{"preset_id": presetPiChat},
	}, map[string]string{"Idempotency-Key": key})
	if response.Code != http.StatusCreated {
		t.Fatalf("create conversation status=%d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, response, &envelope)
	return envelope.Data.ID
}

func createAttachmentJob(t *testing.T, server *Server, conversationID string, uploadIDs []string, key string) string {
	t.Helper()
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationID+"/jobs", map[string]any{
		"prompt": "inspect", "attachments": uploadIDs,
	}, map[string]string{"Idempotency-Key": key})
	if response.Code != http.StatusAccepted {
		t.Fatalf("create job status=%d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, response, &envelope)
	return envelope.Data.ID
}

func assertUploadState(t *testing.T, service *CatalogService, uploadID string, want uploads.State) {
	t.Helper()
	work := mustReadJSON[store.WorkCatalog](t, service.Paths().Work)
	for _, upload := range work.Uploads {
		if upload.UploadID == uploadID {
			if upload.State != want {
				t.Fatalf("upload state=%s, want %s", upload.State, want)
			}
			return
		}
	}
	t.Fatal("upload not found")
}

func TestDirectBackendAcceptsAttachmentsWithoutRelay(t *testing.T) {
	t.Parallel()

	server, service := newRuntimeCatalogServer(t, seedCatalogState(t, seedOptions{}), derbyruntime.NewFakeRuntime(), 1)
	conversationResponse := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
		"selection": map[string]any{"preset_id": "preset_20260712aa01c004"},
	}, map[string]string{"Idempotency-Key": "key-direct-attach-conversation"})
	if conversationResponse.Code != http.StatusCreated {
		t.Fatalf("create conversation status=%d body=%s", conversationResponse.Code, conversationResponse.Body.String())
	}
	var conversationEnvelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, conversationResponse, &conversationEnvelope)
	png := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, []byte("pixels")...)
	uploadID := reserveUploadForTest(t, server, service, "shot.png", "image/png", int64(len(png)), "key-direct-attach-upload")
	if response := putUploadContentForTest(t, server, uploadID, png); response.Code != http.StatusCreated {
		t.Fatalf("PUT status=%d body=%s", response.Code, response.Body.String())
	}
	jobResponse := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationEnvelope.Data.ID+"/jobs", map[string]any{
		"prompt":      "what is this",
		"attachments": []string{uploadID},
	}, map[string]string{"Idempotency-Key": "key-direct-attach-job"})
	if jobResponse.Code != http.StatusAccepted {
		t.Fatalf("create job status=%d body=%s", jobResponse.Code, jobResponse.Body.String())
	}
}

func TestRenameAndDeleteConversationLifecycle(t *testing.T) {
	t.Parallel()

	server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
	create := func(key string) string {
		response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
			"selection": map[string]any{"preset_id": presetPiChat},
		}, map[string]string{"Idempotency-Key": key})
		if response.Code != http.StatusCreated {
			t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
		}
		var envelope struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		decodeJSONResponse(t, response, &envelope)
		return envelope.Data.ID
	}
	first := create("key-rename-delete-first")
	second := create("key-rename-delete-second")

	renameResponse := authedJSONRequest(t, server, http.MethodPatch, "/api/v1/conversations/"+first, map[string]any{
		"title": "Renamed chat",
	}, nil)
	if renameResponse.Code != http.StatusOK {
		t.Fatalf("rename status=%d body=%s", renameResponse.Code, renameResponse.Body.String())
	}
	var renamed struct {
		Data struct {
			Title string `json:"title"`
		} `json:"data"`
	}
	decodeJSONResponse(t, renameResponse, &renamed)
	if renamed.Data.Title != "Renamed chat" {
		t.Fatalf("title=%q", renamed.Data.Title)
	}

	listResponse := authedJSONRequest(t, server, http.MethodGet, "/api/v1/conversations", nil, nil)
	var listEnvelope struct {
		Data struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"data"`
	}
	decodeJSONResponse(t, listResponse, &listEnvelope)
	if len(listEnvelope.Data.Items) != 2 {
		t.Fatalf("list count=%d", len(listEnvelope.Data.Items))
	}

	// The first conversation has a queued job-less state; deleting is allowed
	// only when no jobs reference it. First conversation: no jobs yet.
	deleteResponse := authedJSONRequest(t, server, http.MethodDelete, "/api/v1/conversations/"+first, nil, map[string]string{})
	if deleteResponse.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d body=%s", deleteResponse.Code, deleteResponse.Body.String())
	}
	if again := authedJSONRequest(t, server, http.MethodDelete, "/api/v1/conversations/"+first, nil, map[string]string{}); again.Code != http.StatusNotFound {
		t.Fatalf("repeat delete status=%d", again.Code)
	}
	if got := authedJSONRequest(t, server, http.MethodGet, "/api/v1/conversations/"+first, nil, nil); got.Code != http.StatusNotFound {
		t.Fatalf("get deleted status=%d", got.Code)
	}
	if got := authedJSONRequest(t, server, http.MethodGet, "/api/v1/conversations/"+first+"/jobs", nil, nil); got.Code != http.StatusNotFound {
		t.Fatalf("jobs of deleted status=%d", got.Code)
	}
	if got := authedJSONRequest(t, server, http.MethodPatch, "/api/v1/conversations/"+first, map[string]any{"title": "x"}, nil); got.Code != http.StatusNotFound {
		t.Fatalf("rename deleted status=%d", got.Code)
	}
	listResponse = authedJSONRequest(t, server, http.MethodGet, "/api/v1/conversations", nil, nil)
	decodeJSONResponse(t, listResponse, &listEnvelope)
	if len(listEnvelope.Data.Items) != 1 || listEnvelope.Data.Items[0].ID != second {
		t.Fatalf("list after delete=%v", listEnvelope.Data.Items)
	}

	// A rename that would blank the title is a typed invalid request.
	if blank := authedJSONRequest(t, server, http.MethodPatch, "/api/v1/conversations/"+second, map[string]any{"title": "  "}, nil); blank.Code != http.StatusBadRequest {
		t.Fatalf("blank rename status=%d", blank.Code)
	}
}

func TestDeleteConversationRefusesWhileJobActive(t *testing.T) {
	t.Parallel()

	server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
	_ = service
	conversationResponse := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations", map[string]any{
		"selection": map[string]any{"preset_id": presetPiChat},
	}, map[string]string{"Idempotency-Key": "key-delete-active-conversation"})
	if conversationResponse.Code != http.StatusCreated {
		t.Fatalf("create conversation status=%d", conversationResponse.Code)
	}
	var conversationEnvelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, conversationResponse, &conversationEnvelope)
	jobResponse := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversationEnvelope.Data.ID+"/jobs", map[string]any{
		"prompt": "queued forever without a runtime",
	}, map[string]string{"Idempotency-Key": "key-delete-active-job"})
	if jobResponse.Code != http.StatusAccepted {
		t.Fatalf("create job status=%d body=%s", jobResponse.Code, jobResponse.Body.String())
	}
	deleteResponse := authedJSONRequest(t, server, http.MethodDelete, "/api/v1/conversations/"+conversationEnvelope.Data.ID, nil, map[string]string{})
	if deleteResponse.Code != http.StatusConflict {
		t.Fatalf("delete status=%d body=%s", deleteResponse.Code, deleteResponse.Body.String())
	}
}
