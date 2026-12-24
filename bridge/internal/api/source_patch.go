package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projectlock"
	"github.com/sdougbrown/derby/bridge/internal/source"
)

type PatchSourceFileRequest struct {
	Path           string `json:"path"`
	OriginalSHA256 string `json:"original_sha256"`
	NewText        string `json:"new_text"`
	WorktreeID     string `json:"worktree_id,omitempty"`
}
type sourceEditResultView struct {
	Path          string `json:"path"`
	SHA256        string `json:"sha256"`
	SizeBytes     int64  `json:"size_bytes"`
	UpdatedAt     string `json:"updated_at"`
	AuditRecordID string `json:"audit_record_id,omitempty"`
}

type MutationReply struct {
	record   idempotencyRecord
	replayed bool
}

func (m MutationReply) Data() (json.RawMessage, bool) {
	var envelope struct{ Data json.RawMessage }
	_ = json.Unmarshal(m.record.Response, &envelope)
	return envelope.Data, m.replayed
}

func executionUncertain(err error) *APIError {
	return &APIError{Status: http.StatusServiceUnavailable, Code: "execution_uncertain", Message: "mutation outcome requires reconciliation", Err: err}
}

func (s *CatalogService) PatchSource(ctx context.Context, projectID, key string, request PatchSourceFileRequest) (MutationReply, *APIError) {
	key, apiErr := validateIdempotencyKey(key)
	if apiErr != nil {
		return MutationReply{}, apiErr
	}
	if apiErr := validatePatchSourceRequest(request); apiErr != nil {
		return MutationReply{}, apiErr
	}
	if request.WorktreeID == "main" {
		request.WorktreeID = ""
	}
	canonicalHash, err := canonicalRequestHash("patchSourceFile", projectID, request)
	if err != nil {
		return MutationReply{}, serviceUnavailableError(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return MutationReply{}, serviceUnavailableError(err)
	}
	records := snapshot.Idempotency.Records
	index := len(records)
	for i := range records {
		if records[i].Key == key {
			index = i
			break
		}
	}
	replay := index < len(records)
	if replay {
		if records[index].CanonicalHash != canonicalHash {
			return MutationReply{}, idempotencyConflictError()
		}
		if records[index].PatchRoot == "" {
			return MutationReply{records[index], true}, nil
		}
	}
	_, root, apiErr := s.resolveProjectRoot(ctx, snapshot, projectID, request.WorktreeID)
	if apiErr != nil {
		if replay {
			return MutationReply{}, executionUncertain(apiErr)
		}
		return MutationReply{}, apiErr
	}
	browser, err := source.Open(root, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes, s.config.Limits.Source.MaxTextFileBytes)
	if err != nil {
		apiErr := mapSourceError(err)
		if replay {
			return MutationReply{}, executionUncertain(apiErr)
		}
		return MutationReply{}, apiErr
	}
	defer browser.Close()
	limit := int64(minInt(s.config.Limits.Source.MaxTextFileBytes, source.MaxWireTextBytes))
	if int64(len(request.NewText)) > limit {
		return MutationReply{}, mapSourceError(source.ErrContentTooLarge)
	}
	newSum := sha256.Sum256([]byte(request.NewText))
	newSHA := hex.EncodeToString(newSum[:])
	auditID := deterministicID("audit", "sourceEdit", key)
	record := idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusOK, StoredAt: s.nowRFC3339(), PatchRoot: root}
	if replay {
		record = records[index]
	} else {
		record.Response, err = marshalSuccessEnvelope(sourceEditResultView{Path: request.Path, SHA256: newSHA, SizeBytes: int64(len(request.NewText)), UpdatedAt: record.StoredAt, AuditRecordID: auditID})
		if err != nil {
			return MutationReply{}, serviceUnavailableError(err)
		}
	}
	persist := func() error {
		snapshot.Idempotency.UpdatedAt = s.nowRFC3339()
		return s.writeCatalogTransaction(transactionTarget{path: s.paths.Idempotency, value: snapshot.Idempotency})
	}
	var refusal *APIError
	err = projectlock.WithContext(ctx, root, func() error {
		current, err := browser.ReadText(request.Path, limit)
		if replay {
			if err != nil || current.SHA256 != newSHA || record.PatchRoot != root {
				refusal = executionUncertain(err)
				return nil
			}
			if err := browser.SyncParent(request.Path); err != nil {
				refusal = executionUncertain(err)
				return nil
			}
		} else {
			if err != nil {
				return err
			}
			if current.SHA256 != request.OriginalSHA256 {
				return source.ErrStale
			}
			snapshot.Idempotency.Records = append(records, record)
			if err := persist(); err != nil {
				refusal = serviceUnavailableError(err)
				return nil
			}
			if _, err := browser.ReplaceText(request.Path, request.OriginalSHA256, request.NewText, limit); err != nil {
				if errors.Is(err, source.ErrPublished) {
					refusal = executionUncertain(err)
					return nil
				}
				snapshot.Idempotency.Records = records
				if persistErr := persist(); persistErr != nil {
					refusal = serviceUnavailableError(persistErr)
					return nil
				}
				return err
			}
		}
		if err := appendSourceEditLedger(s.config.Roots.StateRoot, projectID, auditID, request.Path, request.OriginalSHA256, newSHA, record.StoredAt, s.now); err != nil {
			refusal = executionUncertain(err)
			return nil
		}
		record.PatchRoot = ""
		snapshot.Idempotency.Records[index] = record
		if err := persist(); err != nil {
			refusal = executionUncertain(err)
		}
		return nil
	})
	if refusal != nil {
		return MutationReply{}, refusal
	}
	if err != nil {
		return MutationReply{}, mapSourceMutationError(err)
	}
	return MutationReply{record, replay}, nil
}

