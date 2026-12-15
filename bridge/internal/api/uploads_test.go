package api

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func reserveUploadForTest(t *testing.T, server http.Handler, service *CatalogService, filename, mediaType string, sizeBytes int64, idempotencyKey string) string {
	t.Helper()
	rec := uploadRequest(t, server, http.MethodPost, "/api/v1/uploads",
		map[string]any{"filename": filename, "media_type": mediaType, "size_bytes": sizeBytes},
		map[string]string{"Idempotency-Key": idempotencyKey})
	if rec.Code != http.StatusCreated {
		t.Fatalf("reserve status = %d body=%s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, rec, &envelope)
	return envelope.Data.ID
}

func putUploadContentForTest(t *testing.T, server http.Handler, uploadID string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/uploads/"+uploadID, bytes.NewReader(content))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Length", strconv.Itoa(len(content)))
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	return rec
}

func getUploadForTest(t *testing.T, server http.Handler, uploadID string) *httptest.ResponseRecorder {
	t.Helper()
	return uploadRequest(t, server, http.MethodGet, "/api/v1/uploads/"+uploadID, nil, nil)
}

func getMediaForTest(t *testing.T, server http.Handler, mediaID, rangeHeader string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/media/"+mediaID, nil)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	return rec
}

// Reserve
// ---------------------------------------------------------------------------

func TestReserveUploadValid(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 1024, "key-reserve-1")
	if uploadID == "" {
		t.Fatal("empty upload id")
	}
	if !strings.HasPrefix(uploadID, "upl_") {
		t.Fatalf("invalid upload id: %s", uploadID)
	}

	// Verify in work catalog
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	found := false
	for _, u := range work.Uploads {
		if u.UploadID == uploadID {
			found = true
			if u.State != uploads.StateReserved {
				t.Fatalf("state = %s, want reserved", u.State)
			}
			if u.ByteLength != 1024 {
				t.Fatalf("byte_length = %d, want 1024", u.ByteLength)
			}
			break
		}
	}
	if !found {
		t.Fatal("upload not in work catalog")
	}
}

func TestReserveUploadIdempotentReplay(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 1024, "key-idem-1")

	replay := uploadRequest(t, server, http.MethodPost, "/api/v1/uploads",
		map[string]any{"filename": "test.bin", "media_type": "application/octet-stream", "size_bytes": 1024},
		map[string]string{"Idempotency-Key": "key-idem-1"})
	if replay.Code != http.StatusCreated || replay.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay status=%d headers=%v body=%s", replay.Code, replay.Header(), replay.Body.String())
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, replay, &envelope)
	if envelope.Data.ID != uploadID {
		t.Fatalf("replay upload ID=%s, want %s", envelope.Data.ID, uploadID)
	}
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	if len(work.Uploads) != 1 {
		t.Fatalf("upload records=%d, want one", len(work.Uploads))
	}
}

func TestReserveUploadIdempotencyConflict(t *testing.T) {
	t.Parallel()

	server, _ := newUploadHandler(t, seedCatalogState(t), nil)
	reserveUploadForTest(t, server, nil, "test.bin", "application/octet-stream", 1024, "key-conflict-1")

	// Different payload same key = conflict
	rec := uploadRequest(t, server, http.MethodPost, "/api/v1/uploads",
		map[string]any{"filename": "different.bin", "media_type": "application/octet-stream", "size_bytes": 2048},
		map[string]string{"Idempotency-Key": "key-conflict-1"})
	assertErrorRecorder(t, rec, http.StatusConflict, "idempotency_key_conflict")
}

