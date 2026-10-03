package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

const OwnershipSchemaVersion = "derby.runtime-ownership.v1"

// ProcessOwnership is the durable evidence Derby records immediately after a
// child process starts and before the corresponding job becomes working. It is
// intentionally free of credentials and prompts.
type ProcessOwnership struct {
	SchemaVersion    string                `json:"schema_version"`
	JobID            string                `json:"job_id"`
	ConversationID   string                `json:"conversation_id"`
	BackendKind      runconfig.BackendKind `json:"backend_kind"`
	RunNonce         string                `json:"run_nonce"`
	PID              int                   `json:"pid"`
	PGID             int                   `json:"pgid"`
	Executable       string                `json:"executable"`
	ExecutableSHA256 string                `json:"executable_sha256"`
	CommandSHA256    string                `json:"command_sha256"`
	StartedAt        string                `json:"started_at"`
	ControlSocket    string                `json:"control_socket"`
	SupervisorRunID  string                `json:"supervisor_run_id"`
	HandshakeAt      string                `json:"handshake_at"`
}

func (o ProcessOwnership) Validate() error {
	if o.SchemaVersion != OwnershipSchemaVersion {
		return domain.ValidationError{Field: "schema_version", Code: "invalid_value", Message: o.SchemaVersion}
	}
	if err := domain.ValidatePrefixedID("job_id", o.JobID, "job"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("conversation_id", o.ConversationID, "conv"); err != nil {
		return err
	}
	if err := o.BackendKind.Validate("backend_kind"); err != nil {
		return err
	}
	if !strings.HasPrefix(o.RunNonce, "nonce_") || len(o.RunNonce) != len("nonce_")+32 {
		return domain.ValidationError{Field: "run_nonce", Code: "invalid_identifier", Message: "must contain 128 bits of lowercase hexadecimal entropy"}
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(o.RunNonce, "nonce_")); err != nil {
		return domain.ValidationError{Field: "run_nonce", Code: "invalid_identifier", Message: "must contain lowercase hexadecimal entropy"}
	}
	if err := domain.ValidatePositiveInt("pid", o.PID); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("pgid", o.PGID); err != nil {
		return err
	}
	if o.PGID != o.PID {
		return domain.ValidationError{Field: "pgid", Code: "invalid_value", Message: "Derby-owned Avenor must lead its process group"}
	}
	if err := domain.ValidateAbsolutePath("executable", o.Executable); err != nil {
		return err
	}
	if err := domain.ValidateHex64("executable_sha256", o.ExecutableSHA256); err != nil {
		return err
	}
	if err := domain.ValidateHex64("command_sha256", o.CommandSHA256); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("started_at", o.StartedAt); err != nil {
		return err
	}
	if err := domain.ValidateAbsolutePath("control_socket", o.ControlSocket); err != nil {
		return err
	}
	if !strings.Contains(filepath.Base(o.ControlSocket), strings.TrimPrefix(o.RunNonce, "nonce_")) {
		return domain.ValidationError{Field: "control_socket", Code: "invalid_value", Message: "socket path is not bound to the run nonce"}
	}
	if len(o.SupervisorRunID) < 8 || len(o.SupervisorRunID) > 128 {
		return domain.ValidationError{Field: "supervisor_run_id", Code: "invalid_identifier", Message: "unexpected Avenor run identity"}
	}
	return domain.ValidateTimestamp("handshake_at", o.HandshakeAt)
}

// LaunchRequest contains the immutable, already validated input for one run.
// ServerURL is required only for project-bound opencode-http. WorkingDirectory
// is required only for Pi; Avenor's opencode-http adapter must not receive it.
type LaunchRequest struct {
	JobID             string                      `json:"job_id"`
	ConversationID    string                      `json:"conversation_id"`
	ResolvedConfig    runconfig.ResolvedRunConfig `json:"resolved_run_config"`
	Prompt            string                      `json:"prompt"`
	AttachmentPaths   []string                    `json:"attachment_paths,omitempty"`
	WorkingDirectory  string                      `json:"working_directory,omitempty"`
	ServerURL         string                      `json:"server_url,omitempty"`
	BackendGeneration string                      `json:"backend_generation,omitempty"`
	ResumeSessionID   string                      `json:"resume_session_id,omitempty"`
	EventPath         string                      `json:"event_path"`
	ControlSocket     string                      `json:"control_socket"`
}

func (r LaunchRequest) Validate() error {
	if err := domain.ValidatePrefixedID("job_id", r.JobID, "job"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("conversation_id", r.ConversationID, "conv"); err != nil {
		return err
	}
	if err := r.ResolvedConfig.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(r.Prompt) == "" {
		return domain.ValidationError{Field: "prompt", Code: "invalid_value", Message: "must not be blank"}
	}
	if len(r.Prompt) > 1<<20 {
		return domain.ValidationError{Field: "prompt", Code: "invalid_value", Message: "must not exceed 1048576 bytes"}
	}
	if err := domain.ValidateAbsolutePath("event_path", r.EventPath); err != nil {
		return err
	}
	if err := domain.ValidateAbsolutePath("control_socket", r.ControlSocket); err != nil {
		return err
	}
	if len(r.AttachmentPaths) > 10 {
		return domain.ValidationError{Field: "attachment_paths", Code: "invalid_value", Message: "must not contain more than 10 paths"}
	}
	seenAttachmentPaths := make(map[string]struct{}, len(r.AttachmentPaths))
	for i, path := range r.AttachmentPaths {
		if err := domain.ValidateAbsolutePath(fmt.Sprintf("attachment_paths[%d]", i), path); err != nil {
			return err
		}
		if _, duplicate := seenAttachmentPaths[path]; duplicate {
			return domain.ValidationError{Field: fmt.Sprintf("attachment_paths[%d]", i), Code: "invalid_value", Message: "attachment paths must be unique"}
		}
		seenAttachmentPaths[path] = struct{}{}
	}
	switch r.ResolvedConfig.BackendKind {
	case runconfig.BackendPi:
		if err := domain.ValidateAbsolutePath("working_directory", r.WorkingDirectory); err != nil {
			return err
		}
		if r.ServerURL != "" {
			return domain.ValidationError{Field: "server_url", Code: "invalid_value", Message: "Pi runs cannot select an HTTP server"}
		}
		if r.BackendGeneration != "" {
			return domain.ValidationError{Field: "backend_generation", Code: "invalid_value", Message: "Pi runs do not use managed backend generations"}
		}
	case runconfig.BackendOpenCodeHTTP:
		if r.WorkingDirectory != "" {
			return domain.ValidationError{Field: "working_directory", Code: "invalid_value", Message: "opencode-http project binding is owned by its managed server"}
		}
		if err := domain.ValidateLoopbackURL("server_url", r.ServerURL); err != nil {
			return err
		}
		if err := domain.ValidateHex64("backend_generation", r.BackendGeneration); err != nil {
			return err
		}
		if r.ResolvedConfig.ProjectID == nil || r.ResolvedConfig.ProjectRootHash == nil || r.ResolvedConfig.BackendInstanceID == nil {
			return domain.ValidationError{Field: "resolved_run_config", Code: "invalid_value", Message: "opencode-http requires a project-bound backend instance"}
		}
	case runconfig.BackendDirect:
		if r.WorkingDirectory != "" {
			return domain.ValidationError{Field: "working_directory", Code: "invalid_value", Message: "direct runs have no project working directory"}
		}
		if r.ServerURL != "" {
			return domain.ValidationError{Field: "server_url", Code: "invalid_value", Message: "direct runs cannot select an HTTP server"}
		}
		if r.BackendGeneration != "" {
			return domain.ValidationError{Field: "backend_generation", Code: "invalid_value", Message: "direct runs do not use managed backend generations"}
		}
	default:
		return domain.ValidationError{Field: "backend_kind", Code: "invalid_enum", Message: string(r.ResolvedConfig.BackendKind)}
	}
	return nil
}

// PersistOwnership must durably record ownership before Launch returns and
// before Derby treats a run as working. Returning an error causes the runtime
// to terminate and reap the new child.
type PersistOwnership func(ProcessOwnership) error

type EventKind string

const (
	EventSessionStarted EventKind = "session_started"
	EventAnswerDelta    EventKind = "answer_delta"
	EventStatus         EventKind = "status"
)

// Event is the small, sanitized runtime-to-Derby surface. Backend-private
// fields and raw reasoning never cross this interface.
type Event struct {
	Kind      EventKind
	SessionID string
	Text      string
	Phase     string
}

type FinishReason string

const (
	FinishEndTurn   FinishReason = "end_turn"
	FinishCancelled FinishReason = "cancelled"
	FinishFailed    FinishReason = "failed"
	FinishTimeout   FinishReason = "timeout"
	FinishRecovered FinishReason = "recovered"
)

type Result struct {
	Reason        FinishReason
	SessionID     string
	StopReason    string
	FailureCode   string
	ProcessExited bool
	Err           error
}

// Run represents a child that Derby owns in this process.
type Run interface {
	Ownership() ProcessOwnership
	Events() <-chan Event
	Wait(context.Context) Result
	// Cancel performs terminate, bounded grace, kill if required, and reap.
	Cancel(context.Context, time.Duration) error
}

type ReconcileState string

const (
	ReconcileGone       ReconcileState = "gone"
	ReconcileTerminated ReconcileState = "terminated"
	ReconcileUnverified ReconcileState = "unverified"
)

type ReconcileResult struct {
	State ReconcileState
}

// AgentRuntime is the only bridge boundary allowed to launch or control Avenor.
type AgentRuntime interface {
	ValidateConfig(runconfig.ResolvedRunConfig) error
	Launch(context.Context, LaunchRequest, PersistOwnership) (Run, error)
	Reconcile(context.Context, ProcessOwnership) (ReconcileResult, error)
	Shutdown(context.Context) error
}

type LaunchErrorCode string

const (
	LaunchCodeBackendUnavailable LaunchErrorCode = "backend_unavailable"
	LaunchCodeLaunchFailed       LaunchErrorCode = "launch_failed"
	LaunchCodeSocketUnavailable  LaunchErrorCode = "socket_unavailable"
	LaunchCodeOwnershipConflict  LaunchErrorCode = "ownership_conflict"
	LaunchCodeCapabilityStale    LaunchErrorCode = "capability_stale"
	LaunchCodeProjectMismatch    LaunchErrorCode = "project_mismatch"
	LaunchCodeProfileUnavailable LaunchErrorCode = "profile_unavailable"
	LaunchCodeModelUnsupported   LaunchErrorCode = "model_unsupported"
)

type LaunchError struct {
	Code    LaunchErrorCode
	Message string
	Err     error
}

func (e LaunchError) Error() string {
	if e.Message == "" {
		return string(e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}
func (e LaunchError) Unwrap() error { return e.Err }

func HashCommand(executable string, args []string) string {
	encoded, _ := json.Marshal(struct {
		Executable string   `json:"executable"`
		Arguments  []string `json:"arguments"`
	}{executable, args})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
