//go:build derby_e2e

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	ws "github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/sdougbrown/derby/bridge/internal/config"
)

const sessionTestOwner = "shared-store-test"

const (
	methodInitialize = "poo/initialize"
	methodCreate     = "session/create"
	methodFork       = "session/fork"
	methodList       = "session/list"
	methodLoad       = "session/load"
	methodAttach     = "session/attach"
	methodHistory    = "session/history"
	methodPrompt     = "run/prompt"
)

type e2eToolInfo struct {
	Name       string `json:"name"`
	Class      string `json:"class"`
	Background string `json:"background"`
}

type e2eLineage struct {
	SessionID string `json:"session_id"`
	Seq       int64  `json:"seq"`
}

type e2eSessionInfo struct {
	SessionID  string        `json:"session_id"`
	SessionDir string        `json:"session_dir,omitempty"`
	WorkingDir string        `json:"working_dir,omitempty"`
	Tools      []e2eToolInfo `json:"tools"`
	Lineage    *e2eLineage   `json:"lineage"`
}

type e2ePromptResult struct {
	RunID string `json:"run_id"`
}

type e2eSessionRow struct {
	SessionID  string `json:"session_id"`
	WorkingDir string `json:"working_dir"`
}

type e2eListResult struct {
	Sessions []e2eSessionRow `json:"sessions"`
	HasMore  bool            `json:"has_more"`
}

type e2eAttachResult struct {
	SessionID string `json:"session_id"`
	Opening   int64  `json:"opening"`
	Replayed  int64  `json:"replayed"`
}

type e2eHistoryItem struct {
	Seq  int64  `json:"seq"`
	Type string `json:"type"`
	Role string `json:"role"`
	Text string `json:"text"`
}

type e2eHistoryResult struct {
	Items   []e2eHistoryItem `json:"items"`
	HasMore bool             `json:"has_more"`
}

type e2eSettled struct {
	RunID  string `json:"run_id"`
	Reason string `json:"reason"`
}

func TestLoopbackOffersSameToolsAsPooServe(t *testing.T) {
	model, customize := fixtureSettingsModel()
	t.Cleanup(model.Close)
	fixture := startPooServerFixtureWith(t, customize)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cfg := testServeConfig(t)
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: fixture.socket}
	addr, stop := startSessionTestHost(t, ctx, cfg, sessionTestOwner)
	defer stop()
	derby := dialSessionTest(t, ctx, addr)

	dir := t.TempDir()
	cmd := exec.Command(fixture.binary, "serve", "--settings", fixture.settingsPath, "--working-dir", dir)
	cmd.Dir = fixture.workDir
	cmd.Env = fixture.env
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	mustReadFixture(t, err)
	stdout, err := cmd.StdoutPipe()
	mustReadFixture(t, err)
	mustReadFixture(t, cmd.Start())
	stopped := false
	stopCLI := func() {
		if stopped {
			return
		}
		stopped = true
		_ = stdin.Close()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("poo serve exit: %v\n%s", err, stderr.String())
			}
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	defer stopCLI()
	reader := bufio.NewReader(stdout)
	nextID := 0
	callCLI := func(method string, params any, out any) {
		t.Helper()
		nextID++
		request := map[string]any{"jsonrpc": "2.0", "id": nextID, "method": method}
		if params != nil {
			request["params"] = params
		}
		encoded, err := json.Marshal(request)
		mustReadFixture(t, err)
		_, err = stdin.Write(append(encoded, '\n'))
		mustReadFixture(t, err)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				t.Fatalf("read poo serve reply to %s: %v\n%s", method, err, stderr.String())
			}
			var response struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
				Error  *rpcError       `json:"error"`
			}
			if json.Unmarshal(line, &response) != nil || response.Method != "" {
				continue
			}
			if strings.TrimSpace(string(response.ID)) != strconv.Itoa(nextID) {
				continue
			}
			if response.Error != nil {
				t.Fatalf("%s refused: %v", method, response.Error)
			}
			if out != nil {
				mustReadFixture(t, json.Unmarshal(response.Result, out))
			}
			return
		}
	}
	callCLI(methodInitialize, map[string]any{
		"protocol_versions": []int{1},
		"client":            map[string]any{"name": "poo-serve-test", "version": "test"},
	}, nil)
	for _, profile := range []string{"", "search"} {
		var want e2eSessionInfo
		callCLI(methodCreate, map[string]any{"working_dir": dir, "profile": profile}, &want)
		var got e2eSessionInfo
		derby.call(methodCreate, map[string]any{"profile": profile, "working_dir": "-"}, &got)
		if !reflect.DeepEqual(got.Tools, want.Tools) {
			t.Errorf("profile %q tool offers differ: derbyd %v; poo serve %v", profile, got.Tools, want.Tools)
		}
	}
}