func TestReserveUploadInvalidRequest(t *testing.T) {
	t.Parallel()

	server, _ := newUploadHandler(t, seedCatalogState(t), nil)

	// Missing filename
	rec := uploadRequest(t, server, http.MethodPost, "/api/v1/uploads",
		map[string]any{"media_type": "application/octet-stream", "size_bytes": 1024},
		map[string]string{"Idempotency-Key": "key-inv-1"})
	assertErrorRecorder(t, rec, http.StatusBadRequest, "invalid_request")

	// Missing media_type
	rec = uploadRequest(t, server, http.MethodPost, "/api/v1/uploads",
		map[string]any{"filename": "test.bin", "size_bytes": 1024},
		map[string]string{"Idempotency-Key": "key-inv-2"})
	assertErrorRecorder(t, rec, http.StatusBadRequest, "invalid_request")

	// size_bytes = 0
	rec = uploadRequest(t, server, http.MethodPost, "/api/v1/uploads",
		map[string]any{"filename": "test.bin", "media_type": "application/octet-stream", "size_bytes": 0},
		map[string]string{"Idempotency-Key": "key-inv-3"})
	assertErrorRecorder(t, rec, http.StatusBadRequest, "invalid_request")

	rec = uploadRequest(t, server, http.MethodPost, "/api/v1/uploads",
		map[string]any{"filename": "test.bin", "media_type": "not-a-media-type", "size_bytes": 1},
		map[string]string{"Idempotency-Key": "key-inv-media-1"})
	assertErrorRecorder(t, rec, http.StatusUnsupportedMediaType, "unsupported_media_type")

	rec = uploadRequest(t, server, http.MethodPost, "/api/v1/uploads",
		map[string]any{"filename": "test.bin", "media_type": "application/octet-stream", "size_bytes": 26214401},
		map[string]string{"Idempotency-Key": "key-inv-large-1"})
	assertErrorRecorder(t, rec, http.StatusRequestEntityTooLarge, "request_too_large")
}

func TestReserveUploadInvalidIdempotencyKey(t *testing.T) {
	t.Parallel()

	server, _ := newUploadHandler(t, seedCatalogState(t), nil)

	rec := uploadRequest(t, server, http.MethodPost, "/api/v1/uploads",
		map[string]any{"filename": "test.bin", "media_type": "application/octet-stream", "size_bytes": 1024},
		map[string]string{"Idempotency-Key": "invalid key with spaces"})
	assertErrorRecorder(t, rec, http.StatusBadRequest, "invalid_idempotency_key")
}

// ---------------------------------------------------------------------------
// PUT upload content
// ---------------------------------------------------------------------------

func TestPutUploadContentSuccess(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 5, "key-put-1")

	// Use binary content that won't be detected as text
	content := []byte{0x00, 0x01, 0x02, 0x03, 0x04}
	rec := putUploadContentForTest(t, server, uploadID, content)
	if rec.Code != http.StatusCreated {
		t.Fatalf("put status = %d body=%s", rec.Code, rec.Body.String())
	}

	// Verify upload is now claimable
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for _, u := range work.Uploads {
		if u.UploadID == uploadID {
			if u.State != uploads.StateClaimable {
				t.Fatalf("state = %s, want claimable", u.State)
			}
			if u.ByteLength != 5 {
				t.Fatalf("byte_length = %d, want 5", u.ByteLength)
			}
			if u.SHA256 == nil {
				t.Fatal("sha256 is nil")
			}
			return
		}
	}
	t.Fatal("upload not found")
}

func TestPutUploadContentExpiredAndOversizedFraming(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	server, service := newUploadHandler(t, seedCatalogState(t), func() time.Time { return now })
	expiredID := reserveUploadForTest(t, server, service, "expired.bin", "application/octet-stream", 1, "key-put-expired-1")
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for index := range work.Uploads {
		if work.Uploads[index].UploadID == expiredID {
			work.Uploads[index].ExpiresAt = now.Add(-time.Second).Format(domain.TimestampLayout)
		}
	}
	if err := store.WriteJSONAtomic(service.uploadCatalogPath(), work); err != nil {
		t.Fatal(err)
	}
	assertErrorRecorder(t, putUploadContentForTest(t, server, expiredID, []byte{0}), http.StatusGone, "upload_expired")

	uploadID := reserveUploadForTest(t, server, service, "large.bin", "application/octet-stream", 1, "key-put-framing-large-1")
	request := httptest.NewRequest(http.MethodPut, "/api/v1/uploads/"+uploadID, bytes.NewReader(nil))
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set("Content-Length", "26214401")
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	assertErrorRecorder(t, response, http.StatusRequestEntityTooLarge, "request_too_large")
	assertUploadState(t, service, uploadID, uploads.StateReserved)
}

