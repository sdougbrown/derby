package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/approvals"
	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projectlock"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/source"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type PatchSourceFileRequest struct {
	Path           string `json:"path"`
	OriginalSHA256 string `json:"original_sha256"`
	NewText        string `json:"new_text"`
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

func (m MutationReply) writeHTTP(w http.ResponseWriter, r *http.Request, err *APIError) {
	if err != nil {
		WriteError(w, r, err)
		return
	}
	writeStoredJSON(w, r, m.record.Status, m.record.Response, m.replayed)
}

func (m MutationReply) Data() (json.RawMessage, bool) {
	var envelope struct{ Data json.RawMessage }
	_ = json.Unmarshal(m.record.Response, &envelope)
	return envelope.Data, m.replayed
}

func executionUncertain(err error) *APIError {
	return &APIError{Status: http.StatusServiceUnavailable, Code: "execution_uncertain", Message: "mutation outcome requires reconciliation", Err: err}
}

func (s *CatalogService) handlePatchSourceFile(w http.ResponseWriter, r *http.Request) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	var request PatchSourceFileRequest
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &request, "invalid_request"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	result, apiErr := s.PatchSource(r.Context(), r.PathValue("projectId"), key, request)
	result.writeHTTP(w, r, apiErr)
}

func (s *CatalogService) PatchSource(ctx context.Context, projectID, key string, request PatchSourceFileRequest) (MutationReply, *APIError) {
	key, apiErr := validateIdempotencyKey(key)
	if apiErr != nil {
		return MutationReply{}, apiErr
	}
	if apiErr := validatePatchSourceRequest(request); apiErr != nil {
		return MutationReply{}, apiErr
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
	project, browser, apiErr := s.openProjectBrowser(snapshot, projectID)
	if apiErr != nil {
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
	record := idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusOK, StoredAt: s.nowRFC3339(), PatchRoot: project.RootPath}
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
	err = projectlock.WithContext(ctx, project.RootPath, func() error {
		current, err := browser.ReadText(request.Path, limit)
		if replay {
			if err != nil || current.SHA256 != newSHA || record.PatchRoot != project.RootPath {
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

type approvalContextInput struct {
	RequestSource approvals.RequestSource `json:"request_source"`
	JobID         *string                 `json:"job_id,omitempty"`
	MessageID     *string                 `json:"message_id,omitempty"`
}
type approvalRequestInput struct {
	OperationKind   approvals.OperationKind `json:"operation_kind"`
	ProjectID       string                  `json:"project_id"`
	Path            *string                 `json:"path,omitempty"`
	OriginalSHA256  *string                 `json:"original_sha256,omitempty"`
	NewText         *string                 `json:"new_text,omitempty"`
	Paths           []string                `json:"paths,omitempty"`
	ExpectedHeadSHA *string                 `json:"expected_head_sha,omitempty"`
	Message         *string                 `json:"message,omitempty"`
	Context         approvalContextInput    `json:"context"`
}
type executeApprovalRequest struct {
	ExecuteNonce string `json:"execute_nonce"`
}
type approvalView struct {
	ID                        string                        `json:"id"`
	State                     approvals.State               `json:"state"`
	OperationKind             approvals.OperationKind       `json:"operation_kind"`
	ProjectID                 string                        `json:"project_id"`
	CreatedAt                 string                        `json:"created_at"`
	ExpiresAt                 string                        `json:"expires_at"`
	ApprovedAt                *string                       `json:"approved_at,omitempty"`
	RejectedAt                *string                       `json:"rejected_at,omitempty"`
	ExecutedAt                *string                       `json:"executed_at,omitempty"`
	InvalidationReason        *approvals.InvalidationReason `json:"invalidation_reason,omitempty"`
	OwnerCredentialGeneration int                           `json:"owner_credential_generation"`
	ActivationEpoch           int                           `json:"activation_epoch"`
	ExecuteNonce              string                        `json:"execute_nonce"`
	ExpectedHeadSHA           *string                       `json:"expected_head_sha,omitempty"`
	ExpectedContentSHA256     *string                       `json:"expected_content_sha256,omitempty"`
	Summary                   string                        `json:"summary,omitempty"`
	Context                   approvalContextInput          `json:"context"`
}
type approvalExecutionView struct {
	Approval         approvalView          `json:"approval"`
	SourceEditResult *sourceEditResultView `json:"source_edit_result,omitempty"`
	GitCommitSHA     string                `json:"git_commit_sha,omitempty"`
	StagedPaths      []string              `json:"staged_paths,omitempty"`
	UnstagedPaths    []string              `json:"unstaged_paths,omitempty"`
}

func (s *CatalogService) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	filter := strings.TrimSpace(r.URL.Query().Get("state"))
	if filter != "" {
		if err := approvals.State(filter).Validate("state"); err != nil {
			WriteError(w, r, sourceInvalidRequest("invalid approval state"))
			return
		}
	}
	records := append([]approvals.Record(nil), snapshot.Approvals.Approvals...)
	sort.Slice(records, func(i, j int) bool { return records[i].RequestedAt > records[j].RequestedAt })
	items := make([]approvalView, 0, len(records))
	for _, record := range records {
		if filter == "" || string(record.State) == filter {
			items = append(items, mapApproval(record))
		}
	}
	items, next := slicePage(items, start, pageSize)
	WriteData(w, r, http.StatusOK, listView[approvalView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}
func (s *CatalogService) handleGetApproval(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	record, index := findApproval(snapshot.Approvals.Approvals, r.PathValue("approvalId"))
	if index < 0 {
		WriteError(w, r, notFoundError("approval not found"))
		return
	}
	WriteData(w, r, http.StatusOK, mapApproval(record))
}

func (s *CatalogService) handleCreateApproval(w http.ResponseWriter, r *http.Request) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	var request approvalRequestInput
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &request, "invalid_request"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	canonicalHash, err := canonicalRequestHash("createApprovalRequest", "", request)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if replay, ok := findIdempotency(snapshot.Idempotency.Records, key); ok {
		if replay.CanonicalHash != canonicalHash {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		writeStoredJSON(w, r, replay.Status, replay.Response, true)
		return
	}
	project, ok := projectByID(snapshot.Projects.Projects, request.ProjectID)
	if !ok {
		WriteError(w, r, notFoundError("project not found"))
		return
	}
	if apiErr := validateApprovalContext(snapshot, request.Context, project.ProjectID); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	approvalID := deterministicID("apr", "approvalRequest", key)
	payload, apiErr := s.prepareApprovalPayload(r.Context(), project, approvalID, request)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	nonce, err := newApprovalNonce()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	nowTime := s.now().UTC()
	now := nowTime.Format(time.RFC3339)
	expires := nowTime.Add(15 * time.Minute).Format(time.RFC3339)
	record := approvals.Record{ApprovalID: approvalID, State: approvals.StateRequested, RequestedAt: now, UpdatedAt: now, ExpiresAt: expires, ActivationEpoch: snapshot.Version.ActivationEpoch, CredentialGeneration: snapshot.Approvals.OwnerCredentialGeneration, ProjectID: project.ProjectID, OperationKind: request.OperationKind, RequestSource: request.Context.RequestSource, RequestJobID: request.Context.JobID, RequestMessageID: request.Context.MessageID, Nonce: nonce, HeadSHA: optionalString(payload.ExpectedHeadSHA), ContentSHA256: optionalString(payload.OriginalSHA256)}
	if err := record.Validate(); err != nil {
		WriteError(w, r, sourceInvalidRequest(err.Error()))
		return
	}
	snapshot.Approvals.Approvals = append(snapshot.Approvals.Approvals, record)
	snapshot.ApprovalPayloads.Payloads = append(snapshot.ApprovalPayloads.Payloads, payload)
	if err := validateApprovalPayloadCatalogCreateSize(snapshot.ApprovalPayloads); err != nil {
		WriteError(w, r, &APIError{Status: http.StatusUnprocessableEntity, Code: "content_too_large", Message: "approval payload storage limit reached"})
		return
	}
	view := mapApproval(record)
	body, err := marshalSuccessEnvelope(view)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusCreated, Response: body, StoredAt: now})
	if err := s.writeApprovalState(snapshot); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	writeStoredJSON(w, r, http.StatusCreated, body, false)
}

func (s *CatalogService) prepareApprovalPayload(ctx context.Context, project projects.ProjectRecord, approvalID string, request approvalRequestInput) (approvalPayload, *APIError) {
	payload := approvalPayload{ApprovalID: approvalID, OperationKind: request.OperationKind, ProjectID: project.ProjectID}
	switch request.OperationKind {
	case approvals.OperationSourceEdit:
		if request.Path == nil || request.OriginalSHA256 == nil || request.NewText == nil || len(request.Paths) > 0 || request.ExpectedHeadSHA != nil || request.Message != nil {
			return payload, sourceInvalidRequest("invalid source edit approval")
		}
		if domainValidateHex64(*request.OriginalSHA256) != nil || !utf8.ValidString(*request.NewText) || strings.IndexByte(*request.NewText, 0) >= 0 {
			return payload, sourceInvalidRequest("invalid source edit content")
		}
		if len(*request.NewText) > minInt(s.config.Limits.Source.MaxTextFileBytes, source.MaxWireTextBytes) {
			return payload, &APIError{Status: http.StatusUnprocessableEntity, Code: "content_too_large", Message: "source content exceeds limit"}
		}
		browser, err := source.Open(project.RootPath, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes, s.config.Limits.Source.MaxTextFileBytes)
		if err != nil {
			return payload, mapSourceError(err)
		}
		defer browser.Close()
		file, err := browser.ReadText(*request.Path, int64(minInt(s.config.Limits.Source.MaxTextFileBytes, source.MaxWireTextBytes)))
		if err != nil {
			return payload, mapSourceError(err)
		}
		if file.SHA256 != *request.OriginalSHA256 {
			return payload, &APIError{Status: http.StatusConflict, Code: "stale_content", Message: "source content changed"}
		}
		payload.Path, payload.OriginalSHA256, payload.NewText = *request.Path, *request.OriginalSHA256, *request.NewText
	case approvals.OperationGitStage, approvals.OperationGitUnstage:
		if request.ExpectedHeadSHA == nil || len(request.Paths) < 1 || len(request.Paths) > 100 || request.Path != nil || request.NewText != nil || request.Message != nil {
			return payload, sourceInvalidRequest("invalid Git path approval")
		}
		runner, apiErr := s.newMutationRunner()
		if apiErr != nil {
			return payload, apiErr
		}
		head, err := runner.HeadSHA(ctx, project.RootPath)
		if err != nil {
			return payload, mapGitApprovalError(err)
		}
		if head != *request.ExpectedHeadSHA {
			return payload, &APIError{Status: http.StatusConflict, Code: "stale_head", Message: "Git HEAD changed"}
		}
		snapshots, err := runner.SnapshotPaths(ctx, project.RootPath, head, request.Paths)
		if err != nil {
			return payload, mapGitApprovalError(err)
		}
		indexHash, err := runner.IndexHash(ctx, project.RootPath, head)
		if err != nil {
			return payload, mapGitApprovalError(err)
		}
		payload.Paths = append([]string(nil), request.Paths...)
		payload.ExpectedHeadSHA = head
		payload.ExpectedIndexSHA256 = indexHash
		payload.PathSnapshots = snapshots
	case approvals.OperationGitCommit:
		if request.ExpectedHeadSHA == nil || request.Message == nil || len(request.Paths) > 0 || request.Path != nil || request.NewText != nil {
			return payload, sourceInvalidRequest("invalid Git commit approval")
		}
		if !utf8.ValidString(*request.Message) || strings.IndexByte(*request.Message, 0) >= 0 || len(*request.Message) < s.config.Validation.Git.CommitMessageMinBytes || len(*request.Message) > s.config.Validation.Git.CommitMessageMaxBytes {
			return payload, sourceInvalidRequest("invalid commit message")
		}
		runner, apiErr := s.newMutationRunner()
		if apiErr != nil {
			return payload, apiErr
		}
		head, err := runner.HeadSHA(ctx, project.RootPath)
		if err != nil {
			return payload, mapGitApprovalError(err)
		}
		if head != *request.ExpectedHeadSHA {
			return payload, &APIError{Status: http.StatusConflict, Code: "stale_head", Message: "Git HEAD changed"}
		}
		indexHash, err := runner.IndexHash(ctx, project.RootPath, head)
		if err != nil {
			return payload, mapGitApprovalError(err)
		}
		payload.ExpectedHeadSHA = head
		payload.ExpectedIndexSHA256 = indexHash
		payload.CommitMessage = *request.Message
	default:
		return payload, sourceInvalidRequest("invalid operation_kind")
	}
	return payload, nil
}

func (s *CatalogService) handleApproveApproval(w http.ResponseWriter, r *http.Request) {
	s.handleApprovalDecision(w, r, approvals.ActionApprove)
}
func (s *CatalogService) handleRejectApproval(w http.ResponseWriter, r *http.Request) {
	s.handleApprovalDecision(w, r, approvals.ActionReject)
}
func (s *CatalogService) handleApprovalDecision(w http.ResponseWriter, r *http.Request, action approvals.Action) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	operation := "approveApproval"
	if action == approvals.ActionReject {
		operation = "rejectApproval"
	}
	canonicalHash, err := canonicalRequestHash(operation, r.PathValue("approvalId"), struct{}{})
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if replay, ok := findIdempotency(snapshot.Idempotency.Records, key); ok {
		if replay.CanonicalHash != canonicalHash {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		writeStoredJSON(w, r, replay.Status, replay.Response, true)
		return
	}
	record, index := findApproval(snapshot.Approvals.Approvals, r.PathValue("approvalId"))
	if index < 0 {
		WriteError(w, r, notFoundError("approval not found"))
		return
	}
	if apiErr := s.refreshApproval(&snapshot, &record, index); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	payload, _ := findApprovalPayload(snapshot.ApprovalPayloads.Payloads, record.ApprovalID)
	if action == approvals.ActionApprove {
		if apiErr := s.validateApprovalFresh(r.Context(), snapshot, record, payload); apiErr != nil {
			record.State = approvals.StateRejected
			record.UpdatedAt = s.nowRFC3339()
			snapshot.Approvals.Approvals[index] = record
			if err := s.writeApprovalCatalog(snapshot); err != nil {
				WriteError(w, r, serviceUnavailableError(err))
				return
			}
			WriteError(w, r, apiErr)
			return
		}
	}
	outcome, transitionErr := approvals.ApplyTransition(record.State, action)
	if transitionErr != nil {
		WriteError(w, r, mapApprovalTransition(record.State, transitionErr))
		return
	}
	if outcome.Kind == "transition" {
		record.State = outcome.ToState
		record.UpdatedAt = s.nowRFC3339()
		snapshot.Approvals.Approvals[index] = record
	}
	body, err := marshalSuccessEnvelope(mapApproval(record))
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	now := s.nowRFC3339()
	snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusOK, Response: body, StoredAt: now})
	if err := s.writeApprovalState(snapshot); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	writeStoredJSON(w, r, http.StatusOK, body, false)
}

func (s *CatalogService) handleExecuteApproval(w http.ResponseWriter, r *http.Request) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	var request executeApprovalRequest
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &request, "invalid_request"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if len(request.ExecuteNonce) < 22 || len(request.ExecuteNonce) > 134 {
		WriteError(w, r, sourceInvalidRequest("execute_nonce is invalid"))
		return
	}
	canonicalHash, err := canonicalRequestHash("executeApproval", r.PathValue("approvalId"), request)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if replay, ok := findIdempotency(snapshot.Idempotency.Records, key); ok {
		if replay.CanonicalHash != canonicalHash {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		writeStoredJSON(w, r, replay.Status, replay.Response, true)
		return
	}
	record, index := findApproval(snapshot.Approvals.Approvals, r.PathValue("approvalId"))
	if index < 0 {
		WriteError(w, r, notFoundError("approval not found"))
		return
	}
	if subtle.ConstantTimeCompare([]byte(record.Nonce), []byte(request.ExecuteNonce)) != 1 {
		WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "execute nonce does not match"})
		return
	}
	if apiErr := s.refreshApproval(&snapshot, &record, index); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if record.State == approvals.StateExecuted {
		WriteError(w, r, &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_consumed", Message: "approval was already consumed"})
		return
	}
	if record.State != approvals.StateApproved {
		WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "approval is not approved"})
		return
	}
	payload, payloadIndex := findApprovalPayload(snapshot.ApprovalPayloads.Payloads, record.ApprovalID)
	if payloadIndex < 0 {
		WriteError(w, r, &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "approval payload is unavailable"})
		return
	}
	execution, apiErr := s.executeApprovalPayload(r.Context(), snapshot, record, payload)
	if apiErr != nil {
		if apiErr.Code == "stale_content" || apiErr.Code == "stale_head" || apiErr.Code == "approval_stale" {
			record.State = approvals.StateRejected
			record.UpdatedAt = s.nowRFC3339()
			snapshot.Approvals.Approvals[index] = record
			if err := s.writeApprovalCatalog(snapshot); err != nil {
				WriteError(w, r, serviceUnavailableError(err))
				return
			}
		}
		WriteError(w, r, apiErr)
		return
	}
	record.State = approvals.StateExecuted
	record.UpdatedAt = execution.ExecutedAt
	snapshot.Approvals.Approvals[index] = record
	payload.Execution = &execution
	snapshot.ApprovalPayloads.Payloads[payloadIndex] = payload
	if err := s.appendApprovalLedger(record, payload, execution); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	view := mapExecution(record, execution)
	body, err := marshalSuccessEnvelope(view)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusOK, Response: body, StoredAt: execution.ExecutedAt})
	if err := s.writeApprovalState(snapshot); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	writeStoredJSON(w, r, http.StatusOK, body, false)
}

