package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const testProxyWait = 5 * time.Second

type fakeUpstream struct {
	mu      sync.Mutex
	dialErr error
	dialed  chan *fakeUpstreamConn
}

func newFakeUpstream() *fakeUpstream {
	return &fakeUpstream{dialed: make(chan *fakeUpstreamConn, 4)}
}

func (f *fakeUpstream) Dial(ctx context.Context) (upstreamConn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	err := f.dialErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	conn := &fakeUpstreamConn{
		wrote:   make(chan []byte, 128),
		toProxy: make(chan []byte, 128),
		closed:  make(chan struct{}),
	}
	f.dialed <- conn
	return conn, nil
}

func awaitFakeConn(t *testing.T, f *fakeUpstream) *fakeUpstreamConn {
	t.Helper()
	timer := time.NewTimer(testProxyWait)
	defer timer.Stop()
	select {
	case conn := <-f.dialed:
		return conn
	case <-timer.C:
		t.Fatal("timed out waiting for upstream dial")
		return nil
	}
}

type fakeUpstreamConn struct {
	wrote     chan []byte
	toProxy   chan []byte
	closed    chan struct{}
	closeOnce sync.Once

	mu      sync.Mutex
	history [][]byte
}

func (c *fakeUpstreamConn) WriteLine(ctx context.Context, line []byte) error {
	line = append([]byte(nil), line...)
	c.mu.Lock()
	c.history = append(c.history, line)
	c.mu.Unlock()
	select {
	case c.wrote <- line:
		return nil
	case <-c.closed:
		return io.ErrClosedPipe
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *fakeUpstreamConn) ReadLine(ctx context.Context) ([]byte, error) {
	select {
	case line := <-c.toProxy:
		return line, nil
	case <-c.closed:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *fakeUpstreamConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

func (c *fakeUpstreamConn) send(t *testing.T, line string) {
	t.Helper()
	timer := time.NewTimer(testProxyWait)
	defer timer.Stop()
	select {
	case c.toProxy <- []byte(line):
	case <-c.closed:
		t.Fatal("upstream closed before send")
	case <-timer.C:
		t.Fatal("timed out sending upstream line")
	}
}

func (c *fakeUpstreamConn) written() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][]byte, len(c.history))
	for i, line := range c.history {
		out[i] = append([]byte(nil), line...)
	}
	return out
}

func awaitUpstreamWrite(t *testing.T, c *fakeUpstreamConn) []byte {
	t.Helper()
	timer := time.NewTimer(testProxyWait)
	defer timer.Stop()
	select {
	case line := <-c.wrote:
		return line
	case <-timer.C:
		t.Fatal("timed out waiting for upstream write")
		return nil
	}
}

func awaitClosed(t *testing.T, c *fakeUpstreamConn) {
	t.Helper()
	timer := time.NewTimer(testProxyWait)
	defer timer.Stop()
	select {
	case <-c.closed:
	case <-timer.C:
		t.Fatal("timed out waiting for upstream close")
	}
}

func startTestProxy(t *testing.T, p *proxy) (*websocket.Conn, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = p.serveConn(ctx, ws)
	}))
	t.Cleanup(srv.Close)
	dialCtx, dialCancel := context.WithTimeout(ctx, testProxyWait)
	defer dialCancel()
	ws, _, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial proxy websocket: %v", err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return ws, cancel
}

func writeWSFrame(t *testing.T, ws *websocket.Conn, message string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testProxyWait)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(message)); err != nil {
		t.Fatalf("write websocket frame: %v", err)
	}
}

func readWSFrame(t *testing.T, ws *websocket.Conn) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testProxyWait)
	defer cancel()
	kind, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read websocket frame: %v", err)
	}
	if kind != websocket.MessageText {
		t.Fatalf("websocket frame kind = %v, want text", kind)
	}
	return data
}

type testFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

func decodeTestFrame(t *testing.T, data []byte) testFrame {
	t.Helper()
	var frame testFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("decode frame %s: %v", data, err)
	}
	return frame
}

func decodeRawMap(t *testing.T, data []byte) map[string]json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("decode object %s: %v", data, err)
	}
	return fields
}

