// Package avenortest provides a fake Avenor supervisor control socket so a
// caller outside package avenor can drive Derby's Avenor surface without a
// live supervisor.
package avenortest

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
)

type fakeConn struct {
	conn  net.Conn
	mu    sync.Mutex
	owner bool
}

func (c *fakeConn) setOwner(owner bool) {
	c.mu.Lock()
	c.owner = owner
	c.mu.Unlock()
}

func (c *fakeConn) isOwner() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.owner
}

func (c *fakeConn) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err = c.conn.Write(data)
	return err
}

// Supervisor serves an Avenor supervisor control socket, including the
// published owner record and authenticate_owner handshake, over one NDJSON
// Unix socket.
type Supervisor struct {
	deferCancel  bool
	failCancels  int
	beforeStatus func()
	t            testing.TB
	path         string
	listener     net.Listener

	mu             sync.Mutex
	capability     string
	secret         string
	authCalls      int
	nextRuntime    int
	rows           []map[string]any
	runtimes       map[string]map[string]any
	history        map[string][]map[string]any
	latestSeq      map[string]int64
	results        map[string]map[string]any
	subscribers    map[*fakeConn]subscriberState
	subChanged     chan struct{}
	subscribeReqs  []SubscribeRequest
	conns          map[*fakeConn]struct{}
	connClosed     chan *fakeConn
	spawnRequests  []SpawnRequest
	promptRequests []PromptRequest
	cancelRequests []string
	answerRequests []AnswerRequest
}

// SubscribeRequest records one subscribe call.
type SubscribeRequest struct {
	RuntimeID string
	Replay    bool
	Limit     int
	AfterSeq  int64
}

// SpawnRequest records one spawn or spawn_mcp call.
type SpawnRequest struct {
	Method string
	Params map[string]any
}

// PromptRequest records one prompt call.
type PromptRequest struct {
	RuntimeID string
	Text      string
	Mode      string
	RequestID string
}

// AnswerRequest records one answer_permission call.
type AnswerRequest struct {
	RuntimeID string
	RequestID string
	OptionID  string
}

type subscriberState struct {
	runtimeID string
	afterSeq  int64
}

func (s subscriberState) matches(event map[string]any) bool {
	if s.runtimeID != "" {
		if runtimeID, _ := event["runtime_id"].(string); runtimeID != "" && runtimeID != s.runtimeID {
			return false
		}
	}
	if seq := int64Field(event, "seq"); seq != 0 && seq <= s.afterSeq {
		return false
	}
	return true
}

// NewAt listens on path and serves until the listener closes. An existing
// socket file at path is removed first, so a rerun in the same directory works.
func NewAt(t testing.TB, path string) *Supervisor {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen %s: %v", path, err)
	}
	fs := &Supervisor{
		t:           t,
		path:        path,
		listener:    listener,
		capability:  randomHex(t, 16),
		secret:      randomHex(t, 32),
		runtimes:    make(map[string]map[string]any),
		history:     make(map[string][]map[string]any),
		latestSeq:   make(map[string]int64),
		results:     make(map[string]map[string]any),
		conns:       make(map[*fakeConn]struct{}),
		subscribers: make(map[*fakeConn]subscriberState),
		subChanged:  make(chan struct{}),
		connClosed:  make(chan *fakeConn, 16),
	}
	if err := fs.writeOwnerRecord(); err != nil {
		_ = listener.Close()
		t.Fatalf("write owner record for %s: %v", path, err)
	}
	t.Cleanup(func() {
		fs.mu.Lock()
		listener := fs.listener
		fs.listener = nil
		conns := make([]*fakeConn, 0, len(fs.conns))
		for fc := range fs.conns {
			conns = append(conns, fc)
		}
		fs.mu.Unlock()
		if listener != nil {
			_ = listener.Close()
		}
		for _, fc := range conns {
			_ = fc.conn.Close()
		}
	})
	go fs.acceptLoop(listener)
	return fs
}

