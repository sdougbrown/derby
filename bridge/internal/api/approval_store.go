package api

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/approvals"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const approvalPayloadSchema = "derby.approval-payloads.v1"
const maxApprovalPayloadCatalogBytes = 16 << 20

type approvalPayloadCatalog struct {
	domain.StoreHeader
	Payloads []approvalPayload `json:"payloads"`
}
type approvalPayload struct {
	ApprovalID          string                   `json:"approval_id"`
	OperationKind       approvals.OperationKind  `json:"operation_kind"`
	ProjectID           string                   `json:"project_id"`
	Path                string                   `json:"path,omitempty"`
	Paths               []string                 `json:"paths,omitempty"`
	OriginalSHA256      string                   `json:"original_sha256,omitempty"`
	NewText             string                   `json:"new_text,omitempty"`
	ExpectedHeadSHA     string                   `json:"expected_head_sha,omitempty"`
	ExpectedIndexSHA256 string                   `json:"expected_index_sha256,omitempty"`
	CommitMessage       string                   `json:"commit_message,omitempty"`
	PathSnapshots       []derbygit.PathSnapshot  `json:"path_snapshots,omitempty"`
	Execution           *approvalExecutionStored `json:"execution,omitempty"`
}
type approvalExecutionStored struct {
	SourcePath      string   `json:"source_path,omitempty"`
	SourceSHA256    string   `json:"source_sha256,omitempty"`
	SourceSizeBytes int64    `json:"source_size_bytes,omitempty"`
	GitCommitSHA    string   `json:"git_commit_sha,omitempty"`
	StagedPaths     []string `json:"staged_paths,omitempty"`
	UnstagedPaths   []string `json:"unstaged_paths,omitempty"`
	ExecutedAt      string   `json:"executed_at"`
}

func (c approvalPayloadCatalog) Validate() error {
	if err := c.StoreHeader.Validate(approvalPayloadSchema); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, payload := range c.Payloads {
		if seen[payload.ApprovalID] {
			return fmt.Errorf("duplicate approval payload")
		}
		seen[payload.ApprovalID] = true
		if err := domain.ValidatePrefixedID("approval_id", payload.ApprovalID, "apr"); err != nil {
			return err
		}
		if err := payload.OperationKind.Validate("operation_kind"); err != nil {
			return err
		}
		if err := domain.ValidateProjectID("project_id", payload.ProjectID); err != nil {
			return err
		}
		if err := payload.validate(); err != nil {
			return err
		}
		if payload.Execution != nil {
			if err := payload.validateExecution(); err != nil {
				return err
			}
		}
	}
	return nil
}
func (p approvalPayload) validate() error {
	switch p.OperationKind {
	case approvals.OperationSourceEdit:
		if !validStoredRelativePath(p.Path) || domain.ValidateHex64("original_sha256", p.OriginalSHA256) != nil || !utf8.ValidString(p.NewText) || strings.IndexByte(p.NewText, 0) >= 0 || len(p.NewText) > 1<<20 || len(p.Paths) > 0 || p.ExpectedHeadSHA != "" || p.ExpectedIndexSHA256 != "" || len(p.PathSnapshots) > 0 || p.CommitMessage != "" {
			return fmt.Errorf("invalid source approval payload")
		}
	case approvals.OperationGitStage, approvals.OperationGitUnstage:
		if len(p.Paths) < 1 || len(p.Paths) > 100 || len(p.PathSnapshots) != len(p.Paths) || domain.ValidateHex40("expected_head_sha", p.ExpectedHeadSHA) != nil || domain.ValidateHex64("expected_index_sha256", p.ExpectedIndexSHA256) != nil || p.Path != "" || p.OriginalSHA256 != "" || p.NewText != "" || p.CommitMessage != "" {
			return fmt.Errorf("invalid Git path approval payload")
		}
		seen := map[string]bool{}
		for _, value := range p.Paths {
			if !validStoredRelativePath(value) || seen[value] {
				return fmt.Errorf("invalid Git approval path")
			}
			seen[value] = true
			snapshot := p.PathSnapshots[len(seen)-1]
			if snapshot.Path != value {
				return fmt.Errorf("approval snapshot path mismatch")
			}
			if snapshot.Deleted {
				if snapshot.ContentSHA256 != "" || snapshot.GitBlobSHA != "" || snapshot.Mode != "" {
					return fmt.Errorf("invalid deleted approval snapshot")
				}
			} else if domain.ValidateHex64("content_sha256", snapshot.ContentSHA256) != nil || domain.ValidateHex40("git_blob_sha", snapshot.GitBlobSHA) != nil || (snapshot.Mode != "100644" && snapshot.Mode != "100755") {
				return fmt.Errorf("invalid approval path snapshot")
			}
		}
	case approvals.OperationGitCommit:
		if domain.ValidateHex40("expected_head_sha", p.ExpectedHeadSHA) != nil || domain.ValidateHex64("expected_index_sha256", p.ExpectedIndexSHA256) != nil || !utf8.ValidString(p.CommitMessage) || len(p.CommitMessage) < 1 || len(p.CommitMessage) > 4096 || strings.IndexByte(p.CommitMessage, 0) >= 0 || p.Path != "" || p.OriginalSHA256 != "" || len(p.Paths) > 0 || len(p.PathSnapshots) > 0 || p.NewText != "" {
			return fmt.Errorf("invalid commit approval payload")
		}
	}
	return nil
}
func (p approvalPayload) validateExecution() error {
	e := p.Execution
	if e == nil {
		return nil
	}
	if err := domain.ValidateTimestamp("executed_at", e.ExecutedAt); err != nil {
		return err
	}
	switch p.OperationKind {
	case approvals.OperationSourceEdit:
		if e.SourcePath != p.Path || domain.ValidateHex64("source_sha256", e.SourceSHA256) != nil || e.SourceSizeBytes < 0 || e.GitCommitSHA != "" || len(e.StagedPaths) > 0 || len(e.UnstagedPaths) > 0 {
			return fmt.Errorf("invalid source execution")
		}
	case approvals.OperationGitStage:
		if len(e.StagedPaths) != len(p.Paths) || len(e.UnstagedPaths) > 0 || e.GitCommitSHA != "" || e.SourcePath != "" {
			return fmt.Errorf("invalid stage execution")
		}
		for i := range p.Paths {
			if e.StagedPaths[i] != p.Paths[i] {
				return fmt.Errorf("stage execution path mismatch")
			}
		}
	case approvals.OperationGitUnstage:
		if len(e.UnstagedPaths) != len(p.Paths) || len(e.StagedPaths) > 0 || e.GitCommitSHA != "" || e.SourcePath != "" {
			return fmt.Errorf("invalid unstage execution")
		}
		for i := range p.Paths {
			if e.UnstagedPaths[i] != p.Paths[i] {
				return fmt.Errorf("unstage execution path mismatch")
			}
		}
	case approvals.OperationGitCommit:
		if domain.ValidateHex40("git_commit_sha", e.GitCommitSHA) != nil || e.SourcePath != "" || len(e.StagedPaths) > 0 || len(e.UnstagedPaths) > 0 {
			return fmt.Errorf("invalid commit execution")
		}
	}
	return nil
}
func validStoredRelativePath(value string) bool {
	return value != "" && !strings.HasPrefix(value, "/") && path.Clean(value) == value && !strings.Contains(value, "\\") && !strings.Contains(value, "//") && !strings.Contains(value, "../") && value != ".."
}

