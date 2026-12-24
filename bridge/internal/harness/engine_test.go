package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"github.com/sdougbrown/derby/bridge/internal/placement"
)

type testPolicySource struct {
	mu       sync.Mutex
	policy   placement.Policy
	recorded placement.Binding
	has      bool
	loadErr  error
}

func (p *testPolicySource) set(policy placement.Policy, recorded placement.Binding, has bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.policy = policy
	p.recorded = recorded
	p.has = has
}

func (p *testPolicySource) load() (placement.Policy, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.policy, p.loadErr
}

func (p *testPolicySource) recordedBinding() (placement.Binding, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.recorded, p.has
}

type engineTestSupervisor struct {
	fs     *avenortest.Supervisor
	policy *testPolicySource
}

func (s *engineTestSupervisor) LoadPolicy() (placement.Policy, error) {
	if s.policy == nil {
		return placement.Policy{}, nil
	}
	return s.policy.load()
}

func (s *engineTestSupervisor) PolicyForGeneration(string) (placement.Binding, bool) {
	if s.policy == nil {
		return placement.Binding{}, false
	}
	return s.policy.recordedBinding()
}

func (s *engineTestSupervisor) Ensure(ctx context.Context) (*avenor.Control, string, error) {
	c, err := avenor.DialOwner(ctx, s.fs.Path())
	if err != nil {
		return nil, "", err
	}
	return c, c.CapabilityID(), nil
}

func (s *engineTestSupervisor) Attach(ctx context.Context) (*avenor.Control, string, error) {
	c, err := avenor.DialOwner(ctx, s.fs.Path())
	if err != nil {
		return nil, "", err
	}
	return c, c.CapabilityID(), nil
}

type testNotification struct {
	Method string
	Params any
	Event  *Event
}

type testServerAsk struct {
	Method string
	Ask    askParams
	Done   func(EngineResponse)
}

type testClient struct {
	mu            sync.Mutex
	askCapable    bool
	notifications []testNotification
	asks          []testServerAsk
	afterReply    []func()
	changed       chan struct{}
}

func newTestClient(askCapable bool) *testClient {
	return &testClient{askCapable: askCapable, changed: make(chan struct{})}
}

func (c *testClient) signalLocked() {
	if c.changed != nil {
		close(c.changed)
	}
	c.changed = make(chan struct{})
}

func (c *testClient) Notify(method string, params any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	note := testNotification{Method: method, Params: params}
	if events, ok := params.([]Event); ok {
		_ = events
	}
	if ev, ok := params.(Event); ok {
		copyEv := ev
		note.Event = &copyEv
	}
	c.notifications = append(c.notifications, note)
	c.signalLocked()
	return nil
}

func (c *testClient) PermissionAnswers() bool { return c.askCapable }

func (c *testClient) AfterReply(fn func()) {
	c.mu.Lock()
	c.afterReply = append(c.afterReply, fn)
	c.mu.Unlock()
}

func (c *testClient) flushAfterReply() {
	c.mu.Lock()
	fns := c.afterReply
	c.afterReply = nil
	c.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (c *testClient) Request(method string, params any, done func(EngineResponse)) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var ask askParams
	if err := json.Unmarshal(data, &ask); err != nil {
		return err
	}
	c.mu.Lock()
	c.asks = append(c.asks, testServerAsk{Method: method, Ask: ask, Done: done})
	c.signalLocked()
	c.mu.Unlock()
	return nil
}

func (c *testClient) wait(t *testing.T, what string, match func([]testNotification) (int, bool)) int {
	t.Helper()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	seen := 0
	for {
		c.mu.Lock()
		if idx, ok := match(c.notifications); ok {
			c.mu.Unlock()
			return idx
		}
		seen = len(c.notifications)
		wait := c.changed
		c.mu.Unlock()
		_ = seen
		select {
		case <-wait:
		case <-deadline.C:
			c.mu.Lock()
			snapshot := append([]testNotification(nil), c.notifications...)
			c.mu.Unlock()
			t.Fatalf("timed out waiting for %s; notifications=%d %v", what, len(snapshot), summarizeNotifications(snapshot))
		}
	}
}

func summarizeNotifications(list []testNotification) []string {
	out := make([]string, 0, len(list))
	for _, note := range list {
		if note.Event != nil {
			out = append(out, note.Method+":"+note.Event.Type)
		} else {
			out = append(out, note.Method)
		}
	}
	return out
}

func (c *testClient) waitEvent(t *testing.T, eventType string) Event {
	t.Helper()
	return c.waitEventN(t, eventType, 1)
}

