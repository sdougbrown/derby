package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"github.com/sdougbrown/derby/bridge/internal/config"
)

// avenorSocketsDir returns a short temporary directory: a Unix socket path is
// bounded to about a hundred bytes.
func avenorSocketsDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dav")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func avenorExtension(cfg config.AvenorConfig) derbyExtension {
	return derbyExtension{avenor: newAvenorSurface(cfg)}
}

type avenorTestNotifier struct {
	mu      sync.Mutex
	methods []string
	changed chan avenorChangedParams
	fail    atomic.Bool
}

func newAvenorTestNotifier() *avenorTestNotifier {
	return &avenorTestNotifier{changed: make(chan avenorChangedParams, 8)}
}

func (n *avenorTestNotifier) Notify(method string, params any) error {
	if n.fail.Load() {
		return errors.New("connection closed")
	}
	n.mu.Lock()
	n.methods = append(n.methods, method)
	n.mu.Unlock()
	if changed, ok := params.(avenorChangedParams); ok {
		select {
		case n.changed <- changed:
		default:
		}
	}
	return nil
}

// avenorWatchCount reads the registration map the way the surface does, so a
// test does not race the watcher goroutine that drops a dead connection.
func avenorWatchCount(surface *avenorSurface) int {
	surface.mu.Lock()
	defer surface.mu.Unlock()
	return len(surface.watches)
}

func waitForAvenor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestAvenorRunsReturnsNestedTree(t *testing.T) {
	dir := avenorSocketsDir(t)
	root := avenortest.NewAt(t, avenor.SupervisorSocket(dir, "poo", "root-session"))
	child := avenortest.NewAt(t, avenor.SupervisorSocket(dir, "poo", "child-session"))
	root.SetRows(
		map[string]any{"runtime_id": "rt_parent", "backend": "poo", "session_id": "child-session",
			"label": "parent", "status": "running", "started_at": float64(100)},
		map[string]any{"runtime_id": "rt_solo", "label": "solo", "status": "ended", "started_at": float64(50)},
	)
	child.SetRows(
		map[string]any{"runtime_id": "rt_child", "label": "child", "status": "running", "started_at": float64(10)},
	)

	ext := avenorExtension(config.AvenorConfig{SocketsDir: dir})
	result, perr := ext.Dispatch(avenorRunsMethod, json.RawMessage(`{"session_id":"root-session"}`), nil)
	if perr != nil {
		t.Fatalf("runs: %+v", perr)
	}
	runs, ok := result.(avenor.RunsResult)
	if !ok {
		t.Fatalf("runs result = %T", result)
	}
	if runs.Supervisor != "available" || len(runs.Runs) != 2 {
		t.Fatalf("runs = %+v", runs)
	}
	byID := map[string]avenor.Run{}
	for _, run := range runs.Runs {
		byID[run.RuntimeID] = run
	}
	parent, ok := byID["rt_parent"]
	if !ok || len(parent.Children) != 1 {
		t.Fatalf("parent = %+v", parent)
	}
	if childRow := parent.Children[0]; childRow.RuntimeID != "rt_child" || childRow.Label != "child" {
		t.Fatalf("child = %+v", childRow)
	}
	if _, ok := byID["rt_solo"]; !ok {
		t.Fatalf("solo run missing from %+v", runs.Runs)
	}
}

