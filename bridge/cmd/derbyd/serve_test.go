package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/harness"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type shutdownTestHub struct {
	close func()
	wait  func(context.Context) error
}

func (h shutdownTestHub) Close() error                   { h.close(); return nil }
func (h shutdownTestHub) Wait(ctx context.Context) error { return h.wait(ctx) }

func TestTimeoutRetainsRootLockUntilTeardown(t *testing.T) {
	root := t.TempDir()
	lock, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	synctest.Test(t, func(t *testing.T) {
		started, release, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
		defer func() { close(release); <-ended }()
		noop := func() error { return nil }
		maintained := false
		shutdown := serveShutdown{
			stop: noop, drain: func() {}, stopSockets: noop,
			hub: shutdownTestHub{
				close: func() { go func() { close(started); <-release; close(ended) }() },
				wait:  func(ctx context.Context) error { <-started; <-ctx.Done(); return ctx.Err() },
			},
			maintain: func() error { maintained = true; return nil }, unlock: lock.Close,
		}
		if err := shutdown.run(); !errors.Is(err, context.DeadlineExceeded) || maintained {
			t.Fatalf("timeout result %v; maintained=%t", err, maintained)
		}
		second, err := store.AcquireStateRootLock(root)
		if err == nil {
			_ = second.Close()
			t.Fatal("second owner acquired the root lock while teardown was still running")
		}
		if !errors.Is(err, store.ErrLockHeld) {
			t.Fatal(err)
		}
	})
}

type acceptOwner struct{}

func (acceptOwner) IsOwner(context.Context, *http.Request) bool { return true }

type rejectOwner struct{}

func (rejectOwner) IsOwner(context.Context, *http.Request) bool { return false }

func TestWebSocketEndpointRefusesOwnerWithPooBody(t *testing.T) {
	p := newProxy(newFakeUpstream(), derbyExtension{}, "test-version")
	connections := newProxyConnections()
	srv := httptest.NewServer(newWebSocketEndpoint(p, rejectOwner{}, connections))
	t.Cleanup(srv.Close)
	req, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(res.Body)
	res.Body.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	const want = `{"jsonrpc":"2.0","id":null,"error":{"code":-32000,"message":"authentication required","data":{"code":"unauthenticated","detail":"authentication required"}}}` + "\n"
	if res.StatusCode != http.StatusForbidden || res.Header.Get("Content-Type") != "application/json" || string(body) != want {
		t.Fatalf("refusal = %d %q %s, want 403 application/json %s", res.StatusCode, res.Header.Get("Content-Type"), body, want)
	}
}

func TestShutdownClosesProxyConnections(t *testing.T) {
	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	connections := newProxyConnections()
	srv := httptest.NewServer(newWebSocketEndpoint(p, acceptOwner{}, connections))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(t.Context(), testProxyWait)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial proxy websocket: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()
	conn := awaitFakeConn(t, up)
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":1,"method":"session/list","params":{}}`)
	_ = awaitUpstreamWrite(t, conn)

	noop := func() error { return nil }
	if err := (serveShutdown{
		stop: noop, drain: func() {}, hub: connections, stopSockets: noop, maintain: noop, unlock: noop,
	}).run(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	awaitClosed(t, conn)
	for _, line := range conn.written() {
		var frame struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(line, &frame) == nil && frame.Method == "session/close" {
			t.Fatalf("shutdown sent session/close: %s", line)
		}
	}
	requireWebSocketClosed(t, ws)
}

func requireWebSocketClosed(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	readCtx, readCancel := context.WithTimeout(t.Context(), testProxyWait)
	defer readCancel()
	_, _, err := ws.Read(readCtx)
	if err == nil {
		t.Fatal("websocket stayed open after shutdown")
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("websocket stayed open after shutdown: %v", err)
	}
	var closeErr websocket.CloseError
	if !errors.As(err, &closeErr) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) &&
		!errors.Is(err, syscall.ECONNRESET) && !errors.Is(err, syscall.EPIPE) {
		t.Fatalf("websocket close error = %T %v, want a close frame or transport EOF/reset", err, err)
	}
}

