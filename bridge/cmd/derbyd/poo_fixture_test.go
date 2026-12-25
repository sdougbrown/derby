package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/e2etest"
)

const (
	pooFixtureVersion      = "v0.36.0"
	pooFixtureCallTimeout  = 15 * time.Second
	pooFixtureStartTimeout = 20 * time.Second
)

// pooServerFixture runs an external poo server over a private Unix socket and
// speaks raw NDJSON JSON-RPC 2.0 to it, without importing poo packages.
type pooServerFixture struct {
	t            *testing.T
	cmd          *exec.Cmd
	binary       string
	socket       string
	settingsPath string
	sessionDir   string
	workDir      string
	env          []string
	conn         net.Conn
	stderr       *lockedBuffer

	processDone chan struct{}
	processMu   sync.Mutex
	processErr  error

	writeMu sync.Mutex
	nextID  atomic.Int64

	rpcMu         sync.Mutex
	pending       map[int64]chan pooRPCResponse
	readErr       error
	readDone      chan struct{}
	notifications chan pooNotification

	closeOnce sync.Once
}

type pooRPCResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *pooRPCError    `json:"error"`
}

type pooNotification struct {
	Method string
	Params json.RawMessage
}

type pooRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *pooRPCError) Error() string {
	if len(e.Data) > 0 {
		return fmt.Sprintf("JSON-RPC error %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("JSON-RPC error %d: %s", e.Code, e.Message)
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startPooServerFixture builds or reuses a cached poo v0.34.1 binary, starts
// `poo server --listen` with isolated HOME/XDG directories, and returns a
// fixture connected to its socket. The process is terminated and reaped in
// t.Cleanup. The test is skipped when the poo binary cannot be built.
func startPooServerFixture(t *testing.T) *pooServerFixture {
	t.Helper()
	return startPooServerFixtureWith(t, nil)
}

func startPooServerFixtureWith(t *testing.T, customize func(string) string) *pooServerFixture {
	t.Helper()

	binary := pooFixtureBinary(t)
	base := t.TempDir()
	home := filepath.Join(base, "home")
	configHome := filepath.Join(base, "config")
	stateHome := filepath.Join(base, "state")
	runtimeDir := filepath.Join(base, "runtime")
	cacheHome := filepath.Join(base, "cache")
	workDir := filepath.Join(base, "work")
	socketDir := filepath.Join(base, "run")
	for _, dir := range []string{home, configHome, stateHome, runtimeDir, cacheHome, workDir, socketDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("create isolated poo directory %s: %v", dir, err)
		}
	}
	socket := filepath.Join(socketDir, "s.sock")
	sessionDir := filepath.Join(stateHome, "sessions")

	pooConfigDir := filepath.Join(configHome, "poo")
	if err := os.MkdirAll(pooConfigDir, 0o700); err != nil {
		t.Fatalf("create isolated poo config directory: %v", err)
	}
	settings := fmt.Sprintf(`version: 1
session: {mode: logged, dir: %q}
permission: {unmatched: ask}
endpoints:
  fixture: {endpoint: 'http://127.0.0.1:9/v1', skip_probe: true}
models:
  fixture: {endpoint: fixture, model_id: fixture, api: chat_completions, tools_mode: native, ops: [chat], inputs: [text], context_limit: 32768}
roles: {chat: fixture}
`, sessionDir)
	if customize != nil {
		settings = customize(settings)
	}
	settingsPath := filepath.Join(pooConfigDir, "settings.yaml")
	if err := os.WriteFile(settingsPath, []byte(settings), 0o600); err != nil {
		t.Fatalf("write isolated poo settings: %v", err)
	}

	env := append(envWithout(os.Environ(),
		"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
		"XDG_CACHE_HOME", "XDG_DATA_HOME",
		"POO_SERVER", "POO_SETTINGS", "POO_BUILTIN_MODELS",
	),
		"HOME="+home,
		"XDG_CONFIG_HOME="+configHome,
		"XDG_STATE_HOME="+stateHome,
		"XDG_RUNTIME_DIR="+runtimeDir,
		"XDG_CACHE_HOME="+cacheHome,
	)

	f := &pooServerFixture{
		t:            t,
		binary:       binary,
		socket:       socket,
		settingsPath: settingsPath,
		sessionDir:   sessionDir,
		workDir:      workDir,
		env:          env,
	}
	return startPooServerFixtureProcess(t, f)
}

func restartPooServerFixture(t *testing.T, f *pooServerFixture) *pooServerFixture {
	t.Helper()
	f.close()
	if err := os.Remove(f.socket); err != nil && !os.IsNotExist(err) {
		t.Fatalf("remove stale poo socket %s: %v", f.socket, err)
	}
	next := &pooServerFixture{
		t:            t,
		binary:       f.binary,
		socket:       f.socket,
		settingsPath: f.settingsPath,
		sessionDir:   f.sessionDir,
		workDir:      f.workDir,
		env:          f.env,
	}
	return startPooServerFixtureProcess(t, next)
}

func startPooServerFixtureProcess(t *testing.T, f *pooServerFixture) *pooServerFixture {
	t.Helper()
	cmd := exec.Command(f.binary, "server", "--listen", f.socket)
	cmd.Dir = f.workDir
	cmd.Env = f.env
	stderr := &lockedBuffer{}
	cmd.Stdout = io.Discard
	cmd.Stderr = stderr
	f.cmd = cmd
	f.stderr = stderr
	f.conn = nil
	f.processDone = make(chan struct{})
	f.pending = make(map[int64]chan pooRPCResponse)
	f.readDone = make(chan struct{})
	f.notifications = make(chan pooNotification, 256)
	f.closeOnce = sync.Once{}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start poo server: %v", err)
	}
	go func() {
		err := cmd.Wait()
		f.processMu.Lock()
		f.processErr = err
		f.processMu.Unlock()
		close(f.processDone)
	}()
	t.Cleanup(f.close)

	deadline := time.Now().Add(pooFixtureStartTimeout)
	for {
		select {
		case <-f.processDone:
			t.Fatalf("poo server exited before listening: %v\n%s", f.exitErr(), stderr.String())
		default:
		}
		conn, err := net.DialTimeout("unix", f.socket, time.Second)
		if err == nil {
			f.conn = conn
			go f.readLoop()
			return f
		}
		if time.Now().After(deadline) {
			t.Fatalf("poo server did not listen on %s within %s: %v\n%s", f.socket, pooFixtureStartTimeout, err, stderr.String())
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// call sends one JSON-RPC request over the fixture connection and returns the
// raw result. Notifications from the server are ignored.
func (f *pooServerFixture) call(method string, params any) (json.RawMessage, error) {
	id := f.nextID.Add(1)
	request := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		request["params"] = params
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("encode %s request: %w", method, err)
	}
	payload = append(payload, '\n')

	reply := make(chan pooRPCResponse, 1)
	f.rpcMu.Lock()
	if f.readErr != nil {
		err := f.readErr
		f.rpcMu.Unlock()
		return nil, fmt.Errorf("poo server connection closed: %w", err)
	}
	f.pending[id] = reply
	f.rpcMu.Unlock()

	f.writeMu.Lock()
	if err := f.conn.SetWriteDeadline(time.Now().Add(pooFixtureCallTimeout)); err != nil {
		f.writeMu.Unlock()
		f.dropPending(id)
		return nil, fmt.Errorf("set %s write deadline: %w", method, err)
	}
	_, writeErr := f.conn.Write(payload)
	f.writeMu.Unlock()
	if writeErr != nil {
		f.dropPending(id)
		return nil, fmt.Errorf("write %s request: %w", method, writeErr)
	}

	timer := time.NewTimer(pooFixtureCallTimeout)
	defer timer.Stop()
	select {
	case response, ok := <-reply:
		if !ok {
			return nil, fmt.Errorf("%s: poo server connection closed: %w", method, f.connectionErr())
		}
		if response.Error != nil {
			return nil, fmt.Errorf("%s: %w", method, response.Error)
		}
		if response.Result == nil {
			return json.RawMessage("null"), nil
		}
		return response.Result, nil
	case <-timer.C:
		f.dropPending(id)
		return nil, fmt.Errorf("%s: timed out after %s", method, pooFixtureCallTimeout)
	}
}

func (f *pooServerFixture) dropPending(id int64) {
	f.rpcMu.Lock()
	delete(f.pending, id)
	f.rpcMu.Unlock()
}

func (f *pooServerFixture) readLoop() {
	defer close(f.readDone)
	reader := bufio.NewReader(f.conn)
	for {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			f.dispatch(line)
		}
		if err != nil {
			f.failPending(err)
			return
		}
	}
}

func (f *pooServerFixture) dispatch(line []byte) {
	var message struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *pooRPCError    `json:"error"`
	}
	if err := json.Unmarshal(line, &message); err != nil {
		return
	}
	if message.Method != "" {
		if len(message.ID) == 0 || string(message.ID) == "null" {
			select {
			case f.notifications <- pooNotification{Method: message.Method, Params: message.Params}:
			default:
			}
		}
		return
	}
	if len(message.ID) == 0 || string(message.ID) == "null" {
		return
	}
	var id int64
	if err := json.Unmarshal(message.ID, &id); err != nil {
		return
	}
	f.rpcMu.Lock()
	reply := f.pending[id]
	delete(f.pending, id)
	f.rpcMu.Unlock()
	if reply != nil {
		reply <- pooRPCResponse{Result: message.Result, Error: message.Error}
	}
}

func (f *pooServerFixture) failPending(err error) {
	f.rpcMu.Lock()
	if f.readErr == nil {
		f.readErr = err
	}
	for _, reply := range f.pending {
		close(reply)
	}
	f.pending = make(map[int64]chan pooRPCResponse)
	f.rpcMu.Unlock()
}

func (f *pooServerFixture) connectionErr() error {
	f.rpcMu.Lock()
	err := f.readErr
	f.rpcMu.Unlock()
	if err != nil {
		return err
	}
	return io.EOF
}

func (f *pooServerFixture) initialize(t *testing.T) {
	t.Helper()
	raw, err := f.call("poo/initialize", map[string]any{
		"protocol_versions": []int{1},
		"client": map[string]any{
			"name":    "derby-poo-fixture",
			"version": "test",
		},
	})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	var initialized struct {
		ProtocolVersion int `json:"protocol_version"`
	}
	if err := json.Unmarshal(raw, &initialized); err != nil || initialized.ProtocolVersion != 1 {
		t.Fatalf("initialize result %s: %v", raw, err)
	}
}

func (f *pooServerFixture) awaitSettled(t *testing.T, runID string) string {
	t.Helper()
	timer := time.NewTimer(pooFixtureCallTimeout)
	defer timer.Stop()
	for {
		select {
		case notification := <-f.notifications:
			if notification.Method != "event" {
				continue
			}
			var event struct {
				Type   string `json:"type"`
				RunID  string `json:"run_id"`
				Reason string `json:"reason"`
			}
			if json.Unmarshal(notification.Params, &event) != nil || event.Type != "run.settled" || event.RunID != runID {
				continue
			}
			return event.Reason
		case <-f.readDone:
			t.Fatalf("poo server connection closed while waiting for run %s", runID)
		case <-timer.C:
			t.Fatalf("run %s did not settle", runID)
		}
	}
}

func (f *pooServerFixture) exitErr() error {
	f.processMu.Lock()
	defer f.processMu.Unlock()
	return f.processErr
}

func (f *pooServerFixture) close() {
	f.closeOnce.Do(func() {
		if f.conn != nil {
			_ = f.conn.Close()
		}
		if f.cmd == nil || f.cmd.Process == nil {
			return
		}
		select {
		case <-f.processDone:
			return
		default:
		}
		_ = f.cmd.Process.Signal(os.Interrupt)
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-f.processDone:
		case <-timer.C:
			_ = f.cmd.Process.Kill()
			<-f.processDone
		}
	})
}