func validateApprovalPayloadLinks(records []approvals.Record, payloads []approvalPayload) error {
	byID := map[string]approvals.Record{}
	nonces := map[string]bool{}
	for _, record := range records {
		if _, ok := byID[record.ApprovalID]; ok {
			return fmt.Errorf("duplicate approval id")
		}
		if nonces[record.Nonce] {
			return fmt.Errorf("duplicate approval nonce")
		}
		byID[record.ApprovalID] = record
		nonces[record.Nonce] = true
	}
	for _, payload := range payloads {
		record, ok := byID[payload.ApprovalID]
		if !ok || record.OperationKind != payload.OperationKind || record.ProjectID != payload.ProjectID {
			return fmt.Errorf("approval payload identity mismatch")
		}
		if (record.State == approvals.StateExecuted) != (payload.Execution != nil) {
			return fmt.Errorf("approval execution state mismatch")
		}
	}
	return nil
}

func validateApprovalPayloadCatalogCreateSize(catalog approvalPayloadCatalog) error {
	data, err := json.Marshal(catalog)
	if err != nil {
		return err
	}
	if len(data) > maxApprovalPayloadCatalogBytes-(1<<20) {
		return fmt.Errorf("approval payload catalog create reserve exhausted")
	}
	return nil
}
func validateApprovalPayloadCatalogSize(catalog approvalPayloadCatalog) error {
	data, err := json.Marshal(catalog)
	if err != nil {
		return err
	}
	if len(data) > maxApprovalPayloadCatalogBytes {
		return fmt.Errorf("approval payload catalog exceeds limit")
	}
	return nil
}
func validateApprovalPayloadFileSize(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxApprovalPayloadCatalogBytes {
		return fmt.Errorf("approval payload catalog is unsafe or oversized")
	}
	return nil
}

func findApprovalPayload(values []approvalPayload, id string) (approvalPayload, int) {
	for index, value := range values {
		if value.ApprovalID == id {
			return value, index
		}
	}
	return approvalPayload{}, -1
}

const ownerCredentialSchema = "derby.owner-credential.v1"

type ownerCredentialRecord struct {
	SchemaVersion       string `json:"schema_version"`
	DeploymentID        string `json:"deployment_id"`
	ActivationEpoch     int    `json:"activation_epoch"`
	Generation          int    `json:"generation"`
	TokenSHA256         string `json:"token_sha256"`
	PreviousTokenSHA256 string `json:"previous_token_sha256,omitempty"`
	UpdatedAt           string `json:"updated_at"`
}

func (r ownerCredentialRecord) Validate(version store.VersionStore) error {
	if r.SchemaVersion != ownerCredentialSchema || r.DeploymentID != version.DeploymentID || r.ActivationEpoch != version.ActivationEpoch || r.Generation < 1 {
		return fmt.Errorf("owner credential record identity mismatch")
	}
	if domain.ValidateHex64("token_sha256", r.TokenSHA256) != nil {
		return fmt.Errorf("owner credential hash invalid")
	}
	if r.PreviousTokenSHA256 != "" {
		if domain.ValidateHex64("previous_token_sha256", r.PreviousTokenSHA256) != nil || r.PreviousTokenSHA256 == r.TokenSHA256 {
			return fmt.Errorf("previous owner credential hash invalid")
		}
	}
	return domain.ValidateTimestamp("updated_at", r.UpdatedAt)
}