func randomHex(t testing.TB, n int) string {
	t.Helper()
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("random hex: %v", err)
	}
	return hex.EncodeToString(buf)
}

type ownerRecord struct {
	Version        int            `json:"version"`
	Socket         string         `json:"socket"`
	SocketIdentity socketIdentity `json:"socket_identity"`
	CapabilityID   string         `json:"capability_id"`
	Secret         string         `json:"secret"`
	OwnerPID       int            `json:"owner_pid"`
}

type socketIdentity struct {
	Dev string `json:"dev"`
	Ino string `json:"ino"`
}

func (fs *Supervisor) writeOwnerRecord() error {
	info, err := os.Lstat(fs.path)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("unsupported stat type")
	}
	record := ownerRecord{
		Version: 1,
		Socket:  fs.path,
		SocketIdentity: socketIdentity{
			Dev: strconv.FormatUint(uint64(st.Dev), 10),
			Ino: strconv.FormatUint(st.Ino, 10),
		},
		CapabilityID: fs.capability,
		Secret:       fs.secret,
		OwnerPID:     os.Getpid(),
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	recordPath := fs.path + ".owner.json"
	_ = os.Remove(recordPath)
	return os.WriteFile(recordPath, data, 0o600)
}

// CapabilityID reports the generation the fake supervisor currently serves.
func (fs *Supervisor) CapabilityID() string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.capability
}

// AuthCalls reports how many authenticate_owner requests the fake received.
func (fs *Supervisor) AuthCalls() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.authCalls
}

// Restart simulates a supervisor replacement: existing connections close, the
// socket is rebound with a fresh identity and owner record, and a new
// capability_id is published.
func (fs *Supervisor) Restart() {
	fs.t.Helper()
	fs.mu.Lock()
	oldListener := fs.listener
	fs.listener = nil
	conns := make([]*fakeConn, 0, len(fs.conns))
	for fc := range fs.conns {
		conns = append(conns, fc)
	}
	fs.capability = randomHex(fs.t, 16)
	fs.secret = randomHex(fs.t, 32)
	fs.runtimes = make(map[string]map[string]any)
	fs.subscribers = make(map[*fakeConn]subscriberState)
	fs.mu.Unlock()
	if oldListener != nil {
		_ = oldListener.Close()
	}
	for _, fc := range conns {
		_ = fc.conn.Close()
	}
	_ = os.Remove(fs.path)
	_ = os.Remove(fs.path + ".owner.json")
	listener, err := net.Listen("unix", fs.path)
	if err != nil {
		fs.t.Fatalf("restart listen %s: %v", fs.path, err)
	}
	fs.mu.Lock()
	fs.listener = listener
	err = fs.writeOwnerRecord()
	fs.mu.Unlock()
	if err != nil {
		_ = listener.Close()
		fs.t.Fatalf("restart owner record %s: %v", fs.path, err)
	}
	go fs.acceptLoop(listener)
}

// Path reports the socket path the supervisor listens on.
func (fs *Supervisor) Path() string { return fs.path }

// SetRows replaces the rows the list method returns.
func (fs *Supervisor) SetRows(rows ...map[string]any) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.rows = rows
}

// SetStatus sets or replaces one runtime's status payload.
// DeferCancel leaves runtime status unchanged until the test supplies terminal evidence.
func (fs *Supervisor) DeferCancel() { fs.mu.Lock(); defer fs.mu.Unlock(); fs.deferCancel = true }

// FailCancels makes the next n cancel requests fail transiently without effect.
func (fs *Supervisor) FailCancels(n int) { fs.mu.Lock(); defer fs.mu.Unlock(); fs.failCancels = n }

func (fs *Supervisor) BeforeStatus(fn func()) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.beforeStatus = fn
}

func (fs *Supervisor) SetStatus(runtimeID string, status map[string]any) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.runtimes[runtimeID] = cloneMap(status)
}