func (c *testClient) waitEventN(t *testing.T, eventType string, count int) Event {
	t.Helper()
	idx := c.wait(t, "event "+eventType, func(list []testNotification) (int, bool) {
		seen := 0
		for i, note := range list {
			if note.Method == "event" && note.Event != nil && note.Event.Type == eventType {
				seen++
				if seen == count {
					return i, true
				}
			}
		}
		return 0, false
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	return *c.notifications[idx].Event
}

func (c *testClient) waitNotification(t *testing.T, method string) testNotification {
	t.Helper()
	idx := c.wait(t, "notification "+method, func(list []testNotification) (int, bool) {
		for i, note := range list {
			if note.Method == method {
				return i, true
			}
		}
		return 0, false
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.notifications[idx]
}

func (c *testClient) waitAsk(t *testing.T, askID string) testServerAsk {
	t.Helper()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		for _, ask := range c.asks {
			if ask.Ask.AskID == askID {
				c.mu.Unlock()
				return ask
			}
		}
		wait := c.changed
		c.mu.Unlock()
		select {
		case <-wait:
		case <-deadline.C:
			t.Fatalf("timed out waiting for permission ask %s", askID)
		}
	}
}

func (c *testClient) answer(t *testing.T, askID, decision, message string) {
	t.Helper()
	ask := c.waitAsk(t, askID)
	encoded, err := json.Marshal(map[string]any{"decision": decision, "message": message})
	if err != nil {
		t.Fatal(err)
	}
	ask.Done(EngineResponse{Result: encoded})
}

func (c *testClient) events() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []Event
	for _, note := range c.notifications {
		if note.Event != nil {
			out = append(out, *note.Event)
		}
	}
	return out
}

func (c *testClient) eventTypes() []string {
	var out []string
	for _, ev := range c.events() {
		out = append(out, ev.Type)
	}
	return out
}

type engineEnv struct {
	t       *testing.T
	root    string
	fs      *avenortest.Supervisor
	sup     *engineTestSupervisor
	policy  *testPolicySource
	mgr     *Manager
	client  *testClient
	workDir string
	clockMu sync.Mutex
	now     time.Time
}

func (e *engineEnv) clock() time.Time {
	e.clockMu.Lock()
	defer e.clockMu.Unlock()
	e.now = e.now.Add(time.Millisecond)
	return e.now
}

func newEngineEnv(t *testing.T, hold func(string) <-chan struct{}) *engineEnv {
	t.Helper()
	root := t.TempDir()
	sock := filepath.Join(root, "avenor", "derby.sock")
	fs := avenortest.NewAt(t, sock)
	policy := &testPolicySource{}
	sup := &engineTestSupervisor{fs: fs, policy: policy}
	env := &engineEnv{t: t, root: root, fs: fs, sup: sup, policy: policy, now: time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)}
	env.workDir = filepath.Join(root, "work")
	if err := mkdirAll(env.workDir); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(context.Background(), Options{
		StateRoot:  root,
		Supervisor: sup,
		Clock:      env.clock,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		HoldIngest: hold,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	<-mgr.recoveryDone
	env.mgr = mgr
	env.client = newTestClient(false)
	return env
}

func mkdirAll(path string) error {
	return osMkdirAll(path)
}

func (e *engineEnv) create() string {
	e.t.Helper()
	info, rerr := e.mgr.Create(context.Background(), CreateRequest{
		Harness:    HarnessAgy,
		WorkingDir: e.workDir,
		ProjectID:  "proj",
		Model:      "test-model",
	}, e.client)
	if rerr != nil {
		e.t.Fatalf("Create: %v", rerr)
	}
	if !validULIDID(info.SessionID) || info.Mode != SessionModeLogged {
		e.t.Fatalf("Create info = %+v", info)
	}
	return info.SessionID
}

func (e *engineEnv) dispatch(method string, params any, client *testClient) (any, *EngineError) {
	e.t.Helper()
	var raw json.RawMessage
	if params != nil {
		data, err := json.Marshal(params)
		if err != nil {
			e.t.Fatal(err)
		}
		raw = data
	}
	result, rerr := e.mgr.Dispatch(method, raw, client)
	client.flushAfterReply()
	return result, rerr
}

func (e *engineEnv) prompt(client *testClient, sessionID, submissionID, text string) (string, *EngineError) {
	e.t.Helper()
	params := map[string]any{"session_id": sessionID, "text": text}
	if submissionID != "" {
		params["submission_id"] = submissionID
	}
	result, rerr := e.dispatch("run/prompt", params, client)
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

func (e *engineEnv) spawnRequests() []avenortest.SpawnRequest {
	return e.fs.SpawnRequests()
}

func (e *engineEnv) runtimeID(req avenortest.SpawnRequest) string {
	e.t.Helper()
	// The fake supervisor numbers runtimes sequentially; recover the id from rows.
	for _, row := range e.listRows() {
		if row["label"] == req.Params["label"] {
			return stringFieldMap(row, "runtime_id")
		}
	}
	e.t.Fatalf("no runtime row for spawn request %v", req)
	return ""
}

func (e *engineEnv) listRows() []map[string]any {
	// Fake supervisor rows are private; read via a fresh owner control.
	ctx := context.Background()
	control, err := avenor.DialOwner(ctx, e.fs.Path())
	if err != nil {
		e.t.Fatalf("dial owner: %v", err)
	}
	defer control.Close()
	rows, err := control.List(ctx)
	if err != nil {
		e.t.Fatalf("list: %v", err)
	}
	return rows
}

func stringFieldMap(m map[string]any, key string) string {
	value, _ := m[key].(string)
	return value
}

func (e *engineEnv) rowForLabel(label string) map[string]any {
	for _, row := range e.listRows() {
		if stringFieldMap(row, "label") == label {
			return row
		}
	}
	return nil
}

func (e *engineEnv) push(events ...map[string]any) {
	for _, ev := range events {
		e.fs.PushEvent(ev)
	}
}

func eventChunk(rt string, seq int64, text string) map[string]any {
	return map[string]any{
		"event": "agent.message_chunk", "runtime_id": rt, "seq": seq,
		"content": map[string]any{"type": "text", "text": text},
	}
}

func eventEnd(rt string, seq int64) map[string]any {
	return map[string]any{
		"event": "session.end", "runtime_id": rt, "seq": seq,
		"stop_reason": "end_turn", "final_output": "done",
	}
}

func eventRunEnd(rt string, seq int64, reason string) map[string]any {
	return map[string]any{
		"event": "session.end", "runtime_id": rt, "seq": seq,
		"stop_reason": reason, "end_kind": "run",
	}
}

func TestEngineCreatePromptStreamSettle(t *testing.T) {
	env := newEngineEnv(t, nil)
	id := env.create()
	runID, rerr := env.prompt(env.client, id, "sub-1", "hello")
	if rerr != nil {
		t.Fatalf("prompt: %v", rerr)
	}
	spawns := env.spawnRequests()
	if len(spawns) != 1 {
		t.Fatalf("spawns = %d, want 1", len(spawns))
	}
	params := spawns[0].Params
	if params["backend"] != "agy" || params["dir"] != env.workDir || params["model"] != "test-model" {
		t.Fatalf("spawn params = %v", params)
	}
	label, _ := params["label"].(string)
	if !strings.HasPrefix(label, "derby-") || params["idempotency_key"] != strings.TrimPrefix(label, "derby-") {
		t.Fatalf("spawn label/idempotency = %v / %v", params["label"], params["idempotency_key"])
	}
	row := env.rowForLabel(label)
	if row == nil {
		t.Fatal("spawned runtime missing from list")
	}
	rt := stringFieldMap(row, "runtime_id")
	env.push(eventChunk(rt, 1, "hi"), eventChunk(rt, 2, " there"), eventEnd(rt, 3))
	settled := env.client.waitEvent(t, "run.settled")
	if settled.RunID != runID || settled.Reason == nil || *settled.Reason != "end_turn" {
		t.Fatalf("run.settled = %+v", settled)
	}
	env.client.waitEvent(t, "turn.ended")
	types := env.client.eventTypes()
	if len(types) < 6 {
		t.Fatalf("event types = %v, want full stream", types)
	}
	// Outcome batch committed before source events, and history carries both messages.
	actor := env.mgr.sessions[id]
	if actor == nil {
		t.Fatal("session actor missing")
	}
	batches := actor.journal.Batches(0)
	if len(batches) < 2 || batches[0].Kind != BatchAdmit || batches[1].Kind != BatchOutcome {
		t.Fatalf("first batches = %+v", batches[:min(2, len(batches))])
	}
	if batches[1].Outcome == nil || batches[1].Outcome.Status != "accepted" || batches[1].Outcome.RunID != runID ||
		batches[1].Link == nil || batches[1].Link.RT != rt {
		t.Fatalf("outcome batch = %+v", batches[1])
	}
	historyAny, herr := env.dispatch("session/history", map[string]any{"session_id": id}, env.client)
	if herr != nil {
		t.Fatalf("history: %v", herr)
	}
	data, _ := json.Marshal(historyAny)
	var hist struct {
		Items []HistoryItem `json:"items"`
	}
	if err := json.Unmarshal(data, &hist); err != nil {
		t.Fatal(err)
	}
	if len(hist.Items) < 3 || hist.Items[0].Type != "message" || hist.Items[0].Role == nil || *hist.Items[0].Role != "user" {
		t.Fatalf("history = %+v", hist.Items)
	}
}

func TestEngineWarmFollowUp(t *testing.T) {
	env := newEngineEnv(t, nil)
	id := env.create()
	run1, rerr := env.prompt(env.client, id, "sub-1", "first")
	if rerr != nil {
		t.Fatal(rerr)
	}
	row := env.rowForLabel(env.spawnRequests()[0].Params["label"].(string))
	rt := stringFieldMap(row, "runtime_id")
	env.push(eventChunk(rt, 1, "one"), eventEnd(rt, 2))
	env.client.waitEvent(t, "run.settled")
	env.fs.SetStatus(rt, map[string]any{
		"runtime_id": rt, "session_id": stringFieldMap(row, "session_id"),
		"status": "idle", "phase": "done",
	})
	run2, rerr := env.prompt(env.client, id, "sub-2", "second")
	if rerr != nil {
		t.Fatal(rerr)
	}
	if len(env.spawnRequests()) != 1 {
		t.Fatalf("warm follow-up spawned a new runtime: %d spawns", len(env.spawnRequests()))
	}
	prompts := env.fs.PromptRequests()
	if len(prompts) != 1 || prompts[0].RuntimeID != rt || prompts[0].Mode != "follow-up" || prompts[0].RequestID == "" || prompts[0].Text != "second" {
		t.Fatalf("prompt requests = %+v", prompts)
	}
	env.push(eventChunk(rt, 3, "two"), eventEnd(rt, 4))
	settled := env.client.waitEventN(t, "run.settled", 2)
	if settled.RunID != run2 || run2 == run1 {
		t.Fatalf("second settle run=%s want %s (first %s)", settled.RunID, run2, run1)
	}
}

func TestEngineFollowUpAfterCancelRespawnsWithSessionID(t *testing.T) {
	env := newEngineEnv(t, nil)
	id := env.create()
	run1, rerr := env.prompt(env.client, id, "sub-1", "first")
	if rerr != nil {
		t.Fatal(rerr)
	}
	row := env.rowForLabel(env.spawnRequests()[0].Params["label"].(string))
	rt := stringFieldMap(row, "runtime_id")
	backend := stringFieldMap(row, "session_id")
	result, cerr := env.dispatch("run/cancel", map[string]any{"session_id": id, "run_id": run1}, env.client)
	if cerr != nil {
		t.Fatalf("cancel: %v", cerr)
	}
	_ = result
	settled := env.client.waitEvent(t, "run.settled")
	if settled.Reason == nil || *settled.Reason != "cancelled" {
		t.Fatalf("cancel settle = %+v", settled)
	}
	run2, rerr := env.prompt(env.client, id, "sub-2", "second")
	if rerr != nil {
		t.Fatalf("prompt after cancel: %v", rerr)
	}
	if run2 == run1 {
		t.Fatal("second run reused first run id")
	}
	spawns := env.spawnRequests()
	if len(spawns) != 2 {
		t.Fatalf("spawns after cancel = %d, want 2", len(spawns))
	}
	if spawns[1].Params["session_id"] != backend {
		t.Fatalf("respawn session_id = %v, want %q", spawns[1].Params["session_id"], backend)
	}
	_ = rt
}

func TestEngineFollowUpAfterReapRespawns(t *testing.T) {
	env := newEngineEnv(t, nil)
	id := env.create()
	if _, rerr := env.prompt(env.client, id, "sub-1", "first"); rerr != nil {
		t.Fatal(rerr)
	}
	row := env.rowForLabel(env.spawnRequests()[0].Params["label"].(string))
	rt := stringFieldMap(row, "runtime_id")
	backend := stringFieldMap(row, "session_id")
	env.push(eventChunk(rt, 1, "one"), eventEnd(rt, 2))
	env.client.waitEvent(t, "run.settled")
	env.fs.SetStatus(rt, map[string]any{"runtime_id": rt, "status": "ended"})
	if _, rerr := env.prompt(env.client, id, "sub-2", "after reap"); rerr != nil {
		t.Fatalf("prompt after reap: %v", rerr)
	}
	spawns := env.spawnRequests()
	if len(spawns) != 2 || spawns[1].Params["session_id"] != backend {
		t.Fatalf("spawns after reap = %+v", spawns)
	}
}

func TestEngineRestartReplaysIdenticalTranscript(t *testing.T) {
	env := newEngineEnv(t, nil)
	id := env.create()
	if _, rerr := env.prompt(env.client, id, "sub-1", "first"); rerr != nil {
		t.Fatal(rerr)
	}
	row := env.rowForLabel(env.spawnRequests()[0].Params["label"].(string))
	rt := stringFieldMap(row, "runtime_id")
	env.push(eventChunk(rt, 1, "hello"), eventEnd(rt, 2))
	env.client.waitEvent(t, "run.settled")
	opening := env.mgr.sessions[id].opening
	originalEvents := env.client.events()
	env.fs.SetStatus(rt, map[string]any{"runtime_id": rt, "status": "idle", "phase": "done"})

	// Close the first engine and open a new one over the same journals.
	if err := env.mgr.Close(); err != nil {
		t.Fatal(err)
	}
	mgr2, err := NewManager(context.Background(), Options{
		StateRoot: env.root, Supervisor: env.sup, Clock: env.clock,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("reopen manager: %v", err)
	}
	t.Cleanup(func() { _ = mgr2.Close() })
	<-mgr2.recoveryDone
	env.mgr = mgr2
	env.client = newTestClient(false)

	result, aerr := env.dispatch("session/attach", map[string]any{"session_id": id, "after_seq": 0}, env.client)
	if aerr != nil {
		t.Fatalf("attach after restart: %v", aerr)
	}
	env.client.flushAfterReply()
	data, _ := json.Marshal(result)
	var attached attachResult
	if err := json.Unmarshal(data, &attached); err != nil {
		t.Fatal(err)
	}
	if attached.Replayed != len(originalEvents) {
		t.Fatalf("replayed = %d, want %d", attached.Replayed, len(originalEvents))
	}
	replayed := env.client.events()
	if attached.Opening != int64(opening+1) || !reflect.DeepEqual(replayed, originalEvents) {
		t.Fatalf("opening=%d after %d, replay=%+v want %+v", attached.Opening, opening, replayed, originalEvents)
	}
}

func TestEngineSubmissionDedupeAndConflict(t *testing.T) {
	env := newEngineEnv(t, nil)
	id := env.create()
	run1, rerr := env.prompt(env.client, id, "sub-1", "same text")
	if rerr != nil {
		t.Fatal(rerr)
	}
	run2, rerr := env.prompt(env.client, id, "sub-1", "same text")
	if rerr != nil {
		t.Fatalf("duplicate submission: %v", rerr)
	}
	if run1 != run2 {
		t.Fatalf("duplicate submission returned %q, want %q", run2, run1)
	}
	if len(env.spawnRequests()) != 1 {
		t.Fatalf("duplicate submission spawned again")
	}
	_, conflict := env.prompt(env.client, id, "sub-1", "different text")
	if conflict == nil || conflict.DataCode != DataSubmissionConflict {
		t.Fatalf("conflict error = %+v, want submission_conflict", conflict)
	}
	result, serr := env.dispatch("session/submission", map[string]any{"session_id": id, "submission_id": "sub-1"}, env.client)
	if serr != nil {
		t.Fatal(serr)
	}
	data, _ := json.Marshal(result)
	var sub submissionResult
	if err := json.Unmarshal(data, &sub); err != nil {
		t.Fatal(err)
	}
	if sub.Status != "accepted" || sub.RunID != run1 {
		t.Fatalf("submission = %+v", sub)
	}
	unknown, serr := env.dispatch("session/submission", map[string]any{"session_id": id, "submission_id": "missing"}, env.client)
	if serr != nil {
		t.Fatal(serr)
	}
	data, _ = json.Marshal(unknown)
	var sub2 submissionResult
	_ = json.Unmarshal(data, &sub2)
	if sub2.Status != "unknown" {
		t.Fatalf("unknown submission = %+v", sub2)
	}
}

func TestEngineBusyWhileRunActive(t *testing.T) {
	env := newEngineEnv(t, nil)
	id := env.create()
	if _, rerr := env.prompt(env.client, id, "sub-1", "first"); rerr != nil {
		t.Fatal(rerr)
	}
	_, busy := env.prompt(env.client, id, "sub-2", "second")
	if busy == nil || busy.DataCode != DataBusy {
		t.Fatalf("second prompt error = %+v, want busy", busy)
	}
	if len(env.spawnRequests()) != 1 {
		t.Fatalf("busy prompt spawned a runtime")
	}
}

func TestEngineUnknownOutcomeAfterCrash(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	if err := mkdirAll(work); err != nil {
		t.Fatal(err)
	}
	id := "av-" + newULID(time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC))
	dir := filepath.Join(root, "avenor-sessions", id)
	meta := Meta{ID: id, Harness: HarnessAgy, CanonicalDir: work, ProjectID: "proj", CreatedAt: "2026-12-22T09:00:00Z"}
	if err := Create(dir, meta); err != nil {
		t.Fatal(err)
	}
	journal, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	admit := AdmitRecord{OpID: "op-old", SubmissionID: "sub-1", Fingerprint: submissionFingerprint("run/prompt", "hi"), Gen: "old-generation", Text: "hi"}
	state := State{SessionID: id, NextSeq: 1, NextHistorySeq: 1, NextAskSeq: 1}
	if err := journal.Append(Batch{Kind: BatchAdmit, Admit: &admit, State: &state}); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(root, "avenor", "derby.sock")
	fs := avenortest.NewAt(t, sock)
	sup := &engineTestSupervisor{fs: fs}
	mgr, err := NewManager(context.Background(), Options{StateRoot: root, Supervisor: sup, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	<-mgr.recoveryDone
	client := newTestClient(false)
	result, rerr := mgr.Dispatch("session/submission", json.RawMessage(`{"session_id":"`+id+`","submission_id":"sub-1"}`), client)
	if rerr != nil {
		t.Fatalf("submission: %v", rerr)
	}
	data, _ := json.Marshal(result)
	var sub submissionResult
	if err := json.Unmarshal(data, &sub); err != nil {
		t.Fatal(err)
	}
	if sub.Status != "unknown" {
		t.Fatalf("submission after crash = %+v, want unknown", sub)
	}
	actor := mgr.sessions[id]
	batches := actor.journal.Batches(0)
	if len(batches) < 2 || batches[1].Kind != BatchOutcome || batches[1].Outcome == nil || batches[1].Outcome.Status != "unknown" {
		t.Fatalf("reconciled batches = %+v", batches)
	}
}

func TestEngineRecoversAdmitByLabel(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	if err := mkdirAll(work); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(root, "avenor", "derby.sock")
	fs := avenortest.NewAt(t, sock)
	gen := fs.CapabilityID()
	fs.SetRows(map[string]any{
		"runtime_id": "rt_9", "session_id": "ses-9", "label": "derby-op-1",
		"on_event": filepath.Join(root, "events.ndjson"), "status": "running",
	})
	fs.SetStatus("rt_9", map[string]any{
		"runtime_id": "rt_9", "session_id": "ses-9", "label": "derby-op-1",
		"on_event": filepath.Join(root, "events.ndjson"), "status": "running",
	})
	id := "av-" + newULID(time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC))
	dir := filepath.Join(root, "avenor-sessions", id)
	meta := Meta{ID: id, Harness: HarnessAgy, CanonicalDir: work, ProjectID: "proj", CreatedAt: "2026-12-22T09:00:00Z"}
	if err := Create(dir, meta); err != nil {
		t.Fatal(err)
	}
	journal, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	admit := AdmitRecord{OpID: "op-1", SubmissionID: "sub-1", Fingerprint: submissionFingerprint("run/prompt", "recover me"), Gen: gen, Text: "recover me"}
	state := State{SessionID: id, NextSeq: 1, NextHistorySeq: 1, NextAskSeq: 1}
	if err := journal.Append(Batch{Kind: BatchAdmit, Admit: &admit, State: &state}); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	sup := &engineTestSupervisor{fs: fs}
	mgr, err := NewManager(context.Background(), Options{StateRoot: root, Supervisor: sup, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	<-mgr.recoveryDone
	client := newTestClient(false)
	result, rerr := mgr.Dispatch("session/submission", json.RawMessage(`{"session_id":"`+id+`","submission_id":"sub-1"}`), client)
	if rerr != nil {
		t.Fatalf("submission: %v", rerr)
	}
	data, _ := json.Marshal(result)
	var sub submissionResult
	if err := json.Unmarshal(data, &sub); err != nil {
		t.Fatal(err)
	}
	if sub.Status != "accepted" || sub.RunID == "" {
		t.Fatalf("recovered submission = %+v", sub)
	}
	if n := len(fs.SubscribeRequests()); n != 1 {
		t.Fatalf("subscriptions=%d", n)
	}
	if _, err := mgr.Dispatch("session/attach", json.RawMessage(`{"session_id":"`+id+`"}`), client); err != nil {
		t.Fatal(err)
	}
	client.flushAfterReply()
	fs.PushEvent(eventChunk("rt_9", 1, "recovered"))
	fs.PushEvent(eventEnd("rt_9", 2))
	ev := client.waitEvent(t, "run.settled")
	if ev.RunID != sub.RunID || *ev.Reason != "end_turn" || *client.waitEvent(t, "message.delta").Text != "recovered" {
		t.Fatalf("recovery: %+v", client.events())
	}
}

func waitForCondition(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(15 * time.Second)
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

func TestEngineTwoClientsAttached(t *testing.T) {
	env := newEngineEnv(t, nil)
	id := env.create()
	second := newTestClient(false)
	if _, rerr := env.dispatch("session/attach", map[string]any{"session_id": id, "after_seq": 0}, second); rerr != nil {
		t.Fatalf("second attach: %v", rerr)
	}
	if _, rerr := env.prompt(env.client, id, "sub-1", "hello"); rerr != nil {
		t.Fatal(rerr)
	}
	row := env.rowForLabel(env.spawnRequests()[0].Params["label"].(string))
	rt := stringFieldMap(row, "runtime_id")
	env.push(eventChunk(rt, 1, "both"), eventEnd(rt, 2))
	env.client.waitEvent(t, "run.settled")
	second.waitEvent(t, "run.settled")
	if got := second.eventTypes(); len(got) < 5 {
		t.Fatalf("second client events = %v", got)
	}
}

func TestEnginePermissionAllowDenyAmbiguousDuplicate(t *testing.T) {
	env := newEngineEnv(t, nil)
	env.client.askCapable = true
	id := env.create()
	observer := newTestClient(false)
	if _, rerr := env.dispatch("session/attach", map[string]any{"session_id": id, "after_seq": 0}, observer); rerr != nil {
		t.Fatalf("observer attach: %v", rerr)
	}
	runID, rerr := env.prompt(env.client, id, "sub-1", "ask")
	if rerr != nil {
		t.Fatal(rerr)
	}
	row := env.rowForLabel(env.spawnRequests()[0].Params["label"].(string))
	rt := stringFieldMap(row, "runtime_id")
	env.push(eventChunk(rt, 1, "before"), map[string]any{
		"event": "permission.request", "runtime_id": rt, "seq": 2,
		"request_id": "req-1", "kind": "bash", "tool": "bash",
		"description": "run a tool", "options": []any{
			map[string]any{"optionId": "allow_once", "kind": "allow"},
			map[string]any{"optionId": "allow_always", "kind": "allow"},
			map[string]any{"optionId": "reject_once", "kind": "reject"},
		},
	})
	asked := env.client.waitEvent(t, "permission.asked")
	if asked.AskID == nil || *asked.AskID == "" || asked.RunID != runID {
		t.Fatalf("permission.asked = %+v", asked)
	}
	askID := *asked.AskID
	observer.mu.Lock()
	if len(observer.asks) != 0 {
		observer.mu.Unlock()
		t.Fatalf("non-answerable client received asks: %+v", observer.asks)
	}
	observer.mu.Unlock()
	env.client.answer(t, askID, "allow", "")
	answered := env.client.waitEvent(t, "permission.answered")
	if answered.Decision == nil || *answered.Decision != "allow" || answered.AnsweredBy == nil || *answered.AnsweredBy != "client" {
		t.Fatalf("permission.answered = %+v", answered)
	}
	answers := env.fs.AnswerRequests()
	if len(answers) != 1 || answers[0].OptionID != "allow_once" || answers[0].RequestID != "req-1" {
		t.Fatalf("answers = %+v", answers)
	}
	// Duplicate answer on the same ask yields permission/resolved, not an error.
	env.client.answer(t, askID, "deny", "")
	env.client.waitNotification(t, "permission/resolved")
	// Ambiguous allow (only allow_always) falls back to deny answered by Derby.
	env.push(map[string]any{
		"event": "permission.request", "runtime_id": rt, "seq": 3,
		"request_id": "req-2", "kind": "bash", "tool": "bash",
		"description": "always?", "options": []any{
			map[string]any{"optionId": "allow_always", "kind": "allow"},
			map[string]any{"optionId": "reject_once", "kind": "reject"},
		},
	})
	env.client.waitEventN(t, "permission.asked", 2)
	// Fetch the second ask id from the event stream.
	events := env.client.events()
	var secondAsk string
	for _, ev := range events {
		if ev.Type == "permission.asked" && ev.AskID != nil && *ev.AskID != askID {
			secondAsk = *ev.AskID
		}
	}
	if secondAsk == "" {
		t.Fatal("second ask id missing")
	}
	env.client.answer(t, secondAsk, "allow", "")
	answered2 := env.client.waitEventN(t, "permission.answered", 2)
	if answered2.Decision == nil || *answered2.Decision != "deny" || answered2.AnsweredBy == nil || *answered2.AnsweredBy != "derby" {
		t.Fatalf("ambiguous answer = %+v, want derby deny", answered2)
	}
	// A client deny maps to the one-time reject option.
	env.push(map[string]any{
		"event": "permission.request", "runtime_id": rt, "seq": 4,
		"request_id": "req-3", "kind": "bash", "tool": "bash",
		"description": "deny me", "options": []any{
			map[string]any{"optionId": "allow_once", "kind": "allow"},
			map[string]any{"optionId": "reject_once", "kind": "reject"},
		},
	})
	env.client.waitEventN(t, "permission.asked", 3)
	var thirdAsk string
	for _, ev := range env.client.events() {
		if ev.Type == "permission.asked" && ev.AskID != nil && *ev.AskID != askID && *ev.AskID != secondAsk {
			thirdAsk = *ev.AskID
		}
	}
	if thirdAsk == "" {
		t.Fatal("third ask id missing")
	}
	env.client.answer(t, thirdAsk, "deny", "")
	answered3 := env.client.waitEventN(t, "permission.answered", 3)
	if answered3.Decision == nil || *answered3.Decision != "deny" || answered3.AnsweredBy == nil || *answered3.AnsweredBy != "client" {
		t.Fatalf("deny answer = %+v", answered3)
	}
	env.push(eventEnd(rt, 5))
	env.client.waitEvent(t, "run.settled")
	answers = env.fs.AnswerRequests()
	if len(answers) != 3 || answers[1].OptionID != "reject_once" || answers[2].OptionID != "reject_once" {
		t.Fatalf("answers = %+v", answers)
	}
}

func TestEngineRestartPendingAskRedelivered(t *testing.T) {
	env := newEngineEnv(t, nil)
	env.client.askCapable = true
	id := env.create()
	if _, rerr := env.prompt(env.client, id, "sub-1", "ask before restart"); rerr != nil {
		t.Fatal(rerr)
	}
	row := env.rowForLabel(env.spawnRequests()[0].Params["label"].(string))
	rt := stringFieldMap(row, "runtime_id")
	sessionID := stringFieldMap(row, "session_id")
	env.push(map[string]any{
		"event": "permission.request", "runtime_id": rt, "seq": 1,
		"request_id": "req-restart", "kind": "bash", "tool": "bash",
		"description": "pending across restart", "options": []any{
			map[string]any{"optionId": "allow_once", "kind": "allow"},
			map[string]any{"optionId": "reject_once", "kind": "reject"},
		},
	})
	asked := env.client.waitEvent(t, "permission.asked")
	if asked.AskID == nil {
		t.Fatal("first ask missing id")
	}
	askID := *asked.AskID
	env.fs.SetStatus(rt, map[string]any{
		"runtime_id": rt, "session_id": sessionID, "status": "running", "pending_permission": true,
		"permission": map[string]any{
			"request_id": "req-restart", "tool": "bash", "kind": "bash",
			"description": "pending across restart",
			"options": []any{
				map[string]any{"optionId": "allow_once", "kind": "allow"},
				map[string]any{"optionId": "reject_once", "kind": "reject"},
			},
		},
	})
	if err := env.mgr.Close(); err != nil {
		t.Fatal(err)
	}
	mgr2, err := NewManager(context.Background(), Options{
		StateRoot: env.root, Supervisor: env.sup, Clock: env.clock,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("reopen manager: %v", err)
	}
	t.Cleanup(func() { _ = mgr2.Close() })
	<-mgr2.recoveryDone
	env.mgr = mgr2
	client2 := newTestClient(true)
	env.client = client2
	if _, aerr := env.dispatch("session/attach", map[string]any{"session_id": id, "after_seq": 0}, client2); aerr != nil {
		t.Fatalf("attach after restart: %v", aerr)
	}
	client2.waitAsk(t, askID)
	client2.answer(t, askID, "allow", "")
	answered := client2.waitEvent(t, "permission.answered")
	if answered.AskID == nil || *answered.AskID != askID || answered.Decision == nil || *answered.Decision != "allow" {
		t.Fatalf("re-delivered ask answer = %+v", answered)
	}
}

func TestEngineLagResyncsFromFile(t *testing.T) {
	// The runtime's durable file holds the full stream; a forced subscription
	// overflow must resync every event without a gap.
	hold := make(chan struct{})
	var released atomic.Bool
	env := newEngineEnv(t, func(string) <-chan struct{} {
		if !released.Load() {
			return hold
		}
		return nil
	})
	id := env.create()
	runID, rerr := env.prompt(env.client, id, "sub-1", "lag")
	if rerr != nil {
		t.Fatal(rerr)
	}
	row := env.rowForLabel(env.spawnRequests()[0].Params["label"].(string))
	rt := stringFieldMap(row, "runtime_id")
	onEvent := stringFieldMap(row, "on_event")
	if onEvent == "" {
		t.Fatal("spawn on_event path missing")
	}
	const chunks = 300
	var events []map[string]any
	for i := 1; i <= chunks; i++ {
		events = append(events, eventChunk(rt, int64(i), fmt.Sprintf("c%03d ", i)))
	}
	events = append(events, eventEnd(rt, chunks+1))
	env.file(events...)
	actor := env.mgr.sessions[id]
	sub := actor.link.sub.sub
	env.push(events...)
	waitForCondition(t, "subscription lag", func() bool { return errors.Is(sub.Err(), avenor.ErrLagged) })
	released.Store(true)
	close(hold)
	settled := env.client.waitEvent(t, "run.settled")
	if settled.RunID != runID || *settled.Reason != "end_turn" {
		t.Fatalf("settled=%+v", settled)
	}
	checkFlood(t, env.client.events(), chunks)
}
func checkFlood(t *testing.T, events []Event, chunks int) {
	t.Helper()
	n := 0
	for i, ev := range events {
		if i > 0 && ev.Seq != events[i-1].Seq+1 {
			t.Fatalf("event seq gap: %d -> %d", events[i-1].Seq, ev.Seq)
		}
		if ev.Type == "message.delta" {
			n++
			if ev.Text == nil || *ev.Text != fmt.Sprintf("c%03d ", n) {
				t.Fatalf("delta %d: %v", n, ev.Text)
			}
		}
	}
	if n != chunks {
		t.Fatalf("deltas=%d want %d", n, chunks)
	}
}

func TestEngineSupervisorReplacementInterruptsAndRespawns(t *testing.T) {
	env := newEngineEnv(t, nil)
	id := env.create()
	runID, rerr := env.prompt(env.client, id, "sub-1", "before replacement")
	if rerr != nil {
		t.Fatal(rerr)
	}
	spawns := env.spawnRequests()
	row := env.rowForLabel(spawns[0].Params["label"].(string))
	rt := stringFieldMap(row, "runtime_id")
	backend := stringFieldMap(row, "session_id")
	// Replacement closes the subscription connection; the open run settles interrupted.
	env.fs.Restart()
	settled := env.client.waitEvent(t, "run.settled")
	if settled.RunID != runID || settled.Reason == nil || *settled.Reason != "interrupted" {
		t.Fatalf("replacement settle = %+v", settled)
	}
	if _, rerr := env.prompt(env.client, id, "sub-2", "after replacement"); rerr != nil {
		t.Fatalf("prompt after replacement: %v", rerr)
	}
	all := env.spawnRequests()
	if len(all) != 2 {
		t.Fatalf("spawns after replacement = %d, want 2", len(all))
	}
	if all[1].Params["session_id"] != backend {
		t.Fatalf("respawn session_id = %v, want %q", all[1].Params["session_id"], backend)
	}
	_ = rt
}

func TestEngineCreateAcceptsAvenorHarnessesAndRecordsHarness(t *testing.T) {
	env := newEngineEnv(t, nil)
	for _, name := range []string{HarnessAgy, HarnessClaude, HarnessCodex} {
		info, rerr := env.mgr.Create(context.Background(), CreateRequest{
			Harness: name, WorkingDir: env.workDir, ProjectID: "proj", Thinking: "high",
		}, env.client)
		if rerr != nil {
			t.Fatalf("Create %s: %v", name, rerr)
		}
		got, ok := env.mgr.SessionHarness(info.SessionID)
		if !ok || got != name {
			t.Fatalf("SessionHarness(%s) = %q, %v, want %s", info.SessionID, got, ok, name)
		}
	}
	_, rerr := env.mgr.Create(context.Background(), CreateRequest{
		Harness: "bogus", WorkingDir: env.workDir, ProjectID: "proj",
	}, env.client)
	if rerr == nil || rerr.DataCode != DataInvalidParams {
		t.Fatalf("unknown harness error = %+v, want invalid_params", rerr)
	}
	for _, want := range []string{HarnessAgy, HarnessClaude, HarnessCodex} {
		if !strings.Contains(rerr.Message, want) {
			t.Fatalf("unknown harness message = %q, want it to name %s", rerr.Message, want)
		}
	}
}
