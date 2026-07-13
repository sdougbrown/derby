package approvals

import "github.com/sdougbrown/derby/bridge/internal/domain"

type State string

const (
	StateRequested   State = "requested"
	StateApproved    State = "approved"
	StateRejected    State = "rejected"
	StateExecuted    State = "executed"
	StateExpired     State = "expired"
	StateInvalidated State = "invalidated"
)

func (s State) Validate(field string) error {
	switch s {
	case StateRequested, StateApproved, StateRejected, StateExecuted, StateExpired, StateInvalidated:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(s)}
	}
}

type InvalidationReason string

const (
	ReasonCredentialGenerationMismatch InvalidationReason = "credential_generation_mismatch"
	ReasonActivationEpochMismatch      InvalidationReason = "activation_epoch_mismatch"
)

func (r InvalidationReason) Validate(field string) error {
	switch r {
	case ReasonCredentialGenerationMismatch, ReasonActivationEpochMismatch:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(r)}
	}
}

type Action string

const (
	ActionApprove                        Action = "approve"
	ActionReject                         Action = "reject"
	ActionExecute                        Action = "execute"
	ActionExpire                         Action = "expire"
	ActionInvalidateCredentialGeneration Action = "invalidate_credential_generation"
	ActionInvalidateActivationEpoch      Action = "invalidate_activation_epoch"
)

type Outcome struct {
	Kind               string
	ToState            State
	Idempotent         bool
	InvalidationReason *InvalidationReason
}

type TransitionError struct{ Code string }

func (e TransitionError) Error() string { return e.Code }

func ApplyTransition(from State, action Action) (Outcome, error) {
	if err := from.Validate("from_state"); err != nil {
		return Outcome{}, err
	}
	switch action {
	case ActionApprove:
		switch from {
		case StateRequested:
			return Outcome{Kind: "transition", ToState: StateApproved}, nil
		case StateApproved:
			return Outcome{Kind: "no_change", ToState: StateApproved, Idempotent: true}, nil
		case StateExpired, StateInvalidated:
			return Outcome{}, TransitionError{Code: "terminal_immutable"}
		default:
			return Outcome{}, TransitionError{Code: "decision_immutable"}
		}
	case ActionReject:
		switch from {
		case StateRequested:
			return Outcome{Kind: "transition", ToState: StateRejected}, nil
		case StateRejected:
			return Outcome{Kind: "no_change", ToState: StateRejected, Idempotent: true}, nil
		case StateApproved:
			return Outcome{}, TransitionError{Code: "decision_immutable"}
		case StateExpired, StateInvalidated:
			return Outcome{}, TransitionError{Code: "terminal_immutable"}
		default:
			return Outcome{}, TransitionError{Code: "decision_immutable"}
		}
	case ActionExecute:
		switch from {
		case StateApproved:
			return Outcome{Kind: "transition", ToState: StateExecuted}, nil
		case StateExecuted:
			return Outcome{Kind: "no_change", ToState: StateExecuted, Idempotent: true}, nil
		case StateRequested:
			return Outcome{}, TransitionError{Code: "approval_not_approved"}
		case StateExpired, StateInvalidated:
			return Outcome{}, TransitionError{Code: "terminal_immutable"}
		default:
			return Outcome{}, TransitionError{Code: "decision_immutable"}
		}
	case ActionExpire:
		switch from {
		case StateRequested, StateApproved:
			return Outcome{Kind: "transition", ToState: StateExpired}, nil
		default:
			return Outcome{}, TransitionError{Code: "terminal_immutable"}
		}
	case ActionInvalidateCredentialGeneration:
		if from != StateRequested && from != StateApproved {
			return Outcome{}, TransitionError{Code: "terminal_immutable"}
		}
		reason := ReasonCredentialGenerationMismatch
		return Outcome{Kind: "transition", ToState: StateInvalidated, InvalidationReason: &reason}, nil
	case ActionInvalidateActivationEpoch:
		if from != StateRequested && from != StateApproved {
			return Outcome{}, TransitionError{Code: "terminal_immutable"}
		}
		reason := ReasonActivationEpochMismatch
		return Outcome{Kind: "transition", ToState: StateInvalidated, InvalidationReason: &reason}, nil
	default:
		return Outcome{}, domain.ValidationError{Field: "action", Code: "invalid_enum", Message: string(action)}
	}
}