// SpawnRequests returns a copy of the spawn and spawn_mcp requests seen.
func (fs *Supervisor) SpawnRequests() []SpawnRequest {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	out := make([]SpawnRequest, 0, len(fs.spawnRequests))
	for _, req := range fs.spawnRequests {
		out = append(out, SpawnRequest{Method: req.Method, Params: cloneMap(req.Params)})
	}
	return out
}

// SubscribeRequests returns a copy of the subscribe requests seen.
func (fs *Supervisor) SubscribeRequests() []SubscribeRequest {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return append([]SubscribeRequest(nil), fs.subscribeReqs...)
}

// WaitSubscriptionCount waits until at least want connections are subscribed.
func (fs *Supervisor) WaitSubscriptionCount(t testing.TB, want int) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		fs.mu.Lock()
		if len(fs.subscribers) >= want {
			fs.mu.Unlock()
			return
		}
		changed := fs.subChanged
		fs.mu.Unlock()
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %d subscriptions", want)
		}
	}
}

// WaitSubscribeRequests waits until at least want subscribe requests were seen.
func (fs *Supervisor) WaitSubscribeRequests(t testing.TB, want int) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		fs.mu.Lock()
		if len(fs.subscribeReqs) >= want {
			fs.mu.Unlock()
			return
		}
		changed := fs.subChanged
		fs.mu.Unlock()
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %d subscribe requests", want)
		}
	}
}

func (fs *Supervisor) signalSubscriptionChangeLocked() {
	if fs.subChanged != nil {
		close(fs.subChanged)
	}
	fs.subChanged = make(chan struct{})
}

// PromptRequests returns a copy of the prompt requests seen.
func (fs *Supervisor) PromptRequests() []PromptRequest {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return append([]PromptRequest(nil), fs.promptRequests...)
}

// CancelRequests returns a copy of the runtimes cancelled.
func (fs *Supervisor) CancelRequests() []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return append([]string(nil), fs.cancelRequests...)
}

// AnswerRequests returns a copy of the permission answers seen.
func (fs *Supervisor) AnswerRequests() []AnswerRequest {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return append([]AnswerRequest(nil), fs.answerRequests...)
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// SetHistory sets one runtime's history window and latest sequence.
func (fs *Supervisor) SetHistory(runtimeID string, events []map[string]any, latestSeq int64) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.history[runtimeID] = events
	fs.latestSeq[runtimeID] = latestSeq
}

// SetResult sets one runtime's result payload.
func (fs *Supervisor) SetResult(runtimeID string, result map[string]any) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.results[runtimeID] = result
}

func (fs *Supervisor) acceptLoop(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		fc := &fakeConn{conn: conn}
		fs.mu.Lock()
		fs.conns[fc] = struct{}{}
		fs.mu.Unlock()
		go fs.serve(fc)
	}
}

func (fs *Supervisor) serve(fc *fakeConn) {
	defer func() {
		_ = fc.conn.Close()
		fs.mu.Lock()
		delete(fs.conns, fc)
		if _, ok := fs.subscribers[fc]; ok {
			delete(fs.subscribers, fc)
			fs.signalSubscriptionChangeLocked()
		}
		fs.mu.Unlock()
		select {
		case fs.connClosed <- fc:
		default:
		}
	}()

	scanner := bufio.NewScanner(fc.conn)
	scanner.Buffer(make([]byte, 64*1024), 4<<20)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			continue
		}
		fs.handle(fc, req.ID, req.Method, req.Params)
	}
}

