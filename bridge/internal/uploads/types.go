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
	StateWriteFailed State = "write_failed"
	StateExpired     State = "expired"
	StateSwept       State = "swept"
)

func (s State) Validate(field string) error {
	switch s {
	case StateReserved, StateWriting, StateClaimable, StateWriteFailed, StateExpired, StateSwept:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(s)}
	}
}

type Action string

const (
	ActionBeginPut       Action = "begin_put"
	ActionPublishSuccess Action = "publish_success"
	ActionFailShortWrite Action = "fail_short_write"
	ActionFailLongWrite  Action = "fail_long_write"
	ActionMarkExpired    Action = "mark_expired"
	ActionSweepExpired   Action = "sweep_expired"
)

type TransitionError struct{ Code string }

func (e TransitionError) Error() string { return e.Code }

func ApplyTransition(from State, action Action) (State, error) {
	if err := from.Validate("from_state"); err != nil {
		return "", err
	}
	switch action {
	case ActionBeginPut:
		if from == StateReserved {
			return StateWriting, nil
		}
		return "", TransitionError{Code: "duplicate_write"}
	case ActionPublishSuccess:
		if from != StateWriting {
			return "", TransitionError{Code: "invalid_transition"}
		}
		return StateClaimable, nil
	case ActionFailShortWrite, ActionFailLongWrite:
		if from != StateWriting {
			return "", TransitionError{Code: "invalid_transition"}
		}
		return StateWriteFailed, nil
	case ActionMarkExpired:
		switch from {
		case StateReserved, StateClaimable:
			return StateExpired, nil
		case StateWriting:
			return "", TransitionError{Code: "put_in_progress"}
		default:
			return "", TransitionError{Code: "invalid_transition"}
		}
	case ActionSweepExpired:
		if from != StateExpired {
			return "", TransitionError{Code: "invalid_transition"}
		}
		return StateSwept, nil
	default:
		return "", domain.ValidationError{Field: "action", Code: "invalid_enum", Message: string(action)}
	}
}

type Record struct {
	UploadID   string  `json:"upload_id"`
	State      State   `json:"state"`
	CreatedAt  string  `json:"created_at"`
	ExpiresAt  string  `json:"expires_at"`
	MediaType  string  `json:"media_type"`
	Filename   string  `json:"filename"`
	ByteLength int64   `json:"byte_length"`
	SHA256     *string `json:"sha256"`
	// Older v2 writers emitted these keys as null. A claim is never valid.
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
	if r.ClaimedJobID != nil || r.ClaimedAt != nil || r.ConsumedAt != nil {
		return domain.ValidationError{Field: "claim", Code: "invalid_value", Message: "job claims are not valid in an upload catalog"}
	}
	if receipt := r.Retention; receipt != nil && (r.State != StateClaimable || receipt.SessionID == "" ||
		strings.TrimSpace(receipt.SubmissionID) == "" || len(receipt.SubmissionID) > 128 || (receipt.RunID == "") == (receipt.InputID == "")) {
		return domain.ValidationError{Field: "retention", Code: "invalid_value", Message: "retention requires a published upload and a native acceptance"}
	}
	switch r.State {
	case StateReserved, StateWriting, StateWriteFailed:
		if r.SHA256 != nil {
			return domain.ValidationError{Field: "sha256", Code: "invalid_value", Message: "hash is unavailable before publish"}
		}
	case StateClaimable:
		if r.SHA256 == nil {
			return domain.ValidationError{Field: "sha256", Code: "invalid_value", Message: "published uploads require a hash"}
		}

	}
	return nil
}
