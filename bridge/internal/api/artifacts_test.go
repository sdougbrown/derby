package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/events"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestArtifactPublicationListReadRangeAndEvent(t *testing.T) {
	t.Parallel()

	server, service := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
	jobID := createActiveArtifactJob(t, server, service, "key-artifact-conversation-1", "key-artifact-job-1")
	subscription, err := service.eventHub.Subscribe(jobID)
	if err != nil {
		t.Fatal(err)
	}
	defer subscription.Close()
	firstContent := []byte("artifact-one")
	first, err := service.publishArtifact(jobID, "one.txt", "text/plain", bytes.NewReader(firstContent))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case envelope := <-subscription.Events():
		if envelope.Type != events.EventTypeArtifactCreated {
			t.Fatalf("live event type=%s", envelope.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("artifact event was not published to live subscribers")
	}
	second, err := service.publishArtifact(jobID, "two.bin", "application/octet-stream", bytes.NewReader([]byte{0, 1, 2, 3, 4}))
	if err != nil {
		t.Fatal(err)
	}
	if replayed, err := service.publishArtifact(jobID, "one.txt", "text/plain", bytes.NewReader(firstContent)); err != nil || replayed != first {
		t.Fatalf("replayed=%+v err=%v", replayed, err)
	}

	list := authedJSONRequest(t, server, http.MethodGet, "/api/v1/jobs/"+jobID+"/artifacts?page_size=1", nil, nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", list.Code, list.Body.String())
	}
	var page struct {
		Data struct {
			Items []artifactView `json:"items"`
			Page  pageMetaView   `json:"page"`
		} `json:"data"`
	}
	decodeJSONResponse(t, list, &page)
	if len(page.Data.Items) != 1 || page.Data.Page.PageSize != 1 || page.Data.Page.NextPageToken == "" {
		t.Fatalf("page=%+v", page.Data)
	}
	next := authedJSONRequest(t, server, http.MethodGet, "/api/v1/jobs/"+jobID+"/artifacts?page_size=1&page_token="+page.Data.Page.NextPageToken, nil, nil)
	if next.Code != http.StatusOK {
		t.Fatalf("next status=%d body=%s", next.Code, next.Body.String())
	}
	page = struct {
		Data struct {
			Items []artifactView `json:"items"`
			Page  pageMetaView   `json:"page"`
		} `json:"data"`
	}{}
	decodeJSONResponse(t, next, &page)
	if len(page.Data.Items) != 1 || page.Data.Page.NextPageToken != "" {
		t.Fatalf("next page=%+v", page.Data)
	}

	full := getArtifactForTest(t, server, first.ArtifactID, "")
	if full.Code != http.StatusOK || !bytes.Equal(full.Body.Bytes(), firstContent) {
		t.Fatalf("full status=%d body=%q", full.Code, full.Body.Bytes())
	}
	if full.Header().Get("ETag") != `"`+first.SHA256+`"` || full.Header().Get("Content-Disposition") != `inline; filename="one.txt"` {
		t.Fatalf("headers=%v", full.Header())
	}
	partial := getArtifactForTest(t, server, second.ArtifactID, "bytes=1-3")
	if partial.Code != http.StatusPartialContent || !bytes.Equal(partial.Body.Bytes(), []byte{1, 2, 3}) || partial.Header().Get("Content-Range") != "bytes 1-3/5" {
		t.Fatalf("partial status=%d headers=%v body=%v", partial.Code, partial.Header(), partial.Body.Bytes())
	}
	invalid := getArtifactForTest(t, server, second.ArtifactID, "bytes=99-")
	assertErrorRecorder(t, invalid, http.StatusRequestedRangeNotSatisfiable, "range_not_satisfiable")
	if invalid.Header().Get("Content-Range") != "bytes */5" {
		t.Fatalf("invalid headers=%v", invalid.Header())
	}

	journal, err := service.openJobJournal(jobID)
	if err != nil {
		t.Fatal(err)
	}
	records, err := journal.Load()
	if err != nil {
		t.Fatal(err)
	}
	artifactEvents := map[string]int{}
	for _, envelope := range records {
		if envelope.Type != events.EventTypeArtifactCreated {
			continue
		}
		var payload events.ArtifactCreatedPayload
		if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		artifactEvents[payload.ArtifactID]++
	}
	if artifactEvents[first.ArtifactID] != 1 || artifactEvents[second.ArtifactID] != 1 {
		t.Fatalf("artifact events=%v", artifactEvents)
	}
}