func (s *CatalogService) executeApprovalPayload(ctx context.Context, snapshot stateSnapshot, record approvals.Record, payload approvalPayload) (approvalExecutionStored, *APIError) {
	now := s.nowRFC3339()
	result := approvalExecutionStored{ExecutedAt: now}
	project, ok := projectByID(snapshot.Projects.Projects, record.ProjectID)
	if !ok {
		return result, notFoundError("project not found")
	}
	switch payload.OperationKind {
	case approvals.OperationSourceEdit:
		browser, err := source.Open(project.RootPath, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes, s.config.Limits.Source.MaxTextFileBytes)
		if err != nil {
			return result, mapSourceError(err)
		}
		defer browser.Close()
		newSum := sha256.Sum256([]byte(payload.NewText))
		newSHA := hex.EncodeToString(newSum[:])
		var edited source.TextFile
		err = projectlock.With(project.RootPath, func() error {
			current, err := browser.ReadText(payload.Path, int64(minInt(s.config.Limits.Source.MaxTextFileBytes, source.MaxWireTextBytes)))
			if err != nil {
				return err
			}
			if current.SHA256 == newSHA {
				edited = current
				return nil
			}
			if current.SHA256 != payload.OriginalSHA256 {
				return source.ErrStale
			}
			value, err := browser.ReplaceText(payload.Path, payload.OriginalSHA256, payload.NewText, int64(minInt(s.config.Limits.Source.MaxTextFileBytes, source.MaxWireTextBytes)))
			edited = value
			return err
		})
		if err != nil {
			return result, mapSourceMutationError(err)
		}
		result.SourcePath = payload.Path
		result.SourceSHA256 = newSHA
		result.SourceSizeBytes = edited.SizeBytes
	case approvals.OperationGitStage:
		runner, apiErr := s.newMutationRunner()
		if apiErr != nil {
			return result, apiErr
		}
		head, err := runner.HeadSHA(ctx, project.RootPath)
		if err != nil {
			return result, mapGitApprovalError(err)
		}
		if head != payload.ExpectedHeadSHA {
			return result, &APIError{Status: http.StatusConflict, Code: "stale_head", Message: "Git HEAD changed"}
		}
		matched, err := runner.IndexMatches(ctx, project.RootPath, payload.PathSnapshots, false)
		if err == nil && matched {
			result.StagedPaths = append([]string(nil), payload.Paths...)
			return result, nil
		}
		currentSnapshots, err := runner.SnapshotPaths(ctx, project.RootPath, payload.ExpectedHeadSHA, payload.Paths)
		if err != nil {
			return result, mapGitApprovalError(err)
		}
		if !samePathSnapshots(currentSnapshots, payload.PathSnapshots) {
			return result, &APIError{Status: http.StatusConflict, Code: "stale_content", Message: "approved paths changed"}
		}
		indexHash, err := runner.IndexHash(ctx, project.RootPath, payload.ExpectedHeadSHA)
		if err != nil {
			return result, mapGitApprovalError(err)
		}
		if indexHash != payload.ExpectedIndexSHA256 {
			return result, &APIError{Status: http.StatusConflict, Code: "stale_content", Message: "Git index changed"}
		}
		paths, err := runner.StageBound(ctx, project.RootPath, payload.ExpectedHeadSHA, payload.Paths, payload.PathSnapshots, payload.ExpectedIndexSHA256)
		if err != nil {
			return result, mapGitApprovalError(err)
		}
		result.StagedPaths = paths
	case approvals.OperationGitUnstage:
		runner, apiErr := s.newMutationRunner()
		if apiErr != nil {
			return result, apiErr
		}
		head, err := runner.HeadSHA(ctx, project.RootPath)
		if err != nil {
			return result, mapGitApprovalError(err)
		}
		if head != payload.ExpectedHeadSHA {
			return result, &APIError{Status: http.StatusConflict, Code: "stale_head", Message: "Git HEAD changed"}
		}
		matched, err := runner.IndexMatches(ctx, project.RootPath, payload.PathSnapshots, true)
		if err == nil && matched {
			result.UnstagedPaths = append([]string(nil), payload.Paths...)
			return result, nil
		}
		indexHash, err := runner.IndexHash(ctx, project.RootPath, payload.ExpectedHeadSHA)
		if err != nil {
			return result, mapGitApprovalError(err)
		}
		if indexHash != payload.ExpectedIndexSHA256 {
			return result, &APIError{Status: http.StatusConflict, Code: "stale_content", Message: "Git index changed"}
		}
		paths, err := runner.UnstageBound(ctx, project.RootPath, payload.ExpectedHeadSHA, payload.Paths, payload.ExpectedIndexSHA256)
		if err != nil {
			return result, mapGitApprovalError(err)
		}
		result.UnstagedPaths = paths
	case approvals.OperationGitCommit:
		runner, apiErr := s.newMutationRunner()
		if apiErr != nil {
			return result, apiErr
		}
		head, err := runner.HeadSHA(ctx, project.RootPath)
		if err != nil {
			return result, mapGitApprovalError(err)
		}
		if head != payload.ExpectedHeadSHA {
			commit, matched, matchErr := runner.CommitMatches(ctx, project.RootPath, payload.ExpectedHeadSHA, payload.CommitMessage)
			if matchErr == nil && matched {
				result.GitCommitSHA = commit
				return result, nil
			}
			return result, &APIError{Status: http.StatusConflict, Code: "stale_head", Message: "Git HEAD changed"}
		}
		indexHash, err := runner.IndexHash(ctx, project.RootPath, head)
		if err != nil {
			return result, mapGitApprovalError(err)
		}
		if indexHash != payload.ExpectedIndexSHA256 {
			return result, &APIError{Status: http.StatusConflict, Code: "stale_content", Message: "Git index changed"}
		}
		commit, err := runner.CommitBound(ctx, project.RootPath, head, payload.CommitMessage, payload.ExpectedIndexSHA256)
		if err != nil {
			return result, mapGitApprovalError(err)
		}
		result.GitCommitSHA = commit
	default:
		return result, &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "approval operation is unavailable"}
	}
	return result, nil
}