func findOwnerPooSettings(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("POO_SETTINGS"); path != "" {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		dirs = append(dirs, filepath.Join(xdg, "poo"))
	}
	dirs = append(dirs, filepath.Join(home, ".config", "poo"))
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, filepath.Join(home, "Library", "Application Support", "poo"))
	}
	for _, dir := range dirs {
		for _, name := range []string{"settings.json", "settings.yaml", "settings.yml", "settings.toml"} {
			path := filepath.Join(dir, name)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return path
			}
		}
	}
	t.Fatal("cannot discover the owner's poo settings")
	return ""
}

func startOwnerPooServer(t *testing.T, ctx context.Context, binary, socket string, args []string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = envWithout(os.Environ(), "POO_SERVER", "POO_SETTINGS")
	stderr := &lockedBuffer{}
	cmd.Stdout = io.Discard
	cmd.Stderr = stderr
	mustReadFixture(t, cmd.Start())
	done := make(chan struct{})
	var processMu sync.Mutex
	var processErr error
	go func() {
		err := cmd.Wait()
		processMu.Lock()
		processErr = err
		processMu.Unlock()
		close(done)
	}()
	exitErr := func() error {
		processMu.Lock()
		defer processMu.Unlock()
		return processErr
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := pooServerInfo(ctx, socket, "test"); err == nil {
			return
		}
		select {
		case <-done:
			t.Fatalf("poo server exited before listening: %v\n%s", exitErr(), stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("poo server did not listen on %s: %s", socket, stderr.String())
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			t.Fatal("poo server readiness timed out")
		case <-timer.C:
		}
	}
}

func TestLoopbackLivePooConfig(t *testing.T) {
	if os.Getenv("DERBY_LIVE_POO_CONFIG") != "1" || os.Getenv("CI") != "" {
		t.Skip("SKIP: real poo configuration requires DERBY_LIVE_POO_CONFIG=1 outside CI")
	}
	settingsPath := findOwnerPooSettings(t)
	dir := filepath.Join(t.TempDir(), "sessions")
	mustReadFixture(t, os.MkdirAll(dir, 0o700))
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	binary := pooFixtureBinary(t)
	socket := localPath(t)
	startOwnerPooServer(t, ctx, binary, socket, []string{"server", "--listen", socket, "--settings", settingsPath, "--session-dir", dir})

	root := privateTestRoot(t)
	cfg := readFixtureConfig(t, root)
	cfg.Roots.StateRoot = root
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: socket}
	addr, stop := startSessionTestHost(t, ctx, cfg, sessionTestOwner)
	defer stop()
	client := dialSessionTest(t, ctx, addr)
	for _, requested := range []string{"", "interactive"} {
		var created e2eSessionInfo
		client.call(methodCreate, map[string]any{"working_dir": "-", "profile": requested}, &created)
		if created.SessionID == "" || created.SessionDir != dir {
			t.Fatal("session/create did not use the private poo session copy")
		}
		if requested == "interactive" {
			found := false
			for _, tool := range created.Tools {
				if tool.Name == "avenor_spawn" {
					found = true
				}
			}
			if !found {
				t.Fatal("interactive did not offer a tool from the Avenor CLI registry manifest")
			}
		}
	}
}