func TestArtifactRoutesRequireAuthAndAuthoritativeJob(t *testing.T) {
	t.Parallel()

	server, _ := newCatalogTestServer(t, seedCatalogState(t, seedOptions{}), nil)
	for _, path := range []string{
		"/api/v1/jobs/job_aaaaaaaaaaaaaaaa/artifacts",
		"/api/v1/artifacts/art_aaaaaaaaaaaaaaaa",
	} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s status=%d", path, response.Code)
		}
	}
	missing := authedJSONRequest(t, server, http.MethodGet, "/api/v1/jobs/job_aaaaaaaaaaaaaaaa/artifacts", nil, nil)
	assertErrorRecorder(t, missing, http.StatusNotFound, "not_found")
	invalidPage := authedJSONRequest(t, server, http.MethodGet, "/api/v1/jobs/job_aaaaaaaaaaaaaaaa/artifacts?page_token=bad", nil, nil)
	assertErrorRecorder(t, invalidPage, http.StatusBadRequest, "invalid_pagination")
	invalidSize := authedJSONRequest(t, server, http.MethodGet, "/api/v1/jobs/job_aaaaaaaaaaaaaaaa/artifacts?page_size=0", nil, nil)
	assertErrorRecorder(t, invalidSize, http.StatusBadRequest, "invalid_request")
}

func TestArtifactsSurviveServerRestartAndTamperingIsNotServed(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t, seedOptions{})
	firstServer, firstService := newCatalogTestServer(t, root, nil)
	jobID := createActiveArtifactJob(t, firstServer, firstService, "key-artifact-conversation-restart", "key-artifact-job-restart")
	record, err := firstService.publishArtifact(jobID, "restart.bin", "application/octet-stream", bytes.NewReader([]byte{0, 1, 2, 3, 4}))
	if err != nil {
		t.Fatal(err)
	}
	if err := firstServer.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	secondServer, secondService := newCatalogTestServer(t, root, nil)
	response := getArtifactForTest(t, secondServer, record.ArtifactID, "")
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), []byte{0, 1, 2, 3, 4}) {
		t.Fatalf("restart read status=%d body=%v", response.Code, response.Body.Bytes())
	}
	contentPath := filepath.Join(secondService.config.Roots.StateRoot, "artifacts", record.JobID, record.ArtifactID+".bin")
	if err := os.WriteFile(contentPath, []byte{4, 3, 2, 1, 0}, 0o600); err != nil {
		t.Fatal(err)
	}
	response = getArtifactForTest(t, secondServer, record.ArtifactID, "")
	assertErrorRecorder(t, response, http.StatusNotFound, "not_found")
}

func createActiveArtifactJob(t *testing.T, server *Server, service *CatalogService, conversationKey, jobKey string) string {
	t.Helper()
	conversationID := createAttachmentConversation(t, server, conversationKey)
	jobID := createAttachmentJob(t, server, conversationID, nil, jobKey)
	work := mustReadJSON[store.WorkCatalog](t, service.Paths().Work)
	for index := range work.Jobs {
		if work.Jobs[index].JobID == jobID {
			work.Jobs[index].State = jobs.StateWorking
		}
	}
	if err := store.WriteJSONAtomic(service.Paths().Work, work); err != nil {
		t.Fatal(err)
	}
	return jobID
}

func getArtifactForTest(t *testing.T, server *Server, artifactID, rangeHeader string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/artifacts/"+artifactID, nil)
	request.Header.Set("Authorization", "Bearer "+testToken)
	if rangeHeader != "" {
		request.Header.Set("Range", rangeHeader)
	}
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}
