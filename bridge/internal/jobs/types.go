package jobs

import (
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

type State string

const (
	StateQueued     State = "queued"
	StateWorking    State = "working"
	StateCancelling State = "cancelling"
	StateCompleted  State = "completed"
	StateFailed     State = "failed"
	StateCancelled  State = "cancelled"
	StateRecovered  State = "recovered"
)

func (s State) Validate(field string) error {
	switch s {
	case StateQueued, StateWorking, StateCancelling, StateCompleted, StateFailed, StateCancelled, StateRecovered:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(s)}
	}
}

func (s State) Terminal() bool {
	switch s {
	case StateCompleted, StateFailed, StateCancelled, StateRecovered:
		return true
	default:
		return false
	}
}

type Action string

const (
	ActionStart              Action = "start"
	ActionComplete           Action = "complete"
	ActionFail               Action = "fail"
	ActionRequestCancel      Action = "request_cancel"
	ActionFinalizeCancel     Action = "finalize_cancel"
	ActionRecoverInterrupted Action = "recover_interrupted"
)

type OutcomeKind string

const (
	OutcomeTransition OutcomeKind = "transition"
	OutcomeNoChange   OutcomeKind = "no_change"
)

type TransitionOutcome struct {
	Kind       OutcomeKind
	ToState    State
	Idempotent bool
}

type TransitionError struct {
	Code string
}

func (e TransitionError) Error() string { return e.Code }

func ApplyTransition(from State, action Action) (TransitionOutcome, error) {
	if err := from.Validate("from_state"); err != nil {
		return TransitionOutcome{}, err
	}
	switch action {
	case ActionStart:
		if from.Terminal() {
			return TransitionOutcome{}, TransitionError{Code: "terminal_immutable"}
		}
		if from != StateQueued {
			return TransitionOutcome{}, TransitionError{Code: "invalid_transition"}
		}
		return TransitionOutcome{Kind: OutcomeTransition, ToState: StateWorking}, nil
	case ActionComplete:
		if from.Terminal() {
			return TransitionOutcome{}, TransitionError{Code: "terminal_immutable"}
		}
		if from != StateWorking {
			return TransitionOutcome{}, TransitionError{Code: "invalid_transition"}
		}
		return TransitionOutcome{Kind: OutcomeTransition, ToState: StateCompleted}, nil
	case ActionFail:
		if from.Terminal() {
			return TransitionOutcome{}, TransitionError{Code: "terminal_immutable"}
		}
		if from != StateWorking {
			return TransitionOutcome{}, TransitionError{Code: "invalid_transition"}
		}
		return TransitionOutcome{Kind: OutcomeTransition, ToState: StateFailed}, nil
	case ActionRequestCancel:
		switch from {
		case StateQueued, StateWorking:
			return TransitionOutcome{Kind: OutcomeTransition, ToState: StateCancelling}, nil
		case StateCancelling:
			return TransitionOutcome{Kind: OutcomeNoChange, ToState: StateCancelling, Idempotent: true}, nil
		case StateCompleted, StateFailed, StateCancelled, StateRecovered:
			return TransitionOutcome{Kind: OutcomeNoChange, ToState: from, Idempotent: true}, nil
		default:
			return TransitionOutcome{}, TransitionError{Code: "invalid_transition"}
		}
	case ActionFinalizeCancel:
		if from.Terminal() {
			return TransitionOutcome{}, TransitionError{Code: "terminal_immutable"}
		}
		if from != StateCancelling {
			return TransitionOutcome{}, TransitionError{Code: "invalid_transition"}
		}
		return TransitionOutcome{Kind: OutcomeTransition, ToState: StateCancelled}, nil
	case ActionRecoverInterrupted:
		if from.Terminal() {
			return TransitionOutcome{}, TransitionError{Code: "terminal_immutable"}
		}
		if from != StateWorking && from != StateCancelling {
			return TransitionOutcome{}, TransitionError{Code: "invalid_transition"}
		}
		return TransitionOutcome{Kind: OutcomeTransition, ToState: StateRecovered}, nil
	default:
		return TransitionOutcome{}, domain.ValidationError{Field: "action", Code: "invalid_enum", Message: string(action)}
	}
}

func ValidateRetryLink(sourceState, newJobState State, sourceJobID, newJobID string) error {
	if err := sourceState.Validate("source_state"); err != nil {
		return err
	}
	if err := newJobState.Validate("new_job_state"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("source_job_id", sourceJobID, "job"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("new_job_id", newJobID, "job"); err != nil {
		return err
	}
	if !sourceState.Terminal() {
		return TransitionError{Code: "retry_source_not_terminal"}
	}
	if newJobState != StateQueued {
		return TransitionError{Code: "retry_target_must_start_queued"}
	}
	if sourceJobID == newJobID {
		return TransitionError{Code: "retry_cycle"}
	}
	return nil
}

type Record struct {
	JobID             string                      `json:"job_id"`
	ConversationID    string                      `json:"conversation_id"`
	State             State                       `json:"state"`
	CreatedAt         string                      `json:"created_at"`
	UpdatedAt         string                      `json:"updated_at"`
	RetryOf           *string                     `json:"retry_of"`
	ResolvedRunConfig runconfig.ResolvedRunConfig `json:"resolved_run_config"`
}

func (r Record) Validate() error {
	if err := domain.ValidatePrefixedID("job_id", r.JobID, "job"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("conversation_id", r.ConversationID, "conv"); err != nil {
		return err
	}
	if err := r.State.Validate("state"); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("created_at", r.CreatedAt); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("updated_at", r.UpdatedAt); err != nil {
		return err
	}
	if r.RetryOf != nil {
		if err := domain.ValidatePrefixedID("retry_of", *r.RetryOf, "job"); err != nil {
			return err
		}
		if *r.RetryOf == r.JobID {
			return TransitionError{Code: "retry_cycle"}
		}
	}
	return r.ResolvedRunConfig.Validate()
}