func (fs *Supervisor) handle(fc *fakeConn, id json.RawMessage, method string, params map[string]any) {
	success := func(result any) {
		_ = fc.writeJSON(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	failure := func(code int, message string) {
		_ = fc.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": code, "message": message},
		})
	}
	failureData := func(code int, message string, data any) {
		_ = fc.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": code, "message": message, "data": data},
		})
	}

	requireOwner := func() bool {
		if fc.isOwner() {
			return true
		}
		failure(-32010, "permission_denied")
		return false
	}

	switch method {
	case "authenticate_owner":
		fs.handleAuthenticateOwner(fc, params, success, failureData)
	case "spawn", "spawn_mcp":
		if !requireOwner() {
			return
		}
		runtimeID := ""
		sessionID := ""
		fs.mu.Lock()
		fs.spawnRequests = append(fs.spawnRequests, SpawnRequest{Method: method, Params: cloneMap(params)})
		fs.nextRuntime++
		n := fs.nextRuntime
		runtimeID = fmt.Sprintf("rt_%d", n)
		sessionID, _ = params["session_id"].(string)
		if sessionID == "" {
			sessionID = fmt.Sprintf("ses_%d", n)
		}
		status := map[string]any{
			"runtime_id": runtimeID,
			"session_id": sessionID,
			"label":      params["label"],
			"backend":    params["backend"],
			"model":      params["model"],
			"dir":        params["dir"],
			"on_event":   params["on_event"],
			"status":     "running",
		}
		fs.runtimes[runtimeID] = status
		fs.rows = append(fs.rows, cloneMap(status))
		fs.mu.Unlock()
		result := map[string]any{
			"runtime_id":    runtimeID,
			"session_id":    sessionID,
			"on_event":      params["on_event"],
			"sentinel_file": "",
			"backend":       params["backend"],
			"model":         params["model"],
		}
		if onEvent, _ := params["on_event"].(string); onEvent != "" {
			result["on_event"] = onEvent
		}
		success(result)
	case "prompt":
		if !requireOwner() {
			return
		}
		runtimeID, _ := params["runtime_id"].(string)
		text, _ := params["text"].(string)
		mode, _ := params["mode"].(string)
		requestID, _ := params["request_id"].(string)
		if runtimeID == "" || text == "" {
			failure(-32602, "invalid params")
			return
		}
		switch mode {
		case "", "follow-up", "steer", "interrupt":
		default:
			failure(-32602, "invalid params")
			return
		}
		fs.mu.Lock()
		status, found := fs.runtimes[runtimeID]
		ended := found && stringField(status, "status") == "ended"
		if found && !ended {
			fs.promptRequests = append(fs.promptRequests, PromptRequest{RuntimeID: runtimeID, Text: text, Mode: mode, RequestID: requestID})
		}
		fs.mu.Unlock()
		if !found {
			failure(-32000, fmt.Sprintf("runtime %q not found", runtimeID))
			return
		}
		if ended {
			failure(-32000, fmt.Sprintf("runtime %q has ended", runtimeID))
			return
		}
		success(map[string]any{"accepted": true})
	case "cancel":
		if !requireOwner() {
			return
		}
		runtimeID, _ := params["runtime_id"].(string)
		fs.mu.Lock()
		if fs.failCancels > 0 {
			fs.failCancels--
			fs.mu.Unlock()
			failure(-32000, "cancel temporarily unavailable")
			return
		}
		status, found := fs.runtimes[runtimeID]
		if found {
			if !fs.deferCancel {
				status["status"] = "ended"
				status["stop_reason"] = "cancelled"
			}
			fs.cancelRequests = append(fs.cancelRequests, runtimeID)
		}
		fs.mu.Unlock()
		if !found {
			failure(-32000, fmt.Sprintf("runtime %q not found", runtimeID))
			return
		}
		success(map[string]any{"ok": true})
	case "answer_permission":
		if !requireOwner() {
			return
		}
		runtimeID, _ := params["runtime_id"].(string)
		requestID, _ := params["request_id"].(string)
		optionID, _ := params["option_id"].(string)
		if runtimeID == "" || requestID == "" || optionID == "" {
			failure(-32602, "invalid params")
			return
		}
		fs.mu.Lock()
		_, found := fs.runtimes[runtimeID]
		if found {
			fs.answerRequests = append(fs.answerRequests, AnswerRequest{RuntimeID: runtimeID, RequestID: requestID, OptionID: optionID})
		}
		fs.mu.Unlock()
		if !found {
			failure(-32000, fmt.Sprintf("runtime %q not found", runtimeID))
			return
		}
		success(map[string]any{"accepted": true})
	case "status":
		fs.mu.Lock()
		fn := fs.beforeStatus
		fs.mu.Unlock()
		if fn != nil {
			fn()
		}
		runtimeID, _ := params["runtime_id"].(string)
		fs.mu.Lock()
		status, found := fs.runtimes[runtimeID]
		var out map[string]any
		if found {
			out = cloneMap(status)
		}
		fs.mu.Unlock()
		if runtimeID != "" && !found {
			failure(-32000, fmt.Sprintf("runtime %q not found", runtimeID))
			return
		}
		if out == nil {
			out = map[string]any{}
		}
		success(out)
	case "list":
		fs.mu.Lock()
		rows := append([]map[string]any{}, fs.rows...)
		fs.mu.Unlock()
		success(rows)
	case "history":
		runtimeID, _ := params["runtime_id"].(string)
		afterSeq := int64Param(params["after_seq"])
		limit := int(int64Param(params["limit"]))
		fs.mu.Lock()
		raw := fs.history[runtimeID]
		latest := fs.latestSeq[runtimeID]
		events := make([]map[string]any, 0, len(raw))
		for _, ev := range raw {
			if int64Field(ev, "seq") > afterSeq {
				events = append(events, ev)
			}
		}
		if latest == 0 && len(events) > 0 {
			latest = int64Field(events[len(events)-1], "seq")
		}
		fs.mu.Unlock()
		if limit <= 0 {
			limit = 64
		}
		if limit > 256 {
			limit = 256
		}
		if len(events) > limit {
			events = events[:limit]
		}
		success(map[string]any{
			"runtime_id": runtimeID,
			"events":     events,
			"latest_seq": latest,
		})
	case "result":
		runtimeID, _ := params["runtime_id"].(string)
		fs.mu.Lock()
		result := fs.results[runtimeID]
		if result == nil {
			result = map[string]any{}
		}
		fs.mu.Unlock()
		success(result)
	case "subscribe":
		runtimeID, _ := params["runtime_id"].(string)
		replay, _ := params["replay"].(bool)
		afterSeq := int64Param(params["after_seq"])
		limit := int(int64Param(params["limit"]))
		if runtimeID == "" && (replay || afterSeq > 0) {
			failure(-32602, "invalid params")
			return
		}
		fs.mu.Lock()
		fs.subscribeReqs = append(fs.subscribeReqs, SubscribeRequest{
			RuntimeID: runtimeID,
			Replay:    replay,
			Limit:     limit,
			AfterSeq:  afterSeq,
		})
		fs.subscribers[fc] = subscriberState{runtimeID: runtimeID, afterSeq: afterSeq}
		fs.signalSubscriptionChangeLocked()
		var replayEvents []map[string]any
		if replay {
			raw := fs.history[runtimeID]
			for _, ev := range raw {
				if int64Field(ev, "seq") > afterSeq {
					replayEvents = append(replayEvents, ev)
				}
			}
		}
		fs.mu.Unlock()
		if limit <= 0 {
			limit = 64
		}
		if limit > 256 {
			limit = 256
		}
		if len(replayEvents) > limit {
			replayEvents = replayEvents[len(replayEvents)-limit:]
		}
		success(map[string]any{"subscribed": true})
		for _, ev := range replayEvents {
			if err := fc.writeJSON(map[string]any{"jsonrpc": "2.0", "method": "event", "params": ev}); err != nil {
				break
			}
		}
	default:
		failure(-32601, "method not found")
	}
}

