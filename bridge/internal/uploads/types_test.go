package uploads

import (
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/testutil"
)

type fixture struct {
	SchemaVersion   string          `json:"schema_version"`
	Machine         string          `json:"machine"`
	States          []State         `json:"states"`
	TerminalStates  []State         `json:"terminal_states"`
	ReservationRows []transitionRow `json:"reservation_rows"`
	ClaimRows       []claimRow      `json:"claim_rows"`
}

type transitionRow struct {
	Name      string   `json:"name"`
	FromState State    `json:"from_state"`
	Action    Action   `json:"action"`
	Expected  expected `json:"expected"`
}

type claimRow struct {
	Name      string   `json:"name"`
	FromState State    `json:"from_state"`
	Action    Action   `json:"action"`
	SameJob   bool     `json:"same_job"`
	Expected  expected `json:"expected"`
}

type expected struct {
	Kind       string `json:"kind"`
	ToState    State  `json:"to_state"`
	Idempotent bool   `json:"idempotent"`
	Code       string `json:"code"`
}

func TestUploadFixtureTransitions(t *testing.T) {
	fixture := testutil.LoadJSON[fixture](t, "contracts/fixtures/state-machines/v1/upload.json")
	if fixture.SchemaVersion != "derby.state-machine-fixture.v1" || fixture.Machine != "upload" {
		t.Fatalf("unexpected fixture metadata: %+v", fixture)
	}
	for _, row := range fixture.ReservationRows {
		t.Run(row.Name, func(t *testing.T) {
			outcome, err := ApplyTransition(row.FromState, row.Action, false)
			assertUpload(t, outcome, err, row.Expected)
		})
	}
	for _, row := range fixture.ClaimRows {
		t.Run(row.Name, func(t *testing.T) {
			outcome, err := ApplyTransition(row.FromState, row.Action, row.SameJob)
			assertUpload(t, outcome, err, row.Expected)
		})
	}
}

func TestUploadRecordRejectsContentAboveFrozenWireLimit(t *testing.T) {
	record := Record{
		UploadID:   "upl_abcdef1234567890",
		State:      StateReserved,
		CreatedAt:  "2026-07-12T12:00:00Z",
		ExpiresAt:  "2026-07-13T12:00:00Z",
		MediaType:  "application/octet-stream",
		Filename:   "large.bin",
		ByteLength: MaxContractBytes + 1,
	}
	if err := record.Validate(); err == nil {
		t.Fatal("expected oversized upload record refusal")
	}
}

func assertUpload(t *testing.T, outcome Outcome, err error, expected expected) {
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
}