func (s *CatalogService) validateApprovalFresh(ctx context.Context, snapshot stateSnapshot, record approvals.Record, payload approvalPayload) *APIError {
	project, ok := projectByID(snapshot.Projects.Projects, record.ProjectID)
	if !ok {
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "approval project is unavailable"}
	}
	switch payload.OperationKind {
	case approvals.OperationSourceEdit:
		browser, err := source.Open(project.RootPath, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes, s.config.Limits.Source.MaxTextFileBytes)
		if err != nil {
			return mapSourceError(err)
		}
		defer browser.Close()
		file, err := browser.ReadText(payload.Path, int64(minInt(s.config.Limits.Source.MaxTextFileBytes, source.MaxWireTextBytes)))
		if err != nil {
			return mapSourceError(err)
		}
		if file.SHA256 != payload.OriginalSHA256 {
			return &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "source content changed"}
		}
	case approvals.OperationGitStage, approvals.OperationGitUnstage, approvals.OperationGitCommit:
		runner, apiErr := s.newMutationRunner()
		if apiErr != nil {
			return apiErr
		}
		head, err := runner.HeadSHA(ctx, project.RootPath)
		if err != nil || head != payload.ExpectedHeadSHA {
			return &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "Git HEAD changed"}
		}
		indexHash, err := runner.IndexHash(ctx, project.RootPath, head)
		if err != nil || indexHash != payload.ExpectedIndexSHA256 {
			return &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "Git index changed"}
		}
		if payload.OperationKind == approvals.OperationGitStage {
			current, err := runner.SnapshotPaths(ctx, project.RootPath, head, payload.Paths)
			if err != nil || !samePathSnapshots(current, payload.PathSnapshots) {
				return &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "approved paths changed"}
			}
		}
	default:
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "approval payload is unavailable"}
	}
	return nil
}

