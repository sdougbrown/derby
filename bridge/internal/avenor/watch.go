package avenor

import (
	"context"
	"strings"
	"sync"
	"time"
)

const (
	defaultDebounce      = 250 * time.Millisecond
	defaultWatchRetryMin = time.Second
	defaultWatchRetryMax = 30 * time.Second
)

// Watcher keeps one live control subscription per session supervisor and
// turns its lifecycle events into debounced notify calls.
type Watcher struct {
	socketsDir string
	debounce   time.Duration
	retryMin   time.Duration
	retryMax   time.Duration

	mu       sync.Mutex
	sessions map[string]*watchedSession
}

type watchedSession struct {
	watcher    *Watcher
	sessionID  string
	socketPath string
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}

	refs      int
	nextCBID  int
	callbacks map[int]func()

	timer *time.Timer
	armed bool

	toolMu  sync.Mutex
	current map[string]watchedTool
}

type watchedTool struct {
	callID string
	title  string
}

// NewWatcher returns a watcher that resolves session supervisors under
// socketsDir.
func NewWatcher(socketsDir string) *Watcher {
	return &Watcher{socketsDir: socketsDir}
}

func (w *Watcher) config() (debounce, retryMin, retryMax time.Duration) {
	debounce, retryMin, retryMax = w.debounce, w.retryMin, w.retryMax
	if debounce <= 0 {
		debounce = defaultDebounce
	}
	if retryMin <= 0 {
		retryMin = defaultWatchRetryMin
	}
	if retryMax < retryMin {
		retryMax = defaultWatchRetryMax
		if retryMax < retryMin {
			retryMax = retryMin
		}
	}
	return debounce, retryMin, retryMax
}

// Watch subscribes to sessionID's supervisor and calls notify after any
// lifecycle event settles for one debounce window. Callbacks registered by
// concurrent Watch calls share a single subscription. The returned cancel
// func unregisters this callback and closes the subscription once the last
// callback unregisters; it is safe to call more than once.
func (w *Watcher) Watch(sessionID string, notify func()) func() {
	w.mu.Lock()
	if w.sessions == nil {
		w.sessions = map[string]*watchedSession{}
	}
	ws := w.sessions[sessionID]
	if ws == nil {
		ctx, cancel := context.WithCancel(context.Background())
		ws = &watchedSession{
			watcher:    w,
			sessionID:  sessionID,
			socketPath: SupervisorSocket(w.socketsDir, "poo", sessionID),
			ctx:        ctx,
			cancel:     cancel,
			done:       make(chan struct{}),
			callbacks:  map[int]func(){},
			current:    map[string]watchedTool{},
		}
		w.sessions[sessionID] = ws
		go ws.run()
	}
	ws.refs++
	cbID := 0
	if notify != nil {
		ws.nextCBID++
		cbID = ws.nextCBID
		ws.callbacks[cbID] = notify
	}
	w.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			w.mu.Lock()
			ws.refs--
			delete(ws.callbacks, cbID)
			last := ws.refs <= 0
			if last {
				delete(w.sessions, sessionID)
			}
			w.mu.Unlock()
			if !last {
				return
			}
			ws.stop()
			<-ws.done
		})
	}
}

// CurrentTool reports the latest tool call title of runtimeID on sessionID
// that has no completing update yet, or "" when nothing is running or no
// watcher is live.
func (w *Watcher) CurrentTool(sessionID, runtimeID string) string {
	w.mu.Lock()
	ws := w.sessions[sessionID]
	w.mu.Unlock()
	if ws == nil {
		return ""
	}
	ws.toolMu.Lock()
	defer ws.toolMu.Unlock()
	return ws.current[runtimeID].title
}

func (ws *watchedSession) stop() {
	ws.cancel()
	ws.watcher.mu.Lock()
	if ws.timer != nil {
		ws.timer.Stop()
		ws.timer = nil
	}
	ws.armed = false
	ws.watcher.mu.Unlock()
}