const fakeInitializeResult = `{"protocol_version":1,"build":{"name":"poo","version":"v0.34.1","poo_version":"v0.34.1"},"profiles":[],"default_profile":"base","models":{},"capabilities":{"decider":false,"compaction":true,"feeds":true,"jobs":true,"history_origin":true,"attachment_refs":false}}`

type fakeProxyExtension struct {
	dispatch func(method string, raw json.RawMessage, notify notifier) (any, *rpcError)
}

func (f fakeProxyExtension) Dispatch(method string, raw json.RawMessage, notify notifier) (any, *rpcError) {
	if f.dispatch != nil {
		return f.dispatch(method, raw, notify)
	}
	return map[string]any{"ok": true}, nil
}

func (f fakeProxyExtension) Capabilities() map[string]any { return map[string]any{} }

func TestPooUpstreamRejectsForeignPeer(t *testing.T) {
	dir, err := os.MkdirTemp("", "derby-poopeer-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	readErr := make(chan error, 1)
	go func() {
		conn, err := ln.AcceptUnix()
		if err != nil {
			readErr <- err
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(testProxyWait))
		buf := make([]byte, 1)
		n, err := conn.Read(buf)
		if n != 0 {
			readErr <- fmt.Errorf("foreign peer received %d bytes before close", n)
			return
		}
		readErr <- err
	}()
	foreign := uint32(os.Geteuid()) + 1
	up := unixUpstream{
		path: socket,
		peerUID: func(*net.UnixConn) (uint32, error) {
			return foreign, nil
		},
	}
	_, err = up.Dial(t.Context())
	if err == nil || !errors.Is(err, errPooSocketForeign) || !strings.Contains(err.Error(), "poo server socket is owned by another user") {
		t.Fatalf("foreign peer dial error = %v, want foreign socket refusal", err)
	}
	select {
	case err := <-readErr:
		if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
			t.Fatalf("listener read after mismatch = %v, want close without data", err)
		}
	case <-time.After(testProxyWait):
		t.Fatal("foreign peer connection was not closed")
	}

	up.peerUID = func(*net.UnixConn) (uint32, error) { return uint32(os.Geteuid()), nil }
	conn, err := up.Dial(t.Context())
	if err != nil {
		t.Fatalf("same-uid dial: %v", err)
	}
	_ = conn.Close()
}

func TestProxyCompactsMultilineFrame(t *testing.T) {
	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	pretty := `{
  "jsonrpc": "2.0",
  "id": "call-1",
  "method": "session/list",
  "params": {
    "live_only": true
  }
}`
	writeWSFrame(t, ws, pretty)

	line := awaitUpstreamWrite(t, conn)
	want := `{"jsonrpc":"2.0","id":"c1-1","method":"session/list","params":{"live_only":true}}`
	if string(line) != want {
		t.Fatalf("compact upstream line = %s, want %s", line, want)
	}
	if bytes.ContainsAny(line, "\r\n") {
		t.Fatalf("upstream line contains a newline: %q", line)
	}
}