func (s *CatalogService) refreshApproval(snapshot *stateSnapshot, record *approvals.Record, index int) *APIError {
	now := s.now().UTC()
	expires, err := time.Parse(time.RFC3339, record.ExpiresAt)
	if err != nil {
		return serviceUnavailableError(err)
	}
	if record.ActivationEpoch != snapshot.Version.ActivationEpoch {
		reason := approvals.ReasonActivationEpochMismatch
		record.State = approvals.StateInvalidated
		record.InvalidationReason = &reason
		record.UpdatedAt = now.Format(time.RFC3339)
		snapshot.Approvals.Approvals[index] = *record
		if err := s.writeApprovalCatalog(*snapshot); err != nil {
			return serviceUnavailableError(err)
		}
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "approval activation epoch changed"}
	}
	if record.CredentialGeneration != snapshot.Approvals.OwnerCredentialGeneration {
		reason := approvals.ReasonCredentialGenerationMismatch
		record.State = approvals.StateInvalidated
		record.InvalidationReason = &reason
		record.UpdatedAt = now.Format(time.RFC3339)
		snapshot.Approvals.Approvals[index] = *record
		if err := s.writeApprovalCatalog(*snapshot); err != nil {
			return serviceUnavailableError(err)
		}
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "owner credential generation changed"}
	}
	if !now.Before(expires) && (record.State == approvals.StateRequested || record.State == approvals.StateApproved) {
		record.State = approvals.StateExpired
		record.UpdatedAt = now.Format(time.RFC3339)
		snapshot.Approvals.Approvals[index] = *record
		if err := s.writeApprovalCatalog(*snapshot); err != nil {
			return serviceUnavailableError(err)
		}
		return &APIError{Status: http.StatusGone, Code: "approval_expired", Message: "approval expired"}
	}
	switch record.State {
	case approvals.StateExpired:
		return &APIError{Status: http.StatusGone, Code: "approval_expired", Message: "approval expired"}
	case approvals.StateInvalidated:
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_stale", Message: "approval is stale"}
	}
	return nil
}

