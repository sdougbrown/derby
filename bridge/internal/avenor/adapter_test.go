package avenor

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
)

func TestAvenorAdapterHelperProcess(t *testing.T) {
	if os.Getenv("DERBY_AVENOR_ADAPTER_HELPER") != "1" {
		return
	}
	if os.Getenv("DERBY_OWNER_TOKEN") != "" {
		os.Exit(5)
	}
	signal.Ignore(syscall.SIGTERM)
	socketPath := ""
	for i, arg := range os.Args {
		if arg == "--control-socket" && i+1 < len(os.Args) {
			socketPath = os.Args[i+1]
		}
	}
	if socketPath == "" {
		os.Exit(2)
	}
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		os.Exit(3)
	}
	defer listener.Close()
	for {
		connection, err := listener.Accept()
		if err != nil {
			os.Exit(4)
		}
		decoder, encoder := json.NewDecoder(connection), json.NewEncoder(connection)
		for {
			var request rpcRequest
			if decoder.Decode(&request) != nil {
				_ = connection.Close()
				break
			}
			var result any
			switch request.Method {
			case "status":
				result = map[string]any{"run_id": "run_0123456789abcdef"}
			case "spawn":
				result = map[string]any{"runtime_id": "rt_1", "session_id": "session-1"}
			case "list":
				result = []map[string]any{{"runtime_id": "rt_1", "status": "working"}}
			case "cancel", "shutdown":
				result = map[string]any{"ok": true}
			default:
				result = map[string]any{}
			}
			_ = encoder.Encode(rpcResponse{JSONRPC: "2.0", ID: request.ID, Result: mustRawJSON(result)})
		}
	}
}

func TestNewAdapterValidatesAndHashesExecutable(t *testing.T) {
	if _, err := NewAdapter(AdapterOptions{}); err == nil {
		t.Fatal("expected missing binary refusal")
	}
	if _, err := NewAdapter(AdapterOptions{AvenorBinary: t.TempDir()}); err == nil {
		t.Fatal("expected directory refusal")
	}
	path := filepath.Join(t.TempDir(), "avenor")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	adapter, err := NewAdapter(AdapterOptions{AvenorBinary: path})
	if err != nil {
		t.Fatal(err)
	}
	if len(adapter.binarySHA256) != 64 {
		t.Fatalf("digest=%q", adapter.binarySHA256)
	}
}

func TestAdapterRefusesAttachmentsBeforeOwnershipOrProcessStart(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	binary := filepath.Join(t.TempDir(), "avenor")
	script := "#!/bin/sh\nprintf started > " + strconv.Quote(marker) + "\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	adapter, err := NewAdapter(AdapterOptions{AvenorBinary: binary})
	if err != nil {
		t.Fatal(err)
	}
	request := runtimeRequest(runconfig.BackendPi)
	request.AttachmentPaths = []string{filepath.Join(t.TempDir(), "attachment.bin")}
	persisted := false
	if _, err := adapter.Launch(context.Background(), request, func(derbyruntime.ProcessOwnership) error {
		persisted = true
		return nil
	}); err == nil {
		t.Fatal("expected installed Avenor attachment boundary refusal")
	} else {
		var launchErr derbyruntime.LaunchError
		if !errors.As(err, &launchErr) || launchErr.Code != derbyruntime.LaunchCodeBackendUnavailable {
			t.Fatalf("error=%v", err)
		}
	}
	if persisted {
		t.Fatal("ownership persisted for a refused attachment launch")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("Avenor process started despite attachment refusal: %v", err)
	}
}

