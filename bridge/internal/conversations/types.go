package conversations

import (
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

type LockState string

const (
	LockStateConfigurable LockState = "configurable"
	LockStateLocked       LockState = "locked"
)

func (s LockState) Validate(field string) error {
	switch s {
	case LockStateConfigurable, LockStateLocked:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(s)}
	}
}

type ChangeKind string

const (
	ChangeInitialSubmission ChangeKind = "initial_submission"
	ChangeBackendKind       ChangeKind = "backend_kind"
	ChangeProject           ChangeKind = "project"
	ChangeAgentProfile      ChangeKind = "agent_profile"
	ChangeModel             ChangeKind = "model"
	ChangeReasoning         ChangeKind = "reasoning"
)

func (c ChangeKind) Validate(field string) error {
	switch c {
	case ChangeInitialSubmission, ChangeBackendKind, ChangeProject, ChangeAgentProfile, ChangeModel, ChangeReasoning:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(c)}
	}
}

type TransitionOutcome struct {
	Kind           string
	ToLockState    LockState
	ChildLockState LockState
	Idempotent     bool
}

type TransitionError struct {
	Code string
}

func (e TransitionError) Error() string { return e.Code }

func ApplyChange(lockState LockState, changeKind ChangeKind, canSafeSwitch bool) (TransitionOutcome, error) {
	if err := lockState.Validate("from_lock_state"); err != nil {
		return TransitionOutcome{}, err
	}
	if err := changeKind.Validate("change_kind"); err != nil {
		return TransitionOutcome{}, err
	}
	if lockState == LockStateConfigurable {
		if changeKind == ChangeInitialSubmission {
			return TransitionOutcome{Kind: "transition", ToLockState: LockStateLocked}, nil
		}
		return TransitionOutcome{Kind: "no_change", ToLockState: LockStateConfigurable}, nil
	}
	if changeKind == ChangeModel || changeKind == ChangeReasoning {
		if canSafeSwitch {
			return TransitionOutcome{Kind: "no_change", ToLockState: LockStateLocked}, nil
		}
		return TransitionOutcome{}, TransitionError{Code: "fork_required"}
	}
	if changeKind == ChangeInitialSubmission {
		return TransitionOutcome{}, TransitionError{Code: "fork_required"}
	}
	return TransitionOutcome{}, TransitionError{Code: "fork_required"}
}

func ValidateFork(source LockState) (TransitionOutcome, error) {
	if err := source.Validate("source_lock_state"); err != nil {
		return TransitionOutcome{}, err
	}
	if source != LockStateLocked {
		return TransitionOutcome{}, TransitionError{Code: "fork_not_required"}
	}
	return TransitionOutcome{Kind: "valid", ChildLockState: LockStateConfigurable}, nil
}

func ValidatePromotion(sourceLock LockState, sourceWorkflow, targetWorkflow runconfig.WorkflowKind, sourceBackend runconfig.BackendKind) (TransitionOutcome, error) {
	if err := sourceLock.Validate("source_lock_state"); err != nil {
		return TransitionOutcome{}, err
	}
	if err := sourceWorkflow.Validate("source_workflow_kind"); err != nil {
		return TransitionOutcome{}, err
	}
	if err := targetWorkflow.Validate("target_workflow_kind"); err != nil {
		return TransitionOutcome{}, err
	}
	if err := sourceBackend.Validate("source_backend_kind"); err != nil {
		return TransitionOutcome{}, err
	}
	if sourceLock != LockStateLocked {
		return TransitionOutcome{}, TransitionError{Code: "promotion_requires_locked_source"}
	}
	if sourceBackend != runconfig.BackendPi {
		return TransitionOutcome{}, TransitionError{Code: "promotion_requires_pi_source"}
	}
	if sourceWorkflow != runconfig.WorkflowChat && sourceWorkflow != runconfig.WorkflowExplore {
		return TransitionOutcome{}, TransitionError{Code: "promotion_requires_chat_or_explore_source"}
	}
	if targetWorkflow != runconfig.WorkflowExecute {
		return TransitionOutcome{}, TransitionError{Code: "promotion_target_must_be_execute"}
	}
	return TransitionOutcome{Kind: "valid", ChildLockState: LockStateConfigurable}, nil
}

type Lock struct {
	State                 LockState               `json:"state"`
	LockedAt              *string                 `json:"locked_at"`
	BackendKind           *runconfig.BackendKind  `json:"backend_kind"`
	ProjectID             *string                 `json:"project_id"`
	AgentProfile          *string                 `json:"agent_profile"`
	ModelSwitchPolicy     *runconfig.SwitchPolicy `json:"model_switch_policy"`
	ReasoningSwitchPolicy *runconfig.SwitchPolicy `json:"reasoning_switch_policy"`
}

