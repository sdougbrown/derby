package jobs

import (
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/testutil"
)

type stateMachineFixture struct {
	SchemaVersion  string             `json:"schema_version"`
	Machine        string             `json:"machine"`
	States         []State            `json:"states"`
	TerminalStates []State            `json:"terminal_states"`
	TransitionRows []jobTransitionRow `json:"transition_rows"`
	RetryLinkRows  []jobRetryLinkRow  `json:"retry_link_rows"`
}

type jobTransitionRow struct {
	Name      string                  `json:"name"`
	FromState State                   `json:"from_state"`
	Action    Action                  `json:"action"`
	Expected  stateMachineExpectation `json:"expected"`
}

type jobRetryLinkRow struct {
	Name        string                  `json:"name"`
	SourceState State                   `json:"source_state"`
	NewJobState State                   `json:"new_job_state"`
	SourceJobID string                  `json:"source_job_id"`
	NewJobID    string                  `json:"new_job_id"`
	Expected    stateMachineExpectation `json:"expected"`
}

type stateMachineExpectation struct {
	Kind       string `json:"kind"`
	ToState    State  `json:"to_state"`
	Idempotent bool   `json:"idempotent"`
	Code       string `json:"code"`
}

func TestJobFixtureTransitions(t *testing.T) {
	fixture := testutil.LoadJSON[stateMachineFixture](t, "contracts/fixtures/state-machines/v1/job.json")
	if fixture.SchemaVersion != "derby.state-machine-fixture.v1" {
		t.Fatalf("unexpected schema version: %s", fixture.SchemaVersion)
	}
	if fixture.Machine != "job" {
		t.Fatalf("unexpected machine: %s", fixture.Machine)
	}
	for _, row := range fixture.TransitionRows {
		t.Run(row.Name, func(t *testing.T) {
			outcome, err := ApplyTransition(row.FromState, row.Action)
			assertOutcome(t, outcome, err, row.Expected)
		})
	}
	for _, row := range fixture.RetryLinkRows {
		t.Run(row.Name, func(t *testing.T) {
			err := ValidateRetryLink(row.SourceState, row.NewJobState, row.SourceJobID, row.NewJobID)
			assertErrorCode(t, err, row.Expected)
		})
	}
}

func assertOutcome(t *testing.T, outcome TransitionOutcome, err error, expected stateMachineExpectation) {
	t.Helper()
	if expected.Kind == "error" {
		assertErrorCode(t, err, expected)
		return
	}
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(outcome.Kind) != expected.Kind {
		t.Fatalf("kind = %s, want %s", outcome.Kind, expected.Kind)
	}
	if outcome.ToState != expected.ToState {
		t.Fatalf("to_state = %s, want %s", outcome.ToState, expected.ToState)
	}
	if outcome.Idempotent != expected.Idempotent {
		t.Fatalf("idempotent = %v, want %v", outcome.Idempotent, expected.Idempotent)
	}
}

func assertErrorCode(t *testing.T, err error, expected stateMachineExpectation) {
	t.Helper()
	if expected.Kind != "error" {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	if err == nil {
		t.Fatal("expected error")
	}
	transitionErr, ok := err.(TransitionError)
	if !ok {
		t.Fatalf("unexpected error type: %T", err)
	}
	if transitionErr.Code != expected.Code {
		t.Fatalf("code = %s, want %s", transitionErr.Code, expected.Code)
	}
}
