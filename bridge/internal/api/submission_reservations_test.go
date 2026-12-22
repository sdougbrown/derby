package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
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

func reserveSubmissionForTest(t *testing.T, catalog *CatalogService, sessionID, submissionID, fingerprint, blobID string) string {
	t.Helper()
	attemptID, err := catalog.ReserveAttempt(SubmissionReservationInput{
		SessionID:    sessionID,
		SubmissionID: submissionID,
		Method:       "run/prompt",
		Fingerprint:  fingerprint,
		BlobIDs:      []string{blobID},
	})
	if err != nil {
		t.Fatalf("reserve %s: %v", submissionID, err)
	}
	return attemptID
}

func findReservation(state uploadCatalog, submissionID string) (submissionReservation, bool) {
	for _, reservation := range state.SubmissionReservations {
		if reservation.SubmissionID == submissionID {
			return reservation, true
		}
	}
	return submissionReservation{}, false
}

func findReservationAttempt(state uploadCatalog, attemptID string) (submissionReservation, bool) {
	for _, reservation := range state.SubmissionReservations {
		if reservation.AttemptID == attemptID {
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

func TestUploadMaintenanceTickRunsHook(t *testing.T) {
	_, catalog := newUploadHandler(t, seedCatalogState(t), nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ticked := make(chan struct{})
	var once sync.Once
	hook := func(context.Context) error {
		once.Do(func() { close(ticked) })
		return nil
	}
	done := catalog.runUploadSweeper(ctx, time.Millisecond, hook)
	select {
	case <-ticked:
	case <-time.After(5 * time.Second):
		t.Fatal("upload maintenance tick never ran the hook")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("upload maintenance did not stop")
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
	internalBlob := putReservationUpload(t, handler, catalog, "reconcile-internal")

	reserveSubmissionForTest(t, catalog, "session", "accepted", submissionFingerprint("accepted"), acceptedBlob)
	reserveSubmissionForTest(t, catalog, "session", "refused", submissionFingerprint("refused"), refusedBlob)
	reserveSubmissionForTest(t, catalog, "session", "unknown", submissionFingerprint("unknown"), unknownBlob)
	reserveSubmissionForTest(t, catalog, "session", "lookup-error", submissionFingerprint("lookup-error"), errorBlob)
	reserveSubmissionForTest(t, catalog, "session", "session-not-found", submissionFingerprint("session-not-found"), missingBlob)
	reserveSubmissionForTest(t, catalog, "session", "busy", submissionFingerprint("busy"), busyBlob)
	reserveSubmissionForTest(t, catalog, "session", "internal-error", submissionFingerprint("internal-error"), internalBlob)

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
		case "internal-error":
			return SubmissionResult{Status: "refused", ErrorCode: "internal_error"}, nil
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

	for _, submissionID := range []string{"refused", "session-not-found"} {
		if _, found := findReservation(state, submissionID); found {
			t.Fatalf("%s reservation was not cleared", submissionID)
		}
	}
	if refusedUpload := findUploadRecord(t, state, refusedBlob); refusedUpload.Retention != nil {
		t.Fatalf("refused upload retained: %+v", refusedUpload.Retention)
	}
	if missingUpload := findUploadRecord(t, state, missingBlob); missingUpload.Retention != nil {
		t.Fatalf("session_not_found upload retained: %+v", missingUpload.Retention)
	}

	for _, submissionID := range []string{"unknown", "lookup-error", "busy", "internal-error"} {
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
	if len(calls) != 7 {
		t.Fatalf("lookup calls = %v, want seven submissions", calls)
	}
}

func TestRetentionFailureRetriesNotExpires(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	handler, catalog := newUploadHandler(t, seedCatalogState(t), func() time.Time { return now })
	blob := putReservationUpload(t, handler, catalog, "retention-retry")
	attemptID := reserveSubmissionForTest(t, catalog, "session", "retention", submissionFingerprint("retention"), blob)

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

	if err := catalog.AcceptAttempt(attemptID, SubmissionReceipt{RunID: "run-retry"}); err == nil {
		t.Fatal("accept succeeded despite retention failure")
	}
	state = loadReservationCatalog(t, catalog)
	record, ok := findReservationAttempt(state, attemptID)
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
	record, ok = findReservationAttempt(state, attemptID)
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
	if _, ok := findReservationAttempt(state, attemptID); ok {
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
	reserveSubmissionForTest(t, catalog, "session", "sweep-sub", submissionFingerprint("sweep"), reservedBlob)

	now = now.Add(48 * time.Hour)
	if rec := getUploadForTest(t, handler, reservedBlob); rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"state":"published"`)) {
		t.Fatalf("reserved upload status: %d %s", rec.Code, rec.Body.String())
	}
	mediaID := "med_" + strings.TrimPrefix(reservedBlob, "upl_")
	if rec := getMediaForTest(t, handler, mediaID, ""); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), reservationTestPNG) {
		t.Fatalf("reserved media: %d", rec.Code)
	}
	if _, err := catalog.ResolveUploadAttachments(t.Context(), "session", []string{reservedBlob}); err != nil {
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
	reserveSubmissionForTest(t, catalog, "session", "expired", submissionFingerprint("expired"), blob)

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

func TestReconcileAmbiguousGroupStaysReserved(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	handler, catalog := newUploadHandler(t, seedCatalogState(t), func() time.Time { return now })
	firstBlob := putReservationUpload(t, handler, catalog, "ambiguous-first")
	secondBlob := putReservationUpload(t, handler, catalog, "ambiguous-second")
	firstAttempt := reserveSubmissionForTest(t, catalog, "session", "ambiguous", submissionFingerprint("first"), firstBlob)
	secondAttempt := reserveSubmissionForTest(t, catalog, "session", "ambiguous", submissionFingerprint("second"), secondBlob)

	lookup := func(context.Context, string, string) (SubmissionResult, error) {
		return SubmissionResult{Status: "accepted", RunID: "run-shared"}, nil
	}
	if err := catalog.ReconcileSubmissions(t.Context(), lookup); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	state := loadReservationCatalog(t, catalog)
	for _, attemptID := range []string{firstAttempt, secondAttempt} {
		record, ok := findReservationAttempt(state, attemptID)
		if !ok {
			t.Fatalf("ambiguous attempt %s was released or accepted", attemptID)
		}
		if record.Receipt != nil {
			t.Fatalf("ambiguous attempt %s recorded receipt %+v", attemptID, record.Receipt)
		}
	}
	for _, blob := range []string{firstBlob, secondBlob} {
		if upload := findUploadRecord(t, state, blob); upload.Retention != nil {
			t.Fatalf("ambiguous upload %s retained: %+v", blob, upload.Retention)
		}
	}
	now = now.Add(48 * time.Hour)
	if err := catalog.SweepExpiredUploads(); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	for _, blob := range []string{firstBlob, secondBlob} {
		if _, err := os.Stat(catalog.uploadContentPath(blob)); err != nil {
			t.Fatalf("ambiguous reserved upload %s swept: %v", blob, err)
		}
	}
}

func TestReconcileIdenticalGroupRetainsAll(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	handler, catalog := newUploadHandler(t, seedCatalogState(t), func() time.Time { return now })
	firstBlob := putReservationUpload(t, handler, catalog, "identical-first")
	secondBlob := putReservationUpload(t, handler, catalog, "identical-second")
	firstAttempt := reserveSubmissionForTest(t, catalog, "session", "identical", submissionFingerprint("same"), firstBlob)
	secondAttempt := reserveSubmissionForTest(t, catalog, "session", "identical", submissionFingerprint("same"), secondBlob)

	lookup := func(context.Context, string, string) (SubmissionResult, error) {
		return SubmissionResult{Status: "accepted", RunID: "run-shared"}, nil
	}
	if err := catalog.ReconcileSubmissions(t.Context(), lookup); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	state := loadReservationCatalog(t, catalog)
	for _, attemptID := range []string{firstAttempt, secondAttempt} {
		if _, ok := findReservationAttempt(state, attemptID); ok {
			t.Fatalf("identical attempt %s remained", attemptID)
		}
	}
	for _, blob := range []string{firstBlob, secondBlob} {
		upload := findUploadRecord(t, state, blob)
		if upload.Retention == nil || upload.Retention.SessionID != "session" ||
			upload.Retention.SubmissionID != "identical" || upload.Retention.RunID != "run-shared" {
			t.Fatalf("identical upload %s retention = %+v", blob, upload.Retention)
		}
		if _, err := os.Stat(catalog.uploadContentPath(blob)); err != nil {
			t.Fatalf("identical upload %s content missing: %v", blob, err)
		}
	}
}

func TestReconcileRetryAfterRetainedAcceptanceStaysReserved(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	handler, catalog := newUploadHandler(t, seedCatalogState(t), func() time.Time { return now })
	acceptedBlob := putReservationUpload(t, handler, catalog, "retained-accepted")
	conflictingBlob := putReservationUpload(t, handler, catalog, "retained-conflicting")
	acceptedAttempt := reserveSubmissionForTest(t, catalog, "session", "retained", submissionFingerprint("accepted"), acceptedBlob)
	conflictingAttempt := reserveSubmissionForTest(t, catalog, "session", "retained", submissionFingerprint("conflicting"), conflictingBlob)

	if err := catalog.AcceptAttempt(acceptedAttempt, SubmissionReceipt{RunID: "run-accepted"}); err != nil {
		t.Fatalf("accept attempt: %v", err)
	}
	state := loadReservationCatalog(t, catalog)
	if _, ok := findReservationAttempt(state, acceptedAttempt); ok {
		t.Fatal("accepted attempt remained")
	}
	if len(state.SubmissionAcceptances) != 1 {
		t.Fatalf("acceptance notes = %+v, want one", state.SubmissionAcceptances)
	}
	note := state.SubmissionAcceptances[0]
	if note.SessionID != "session" || note.SubmissionID != "retained" || note.Fingerprint != submissionFingerprint("accepted") {
		t.Fatalf("acceptance note = %+v", note)
	}
	if want := now.Add(submissionReservationTTL).Format(domain.TimestampLayout); note.ExpiresAt != want {
		t.Fatalf("acceptance note expires_at = %s, want %s", note.ExpiresAt, want)
	}

	lookup := func(context.Context, string, string) (SubmissionResult, error) {
		return SubmissionResult{Status: "accepted", RunID: "run-accepted"}, nil
	}
	if err := catalog.ReconcileSubmissions(t.Context(), lookup); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	state = loadReservationCatalog(t, catalog)
	record, ok := findReservationAttempt(state, conflictingAttempt)
	if !ok {
		t.Fatal("conflicting attempt was released or accepted")
	}
	if record.Receipt != nil {
		t.Fatalf("conflicting attempt recorded receipt %+v", record.Receipt)
	}
	if upload := findUploadRecord(t, state, conflictingBlob); upload.Retention != nil {
		t.Fatalf("conflicting blob retained: %+v", upload.Retention)
	}
	if upload := findUploadRecord(t, state, acceptedBlob); upload.Retention == nil || upload.Retention.RunID != "run-accepted" {
		t.Fatalf("accepted blob retention = %+v", upload.Retention)
	}

	now = now.Add(8 * 24 * time.Hour)
	if err := catalog.SweepExpiredUploads(); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	state = loadReservationCatalog(t, catalog)
	if len(state.SubmissionAcceptances) != 0 {
		t.Fatalf("expired acceptance notes remained: %+v", state.SubmissionAcceptances)
	}
	if _, ok := findReservationAttempt(state, conflictingAttempt); ok {
		t.Fatal("expired conflicting attempt remained after sweep")
	}
}

func TestReserveAttemptRacesSweep(t *testing.T) {
	const attempts = 24
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var phase atomic.Int32
	var clockCalls atomic.Int64
	var nearExpiry, expiredTime time.Time
	captured := make(chan struct{})
	clock := func() time.Time {
		switch phase.Load() {
		case 0:
			return base
		case 1:
			if clockCalls.Add(1) == attempts {
				close(captured)
			}
			return nearExpiry
		default:
			return expiredTime
		}
	}
	handler, catalog := newUploadHandler(t, seedCatalogState(t), clock)
	blobs := make([]string, attempts)
	for i := range attempts {
		blobs[i] = putReservationUpload(t, handler, catalog, fmt.Sprintf("race-attempt-%d", i))
	}
	uploadTTL := time.Duration(catalog.config.Limits.Uploads.UnclaimedRetentionSeconds) * time.Second
	nearExpiry = base.Add(uploadTTL - time.Second)
	expiredTime = base.Add(uploadTTL + 2*uploadSweepInterval)

	stop := make(chan struct{})
	sweepErr := make(chan error, 1)
	var sweepWG sync.WaitGroup
	sweepWG.Add(1)
	go func() {
		defer sweepWG.Done()
		<-captured
		phase.Store(2)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := catalog.SweepExpiredUploads(); err != nil {
				select {
				case sweepErr <- err:
				default:
				}
				return
			}
			runtime.Gosched()
		}
	}()
	phase.Store(1)

	type reserveResult struct {
		attemptID string
		blob      string
		err       error
	}
	results := make([]reserveResult, attempts)
	var reserveWG sync.WaitGroup
	for i := range attempts {
		reserveWG.Add(1)
		go func() {
			defer reserveWG.Done()
			attemptID, err := catalog.ReserveAttempt(SubmissionReservationInput{
				SessionID:    "session",
				SubmissionID: fmt.Sprintf("race-attempt-%d", i),
				Method:       "run/prompt",
				Fingerprint:  submissionFingerprint(fmt.Sprintf("race-attempt-%d", i)),
				BlobIDs:      []string{blobs[i]},
			})
			results[i] = reserveResult{attemptID: attemptID, blob: blobs[i], err: err}
		}()
	}
	reserveWG.Wait()
	close(stop)
	sweepWG.Wait()
	select {
	case err := <-sweepErr:
		t.Fatalf("concurrent sweep failed: %v", err)
	default:
	}

	successes := 0
	retained := make(map[string]string)
	for i, result := range results {
		if result.err != nil {
			continue
		}
		successes++
		resolved, err := catalog.ReadAttemptUploads(t.Context(), result.attemptID)
		if err != nil {
			t.Fatalf("read reservation %d after sweep: %v", i, err)
		}
		if len(resolved) != 1 || !bytes.Equal(resolved[0].Data, reservationTestPNG) {
			t.Fatalf("reservation %d resolved = %+v", i, resolved)
		}
		runID := fmt.Sprintf("run-%d", i)
		if err := catalog.AcceptAttempt(result.attemptID, SubmissionReceipt{RunID: runID}); err != nil {
			t.Fatalf("accept reservation %d: %v", i, err)
		}
		retained[result.blob] = runID
	}
	if successes == 0 {
		t.Fatal("no reservation succeeded during concurrent sweep")
	}
	state := loadReservationCatalog(t, catalog)
	if len(state.SubmissionReservations) != 0 {
		t.Fatalf("reservations remained: %+v", state.SubmissionReservations)
	}
	for blob, runID := range retained {
		upload := findUploadRecord(t, state, blob)
		if upload.Retention == nil || upload.Retention.RunID != runID {
			t.Fatalf("upload %s retention = %+v, want %s", blob, upload.Retention, runID)
		}
		if _, err := os.Stat(catalog.uploadContentPath(blob)); err != nil {
			t.Fatalf("upload %s content missing: %v", blob, err)
		}
	}
}
