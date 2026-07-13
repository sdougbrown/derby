package conversations

import (
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	"github.com/sdougbrown/derby/bridge/internal/testutil"
)

type fixture struct {
	SchemaVersion string         `json:"schema_version"`
	Machine       string         `json:"machine"`
	LockStates    []LockState    `json:"lock_states"`
	ChangeRows    []changeRow    `json:"change_rows"`
	ForkRows      []forkRow      `json:"fork_rows"`
	PromotionRows []promotionRow `json:"promotion_rows"`
}

type changeRow struct {
	Name          string                 `json:"name"`
	FromLockState LockState              `json:"from_lock_state"`
	Action        string                 `json:"action"`
	ChangeKind    ChangeKind             `json:"change_kind"`
	Capability    string                 `json:"capability"`
	WorkflowKind  runconfig.WorkflowKind `json:"workflow_kind"`
	BackendKind   runconfig.BackendKind  `json:"backend_kind"`
	Expected      expected               `json:"expected"`
}

type forkRow struct {
	Name            string    `json:"name"`
	SourceLockState LockState `json:"source_lock_state"`
	Expected        expected  `json:"expected"`
}

type promotionRow struct {
	Name               string                 `json:"name"`
	SourceLockState    LockState              `json:"source_lock_state"`
	SourceWorkflowKind runconfig.WorkflowKind `json:"source_workflow_kind"`
	SourceBackendKind  runconfig.BackendKind  `json:"source_backend_kind"`
	TargetWorkflowKind runconfig.WorkflowKind `json:"target_workflow_kind"`
	Expected           expected               `json:"expected"`
}

type expected struct {
	Kind           string    `json:"kind"`
	ToLockState    LockState `json:"to_lock_state"`
	ChildLockState LockState `json:"child_lock_state"`
	Idempotent     bool      `json:"idempotent"`
	Code           string    `json:"code"`
}

func TestConversationFixtureTransitions(t *testing.T) {
	fixture := testutil.LoadJSON[fixture](t, "contracts/fixtures/state-machines/v1/conversation.json")
	if fixture.SchemaVersion != "derby.state-machine-fixture.v1" || fixture.Machine != "conversation" {
		t.Fatalf("unexpected fixture metadata: %+v", fixture)
	}
	for _, row := range fixture.ChangeRows {
		t.Run(row.Name, func(t *testing.T) {
			outcome, err := ApplyChange(row.FromLockState, row.ChangeKind, row.Capability == "safe_switch_allowed")
			assertConversation(t, outcome, err, row.Expected)
		})
	}
	for _, row := range fixture.ForkRows {
		t.Run(row.Name, func(t *testing.T) {
			outcome, err := ValidateFork(row.SourceLockState)
			assertConversation(t, outcome, err, row.Expected)
		})
	}
	for _, row := range fixture.PromotionRows {
		t.Run(row.Name, func(t *testing.T) {
			outcome, err := ValidatePromotion(row.SourceLockState, row.SourceWorkflowKind, row.TargetWorkflowKind, row.SourceBackendKind)
			assertConversation(t, outcome, err, row.Expected)
		})
	}
}

func assertConversation(t *testing.T, outcome TransitionOutcome, err error, expected expected) {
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
	if expected.ToLockState != "" && outcome.ToLockState != expected.ToLockState {
		t.Fatalf("to_lock_state = %s, want %s", outcome.ToLockState, expected.ToLockState)
	}
	if expected.ChildLockState != "" && outcome.ChildLockState != expected.ChildLockState {
		t.Fatalf("child_lock_state = %s, want %s", outcome.ChildLockState, expected.ChildLockState)
	}
}
