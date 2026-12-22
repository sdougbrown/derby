package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

const submissionReservationTTL = 7 * 24 * time.Hour

// SubmissionReservationInput describes a durable reservation made before a
// prompt or message with blob attachments is forwarded upstream.
type SubmissionReservationInput struct {
	SessionID    string
	SubmissionID string
	Method       string
	Fingerprint  string
	BlobIDs      []string
}

// SubmissionKey identifies one reserved submission attempt.
type SubmissionKey struct {
	SessionID    string
	SubmissionID string
	Method       string
	Fingerprint  string
}

// SubmissionReceipt is the native acceptance of a reservation.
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

type submissionReservation struct {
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

func (r submissionReservation) key() SubmissionKey {
	return SubmissionKey{SessionID: r.SessionID, SubmissionID: r.SubmissionID, Method: r.Method, Fingerprint: r.Fingerprint}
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

func validateSubmissionKey(key SubmissionKey) error {
	if strings.TrimSpace(key.SessionID) == "" {
		return domain.ValidationError{Field: "session_id", Code: "invalid_value", Message: "must be nonblank"}
	}
	if !validSubmissionID(key.SubmissionID) {
		return domain.ValidationError{Field: "submission_id", Code: "invalid_value", Message: "must be nonblank and at most 128 bytes"}
	}
	if key.Method != "run/prompt" && key.Method != "run/message" {
		return domain.ValidationError{Field: "method", Code: "invalid_enum", Message: key.Method}
	}
	return domain.ValidateHex64("fingerprint", key.Fingerprint)
}

func sameSubmissionAttempt(key SubmissionKey, record submissionReservation) bool {
	return key.SessionID == record.SessionID &&
		key.SubmissionID == record.SubmissionID &&
		key.Method == record.Method &&
		key.Fingerprint == record.Fingerprint
}

func findSubmissionReservation(records []submissionReservation, key SubmissionKey) int {
	for i, record := range records {
		if sameSubmissionAttempt(key, record) {
			return i
		}
	}
	return -1
}

// ReserveSubmission durably records a submission reservation before the frame
// is forwarded. It returns true when the reservation was newly written and
// false when an identical attempt already exists.
func (s *CatalogService) ReserveSubmission(input SubmissionReservationInput) (bool, error) {
	now := s.now().UTC()
	record := submissionReservation{
		SessionID:    input.SessionID,
		SubmissionID: input.SubmissionID,
		Method:       input.Method,
		Fingerprint:  input.Fingerprint,
		BlobIDs:      append([]string(nil), input.BlobIDs...),
		ReservedAt:   now.Format(domain.TimestampLayout),
		ExpiresAt:    now.Add(submissionReservationTTL).Format(domain.TimestampLayout),
	}
	if err := record.Validate(); err != nil {
		return false, err
	}
	key := record.key()
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		return false, err
	}
	if findSubmissionReservation(snapshot.SubmissionReservations, key) >= 0 {
		return false, nil
	}
	snapshot.SubmissionReservations = append(snapshot.SubmissionReservations, record)
	if err := s.writeUploadSnapshot(snapshot); err != nil {
		return false, err
	}
	return true, nil
}

// AcceptSubmission records the native acceptance receipt, retains the uploads,
// and clears the reservation only after retention persists.
func (s *CatalogService) AcceptSubmission(key SubmissionKey, receipt SubmissionReceipt) error {
	if err := validateSubmissionKey(key); err != nil {
		return err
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
	index := findSubmissionReservation(snapshot.SubmissionReservations, key)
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
		if err := s.writeUploadSnapshot(snapshot); err != nil {
			s.mu.Unlock()
			return err
		}
	} else {
		receipt = *record.Receipt
	}
	blobIDs := append([]string(nil), record.BlobIDs...)
	s.mu.Unlock()
	if err := s.RetainUploads(blobIDs, uploads.Retention{
		SessionID:    record.SessionID,
		SubmissionID: record.SubmissionID,
		RunID:        receipt.RunID,
		InputID:      receipt.InputID,
	}); err != nil {
		return err
	}
	return s.ReleaseSubmission(key)
}

// ReleaseSubmission removes one exact reservation attempt.
func (s *CatalogService) ReleaseSubmission(key SubmissionKey) error {
	if err := validateSubmissionKey(key); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		return err
	}
	index := findSubmissionReservation(snapshot.SubmissionReservations, key)
	if index < 0 {
		return nil
	}
	snapshot.SubmissionReservations = append(snapshot.SubmissionReservations[:index], snapshot.SubmissionReservations[index+1:]...)
	return s.writeUploadSnapshot(snapshot)
}

// ReconcileSubmissions settles durable reservations against session/submission.
// Accepted reservations record their receipt and retain uploads; refused ones
// release; unknown, busy, lookup failures and session_not_found stay reserved.
// Receipted reservations retry retention without consulting the lookup.
func (s *CatalogService) ReconcileSubmissions(ctx context.Context, lookup func(ctx context.Context, sessionID, submissionID string) (SubmissionResult, error)) error {
	s.mu.RLock()
	snapshot, err := s.loadUploadSnapshot()
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	reservations := append([]submissionReservation(nil), snapshot.SubmissionReservations...)
	type cachedResult struct {
		result SubmissionResult
		err    error
	}
	lookups := make(map[string]cachedResult)
	var errs []error
	for _, record := range reservations {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		key := record.key()
		if record.Receipt != nil {
			if err := s.AcceptSubmission(key, *record.Receipt); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if lookup == nil {
			continue
		}
		cacheKey := record.SessionID + "\x00" + record.SubmissionID
		cached, ok := lookups[cacheKey]
		if !ok {
			cached.result, cached.err = lookup(ctx, record.SessionID, record.SubmissionID)
			lookups[cacheKey] = cached
		}
		if cached.err != nil {
			continue
		}
		switch cached.result.Status {
		case "accepted":
			receipt := SubmissionReceipt{RunID: cached.result.RunID, InputID: cached.result.InputID}
			if receipt.Validate() != nil {
				continue
			}
			if err := s.AcceptSubmission(key, receipt); err != nil {
				errs = append(errs, err)
			}
		case "refused":
			switch cached.result.ErrorCode {
			case "session_not_found", "busy", "session_busy":
				continue
			}
			if err := s.ReleaseSubmission(key); err != nil {
				errs = append(errs, err)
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
