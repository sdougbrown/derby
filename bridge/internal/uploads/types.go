package uploads

import (
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/domain"
)

const MaxContractBytes int64 = 25 << 20

type State string

const (
	StateReserved    State = "reserved"
	StateWriting     State = "writing"
	StateClaimable   State = "claimable"
	StateClaimed     State = "claimed"
	StateConsumed    State = "consumed"
	StateWriteFailed State = "write_failed"
	StateExpired     State = "expired"
	StateSwept       State = "swept"
)

func (s State) Validate(field string) error {
	switch s {
	case StateReserved, StateWriting, StateClaimable, StateClaimed, StateConsumed, StateWriteFailed, StateExpired, StateSwept:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(s)}
	}
}

type Action string

const (
	ActionBeginPut        Action = "begin_put"
	ActionPublishSuccess  Action = "publish_success"
	ActionFailShortWrite  Action = "fail_short_write"
	ActionFailLongWrite   Action = "fail_long_write"
	ActionMarkExpired     Action = "mark_expired"
	ActionSweepExpired    Action = "sweep_expired"
	ActionClaimForJob     Action = "claim_for_job"
	ActionReleaseForRetry Action = "release_for_retry"
	ActionConsumeClaim    Action = "consume_claim"
)

type Outcome struct {
	Kind       string
	ToState    State
	Idempotent bool
}

type TransitionError struct{ Code string }

func (e TransitionError) Error() string { return e.Code }

func ApplyTransition(from State, action Action, sameJob bool) (Outcome, error) {
	if err := from.Validate("from_state"); err != nil {
		return Outcome{}, err
	}
	switch action {
	case ActionBeginPut:
		if from == StateReserved {
			return Outcome{Kind: "transition", ToState: StateWriting}, nil
		}
		if from == StateClaimable || from == StateClaimed || from == StateConsumed || from == StateWriteFailed || from == StateExpired || from == StateSwept || from == StateWriting {
			return Outcome{}, TransitionError{Code: "duplicate_write"}
		}
	case ActionPublishSuccess:
		if from != StateWriting {
			return Outcome{}, TransitionError{Code: "invalid_transition"}
		}
		return Outcome{Kind: "transition", ToState: StateClaimable}, nil
	case ActionFailShortWrite, ActionFailLongWrite:
		if from != StateWriting {
			return Outcome{}, TransitionError{Code: "invalid_transition"}
		}
		return Outcome{Kind: "transition", ToState: StateWriteFailed}, nil
	case ActionMarkExpired:
		switch from {
		case StateReserved, StateClaimable:
			return Outcome{Kind: "transition", ToState: StateExpired}, nil
		case StateWriting:
			return Outcome{}, TransitionError{Code: "put_in_progress"}
		case StateClaimed:
			return Outcome{}, TransitionError{Code: "claim_in_use"}
		default:
			return Outcome{}, TransitionError{Code: "invalid_transition"}
		}
	case ActionSweepExpired:
		if from != StateExpired {
			return Outcome{}, TransitionError{Code: "invalid_transition"}
		}
		return Outcome{Kind: "transition", ToState: StateSwept}, nil
	case ActionClaimForJob:
		switch from {
		case StateClaimable:
			return Outcome{Kind: "transition", ToState: StateClaimed}, nil
		case StateClaimed:
			if sameJob {
				return Outcome{Kind: "no_change", ToState: StateClaimed, Idempotent: true}, nil
			}
			return Outcome{}, TransitionError{Code: "claim_already_attached"}
		case StateExpired:
			return Outcome{}, TransitionError{Code: "reservation_expired"}
		default:
			return Outcome{}, TransitionError{Code: "invalid_transition"}
		}
	case ActionReleaseForRetry:
		if from == StateClaimed {
			return Outcome{Kind: "transition", ToState: StateClaimable}, nil
		}
		if from == StateConsumed {
			return Outcome{}, TransitionError{Code: "claim_terminal_immutable"}
		}
		return Outcome{}, TransitionError{Code: "invalid_transition"}
	case ActionConsumeClaim:
		if from == StateClaimed {
			return Outcome{Kind: "transition", ToState: StateConsumed}, nil
		}
		if from == StateConsumed {
			return Outcome{Kind: "no_change", ToState: StateConsumed, Idempotent: true}, nil
		}
		return Outcome{}, TransitionError{Code: "invalid_transition"}
	default:
		return Outcome{}, domain.ValidationError{Field: "action", Code: "invalid_enum", Message: string(action)}
	}
	return Outcome{}, TransitionError{Code: "invalid_transition"}
}