func TestAdapterCancellationKillsAndReapsSIGTERMIgnoringProcess(t *testing.T) {
	t.Setenv("DERBY_OWNER_TOKEN", "plaintext-secret")
	binary := filepath.Join(t.TempDir(), "avenor")
	script := "#!/bin/sh\nDERBY_AVENOR_ADAPTER_HELPER=1 exec " + strconv.Quote(os.Args[0]) + " -test.run=TestAvenorAdapterHelperProcess -- \"$@\"\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	adapter, err := NewAdapter(AdapterOptions{AvenorBinary: binary, SocketWait: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	request := runtimeRequest(runconfig.BackendPi)
	shortRoot, err := os.MkdirTemp("/tmp", "derby-adapter-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortRoot) })
	request.EventPath = filepath.Join(shortRoot, "events.pipe")
	request.ControlSocket = filepath.Join(shortRoot, "control.sock")
	run, err := adapter.Launch(context.Background(), request, func(ownership derbyruntime.ProcessOwnership) error { return ownership.Validate() })
	if err != nil {
		t.Fatal(err)
	}
	pid := run.Ownership().PID
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := run.Cancel(ctx, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	result := run.Wait(ctx)
	if result.Reason != derbyruntime.FinishCancelled || !result.ProcessExited {
		t.Fatalf("result=%#v", result)
	}
	if processExists(pid) {
		t.Fatalf("SIGTERM-ignoring Avenor process %d survived cancellation", pid)
	}
}

func TestRPCFramingSerializesCallsAndRejectsMismatchedID(t *testing.T) {
	path := shortSocketPath(t)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		connection, _ := listener.Accept()
		defer connection.Close()
		decoder := json.NewDecoder(connection)
		for i := 0; i < 2; i++ {
			var request rpcRequest
			if decoder.Decode(&request) != nil {
				return
			}
			id := request.ID
			if i == 1 {
				id++
			}
			response, _ := json.Marshal(rpcResponse{JSONRPC: "2.0", ID: id, Result: json.RawMessage(`{"ok":true}`)})
			connection.Write(append(response, '\n'))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	client, err := newRPCClient(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var first map[string]bool
	if err := client.Call(ctx, "status", nil, &first); err != nil {
		t.Fatal(err)
	}
	if err := client.Call(ctx, "status", nil, &first); err == nil || !strings.Contains(err.Error(), "mismatched") {
		t.Fatalf("error=%v", err)
	}
	<-serverDone
}

func TestRPCConcurrentCallsStayRequestResponsePaired(t *testing.T) {
	path := shortSocketPath(t)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		connection, _ := listener.Accept()
		defer connection.Close()
		decoder := json.NewDecoder(connection)
		for i := 0; i < 20; i++ {
			var request rpcRequest
			if decoder.Decode(&request) != nil {
				return
			}
			response, _ := json.Marshal(rpcResponse{JSONRPC: "2.0", ID: request.ID, Result: json.RawMessage(`{"ok":true}`)})
			connection.Write(append(response, '\n'))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	client, err := newRPCClient(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var wait sync.WaitGroup
	errorsCh := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			var result map[string]bool
			errorsCh <- client.Call(ctx, "status", nil, &result)
		}()
	}
	wait.Wait()
	close(errorsCh)
	for err := range errorsCh {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrivateEventPipeTranslatesWithoutPersistingRawRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.pipe")
	pipe, err := createEventPipe(path)
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	defer os.Remove(path)
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("event path is not a FIFO: %v %v", info, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	output := make(chan derbyruntime.Event, 2)
	terminal := make(chan terminalSignal, 1)
	failed := make(chan error, 1)
	done := make(chan struct{})
	go func() { defer close(done); tailRawEvents(ctx, pipe, "", nil, 1<<20, output, terminal, failed) }()
	writer, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = writer.WriteString("{\"event\":\"provider.reasoning.delta\",\"content\":{\"text\":\"secret\"}}\n")
	_, _ = writer.WriteString("{\"event\":\"agent.message_chunk\",\"session_id\":\"ses_1\",\"content\":{\"type\":\"text\",\"text\":\"safe\"}}\n")
	_ = writer.Close()
	select {
	case event := <-output:
		if event.Text != "safe" {
			t.Fatalf("event=%#v", event)
		}
	case err := <-failed:
		t.Fatal(err)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for sanitized event")
	}
	select {
	case event := <-output:
		t.Fatalf("unexpected hidden event: %#v", event)
	default:
	}
	cancel()
	_ = pipe.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pipe reader leaked")
	}
}

func TestTranslateRawEventsAllowsOnlySanitizedFields(t *testing.T) {
	event, terminal, err := translateRawEvent([]byte(`{"event":"agent.message_chunk","session_id":"ses_1","content":{"type":"text","text":"hello","hidden_reasoning":"secret"}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if terminal != nil || event == nil || event.Kind != derbyruntime.EventAnswerDelta || event.Text != "hello" {
		t.Fatalf("event=%#v terminal=%#v", event, terminal)
	}
	event, terminal, err = translateRawEvent([]byte(`{"event":"provider.reasoning.delta","content":{"text":"secret"}}`), nil)
	if err != nil || event != nil || terminal != nil {
		t.Fatalf("reasoning crossed boundary: %#v %#v %v", event, terminal, err)
	}
	_, terminal, err = translateRawEvent([]byte(`{"event":"avenor.extension.error","error":"sensitive path"}`), nil)
	if err != nil || terminal == nil || terminal.result.FailureCode != "backend_extension_error" {
		t.Fatalf("terminal=%#v err=%v", terminal, err)
	}
}

func TestCanonicalRawEventStreamUsesCanonicalEventsAndTerminatesWithFinalOutput(t *testing.T) {
	stream := rawEventStream{expectedRuntimeID: "rt_1"}
	event, terminal, err := stream.translate([]byte(`{"event":"agent.message_chunk","runtime_id":"rt_1","session_id":"ses_1","seq":1,"ts":1720000000000,"content":{"type":"text","text":"hello"}}`), nil)
	if err != nil || terminal != nil || event == nil || event.Kind != derbyruntime.EventAnswerDelta || event.Text != "hello" {
		t.Fatalf("event=%#v terminal=%#v err=%v", event, terminal, err)
	}
	event, terminal, err = stream.translate([]byte(`{"event":"avenor.message.update","runtime_id":"rt_1","session_id":"ses_1","seq":2,"ts":1720000000001,"assistantMessageEvent":{"type":"text_delta","delta":"hello"}}`), nil)
	if err != nil || event != nil || terminal != nil {
		t.Fatalf("canonical compatibility alias crossed boundary: event=%#v terminal=%#v err=%v", event, terminal, err)
	}
	event, terminal, err = stream.translate([]byte(`{"event":"session.end","runtime_id":"rt_1","session_id":"ses_1","seq":3,"ts":1720000000002,"stop_reason":"end_turn","final_output":"hello"}`), nil)
	if err != nil || event != nil || terminal == nil || terminal.result.Reason != derbyruntime.FinishEndTurn {
		t.Fatalf("event=%#v terminal=%#v err=%v", event, terminal, err)
	}
}

func TestCanonicalRawEventStreamValidatesIdentityAndSequence(t *testing.T) {
	t.Run("runtime mismatch", func(t *testing.T) {
		stream := rawEventStream{expectedRuntimeID: "rt_1"}
		_, _, err := stream.translate([]byte(`{"event":"agent.status","runtime_id":"rt_2","seq":1,"ts":1720000000000,"phase":"working"}`), nil)
		if err == nil {
			t.Fatal("expected runtime identity mismatch")
		}
	})
	t.Run("missing runtime", func(t *testing.T) {
		stream := rawEventStream{expectedRuntimeID: "rt_1"}
		_, _, err := stream.translate([]byte(`{"event":"agent.status","seq":1,"ts":1720000000000,"phase":"working"}`), nil)
		if err == nil {
			t.Fatal("expected missing runtime identity refusal")
		}
	})
	t.Run("non-contiguous monotonic sequence", func(t *testing.T) {
		stream := rawEventStream{expectedRuntimeID: "rt_1"}
		if _, _, err := stream.translate([]byte(`{"event":"agent.status","runtime_id":"rt_1","seq":5,"ts":1720000000000,"phase":"working"}`), nil); err != nil {
			t.Fatal(err)
		}
		event, _, err := stream.translate([]byte(`{"event":"agent.status","runtime_id":"rt_1","seq":7,"ts":1720000000001,"phase":"done"}`), nil)
		if err != nil || event == nil || event.Phase != "done" {
			t.Fatalf("event=%#v err=%v", event, err)
		}
	})
	t.Run("duplicate replay", func(t *testing.T) {
		stream := rawEventStream{expectedRuntimeID: "rt_1"}
		line := []byte(`{"event":"agent.status","runtime_id":"rt_1","seq":5,"ts":1720000000000,"phase":"working"}`)
		if event, _, err := stream.translate(line, nil); err != nil || event == nil {
			t.Fatalf("first event=%#v err=%v", event, err)
		}
		if event, terminal, err := stream.translate(line, nil); err != nil || event != nil || terminal != nil {
			t.Fatalf("duplicate event=%#v terminal=%#v err=%v", event, terminal, err)
		}
	})
	t.Run("missing sequence after canonical event", func(t *testing.T) {
		stream := rawEventStream{expectedRuntimeID: "rt_1"}
		if _, _, err := stream.translate([]byte(`{"event":"agent.status","runtime_id":"rt_1","seq":1,"ts":1720000000000,"phase":"working"}`), nil); err != nil {
			t.Fatal(err)
		}
		_, _, err := stream.translate([]byte(`{"event":"agent.status","runtime_id":"rt_1","ts":1720000000001,"phase":"done"}`), nil)
		if err == nil {
			t.Fatal("expected missing sequence refusal")
		}
	})
	t.Run("invalid sequence", func(t *testing.T) {
		stream := rawEventStream{expectedRuntimeID: "rt_1"}
		if _, _, err := stream.translate([]byte(`{"event":"agent.status","runtime_id":"rt_1","seq":0,"ts":1720000000000,"phase":"working"}`), nil); err == nil {
			t.Fatal("expected zero sequence refusal")
		}
	})
}

func TestLegacyRawEventStreamKeepsCompatibilityMessageUpdates(t *testing.T) {
	stream := rawEventStream{expectedRuntimeID: "rt_1"}
	event, terminal, err := stream.translate([]byte(`{"event":"avenor.message.update","session_id":"ses_1","assistantMessageEvent":{"type":"text_delta","text":"legacy"}}`), nil)
	if err != nil || terminal != nil || event == nil || event.Kind != derbyruntime.EventAnswerDelta || event.Text != "legacy" {
		t.Fatalf("event=%#v terminal=%#v err=%v", event, terminal, err)
	}
}

func TestTranslateRawEventFailsOnModelMismatchAndMalformedData(t *testing.T) {
	model := "provider/expected"
	_, _, err := translateRawEvent([]byte(`{"event":"avenor.message.update","message":{"model":"fallback"}}`), &model)
	var launchErr derbyruntime.LaunchError
	if !errors.As(err, &launchErr) || launchErr.Code != derbyruntime.LaunchCodeModelUnsupported {
		t.Fatalf("error=%v", err)
	}
	if _, _, err := translateRawEvent([]byte(`not-json`), nil); err == nil {
		t.Fatal("expected malformed event refusal")
	}
}

func TestAdapterConfigValidationRejectsUnverifiedControls(t *testing.T) {
	path := filepath.Join(t.TempDir(), "avenor")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	adapter, err := NewAdapter(AdapterOptions{AvenorBinary: path})
	if err != nil {
		t.Fatal(err)
	}
	config := runtimeRequest(runconfig.BackendPi).ResolvedConfig
	reasoning, profile := "standard", "profile_abcdef1234567890"
	config.ReasoningLevel, config.AgentProfile = &reasoning, &profile
	if err := adapter.ValidateConfig(config); err == nil {
		t.Fatal("expected reasoning/profile refusal")
	}
	config.ReasoningLevel = nil
	config.AgentProfile = nil
	if err := adapter.ValidateConfig(config); err != nil {
		t.Fatalf("minimal verified config: %v", err)
	}
	config.PermissionMode = "approval_required"
	if err := adapter.ValidateConfig(config); err == nil {
		t.Fatal("expected unverified permission relay refusal")
	}
}

func TestSpawnParametersPreserveBackendBindingAndNoPromptInProcessArgs(t *testing.T) {
	pi := runtimeRequest(runconfig.BackendPi)
	params, err := spawnParameters(pi)
	if err != nil {
		t.Fatal(err)
	}
	if params["dir"] != "/tmp/pi" || params["server_url"] != nil {
		t.Fatalf("pi params=%#v", params)
	}
	http := runtimeRequest(runconfig.BackendOpenCodeHTTP)
	params, err = spawnParameters(http)
	if err != nil {
		t.Fatal(err)
	}
	if params["server_url"] != "http://127.0.0.1:47831" || params["dir"] != nil {
		t.Fatalf("http params=%#v", params)
	}
	profile := "profile_abcdef1234567890"
	pi.ResolvedConfig.AgentProfile = &profile
	if _, err := spawnParameters(pi); err == nil {
		t.Fatal("expected unmapped profile refusal")
	}
}

func TestBoundedDrainContinuesAfterLimit(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "output.log")
	file, err := openPrivateExclusive(path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go boundedDrain(reader, file, 8, done)
	if _, err := writer.Write([]byte(strings.Repeat("x", 1<<20))); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 8 {
		t.Fatalf("size=%d", info.Size())
	}
}

func mustRawJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return encoded
}

func shortSocketPath(t *testing.T) string {
	t.Helper()
	file, err := os.CreateTemp("/tmp", "derby-rpc-")
	if err != nil {
		t.Fatal(err)
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	return path
}

func runtimeRequest(kind runconfig.BackendKind) derbyruntime.LaunchRequest {
	cfg := runconfig.ResolvedRunConfig{PresetID: "preset_abcdef1234567890", BackendKind: kind, WorkflowKind: runconfig.WorkflowChat, TimeoutSeconds: 30, PermissionMode: "read_only", CapabilitySnapshot: runconfig.CapabilitySnapshot{Revision: 1, CheckedAt: "2026-01-01T00:00:00Z", SupportedWorkflows: []runconfig.WorkflowKind{runconfig.WorkflowChat}}, ConfigRevision: 1, FallbackPolicy: runconfig.FallbackPolicyForbidden}
	request := derbyruntime.LaunchRequest{JobID: "job_abcdef1234567890", ConversationID: "conv_abcdef1234567890", ResolvedConfig: cfg, Prompt: "secret prompt", EventPath: "/tmp/raw.ndjson", ControlSocket: "/tmp/control.sock"}
	if kind == runconfig.BackendPi {
		request.WorkingDirectory = "/tmp/pi"
	} else {
		instance, project, hash := "bki_abcdef1234567890", "project-one", strings.Repeat("a", 64)
		request.ResolvedConfig.BackendInstanceID = &instance
		request.ResolvedConfig.ProjectID = &project
		request.ResolvedConfig.ProjectRootHash = &hash
		request.ServerURL = "http://127.0.0.1:47831"
		request.BackendGeneration = strings.Repeat("b", 64)
	}
	return request
}