func validateApprovalContext(snapshot stateSnapshot, context approvalContextInput, projectID string) *APIError {
	if err := context.RequestSource.Validate("request_source"); err != nil {
		return sourceInvalidRequest("invalid approval context")
	}
	switch context.RequestSource {
	case approvals.RequestSourceOwner:
		if context.JobID != nil || context.MessageID != nil {
			return sourceInvalidRequest("owner context cannot include job or message")
		}
	case approvals.RequestSourceJob, approvals.RequestSourceGeneratedUI:
		if context.JobID == nil {
			return sourceInvalidRequest("job context requires job_id")
		}
		job, ok := findJob(snapshot.Work.Jobs, *context.JobID)
		if !ok || job.ResolvedRunConfig.ProjectID == nil || *job.ResolvedRunConfig.ProjectID != projectID {
			return sourceInvalidRequest("job context does not match project")
		}
		if context.RequestSource == approvals.RequestSourceGeneratedUI && context.MessageID == nil {
			return sourceInvalidRequest("generated_ui context requires message_id")
		}
		if context.MessageID != nil {
			message, ok := findMessage(snapshot.Messages.Messages, *context.MessageID)
			if !ok || message.JobID == nil || *message.JobID != *context.JobID {
				return sourceInvalidRequest("message context does not match job")
			}
		}
	}
	return nil
}
func findApproval(values []approvals.Record, id string) (approvals.Record, int) {
	for index, value := range values {
		if value.ApprovalID == id {
			return value, index
		}
	}
	return approvals.Record{}, -1
}
func mapApproval(record approvals.Record) approvalView {
	view := approvalView{ID: record.ApprovalID, State: record.State, OperationKind: record.OperationKind, ProjectID: record.ProjectID, CreatedAt: record.RequestedAt, ExpiresAt: record.ExpiresAt, InvalidationReason: record.InvalidationReason, OwnerCredentialGeneration: record.CredentialGeneration, ActivationEpoch: record.ActivationEpoch, ExecuteNonce: record.Nonce, ExpectedHeadSHA: record.HeadSHA, ExpectedContentSHA256: record.ContentSHA256, Context: approvalContextInput{RequestSource: record.RequestSource, JobID: record.RequestJobID, MessageID: record.RequestMessageID}}
	switch record.State {
	case approvals.StateApproved:
		value := record.UpdatedAt
		view.ApprovedAt = &value
	case approvals.StateRejected:
		value := record.UpdatedAt
		view.RejectedAt = &value
	case approvals.StateExecuted:
		value := record.UpdatedAt
		view.ExecutedAt = &value
	}
	view.Summary = string(record.OperationKind) + " for " + record.ProjectID
	return view
}
func mapExecution(record approvals.Record, result approvalExecutionStored) approvalExecutionView {
	view := approvalExecutionView{Approval: mapApproval(record), GitCommitSHA: result.GitCommitSHA, StagedPaths: result.StagedPaths, UnstagedPaths: result.UnstagedPaths}
	if result.SourcePath != "" {
		view.SourceEditResult = &sourceEditResultView{Path: result.SourcePath, SHA256: result.SourceSHA256, SizeBytes: result.SourceSizeBytes, UpdatedAt: result.ExecutedAt, AuditRecordID: deterministicID("audit", "approval", record.ApprovalID)}
	}
	return view
}
func mapApprovalTransition(state approvals.State, err error) *APIError {
	var transition approvals.TransitionError
	if errors.As(err, &transition) {
		switch transition.Code {
		case "approval_not_approved", "decision_immutable":
			return &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "approval state does not allow this action"}
		case "terminal_immutable":
			if state == approvals.StateExecuted {
				return &APIError{Status: http.StatusUnprocessableEntity, Code: "approval_consumed", Message: "approval was consumed"}
			}
			return &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "approval is terminal"}
		}
	}
	return &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "approval state conflict"}
}
func mapGitApprovalError(err error) *APIError {
	switch {
	case errors.Is(err, derbygit.ErrStaleHead):
		return &APIError{Status: http.StatusConflict, Code: "stale_head", Message: "Git HEAD changed"}
	case errors.Is(err, derbygit.ErrPathNotAllowed):
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "path_not_allowed", Message: "Git path is not allowed"}
	case errors.Is(err, derbygit.ErrIndexChanged):
		return &APIError{Status: http.StatusConflict, Code: "stale_content", Message: "Git index changed"}
	default:
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "Git mutation is unavailable"}
	}
}
func (s *CatalogService) newMutationRunner() (*derbygit.Runner, *APIError) {
	runner, err := derbygit.NewRunner(s.config.Roots.StateRoot, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes)
	if err != nil {
		return nil, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "Git mutation is unavailable"}
	}
	return runner, nil
}
func newApprovalNonce() (string, error) {
	var value [24]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return "nonce_" + hex.EncodeToString(value[:]), nil
}
func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
func samePathSnapshots(a, b []derbygit.PathSnapshot) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func (s *CatalogService) writeApprovalState(snapshot stateSnapshot) error {
	if err := validateApprovalPayloadCatalogSize(snapshot.ApprovalPayloads); err != nil {
		return err
	}
	now := s.nowRFC3339()
	snapshot.Approvals.UpdatedAt = now
	snapshot.ApprovalPayloads.UpdatedAt = now
	snapshot.Idempotency.UpdatedAt = now
	return s.writeCatalogTransaction(transactionTarget{path: s.paths.Approvals, value: snapshot.Approvals}, transactionTarget{path: s.paths.ApprovalPayloads, value: snapshot.ApprovalPayloads}, transactionTarget{path: s.paths.Idempotency, value: snapshot.Idempotency})
}
func (s *CatalogService) writeApprovalCatalog(snapshot stateSnapshot) error {
	snapshot.Approvals.UpdatedAt = s.nowRFC3339()
	return s.writeCatalogTransaction(transactionTarget{path: s.paths.Approvals, value: snapshot.Approvals})
}
func (s *CatalogService) appendApprovalLedger(record approvals.Record, payload approvalPayload, result approvalExecutionStored) error {
	auditID := deterministicID("audit", "approval", record.ApprovalID)
	projectLedger, err := ledger.New(s.config.Roots.StateRoot, record.ProjectID, ledger.Options{Now: s.now})
	if err != nil {
		return err
	}
	refs, err := projectLedger.List()
	if err != nil {
		return err
	}
	for _, ref := range refs {
		entries, _, err := projectLedger.Day(ref.Date)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			for _, artifact := range entry.Artifacts {
				if artifact == auditID {
					return nil
				}
			}
		}
	}
	entry := ledger.Entry{ProjectID: record.ProjectID, OccurredAt: result.ExecutedAt, Objective: "Executed approval: " + string(record.OperationKind), Artifacts: []string{auditID}, Changes: append([]string(nil), payload.Paths...)}
	if result.SourcePath != "" {
		entry.Changes = []string{result.SourcePath + " -> " + result.SourceSHA256}
	}
	if result.GitCommitSHA != "" {
		entry.Commits = []string{result.GitCommitSHA}
	}
	return projectLedger.Append(entry)
}

