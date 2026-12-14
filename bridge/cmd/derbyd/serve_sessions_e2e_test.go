//go:build derby_e2e

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	ws "github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	pooconfig "github.com/sdougbrown/poo/config"
	"github.com/sdougbrown/poo/server"
	"github.com/sdougbrown/poo/session"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/conformance"
	"github.com/sdougbrown/poo/wire/protocol"
)

const sessionTestOwner = "shared-store-test"

func TestLoopbackLivePooConfig(t *testing.T) {
	if os.Getenv("DERBY_LIVE_POO_CONFIG") != "1" || os.Getenv("CI") != "" {
		t.Skip("SKIP: real poo configuration requires DERBY_LIVE_POO_CONFIG=1 outside CI")
	}
	t.Setenv(pooconfig.EnvSettings, "")
	t.Chdir(t.TempDir())
	path, err := pooconfig.FindSettings("", "")
	if err != nil || path == "" {
		t.Fatal("cannot discover the owner's poo settings")
	}
	settings, err := pooconfig.Load(path)
	if err != nil {
		t.Fatalf("cannot load the owner's poo settings (%T)", err)
	}
	root := privateTestRoot(t)
	opts := baseServerOptions(settings, root, "test")
	profile, err := pooconfig.ResolveProfileName(pooconfig.BuildOptions{
		Settings: settings, Profiles: opts.Profiles, DefaultProfile: opts.DefaultProfile,
	})
	if err != nil {
		t.Fatalf("cannot resolve the owner's poo profile (%T)", err)
	}
	t.Logf("owner settings loaded; poo serve profile is %s", profile)
	source, err := pooconfig.SessionDirectory(settings, pooconfig.Overrides{})
	if err != nil {
		t.Fatal("cannot resolve the owner's poo session directory")
	}
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.CopyFS(dir, os.DirFS(source)); err != nil {
		t.Fatalf("cannot make a private copy of poo's session directory (%T)", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	addr, stop := startSessionTestHost(t, ctx, root, path, func(opts *server.Options) {
		opts.Overrides.SessionDir = dir
	})
	defer stop()
	client := dialSessionTest(t, ctx, addr)
	var created protocol.SessionInfo
	client.call(protocol.MethodSessionCreate, protocol.CreateParams{WorkingDir: "-"}, &created)
	if created.SessionID == "" || created.SessionDir != dir {
		t.Fatal("session/create did not use the private poo session copy")
	}
}

func TestLoopbackSharesPooSessions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	model := conformance.NewFakeEndpoint(
		conformance.ScriptedAnswer{Text: "Derby answer"},
		conformance.ScriptedAnswer{Text: "poo continuation"},
	)
	defer model.Close()
	fixture := t.TempDir()
	settingsPath := filepath.Join(fixture, "settings.json")
	sessions := filepath.Join(fixture, "poo-sessions")
	mustReadFixture(t, model.WriteSettings(settingsPath, "fixture", 32768, map[string]any{
		"profile": "base",
		"session": map[string]string{"dir": sessions},
	}))
	root := privateTestRoot(t)
	cfg := readFixtureConfig(t, root)
	cfg.Roots.StateRoot = root
	project := filepath.Join(filepath.Dir(root), "project")
	mustReadFixture(t, os.Mkdir(project, 0o700))
	lock, err := openV2(cfg, func() error {
		catalog, err := openV2Catalog(cfg, "test", true)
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
		return startSessionTestHost(t, ctx, root, settingsPath, nil)
	}
	addr, stop := start()
	client := dialSessionTest(t, ctx, addr)
	var created protocol.SessionInfo
	client.call(protocol.MethodSessionCreate, protocol.CreateParams{WorkingDir: "demo"}, &created)
	var prompt protocol.PromptResult
	client.call(protocol.MethodRunPrompt, protocol.PromptParams{SessionID: created.SessionID, Text: "start in Derby"}, &prompt)
	client.awaitRun(prompt.RunID)
	var forked protocol.SessionInfo
	client.call(protocol.MethodSessionFork, protocol.ForkParams{SessionID: created.SessionID}, &forked)
	if forked.SessionID == "" || forked.SessionID == created.SessionID || forked.Lineage == nil {
		t.Fatal("Derby fork did not create a new session with lineage")
	}
	settings, err := pooconfig.Load(settingsPath)
	mustReadFixture(t, err)
	poo, err := server.New(baseServerOptions(settings, project, "test-poo"))
	mustReadFixture(t, err)
	_, _, err = poo.Load(ctx, protocol.LoadParams{SessionID: created.SessionID}, wire.FactoryEnv{})
	if !errors.Is(err, session.ErrSessionLocked) {
		t.Fatalf("poo load while Derby holds the session: %v", err)
	}
	stop()

	continued, opening, err := poo.Load(ctx, protocol.LoadParams{SessionID: created.SessionID}, wire.FactoryEnv{})
	mustReadFixture(t, err)
	t.Cleanup(func() { _ = errors.Join(continued.Close(), opening.Release()) })
	if opening.SessionDir != sessions || continued.ID() != created.SessionID {
		t.Fatal("poo did not reopen Derby's session in the configured directory")
	}
	if history, err := json.Marshal(opening.Records()); err != nil || !bytes.Contains(history, []byte("Derby answer")) {
		t.Fatal("poo did not read the Derby transcript")
	}
	run, err := continued.Prompt(ctx, "continue in poo")
	mustReadFixture(t, err)
	result, err := continued.WaitRun(ctx, run)
	mustReadFixture(t, err)
	if result.Reason != "end_turn" {
		t.Fatalf("poo continuation settled as %s", result.Reason)
	}
	if data, err := json.Marshal(opening.Records()); err != nil || !bytes.Contains(data, []byte("poo continuation")) {
		t.Fatal("poo did not continue the same session")
	}
	mustReadFixture(t, errors.Join(continued.Close(), opening.Release()))

	fromPoo, pooOpening, err := poo.Create(ctx, protocol.CreateParams{}, wire.FactoryEnv{})
	mustReadFixture(t, err)
	t.Cleanup(func() { _ = errors.Join(fromPoo.Close(), pooOpening.Release()) })
	addr, stop = start()
	defer stop()
	client = dialSessionTest(t, ctx, addr)
	var list protocol.ListResult
	client.call(protocol.MethodSessionList, protocol.ListParams{Limit: 10}, &list)
	seen := false
	for _, row := range list.Sessions {
		seen = seen || row.SessionID == fromPoo.ID()
	}
	if !seen {
		t.Fatal("Derby did not list the session created in poo")
	}
	var bindings struct{ Bindings []bindingView }
	client.call(bindingsMethod, map[string][]string{"session_ids": {fromPoo.ID(), created.SessionID, forked.SessionID}}, &bindings)
	if len(bindings.Bindings) != 2 || bindings.Bindings[0].ProjectID != "demo" || bindings.Bindings[1].ProjectID != "demo" {
		t.Fatal("poo session must be unbound, and the Derby fork must inherit the project")
	}
	request := protocol.LoadParams{SessionID: fromPoo.ID()}
	if refusal := client.request(protocol.MethodSessionLoad, request, nil); refusal == nil || refusal.Data.Code != session.CodeSessionLocked {
		t.Fatalf("Derby load while poo holds the session: %v", refusal)
	}
	mustReadFixture(t, errors.Join(fromPoo.Close(), pooOpening.Release()))
	var loaded protocol.SessionInfo
	client.call(protocol.MethodSessionLoad, request, &loaded)
	if loaded.SessionID != fromPoo.ID() {
		t.Fatal("Derby did not load the unbound poo session")
	}
	var attached protocol.AttachResult
	client.call(protocol.MethodSessionAttach, protocol.AttachParams{SessionID: fromPoo.ID()}, &attached)
}

func startSessionTestHost(t *testing.T, ctx context.Context, root, settings string, decorate func(*server.Options)) (string, func()) {
	t.Helper()
	cfg := readFixtureConfig(t, root)
	cfg.Roots.StateRoot = root
	life, cancel := context.WithCancel(ctx)
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() {
		done <- serveV2(life, cfg, "test", serveOptions{settingsPath: settings, decorate: decorate, listen: func(context.Context) (ingress, error) {
			entry, err := loopbackIngress("127.0.0.1:0", loopbackTestOwnerCheck{value: sessionTestOwner})
			if err == nil {
				ready <- entry.url
			}
			return entry, err
		}}, io.Discard)
	}()
	stop := func() {
		cancel()
		select {
		case err := <-done:
			mustReadFixture(t, err)
		case <-ctx.Done():
			t.Error("derbyd did not stop")
		}
	}
	select {
	case addr := <-ready:
		stopped := false
		once := func() {
			if !stopped {
				stopped = true
				stop()
			}
		}
		t.Cleanup(once)
		return addr, once
	case err := <-done:
		cancel()
		if os.Getenv("DERBY_LIVE_POO_CONFIG") == "1" {
			var refusal *pooconfig.Error
			if errors.As(err, &refusal) && refusal.Field == "profile" {
				t.Fatalf("derbyd could not build the owner's profile (%s); see upstream composition blocker", refusal.Code)
			}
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
	settled map[string]protocol.Settled
}

func dialSessionTest(t *testing.T, ctx context.Context, addr string) *sessionTestClient {
	t.Helper()
	conn, _, err := ws.Dial(ctx, "ws://"+addr+"/ws", &ws.DialOptions{HTTPHeader: http.Header{"X-Test-Owner": []string{sessionTestOwner}}})
	mustReadFixture(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	c := &sessionTestClient{t: t, ctx: ctx, conn: conn, settled: make(map[string]protocol.Settled)}
	c.call(protocol.MethodInitialize, protocol.InitializeParams{ProtocolVersions: []int{1}, Client: protocol.Client{Name: "session-test", Version: "test"}}, nil)
	return c
}

func (c *sessionTestClient) call(method string, params, out any) {
	c.t.Helper()
	if err := c.request(method, params, out); err != nil {
		c.t.Fatalf("%s refused: %s", method, err.Data.Code)
	}
}

func (c *sessionTestClient) request(method string, params, out any) *protocol.Error {
	c.t.Helper()
	c.id++
	id, err := json.Marshal(c.id)
	mustReadFixture(c.t, err)
	raw, err := json.Marshal(params)
	mustReadFixture(c.t, err)
	mustReadFixture(c.t, wsjson.Write(c.ctx, c.conn, protocol.Request{JSONRPC: "2.0", ID: id, Method: method, Params: raw}))
	for {
		response := c.read()
		if bytes.Equal(response.ID, id) {
			if response.Error == nil && out != nil {
				mustReadFixture(c.t, json.Unmarshal(response.Result, out))
			}
			return response.Error
		}
	}
}

func (c *sessionTestClient) read() protocol.Response {
	c.t.Helper()
	var message struct {
		protocol.Response
		Method string
		Params json.RawMessage
	}
	mustReadFixture(c.t, wsjson.Read(c.ctx, c.conn, &message))
	if message.Method == protocol.MethodEvent {
		var event struct {
			Type string
			protocol.Settled
		}
		mustReadFixture(c.t, json.Unmarshal(message.Params, &event))
		if event.Type == "run.settled" {
			c.settled[event.RunID] = event.Settled
		}
	}
	return message.Response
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
		c.read()
	}
}