func TestLoopbackSharesPooSessions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	model := newScriptedModel(
		scriptedAnswer{Text: "Derby answer"},
		scriptedAnswer{Text: "poo continuation"},
	)
	t.Cleanup(model.Close)
	fixture := startPooServerFixtureWith(t, func(settings string) string {
		return strings.Replace(settings, "http://127.0.0.1:9/v1", model.URL()+"/v1", 1)
	})
	fixture.initialize(t)

	root := privateTestRoot(t)
	cfg := readFixtureConfig(t, root)
	cfg.Roots.StateRoot = root
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: fixture.socket}
	project := filepath.Join(filepath.Dir(root), "project")
	mustReadFixture(t, os.Mkdir(project, 0o700))
	lock, err := openV2(cfg, func() error {
		catalog, err := openV2Catalog(cfg, true)
		if err != nil {
			return err
		}
		_, err = catalog.RegisterProject("demo", project, "Demo")
		return err
	})
	mustReadFixture(t, err)
	mustReadFixture(t, lock.Close())

	start := func() (string, func()) {
		t.Helper()
		return startSessionTestHost(t, ctx, cfg, sessionTestOwner)
	}
	addr, stop := start()
	client := dialSessionTest(t, ctx, addr)
	var created e2eSessionInfo
	client.call(methodCreate, map[string]any{"working_dir": "demo"}, &created)
	var prompt e2ePromptResult
	client.call(methodPrompt, map[string]any{"session_id": created.SessionID, "text": "start in Derby"}, &prompt)
	client.awaitRun(prompt.RunID)
	var forked e2eSessionInfo
	client.call(methodFork, map[string]any{"session_id": created.SessionID}, &forked)
	if forked.SessionID == "" || forked.SessionID == created.SessionID || forked.Lineage == nil {
		t.Fatal("Derby fork did not create a new session with lineage")
	}

	fixture = restartPooServerFixture(t, fixture)
	fixture.initialize(t)
	historyTexts := func() string {
		raw, err := fixture.call(methodHistory, map[string]any{"session_id": created.SessionID})
		mustReadFixture(t, err)
		var history e2eHistoryResult
		mustReadFixture(t, json.Unmarshal(raw, &history))
		var all strings.Builder
		for _, item := range history.Items {
			all.WriteString(item.Text)
			all.WriteString("\n")
		}
		return all.String()
	}
	if _, err := fixture.call(methodLoad, map[string]any{"session_id": created.SessionID}); err != nil {
		t.Fatalf("poo load while Derby holds the session: %v", err)
	}
	if history := historyTexts(); !strings.Contains(history, "Derby answer") {
		t.Fatal("poo did not read the Derby transcript")
	}
	raw, err := fixture.call(methodPrompt, map[string]any{"session_id": created.SessionID, "text": "continue in poo"})
	mustReadFixture(t, err)
	var continued e2ePromptResult
	mustReadFixture(t, json.Unmarshal(raw, &continued))
	if reason := fixture.awaitSettled(t, continued.RunID); reason != "end_turn" {
		t.Fatalf("poo continuation settled as %s", reason)
	}
	if history := historyTexts(); !strings.Contains(history, "poo continuation") {
		t.Fatal("poo did not continue the same session")
	}
	stop()

	raw, err = fixture.call(methodCreate, map[string]any{"working_dir": project})
	mustReadFixture(t, err)
	var fromPoo e2eSessionInfo
	mustReadFixture(t, json.Unmarshal(raw, &fromPoo))
	if fromPoo.SessionID == "" {
		t.Fatal("poo session create returned no ID")
	}
	addr, stop = start()
	defer stop()
	client = dialSessionTest(t, ctx, addr)
	var list e2eListResult
	client.call(methodList, map[string]any{"limit": 10}, &list)
	seen := false
	for _, row := range list.Sessions {
		seen = seen || row.SessionID == fromPoo.SessionID
	}
	if !seen {
		t.Fatal("Derby did not list the session created in poo")
	}
	var bindings struct{ Bindings []bindingView }
	client.call(bindingsMethod, map[string]any{"session_ids": []string{fromPoo.SessionID, created.SessionID, forked.SessionID}}, &bindings)
	if len(bindings.Bindings) != 2 || bindings.Bindings[0].ProjectID != "demo" || bindings.Bindings[1].ProjectID != "demo" {
		t.Fatal("poo session must be unbound, and the Derby fork must inherit the project")
	}
	var loaded e2eSessionInfo
	client.call(methodLoad, map[string]any{"session_id": fromPoo.SessionID}, &loaded)
	if loaded.SessionID != fromPoo.SessionID {
		t.Fatal("Derby did not load the unbound poo session")
	}
	var attached e2eAttachResult
	client.call(methodAttach, map[string]any{"session_id": fromPoo.SessionID}, &attached)
	if attached.SessionID != fromPoo.SessionID {
		t.Fatal("Derby did not attach the unbound poo session")
	}
}

