package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

var reservationTestPNG = []byte("\x89PNG\r\n\x1a\napi-reservation")

func submissionFingerprint(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

func putReservationUpload(t *testing.T, handler http.Handler, catalog *CatalogService, key string) string {
	t.Helper()
	id := reserveUploadForTest(t, handler, catalog, "photo.png", "image/png", int64(len(reservationTestPNG)), key)
	rec := putUploadContentForTest(t, handler, id, reservationTestPNG)
	if rec.Code != http.StatusCreated {
		t.Fatalf("put upload: %d %s", rec.Code, rec.Body.String())
	}
	return id
}

func reserveSubmissionForTest(t *testing.T, catalog *CatalogService, submissionID, fingerprint, blobID string) SubmissionKey {
	t.Helper()
	input := SubmissionReservationInput{
		SessionID:    "session",
		SubmissionID: submissionID,
		Method:       "run/prompt",
		Fingerprint:  fingerprint,
		BlobIDs:      []string{blobID},
	}
	owned, err := catalog.ReserveSubmission(input)
	if err != nil || !owned {
		t.Fatalf("reserve %s: owned=%v err=%v", submissionID, owned, err)
	}
	return SubmissionKey{SessionID: input.SessionID, SubmissionID: input.SubmissionID, Method: input.Method, Fingerprint: input.Fingerprint}
}

func findReservation(state uploadCatalog, submissionID string) (submissionReservation, bool) {
	for _, reservation := range state.SubmissionReservations {
		if reservation.SubmissionID == submissionID {
			return reservation, true
		}
	}
	return submissionReservation{}, false
}

func findUploadRecord(t *testing.T, state uploadCatalog, uploadID string) uploads.Record {
	t.Helper()
	for _, upload := range state.Uploads {
		if upload.UploadID == uploadID {
			return upload
		}
	}
	t.Fatalf("upload %s missing from catalog", uploadID)
	return uploads.Record{}
}

func loadReservationCatalog(t *testing.T, catalog *CatalogService) uploadCatalog {
	t.Helper()
	catalog.mu.RLock()
	defer catalog.mu.RUnlock()
	state, err := catalog.loadUploadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func writeReservationCatalog(t *testing.T, catalog *CatalogService, state uploadCatalog) {
	t.Helper()
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	if err := catalog.writeUploadSnapshot(state); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileSubmissionsAcceptedRefusedUnknown(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	handler, catalog := newUploadHandler(t, seedCatalogState(t), func() time.Time { return now })
	acceptedBlob := putReservationUpload(t, handler, catalog, "reconcile-accepted")
	refusedBlob := putReservationUpload(t, handler, catalog, "reconcile-refused")
	unknownBlob := putReservationUpload(t, handler, catalog, "reconcile-unknown")
	errorBlob := putReservationUpload(t, handler, catalog, "reconcile-error")
	missingBlob := putReservationUpload(t, handler, catalog, "reconcile-missing")
	busyBlob := putReservationUpload(t, handler, catalog, "reconcile-busy")

	reserveSubmissionForTest(t, catalog, "accepted", submissionFingerprint("accepted"), acceptedBlob)
	reserveSubmissionForTest(t, catalog, "refused", submissionFingerprint("refused"), refusedBlob)
	reserveSubmissionForTest(t, catalog, "unknown", submissionFingerprint("unknown"), unknownBlob)
	reserveSubmissionForTest(t, catalog, "lookup-error", submissionFingerprint("lookup-error"), errorBlob)
	reserveSubmissionForTest(t, catalog, "session-not-found", submissionFingerprint("session-not-found"), missingBlob)
	reserveSubmissionForTest(t, catalog, "busy", submissionFingerprint("busy"), busyBlob)

	calls := map[string]int{}
	lookup := func(_ context.Context, sessionID, submissionID string) (SubmissionResult, error) {
		calls[sessionID+"/"+submissionID]++
		switch submissionID {
		case "accepted":
			return SubmissionResult{Status: "accepted", RunID: "run-1"}, nil
		case "refused":
			return SubmissionResult{Status: "refused", ErrorCode: "invalid_params"}, nil
		case "unknown":
			return SubmissionResult{Status: "unknown"}, nil
		case "lookup-error":
			return SubmissionResult{}, errors.New("poo socket unavailable")
		case "session-not-found":
			return SubmissionResult{Status: "refused", ErrorCode: "session_not_found"}, nil
		case "busy":
			return SubmissionResult{Status: "refused", ErrorCode: "busy"}, nil
		default:
			t.Fatalf("unexpected lookup for %s", submissionID)
			return SubmissionResult{}, nil
		}
	}
	if err := catalog.ReconcileSubmissions(t.Context(), lookup); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	state := loadReservationCatalog(t, catalog)
	if _, found := findReservation(state, "accepted"); found {
		t.Fatal("accepted reservation was not cleared")
	}
	acceptedUpload := findUploadRecord(t, state, acceptedBlob)
	if acceptedUpload.Retention == nil || acceptedUpload.Retention.SessionID != "session" ||
		acceptedUpload.Retention.SubmissionID != "accepted" || acceptedUpload.Retention.RunID != "run-1" {
		t.Fatalf("accepted retention = %+v", acceptedUpload.Retention)
	}

	if _, found := findReservation(state, "refused"); found {
		t.Fatal("refused reservation was not cleared")
	}
	if refusedUpload := findUploadRecord(t, state, refusedBlob); refusedUpload.Retention != nil {
		t.Fatalf("refused upload retained: %+v", refusedUpload.Retention)
	}

	for _, submissionID := range []string{"unknown", "lookup-error", "session-not-found", "busy"} {
		if _, found := findReservation(state, submissionID); !found {
			t.Fatalf("%s reservation was released", submissionID)
		}
	}
	if upload := findUploadRecord(t, state, unknownBlob); upload.Retention != nil {
		t.Fatalf("unknown upload retained: %+v", upload.Retention)
	}
	for submissionID := range calls {
		if calls[submissionID] != 1 {
			t.Fatalf("lookup calls[%s] = %d, want 1", submissionID, calls[submissionID])
		}
	}
	if len(calls) != 6 {
		t.Fatalf("lookup calls = %v, want six submissions", calls)
	}
}

func TestRetentionFailureRetriesNotExpires(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	handler, catalog := newUploadHandler(t, seedCatalogState(t), func() time.Time { return now })
	blob := putReservationUpload(t, handler, catalog, "retention-retry")
	key := reserveSubmissionForTest(t, catalog, "retention", submissionFingerprint("retention"), blob)

	state := loadReservationCatalog(t, catalog)
	found := false
	for i := range state.Uploads {
		if state.Uploads[i].UploadID == blob {
			state.Uploads[i].State = uploads.StateExpired
			found = true
		}
	}
	if !found {
		t.Fatal("upload not found for retention failure setup")
	}
	writeReservationCatalog(t, catalog, state)

	if err := catalog.AcceptSubmission(key, SubmissionReceipt{RunID: "run-retry"}); err == nil {
		t.Fatal("accept succeeded despite retention failure")
	}
	state = loadReservationCatalog(t, catalog)
	record, ok := findReservation(state, "retention")
	if !ok || record.Receipt == nil || record.Receipt.RunID != "run-retry" {
		t.Fatalf("reservation after failed retention = %+v (found=%v)", record, ok)
	}
	if upload := findUploadRecord(t, state, blob); upload.Retention != nil {
		t.Fatalf("upload retained despite failure: %+v", upload.Retention)
	}

	now = now.Add(8 * 24 * time.Hour)
	if err := catalog.SweepExpiredUploads(); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	state = loadReservationCatalog(t, catalog)
	record, ok = findReservation(state, "retention")
	if !ok || record.Receipt == nil {
		t.Fatalf("receipted reservation expired: %+v (found=%v)", record, ok)
	}
	if _, err := os.Stat(catalog.uploadContentPath(blob)); err != nil {
		t.Fatalf("receipted upload content deleted: %v", err)
	}
	if err := catalog.ReconcileInterruptedUploads(); err != nil {
		t.Fatalf("reconcile interrupted uploads: %v", err)
	}
	if _, err := os.Stat(catalog.uploadContentPath(blob)); err != nil {
		t.Fatalf("reconcile deleted reserved upload content: %v", err)
	}

	state = loadReservationCatalog(t, catalog)
	for i := range state.Uploads {
		if state.Uploads[i].UploadID == blob {
			state.Uploads[i].State = uploads.StateClaimable
		}
	}
	writeReservationCatalog(t, catalog, state)

	called := false
	lookup := func(context.Context, string, string) (SubmissionResult, error) {
		called = true
		return SubmissionResult{}, nil
	}
	if err := catalog.ReconcileSubmissions(t.Context(), lookup); err != nil {
		t.Fatalf("retry reconcile: %v", err)
	}
	if called {
		t.Fatal("receipted reservation consulted session/submission")
	}
	state = loadReservationCatalog(t, catalog)
	if _, ok := findReservation(state, "retention"); ok {
		t.Fatal("receipted reservation remained after successful retention")
	}
	upload := findUploadRecord(t, state, blob)
	if upload.Retention == nil || upload.Retention.RunID != "run-retry" || upload.Retention.SubmissionID != "retention" {
		t.Fatalf("retried retention = %+v", upload.Retention)
	}
}

func TestSweepSkipsReservedBlobs(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	handler, catalog := newUploadHandler(t, seedCatalogState(t), func() time.Time { return now })
	reservedBlob := putReservationUpload(t, handler, catalog, "sweep-reserved")
	unreservedBlob := putReservationUpload(t, handler, catalog, "sweep-unreserved")
	reserveSubmissionForTest(t, catalog, "sweep-sub", submissionFingerprint("sweep"), reservedBlob)

	now = now.Add(48 * time.Hour)
	if rec := getUploadForTest(t, handler, reservedBlob); rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"state":"published"`)) {
		t.Fatalf("reserved upload status: %d %s", rec.Code, rec.Body.String())
	}
	mediaID := "med_" + strings.TrimPrefix(reservedBlob, "upl_")
	if rec := getMediaForTest(t, handler, mediaID, ""); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), reservationTestPNG) {
		t.Fatalf("reserved media: %d", rec.Code)
	}
	if _, err := catalog.ResolveAttachments(t.Context(), "session", []string{reservedBlob}); err != nil {
		t.Fatalf("reserved upload unresolvable after expiry: %v", err)
	}
	if rec := putUploadContentForTest(t, handler, reservedBlob, reservationTestPNG); rec.Code != http.StatusConflict || !bytes.Contains(rec.Body.Bytes(), []byte(`"state_conflict"`)) {
		t.Fatalf("reserved upload PUT: %d %s", rec.Code, rec.Body.String())
	}
	if err := catalog.ReconcileInterruptedUploads(); err != nil {
		t.Fatalf("reconcile interrupted uploads: %v", err)
	}
	if err := catalog.SweepExpiredUploads(); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	state := loadReservationCatalog(t, catalog)
	if _, found := findReservation(state, "sweep-sub"); !found {
		t.Fatal("live reservation was removed by sweep")
	}
	reservedUpload := findUploadRecord(t, state, reservedBlob)
	if reservedUpload.State != uploads.StateClaimable {
		t.Fatalf("reserved upload state = %s, want claimable", reservedUpload.State)
	}
	if _, err := os.Stat(catalog.uploadContentPath(reservedBlob)); err != nil {
		t.Fatalf("reserved upload content removed: %v", err)
	}
	unreservedUpload := findUploadRecord(t, state, unreservedBlob)
	if unreservedUpload.State != uploads.StateSwept {
		t.Fatalf("unreserved upload state = %s, want swept", unreservedUpload.State)
	}
	if _, err := os.Stat(catalog.uploadContentPath(unreservedBlob)); !os.IsNotExist(err) {
		t.Fatalf("unreserved upload content remains: %v", err)
	}
}

func TestExpiredReservationReleased(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	handler, catalog := newUploadHandler(t, seedCatalogState(t), func() time.Time { return now })
	blob := putReservationUpload(t, handler, catalog, "expired-reservation")
	reserveSubmissionForTest(t, catalog, "expired", submissionFingerprint("expired"), blob)

	now = now.Add(7*24*time.Hour + time.Hour)
	if rec := getUploadForTest(t, handler, blob); rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"state":"expired"`)) {
		t.Fatalf("expired reservation upload status: %d %s", rec.Code, rec.Body.String())
	}
	if err := catalog.SweepExpiredUploads(); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	state := loadReservationCatalog(t, catalog)
	if _, found := findReservation(state, "expired"); found {
		t.Fatal("expired reservation was not released by sweep")
	}
	upload := findUploadRecord(t, state, blob)
	if upload.State != uploads.StateSwept {
		t.Fatalf("upload state after expired reservation = %s, want swept", upload.State)
	}
	if _, err := os.Stat(catalog.uploadContentPath(blob)); !os.IsNotExist(err) {
		t.Fatalf("expired reservation upload content remains: %v", err)
	}
}
