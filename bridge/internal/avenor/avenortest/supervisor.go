// Package avenortest provides a fake Avenor supervisor control socket so a
// caller outside package avenor can drive Derby's Avenor surface without a
// live supervisor.
package avenortest

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

type fakeConn struct {
	conn net.Conn
	mu   sync.Mutex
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

// Supervisor serves the ungated control methods (list, history, result,
// subscribe) over one NDJSON Unix socket, and pushes events to subscribers on
// demand.
type Supervisor struct {
	t        testing.TB
	path     string
	listener net.Listener

	mu          sync.Mutex
	rows        []map[string]any
	history     map[string][]map[string]any
	latestSeq   map[string]int64
	results     map[string]map[string]any
	conns       map[*fakeConn]struct{}
	subscribers map[*fakeConn]struct{}
	connClosed  chan *fakeConn
}

// NewAt listens on path and serves until the listener closes. An existing
// socket file at path is removed first, so a rerun in the same directory works.
func NewAt(t testing.TB, path string) *Supervisor {
	t.Helper()
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen %s: %v", path, err)
	}
	fs := &Supervisor{
		t:           t,
		path:        path,
		listener:    listener,
		history:     make(map[string][]map[string]any),
		latestSeq:   make(map[string]int64),
		results:     make(map[string]map[string]any),
		conns:       make(map[*fakeConn]struct{}),
		subscribers: make(map[*fakeConn]struct{}),
		connClosed:  make(chan *fakeConn, 16),
	}
	t.Cleanup(func() {
		_ = listener.Close()
	})
	go fs.acceptLoop()
	return fs
}

// Path reports the socket path the supervisor listens on.
func (fs *Supervisor) Path() string { return fs.path }

// SetRows replaces the rows the list method returns.
func (fs *Supervisor) SetRows(rows ...map[string]any) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.rows = rows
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

func (fs *Supervisor) acceptLoop() {
	for {
		conn, err := fs.listener.Accept()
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
		delete(fs.subscribers, fc)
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

	switch method {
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
		fs.mu.Lock()
		fs.subscribers[fc] = struct{}{}
		fs.mu.Unlock()
		success(map[string]any{"subscribed": true})
	default:
		failure(-32601, "method not found")
	}
}

// PushEvent sends one event notification to every subscribed connection.
func (fs *Supervisor) PushEvent(event map[string]any) {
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
			"params":  event,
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