type OperationKind string

const (
	OperationSourceEdit OperationKind = "source_edit"
	OperationGitStage   OperationKind = "git_stage"
	OperationGitUnstage OperationKind = "git_unstage"
	OperationGitCommit  OperationKind = "git_commit"
)

func (k OperationKind) Validate(field string) error {
	switch k {
	case OperationSourceEdit, OperationGitStage, OperationGitUnstage, OperationGitCommit:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(k)}
	}
}

type RequestSource string

const (
	RequestSourceOwner       RequestSource = "owner"
	RequestSourceJob         RequestSource = "job"
	RequestSourceGeneratedUI RequestSource = "generated_ui"
)

func (s RequestSource) Validate(field string) error {
	switch s {
	case RequestSourceOwner, RequestSourceJob, RequestSourceGeneratedUI:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(s)}
	}
}

type Record struct {
	ApprovalID           string              `json:"approval_id"`
	State                State               `json:"state"`
	RequestedAt          string              `json:"requested_at"`
	UpdatedAt            string              `json:"updated_at"`
	ExpiresAt            string              `json:"expires_at"`
	ActivationEpoch      int                 `json:"activation_epoch"`
	CredentialGeneration int                 `json:"credential_generation"`
	ProjectID            string              `json:"project_id"`
	OperationKind        OperationKind       `json:"operation_kind"`
	RequestSource        RequestSource       `json:"request_source"`
	RequestJobID         *string             `json:"request_job_id"`
	RequestMessageID     *string             `json:"request_message_id"`
	Nonce                string              `json:"nonce"`
	HeadSHA              *string             `json:"head_sha"`
	ContentSHA256        *string             `json:"content_sha256"`
	InvalidationReason   *InvalidationReason `json:"invalidation_reason"`
}

func (r Record) Validate() error {
	if err := domain.ValidatePrefixedID("approval_id", r.ApprovalID, "apr"); err != nil {
		return err
	}
	if err := r.State.Validate("state"); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("requested_at", r.RequestedAt); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("updated_at", r.UpdatedAt); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("expires_at", r.ExpiresAt); err != nil {
		return err
	}
	if err := domain.ValidateEpoch("activation_epoch", r.ActivationEpoch); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("credential_generation", r.CredentialGeneration); err != nil {
		return err
	}
	if err := domain.ValidateProjectID("project_id", r.ProjectID); err != nil {
		return err
	}
	if err := r.OperationKind.Validate("operation_kind"); err != nil {
		return err
	}
	if err := r.RequestSource.Validate("request_source"); err != nil {
		return err
	}
	if r.RequestJobID != nil {
		if err := domain.ValidatePrefixedID("request_job_id", *r.RequestJobID, "job"); err != nil {
			return err
		}
	}
	if r.RequestMessageID != nil {
		if err := domain.ValidatePrefixedID("request_message_id", *r.RequestMessageID, "msg"); err != nil {
			return err
		}
	}
	switch r.RequestSource {
	case RequestSourceOwner:
		if r.RequestJobID != nil || r.RequestMessageID != nil {
			return domain.ValidationError{Field: "request_source", Code: "invalid_value", Message: "owner requests cannot claim job or message context"}
		}
	case RequestSourceJob:
		if r.RequestJobID == nil {
			return domain.ValidationError{Field: "request_job_id", Code: "invalid_value", Message: "job requests require a job ID"}
		}
	case RequestSourceGeneratedUI:
		if r.RequestJobID == nil || r.RequestMessageID == nil {
			return domain.ValidationError{Field: "request_source", Code: "invalid_value", Message: "generated UI requests require job and message context"}
		}
	}
	if err := domain.ValidateNonce("nonce", r.Nonce); err != nil {
		return err
	}
	if err := domain.ValidateOptionalHex40("head_sha", r.HeadSHA); err != nil {
		return err
	}
	if err := domain.ValidateOptionalHex64("content_sha256", r.ContentSHA256); err != nil {
		return err
	}
	if r.InvalidationReason != nil {
		if err := r.InvalidationReason.Validate("invalidation_reason"); err != nil {
			return err
		}
	}
	if r.State == StateInvalidated && r.InvalidationReason == nil {
		return domain.ValidationError{Field: "invalidation_reason", Code: "invalid_value", Message: "invalidated approvals require a reason"}
	}
	return nil
}