func TestAvenorRunsWatchNotifiesThenDropsTheDeadConnection(t *testing.T) {
	dir := avenorSocketsDir(t)
	supervisor := avenortest.NewAt(t, avenor.SupervisorSocket(dir, "poo", "watch-session"))
	supervisor.SetRows(map[string]any{"runtime_id": "rt_1", "status": "running", "started_at": float64(1)})

	ext := avenorExtension(config.AvenorConfig{SocketsDir: dir})
	notifier := newAvenorTestNotifier()
	notify := notifier
	params := json.RawMessage(`{"session_id":"watch-session","watch":true}`)
	if _, perr := ext.Dispatch(avenorRunsMethod, params, notify); perr != nil {
		t.Fatalf("runs watch: %+v", perr)
	}
	waitForAvenor(t, "watcher subscription", func() bool { return supervisor.SubscriptionCount() == 1 })

	// A repeat watch on the same connection and session reuses the registration.
	if _, perr := ext.Dispatch(avenorRunsMethod, params, notify); perr != nil {
		t.Fatalf("repeat runs watch: %+v", perr)
	}
	if got := supervisor.SubscriptionCount(); got != 1 {
		t.Fatalf("subscriptions after repeat watch = %d, want 1", got)
	}
	if got := avenorWatchCount(ext.avenor); got != 1 {
		t.Fatalf("registrations = %d, want 1", got)
	}

	supervisor.PushEvent(map[string]any{"event": "agent.status", "runtime_id": "rt_1", "phase": "working"})
	select {
	case changed := <-notifier.changed:
		if changed.SessionID != "watch-session" {
			t.Fatalf("changed params = %+v", changed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no derby/avenor.changed notification")
	}

	notifier.fail.Store(true)
	supervisor.PushEvent(map[string]any{"event": "agent.status", "runtime_id": "rt_1", "phase": "idle"})
	waitForAvenor(t, "registration dropped", func() bool { return avenorWatchCount(ext.avenor) == 0 })
	waitForAvenor(t, "watch connection closed", func() bool {
		return supervisor.SubscriptionCount() == 0 && supervisor.ConnectionCount() == 0
	})
}

func TestAvenorRunEventsUnknownRuntimeIsNotFound(t *testing.T) {
	dir := avenorSocketsDir(t)
	supervisor := avenortest.NewAt(t, avenor.SupervisorSocket(dir, "poo", "events-session"))
	supervisor.SetRows(map[string]any{"runtime_id": "rt_known", "status": "running"})

	ext := avenorExtension(config.AvenorConfig{SocketsDir: dir})
	_, perr := ext.Dispatch(avenorRunEventsMethod,
		json.RawMessage(`{"session_id":"events-session","runtime_id":"rt_missing"}`), nil)
	if perr == nil || perr.Code != codeServerError || rpcDataCode(perr.Data) != "not_found" {
		t.Fatalf("run_events unknown runtime: %+v", perr)
	}
	if _, perr := ext.Dispatch(avenorRunEventsMethod, json.RawMessage(`{"session_id":"events-session"}`), nil); perr == nil || perr.Code != codeInvalidParams {
		t.Fatalf("run_events without runtime_id: %+v", perr)
	}
}

func TestAvenorGroupsWithoutHubIsUnavailable(t *testing.T) {
	ext := avenorExtension(config.AvenorConfig{SocketsDir: avenorSocketsDir(t)})
	for _, method := range []string{avenorGroupsMethod, avenorGroupReadMethod} {
		params := json.RawMessage(`{}`)
		if method == avenorGroupReadMethod {
			params = json.RawMessage(`{"group":"build"}`)
		}
		_, perr := ext.Dispatch(method, params, nil)
		if perr == nil || rpcDataCode(perr.Data) != avenorCodeUnavailable || perr.Code != codeServerError {
			t.Fatalf("%s without a hub: %+v", method, perr)
		}
		if perr.Message != avenorReasonHubNotConfigured {
			t.Fatalf("%s message = %q", method, perr.Message)
		}
	}
}

func TestAvenorGroupPostWithoutOperatorIsUnavailable(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"group":{}}`))
	}))
	defer srv.Close()

	ext := avenorExtension(config.AvenorConfig{BrokerURL: srv.URL})
	_, perr := ext.Dispatch(avenorGroupPostMethod,
		json.RawMessage(`{"group":"build","message":"hi"}`), nil)
	if perr == nil || rpcDataCode(perr.Data) != avenorCodeUnavailable || perr.Message != avenorReasonOperatorNotConfigured {
		t.Fatalf("group_post without an operator: %+v", perr)
	}
	if requests.Load() != 0 {
		t.Fatalf("hub requests = %d, want 0", requests.Load())
	}
}

func TestAvenorGroupUpdateConflictCarriesCurrentSummary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/groups/build/summary" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"version-conflict","current_version":3,` +
			`"current_summary":"pinned","summary_updated_by":"horse","summary_updated_at":1700}`))
	}))
	defer srv.Close()

	tokenFile := filepath.Join(t.TempDir(), "operator")
	if err := os.WriteFile(tokenFile, []byte("op-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ext := avenorExtension(config.AvenorConfig{BrokerURL: srv.URL, OperatorTokenFile: tokenFile})
	_, perr := ext.Dispatch(avenorGroupUpdateMethod,
		json.RawMessage(`{"group":"build","summary":"new","expected_version":2}`), nil)
	if perr == nil || rpcDataCode(perr.Data) != avenorCodeVersionConflict || perr.Code != codeServerError {
		t.Fatalf("group_update conflict: %+v", perr)
	}
	var conflict avenor.Conflict
	if err := json.Unmarshal([]byte(rpcDataDetail(perr.Data)), &conflict); err != nil {
		t.Fatalf("conflict detail %q: %v", rpcDataDetail(perr.Data), err)
	}
	if conflict.CurrentVersion != 3 || conflict.CurrentSummary != "pinned" ||
		conflict.SummaryUpdatedBy != "horse" || conflict.SummaryUpdatedAt != 1700 {
		t.Fatalf("conflict = %+v", conflict)
	}
}

func TestAvenorWorkflowsListsFixtureRoot(t *testing.T) {
	root := t.TempDir()
	writeAvenorWorkflow(t, root, "wf-new", "2026-12-02T12:00:00Z")
	writeAvenorWorkflow(t, root, "wf-old", "2026-12-01T12:00:00Z")

	ext := avenorExtension(config.AvenorConfig{WorkflowRoot: root})
	result, perr := ext.Dispatch(avenorWorkflowsMethod, json.RawMessage(`{}`), nil)
	if perr != nil {
		t.Fatalf("workflows: %+v", perr)
	}
	list, ok := result.(avenor.WorkflowList)
	if !ok {
		t.Fatalf("workflows result = %T", result)
	}
	if !list.Available || len(list.Workflows) != 2 || list.Workflows[0].WorkflowID != "wf-new" {
		t.Fatalf("workflows = %+v", list)
	}

	if _, perr := ext.Dispatch(avenorWorkflowInspect, json.RawMessage(`{"workflow_id":"missing"}`), nil); perr == nil || rpcDataCode(perr.Data) != "not_found" {
		t.Fatalf("inspect unknown workflow: %+v", perr)
	}
	if _, perr := ext.Dispatch(avenorWorkflowInspect, json.RawMessage(`{"workflow_id":"../escape"}`), nil); perr == nil || perr.Code != codeInvalidParams {
		t.Fatalf("inspect unsafe workflow: %+v", perr)
	}
}

func writeAvenorWorkflow(t *testing.T, root, id, updatedAt string) {
	t.Helper()
	dir := filepath.Join(root, "instances", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	snapshot := map[string]any{"instance": map[string]any{
		"workflow_id":      id,
		"instance_id":      id,
		"template_id":      "nightly",
		"template_version": "3",
		"revision":         1,
		"status":           "active",
		"created_at":       "2026-12-01T09:00:00Z",
		"updated_at":       updatedAt,
		"activations":      []map[string]any{{"node_id": "start", "status": "satisfied"}},
	}}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workflow.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAvenorStatusReportsConfiguredAndLiveState(t *testing.T) {
	dir := avenorSocketsDir(t)
	avenortest.NewAt(t, avenor.SupervisorSocket(dir, "poo", "status-session"))
	root := t.TempDir()
	writeAvenorWorkflow(t, root, "wf_01", "2026-12-02T12:00:00Z")

	ext := avenorExtension(config.AvenorConfig{SocketsDir: dir, WorkflowRoot: root})
	result, perr := ext.Dispatch(avenorStatusMethod, json.RawMessage(`{}`), nil)
	if perr != nil {
		t.Fatalf("status: %+v", perr)
	}
	view, ok := result.(avenorStatusView)
	if !ok {
		t.Fatalf("status result = %T", result)
	}
	if view.Local.SocketsDir != dir || view.Local.Supervisors != 1 {
		t.Fatalf("local = %+v", view.Local)
	}
	if view.Hub.Configured || view.Hub.Reachable {
		t.Fatalf("hub = %+v", view.Hub)
	}
	if view.Operator.Configured {
		t.Fatalf("operator = %+v", view.Operator)
	}
	if !view.Workflows.Available || view.Workflows.Root != root {
		t.Fatalf("workflows = %+v", view.Workflows)
	}
}

func TestAvenorConversationsFallsBackToLocalSupervisors(t *testing.T) {
	dir := avenorSocketsDir(t)
	supervisor := avenortest.NewAt(t, avenor.SupervisorSocket(dir, "poo", "local-session"))
	supervisor.SetRows(map[string]any{"runtime_id": "rt_1", "session_id": "local-session",
		"label": "local", "status": "running", "started_at": float64(10)})

	ext := avenorExtension(config.AvenorConfig{SocketsDir: dir})
	result, perr := ext.Dispatch(avenorConversationsMethod, json.RawMessage(`{}`), nil)
	if perr != nil {
		t.Fatalf("conversations: %+v", perr)
	}
	view, ok := result.(avenorConversationsView)
	if !ok {
		t.Fatalf("conversations result = %T", result)
	}
	if view.Source != "local" || len(view.Conversations) != 1 ||
		view.Conversations[0].ConversationID != "local-session" {
		t.Fatalf("local conversations = %+v", view)
	}

	unreachable := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	unreachableURL := unreachable.URL
	unreachable.Close()
	ext = avenorExtension(config.AvenorConfig{SocketsDir: dir, BrokerURL: unreachableURL})
	result, perr = ext.Dispatch(avenorConversationsMethod, json.RawMessage(`{}`), nil)
	if perr != nil {
		t.Fatalf("conversations with a dead hub: %+v", perr)
	}
	view, ok = result.(avenorConversationsView)
	if !ok || view.Source != "local" || view.HubError == "" || len(view.Conversations) != 1 {
		t.Fatalf("dead hub fallback = %+v", view)
	}
}
func TestProxyAvenorWatchRemovedOnClose(t *testing.T) {
	dir := avenorSocketsDir(t)
	supervisor := avenortest.NewAt(t, avenor.SupervisorSocket(dir, "poo", "close-watch"))
	supervisor.SetRows(map[string]any{"runtime_id": "rt_1", "status": "running", "started_at": float64(1)})

	ext := avenorExtension(config.AvenorConfig{SocketsDir: dir})
	up := newFakeUpstream()
	p := newProxy(up, ext, "test-version")
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"test","version":"1"},"protocol_versions":[1]}}`)
	initRequest := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, initRequest["id"], fakeInitializeResult))
	initReply := decodeTestFrame(t, readWSFrame(t, ws))
	if initReply.Error != nil || string(initReply.ID) != `"init"` {
		t.Fatalf("initialize reply = %+v", initReply)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"w1","method":"derby/avenor.runs","params":{"session_id":"close-watch","watch":true}}`)
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error != nil || string(reply.ID) != `"w1"` {
		t.Fatalf("runs watch reply = %+v", reply)
	}
	waitForAvenor(t, "watch registered", func() bool { return avenorWatchCount(ext.avenor) == 1 })
	waitForAvenor(t, "watcher subscription", func() bool { return supervisor.SubscriptionCount() == 1 })

	_ = ws.CloseNow()
	awaitClosed(t, conn)
	waitForAvenor(t, "watch removed", func() bool { return avenorWatchCount(ext.avenor) == 0 })
	waitForAvenor(t, "watcher subscription closed", func() bool { return supervisor.SubscriptionCount() == 0 })
}