func TestPutUploadContentWrongContentType(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 5, "key-put-wc-1")

	req := httptest.NewRequest(http.MethodPut, "/api/v1/uploads/"+uploadID, bytes.NewReader([]byte("hello")))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	assertErrorRecorder(t, rec, http.StatusUnsupportedMediaType, "unsupported_media_type")
}

func TestPutUploadContentNotFound(t *testing.T) {
	t.Parallel()

	server, _ := newUploadHandler(t, seedCatalogState(t), nil)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/uploads/upl_nonexistent1234567890", bytes.NewReader([]byte("hello")))
	req.Header.Set("Content-Type", "application/octet-stream")
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	assertErrorRecorder(t, rec, http.StatusNotFound, "not_found")
}

func TestPutUploadContentDuplicate(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 5, "key-put-dup-1")

	// First PUT succeeds
	rec := putUploadContentForTest(t, server, uploadID, []byte{0x00, 0x01, 0x02, 0x03, 0x04})
	if rec.Code != http.StatusCreated {
		t.Fatalf("first put status = %d", rec.Code)
	}

	// Second PUT should fail
	rec = putUploadContentForTest(t, server, uploadID, []byte{0x00, 0x01, 0x02, 0x03, 0x04})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate put status = %d, want 409 body=%s", rec.Code, rec.Body.String())
	}
}

func TestPutUploadContentShortWrite(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 10, "key-put-short-1")

	rec := putUploadContentForTest(t, server, uploadID, []byte("short"))
	assertErrorRecorder(t, rec, http.StatusUnprocessableEntity, "upload_length_mismatch")
}

func TestPutUploadContentLongWrite(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 3, "key-put-long-1")

	rec := putUploadContentForTest(t, server, uploadID, []byte("muchlonger"))
	assertErrorRecorder(t, rec, http.StatusUnprocessableEntity, "upload_length_mismatch")
}

// ---------------------------------------------------------------------------
// GET upload
// ---------------------------------------------------------------------------