func (s *CatalogService) ReconcileApprovals() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return err
	}
	changed := false
	now := s.now().UTC()
	for index, record := range snapshot.Approvals.Approvals {
		if record.State != approvals.StateRequested && record.State != approvals.StateApproved {
			continue
		}
		if record.ActivationEpoch != snapshot.Version.ActivationEpoch {
			reason := approvals.ReasonActivationEpochMismatch
			record.State = approvals.StateInvalidated
			record.InvalidationReason = &reason
			changed = true
		} else if record.CredentialGeneration != snapshot.Approvals.OwnerCredentialGeneration {
			reason := approvals.ReasonCredentialGenerationMismatch
			record.State = approvals.StateInvalidated
			record.InvalidationReason = &reason
			changed = true
		} else if expires, parseErr := time.Parse(time.RFC3339, record.ExpiresAt); parseErr != nil {
			return parseErr
		} else if !now.Before(expires) {
			record.State = approvals.StateExpired
			changed = true
		}
		if changed && snapshot.Approvals.Approvals[index].State != record.State {
			record.UpdatedAt = now.Format(time.RFC3339)
			snapshot.Approvals.Approvals[index] = record
		}
	}
	if !changed {
		return nil
	}
	return s.writeApprovalCatalog(snapshot)
}

// OwnerCredentialDigest returns the current durable verifier without exposing
// or reconstructing the plaintext owner token.
func (s *CatalogService) OwnerCredentialDigest() (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return "", err
	}
	record, err := store.ReadJSON[ownerCredentialRecord](s.paths.OwnerCredential)
	if err != nil {
		return "", err
	}
	if err := record.Validate(snapshot.Version); err != nil {
		return "", err
	}
	if record.Generation != snapshot.Approvals.OwnerCredentialGeneration {
		return "", fmt.Errorf("owner credential generation mismatch")
	}
	return record.TokenSHA256, nil
}