func (fs *Supervisor) handleAuthenticateOwner(fc *fakeConn, params map[string]any, success func(any), failureData func(int, string, any)) {
	fs.mu.Lock()
	fs.authCalls++
	capability, secret := fs.capability, fs.secret
	fs.mu.Unlock()
	version := int(int64Param(params["version"]))
	if version != 1 {
		fc.setOwner(false)
		failureData(-32012, "unsupported owner authentication", map[string]any{"version": 1, "reason": "version-" + strconv.Itoa(version)})
		return
	}
	capabilityID, _ := params["capability_id"].(string)
	presented, _ := params["secret"].(string)
	if capabilityID != capability || presented != secret {
		fc.setOwner(false)
		failureData(-32011, "unauthenticated", map[string]any{"version": 1, "reason": "capability-mismatch"})
		return
	}
	fc.setOwner(true)
	success(map[string]any{"version": 1, "authenticated": true, "capability_id": capability})
}

// PushEvent sends one event notification to every subscribed connection whose
// subscription matches it.
func (fs *Supervisor) PushEvent(event map[string]any) {
	fs.mu.Lock()
	subs := make([]*fakeConn, 0, len(fs.subscribers))
	states := make(map[*fakeConn]subscriberState, len(fs.subscribers))
	for fc, state := range fs.subscribers {
		subs = append(subs, fc)
		states[fc] = state
	}
	fs.mu.Unlock()
	for _, fc := range subs {
		if !states[fc].matches(event) {
			continue
		}
		_ = fc.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"method":  "event",
			"params":  event,
		})
	}
}