func TestGetUploadSuccess(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 1024, "key-get-1")

	rec := getUploadForTest(t, server, uploadID)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d body=%s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Data struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"data"`
	}
	decodeJSONResponse(t, rec, &envelope)
	if envelope.Data.ID != uploadID {
		t.Fatalf("upload id mismatch: %s != %s", envelope.Data.ID, uploadID)
	}
	if envelope.Data.State != "reserved" {
		t.Fatalf("state = %s, want reserved", envelope.Data.State)
	}
}

func TestGetUploadNotFound(t *testing.T) {
	t.Parallel()

	server, _ := newUploadHandler(t, seedCatalogState(t), nil)

	rec := getUploadForTest(t, server, "upl_nonexistent1234567890")
	assertErrorRecorder(t, rec, http.StatusNotFound, "not_found")
}

// ---------------------------------------------------------------------------
// GET media
// ---------------------------------------------------------------------------

func TestGetMediaNotFound(t *testing.T) {
	t.Parallel()

	server, _ := newUploadHandler(t, seedCatalogState(t), nil)

	rec := getMediaForTest(t, server, "med_nonexistent1234567890", "")
	assertErrorRecorder(t, rec, http.StatusNotFound, "not_found")
}

// ---------------------------------------------------------------------------
// Filename sanitisation
// ---------------------------------------------------------------------------

func TestFilenameSanitisation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		input    string
		expected string
	}{
		{"hello.txt", "hello.txt"},
		{"../evil.txt", "_evil.txt"},
		{"\nheader\ninject.txt", "_header_inject.txt"},
		{"file with spaces.txt", "file_with_spaces.txt"},
		{"", "upload"},
		{"...hidden", "hidden"},
	}
	for _, tt := range tests {
		got := safeNormalizeFilename(tt.input)
		if got != tt.expected {
			t.Errorf("safeNormalizeFilename(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

// ---------------------------------------------------------------------------
// Sweep and expiry
// ---------------------------------------------------------------------------

func TestSweepExpiredReservedUpload(t *testing.T) {
	t.Parallel()

	fixedTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	server, service := newUploadHandler(t, seedCatalogState(t), func() time.Time { return fixedTime })

	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 100, "key-sweep-1")

	// Manually set expires_at to the past
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for i, u := range work.Uploads {
		if u.UploadID == uploadID {
			u.ExpiresAt = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Format(domain.TimestampLayout)
			work.Uploads[i] = u
			break
		}
	}
	if err := store.WriteJSONAtomic(service.uploadCatalogPath(), work); err != nil {
		t.Fatalf("write work: %v", err)
	}

	// Fast forward time
	fixedTime = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	service.SweepExpiredUploads()

	// Verify upload is swept
	work = mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for _, u := range work.Uploads {
		if u.UploadID == uploadID {
			if u.State != uploads.StateSwept {
				t.Fatalf("state = %s, want swept", u.State)
			}
			return
		}
	}
	t.Fatal("upload not found after sweep")
}

func TestSweepDoesNotExpireWritingUpload(t *testing.T) {
	t.Parallel()

	fixedTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	server, service := newUploadHandler(t, seedCatalogState(t), func() time.Time { return fixedTime })

	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 100, "key-sweep-write-1")

	// Transition to writing
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for i, u := range work.Uploads {
		if u.UploadID == uploadID {
			u.State = uploads.StateWriting
			work.Uploads[i] = u
			break
		}
	}
	if err := store.WriteJSONAtomic(service.uploadCatalogPath(), work); err != nil {
		t.Fatalf("write work: %v", err)
	}

	fixedTime = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	service.SweepExpiredUploads()

	work = mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for _, u := range work.Uploads {
		if u.UploadID == uploadID {
			if u.State != uploads.StateWriting {
				t.Fatalf("writing upload state = %s, want writing", u.State)
			}
			return
		}
	}
	t.Fatal("upload not found")
}

// ---------------------------------------------------------------------------
// Reconciliation
// ---------------------------------------------------------------------------

func TestReconcileInterruptedWritingUpload(t *testing.T) {
	t.Parallel()

	fixedTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	server, service := newUploadHandler(t, seedCatalogState(t), func() time.Time { return fixedTime })

	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 5, "key-recon-1")

	// Create content file
	uploadsDir := service.uploadsDir()
	if err := os.MkdirAll(uploadsDir, 0o700); err != nil {
		t.Fatalf("mkdir uploads dir: %v", err)
	}
	contentPath := filepath.Join(uploadsDir, uploadID+".bin")
	if err := os.WriteFile(contentPath, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write content: %v", err)
	}

	// Transition to writing
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for i, u := range work.Uploads {
		if u.UploadID == uploadID {
			u.State = uploads.StateWriting
			work.Uploads[i] = u
			break
		}
	}
	if err := store.WriteJSONAtomic(service.uploadCatalogPath(), work); err != nil {
		t.Fatalf("write work: %v", err)
	}

	// Reconcile
	service.ReconcileInterruptedUploads()

	// Should be claimable now
	work = mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for _, u := range work.Uploads {
		if u.UploadID == uploadID {
			if u.State != uploads.StateClaimable {
				t.Fatalf("reconciled state = %s, want claimable", u.State)
			}
			return
		}
	}
	t.Fatal("upload not found after reconciliation")
}

// ---------------------------------------------------------------------------
// Symlink refusal
// ---------------------------------------------------------------------------

func TestSymlinkRefusal(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 5, "key-sym-1")

	// Create a symlink instead of regular file
	uploadsDir := service.uploadsDir()
	targetPath := filepath.Join(uploadsDir, uploadID+".bin")
	if err := os.MkdirAll(uploadsDir, 0o700); err != nil {
		t.Fatalf("mkdir uploads dir: %v", err)
	}
	if err := os.Symlink("/tmp/evil", targetPath); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	// GET media should refuse symlink
	rec := getMediaForTest(t, server, "med_"+strings.TrimPrefix(uploadID, "upl_"), "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("symlink media status = %d, want 404", rec.Code)
	}
}

// ---------------------------------------------------------------------------
// Deterministic media ID
// ---------------------------------------------------------------------------

func TestDeterministicMediaID(t *testing.T) {
	t.Parallel()
	uploadID := "upl_abcdef1234567890"
	mediaID := deterministicMediaID(uploadID)
	if mediaID != "med_abcdef1234567890" {
		t.Fatalf("media ID = %s, want med_abcdef1234567890", mediaID)
	}
}

// ---------------------------------------------------------------------------
// Concurrent PUT / sweep
// ---------------------------------------------------------------------------

func TestConcurrentPutAndSweep(t *testing.T) {
	t.Parallel()

	var clockMu sync.RWMutex
	fixedTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := func() time.Time {
		clockMu.RLock()
		defer clockMu.RUnlock()
		return fixedTime
	}
	server, service := newUploadHandler(t, seedCatalogState(t), now)

	// Reserve
	uploadID := reserveUploadForTest(t, server, service, "test.bin", "application/octet-stream", 5, "key-conc-1")

	// Manually set to reserved with past expiry
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for i, u := range work.Uploads {
		if u.UploadID == uploadID {
			u.State = uploads.StateReserved
			u.ExpiresAt = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Format(domain.TimestampLayout)
			work.Uploads[i] = u
			break
		}
	}
	if err := store.WriteJSONAtomic(service.uploadCatalogPath(), work); err != nil {
		t.Fatalf("write work: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	// Concurrent PUT
	wg.Add(1)
	go func() {
		defer wg.Done()
		rec := putUploadContentForTest(t, server, uploadID, []byte("hello"))
		if rec.Code == http.StatusConflict || rec.Code == http.StatusGone {
			// Expected: sweep may have run first
			return
		}
		if rec.Code != http.StatusCreated {
			errCh <- fmt.Errorf("concurrent put status = %d", rec.Code)
		}
	}()

	// Concurrent sweep
	wg.Add(1)
	go func() {
		defer wg.Done()
		clockMu.Lock()
		fixedTime = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
		clockMu.Unlock()
		if err := service.SweepExpiredUploads(); err != nil {
			errCh <- fmt.Errorf("sweep: %w", err)
		}
	}()

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}

func TestPutUploadResponseIsPublishedAndMediaSupportsRanges(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	content := []byte{0, 1, 2, 3, 4}
	uploadID := reserveUploadForTest(t, server, service, "recording.bin", "application/octet-stream", int64(len(content)), "key-media-range-1")
	put := putUploadContentForTest(t, server, uploadID, content)
	if put.Code != http.StatusCreated {
		t.Fatalf("put status=%d body=%s", put.Code, put.Body.String())
	}
	var putEnvelope struct {
		Data struct {
			State   string `json:"state"`
			SHA256  string `json:"sha256"`
			MediaID string `json:"media_id"`
		} `json:"data"`
	}
	decodeJSONResponse(t, put, &putEnvelope)
	if putEnvelope.Data.State != "published" || len(putEnvelope.Data.SHA256) != 64 || putEnvelope.Data.MediaID == "" {
		t.Fatalf("unexpected PUT response: %+v", putEnvelope.Data)
	}

	full := getMediaForTest(t, server, putEnvelope.Data.MediaID, "")
	if full.Code != http.StatusOK || !bytes.Equal(full.Body.Bytes(), content) {
		t.Fatalf("full status=%d body=%v", full.Code, full.Body.Bytes())
	}
	if full.Header().Get("Accept-Ranges") != "bytes" || full.Header().Get("ETag") != `"`+putEnvelope.Data.SHA256+`"` {
		t.Fatalf("full media headers=%v", full.Header())
	}
	if got := full.Header().Get("Content-Disposition"); got != `attachment; filename="recording.bin"` {
		t.Fatalf("Content-Disposition=%q", got)
	}

	partial := getMediaForTest(t, server, putEnvelope.Data.MediaID, "bytes=1-3")
	if partial.Code != http.StatusPartialContent || !bytes.Equal(partial.Body.Bytes(), content[1:4]) {
		t.Fatalf("partial status=%d body=%v", partial.Code, partial.Body.Bytes())
	}
	if got := partial.Header().Get("Content-Range"); got != "bytes 1-3/5" {
		t.Fatalf("Content-Range=%q", got)
	}

	suffix := getMediaForTest(t, server, putEnvelope.Data.MediaID, "bytes=-2")
	if suffix.Code != http.StatusPartialContent || !bytes.Equal(suffix.Body.Bytes(), content[3:]) {
		t.Fatalf("suffix status=%d body=%v", suffix.Code, suffix.Body.Bytes())
	}

	invalid := getMediaForTest(t, server, putEnvelope.Data.MediaID, "bytes=0-1,3-4")
	assertErrorRecorder(t, invalid, http.StatusRequestedRangeNotSatisfiable, "range_not_satisfiable")
	if got := invalid.Header().Get("Content-Range"); got != "bytes */5" {
		t.Fatalf("invalid Content-Range=%q", got)
	}
}

func TestChunkedUploadStreamsWithBoundedReadBuffer(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	const size = 2 << 20
	uploadID := reserveUploadForTest(t, server, service, "large.bin", "application/octet-stream", size, "key-chunked-1")
	reader := &uploadChunkReader{remaining: size, chunk: 4096}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/uploads/"+uploadID, reader)
	req.ContentLength = -1
	req.Header.Del("Content-Length")
	req.Header.Set("Content-Type", "application/octet-stream")
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("chunked PUT status=%d body=%s", rec.Code, rec.Body.String())
	}
	if reader.maxRequest > 32<<10 {
		t.Fatalf("maximum read request=%d, want <=32768", reader.maxRequest)
	}
}

func TestUploadLengthAndMIMEFailuresAreTerminalAndUnpublished(t *testing.T) {
	t.Parallel()

	t.Run("length mismatch", func(t *testing.T) {
		server, service := newUploadHandler(t, seedCatalogState(t), nil)
		uploadID := reserveUploadForTest(t, server, service, "short.bin", "application/octet-stream", 5, "key-terminal-short-1")
		req := httptest.NewRequest(http.MethodPut, "/api/v1/uploads/"+uploadID, bytes.NewReader([]byte{1, 2, 3}))
		req.ContentLength = -1
		req.Header.Del("Content-Length")
		req.Header.Set("Content-Type", "application/octet-stream")
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		assertErrorRecorder(t, rec, http.StatusUnprocessableEntity, "upload_length_mismatch")
		assertUploadWriteFailedWithoutContent(t, service, uploadID)
	})

	t.Run("MIME mismatch", func(t *testing.T) {
		server, service := newUploadHandler(t, seedCatalogState(t), nil)
		content := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, 504)...)
		uploadID := reserveUploadForTest(t, server, service, "document.pdf", "application/pdf", int64(len(content)), "key-terminal-mime-1")
		rec := putUploadContentForTest(t, server, uploadID, content)
		assertErrorRecorder(t, rec, http.StatusUnsupportedMediaType, "unsupported_media_type")
		assertUploadWriteFailedWithoutContent(t, service, uploadID)
	})
}

func TestInterruptedPublishedUploadBecomesClaimableAfterRestart(t *testing.T) {
	t.Parallel()

	root := seedCatalogState(t)
	firstServer, service := newUploadHandler(t, root, nil)
	uploadID := reserveUploadForTest(t, firstServer, service, "restart.bin", "application/octet-stream", 5, "key-upload-restart-1")
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for index := range work.Uploads {
		if work.Uploads[index].UploadID == uploadID {
			work.Uploads[index].State = uploads.StateWriting
		}
	}
	if err := store.WriteJSONAtomic(service.uploadCatalogPath(), work); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(service.uploadContentPath(uploadID), []byte{0, 1, 2, 3, 4}, 0o600); err != nil {
		t.Fatal(err)
	}
	secondServer, secondService := newUploadHandler(t, root, nil)
	response := getUploadForTest(t, secondServer, uploadID)
	if response.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", response.Code, response.Body.String())
	}
	assertUploadState(t, secondService, uploadID, uploads.StateClaimable)
}

func TestUploadReconciliationRefusesUnsafeAndUnknownContent(t *testing.T) {
	t.Parallel()

	server, service := newUploadHandler(t, seedCatalogState(t), nil)
	uploadID := reserveUploadForTest(t, server, service, "unsafe.bin", "application/octet-stream", 5, "key-reconcile-unsafe-1")
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for index := range work.Uploads {
		if work.Uploads[index].UploadID == uploadID {
			work.Uploads[index].State = uploads.StateWriting
		}
	}
	if err := store.WriteJSONAtomic(service.uploadCatalogPath(), work); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(service.uploadsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	path := service.uploadContentPath(uploadID)
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := service.ReconcileInterruptedUploads(); err == nil {
		t.Fatal("expected unsafe content mode refusal")
	}
}

func TestGetUploadExpiresWithoutWaitingForSweeper(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	server, service := newUploadHandler(t, seedCatalogState(t), func() time.Time { return now })
	uploadID := reserveUploadForTest(t, server, service, "expires.bin", "application/octet-stream", 5, "key-get-expired-1")
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for index := range work.Uploads {
		if work.Uploads[index].UploadID == uploadID {
			work.Uploads[index].ExpiresAt = now.Add(-time.Second).Format(domain.TimestampLayout)
		}
	}
	if err := store.WriteJSONAtomic(service.uploadCatalogPath(), work); err != nil {
		t.Fatal(err)
	}
	response := getUploadForTest(t, server, uploadID)
	var body struct{ Data struct{ State string } }
	decodeJSONResponse(t, response, &body)
	if response.Code != http.StatusOK || body.Data.State != "expired" {
		t.Fatalf("expired GET: %d %s", response.Code, response.Body)
	}
}
func assertUploadState(t *testing.T, service *CatalogService, uploadID string, want uploads.State) {
	t.Helper()
	catalog := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	upload, index := findUpload(catalog.Uploads, uploadID)
	if index < 0 || upload.State != want {
		t.Fatalf("upload %s: state %s, want %s", uploadID, upload.State, want)
	}
}

func assertUploadWriteFailedWithoutContent(t *testing.T, service *CatalogService, uploadID string) {
	t.Helper()
	work := mustReadJSON[uploadCatalog](t, service.uploadCatalogPath())
	for _, upload := range work.Uploads {
		if upload.UploadID != uploadID {
			continue
		}
		if upload.State != uploads.StateWriteFailed || upload.SHA256 != nil {
			t.Fatalf("upload=%+v", upload)
		}
		if _, err := os.Stat(service.uploadContentPath(uploadID)); !os.IsNotExist(err) {
			t.Fatalf("content survived failed PUT: %v", err)
		}
		return
	}
	t.Fatal("upload not found")
}

type uploadChunkReader struct {
	remaining  int
	chunk      int
	maxRequest int
}

func (r *uploadChunkReader) Read(buffer []byte) (int, error) {
	if len(buffer) > r.maxRequest {
		r.maxRequest = len(buffer)
	}
	if r.remaining == 0 {
		return 0, io.EOF
	}
	count := len(buffer)
	if count > r.chunk {
		count = r.chunk
	}
	if count > r.remaining {
		count = r.remaining
	}
	for index := 0; index < count; index++ {
		buffer[index] = byte(index)
	}
	r.remaining -= count
	return count, nil
}