// RotateOwnerCredential generates a canonical base64url token with the OS
// CSPRNG, durably installs only its digest, and returns the plaintext once to
// the initiating local command.
func (s *CatalogService) RotateOwnerCredential() (string, int, error) {
	byteCount := max(32, (s.config.Validation.Auth.MinimumTokenBits+7)/8)
	random := make([]byte, byteCount)
	if _, err := rand.Read(random); err != nil {
		return "", 0, err
	}
	token := base64.RawURLEncoding.EncodeToString(random)
	sum := sha256.Sum256([]byte(token))
	generation, err := s.replaceOwnerCredentialDigest(hex.EncodeToString(sum[:]), false)
	if err != nil {
		return "", 0, err
	}
	return token, generation, nil
}

// RollbackOwnerCredential swaps the current digest with the immediately
// previous digest. The old plaintext is intentionally not recoverable here.
func (s *CatalogService) RollbackOwnerCredential() (int, error) {
	return s.replaceOwnerCredentialDigest("", true)
}

func (s *CatalogService) replaceOwnerCredentialDigest(nextDigest string, rollback bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return 0, err
	}
	now := s.nowRFC3339()
	loaded, readErr := store.ReadJSON[ownerCredentialRecord](s.paths.OwnerCredential)
	if os.IsNotExist(readErr) {
		if rollback {
			return 0, fmt.Errorf("owner credential rollback is unavailable")
		}
		if domainValidateHex64(nextDigest) != nil {
			return 0, fmt.Errorf("owner credential hash invalid")
		}
		invalidateApprovalsForCredentialChange(&snapshot.Approvals, now)
		record := ownerCredentialRecord{
			SchemaVersion: ownerCredentialSchema, DeploymentID: snapshot.Version.DeploymentID,
			ActivationEpoch: snapshot.Version.ActivationEpoch, Generation: snapshot.Approvals.OwnerCredentialGeneration,
			TokenSHA256: nextDigest, UpdatedAt: now,
		}
		if err := s.writeCatalogTransaction(transactionTarget{path: s.paths.Approvals, value: snapshot.Approvals}, transactionTarget{path: s.paths.OwnerCredential, value: record}); err != nil {
			return 0, err
		}
		return record.Generation, nil
	}
	if readErr != nil {
		return 0, readErr
	}
	if err := loaded.Validate(snapshot.Version); err != nil {
		return 0, err
	}
	if loaded.Generation != snapshot.Approvals.OwnerCredentialGeneration {
		return 0, fmt.Errorf("owner credential generation mismatch")
	}
	if rollback {
		if loaded.PreviousTokenSHA256 == "" {
			return 0, fmt.Errorf("owner credential rollback is unavailable")
		}
		nextDigest = loaded.PreviousTokenSHA256
	} else if domainValidateHex64(nextDigest) != nil {
		return 0, fmt.Errorf("owner credential hash invalid")
	}
	if nextDigest == loaded.TokenSHA256 {
		return 0, fmt.Errorf("owner credential is unchanged")
	}
	previousDigest := loaded.TokenSHA256
	invalidateApprovalsForCredentialChange(&snapshot.Approvals, now)
	record := ownerCredentialRecord{
		SchemaVersion: ownerCredentialSchema, DeploymentID: snapshot.Version.DeploymentID,
		ActivationEpoch: snapshot.Version.ActivationEpoch, Generation: snapshot.Approvals.OwnerCredentialGeneration,
		TokenSHA256: nextDigest, PreviousTokenSHA256: previousDigest, UpdatedAt: now,
	}
	if err := s.writeCatalogTransaction(transactionTarget{path: s.paths.Approvals, value: snapshot.Approvals}, transactionTarget{path: s.paths.OwnerCredential, value: record}); err != nil {
		return 0, err
	}
	return record.Generation, nil
}