func (l Lock) Validate() error {
	if err := l.State.Validate("state"); err != nil {
		return err
	}
	if l.State == LockStateConfigurable {
		if l.LockedAt != nil || l.BackendKind != nil || l.ProjectID != nil || l.AgentProfile != nil || l.ModelSwitchPolicy != nil || l.ReasoningSwitchPolicy != nil {
			return domain.ValidationError{Field: "lock", Code: "invalid_value", Message: "configurable lock cannot contain latched fields"}
		}
		return nil
	}
	if l.LockedAt == nil {
		return domain.ValidationError{Field: "locked_at", Code: "invalid_value", Message: "required for locked conversations"}
	}
	if err := domain.ValidateOptionalTimestamp("locked_at", l.LockedAt); err != nil {
		return err
	}
	if l.BackendKind == nil {
		return domain.ValidationError{Field: "backend_kind", Code: "invalid_value", Message: "required for locked conversations"}
	}
	if err := l.BackendKind.Validate("backend_kind"); err != nil {
		return err
	}
	if l.ProjectID != nil {
		if err := domain.ValidateProjectID("project_id", *l.ProjectID); err != nil {
			return err
		}
	}
	if l.AgentProfile != nil {
		if err := domain.ValidatePrefixedID("agent_profile", *l.AgentProfile, "profile"); err != nil {
			return err
		}
	}
	if l.ModelSwitchPolicy == nil || l.ReasoningSwitchPolicy == nil {
		return domain.ValidationError{Field: "switch_policy", Code: "invalid_value", Message: "locked conversations require switch policies"}
	}
	if err := l.ModelSwitchPolicy.Validate("model_switch_policy"); err != nil {
		return err
	}
	return l.ReasoningSwitchPolicy.Validate("reasoning_switch_policy")
}

type ForkLink struct {
	ConversationID string `json:"conversation_id"`
	JobID          string `json:"job_id"`
	Reason         string `json:"reason"`
	ContextHash    string `json:"context_hash"`
}

func (l ForkLink) Validate() error {
	return domain.FirstError(
		domain.ValidatePrefixedID("conversation_id", l.ConversationID, "conv"),
		domain.ValidatePrefixedID("job_id", l.JobID, "job"),
		domain.ValidateHex64("context_hash", l.ContextHash),
	)
}

type PromotionLink struct {
	SourceConversationID  string `json:"source_conversation_id"`
	SourceJobID           string `json:"source_job_id"`
	ObjectiveHash         string `json:"objective_hash"`
	TranscriptExcerptHash string `json:"transcript_excerpt_hash"`
	ProjectContextHash    string `json:"project_context_hash"`
}

func (l PromotionLink) Validate() error {
	return domain.FirstError(
		domain.ValidatePrefixedID("source_conversation_id", l.SourceConversationID, "conv"),
		domain.ValidatePrefixedID("source_job_id", l.SourceJobID, "job"),
		domain.ValidateHex64("objective_hash", l.ObjectiveHash),
		domain.ValidateHex64("transcript_excerpt_hash", l.TranscriptExcerptHash),
		domain.ValidateHex64("project_context_hash", l.ProjectContextHash),
	)
}

type Record struct {
	ConversationID         string                 `json:"conversation_id"`
	CreatedAt              string                 `json:"created_at"`
	UpdatedAt              string                 `json:"updated_at"`
	WorkflowKind           runconfig.WorkflowKind `json:"workflow_kind"`
	Title                  string                 `json:"title"`
	PresetID               string                 `json:"preset_id"`
	ProjectID              *string                `json:"project_id"`
	SelectedBackendKind    runconfig.BackendKind  `json:"selected_backend_kind"`
	SelectedAgentProfile   *string                `json:"selected_agent_profile"`
	SelectedModel          *string                `json:"selected_model"`
	SelectedReasoningLevel *string                `json:"selected_reasoning_level"`
	Lock                   Lock                   `json:"lock"`
	ForkedFrom             *ForkLink              `json:"forked_from"`
	Promotion              *PromotionLink         `json:"promotion"`
	DeletedAt              *string                `json:"deleted_at,omitempty"`
}

func (r Record) Validate() error {
	if err := domain.ValidatePrefixedID("conversation_id", r.ConversationID, "conv"); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("created_at", r.CreatedAt); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("updated_at", r.UpdatedAt); err != nil {
		return err
	}
	if r.DeletedAt != nil {
		if err := domain.ValidateTimestamp("deleted_at", *r.DeletedAt); err != nil {
			return err
		}
	}
	if err := r.WorkflowKind.Validate("workflow_kind"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("preset_id", r.PresetID, "preset"); err != nil {
		return err
	}
	if r.ProjectID != nil {
		if err := domain.ValidateProjectID("project_id", *r.ProjectID); err != nil {
			return err
		}
	}
	if err := r.SelectedBackendKind.Validate("selected_backend_kind"); err != nil {
		return err
	}
	if r.SelectedAgentProfile != nil {
		if err := domain.ValidatePrefixedID("selected_agent_profile", *r.SelectedAgentProfile, "profile"); err != nil {
			return err
		}
	}
	if err := domain.ValidateReasoningLevel("selected_reasoning_level", r.SelectedReasoningLevel); err != nil {
		return err
	}
	if err := r.Lock.Validate(); err != nil {
		return err
	}
	if r.Lock.State == LockStateLocked {
		if r.Lock.BackendKind == nil || r.SelectedBackendKind != *r.Lock.BackendKind {
			return domain.ValidationError{Field: "selected_backend_kind", Code: "invalid_value", Message: "selection differs from latched lock"}
		}
		if !sameOptionalString(r.ProjectID, r.Lock.ProjectID) {
			return domain.ValidationError{Field: "project_id", Code: "invalid_value", Message: "selection differs from latched lock"}
		}
		if !sameOptionalString(r.SelectedAgentProfile, r.Lock.AgentProfile) {
			return domain.ValidationError{Field: "selected_agent_profile", Code: "invalid_value", Message: "selection differs from latched lock"}
		}
	}
	if r.ForkedFrom != nil {
		if err := r.ForkedFrom.Validate(); err != nil {
			return err
		}
	}
	if r.Promotion != nil {
		if err := r.Promotion.Validate(); err != nil {
			return err
		}
		if r.WorkflowKind != runconfig.WorkflowExecute {
			return domain.ValidationError{Field: "promotion", Code: "invalid_value", Message: "promotion links require execute workflow"}
		}
	}
	return nil
}

func sameOptionalString(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