func TestProxyPermissionAskWhileCallPending(t *testing.T) {
	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":1,"method":"run/prompt","params":{"session_id":"s","text":"hi"}}`)
	pending := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	var pendingKey string
	if err := json.Unmarshal(pending["id"], &pendingKey); err != nil || !strings.HasPrefix(pendingKey, "c1-") || string(pending["method"]) != `"run/prompt"` {
		t.Fatalf("pending call upstream = %v", pending)
	}

	conn.send(t, `{"jsonrpc":"2.0","id":77,"method":"permission/ask","params":{"ask_id":"a1","tool":"bash","summary":"run tests"}}`)
	askFrame := readWSFrame(t, ws)
	ask := decodeTestFrame(t, askFrame)
	if ask.Method != "permission/ask" {
		t.Fatalf("client frame = %s, want permission/ask", askFrame)
	}
	var minted string
	if err := json.Unmarshal(ask.ID, &minted); err != nil {
		t.Fatalf("ask id %s is not a proxy-minted string: %v", ask.ID, err)
	}
	if !strings.HasPrefix(minted, "u1-") || minted == "77" {
		t.Fatalf("ask id = %q, want a minted u<conn>-<n> string", minted)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":`+string(ask.ID)+`,"result":{"decision":"allow"}}`)
	answer := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	if string(answer["id"]) != `77` || string(answer["result"]) != `{"decision":"allow"}` {
		t.Fatalf("mapped answer upstream = %v", answer)
	}

	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"run_id":"r1"}}`, pending["id"]))
	done := decodeTestFrame(t, readWSFrame(t, ws))
	if string(done.ID) != `1` || string(done.Result) != `{"run_id":"r1"}` || done.Error != nil {
		t.Fatalf("pending call response = %+v", done)
	}
}

func TestProxyPreservesRequestIDTypes(t *testing.T) {
	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	for _, id := range []string{`"abc"`, `123`, `9007199254740993`, `1e3`} {
		writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":`+id+`,"method":"session/get","params":{"session_id":"s"}}`)
		request := decodeRawMap(t, awaitUpstreamWrite(t, conn))
		var minted string
		if err := json.Unmarshal(request["id"], &minted); err != nil || !strings.HasPrefix(minted, "c1-") {
			t.Fatalf("upstream request id = %s, want a proxy-minted c1-* string", request["id"])
		}
		conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"ok":true}}`, request["id"]))
		reply := decodeTestFrame(t, readWSFrame(t, ws))
		if string(reply.ID) != id {
			t.Fatalf("client reply id = %s, want %s", reply.ID, id)
		}
		if string(reply.Result) != `{"ok":true}` {
			t.Fatalf("client reply result = %s", reply.Result)
		}
	}
}

func TestProxyRefusesBatchAndBinary(t *testing.T) {
	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	writeWSFrame(t, ws, `[{"jsonrpc":"2.0","id":1,"method":"session/list"}]`)
	batchReply := decodeTestFrame(t, readWSFrame(t, ws))
	if batchReply.Error == nil || batchReply.Error.Code != codeInvalidRequest || rpcDataCode(batchReply.Error.Data) != dataInvalidRequest {
		t.Fatalf("batch reply = %+v", batchReply)
	}
	if string(batchReply.ID) != "null" {
		t.Fatalf("batch reply id = %s, want null", batchReply.ID)
	}
	if writes := conn.written(); len(writes) != 0 {
		t.Fatalf("batch reached upstream: %q", writes)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"usable","method":"session/list","params":{}}`)
	forwarded := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	var forwardedKey string
	if err := json.Unmarshal(forwarded["id"], &forwardedKey); err != nil || !strings.HasPrefix(forwardedKey, "c1-") {
		t.Fatalf("forwarded id = %s, want a proxy-minted c1-* string", forwarded["id"])
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"sessions":[]}}`, forwarded["id"]))
	usable := decodeTestFrame(t, readWSFrame(t, ws))
	if usable.Error != nil || string(usable.ID) != `"usable"` || string(usable.Result) != `{"sessions":[]}` {
		t.Fatalf("usable reply = %+v", usable)
	}

	ctx, cancel := context.WithTimeout(context.Background(), testProxyWait)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageBinary, []byte(`{"jsonrpc":"2.0","id":9,"method":"session/list"}`)); err != nil {
		t.Fatalf("write binary frame: %v", err)
	}
	awaitClosed(t, conn)
	readCtx, readCancel := context.WithTimeout(context.Background(), testProxyWait)
	defer readCancel()
	if _, _, err := ws.Read(readCtx); err == nil {
		t.Fatal("binary frame left the websocket usable")
	}
	if writes := conn.written(); len(writes) != 1 {
		t.Fatalf("binary frame wrote upstream: %q", writes)
	}
}

func TestProxyGatesDerbyMethodsUntilInitialize(t *testing.T) {
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	ext := derbyExtension{bindings: bindings}
	up := newFakeUpstream()
	p := newProxy(up, ext, "test-version")
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	localCall := `{"jsonrpc":"2.0","id":"pre","method":"derby/conversations.bindings","params":{"session_ids":[]}}`
	writeWSFrame(t, ws, localCall)
	before := decodeTestFrame(t, readWSFrame(t, ws))
	if before.Error == nil || before.Error.Code != codeNotInitialized || rpcDataCode(before.Error.Data) != dataNotInitialized {
		t.Fatalf("pre-initialize local reply = %+v", before)
	}
	if string(before.ID) != `"pre"` {
		t.Fatalf("pre-initialize reply id = %s", before.ID)
	}
	if writes := conn.written(); len(writes) != 0 {
		t.Fatalf("gated local method reached upstream: %q", writes)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"test","version":"1"},"protocol_versions":[1]}}`)
	initRequest := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	var initKey string
	if err := json.Unmarshal(initRequest["id"], &initKey); err != nil || !strings.HasPrefix(initKey, "c1-") || string(initRequest["method"]) != `"poo/initialize"` {
		t.Fatalf("initialize upstream = %v", initRequest)
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, initRequest["id"], fakeInitializeResult))
	initReply := decodeTestFrame(t, readWSFrame(t, ws))
	if initReply.Error != nil || string(initReply.ID) != `"init"` {
		t.Fatalf("initialize reply = %+v", initReply)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"post","method":"derby/conversations.bindings","params":{"session_ids":[]}}`)
	after := decodeTestFrame(t, readWSFrame(t, ws))
	if after.Error != nil {
		t.Fatalf("post-initialize local reply error = %+v", after.Error)
	}
	if string(after.Result) != `{"bindings":[]}` || string(after.ID) != `"post"` {
		t.Fatalf("post-initialize local reply = %+v", after)
	}
}

func TestProxyInitializeMergesDerby(t *testing.T) {
	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"test","version":"1"},"protocol_versions":[1]}}`)
	initRequest := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, initRequest["id"], fakeInitializeResult))

	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error != nil || string(reply.ID) != `"init"` {
		t.Fatalf("initialize reply = %+v", reply)
	}
	result := decodeRawMap(t, reply.Result)
	if _, ok := result["methods"]; ok {
		t.Fatalf("initialize result advertises methods: %s", result["methods"])
	}
	wantKeys := map[string]bool{
		"protocol_version": true,
		"build":            true,
		"profiles":         true,
		"default_profile":  true,
		"models":           true,
		"capabilities":     true,
	}
	if len(result) != len(wantKeys) {
		t.Fatalf("initialize result keys = %v, want %v", result, wantKeys)
	}
	for key := range wantKeys {
		if _, ok := result[key]; !ok {
			t.Fatalf("initialize result missing %q: %v", key, result)
		}
	}
	var generated struct {
		ProtocolVersion int `json:"protocol_version"`
		Build           struct {
			Name       string `json:"name"`
			Version    string `json:"version"`
			PooVersion string `json:"poo_version"`
		} `json:"build"`
	}
	if err := json.Unmarshal(reply.Result, &generated); err != nil {
		t.Fatalf("initialize result does not decode into the expected shape: %v", err)
	}
	if generated.ProtocolVersion != 1 || generated.Build.Name != "derbyd" || generated.Build.Version != "test-version" || generated.Build.PooVersion != "v0.34.1" {
		t.Fatalf("decoded initialize result = %+v", generated)
	}

	var build struct {
		Name       string `json:"name"`
		Version    string `json:"version"`
		PooVersion string `json:"poo_version"`
	}
	if err := json.Unmarshal(result["build"], &build); err != nil {
		t.Fatalf("decode build %s: %v", result["build"], err)
	}
	if build.Name != "derbyd" || build.Version != "test-version" || build.PooVersion != "v0.34.1" {
		t.Fatalf("build = %+v", build)
	}

	capabilities := decodeRawMap(t, result["capabilities"])
	if string(capabilities["attachment_refs"]) != "true" {
		t.Fatalf("attachment_refs = %s, want true", capabilities["attachment_refs"])
	}
	if string(capabilities["compaction"]) != "true" || string(capabilities["jobs"]) != "true" {
		t.Fatalf("upstream capabilities were not preserved: %v", capabilities)
	}
	var derbyCapability struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(capabilities["derby"], &derbyCapability); err != nil || derbyCapability.Version != 1 {
		t.Fatalf("capabilities.derby = %s, %v", capabilities["derby"], err)
	}

	t.Run("upstream error passes through", func(t *testing.T) {
		up := newFakeUpstream()
		p := newProxy(up, derbyExtension{}, "test-version")
		ws, _ := startTestProxy(t, p)
		conn := awaitFakeConn(t, up)

		writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"test","version":"1"},"protocol_versions":[1]}}`)
		initRequest := decodeRawMap(t, awaitUpstreamWrite(t, conn))
		conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32001,"message":"unsupported","data":{"code":"protocol_version_unsupported","detail":"unsupported"}}}`, initRequest["id"]))

		reply := decodeTestFrame(t, readWSFrame(t, ws))
		if reply.Error == nil || reply.Error.Code != -32001 || rpcDataCode(reply.Error.Data) != "protocol_version_unsupported" || reply.Error.Message != "unsupported" {
			t.Fatalf("upstream initialize error = %+v", reply)
		}

		writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"local","method":"derby/conversations.bindings","params":{"session_ids":[]}}`)
		gated := decodeTestFrame(t, readWSFrame(t, ws))
		if gated.Error == nil || gated.Error.Code != codeNotInitialized || rpcDataCode(gated.Error.Data) != dataNotInitialized {
			t.Fatalf("local method after failed initialize = %+v", gated)
		}
	})
}

func TestProxyDisconnectClosesUpstreamWithoutSessionClose(t *testing.T) {
	assertNoSessionClose := func(t *testing.T, conn *fakeUpstreamConn) {
		t.Helper()
		for _, line := range conn.written() {
			var frame struct {
				Method string `json:"method"`
			}
			if json.Unmarshal(line, &frame) == nil && frame.Method == "session/close" {
				t.Fatalf("proxy sent session/close on disconnect: %s", line)
			}
		}
	}

	t.Run("websocket close", func(t *testing.T) {
		up := newFakeUpstream()
		p := newProxy(up, derbyExtension{}, "test-version")
		ws, _ := startTestProxy(t, p)
		conn := awaitFakeConn(t, up)

		writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":1,"method":"session/list","params":{}}`)
		_ = awaitUpstreamWrite(t, conn)
		_ = ws.CloseNow()
		awaitClosed(t, conn)
		assertNoSessionClose(t, conn)
	})

	t.Run("context cancel", func(t *testing.T) {
		up := newFakeUpstream()
		p := newProxy(up, derbyExtension{}, "test-version")
		ws, cancel := startTestProxy(t, p)
		conn := awaitFakeConn(t, up)

		writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":1,"method":"session/list","params":{}}`)
		_ = awaitUpstreamWrite(t, conn)
		cancel()
		awaitClosed(t, conn)
		assertNoSessionClose(t, conn)
	})
}

