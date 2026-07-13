package approvals

import (
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/testutil"
)

type fixture struct {
	SchemaVersion  string          `json:"schema_version"`
	Machine        string          `json:"machine"`
	States         []State         `json:"states"`
	TerminalStates []State         `json:"terminal_states"`
	TransitionRows []transitionRow `json:"transition_rows"`
}

type transitionRow struct {
	Name      string   `json:"name"`
	FromState State    `json:"from_state"`
	Action    Action   `json:"action"`
	Expected  expected `json:"expected"`
}

type expected struct {
	Kind       string              `json:"kind"`
	ToState    State               `json:"to_state"`
	Idempotent bool                `json:"idempotent"`
	Code       string              `json:"code"`
	Reason     *InvalidationReason `json:"reason"`
}

func TestApprovalFixtureTransitions(t *testing.T) {
	fixture := testutil.LoadJSON[fixture](t, "contracts/fixtures/state-machines/v1/approval.json")
	if fixture.SchemaVersion != "derby.state-machine-fixture.v1" || fixture.Machine != "approval" {
		t.Fatalf("unexpected fixture metadata: %+v", fixture)
	}
	for _, row := range fixture.TransitionRows {
		t.Run(row.Name, func(t *testing.T) {
			outcome, err := ApplyTransition(row.FromState, row.Action)
			assertApproval(t, outcome, err, row.Expected)
		})
	}
}

func assertApproval(t *testing.T, outcome Outcome, err error, expected expected) {
	t.Helper()
	if expected.Kind == "error" {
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
		return
	}
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if outcome.Kind != expected.Kind {
		t.Fatalf("kind = %s, want %s", outcome.Kind, expected.Kind)
	}
	if outcome.ToState != expected.ToState {
		t.Fatalf("to_state = %s, want %s", outcome.ToState, expected.ToState)
	}
	if outcome.Idempotent != expected.Idempotent {
		t.Fatalf("idempotent = %v, want %v", outcome.Idempotent, expected.Idempotent)
	}
	if expected.Reason != nil {
		if outcome.InvalidationReason == nil || *outcome.InvalidationReason != *expected.Reason {
			t.Fatalf("reason = %v, want %v", outcome.InvalidationReason, expected.Reason)
		}
	}
}