func invalidateApprovalsForCredentialChange(catalog *store.ApprovalCatalog, now string) {
	catalog.OwnerCredentialGeneration++
	catalog.UpdatedAt = now
	for index := range catalog.Approvals {
		record := &catalog.Approvals[index]
		if record.State != approvals.StateRequested && record.State != approvals.StateApproved {
			continue
		}
		reason := approvals.ReasonCredentialGenerationMismatch
		record.State = approvals.StateInvalidated
		record.InvalidationReason = &reason
		record.UpdatedAt = now
	}
}

func (s *CatalogService) ReconcileOwnerCredential(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(sum[:])
	now := s.nowRFC3339()
	record := ownerCredentialRecord{SchemaVersion: ownerCredentialSchema, DeploymentID: snapshot.Version.DeploymentID, ActivationEpoch: snapshot.Version.ActivationEpoch, Generation: snapshot.Approvals.OwnerCredentialGeneration, TokenSHA256: tokenHash, UpdatedAt: now}
	loaded, readErr := store.ReadJSON[ownerCredentialRecord](s.paths.OwnerCredential)
	if os.IsNotExist(readErr) {
		return s.writeCatalogTransaction(transactionTarget{path: s.paths.OwnerCredential, value: record})
	}
	if readErr != nil {
		return readErr
	}
	if loaded.SchemaVersion != ownerCredentialSchema || loaded.DeploymentID != snapshot.Version.DeploymentID || loaded.Generation < 1 || domainValidateHex64(loaded.TokenSHA256) != nil || (loaded.PreviousTokenSHA256 != "" && (domainValidateHex64(loaded.PreviousTokenSHA256) != nil || loaded.PreviousTokenSHA256 == loaded.TokenSHA256)) {
		return fmt.Errorf("owner credential record is corrupt")
	}
	if loaded.TokenSHA256 == tokenHash {
		if loaded.Generation != snapshot.Approvals.OwnerCredentialGeneration {
			return fmt.Errorf("owner credential generation mismatch")
		}
		if loaded.ActivationEpoch == snapshot.Version.ActivationEpoch {
			return nil
		}
		record.Generation = loaded.Generation
		record.PreviousTokenSHA256 = loaded.PreviousTokenSHA256
		return s.writeCatalogTransaction(transactionTarget{path: s.paths.OwnerCredential, value: record})
	}
	invalidateApprovalsForCredentialChange(&snapshot.Approvals, now)
	record.Generation = snapshot.Approvals.OwnerCredentialGeneration
	record.PreviousTokenSHA256 = loaded.TokenSHA256
	return s.writeCatalogTransaction(transactionTarget{path: s.paths.Approvals, value: snapshot.Approvals}, transactionTarget{path: s.paths.OwnerCredential, value: record})
}
