//go:build derby_e2e

package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
)

const e2eSettingsModel = "test-model"

type realEngineEnv struct {
	t         *testing.T
	root      string
	workDir   string
	avenorDir string
	sup       *avenor.Supervisor
	mgr       *Manager
	client    *testClient
	server    *httptest.Server
}

func writeSSEReply(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	chunk, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"role": "assistant", "content": text},
		}},
	})
	fmt.Fprintf(w, "data: %s\n\n", chunk)
	fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func newRealEngineEnv(t *testing.T, handler http.HandlerFunc, hold func(string) <-chan struct{}) *realEngineEnv {
	t.Helper()
	avenorPath, err := exec.LookPath("avenor")
	if err != nil {
		t.Skip("real-engine e2e skipped: avenor binary not found on PATH")
	}
	avenorPath, err = filepath.Abs(avenorPath)
	if err != nil {
		t.Fatalf("resolve avenor path: %v", err)
	}
	if _, err := exec.LookPath("poo"); err != nil {
		t.Skip("real-engine e2e skipped: poo binary not found on PATH")
	}
	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	home := filepath.Join(root, "home")
	runtimeDir := filepath.Join(root, "run")
	logRoot := filepath.Join(root, "logs")
	sessionDir := filepath.Join(root, "sessions")
	avenorDir := filepath.Join(root, "avenor")
	for _, dir := range []string{filepath.Join(workDir, ".poo"), home, runtimeDir, sessionDir, avenorDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	settingsPath := filepath.Join(workDir, ".poo", "settings.json")
	settings := map[string]any{
		"version": 1,
		"endpoints": map[string]any{
			"fake": map[string]any{"endpoint": server.URL + "/v1"},
		},
		"models": map[string]any{
			e2eSettingsModel: map[string]any{
				"endpoint":      "fake",
				"model_id":      e2eSettingsModel,
				"api":           "chat_completions",
				"tools_mode":    "native",
				"ops":           []string{"chat"},
				"context_limit": 200000,
			},
		},
		"roles":   map[string]any{"chat": e2eSettingsModel},
		"session": map[string]any{"mode": "logged", "dir": sessionDir},
	}
	settingsData, err := json.Marshal(settings)
	if err != nil {
		t.Fatalf("encode poo settings: %v", err)
	}
	if err := os.WriteFile(settingsPath, settingsData, 0o600); err != nil {
		t.Fatalf("write poo settings: %v", err)
	}

	sup := &avenor.Supervisor{
		StateRoot:    root,
		LogRoot:      logRoot,
		AvenorBinary: avenorPath,
		Env: map[string]string{
			"PATH":            os.Getenv("PATH"),
			"HOME":            home,
			"XDG_RUNTIME_DIR": runtimeDir,
		},
		ForceChildProcess: true,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	mgr, err := NewManager(context.Background(), Options{
		StateRoot:  root,
		Supervisor: sup,
		Backend:    HarnessPoo,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		HoldIngest: hold,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	env := &realEngineEnv{
		t: t, root: root, workDir: workDir, avenorDir: avenorDir,
		sup: sup, mgr: mgr, client: newTestClient(false), server: server,
	}
	t.Cleanup(func() {
		_ = env.mgr.Close()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer stopCancel()
		if err := env.sup.Stop(stopCtx); err != nil {
			t.Errorf("stop real supervisor: %v", err)
		}
		if t.Failed() {
			if data, err := os.ReadFile(filepath.Join(logRoot, "avenor-supervisor.log")); err == nil {
				t.Logf("avenor-supervisor.log:\n%s", data)
			}
		}
	})
	_ = ctx
	return env
}

func (e *realEngineEnv) create() string {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	info, rerr := e.mgr.Create(ctx, CreateRequest{
		Harness:    HarnessAgy,
		WorkingDir: e.workDir,
		ProjectID:  "proj",
		Model:      e2eSettingsModel,
	}, e.client)
	if rerr != nil {
		e.t.Fatalf("create: %v", rerr)
	}
	return info.SessionID
}

func (e *realEngineEnv) dispatch(method string, params any, client *testClient) (any, *EngineError) {
	e.t.Helper()
	data, err := json.Marshal(params)
	if err != nil {
		e.t.Fatal(err)
	}
	result, rerr := e.mgr.Dispatch(method, data, client)
	client.flushAfterReply()
	return result, rerr
}

func (e *realEngineEnv) prompt(client *testClient, sessionID, text string) (string, *EngineError) {
	e.t.Helper()
	result, rerr := e.dispatch("run/prompt", map[string]any{"session_id": sessionID, "text": text}, client)
	if rerr != nil {
		return "", rerr
	}
	var out struct {
		RunID string `json:"run_id"`
	}
	data, _ := json.Marshal(result)
	if err := json.Unmarshal(data, &out); err != nil || out.RunID == "" {
		e.t.Fatalf("prompt result = %#v (%v)", result, err)
	}
	return out.RunID, nil
}

func waitForReal(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (e *realEngineEnv) waitEventCountSettled(want int) Event {
	e.t.Helper()
	return e.client.waitEventN(e.t, "run.settled", want)
}

func (e *realEngineEnv) waitEventText(eventType, text string) Event {
	e.t.Helper()
	var found Event
	idx := e.client.wait(e.t, "event "+eventType+" containing "+text, func(list []testNotification) (int, bool) {
		for i, note := range list {
			if note.Method == "event" && note.Event != nil && note.Event.Type == eventType &&
				note.Event.Text != nil && strings.Contains(*note.Event.Text, text) {
				return i, true
			}
		}
		return 0, false
	})
	e.client.mu.Lock()
	found = *e.client.notifications[idx].Event
	e.client.mu.Unlock()
	return found
}

func (e *realEngineEnv) outcomeBatches(sessionID string) []*OutcomeRecord {
	e.t.Helper()
	actor := e.mgr.sessions[sessionID]
	if actor == nil || actor.journal == nil {
		e.t.Fatalf("session %s journal missing", sessionID)
	}
	var out []*OutcomeRecord
	for _, batch := range actor.journal.Batches(0) {
		if batch.Kind == BatchOutcome && batch.Outcome != nil && batch.Outcome.Status == "accepted" {
			out = append(out, batch.Outcome)
		}
	}
	return out
}

func TestRealEngineCancelThenImmediateRespawn(t *testing.T) {
	var once sync.Once
	entered := make(chan struct{})
	var calls atomic.Int64
	handler := func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		if calls.Add(1) == 1 {
			once.Do(func() { close(entered) })
			<-r.Context().Done()
			return
		}
		writeSSEReply(w, "second reply")
	}
	env := newRealEngineEnv(t, handler, nil)
	id := env.create()
	run1, rerr := env.prompt(env.client, id, "first prompt")
	if rerr != nil {
		t.Fatalf("first prompt: %v", rerr)
	}
	select {
	case <-entered:
	case <-time.After(60 * time.Second):
		t.Fatal("timed out waiting for the model request to start")
	}
	if _, cerr := env.dispatch("run/cancel", map[string]any{"session_id": id, "run_id": run1}, env.client); cerr != nil {
		t.Fatalf("cancel: %v", cerr)
	}
	settled := env.waitEventCountSettled(1)
	if settled.RunID != run1 || settled.Reason == nil || *settled.Reason != "cancelled" {
		t.Fatalf("cancel settle = %+v", settled)
	}
	// Prompt immediately after the cancellation settles; engine must respawn
	// with the backend session id, or at least finish teardown then respawn.
	run2, rerr := env.prompt(env.client, id, "second prompt")
	if rerr != nil {
		t.Fatalf("immediate follow-up prompt: %v", rerr)
	}
	if run2 == run1 {
		t.Fatal("follow-up reused the cancelled run id")
	}
	settled2 := env.waitEventCountSettled(2)
	if settled2.RunID != run2 || settled2.Reason == nil || *settled2.Reason != "end_turn" {
		t.Fatalf("second settle = %+v", settled2)
	}
	env.waitEventText("message.delta", "second reply")
	outcomes := env.outcomeBatches(id)
	if len(outcomes) != 2 {
		t.Fatalf("accepted outcomes = %d, want 2", len(outcomes))
	}
	if outcomes[0].RT == outcomes[1].RT {
		t.Fatalf("cancel respawn reused runtime %q", outcomes[0].RT)
	}
	if outcomes[1].BackendSessionID == "" || outcomes[0].BackendSessionID != outcomes[1].BackendSessionID {
		t.Fatalf("backend session ids = %q -> %q, want unchanged nonempty", outcomes[0].BackendSessionID, outcomes[1].BackendSessionID)
	}
}

func TestRealEngineSupervisorReplacedMidTurn(t *testing.T) {
	var once sync.Once
	entered := make(chan struct{})
	var calls atomic.Int64
	handler := func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			chunk, _ := json.Marshal(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": "partial "}}},
			})
			fmt.Fprintf(w, "data: %s\n\n", chunk)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			once.Do(func() { close(entered) })
			<-r.Context().Done()
			return
		}
		writeSSEReply(w, "after replace")
	}
	env := newRealEngineEnv(t, handler, nil)
	id := env.create()
	run1, rerr := env.prompt(env.client, id, "first prompt")
	if rerr != nil {
		t.Fatalf("first prompt: %v", rerr)
	}
	env.waitEventText("message.delta", "partial")
	select {
	case <-entered:
	case <-time.After(60 * time.Second):
		t.Fatal("timed out waiting for the model request to start")
	}
	// Hard-kill the owned supervisor process group mid-turn (a replacement
	// that writes no terminal record). The old generation's connection closes;
	// the engine drains the event file and settles the run interrupted.
	record, err := avenor.LoadOwnerRecord(filepath.Join(env.avenorDir, "derby.sock"))
	if err != nil {
		t.Fatalf("load owner record: %v", err)
	}
	if err := syscall.Kill(-record.OwnerPID, syscall.SIGKILL); err != nil {
		t.Fatalf("kill supervisor group: %v", err)
	}
	settled := env.waitEventCountSettled(1)
	reason := "<nil>"
	if settled.Reason != nil {
		reason = *settled.Reason
	}
	if settled.RunID != run1 || settled.Reason == nil || *settled.Reason != "interrupted" {
		t.Fatalf("replacement settle reason=%q run=%s (want interrupted)", reason, settled.RunID)
	}
	run2, rerr := env.prompt(env.client, id, "second prompt")
	if rerr != nil {
		t.Fatalf("prompt after replacement: %v", rerr)
	}
	if run2 == run1 {
		t.Fatal("replacement reused run id")
	}
	settled2 := env.waitEventCountSettled(2)
	if settled2.RunID != run2 || settled2.Reason == nil || *settled2.Reason != "end_turn" {
		t.Fatalf("post-replacement settle = %+v", settled2)
	}
	env.waitEventText("message.delta", "after replace")
	outcomes := env.outcomeBatches(id)
	if len(outcomes) < 2 {
		t.Fatalf("accepted outcomes = %+v", outcomes)
	}
	first := outcomes[0]
	second := outcomes[len(outcomes)-1]
	if first.Gen == second.Gen {
		t.Fatalf("replacement kept generation %q", first.Gen)
	}
	if first.BackendSessionID == "" || second.BackendSessionID != first.BackendSessionID {
		t.Fatalf("backend session ids = %q -> %q", first.BackendSessionID, second.BackendSessionID)
	}
}

func TestRealEngineLagOver256Events(t *testing.T) {
	const chunks = 300
	hold := make(chan struct{})
	var released atomic.Bool
	served := make(chan struct{})
	var serveOnce sync.Once
	handler := func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for i := 1; i <= chunks; i++ {
			chunk, _ := json.Marshal(map[string]any{
				"choices": []any{map[string]any{
					"index": 0,
					"delta": map[string]any{"role": "assistant", "content": fmt.Sprintf("c%03d ", i)},
				}},
			})
			fmt.Fprintf(w, "data: %s\n\n", chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		serveOnce.Do(func() { close(served) })
	}
	env := newRealEngineEnv(t, handler, func(string) <-chan struct{} {
		if !released.Load() {
			return hold
		}
		return nil
	})
	id := env.create()
	if _, rerr := env.prompt(env.client, id, "stream many chunks"); rerr != nil {
		t.Fatalf("prompt: %v", rerr)
	}
	select {
	case <-served:
	case <-time.After(60 * time.Second):
		t.Fatal("timed out waiting for model stream")
	}
	actor := env.mgr.sessions[id]
	actor.mu.Lock()
	onEvent := ""
	if actor.link != nil {
		onEvent = actor.link.rec.OnEvent
	}
	actor.mu.Unlock()
	if onEvent == "" {
		t.Fatal("link on_event path is empty")
	}
	waitForReal(t, "durable event file to pass 256 lines", 60*time.Second, func() bool {
		data, err := os.ReadFile(onEvent)
		if err != nil {
			return false
		}
		return bytes.Count(data, []byte("\n")) > openEventLimit+8
	})
	released.Store(true)
	close(hold)
	settled := env.waitEventCountSettled(1)
	if settled.Reason == nil || *settled.Reason != "end_turn" {
		t.Fatalf("lag settle = %+v", settled)
	}
	actor.mu.Lock()
	defer actor.mu.Unlock()
	events := actor.journal.Events(actor.journal.EventWatermark())
	if len(events) <= openEventLimit {
		t.Fatalf("journal events = %d, want > %d", len(events), openEventLimit)
	}
	var deltas int
	for i, ev := range events {
		if i > 0 && ev.Seq != events[i-1].Seq+1 {
			t.Fatalf("event seq gap: %d -> %d", events[i-1].Seq, ev.Seq)
		}
		if ev.Type == "message.delta" {
			deltas++
		}
	}
	if deltas < chunks-10 {
		t.Fatalf("message deltas = %d, want about %d", deltas, chunks)
	}
}