func TestProxyDialFailureClosesWithUnavailable(t *testing.T) {
	up := newFakeUpstream()
	up.dialErr = errors.New("dial unix /private/secret/poo.sock: no such file")
	p := newProxy(up, derbyExtension{}, "test-version")
	ws, _ := startTestProxy(t, p)
	readCtx, cancel := context.WithTimeout(context.Background(), testProxyWait)
	defer cancel()
	_, _, err := ws.Read(readCtx)
	if websocket.CloseStatus(err) != websocket.StatusInternalError {
		t.Fatalf("close status = %v (%v), want %d", websocket.CloseStatus(err), err, websocket.StatusInternalError)
	}
	var closeErr websocket.CloseError
	if !errors.As(err, &closeErr) {
		t.Fatalf("read error = %v, want a close error", err)
	}
	if closeErr.Reason != "poo server unavailable" {
		t.Fatalf("close reason = %q, want %q", closeErr.Reason, "poo server unavailable")
	}
}

func TestProxyInitializeAgainstPooServer(t *testing.T) {
	fixture := startPooServerFixture(t)
	p := newProxy(unixUpstream{path: fixture.socket}, derbyExtension{}, "test-version")
	ws, _ := startTestProxy(t, p)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"derby-proxy-test","version":"1"},"protocol_versions":[1]}}`)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	kind, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read initialize reply: %v", err)
	}
	if kind != websocket.MessageText {
		t.Fatalf("initialize reply kind = %v", kind)
	}
	reply := decodeTestFrame(t, data)
	if reply.Error != nil || string(reply.ID) != `"init"` {
		t.Fatalf("initialize reply = %+v", reply)
	}
	result := decodeRawMap(t, reply.Result)
	var protocolVersion int
	if err := json.Unmarshal(result["protocol_version"], &protocolVersion); err != nil || protocolVersion != 1 {
		t.Fatalf("protocol_version = %s, %v", result["protocol_version"], err)
	}
	var build struct {
		Name       string `json:"name"`
		Version    string `json:"version"`
		PooVersion string `json:"poo_version"`
	}
	if err := json.Unmarshal(result["build"], &build); err != nil {
		t.Fatalf("decode build %s: %v", result["build"], err)
	}
	if build.Name != "derbyd" || build.Version != "test-version" || build.PooVersion != pooFixtureVersion {
		t.Fatalf("build = %+v", build)
	}
	capabilities := decodeRawMap(t, result["capabilities"])
	if string(capabilities["attachment_refs"]) != "true" {
		t.Fatalf("attachment_refs = %s, want true", capabilities["attachment_refs"])
	}
	if _, ok := capabilities["derby"]; !ok {
		t.Fatalf("capabilities missing derby: %v", capabilities)
	}
	if _, ok := result["methods"]; ok {
		t.Fatalf("initialize result advertises methods: %s", result["methods"])
	}
	var generated struct {
		ProtocolVersion int `json:"protocol_version"`
		Build           struct {
			Name       string `json:"name"`
			PooVersion string `json:"poo_version"`
		} `json:"build"`
	}
	if err := json.Unmarshal(reply.Result, &generated); err != nil {
		t.Fatalf("initialize result does not decode into the expected shape: %v", err)
	}
	if generated.ProtocolVersion != 1 || generated.Build.Name != "derbyd" || generated.Build.PooVersion != pooFixtureVersion {
		t.Fatalf("decoded initialize result = %+v", generated)
	}
}
func TestProxyStopsWhenLocalReplyCannotQueue(t *testing.T) {
	dispatched := make(chan struct{}, 1)
	ext := fakeProxyExtension{dispatch: func(string, json.RawMessage, notifier) (any, *rpcError) {
		dispatched <- struct{}{}
		return map[string]any{"ok": true}, nil
	}}
	up := newFakeUpstream()
	p := newProxy(up, ext, "test-version")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	uconn, err := p.dialUpstream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	outbound := newByteQueue(1, 1<<20)
	if !outbound.push([]byte(`{"jsonrpc":"2.0","method":"filler"}`)) {
		t.Fatal("could not fill the outbound queue")
	}
	c := newProxyConn(p, 1, ctx, cancel, nil, uconn, outbound)
	c.markInitialized()
	if err := c.dispatchLocal(rpcEnvelope{ID: json.RawMessage(`"r1"`), Method: "derby/test", Params: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-dispatched:
	case <-time.After(testProxyWait):
		t.Fatal("local dispatch did not run")
	}
	select {
	case <-c.ctx.Done():
	case <-time.After(testProxyWait):
		t.Fatal("connection did not stop when the local reply could not be queued")
	}
	awaitClosed(t, uconn.(*fakeUpstreamConn))
	c.localWG.Wait()
}
func TestProxyLocalBeforeInitializeGetsNotInitialized(t *testing.T) {
	dispatched := make(chan struct{}, 4)
	ext := fakeProxyExtension{dispatch: func(string, json.RawMessage, notifier) (any, *rpcError) {
		dispatched <- struct{}{}
		return map[string]any{"ok": true}, nil
	}}
	up := newFakeUpstream()
	p := newProxy(up, ext, "test-version")
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"pre","method":"derby/test","params":{}}`)
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"test","version":"1"},"protocol_versions":[1]}}`)

	pre := decodeTestFrame(t, readWSFrame(t, ws))
	if pre.Error == nil || pre.Error.Code != codeNotInitialized || rpcDataCode(pre.Error.Data) != dataNotInitialized || string(pre.ID) != `"pre"` {
		t.Fatalf("pre-initialize local reply = %+v", pre)
	}
	initRequest := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	var initKey string
	if err := json.Unmarshal(initRequest["id"], &initKey); err != nil || !strings.HasPrefix(initKey, "c1-") || string(initRequest["method"]) != `"poo/initialize"` {
		t.Fatalf("initialize upstream = %v", initRequest)
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, initRequest["id"], fakeInitializeResult))
	initReply := decodeTestFrame(t, readWSFrame(t, ws))
	if initReply.Error != nil || string(initReply.ID) != `"init"` {
		t.Fatalf("initialize reply = %+v", initReply)
	}
	select {
	case <-dispatched:
		t.Fatal("pre-initialize local call was dispatched after initialize")
	default:
	}
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"post","method":"derby/test","params":{}}`)
	post := decodeTestFrame(t, readWSFrame(t, ws))
	if post.Error != nil || string(post.ID) != `"post"` || string(post.Result) != `{"ok":true}` {
		t.Fatalf("post-initialize local reply = %+v", post)
	}
	select {
	case <-dispatched:
	default:
		t.Fatal("post-initialize local call was not dispatched")
	}
	select {
	case <-dispatched:
		t.Fatal("extra local call was dispatched")
	default:
	}
}
func TestProxyRefusesLocalDispatchesBeyondLimit(t *testing.T) {
	const limit = proxyLocalConcurrency
	started := make(chan struct{}, limit+1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	ext := fakeProxyExtension{dispatch: func(string, json.RawMessage, notifier) (any, *rpcError) {
		started <- struct{}{}
		<-release
		return map[string]any{"ok": true}, nil
	}}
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

	for i := 0; i < limit; i++ {
		writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"derby/block","params":{}}`, i))
	}
	timer := time.NewTimer(testProxyWait)
	defer timer.Stop()
	for i := 0; i < limit; i++ {
		select {
		case <-started:
		case <-timer.C:
			t.Fatalf("only %d of %d local dispatches started", i, limit)
		}
	}
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"over","method":"derby/block","params":{}}`)
	busy := decodeTestFrame(t, readWSFrame(t, ws))
	if busy.Error == nil || busy.Error.Code != codeServerError || rpcDataCode(busy.Error.Data) != dataBusy || string(busy.ID) != `"over"` {
		t.Fatalf("over-limit local reply = %+v", busy)
	}
	releaseAll()
	for i := 0; i < limit; i++ {
		reply := decodeTestFrame(t, readWSFrame(t, ws))
		if reply.Error != nil || string(reply.Result) != `{"ok":true}` {
			t.Fatalf("blocked local reply %d = %+v", i, reply)
		}
	}
	if err := conn.written(); len(err) != 1 {
		t.Fatalf("local dispatches reached upstream %d times", len(err))
	}
}