// pooFixtureBinary returns a cached poo binary at the pinned contract version,
// building it from a temporary Go module when the cache is empty.
func pooFixtureBinary(t *testing.T) string {
	t.Helper()

	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate poo fixture source file")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(sourceFile), "..", "..", ".."))
	cacheDir := filepath.Join(root, ".cache", "poo", pooFixtureVersion)
	cached := filepath.Join(cacheDir, "poo")
	if info, err := os.Stat(cached); err == nil && info.Mode().IsRegular() {
		return cached
	}

	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		cacheDir = t.TempDir()
		cached = filepath.Join(cacheDir, "poo")
	}
	goVersion := strings.TrimPrefix(runtime.Version(), "go")
	if !strings.HasPrefix(goVersion, "1.") {
		goVersion = "1.26.8"
	}
	moduleDir := t.TempDir()
	goMod := fmt.Sprintf(`module github.com/sdougbrown/derby-poobuild

go %s

require github.com/sdougbrown/poo %s

replace github.com/reeflective/readline => github.com/sdougbrown/readline v1.3.0-poo.8
`, goVersion, pooFixtureVersion)
	if err := os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatalf("write poo build module: %v", err)
	}

	built := filepath.Join(cacheDir, fmt.Sprintf(".poo-%d", time.Now().UnixNano()))
	cmd := exec.Command("go", "build", "-o", built, "github.com/sdougbrown/poo/cmd/poo")
	cmd.Dir = moduleDir
	cmd.Env = append(envWithout(os.Environ(), "GOWORK", "GOFLAGS"), "GOWORK=off", "GOFLAGS=-mod=mod")
	output, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.Remove(built)
		e2etest.SkipOrFailf(t, "cannot build poo %s for the external fixture (offline module cache?): %v\n%s", pooFixtureVersion, err, output)
	}
	if err := os.Rename(built, cached); err != nil {
		_ = os.Remove(built)
		if info, statErr := os.Stat(cached); statErr == nil && info.Mode().IsRegular() {
			return cached
		}
		t.Fatalf("cache built poo binary: %v", err)
	}
	return cached
}

