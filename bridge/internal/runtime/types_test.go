package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

func testResolvedConfig(kind runconfig.BackendKind) runconfig.ResolvedRunConfig {
	cfg := runconfig.ResolvedRunConfig{
		PresetID: "preset_abcdef1234567890", BackendKind: kind, WorkflowKind: runconfig.WorkflowChat,
		TimeoutSeconds: 30, PermissionMode: "read_only",
		CapabilitySnapshot: runconfig.CapabilitySnapshot{Revision: 1, CheckedAt: "2026-01-01T00:00:00Z", SupportedWorkflows: []runconfig.WorkflowKind{runconfig.WorkflowChat}},
		ConfigRevision:     1, FallbackPolicy: runconfig.FallbackPolicyForbidden,
	}
	if kind == runconfig.BackendOpenCodeHTTP {
		instance, project, hash := "bki_abcdef1234567890", "project-one", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		cfg.BackendInstanceID, cfg.ProjectID, cfg.ProjectRootHash = &instance, &project, &hash
	}
	return cfg
}

func testRequest(kind runconfig.BackendKind) LaunchRequest {
	r := LaunchRequest{
		JobID: "job_abcdef1234567890", ConversationID: "conv_abcdef1234567890",
		ResolvedConfig: testResolvedConfig(kind), Prompt: "hello", EventPath: "/tmp/events/job.ndjson", ControlSocket: "/tmp/events/job.sock",
	}
	if kind == runconfig.BackendPi {
		r.WorkingDirectory = "/tmp/pi-work"
	} else {
		r.ServerURL = "http://127.0.0.1:47831"
		r.BackendGeneration = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	}
	return r
}

func TestLaunchRequestBackendBinding(t *testing.T) {
	for _, kind := range []runconfig.BackendKind{runconfig.BackendPi, runconfig.BackendOpenCodeHTTP} {
		if err := testRequest(kind).Validate(); err != nil {
			t.Fatalf("%s request: %v", kind, err)
		}
	}
	pi := testRequest(runconfig.BackendPi)
	pi.ServerURL = "http://127.0.0.1:47831"
	if err := pi.Validate(); err == nil {
		t.Fatal("expected Pi server URL refusal")
	}
	http := testRequest(runconfig.BackendOpenCodeHTTP)
	http.WorkingDirectory = "/tmp/wrong-project"
	if err := http.Validate(); err == nil {
		t.Fatal("expected opencode-http directory refusal")
	}
	http = testRequest(runconfig.BackendOpenCodeHTTP)
	http.ServerURL = "http://192.0.2.1:47831"
	if err := http.Validate(); err == nil {
		t.Fatal("expected non-loopback URL refusal")
	}
}

func TestProcessOwnershipValidation(t *testing.T) {
	fake := NewFakeRuntime()
	run, err := fake.Launch(context.Background(), testRequest(runconfig.BackendPi), func(ProcessOwnership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Ownership().Validate(); err != nil {
		t.Fatalf("valid ownership: %v", err)
	}
	bad := run.Ownership()
	bad.RunNonce = "nonce_not-hex"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected malformed nonce refusal")
	}
	bad = run.Ownership()
	bad.ExecutableSHA256 = "abc"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected malformed executable digest refusal")
	}
}

func TestFakeRuntimePersistsBeforeReturning(t *testing.T) {
	fake := NewFakeRuntime()
	persisted := false
	run, err := fake.Launch(context.Background(), testRequest(runconfig.BackendPi), func(ownership ProcessOwnership) error {
		persisted = true
		return ownership.Validate()
	})
	if err != nil {
		t.Fatal(err)
	}
	if !persisted || run == nil {
		t.Fatal("launch returned before durable ownership callback")
	}
	if err := run.(*FakeRun).Emit(Event{Kind: EventAnswerDelta, Text: "answer"}); err != nil {
		t.Fatal(err)
	}
	run.(*FakeRun).Finish(Result{Reason: FinishEndTurn})
	if result := run.Wait(context.Background()); result.Reason != FinishEndTurn {
		t.Fatalf("result = %#v", result)
	}
}

func TestFakeRuntimePersistenceFailureFailsLaunch(t *testing.T) {
	fake := NewFakeRuntime()
	want := errors.New("disk full")
	_, err := fake.Launch(context.Background(), testRequest(runconfig.BackendPi), func(ProcessOwnership) error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("error = %v", err)
	}
	if _, ok := fake.Run("job_abcdef1234567890"); ok {
		t.Fatal("failed launch became externally visible")
	}
}

func TestFakeRuntimeCancelIsIdempotentAndReaped(t *testing.T) {
	fake := NewFakeRuntime()
	run, err := fake.Launch(context.Background(), testRequest(runconfig.BackendPi), func(ProcessOwnership) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := run.Cancel(ctx, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := run.Cancel(ctx, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if result := run.Wait(ctx); result.Reason != FinishCancelled {
		t.Fatalf("result = %#v", result)
	}
}