type Record struct {
	UploadID     string     `json:"upload_id"`
	State        State      `json:"state"`
	CreatedAt    string     `json:"created_at"`
	ExpiresAt    string     `json:"expires_at"`
	MediaType    string     `json:"media_type"`
	Filename     string     `json:"filename"`
	ByteLength   int64      `json:"byte_length"`
	SHA256       *string    `json:"sha256"`
	ClaimedJobID *string    `json:"claimed_job_id"`
	ClaimedAt    *string    `json:"claimed_at"`
	ConsumedAt   *string    `json:"consumed_at"`
	Retention    *Retention `json:"retention,omitempty"`
}

// Retention records the first acceptance that retained a published upload.
// It does not restrict who can use the upload on the owner instance.
type Retention struct {
	SessionID    string `json:"session_id"`
	SubmissionID string `json:"submission_id"`
	RunID        string `json:"run_id,omitempty"`
	InputID      string `json:"input_id,omitempty"`
}

func (r Record) Validate() error {
	if err := domain.ValidatePrefixedID("upload_id", r.UploadID, "upl"); err != nil {
		return err
	}
	if err := r.State.Validate("state"); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("created_at", r.CreatedAt); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("expires_at", r.ExpiresAt); err != nil {
		return err
	}
	if err := domain.ValidateMediaType("media_type", r.MediaType); err != nil {
		return err
	}
	if err := domain.ValidateFilename("filename", r.Filename); err != nil {
		return err
	}
	if err := domain.ValidateNonNegativeInt64("byte_length", r.ByteLength); err != nil {
		return err
	}
	if r.ByteLength > MaxContractBytes {
		return domain.ValidationError{Field: "byte_length", Code: "invalid_value", Message: "must not exceed 26214400 bytes"}
	}
	if err := domain.ValidateOptionalHex64("sha256", r.SHA256); err != nil {
		return err
	}
	if r.ClaimedJobID != nil {
		if err := domain.ValidatePrefixedID("claimed_job_id", *r.ClaimedJobID, "job"); err != nil {
			return err
		}
	}
	if err := domain.ValidateOptionalTimestamp("claimed_at", r.ClaimedAt); err != nil {
		return err
	}
	if err := domain.ValidateOptionalTimestamp("consumed_at", r.ConsumedAt); err != nil {
		return err
	}
	if receipt := r.Retention; receipt != nil && (r.State != StateClaimable || receipt.SessionID == "" ||
		strings.TrimSpace(receipt.SubmissionID) == "" || len(receipt.SubmissionID) > 128 || (receipt.RunID == "") == (receipt.InputID == "")) {
		return domain.ValidationError{Field: "retention", Code: "invalid_value", Message: "retention requires a published upload and a native acceptance"}
	}
	claimMetadataComplete := r.ClaimedJobID != nil && r.ClaimedAt != nil
	if (r.ClaimedJobID == nil) != (r.ClaimedAt == nil) {
		return domain.ValidationError{Field: "claim", Code: "invalid_value", Message: "claimed_job_id and claimed_at must be set together"}
	}
	switch r.State {
	case StateReserved, StateWriting, StateWriteFailed:
		if r.SHA256 != nil {
			return domain.ValidationError{Field: "sha256", Code: "invalid_value", Message: "hash is unavailable before publish"}
		}
		if claimMetadataComplete || r.ConsumedAt != nil {
			return domain.ValidationError{Field: "claim", Code: "invalid_value", Message: "pre-claim uploads cannot contain claim metadata"}
		}
	case StateClaimable:
		if r.SHA256 == nil {
			return domain.ValidationError{Field: "sha256", Code: "invalid_value", Message: "published uploads require a hash"}
		}
		if claimMetadataComplete || r.ConsumedAt != nil {
			return domain.ValidationError{Field: "claim", Code: "invalid_value", Message: "claimable uploads cannot contain claim metadata"}
		}
	case StateClaimed:
		if r.SHA256 == nil || !claimMetadataComplete || r.ConsumedAt != nil {
			return domain.ValidationError{Field: "claimed", Code: "invalid_value", Message: "claimed uploads require a hash and live claim metadata"}
		}
	case StateConsumed:
		if r.SHA256 == nil || !claimMetadataComplete || r.ConsumedAt == nil {
			return domain.ValidationError{Field: "consumed", Code: "invalid_value", Message: "consumed uploads require a hash and complete claim metadata"}
		}
	case StateExpired, StateSwept:
		if claimMetadataComplete || r.ConsumedAt != nil {
			return domain.ValidationError{Field: "claim", Code: "invalid_value", Message: "expired uploads cannot contain claim metadata"}
		}
	}
	return nil
}