// Flood writes count events to every subscriber in one burst, enough to
// overflow a bounded client subscription buffer.
func (fs *Supervisor) Flood(runtimeID string, count int) {
	fs.mu.Lock()
	subs := make([]*fakeConn, 0, len(fs.subscribers))
	states := make(map[*fakeConn]subscriberState, len(fs.subscribers))
	for fc, state := range fs.subscribers {
		subs = append(subs, fc)
		states[fc] = state
	}
	fs.mu.Unlock()
	for _, fc := range subs {
		if runtimeID != "" && states[fc].runtimeID != "" && states[fc].runtimeID != runtimeID {
			continue
		}
		for i := 0; i < count; i++ {
			event := map[string]any{"event": "agent.message_chunk", "index": i}
			if runtimeID != "" {
				event["runtime_id"] = runtimeID
			}
			if err := fc.writeJSON(map[string]any{"jsonrpc": "2.0", "method": "event", "params": event}); err != nil {
				break
			}
		}
	}
}

// PushLagged sends Avenor's subscriber.lagged notification to every
// subscribed connection.
func (fs *Supervisor) PushLagged(dropped int) {
	fs.mu.Lock()
	subs := make([]*fakeConn, 0, len(fs.subscribers))
	for fc := range fs.subscribers {
		subs = append(subs, fc)
	}
	fs.mu.Unlock()
	for _, fc := range subs {
		_ = fc.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"method":  "event",
			"params":  map[string]any{"event": "subscriber.lagged", "dropped_count": dropped, "ts": time.Now().UnixMilli()},
		})
	}
}

// WaitConnClosed waits for any client connection to close.
func (fs *Supervisor) WaitConnClosed(timeout time.Duration) error {
	select {
	case <-fs.connClosed:
		return nil
	case <-time.After(timeout):
		return errors.New("timed out waiting for client connection to close")
	}
}

// SubscriptionCount reports how many connections subscribe.
func (fs *Supervisor) SubscriptionCount() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return len(fs.subscribers)
}

// ConnectionCount reports how many connections are open.
func (fs *Supervisor) ConnectionCount() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return len(fs.conns)
}

func int64Param(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		parsed, _ := n.Int64()
		return parsed
	default:
		return 0
	}
}

func int64Field(m map[string]any, key string) int64 {
	switch n := m[key].(type) {
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		parsed, _ := n.Int64()
		return parsed
	default:
		return 0
	}
}

func stringField(m map[string]any, key string) string {
	value, _ := m[key].(string)
	return value
}
