package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

type fakeChatClient struct {
	mu      sync.Mutex
	request []DirectChatRequest
	text    string
	err     error
	block   chan struct{}
}

func (c *fakeChatClient) images() [][]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][]string, 0, len(c.request))
	for _, request := range c.request {
		out = append(out, request.Images)
	}
	return out
}

func (c *fakeChatClient) Complete(ctx context.Context, request DirectChatRequest) (string, error) {
	c.mu.Lock()
	c.request = append(c.request, request)
	block := c.block
	c.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return c.text, c.err
}

func (c *fakeChatClient) Requests() []DirectChatRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]DirectChatRequest(nil), c.request...)
}

func directTestConfig(workflow runconfig.WorkflowKind) runconfig.ResolvedRunConfig {
	model := "runtime-default"
	return runconfig.ResolvedRunConfig{
		PresetID:       "preset_20260712aa01bbcc",
		BackendKind:    runconfig.BackendDirect,
		Model:          &model,
		WorkflowKind:   workflow,
		TimeoutSeconds: 30,
		PermissionMode: "read_only",
		ConfigRevision: 1,
		FallbackPolicy: runconfig.FallbackPolicyForbidden,
		CapabilitySnapshot: runconfig.CapabilitySnapshot{
			Revision:           1,
			CheckedAt:          "2026-07-12T22:00:40Z",
			SupportedWorkflows: []runconfig.WorkflowKind{runconfig.WorkflowChat, runconfig.WorkflowExplore},
		},
	}
}

func directLaunchRequest(jobID string) LaunchRequest {
	return LaunchRequest{
		JobID:          jobID,
		ConversationID: "conv_20260712aa01bbcc",
		ResolvedConfig: directTestConfig(runconfig.WorkflowChat),
		Prompt:         "hello",
		EventPath:      "/tmp/events.pipe",
		ControlSocket:  "/tmp/control.sock",
	}
}

func collectDirectEvents(t *testing.T, run Run) []Event {
	t.Helper()
	var collected []Event
	for event := range run.Events() {
		collected = append(collected, event)
	}
	return collected
}

func TestDirectValidateConfigAcceptsChatAndExploreAndRejectsUnsupportedOptions(t *testing.T) {
	backend := NewDirectRuntime(&fakeChatClient{})
	if err := backend.ValidateConfig(directTestConfig(runconfig.WorkflowChat)); err != nil {
		t.Fatalf("chat config rejected: %v", err)
	}
	if err := backend.ValidateConfig(directTestConfig(runconfig.WorkflowExplore)); err != nil {
		t.Fatalf("explore config rejected: %v", err)
	}
	execute := directTestConfig(runconfig.WorkflowExecute)
	if err := backend.ValidateConfig(execute); err == nil {
		t.Fatal("expected execute workflow refusal")
	}
	approval := directTestConfig(runconfig.WorkflowChat)
	approval.PermissionMode = "approval_required"
	if err := backend.ValidateConfig(approval); err == nil {
		t.Fatal("expected approval-required refusal")
	}
	profile := directTestConfig(runconfig.WorkflowChat)
	profileValue := "profile_x"
	profile.AgentProfile = &profileValue
	if err := backend.ValidateConfig(profile); err == nil {
		t.Fatal("expected agent-profile refusal")
	}
}

func TestDirectLaunchInlinesImageAttachments(t *testing.T) {
	client := &fakeChatClient{text: "seen it"}
	backend := NewDirectRuntime(client)
	png := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(png, append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, []byte("pixels")...), 0o600); err != nil {
		t.Fatal(err)
	}
	request := directLaunchRequest("job_20260712aa01bb01")
	request.AttachmentPaths = []string{png}
	run, err := backend.Launch(context.Background(), request, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result := run.Wait(context.Background()); result.Reason != FinishEndTurn {
		t.Fatalf("result=%+v", result)
	}
	images := client.images()
	if len(images) != 1 || len(images[0]) != 1 || !strings.HasPrefix(images[0][0], "data:image/png;base64,") {
		t.Fatalf("images=%v", images)
	}
}