func validatePatchSourceRequest(request PatchSourceFileRequest) *APIError {
	if request.Path == "" {
		return sourceInvalidRequest("path is required")
	}
	if err := domainValidateHex64(request.OriginalSHA256); err != nil {
		return sourceInvalidRequest("original_sha256 is invalid")
	}
	if !utf8.ValidString(request.NewText) || strings.IndexByte(request.NewText, 0) >= 0 {
		return sourceInvalidRequest("new_text must be UTF-8 text without NUL")
	}
	if len(request.NewText) > source.MaxWireTextBytes {
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "content_too_large", Message: "source content exceeds the frozen limit"}
	}
	return nil
}
func mapSourceMutationError(err error) *APIError {
	if errors.Is(err, source.ErrPublished) {
		return executionUncertain(err)
	}
	if errors.Is(err, source.ErrStale) || errors.Is(err, source.ErrChanged) {
		return &APIError{Status: http.StatusConflict, Code: "stale_content", Message: "source content changed"}
	}
	return mapSourceError(err)
}
func appendSourceEditLedger(stateRoot, projectID, auditID, pathValue, oldSHA, newSHA, occurred string, now func() time.Time) error {
	projectLedger, err := ledger.New(stateRoot, projectID, ledger.Options{Now: now})
	if err != nil {
		return err
	}
	refs, err := projectLedger.List()
	if err != nil {
		return err
	}
	for _, ref := range refs {
		entries, _, dayErr := projectLedger.Day(ref.Date)
		if dayErr != nil {
			return dayErr
		}
		for _, entry := range entries {
			for _, artifact := range entry.Artifacts {
				if artifact == auditID {
					return nil
				}
			}
		}
	}
	return projectLedger.Append(ledger.Entry{ProjectID: projectID, OccurredAt: occurred, Objective: "Owner source edit: " + pathValue, Changes: []string{oldSHA + " -> " + newSHA}, Artifacts: []string{auditID}})
}
func domainValidateHex64(value string) error {
	if len(value) != 64 || value != strings.ToLower(value) {
		return fmt.Errorf("invalid hash")
	}
	_, err := hex.DecodeString(value)
	return err
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