func TestShutdownWithStalledUpstreamCompletes(t *testing.T) {
	root := privateTestRoot(t)
	lock, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatal(err)
	}
	locked := true
	defer func() {
		if locked {
			_ = lock.Close()
		}
	}()
	bindings, err := store.OpenBindings(filepath.Join(root, "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	requests := new(admissions)
	gate, err := newSessionGate(bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "", requests)
	if err != nil {
		t.Fatal(err)
	}
	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{bindings: bindings, requests: requests}, "test-version")
	p.gate = gate
	engine, err := harness.NewManager(t.Context(), harness.Options{StateRoot: root, Supervisor: &cmdEngineSupervisor{fs: avenortest.NewAt(t, filepath.Join(t.TempDir(), "s"))}})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	info, failure := engine.Create(t.Context(), harness.CreateRequest{Harness: "agy", WorkingDir: root, ProjectID: "test"}, nil)
	if failure != nil {
		t.Fatal(failure)
	}
	p.avenor = &avenorRouter{engine: engine, gate: gate}
	runtime := serveRuntime{proxy: p, requests: requests, bindings: bindings}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	entry := ingress{Listener: ln, owner: acceptOwner{}, url: "http://" + ln.Addr().String(), closeNode: func() error { return nil }}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	unlock := func() error {
		j, err := harness.Open(filepath.Join(root, "avenor-sessions", info.SessionID))
		if err != nil {
			t.Errorf("journal at root unlock: %v", err)
		} else {
			_ = j.Close()
		}
		locked = false
		return lock.Close()
	}
	go func() {
		done <- serveHTTP(ctx, serveOptions{}, io.Discard, entry, runtime, func() error { return nil }, unlock)
	}()
	dialCtx, dialCancel := context.WithTimeout(t.Context(), testProxyWait)
	defer dialCancel()
	ws, _, err := websocket.Dial(dialCtx, "ws://"+ln.Addr().String()+"/ws", nil)
	if err != nil {
		t.Fatalf("dial proxy websocket: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()
	conn := awaitFakeConn(t, up)
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"create","method":"session/create","params":{"working_dir":"-"}}`)
	_ = awaitUpstreamWrite(t, conn)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(testProxyWait):
		t.Fatal("shutdown hung on a stalled upstream request")
	}
	if locked {
		t.Fatal("shutdown did not release the root lock")
	}
	second, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatalf("root lock was not released: %v", err)
	}
	_ = second.Close()
	requireWebSocketClosed(t, ws)
	awaitClosed(t, conn)
}

func TestShutdownDrainsWritesDespiteSocketDrop(t *testing.T) {
	var requests admissions
	done, ok := requests.begin()
	if !ok {
		t.Fatal("write refused before shutdown")
	}
	defer done()
	steps := make(chan string, 7)
	var clients admissions
	detach, ok := clients.begin()
	if !ok {
		t.Fatal("client refused before shutdown")
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	dropped := make(chan error, 1)
	go func() {
		_, err := server.Read(make([]byte, 1))
		detach()
		dropped <- err
	}()
	sealed := make(chan struct{})
	flushedErr := errors.New("maintenance failed")
	closeErr := errors.New("session close failed")
	result := make(chan error, 1)
	go func() {
		result <- (serveShutdown{
			stop: func() error { clients.seal(); steps <- "stop"; return nil },
			drain: func() {
				requests.seal()
				close(sealed)
				requests.wait()
				steps <- "drain"
			},
			hub: shutdownTestHub{
				close: func() { steps <- "close" },
				wait:  func(context.Context) error { steps <- "wait"; return closeErr },
			},
			stopSockets: func() error { clients.wait(); return nil },
			maintain:    func() error { steps <- "maintenance"; return flushedErr },
			unlock:      func() error { steps <- "unlock"; return nil },
		}).run()
	}()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	select {
	case <-sealed:
	case <-deadline.C:
		t.Fatal("shutdown never sealed admission")
	}
	if _, ok := requests.begin(); ok {
		t.Fatal("admitted a write while draining")
	}
	if step := <-steps; step != "stop" {
		t.Fatalf("shutdown began with %s", step)
	}
	// The socket drops while the admitted write still owns its entry.
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-dropped:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("client did not detach on drop: %v", err)
		}
	case step := <-steps:
		t.Fatalf("shutdown reached %s before the pending write finished", step)
	case <-deadline.C:
		t.Fatal("client did not detach")
	}
	done()
	for _, want := range []string{"drain", "close", "wait", "maintenance", "unlock"} {
		select {
		case got := <-steps:
			if got != want {
				t.Fatalf("shutdown step %s; want %s", got, want)
			}
		case <-deadline.C:
			t.Fatalf("shutdown did not reach %s", want)
		}
	}
	if err := <-result; !errors.Is(err, flushedErr) || !errors.Is(err, closeErr) {
		t.Fatalf("shutdown error: %v", err)
	}
}

func TestStartupDoesNotWaitForReconciliation(t *testing.T) {
	fixture := newProxyUploadFixture(t, nil)
	blob := fixture.putImage(t, "startup-reconcile", "image/png", testPNG)
	if _, err := fixture.catalog.ReserveAttempt(api.SubmissionReservationInput{
		SessionID:    "session",
		SubmissionID: "pending",
		Method:       "run/prompt",
		Fingerprint:  strings.Repeat("a", 64),
		BlobIDs:      []string{blob},
	}); err != nil {
		t.Fatalf("reserve: %v", err)
	}

	socket := filepath.Join(t.TempDir(), "poo.sock")
	pooLn, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	t.Cleanup(func() {
		_ = pooLn.Close()
		close(release)
	})
	lookupStarted := make(chan struct{}, 1)
	go func() {
		for {
			conn, err := pooLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				for {
					line, err := reader.ReadBytes('\n')
					if err != nil {
						return
					}
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					if json.Unmarshal(line, &req) != nil {
						return
					}
					switch req.Method {
					case "poo/initialize":
						reply, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocol_version": 1}})
						if _, err := conn.Write(append(reply, '\n')); err != nil {
							return
						}
					case "session/submission":
						select {
						case lookupStarted <- struct{}{}:
						default:
						}
						<-release
						return
					default:
						return
					}
				}
			}(conn)
		}
	}()
	t.Setenv("POO_SERVER", socket)

	cfg := readFixtureConfig(t, t.TempDir())
	cfg.Roots.StateRoot = fixture.stateRoot
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	entry := ingress{Listener: ln, owner: acceptOwner{}, url: "http://" + ln.Addr().String(), closeNode: func() error { return nil }}
	listening := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- serveV2(ctx, cfg, "test", serveOptions{lookupEnv: testEnvLookup(map[string]string{config.PooServerEnv: socket}), listen: func(context.Context) (ingress, error) {
			close(listening)
			return entry, nil
		}}, io.Discard)
	}()
	select {
	case <-lookupStarted:
	case err := <-done:
		t.Fatalf("serve exited before reconciliation: %v", err)
	case <-time.After(testProxyWait):
		t.Fatal("reconciliation never started")
	}
	select {
	case <-listening:
	case <-time.After(testProxyWait):
		t.Fatal("listener waited for startup reconciliation")
	}
	client := &http.Client{Timeout: time.Second}
	resp, err := client.Get(entry.url + "/health")
	if err != nil {
		t.Fatalf("health while reconciling: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("health status = %d", resp.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(testProxyWait):
		t.Fatal("serve did not shut down")
	}
}