func startSessionTestHost(t *testing.T, ctx context.Context, cfg config.Config, owner string) (string, func()) {
	t.Helper()
	life, cancel := context.WithCancel(ctx)
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() {
		done <- serveV2(life, cfg, "test", serveOptions{lookupEnv: testPooLookupForConfig(cfg), listen: func(context.Context) (ingress, error) {
			entry, err := loopbackIngress("127.0.0.1:0", loopbackTestOwnerCheck{value: owner})
			if err == nil {
				ready <- entry.url
			}
			return entry, err
		}}, io.Discard)
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				mustReadFixture(t, err)
			case <-ctx.Done():
				t.Error("derbyd did not stop")
			}
		})
	}
	select {
	case addr := <-ready:
		t.Cleanup(stop)
		return addr, stop
	case err := <-done:
		cancel()
		if os.Getenv("DERBY_LIVE_POO_CONFIG") == "1" {
			t.Fatalf("derbyd stopped before listening (%T)", err)
		}
		t.Fatalf("derbyd stopped before listening: %v", err)
	case <-ctx.Done():
		cancel()
		t.Fatal("derbyd never listened")
	}
	return "", func() {}
}

type sessionTestClient struct {
	t       *testing.T
	ctx     context.Context
	conn    *ws.Conn
	id      int
	settled map[string]e2eSettled
}

func dialSessionTest(t *testing.T, ctx context.Context, addr string) *sessionTestClient {
	t.Helper()
	conn, _, err := ws.Dial(ctx, "ws://"+addr+"/ws", &ws.DialOptions{HTTPHeader: http.Header{"X-Test-Owner": []string{sessionTestOwner}}})
	mustReadFixture(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	c := &sessionTestClient{t: t, ctx: ctx, conn: conn, settled: make(map[string]e2eSettled)}
	c.call(methodInitialize, map[string]any{"protocol_versions": []int{1}, "client": map[string]any{"name": "session-test", "version": "test"}}, nil)
	return c
}

func (c *sessionTestClient) call(method string, params, out any) {
	c.t.Helper()
	if err := c.request(method, params, out); err != nil {
		c.t.Fatalf("%s refused: %v (%s)", method, err, err.Data)
	}
}

func (c *sessionTestClient) request(method string, params, out any) *rpcError {
	c.t.Helper()
	c.id++
	message := map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method}
	if params != nil {
		message["params"] = params
	}
	mustReadFixture(c.t, wsjson.Write(c.ctx, c.conn, message))
	for {
		response := c.read()
		if string(response.ID) != strconv.Itoa(c.id) {
			continue
		}
		if response.Error == nil && out != nil {
			mustReadFixture(c.t, json.Unmarshal(response.Result, out))
		}
		return response.Error
	}
}

type e2eResponse struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func (c *sessionTestClient) readRaw() (e2eResponse, *e2eSettled) {
	c.t.Helper()
	for {
		var message struct {
			e2eResponse
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		mustReadFixture(c.t, wsjson.Read(c.ctx, c.conn, &message))
		if message.Method == "event" {
			var event struct {
				Type string `json:"type"`
				e2eSettled
			}
			if json.Unmarshal(message.Params, &event) == nil && event.Type == "run.settled" {
				settled := event.e2eSettled
				return e2eResponse{}, &settled
			}
			continue
		}
		if message.Method != "" {
			continue
		}
		return message.e2eResponse, nil
	}
}

func (c *sessionTestClient) read() e2eResponse {
	c.t.Helper()
	for {
		response, settled := c.readRaw()
		if settled != nil {
			c.settled[settled.RunID] = *settled
			continue
		}
		return response
	}
}

func (c *sessionTestClient) awaitRun(run string) {
	c.t.Helper()
	for {
		if settled, ok := c.settled[run]; ok {
			if settled.Reason != "end_turn" {
				c.t.Fatalf("unexpected run outcome: %s", settled.Reason)
			}
			return
		}
		_, settled := c.readRaw()
		if settled != nil {
			c.settled[settled.RunID] = *settled
		}
	}
}
