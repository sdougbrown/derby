package api

import (
	"context"
	"crypto/rand"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

const (
	submissionReservationTTL = 7 * 24 * time.Hour
	crockfordBase32          = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

var ulidPattern = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)

// SubmissionReservationInput describes a durable reservation made before a
// prompt or message with blob attachments is forwarded upstream.
type SubmissionReservationInput struct {
	SessionID    string
	SubmissionID string
	Method       string
	Fingerprint  string
	BlobIDs      []string
}

// UploadDigest is the immutable content identity of one claimable upload.
type UploadDigest struct {
	MediaType string
	SHA256    string
}

// SubmissionReceipt is the native acceptance of a reservation attempt.
type SubmissionReceipt struct {
	RunID   string `json:"run_id,omitempty"`
	InputID string `json:"input_id,omitempty"`
}

func (r SubmissionReceipt) Validate() error {
	if (r.RunID == "") == (r.InputID == "") {
		return domain.ValidationError{Field: "receipt", Code: "invalid_value", Message: "receipt requires exactly one of run_id or input_id"}
	}
	return nil
}

// SubmissionResult is the outcome reported by session/submission.
type SubmissionResult struct {
	Status    string `json:"status"`
	RunID     string `json:"run_id,omitempty"`
	InputID   string `json:"input_id,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
}

// submissionAcceptance attributes an accepted (session, submission) to the
// attempt fingerprint that received its receipt.
type submissionAcceptance struct {
	SessionID    string `json:"session_id"`
	SubmissionID string `json:"submission_id"`
	Fingerprint  string `json:"fingerprint"`
	ExpiresAt    string `json:"expires_at"`
}

func (a submissionAcceptance) Validate() error {
	if strings.TrimSpace(a.SessionID) == "" {
		return domain.ValidationError{Field: "session_id", Code: "invalid_value", Message: "must be nonblank"}
	}
	if !validSubmissionID(a.SubmissionID) {
		return domain.ValidationError{Field: "submission_id", Code: "invalid_value", Message: "must be nonblank and at most 128 bytes"}
	}
	if err := domain.ValidateHex64("fingerprint", a.Fingerprint); err != nil {
		return err
	}
	return domain.ValidateTimestamp("expires_at", a.ExpiresAt)
}

func (a submissionAcceptance) live(now time.Time) bool {
	expiresAt, err := time.Parse(domain.TimestampLayout, a.ExpiresAt)
	if err != nil {
		return false
	}
	return now.UTC().Before(expiresAt)
}

type submissionReservation struct {
	AttemptID    string             `json:"attempt_id"`
	SessionID    string             `json:"session_id"`
	SubmissionID string             `json:"submission_id"`
	Method       string             `json:"method"`
	Fingerprint  string             `json:"fingerprint"`
	BlobIDs      []string           `json:"blob_ids"`
	ReservedAt   string             `json:"reserved_at"`
	ExpiresAt    string             `json:"expires_at"`
	Receipt      *SubmissionReceipt `json:"receipt,omitempty"`
}

func (r submissionReservation) Validate() error {
	if !validAttemptID(r.AttemptID) {
		return domain.ValidationError{Field: "attempt_id", Code: "invalid_identifier", Message: r.AttemptID}
	}
	if strings.TrimSpace(r.SessionID) == "" {
		return domain.ValidationError{Field: "session_id", Code: "invalid_value", Message: "must be nonblank"}
	}
	if !validSubmissionID(r.SubmissionID) {
		return domain.ValidationError{Field: "submission_id", Code: "invalid_value", Message: "must be nonblank and at most 128 bytes"}
	}
	if r.Method != "run/prompt" && r.Method != "run/message" {
		return domain.ValidationError{Field: "method", Code: "invalid_enum", Message: r.Method}
	}
	if err := domain.ValidateHex64("fingerprint", r.Fingerprint); err != nil {
		return err
	}
	if len(r.BlobIDs) == 0 {
		return domain.ValidationError{Field: "blob_ids", Code: "invalid_value", Message: "requires at least one blob id"}
	}
	for _, id := range r.BlobIDs {
		if err := domain.ValidatePrefixedID("blob_id", id, "upl"); err != nil {
			return err
		}
	}
	if err := domain.ValidateTimestamp("reserved_at", r.ReservedAt); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("expires_at", r.ExpiresAt); err != nil {
		return err
	}
	reservedAt, err := time.Parse(domain.TimestampLayout, r.ReservedAt)
	if err != nil {
		return err
	}
	expiresAt, err := time.Parse(domain.TimestampLayout, r.ExpiresAt)
	if err != nil {
		return err
	}
	if expiresAt.Before(reservedAt) {
		return domain.ValidationError{Field: "expires_at", Code: "invalid_value", Message: "must not precede reserved_at"}
	}
	if r.Receipt != nil {
		if err := r.Receipt.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (r submissionReservation) live(now time.Time) bool {
	if r.Receipt != nil {
		return true
	}
	expiresAt, err := time.Parse(domain.TimestampLayout, r.ExpiresAt)
	if err != nil {
		return false
	}
	return now.UTC().Before(expiresAt)
}

func validSubmissionID(id string) bool {
	return strings.TrimSpace(id) != "" && len(id) <= 128
}

func validAttemptID(id string) bool {
	return ulidPattern.MatchString(id)
}

func newAttemptID(t time.Time) (string, error) {
	var raw [16]byte
	ms := uint64(t.UTC().UnixMilli()) & (1<<48 - 1)
	for i := 0; i < 6; i++ {
		raw[i] = byte(ms >> (8 * (5 - i)))
	}
	if _, err := rand.Read(raw[6:]); err != nil {
		return "", err
	}
	var out [26]byte
	for i := 0; i < 26; i++ {
		shift := 5 * (25 - i)
		byteIdx := 15 - shift/8
		v := uint16(raw[byteIdx])
		if byteIdx > 0 {
			v |= uint16(raw[byteIdx-1]) << 8
		}
		out[i] = crockfordBase32[byte(v>>(shift%8))&0x1f]
	}
	return string(out[:]), nil
}

// IsSubmissionRefusal reports whether a data code positively establishes that
// poo refused the submission, so its reservation claim may be released.
func IsSubmissionRefusal(code string) bool {
	switch code {
	case "invalid_params", "session_not_found", "submission_conflict", "unsupported_attachment", "not_running", "not_initialized":
		return true
	}
	return false
}

func findSubmissionAttempt(records []submissionReservation, attemptID string) int {
	for i, record := range records {
		if record.AttemptID == attemptID {
			return i
		}
	}
	return -1
}

// UploadDigests returns the recorded content identity for each blob ID in
// request order. It verifies the blobs are claimable and unexpired.
func (s *CatalogService) UploadDigests(blobIDs []string) ([]UploadDigest, error) {
	s.mu.RLock()
	snapshot, err := s.loadUploadSnapshot()
	s.mu.RUnlock()
	if err != nil {
		return nil, ErrAttachmentUnavailable
	}
	records, err := validateAttachmentBatch(snapshot, blobIDs, s.now())
	if err != nil {
		return nil, err
	}
	digests := make([]UploadDigest, len(records))
	for i, record := range records {
		digests[i] = UploadDigest{MediaType: record.MediaType, SHA256: *record.SHA256}
	}
	return digests, nil
}

// ReserveAttempt atomically validates every blob and writes one reservation
// attempt before its bytes are read.
func (s *CatalogService) ReserveAttempt(input SubmissionReservationInput) (string, error) {
	now := s.now().UTC()
	attemptID, err := newAttemptID(now)
	if err != nil {
		return "", err
	}
	record := submissionReservation{
		AttemptID:    attemptID,
		SessionID:    input.SessionID,
		SubmissionID: input.SubmissionID,
		Method:       input.Method,
		Fingerprint:  input.Fingerprint,
		BlobIDs:      append([]string(nil), input.BlobIDs...),
		ReservedAt:   now.Format(domain.TimestampLayout),
		ExpiresAt:    now.Add(submissionReservationTTL).Format(domain.TimestampLayout),
	}
	if err := record.Validate(); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		return "", err
	}
	if _, err := validateAttachmentBatch(snapshot, record.BlobIDs, now); err != nil {
		return "", err
	}
	snapshot.SubmissionReservations = append(snapshot.SubmissionReservations, record)
	if err := s.writeUploadSnapshot(snapshot); err != nil {
		return "", err
	}
	return attemptID, nil
}

// ReadAttemptUploads reads and verifies the bytes protected by one attempt.
func (s *CatalogService) ReadAttemptUploads(ctx context.Context, attemptID string) ([]ResolvedAttachment, error) {
	if !validAttemptID(attemptID) {
		return nil, ErrAttachmentUnavailable
	}
	s.mu.RLock()
	snapshot, err := s.loadUploadSnapshot()
	s.mu.RUnlock()
	if err != nil {
		return nil, ErrAttachmentUnavailable
	}
	index := findSubmissionAttempt(snapshot.SubmissionReservations, attemptID)
	if index < 0 {
		return nil, ErrAttachmentUnavailable
	}
	record := snapshot.SubmissionReservations[index]
	now := s.now()
	if !record.live(now) {
		return nil, ErrAttachmentUnavailable
	}
	batch, err := validateAttachmentBatch(snapshot, record.BlobIDs, now)
	if err != nil {
		return nil, err
	}
	resolved := make([]ResolvedAttachment, len(batch))
	for i, upload := range batch {
		attachment, err := s.readVerifiedAttachment(ctx, upload)
		if err != nil {
			return nil, err
		}
		resolved[i] = attachment
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return resolved, nil
}

// AcceptAttempt records the native acceptance receipt, retains the attempt's
// uploads, and clears the attempt only after retention persists.
func (s *CatalogService) AcceptAttempt(attemptID string, receipt SubmissionReceipt) error {
	if !validAttemptID(attemptID) {
		return domain.ValidationError{Field: "attempt_id", Code: "invalid_identifier", Message: attemptID}
	}
	if err := receipt.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	index := findSubmissionAttempt(snapshot.SubmissionReservations, attemptID)
	if index < 0 {
		s.mu.Unlock()
		return nil
	}
	record := snapshot.SubmissionReservations[index]
	if record.Receipt == nil {
		stored := receipt
		record.Receipt = &stored
		if err := record.Validate(); err != nil {
			s.mu.Unlock()
			return err
		}
		snapshot.SubmissionReservations[index] = record
		acceptance := submissionAcceptance{
			SessionID:    record.SessionID,
			SubmissionID: record.SubmissionID,
			Fingerprint:  record.Fingerprint,
			ExpiresAt:    s.now().UTC().Add(submissionReservationTTL).Format(domain.TimestampLayout),
		}
		if err := acceptance.Validate(); err != nil {
			s.mu.Unlock()
			return err
		}
		if noteIndex := findSubmissionAcceptance(snapshot.SubmissionAcceptances, submissionGroupKey{sessionID: record.SessionID, submissionID: record.SubmissionID}); noteIndex >= 0 {
			snapshot.SubmissionAcceptances[noteIndex] = acceptance
		} else {
			snapshot.SubmissionAcceptances = append(snapshot.SubmissionAcceptances, acceptance)
		}
		if err := s.writeUploadSnapshot(snapshot); err != nil {
			s.mu.Unlock()
			return err
		}
	} else {
		receipt = *record.Receipt
	}
	blobIDs := append([]string(nil), record.BlobIDs...)
	sessionID := record.SessionID
	submissionID := record.SubmissionID
	s.mu.Unlock()
	if err := s.RetainUploads(blobIDs, uploads.Retention{
		SessionID:    sessionID,
		SubmissionID: submissionID,
		RunID:        receipt.RunID,
		InputID:      receipt.InputID,
	}); err != nil {
		return err
	}
	return s.ReleaseAttempt(attemptID)
}

// ReleaseAttempt removes one exact reservation attempt.
func (s *CatalogService) ReleaseAttempt(attemptID string) error {
	if !validAttemptID(attemptID) {
		return domain.ValidationError{Field: "attempt_id", Code: "invalid_identifier", Message: attemptID}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		return err
	}
	index := findSubmissionAttempt(snapshot.SubmissionReservations, attemptID)
	if index < 0 {
		return nil
	}
	snapshot.SubmissionReservations = append(snapshot.SubmissionReservations[:index], snapshot.SubmissionReservations[index+1:]...)
	return s.writeUploadSnapshot(snapshot)
}

type submissionGroupKey struct {
	sessionID    string
	submissionID string
}

func findSubmissionAcceptance(acceptances []submissionAcceptance, key submissionGroupKey) int {
	for i, acceptance := range acceptances {
		if acceptance.SessionID == key.sessionID && acceptance.SubmissionID == key.submissionID {
			return i
		}
	}
	return -1
}

func (s *CatalogService) liveSubmissionAcceptance(key submissionGroupKey) (submissionAcceptance, bool, error) {
	s.mu.RLock()
	snapshot, err := s.loadUploadSnapshot()
	s.mu.RUnlock()
	if err != nil {
		return submissionAcceptance{}, false, err
	}
	index := findSubmissionAcceptance(snapshot.SubmissionAcceptances, key)
	if index < 0 {
		return submissionAcceptance{}, false, nil
	}
	acceptance := snapshot.SubmissionAcceptances[index]
	if !acceptance.live(s.now()) {
		return submissionAcceptance{}, false, nil
	}
	return acceptance, true, nil
}

// ReconcileSubmissions settles durable reservation attempts against
// session/submission. Receipted attempts retry retention without consulting
// the lookup. Unreceipted attempts are grouped by (session, submission):
// accepted groups with one fingerprint retain every attempt; ambiguous groups
// with differing fingerprints stay reserved; refused groups release only for
// an explicit refusal code.
func (s *CatalogService) ReconcileSubmissions(ctx context.Context, lookup func(ctx context.Context, sessionID, submissionID string) (SubmissionResult, error)) error {
	s.mu.RLock()
	snapshot, err := s.loadUploadSnapshot()
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	reservations := append([]submissionReservation(nil), snapshot.SubmissionReservations...)
	var errs []error
	groups := make(map[submissionGroupKey][]submissionReservation)
	var order []submissionGroupKey
	for _, record := range reservations {
		if record.Receipt != nil {
			if err := s.AcceptAttempt(record.AttemptID, *record.Receipt); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		key := submissionGroupKey{sessionID: record.SessionID, submissionID: record.SubmissionID}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], record)
	}
	if lookup == nil {
		return errors.Join(errs...)
	}
	for _, key := range order {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		group := groups[key]
		result, lookupErr := lookup(ctx, key.sessionID, key.submissionID)
		if lookupErr != nil {
			continue
		}
		switch result.Status {
		case "accepted":
			receipt := SubmissionReceipt{RunID: result.RunID, InputID: result.InputID}
			if receipt.Validate() != nil {
				continue
			}
			acceptance, noted, err := s.liveSubmissionAcceptance(key)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if noted {
				for _, record := range group {
					if record.Fingerprint != acceptance.Fingerprint {
						continue
					}
					if err := s.AcceptAttempt(record.AttemptID, receipt); err != nil {
						errs = append(errs, err)
					}
				}
				continue
			}
			identical := true
			for _, record := range group[1:] {
				if record.Fingerprint != group[0].Fingerprint {
					identical = false
					break
				}
			}
			if !identical {
				continue
			}
			for _, record := range group {
				if err := s.AcceptAttempt(record.AttemptID, receipt); err != nil {
					errs = append(errs, err)
				}
			}
		case "refused":
			if !IsSubmissionRefusal(result.ErrorCode) {
				continue
			}
			for _, record := range group {
				if err := s.ReleaseAttempt(record.AttemptID); err != nil {
					errs = append(errs, err)
				}
			}
		default:
			continue
		}
	}
	return errors.Join(errs...)
}

func reservedUploadIDs(catalog uploadCatalog, now time.Time) map[string]struct{} {
	reserved := make(map[string]struct{})
	for _, record := range catalog.SubmissionReservations {
		if !record.live(now) {
			continue
		}
		for _, id := range record.BlobIDs {
			reserved[id] = struct{}{}
		}
	}
	return reserved
}

func isReservedUpload(reserved map[string]struct{}, id string) bool {
	_, ok := reserved[id]
	return ok
}