func TestDirectLaunchRefusesNonImageAttachmentsAndResume(t *testing.T) {
	backend := NewDirectRuntime(&fakeChatClient{})
	text := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(text, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	request := directLaunchRequest("job_20260712aa01bb01")
	request.AttachmentPaths = []string{text}
	if _, err := backend.Launch(context.Background(), request, nil); err == nil {
		t.Fatal("expected non-image attachment refusal")
	}
	resume := directLaunchRequest("job_20260712aa01bb02")
	resume.ResumeSessionID = "ses_1"
	if _, err := backend.Launch(context.Background(), resume, nil); err == nil {
		t.Fatal("expected resume refusal")
	}
}

func TestDirectLaunchStreamsAnswerAndFinishesEndTurnWithoutOwnership(t *testing.T) {
	client := &fakeChatClient{text: "hello there"}
	backend := NewDirectRuntime(client)
	request := directLaunchRequest("job_20260712aa01bb03")
	persisted := false
	run, err := backend.Launch(context.Background(), request, func(ProcessOwnership) error {
		persisted = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	result := run.Wait(context.Background())
	if result.Reason != FinishEndTurn || result.StopReason != "end_turn" {
		t.Fatalf("result=%+v", result)
	}
	if persisted {
		t.Fatal("direct runtime must never persist process ownership")
	}
	events := collectDirectEvents(t, run)
	if len(events) == 0 || events[0].Kind != EventSessionStarted {
		t.Fatalf("missing session start: %+v", events)
	}
	if !strings.HasPrefix(events[0].SessionID, "dir_") {
		t.Fatalf("unexpected direct session id %q", events[0].SessionID)
	}
	var answer strings.Builder
	for _, event := range events[1:] {
		if event.Kind != EventAnswerDelta {
			t.Fatalf("unexpected event kind %q", event.Kind)
		}
		answer.WriteString(event.Text)
	}
	if answer.String() != "hello there" {
		t.Fatalf("answer = %q", answer.String())
	}
	requests := client.Requests()
	if len(requests) != 1 || requests[0].Prompt != "hello" {
		t.Fatalf("requests=%+v", requests)
	}
	if requests[0].Model != "runtime-default" {
		t.Fatalf("model = %q", requests[0].Model)
	}
}

func TestDirectLaunchPropagatesModelFailure(t *testing.T) {
	client := &fakeChatClient{err: errors.New("provider unavailable")}
	backend := NewDirectRuntime(client)
	run, err := backend.Launch(context.Background(), directLaunchRequest("job_20260712aa01bb04"), nil)
	if err != nil {
		t.Fatal(err)
	}
	result := run.Wait(context.Background())
	if result.Reason != FinishFailed || result.FailureCode == "" || result.Err == nil {
		t.Fatalf("result=%+v", result)
	}
}

func TestDirectCancelCancelsInFlightModelCall(t *testing.T) {
	client := &fakeChatClient{block: make(chan struct{})}
	backend := NewDirectRuntime(client)
	run, err := backend.Launch(context.Background(), directLaunchRequest("job_20260712aa01bb05"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Cancel(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	result := run.Wait(context.Background())
	if result.Reason != FinishCancelled {
		t.Fatalf("result=%+v", result)
	}
}

func TestDirectLaunchIsIdempotentPerJob(t *testing.T) {
	// Hold the first run open: a run that has finished releases its job.
	client := &fakeChatClient{text: "hi", block: make(chan struct{})}
	backend := NewDirectRuntime(client)
	request := directLaunchRequest("job_20260712aa01bb06")
	run, err := backend.Launch(context.Background(), request, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Launch(context.Background(), request, nil); err == nil {
		t.Fatal("expected duplicate launch refusal")
	}
	close(client.block)
	run.Wait(context.Background())
}