func (ws *watchedSession) run() {
	defer close(ws.done)
	_, retryMin, retryMax := ws.watcher.config()
	backoff := retryMin
	for {
		if ws.ctx.Err() != nil {
			return
		}
		control, err := Dial(ws.ctx, ws.socketPath)
		if err != nil {
			if !ws.sleep(backoff) {
				return
			}
			backoff = nextBackoff(backoff, retryMax)
			continue
		}
		subscription, err := control.Subscribe(ws.ctx, "", false, 0, 0)
		if err != nil {
			_ = control.Close()
			if ws.ctx.Err() != nil {
				return
			}
			if !ws.sleep(backoff) {
				return
			}
			backoff = nextBackoff(backoff, retryMax)
			continue
		}
		backoff = retryMin
		ws.consume(subscription.Events())
		_ = control.Close()
		if ws.ctx.Err() != nil {
			return
		}
		if !ws.sleep(backoff) {
			return
		}
		backoff = nextBackoff(backoff, retryMax)
	}
}

func (ws *watchedSession) consume(events <-chan map[string]any) {
	for {
		select {
		case <-ws.ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			ws.onEvent(event)
		}
	}
}

func (ws *watchedSession) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ws.ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func nextBackoff(current, max time.Duration) time.Duration {
	next := current * 2
	if next > max {
		return max
	}
	return next
}

func (ws *watchedSession) onEvent(event map[string]any) {
	kind := stringField(event, "event")
	ws.trackTool(kind, event)
	if isLifecycleEvent(kind) {
		ws.scheduleNotify()
	}
}

// isLifecycleEvent reports the event kinds that can change what a run row
// shows. Any "runtime." prefix belongs here because runtime membership,
// status and phase all arrive under it.
func isLifecycleEvent(kind string) bool {
	switch kind {
	case "agent.status",
		"tool.call",
		"tool.call_update",
		"permission.request",
		"permission.resolved",
		"session.end",
		"subscriber.lagged":
		return true
	}
	return strings.HasPrefix(kind, "runtime.")
}

func (ws *watchedSession) trackTool(kind string, event map[string]any) {
	runtimeID := stringField(event, "runtime_id")
	if runtimeID == "" {
		runtimeID = stringField(event, "run_id")
	}
	if runtimeID == "" {
		return
	}
	callID := eventToolCallID(event)
	ws.toolMu.Lock()
	defer ws.toolMu.Unlock()
	switch kind {
	case "tool.call", "avenor.tool.start":
		title, _ := eventToolTitleKind(event)
		ws.current[runtimeID] = watchedTool{callID: callID, title: title}
	case "tool.call_update", "avenor.tool.end":
		current, ok := ws.current[runtimeID]
		if !ok {
			return
		}
		if callID != "" && current.callID != "" && callID != current.callID {
			return
		}
		if !isTerminalToolStatus(stringField(event, "status")) {
			return
		}
		delete(ws.current, runtimeID)
	case "session.end":
		delete(ws.current, runtimeID)
	}
}

func isTerminalToolStatus(status string) bool {
	switch strings.ToLower(status) {
	case "completed", "complete", "failed", "error", "cancelled", "canceled", "denied":
		return true
	}
	return false
}

// scheduleNotify arms the session's single debounce timer. Only the first
// lifecycle event in a window arms it, so a burst collapses to one call.
func (ws *watchedSession) scheduleNotify() {
	ws.watcher.mu.Lock()
	defer ws.watcher.mu.Unlock()
	if ws.armed {
		return
	}
	debounce, _, _ := ws.watcher.config()
	ws.armed = true
	ws.timer = time.AfterFunc(debounce, ws.fireNotify)
}

func (ws *watchedSession) fireNotify() {
	ws.watcher.mu.Lock()
	ws.armed = false
	ws.timer = nil
	callbacks := make([]func(), 0, len(ws.callbacks))
	for _, cb := range ws.callbacks {
		callbacks = append(callbacks, cb)
	}
	ws.watcher.mu.Unlock()

	if ws.ctx.Err() != nil {
		return
	}
	for _, cb := range callbacks {
		cb()
	}
}