func TestProxyInternalIDDroppedOnResponse(t *testing.T) {
	up := newFakeUpstream()
	p := newProxy(up, fakeProxyExtension{}, "test-version")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	uconn, err := p.dialUpstream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c := newProxyConn(p, 1, ctx, cancel, nil, uconn, newByteQueue(8, 1<<20))
	c.internalMu.Lock()
	c.internalIDs["d1-1"] = time.Time{}
	c.internalRequests["d1-1"] = make(chan []byte, 1)
	c.internalMu.Unlock()

	if !c.deliverInternalResponse(json.RawMessage(`"d1-1"`), []byte(`{"jsonrpc":"2.0","id":"d1-1","result":{}}`)) {
		t.Fatal("internal response was not recognized")
	}
	c.internalMu.Lock()
	_, remembered := c.internalIDs["d1-1"]
	_, pending := c.internalRequests["d1-1"]
	if remembered || pending {
		c.internalMu.Unlock()
		t.Fatalf("internal id after response: remembered=%v pending=%v", remembered, pending)
	}
	c.internalIDs["d1-2"] = time.Now().Add(-time.Second)
	c.nextInternalID = 1
	key := c.mintInternalIDLocked()
	_, expiredStill := c.internalIDs["d1-2"]
	c.internalMu.Unlock()
	if expiredStill {
		t.Fatalf("expired internal id was not pruned on insert: minted %q", key)
	}
}
