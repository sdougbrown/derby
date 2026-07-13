package avenor_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
	"github.com/sdougbrown/derby/bridge/internal/lifecycle"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

// TestRealOpenCodeRuntimeSmoke is opt-in because it uses installed runtimes and
// provider credentials. It writes only to test roots and never treats a skip as
// runtime evidence.
func TestRealOpenCodeRuntimeSmoke(t *testing.T) {
	if os.Getenv("DERBY_REAL_RUNTIME_SMOKE") != "1" {
		t.Skip("set DERBY_REAL_RUNTIME_SMOKE=1 for an installed-runtime smoke")
	}
	avenorBinary, err := exec.LookPath("avenor")
	if err != nil {
		t.Fatal(err)
	}
	opencodeBinary, err := exec.LookPath("opencode")
	if err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	project := t.TempDir()
	controlRoot, err := os.MkdirTemp("/tmp", "derby-real-control-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(controlRoot) })
	manager, err := lifecycle.NewInstanceManager(lifecycle.InstanceManagerOptions{StateRoot: state, OpenCodeBinary: opencodeBinary, VerifyTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	defer func() { _ = manager.ShutdownAll(context.Background()) }()
	instanceID, projectID, rootHash := "bki_abcdef1234567890", "runtime-smoke", strings.Repeat("a", 64)
	lease, err := manager.Ensure(ctx, instanceID, lifecycle.ProjectBinding{ProjectID: projectID, RootPath: project, RootHash: rootHash})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	adapter, err := avenor.NewAdapter(avenor.AdapterOptions{AvenorBinary: avenorBinary, SocketWait: 10 * time.Second, PollInterval: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = adapter.Shutdown(context.Background()) }()
	config := runconfig.ResolvedRunConfig{PresetID: "preset_abcdef1234567890", BackendKind: runconfig.BackendOpenCodeHTTP, BackendInstanceID: &instanceID, WorkflowKind: runconfig.WorkflowChat, TimeoutSeconds: 45, PermissionMode: "read_only", ProjectID: &projectID, ProjectRootHash: &rootHash, CapabilitySnapshot: runconfig.CapabilitySnapshot{Revision: 1, CheckedAt: "2026-07-12T00:00:00Z", SessionResume: true, SupportedWorkflows: []runconfig.WorkflowKind{runconfig.WorkflowChat}}, ConfigRevision: 1, FallbackPolicy: runconfig.FallbackPolicyForbidden}
	request := derbyruntime.LaunchRequest{JobID: "job_abcdef1234567890", ConversationID: "conv_abcdef1234567890", ResolvedConfig: config, Prompt: "Reply with exactly DERBY_RUNTIME_OK.", ServerURL: lease.Record.ServerURL, BackendGeneration: strings.Repeat("b", 64), EventPath: filepath.Join(controlRoot, "events.pipe"), ControlSocket: filepath.Join(controlRoot, "control.sock")}
	run, err := adapter.Launch(ctx, request, func(ownership derbyruntime.ProcessOwnership) error {
		return store.WriteJSONAtomic(filepath.Join(state, "events", "smoke-ownership.json"), ownership)
	})
	if err != nil {
		t.Fatalf("launch: %v (cause: %v)", err, errors.Unwrap(err))
	}
	var answer strings.Builder
	for event := range run.Events() {
		if event.Kind == derbyruntime.EventAnswerDelta {
			answer.WriteString(event.Text)
		}
	}
	result := run.Wait(ctx)
	if result.Reason != derbyruntime.FinishEndTurn || !result.ProcessExited {
		t.Fatalf("result=%#v error=%v answer=%q", result, result.Err, answer.String())
	}
	if !strings.Contains(answer.String(), "DERBY_RUNTIME_OK") {
		t.Fatalf("answer=%q", answer.String())
	}
	lease.Release()
	if err := adapter.Shutdown(ctx); err != nil {
		t.Fatalf("adapter shutdown: %v", err)
	}
	if err := manager.ShutdownAll(ctx); err != nil {
		t.Fatalf("managed server shutdown: %v", err)
	}
}
