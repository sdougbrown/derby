package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/sdougbrown/derby/bridge/internal/config"
)

func localPath(t *testing.T) string {
	t.Helper()
	if base, err := filepath.EvalSymlinks(t.TempDir()); err == nil {
		if err := os.Chmod(base, 0o700); err == nil && len(filepath.Join(base, "s")) <= config.MaxUnixSocketPathLen {
			return filepath.Join(base, "s")
		}
	}
	// Keep the full name below Darwin's sockaddr_un limit.
	dir, err := os.MkdirTemp("", "derby-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(base, "s")
}

func TestLocalBeforeStores(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	lookup := func(k string) (string, bool) { return state, k == "DERBY_STATE_ROOT" }
	path := localPath(t)
	link := path + "-link"
	if err := os.Symlink(filepath.Dir(path), link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("do not replace"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, extra, want string
	}{
		{"", "", "local_socket_path_invalid"},
		{"relative", "", "local_socket_path_invalid"},
		{path + "-missing/child/s", "", "local_socket_parent_invalid"},
		{link + "/other", "", "local_socket_parent_invalid"},
		{link, "", "local_socket_unsafe"},
		{path, "", "local_socket_unsafe"},
		{path, "--owner-login=", "local_socket_conflict"},
		{path, "--tailnet-hostname=node", "local_socket_conflict"},
		{path, "--auth-key-file=/key", "local_socket_conflict"},
		{path, "--tsnet-state-dir=/state", "local_socket_conflict"},
	} {
		args := []string{"--home", home, "serve", "--local-socket", tc.path}
		if tc.extra != "" {
			args = append(args, tc.extra)
		}
		var logs bytes.Buffer
		if code := run(t.Context(), args, io.Discard, &logs, lookup); code == 0 || !strings.Contains(logs.String(), tc.want) {
			t.Fatalf("%v: exit %d: %s", args, code, &logs)
		}
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("state touched: %v", err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := openLocal(path, "/state", "test", io.Discard); err != errLocalDir {
		t.Fatalf("unsafe parent: %v", err)
	}
}

func TestLocalRuntimeDirectory(t *testing.T) {
	base := filepath.Dir(localPath(t))
	dir := filepath.Join(base, "derby")
	path := filepath.Join(dir, "s")
	for _, mode := range []os.FileMode{0755, 0750, 0777} {
		if err := os.Chmod(base, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := openLocal(path, "/state", "test", io.Discard); err != errLocalDir {
			t.Fatalf("created beneath %o: %v", mode, err)
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatal("created runtime directory")
		}
	}
	if err := os.Chmod(base, 0700); err != nil {
		t.Fatal(err)
	}
	entry, err := openLocal(path, "/state", "test", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := entry.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(dir); err != nil || info.Mode() != os.ModeDir|0700 || !owned(info) {
		t.Fatalf("directory %v: %v", info, err)
	}
	if err := os.Chmod(base, 0777); err != nil {
		t.Fatal(err)
	}
	for _, socket := range []string{path, filepath.Join(dir, "child", "s")} {
		if _, err := openLocal(socket, "/state", "test", io.Discard); err != errLocalDir {
			t.Fatalf("accepted writable ancestor: %v", err)
		}
	}
}

func TestLocalSocketLifecycle(t *testing.T) {
	path := localPath(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o660); err != nil {
		t.Fatal(err)
	}
	if _, err := openLocal(path, "/state", "test", io.Discard); err != errLocalUnsafe {
		t.Fatalf("unsafe socket: %v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	entry, err := openLocal(path, "/state", "test", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	if addr := entry.Addr(); addr.Network() != "unix" || addr.String() != path {
		t.Fatalf("unexpected listener: %v", addr)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode() != os.ModeSocket|0o600 || !owned(info) {
		t.Fatalf("socket not private: %v %v", info, err)
	}
	if _, err := openLocal(path, "/state", "test", io.Discard); err != errLocalActive {
		t.Fatalf("live socket: %v", err)
	}
	if err := os.Rename(path, path+"-old"); err != nil {
		t.Fatal(err)
	}
	replacement, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	if err := entry.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("removed replacement: %v", err)
	}
}

func TestLocalRuntimeCleanup(t *testing.T) {
	path := localPath(t)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ln.SetUnlinkOnClose(false)
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cleanupLocalRuntime(path); err != errLocalActive {
		t.Fatalf("live: %v", err)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	if err := cleanupLocalRuntime(path); err != errLocalUnsafe {
		t.Fatalf("unsafe: %v", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cleanupLocalRuntime(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("runtime left behind: %v", err)
	}
}

func TestLocalPeerCredentials(t *testing.T) {
	var logs bytes.Buffer
	entry, err := openLocal(localPath(t), "/state", "test", &logs)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	client, err := net.Dial("unix", entry.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	conn, err := entry.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := entry.connContext(t.Context(), conn)
	r := httptest.NewRequest("GET", "http://localhost/health", nil)
	r.Header.Set("X-Test-Owner", "owner")
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	check := entry.owner.(localOwner)
	if !check.IsOwner(ctx, r) || check.IsOwner(t.Context(), r) {
		t.Fatal("expected only the real Unix peer to be admitted")
	}
	for _, tc := range []struct {
		uid    uint32
		err    error
		reason string
	}{
		{uint32(os.Geteuid()) + 1, nil, "wrong_uid"},
		{uint32(os.Geteuid()), errors.New("private details"), "peer_credentials_failed"},
	} {
		logs.Reset()
		check.peerUID = func(int) (uint32, error) { return tc.uid, tc.err }
		if check.IsOwner(ctx, r) || !strings.Contains(logs.String(), "reason="+tc.reason) || strings.Contains(logs.String(), "private details") {
			t.Fatalf("expected %s refusal: %s", tc.reason, &logs)
		}
	}
}

func TestLocalDiscovery(t *testing.T) {
	path := localPath(t)
	file := filepath.Join(filepath.Dir(path), "local.json")
	stale := []byte(`{"version":1,"pid":1,"socket":"` + path + `"}`)
	if err := os.WriteFile(file, stale, 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := openLocal(path, "/state", "test", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	if after, err := os.Stat(file); err != nil || os.SameFile(before, after) {
		t.Fatalf("not atomically replaced: %v", err)
	}
	if err := os.Rename(file, file+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, stale, 0600); err != nil {
		t.Fatal(err)
	}
	if err := entry.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, stale) {
		t.Fatalf("removed replacement: %v", err)
	}
	if err := cleanupLocalRuntime(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(file); !os.IsNotExist(err) {
		t.Fatalf("left stale discovery: %v", err)
	}
}

func TestLocalDiscoveryRefusal(t *testing.T) {
	path := localPath(t)
	file := filepath.Join(filepath.Dir(path), "local.json")
	if err := os.Symlink(path+".target", file); err != nil {
		t.Fatal(err)
	}
	if entry, err := openLocal(path, "/state", "test", io.Discard); err != errLocalDiscovery {
		if err == nil {
			entry.Close()
		}
		t.Fatalf("startup refusal: %v", err)
	}
	if _, err := os.Readlink(file); err != nil {
		t.Fatal("replaced symlink")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("socket left behind: %v", err)
	}
}

func TestLocalServeLoadsImplicitConfigAndFailsClosedOnExplicitMissing(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "derby")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "local-service.json"), []byte(`{"schema_version":"derby.config.v1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup := testEnvLookup(map[string]string{"HOME": home})
	path := localPath(t)
	var logs bytes.Buffer
	code := run(t.Context(), []string{"--home", home, "serve", "--local-socket", path}, io.Discard, &logs, lookup)
	if code == 0 || !strings.Contains(logs.String(), "load config") {
		t.Fatalf("invalid config.json: exit %d: %s", code, &logs)
	}
	logs.Reset()
	missing := filepath.Join(home, "missing.json")
	code = run(t.Context(), []string{"--home", home, "--config", missing, "serve", "--local-socket", path}, io.Discard, &logs, lookup)
	if code == 0 || !strings.Contains(logs.String(), "load config") {
		t.Fatalf("missing explicit config: exit %d: %s", code, &logs)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("socket created despite config failure: %v", err)
	}
}

func TestServeLocal(t *testing.T) {
	fixture := startPooServerFixture(t)
	path, home := localPath(t), t.TempDir()
	discovery := filepath.Join(filepath.Dir(path), "local.json")
	state := filepath.Join(home, "state")
	lookupEnv := testEnvLookup(map[string]string{
		"HOME":              home,
		"DERBY_STATE_ROOT":  state,
		config.PooServerEnv: fixture.socket,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	stop := context.AfterFunc(ctx, func() { _ = r.CloseWithError(ctx.Err()) })
	defer stop()
	var logs bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"--home", home, "--version", "example", "serve", "--local-socket", path, "--poo-settings", "testdata/local.json"}, w, &logs, lookupEnv)
		_ = w.Close()
	}()
	defer func() {
		cancel()
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("exit %d: %s", code, &logs)
			}
		case <-time.After(10 * time.Second):
			t.Error("shutdown hung")
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("socket left behind: %v", err)
		}
		if _, err := os.Lstat(discovery); !os.IsNotExist(err) {
			t.Errorf("discovery left behind: %v", err)
		}
	}()
	if line, err := bufio.NewReader(r).ReadString('\n'); err != nil || line != "listening on unix:"+path+"\n" {
		t.Fatalf("startup: %q %v", line, err)
	}
	if info, err := os.Lstat(discovery); err != nil || info.Mode() != 0600 || !owned(info) {
		t.Fatalf("discovery: %v %v", info, err)
	}
	data, err := os.ReadFile(discovery)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil || len(fields) != 8 || fields["version"] != float64(1) || fields["pid"] != float64(os.Getpid()) || fields["socket"] != path || fields["state_root"] != state || fields["build_version"] != "example" {
		t.Fatalf("unexpected discovery: %s", data)
	}
	if _, err := time.Parse(time.RFC3339, fields["started_at"].(string)); err != nil {
		t.Fatal(err)
	}
	binaryPath, ok := fields["binary_path"].(string)
	if !ok || !filepath.IsAbs(binaryPath) {
		t.Fatalf("unexpected binary_path: %v", fields["binary_path"])
	}
	sha, ok := fields["binary_sha256"].(string)
	if !ok || len(sha) != 64 || strings.ToLower(sha) != sha {
		t.Fatalf("unexpected binary_sha256: %v", fields["binary_sha256"])
	}
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", path)
	}}}
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		path, host string
		origins    []string
		status     int
	}{
		{"/health", "localhost", nil, 204},
		{"/health", "localhost:80", nil, 403},
		{"/health", "localhost", []string{""}, 403},
		{"/ws", "localhost", []string{"http://localhost"}, 403},
		{"/api/v1/uploads", "other", nil, 403},
		{"/api/v1/media/x", "localhost", []string{"null"}, 403},
		{"/api/v1/artifacts/x", "localhost", []string{"a", "b"}, 403},
		{"/missing", "other", nil, 403},
	} {
		req, err := http.NewRequestWithContext(ctx, "GET", "http://localhost"+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = tc.host
		for _, v := range tc.origins {
			req.Header.Add("Origin", v)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != tc.status || bytes.Contains(body, []byte("wrong_")) {
			t.Errorf("%+v: %d %s %v", tc, res.StatusCode, body, err)
		}
	}
	ws, _, err := websocket.Dial(ctx, "ws://localhost/ws", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	for _, frame := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"poo/initialize","params":{"client":{"name":"derby-test","version":"1"},"protocol_versions":[1]}}`,
		`{"jsonrpc":"2.0","id":2,"method":"derby/projects.list","params":{}}`,
	} {
		if err := ws.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Result  json.RawMessage `json:"result"`
			Error   *rpcError       `json:"error"`
		}
		if err := wsjson.Read(ctx, ws, &reply); err != nil || reply.Error != nil || len(reply.Result) == 0 {
			t.Fatalf("%s: %+v, %v", frame, reply, err)
		}
	}
}

func TestServeThroughProxyEndToEnd(t *testing.T) {
	fixture := startPooServerFixture(t)
	path, home := localPath(t), t.TempDir()
	discovery := filepath.Join(filepath.Dir(path), "local.json")
	state := filepath.Join(home, "state")
	lookupEnv := testEnvLookup(map[string]string{
		"HOME":              home,
		"DERBY_STATE_ROOT":  state,
		config.PooServerEnv: fixture.socket,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	stop := context.AfterFunc(ctx, func() { _ = r.CloseWithError(ctx.Err()) })
	defer stop()
	var logs bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"--home", home, "--version", "example", "serve", "--local-socket", path}, w, &logs, lookupEnv)
		_ = w.Close()
	}()
	defer func() {
		cancel()
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("exit %d: %s", code, &logs)
			}
		case <-time.After(10 * time.Second):
			t.Error("shutdown hung")
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("socket left behind: %v", err)
		}
		if _, err := os.Lstat(discovery); !os.IsNotExist(err) {
			t.Errorf("discovery left behind: %v", err)
		}
	}()
	if line, err := bufio.NewReader(r).ReadString('\n'); err != nil || line != "listening on unix:"+path+"\n" {
		t.Fatalf("startup: %q %v", line, err)
	}
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", path)
	}}}
	defer client.CloseIdleConnections()
	dial := func() *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, "ws://localhost/ws", &websocket.DialOptions{HTTPClient: client})
		if err != nil {
			t.Fatalf("dial websocket: %v", err)
		}
		return ws
	}
	readReply := func(ws *websocket.Conn, want string) testFrame {
		t.Helper()
		for {
			readCtx, readCancel := context.WithTimeout(ctx, 15*time.Second)
			kind, data, err := ws.Read(readCtx)
			readCancel()
			if err != nil {
				t.Fatalf("read websocket frame for %s: %v", want, err)
			}
			if kind != websocket.MessageText {
				t.Fatalf("frame kind = %v, want text", kind)
			}
			frame := decodeTestFrame(t, data)
			if string(frame.ID) == quoteJSON(t, want) {
				return frame
			}
		}
	}
	initialize := func(ws *websocket.Conn) testFrame {
		t.Helper()
		writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"derby-e2e","version":"1"},"protocol_versions":[1]}}`)
		reply := readReply(ws, "init")
		if reply.Error != nil {
			t.Fatalf("initialize error: %+v", reply.Error)
		}
		return reply
	}

	first := dial()
	initReply := initialize(first)
	result := decodeRawMap(t, initReply.Result)
	capabilities := decodeRawMap(t, result["capabilities"])
	if string(capabilities["attachment_refs"]) != "true" {
		t.Fatalf("attachment_refs = %s, want true", capabilities["attachment_refs"])
	}
	var derbyCapability struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(capabilities["derby"], &derbyCapability); err != nil || derbyCapability.Version != 1 {
		t.Fatalf("capabilities.derby = %s, %v", capabilities["derby"], err)
	}
	writeWSFrame(t, first, `{"jsonrpc":"2.0","id":"create","method":"session/create","params":{"working_dir":"-"}}`)
	create := readReply(first, "create")
	if create.Error != nil {
		t.Fatalf("create error: %+v", create.Error)
	}
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(create.Result, &created); err != nil || created.SessionID == "" {
		t.Fatalf("create result %s: %v", create.Result, err)
	}
	listedSession := func(ws *websocket.Conn) bool {
		t.Helper()
		writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"list","method":"session/list","params":{}}`)
		reply := readReply(ws, "list")
		if reply.Error != nil {
			t.Fatalf("list error: %+v", reply.Error)
		}
		var listed struct {
			Sessions []struct {
				SessionID string `json:"session_id"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(reply.Result, &listed); err != nil {
			t.Fatalf("decode list result %s: %v", reply.Result, err)
		}
		for _, session := range listed.Sessions {
			if session.SessionID == created.SessionID {
				return true
			}
		}
		return false
	}
	if !listedSession(first) {
		t.Fatalf("session/list did not show created session %s", created.SessionID)
	}
	writeWSFrame(t, first, `{"jsonrpc":"2.0","id":"bindings","method":"derby/conversations.bindings","params":{"session_ids":[`+quoteJSON(t, created.SessionID)+`]}}`)
	bindingsReply := readReply(first, "bindings")
	if bindingsReply.Error != nil {
		t.Fatalf("bindings error: %+v", bindingsReply.Error)
	}
	var bindings struct {
		Bindings []struct {
			SessionID string `json:"session_id"`
		} `json:"bindings"`
	}
	if err := json.Unmarshal(bindingsReply.Result, &bindings); err != nil || len(bindings.Bindings) != 1 || bindings.Bindings[0].SessionID != created.SessionID {
		t.Fatalf("bindings = %s, %v", bindingsReply.Result, err)
	}
	if err := first.Close(websocket.StatusNormalClosure, "done"); err != nil {
		t.Fatalf("close first client: %v", err)
	}

	second := dial()
	defer second.CloseNow()
	initReply = initialize(second)
	if initReply.Error != nil {
		t.Fatalf("second initialize error: %+v", initReply.Error)
	}
	if !listedSession(second) {
		t.Fatalf("second client session/list did not show session %s", created.SessionID)
	}
}
