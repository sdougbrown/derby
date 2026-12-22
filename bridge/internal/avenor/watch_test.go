package avenor

import (
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fastWatcher(socketsDir string) *Watcher {
	return &Watcher{
		socketsDir: socketsDir,
		debounce:   40 * time.Millisecond,
		retryMin:   10 * time.Millisecond,
		retryMax:   40 * time.Millisecond,
	}
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestWatcherDebouncesAndCloses(t *testing.T) {
	socketsDir := shortSocketsDir(t)
	fs := avenortest.NewAt(t, SupervisorSocket(socketsDir, "poo", "ses_watch"))
	fs.SetRows(map[string]any{"runtime_id": "rt_1", "backend": "poo"})
	w := fastWatcher(socketsDir)

	var mu sync.Mutex
	calls := 0
	cancel := w.Watch("ses_watch", func() {
		mu.Lock()
		calls++
		mu.Unlock()
	})
	callCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}

	waitFor(t, "subscription", func() bool { return fs.SubscriptionCount() == 1 })

	for i := 0; i < 3; i++ {
		fs.PushEvent(map[string]any{
			"event":      "agent.message_chunk",
			"runtime_id": "rt_1",
			"seq":        i + 1,
			"content":    map[string]any{"text": "chatter"},
		})
	}
	time.Sleep(120 * time.Millisecond)
	if got := callCount(); got != 0 {
		t.Fatalf("notify calls after non-lifecycle events = %d, want 0", got)
	}

	for i := 0; i < 5; i++ {
		fs.PushEvent(map[string]any{
			"event":      "agent.status",
			"runtime_id": "rt_1",
			"seq":        i + 10,
			"phase":      "working",
		})
	}
	waitFor(t, "first notify", func() bool { return callCount() == 1 })
	time.Sleep(150 * time.Millisecond)
	if got := callCount(); got != 1 {
		t.Fatalf("notify calls after a burst = %d, want 1", got)
	}

	if got := w.CurrentTool("ses_watch", "rt_1"); got != "" {
		t.Fatalf("current tool before any tool call = %q, want empty", got)
	}
	fs.PushEvent(map[string]any{
		"event":      "tool.call",
		"runtime_id": "rt_1",
		"seq":        20,
		"toolCallId": "call_1",
		"title":      "go test ./...",
		"kind":       "execute",
	})
	waitFor(t, "current tool", func() bool { return w.CurrentTool("ses_watch", "rt_1") == "go test ./..." })

	fs.PushEvent(map[string]any{
		"event":      "tool.call_update",
		"runtime_id": "rt_1",
		"seq":        21,
		"toolCallId": "call_1",
		"status":     "completed",
	})
	waitFor(t, "cleared current tool", func() bool { return w.CurrentTool("ses_watch", "rt_1") == "" })

	before := callCount()
	cancel()
	if err := fs.WaitConnClosed(2 * time.Second); err != nil {
		t.Fatalf("cancel did not close the control connection: %v", err)
	}
	fs.PushEvent(map[string]any{"event": "agent.status", "runtime_id": "rt_1", "phase": "idle"})
	time.Sleep(120 * time.Millisecond)
	if got := callCount(); got != before {
		t.Fatalf("notify calls after cancel = %d, want %d", got, before)
	}
	if got := w.CurrentTool("ses_watch", "rt_1"); got != "" {
		t.Fatalf("current tool after cancel = %q, want empty", got)
	}
	cancel()
}

func TestWatcherSharesSubscription(t *testing.T) {
	socketsDir := shortSocketsDir(t)
	fs := avenortest.NewAt(t, SupervisorSocket(socketsDir, "poo", "ses_shared"))
	w := fastWatcher(socketsDir)

	var first, second int32
	cancelFirst := w.Watch("ses_shared", func() { atomic.AddInt32(&first, 1) })
	cancelSecond := w.Watch("ses_shared", func() { atomic.AddInt32(&second, 1) })

	waitFor(t, "shared subscription", func() bool { return fs.SubscriptionCount() == 1 })
	if got := fs.ConnectionCount(); got != 1 {
		t.Fatalf("control connections = %d, want 1", got)
	}

	fs.PushEvent(map[string]any{"event": "agent.status", "runtime_id": "rt_1", "phase": "working"})
	waitFor(t, "both notifies", func() bool {
		return atomic.LoadInt32(&first) >= 1 && atomic.LoadInt32(&second) >= 1
	})
	if got := fs.SubscriptionCount(); got != 1 {
		t.Fatalf("subscriptions after two watchers = %d, want 1", got)
	}

	cancelFirst()
	firstBefore := atomic.LoadInt32(&first)
	secondBefore := atomic.LoadInt32(&second)
	fs.PushEvent(map[string]any{"event": "tool.call", "runtime_id": "rt_1", "title": "go test", "seq": 9})
	waitFor(t, "remaining watcher notify", func() bool { return atomic.LoadInt32(&second) > secondBefore })
	time.Sleep(60 * time.Millisecond)
	if got := atomic.LoadInt32(&first); got != firstBefore {
		t.Fatalf("cancelled watcher notified %d extra times", got-firstBefore)
	}
	if got := fs.ConnectionCount(); got != 1 {
		t.Fatalf("control connections after one cancel = %d, want 1", got)
	}

	cancelSecond()
	if err := fs.WaitConnClosed(2 * time.Second); err != nil {
		t.Fatalf("last cancel did not close the control connection: %v", err)
	}
	if got := fs.ConnectionCount(); got != 0 {
		t.Fatalf("control connections after last cancel = %d, want 0", got)
	}
}

func TestWatcherReconnectsMissingSupervisor(t *testing.T) {
	socketsDir := shortSocketsDir(t)
	w := fastWatcher(socketsDir)

	var calls int32
	cancel := w.Watch("ses_late", func() { atomic.AddInt32(&calls, 1) })
	time.Sleep(30 * time.Millisecond)

	fs := avenortest.NewAt(t, SupervisorSocket(socketsDir, "poo", "ses_late"))
	waitFor(t, "reconnect subscription", func() bool { return fs.SubscriptionCount() == 1 })
	fs.PushEvent(map[string]any{"event": "agent.status", "runtime_id": "rt_1", "phase": "working"})
	waitFor(t, "notify after reconnect", func() bool { return atomic.LoadInt32(&calls) >= 1 })

	cancel()
	if err := fs.WaitConnClosed(2 * time.Second); err != nil {
		t.Fatalf("cancel did not close the reconnected control connection: %v", err)
	}
}

func TestRunsDecoratesCurrentTool(t *testing.T) {
	socketsDir := shortSocketsDir(t)
	fs := avenortest.NewAt(t, SupervisorSocket(socketsDir, "poo", "ses_decorate"))
	fs.SetRows(map[string]any{"runtime_id": "rt_1", "backend": "poo", "started_at": 1})

	result := RunsWithDecorator(t.Context(), socketsDir, "ses_decorate", func(run *Run) {
		if run.RuntimeID == "rt_1" {
			run.CurrentTool = "go test ./..."
		}
	})
	if result.Supervisor != "available" || len(result.Runs) != 1 {
		t.Fatalf("decorated runs = %+v", result)
	}
	if result.Runs[0].CurrentTool != "go test ./..." {
		t.Fatalf("current_tool = %q, want decorated value", result.Runs[0].CurrentTool)
	}
}

func TestWatchLagNotifiesAndResubscribes(t *testing.T) {
	socketsDir := shortSocketsDir(t)
	fs := avenortest.NewAt(t, SupervisorSocket(socketsDir, "poo", "ses_lag"))
	fs.SetRows(map[string]any{"runtime_id": "rt_1", "backend": "poo"})
	fs.SetHistory("rt_1", []map[string]any{
		{"event": "tool.call", "runtime_id": "rt_1", "seq": 2, "toolCallId": "call_2", "title": "after lag", "kind": "execute"},
	}, 2)
	w := fastWatcher(socketsDir)

	notifications := make(chan struct{}, 64)
	cancel := w.Watch("ses_lag", func() { notifications <- struct{}{} })
	t.Cleanup(cancel)
	fs.WaitSubscriptionCount(t, 1)

	waitTool := func(want, what string) {
		t.Helper()
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		for {
			got := w.CurrentTool("ses_lag", "rt_1")
			if got == want {
				return
			}
			select {
			case <-notifications:
			case <-deadline.C:
				t.Fatalf("timed out waiting for %s; current tool = %q, want %q", what, got, want)
			}
		}
	}
	waitNotify := func(what string) {
		t.Helper()
		select {
		case <-notifications:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %s notification", what)
		}
	}

	fs.PushEvent(map[string]any{
		"event": "tool.call", "runtime_id": "rt_1", "seq": 1,
		"toolCallId": "call_1", "title": "before lag", "kind": "execute",
	})
	waitTool("before lag", "initial tool")

	fs.PushLagged(1)
	waitNotify("lag refresh")
	waitTool("after lag", "replay after first lag")
	fs.WaitSubscribeRequests(t, 3)
	if reqs := fs.SubscribeRequests(); !hasReplayRequest(reqs, "rt_1", 1) {
		t.Fatalf("subscribe requests after first lag = %+v, want replay rt_1 after_seq 1", reqs)
	}

	fs.SetHistory("rt_1", []map[string]any{
		{"event": "agent.status", "runtime_id": "rt_1", "seq": 4, "phase": "idle"},
	}, 4)
	fs.PushEvent(map[string]any{
		"event": "tool.call", "runtime_id": "rt_1", "seq": 3,
		"toolCallId": "call_3", "title": "third", "kind": "execute",
	})
	waitTool("third", "tool after replay")

	fs.PushLagged(1)
	waitTool("", "stale state cleared after second lag")
	fs.WaitSubscribeRequests(t, 5)
	if reqs := fs.SubscribeRequests(); !hasReplayRequest(reqs, "rt_1", 3) {
		t.Fatalf("subscribe requests after second lag = %+v, want replay rt_1 after_seq 3", reqs)
	}
}

func hasReplayRequest(requests []avenortest.SubscribeRequest, runtimeID string, afterSeq int64) bool {
	for _, req := range requests {
		if req.RuntimeID == runtimeID && req.Replay && req.AfterSeq == afterSeq {
			return true
		}
	}
	return false
}