func envWithout(env []string, keys ...string) []string {
	drop := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		drop[key] = struct{}{}
	}
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		if _, skip := drop[key]; skip {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}

func writePooFixtureSettings(t *testing.T, path, sessionDir string) {
	t.Helper()
	document := map[string]any{
		"version":    1,
		"session":    map[string]any{"mode": "logged", "dir": sessionDir},
		"permission": map[string]any{"unmatched": "ask"},
		"endpoints":  map[string]any{"fixture": map[string]any{"endpoint": "http://127.0.0.1:9/v1", "skip_probe": true}},
		"models":     map[string]any{"fixture": map[string]any{"endpoint": "fixture", "model_id": "fixture", "api": "chat_completions", "tools_mode": "native", "ops": []string{"chat"}, "inputs": []string{"text"}, "context_limit": 32768}},
		"roles":      map[string]any{"chat": "fixture"},
	}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatalf("write poo fixture settings: %v", err)
	}
}

func TestPooServerFixtureSmoke(t *testing.T) {
	f := startPooServerFixture(t)

	raw, err := f.call("poo/initialize", map[string]any{
		"protocol_versions": []int{1},
		"client": map[string]any{
			"name":    "derby-poo-fixture",
			"version": "test",
		},
	})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	var initialized struct {
		ProtocolVersion int `json:"protocol_version"`
	}
	if err := json.Unmarshal(raw, &initialized); err != nil {
		t.Fatalf("decode initialize result %s: %v", raw, err)
	}
	if initialized.ProtocolVersion != 1 {
		t.Fatalf("initialize negotiated protocol version %d, want 1", initialized.ProtocolVersion)
	}

	raw, err = f.call("session/list", map[string]any{"live_only": true})
	if err != nil {
		t.Fatalf("session/list: %v", err)
	}
	var listed struct {
		Sessions []json.RawMessage `json:"sessions"`
		HasMore  bool              `json:"has_more"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatalf("decode session/list result %s: %v", raw, err)
	}
	if len(listed.Sessions) != 0 || listed.HasMore {
		t.Fatalf("session/list live_only returned %d sessions (has_more=%t), want an empty page", len(listed.Sessions), listed.HasMore)
	}
}
