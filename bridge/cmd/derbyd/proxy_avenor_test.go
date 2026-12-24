package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"github.com/sdougbrown/derby/bridge/internal/harness"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type cmdEngineSupervisor struct {
	fs *avenortest.Supervisor
}

func (s *cmdEngineSupervisor) Ensure(ctx context.Context) (*avenor.Control, string, error) {
	control, err := avenor.DialOwner(ctx, s.fs.Path())
	if err != nil {
		return nil, "", err
	}
	return control, control.CapabilityID(), nil
}

func (s *cmdEngineSupervisor) Attach(ctx context.Context) (*avenor.Control, string, error) {
	control, err := avenor.DialOwner(ctx, s.fs.Path())
	if err != nil {
		return nil, "", err
	}
	return control, control.CapabilityID(), nil
}

type avProxyEnv struct {
	t        *testing.T
	root     string
	bindings *store.Bindings
	gate     *sessionGate
	engine   *harness.Manager
	fs       *avenortest.Supervisor
	up       *fakeUpstream
	conn     *fakeUpstreamConn
	ws       *websocket.Conn
}

func newAVProxyEnv(t *testing.T, initResult string) (*avProxyEnv, *fakeUpstreamConn, *fakeUpstream) {
	t.Helper()
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	fs := avenortest.NewAt(t, filepath.Join(root, "avenor", "derby.sock"))
	eng, err := harness.NewManager(context.Background(), harness.Options{
		StateRoot:  root,
		Supervisor: &cmdEngineSupervisor{fs: fs},
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	gate.engine = eng
	ext := derbyExtension{bindings: bindings, engine: eng}
	up := newFakeUpstream()
	p := newProxy(up, ext, "test-version")
	p.gate = gate
	p.avenor = &avenorRouter{engine: eng, gate: gate, bindings: bindings}
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)
	env := &avProxyEnv{t: t, root: root, bindings: bindings, gate: gate, engine: eng, fs: fs, up: up, conn: conn}
	initializeWS(t, ws, conn, initResult)
	env.ws = ws
	return env, conn, up
}

func initializeWS(t *testing.T, ws *websocket.Conn, conn *fakeUpstreamConn, initResult string) {
	t.Helper()
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"test","version":"1","capabilities":{"permission_answers":true,"live_state":true}},"protocol_versions":[1]}}`)
	line := awaitUpstreamWrite(t, conn)
	req := decodeRawMap(t, line)
	if string(req["method"]) != `"poo/initialize"` {
		t.Fatalf("upstream method = %s", req["method"])
	}
	if initResult == "" {
		initResult = fakeInitializeResult
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req["id"], initResult))
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error != nil || string(reply.ID) != `"init"` {
		t.Fatalf("initialize reply = %+v", reply)
	}
}

func readWSReply(t *testing.T, ws *websocket.Conn, id string) testFrame {
	t.Helper()
	deadline := time.NewTimer(testProxyWait)
	defer deadline.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for reply %s", id)
		default:
		}
		frame := decodeTestFrame(t, readWSFrame(t, ws))
		if len(frame.Method) == 0 && string(frame.ID) == `"`+id+`"` {
			return frame
		}
		if len(frame.ID) != 0 && string(frame.ID) == `"`+id+`"` {
			return frame
		}
	}
}

func wsRequest(t *testing.T, ws *websocket.Conn, id, method string, params any) testFrame {
	t.Helper()
	body := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		body["params"] = params
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	writeWSFrame(t, ws, string(data))
	return readWSReply(t, ws, id)
}

func TestProxyRoutesAvSessionsToEngine(t *testing.T) {
	env, conn, _ := newAVProxyEnv(t, "")
	ws := env.ws
	beforeWrites := len(conn.written())
	if beforeWrites != 1 {
		t.Fatalf("upstream writes after initialize = %d, want 1", beforeWrites)
	}
	created := wsRequest(t, ws, "create", "derby/harness.create", map[string]any{"harness": "agy", "working_dir": "-"})
	if created.Error != nil {
		t.Fatalf("harness.create: %+v", created.Error)
	}
	var info harness.SessionInfo
	if err := json.Unmarshal(created.Result, &info); err != nil {
		t.Fatalf("create result %s: %v", created.Result, err)
	}
	if !strings.HasPrefix(info.SessionID, "av-") || info.Mode != "logged" || info.Opening <= 0 {
		t.Fatalf("SessionInfo = %+v", info)
	}
	if writes := conn.written(); len(writes) != beforeWrites {
		t.Fatalf("harness.create reached upstream: %q", writes[beforeWrites:])
	}
	row, ok := env.bindings.Lookup(info.SessionID)
	if !ok || row.Harness != "agy" || row.ProjectID != "" || row.Deleted {
		t.Fatalf("binding = %+v ok=%v", row, ok)
	}
	bindingsReply := wsRequest(t, ws, "bindings", "derby/conversations.bindings", map[string]any{"session_ids": []string{info.SessionID}})
	if bindingsReply.Error != nil {
		t.Fatalf("bindings: %+v", bindingsReply.Error)
	}
	if !strings.Contains(string(bindingsReply.Result), `"harness":"agy"`) {
		t.Fatalf("bindings result = %s, want harness agy", bindingsReply.Result)
	}

	prompt := wsRequest(t, ws, "prompt", "run/prompt", map[string]any{"session_id": info.SessionID, "text": "hello"})
	if prompt.Error != nil {
		t.Fatalf("prompt: %+v", prompt.Error)
	}
	var pr struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(prompt.Result, &pr); err != nil || pr.RunID == "" {
		t.Fatalf("prompt result = %s (%v)", prompt.Result, err)
	}
	if writes := conn.written(); len(writes) != beforeWrites {
		t.Fatalf("av run/prompt reached upstream: %q", writes[beforeWrites:])
	}
	spawns := env.fs.SpawnRequests()
	if len(spawns) != 1 || spawns[0].Params["backend"] != "agy" {
		t.Fatalf("spawns = %+v", spawns)
	}

	unsupported := wsRequest(t, ws, "msg", "run/message", map[string]any{"session_id": info.SessionID, "text": "steer"})
	if unsupported.Error == nil || rpcDataCode(unsupported.Error.Data) != "unsupported" ||
		!strings.Contains(unsupported.Error.Message, "run/message") {
		t.Fatalf("run/message on av session = %+v", unsupported.Error)
	}
	if writes := conn.written(); len(writes) != beforeWrites {
		t.Fatalf("unsupported av method reached upstream: %q", writes[beforeWrites:])
	}

	history := wsRequest(t, ws, "history", "session/history", map[string]any{"session_id": info.SessionID})
	if history.Error != nil {
		t.Fatalf("history: %+v", history.Error)
	}
	var hr struct {
		Items []harness.HistoryItem `json:"items"`
	}
	if err := json.Unmarshal(history.Result, &hr); err != nil || len(hr.Items) == 0 || hr.Items[0].Role == nil || *hr.Items[0].Role != "user" {
		t.Fatalf("history result = %s (%v)", history.Result, err)
	}

	attached := wsRequest(t, ws, "attach", "session/attach", map[string]any{"session_id": info.SessionID, "after_seq": 0})
	if attached.Error != nil {
		t.Fatalf("attach: %+v", attached.Error)
	}
	var ar struct {
		Opening          int64 `json:"opening"`
		Replayed         int   `json:"replayed"`
		HistoryBeforeSeq int64 `json:"history_before_seq"`
	}
	if err := json.Unmarshal(attached.Result, &ar); err != nil || ar.Opening <= 0 || ar.Replayed < 2 {
		t.Fatalf("attach result = %s (%v)", attached.Result, err)
	}

	caps := wsRequest(t, ws, "caps-av", "derby/session.caps", map[string]any{"session_id": info.SessionID})
	if caps.Error != nil {
		t.Fatalf("session.caps: %+v", caps.Error)
	}
	var sc harness.SessionCaps
	if err := json.Unmarshal(caps.Result, &sc); err != nil {
		t.Fatalf("caps result %s: %v", caps.Result, err)
	}
	if !sc.Interrupt || sc.Steer || sc.Fork || sc.Attachments || sc.ConfigureModel || sc.Subthreads {
		t.Fatalf("agy caps = %+v", sc)
	}
	if writes := conn.written(); len(writes) != beforeWrites {
		t.Fatalf("av caps reached upstream: %q", writes[beforeWrites:])
	}
}

func TestUnknownAvIDNotFound(t *testing.T) {
	env, conn, _ := newAVProxyEnv(t, "")
	ws := env.ws
	beforeWrites := len(conn.written())
	unknown := "av-01ARZ3NDEKTSV4RRFFQ69G5FA0"
	malformed := "av-not-a-ulid"
	cases := []struct {
		id     string
		method string
		params any
	}{
		{"load", "session/load", map[string]any{"session_id": unknown}},
		{"attach", "session/attach", map[string]any{"session_id": unknown}},
		{"history", "session/history", map[string]any{"session_id": unknown}},
		{"prompt", "run/prompt", map[string]any{"session_id": unknown, "text": "hi"}},
		{"caps", "derby/session.caps", map[string]any{"session_id": unknown}},
		{"malformed", "session/load", map[string]any{"session_id": malformed}},
		{"unsupported", "session/get", map[string]any{"session_id": unknown}},
	}
	for _, tc := range cases {
		reply := wsRequest(t, ws, tc.id, tc.method, tc.params)
		if reply.Error == nil {
			t.Fatalf("%s unknown av id succeeded: %s", tc.method, reply.Result)
		}
		if rpcDataCode(reply.Error.Data) != "session_not_found" {
			t.Fatalf("%s %s error = %+v, want session_not_found", tc.method, tc.id, reply.Error)
		}
	}
	if writes := conn.written(); len(writes) != beforeWrites {
		t.Fatalf("unknown av id reached upstream: %q", writes[beforeWrites:])
	}
	if _, err := os.Stat(filepath.Join(env.root, "avenor-sessions", unknown)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unknown av id touched filesystem: %v", err)
	}
}

func TestSessionCapsNativeAndAgy(t *testing.T) {
	withFork := `{"protocol_version":1,"build":{"name":"poo","version":"v0.34.1","poo_version":"v0.34.1"},"profiles":[],"default_profile":"base","models":{},"capabilities":{"decider":false,"compaction":true,"feeds":true,"jobs":true,"history_origin":true,"attachment_refs":false,"fork":true}}`
	withoutFork := fakeInitializeResult
	for _, tc := range []struct {
		name     string
		init     string
		wantFork bool
	}{
		{"fork available", withFork, true},
		{"fork unavailable", withoutFork, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, conn, _ := newAVProxyEnv(t, tc.init)
			ws := env.ws
			beforeWrites := len(conn.written())
			reply := wsRequest(t, ws, "caps-native", "derby/session.caps", map[string]any{"session_id": "native-session"})
			if reply.Error != nil {
				t.Fatalf("native caps: %+v", reply.Error)
			}
			var caps struct {
				Steer          bool `json:"steer"`
				Interrupt      bool `json:"interrupt"`
				Fork           bool `json:"fork"`
				Attachments    bool `json:"attachments"`
				ConfigureModel bool `json:"configure_model"`
				Subthreads     bool `json:"subthreads"`
			}
			if err := json.Unmarshal(reply.Result, &caps); err != nil {
				t.Fatal(err)
			}
			if !caps.Steer || !caps.Interrupt || caps.Fork != tc.wantFork || !caps.Attachments || !caps.ConfigureModel || caps.Subthreads {
				t.Fatalf("native caps = %+v", caps)
			}
			if writes := conn.written(); len(writes) != beforeWrites {
				t.Fatalf("native caps reached upstream: %q", writes[beforeWrites:])
			}

			created := wsRequest(t, ws, "create", "derby/harness.create", map[string]any{"harness": "agy", "working_dir": "-"})
			if created.Error != nil {
				t.Fatalf("harness.create: %+v", created.Error)
			}
			var info harness.SessionInfo
			if err := json.Unmarshal(created.Result, &info); err != nil {
				t.Fatal(err)
			}
			agyReply := wsRequest(t, ws, "caps-agy", "derby/session.caps", map[string]any{"session_id": info.SessionID})
			if agyReply.Error != nil {
				t.Fatalf("agy caps: %+v", agyReply.Error)
			}
			var agy harness.SessionCaps
			if err := json.Unmarshal(agyReply.Result, &agy); err != nil {
				t.Fatal(err)
			}
			if !agy.Interrupt || agy.Steer || agy.Fork || agy.Attachments || agy.ConfigureModel || agy.Subthreads {
				t.Fatalf("agy caps = %+v", agy)
			}
		})
	}
}

type nativeListRow struct {
	id   string
	live bool
	raw  string
}

type nativeListRequest struct {
	Limit    int    `json:"limit"`
	Before   string `json:"before"`
	LiveOnly bool   `json:"live_only"`
}

type nativeListRecorder struct {
	mu       sync.Mutex
	requests []nativeListRequest
}

func serveNativeList(t *testing.T, conn *fakeUpstreamConn, rows []nativeListRow) *nativeListRecorder {
	t.Helper()
	sortNativeRows(rows)
	rec := &nativeListRecorder{}
	stop := make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() {
		once.Do(func() { close(stop) })
		<-done
	})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case line := <-conn.wrote:
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				if json.Unmarshal(line, &req) != nil || req.Method != "session/list" {
					continue
				}
				var p nativeListRequest
				if len(req.Params) > 0 {
					_ = json.Unmarshal(req.Params, &p)
				}
				rec.mu.Lock()
				rec.requests = append(rec.requests, p)
				rec.mu.Unlock()
				if p.Limit <= 0 {
					p.Limit = 50
				}
				if p.Limit > 500 {
					p.Limit = 500
				}
				var filtered []nativeListRow
				for _, row := range rows {
					if p.Before != "" && row.id >= p.Before {
						continue
					}
					if p.LiveOnly && !row.live {
						continue
					}
					filtered = append(filtered, row)
				}
				hasMore := len(filtered) > p.Limit
				if hasMore {
					filtered = filtered[:p.Limit]
				}
				var b strings.Builder
				b.WriteString(`{"jsonrpc":"2.0","id":`)
				b.Write(req.ID)
				b.WriteString(`,"result":{"sessions":[`)
				for i, row := range filtered {
					if i > 0 {
						b.WriteByte(',')
					}
					b.WriteString(row.raw)
				}
				b.WriteString(`],"has_more":`)
				if hasMore {
					b.WriteString("true")
				} else {
					b.WriteString("false")
				}
				b.WriteString(`}}`)
				select {
				case conn.toProxy <- []byte(b.String()):
				case <-conn.closed:
					return
				case <-stop:
					return
				}
			}
		}
	}()
	return rec
}

func sortNativeRows(rows []nativeListRow) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j].id > rows[j-1].id; j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}

func TestSessionListMergesSources(t *testing.T) {
	env, _conn, _ := newAVProxyEnv(t, "")
	ctx := context.Background()
	work := t.TempDir()
	info1, err1 := env.engine.Create(ctx, harness.CreateRequest{Harness: "agy", WorkingDir: work, ProjectID: "proj"}, nil)
	if err1 != nil {
		t.Fatalf("create av 1: %v", err1)
	}
	info2, err2 := env.engine.Create(ctx, harness.CreateRequest{Harness: "agy", WorkingDir: work, ProjectID: "proj"}, nil)
	if err2 != nil {
		t.Fatalf("create av 2: %v", err2)
	}
	avHigh, avLow := info1, info2
	if avLow.SessionID > avHigh.SessionID {
		avHigh, avLow = avLow, avHigh
	}
	promptRaw, _ := json.Marshal(map[string]any{"session_id": avHigh.SessionID, "text": "make live"})
	if _, rerr := env.engine.Dispatch("run/prompt", promptRaw, nil); rerr != nil {
		t.Fatalf("prompt av high: %v", rerr)
	}

	// Native list responder is installed on a fresh proxy connection, because
	// the env connection was used only for initialize.
	upRows := []nativeListRow{
		{id: "zzz", live: true, raw: `{"session_id":"zzz","working_dir":"/w/zzz","mode":"logged","created_at":"2026-01-01T00:00:00Z","open":true}`},
		{id: "a00", live: false, raw: `{"session_id":"a00","working_dir":"/w/a00","mode":"logged","created_at":"2026-01-01T00:00:00Z","open":false}`},
		{id: "000", live: true, raw: `{"session_id":"000","working_dir":"/w/000","mode":"logged","created_at":"2026-01-01T00:00:00Z","open":true}`},
	}
	serveNativeList(t, _conn, upRows)
	ws := env.ws

	list := func(clientID string, params map[string]any) ([]map[string]any, bool) {
		t.Helper()
		reply := wsRequest(t, ws, clientID, "session/list", params)
		if reply.Error != nil {
			t.Fatalf("session/list %v: %+v", params, reply.Error)
		}
		var page struct {
			Sessions []json.RawMessage `json:"sessions"`
			HasMore  bool              `json:"has_more"`
		}
		if err := json.Unmarshal(reply.Result, &page); err != nil {
			t.Fatal(err)
		}
		out := make([]map[string]any, 0, len(page.Sessions))
		for _, row := range page.Sessions {
			var fields map[string]any
			if err := json.Unmarshal(row, &fields); err != nil {
				t.Fatal(err)
			}
			out = append(out, fields)
		}
		return out, page.HasMore
	}
	ids := func(rows []map[string]any) []string {
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row["session_id"].(string))
		}
		return out
	}

	page1, more1 := list("l1", map[string]any{"limit": 2})
	if got, want := ids(page1), []string{"zzz", avHigh.SessionID}; !reflectStringSlice(got, want) || !more1 {
		t.Fatalf("page1 = %v more=%v, want %v true", got, more1, want)
	}
	if page1[1]["mode"] != "logged" || page1[1]["live"] != true || page1[1]["running"] != true || page1[1]["open"] != true {
		t.Fatalf("live av row = %#v", page1[1])
	}
	page2, more2 := list("l2", map[string]any{"limit": 2, "before": avHigh.SessionID})
	if got, want := ids(page2), []string{avLow.SessionID, "a00"}; !reflectStringSlice(got, want) || !more2 {
		t.Fatalf("page2 = %v more=%v, want %v true", got, more2, want)
	}
	if page2[0]["live"] != false || page2[0]["running"] != false {
		t.Fatalf("idle av row = %#v", page2[0])
	}
	page3, more3 := list("l3", map[string]any{"limit": 2, "before": "a00"})
	if got, want := ids(page3), []string{"000"}; !reflectStringSlice(got, want) || more3 {
		t.Fatalf("page3 = %v more=%v, want %v false", got, more3, want)
	}
	live1, moreL1 := list("l4", map[string]any{"limit": 2, "live_only": true})
	if got, want := ids(live1), []string{"zzz", avHigh.SessionID}; !reflectStringSlice(got, want) || !moreL1 {
		t.Fatalf("live page1 = %v more=%v, want %v true", got, moreL1, want)
	}
	live2, moreL2 := list("l5", map[string]any{"limit": 2, "before": avHigh.SessionID, "live_only": true})
	if got, want := ids(live2), []string{"000"}; !reflectStringSlice(got, want) || moreL2 {
		t.Fatalf("live page2 = %v more=%v, want %v false", got, moreL2, want)
	}
}

func reflectStringSlice(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestHarnessCapabilityAdvertisement(t *testing.T) {
	empty := t.TempDir()
	t.Setenv("PATH", empty)
	ext := derbyExtension{engine: new(harness.Manager)}
	if _, ok := ext.Capabilities()["derby.harness"]; ok {
		t.Fatal("derby.harness advertised without binaries on PATH")
	}
	bin := t.TempDir()
	for _, name := range []string{"agy", "avenor"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	capability, ok := ext.Capabilities()["derby.harness"]
	if !ok {
		t.Fatal("derby.harness missing with agy and avenor on PATH")
	}
	data, _ := json.Marshal(capability)
	if string(data) != `{"harnesses":["agy"],"models":true,"usage":true,"version":1}` {
		t.Fatalf("derby.harness capability = %s", data)
	}
}

func newCatalogProxy(t *testing.T, surface *harnessCatalogSurface) (*websocket.Conn, *fakeUpstreamConn) {
	t.Helper()
	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{catalogSurface: surface}, "test-version")
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)
	initializeWS(t, ws, conn, "")
	return ws, conn
}

func TestHarnessCatalogProxyModelsUsageAndUnsupported(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var commands []harness.CatalogCommand
	surface := &harnessCatalogSurface{
		prober: harness.NewCatalogProber(),
		options: harness.CatalogOptions{
			Env: map[string]string{
				"PATH":            "/opt/bin",
				"HOME":            "/home/me",
				"XDG_RUNTIME_DIR": "/run/user/1000",
			},
			ExtraEnv: map[string]string{
				"SSH_CONNECTION": "derby 0 derby 0",
				"HOME":           "/ignored",
				"AVENOR_CLIENT":  "ignored",
			},
			Now: func() time.Time { return now },
			Runner: func(_ context.Context, spec harness.CatalogCommand) ([]byte, error) {
				mu.Lock()
				commands = append(commands, spec)
				mu.Unlock()
				switch strings.Join(spec.Args, " ") {
				case "models":
					return []byte("\r⠋ Fetching available models...\n\r⠙ Fetching available models...\ngemini-4-neon-high            Gemini Neon (High)\n"), nil
				case "usage --json":
					return []byte(`{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","description":"Models within this group","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.3441203534603119,"reset_time":"2026-12-25T05:18:40Z"}]}]}}}`), nil
				default:
					return nil, errors.New("unexpected command")
				}
			},
		},
	}
	ws, conn := newCatalogProxy(t, surface)
	beforeWrites := len(conn.written())

	modelsReply := wsRequest(t, ws, "models", "derby/harness.models", map[string]any{"harness": "agy"})
	if modelsReply.Error != nil {
		t.Fatalf("harness.models: %+v", modelsReply.Error)
	}
	var models struct {
		Harness  string                 `json:"harness"`
		Models   []harness.HarnessModel `json:"models"`
		ProbedAt string                 `json:"probed_at"`
	}
	if err := json.Unmarshal(modelsReply.Result, &models); err != nil {
		t.Fatal(err)
	}
	if models.Harness != "agy" || models.ProbedAt != "2026-12-22T12:00:00Z" || len(models.Models) != 1 ||
		models.Models[0].ID != "gemini-4-neon-high" || models.Models[0].Label != "Gemini Neon (High)" {
		t.Fatalf("models result = %+v", models)
	}
	mu.Lock()
	if len(commands) != 1 {
		mu.Unlock()
		t.Fatalf("commands = %+v, want 1", commands)
	}
	first := commands[0]
	mu.Unlock()
	if first.Name != "agy" || strings.Join(first.Args, " ") != "models" {
		t.Fatalf("models command = %+v", first)
	}
	wantEnv := "PATH=/opt/bin\nHOME=/home/me\nXDG_RUNTIME_DIR=/run/user/1000\nSSH_CONNECTION=derby 0 derby 0"
	if strings.Join(first.Env, "\n") != wantEnv {
		t.Fatalf("models env = %q, want %q", first.Env, wantEnv)
	}

	// A second call inside the cache window reuses the first result.
	wsRequest(t, ws, "models-cached", "derby/harness.models", map[string]any{"harness": "agy"})
	mu.Lock()
	if len(commands) != 1 {
		mu.Unlock()
		t.Fatalf("cached models re-ran command: %+v", commands)
	}
	mu.Unlock()
	refreshed := wsRequest(t, ws, "models-refresh", "derby/harness.models", map[string]any{"harness": "agy", "refresh": true})
	if refreshed.Error != nil {
		t.Fatalf("harness.models refresh: %+v", refreshed.Error)
	}

	usageReply := wsRequest(t, ws, "usage", "derby/harness.usage", map[string]any{"harness": "agy"})
	if usageReply.Error != nil {
		t.Fatalf("harness.usage: %+v", usageReply.Error)
	}
	var usage struct {
		Harness  string                      `json:"harness"`
		Groups   []harness.HarnessUsageGroup `json:"groups"`
		ProbedAt string                      `json:"probed_at"`
	}
	if err := json.Unmarshal(usageReply.Result, &usage); err != nil {
		t.Fatal(err)
	}
	if usage.Harness != "agy" || len(usage.Groups) != 1 || usage.Groups[0].Name != "Gemini Models" ||
		len(usage.Groups[0].Buckets) != 1 || usage.Groups[0].Buckets[0].ID != "gemini-weekly" ||
		usage.Groups[0].Buckets[0].RemainingFraction != 0.3441203534603119 ||
		usage.Groups[0].Buckets[0].ResetTime != "2026-12-25T05:18:40Z" {
		t.Fatalf("usage result = %+v", usage)
	}
	mu.Lock()
	if len(commands) != 3 {
		mu.Unlock()
		t.Fatalf("commands after refresh+usage = %d, want 3", len(commands))
	}
	mu.Unlock()

	for _, tc := range []struct {
		method string
		params any
		code   string
		rpc    int
	}{
		{"derby/harness.models", map[string]any{"harness": "poo"}, "unsupported", codeServerError},
		{"derby/harness.usage", map[string]any{"harness": "poo"}, "unsupported", codeServerError},
		{"derby/harness.models", map[string]any{"harness": "bogus"}, "invalid_params", codeInvalidParams},
		{"derby/harness.usage", map[string]any{}, "invalid_params", codeInvalidParams},
	} {
		reply := wsRequest(t, ws, tc.method+"/error", tc.method, tc.params)
		if reply.Error == nil || reply.Error.Code != tc.rpc || rpcDataCode(reply.Error.Data) != tc.code {
			t.Fatalf("%s %v error = %+v, want %s", tc.method, tc.params, reply.Error, tc.code)
		}
	}
	if writes := conn.written(); len(writes) != beforeWrites {
		t.Fatalf("catalog calls reached upstream: %q", writes[beforeWrites:])
	}
}

func TestHarnessCatalogProxyCLIFailureIsResultError(t *testing.T) {
	surface := &harnessCatalogSurface{
		prober: harness.NewCatalogProber(),
		options: harness.CatalogOptions{
			Now: func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
			Runner: func(context.Context, harness.CatalogCommand) ([]byte, error) {
				return nil, errors.New("exit status 1: auth required\nplease login again")
			},
		},
	}
	ws, _ := newCatalogProxy(t, surface)
	for _, tc := range []struct {
		method string
		field  string
	}{
		{"derby/harness.models", "models"},
		{"derby/harness.usage", "groups"},
	} {
		reply := wsRequest(t, ws, tc.field, tc.method, map[string]any{"harness": "agy"})
		if reply.Error != nil {
			t.Fatalf("%s returned RPC error: %+v", tc.method, reply.Error)
		}
		var result map[string]json.RawMessage
		if err := json.Unmarshal(reply.Result, &result); err != nil {
			t.Fatal(err)
		}
		var list []json.RawMessage
		if err := json.Unmarshal(result[tc.field], &list); err != nil || len(list) != 0 {
			t.Fatalf("%s %s = %s (%v), want []", tc.method, tc.field, result[tc.field], err)
		}
		var message string
		if err := json.Unmarshal(result["error"], &message); err != nil || message == "" || len(message) > 512 {
			t.Fatalf("%s error field = %s (%v)", tc.method, result["error"], err)
		}
		if strings.ContainsAny(message, "\r\n") {
			t.Fatalf("%s error not sanitized: %q", tc.method, message)
		}
	}
}

func TestHarnessCatalogProxyUnavailableWithoutProber(t *testing.T) {
	ws, _ := newCatalogProxy(t, nil)
	for _, method := range []string{"derby/harness.models", "derby/harness.usage"} {
		reply := wsRequest(t, ws, method, method, map[string]any{"harness": "agy"})
		if reply.Error == nil || rpcDataCode(reply.Error.Data) != "unavailable" {
			t.Fatalf("%s without prober = %+v, want unavailable", method, reply.Error)
		}
	}
}

func TestProxyFailedInitializePreservesAsks(t *testing.T) {
	up := newFakeUpstream()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u, err := up.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	c := newProxyConn(newProxy(up, derbyExtension{}, "test"), 1, ctx, cancel, nil, u, newByteQueue(16, 1<<20))
	c.markInitialized()
	if err := c.forwardInitialize(json.RawMessage("1"), []byte(`{"id":1,"method":"poo/initialize","params":{"client":{"capabilities":{"permission_answers":true}}}}`)); err != nil {
		t.Fatal(err)
	}
	req := decodeRawMap(t, awaitUpstreamWrite(t, awaitFakeConn(t, up)))
	if err := c.routeUpstreamLine([]byte(fmt.Sprintf(`{"id":%s,"error":{"code":-1,"message":"duplicate"}}`, req["id"]))); err != nil {
		t.Fatal(err)
	}
	if c.PermissionAnswers() {
		t.Fatal("failed initialize enabled asks")
	}
}
func TestAvenorCreateHoldsPublicationLock(t *testing.T) {
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	atPublish := make(chan struct{})
	releasePublish := make(chan struct{})
	var hookOnce sync.Once
	wrapped := &hookBindings{Bindings: bindings, beforePublish: func(string) {
		hookOnce.Do(func() { close(atPublish) })
		<-releasePublish
	}}
	gate := testGate(t, wrapped, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	fs := avenortest.NewAt(t, filepath.Join(root, "avenor", "derby.sock"))
	eng, err := harness.NewManager(context.Background(), harness.Options{
		StateRoot:  root,
		Supervisor: &cmdEngineSupervisor{fs: fs},
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	gate.engine = eng
	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{bindings: bindings, engine: eng}, "test-version")
	p.gate = gate
	p.avenor = &avenorRouter{engine: eng, gate: gate, bindings: wrapped}
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)
	initializeWS(t, ws, conn, "")
	beforeWrites := len(conn.written())

	listAtLock := make(chan struct{})
	var listOnce sync.Once
	gate.beforeListLock = func() { listOnce.Do(func() { close(listAtLock) }) }

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"create","method":"derby/harness.create","params":{"harness":"agy","working_dir":"-"}}`)
	<-atPublish
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"list","method":"session/list","params":{"limit":10}}`)
	<-listAtLock
	if gate.publication.TryRLock() {
		gate.publication.RUnlock()
		close(releasePublish)
		t.Fatal("list could acquire the read lock before publication")
	}
	if writes := conn.written(); len(writes) != beforeWrites {
		t.Fatalf("upstream received %d frames while publication was blocked, want only initialize", len(writes))
	}
	serveNativeList(t, conn, nil)
	close(releasePublish)

	var created harness.SessionInfo
	var list struct {
		Sessions []harness.SessionInfo `json:"sessions"`
	}
	for range 2 {
		frame := decodeTestFrame(t, readWSFrame(t, ws))
		if frame.Error != nil {
			t.Fatalf("frame %s error = %+v", frame.ID, frame.Error)
		}
		var key string
		if err := json.Unmarshal(frame.ID, &key); err != nil {
			t.Fatalf("frame id %s: %v", frame.ID, err)
		}
		switch key {
		case "create":
			if err := json.Unmarshal(frame.Result, &created); err != nil || !strings.HasPrefix(created.SessionID, "av-") {
				t.Fatalf("create result = %s (%v)", frame.Result, err)
			}
		case "list":
			if err := json.Unmarshal(frame.Result, &list); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("unexpected reply id %q", key)
		}
	}
	if created.SessionID == "" || len(list.Sessions) != 1 || list.Sessions[0].SessionID != created.SessionID {
		t.Fatalf("list = %+v, want only created session %q", list.Sessions, created.SessionID)
	}
	row, ok := bindings.Lookup(created.SessionID)
	if !ok || row.Deleted || row.Harness != "agy" {
		t.Fatalf("created binding = %+v, %v", row, ok)
	}
}

func TestProxyReservedNativeCollision(t *testing.T) {
	e, conn, _ := newAVProxyEnv(t, "")
	created := wsRequest(t, e.ws, "create", "derby/harness.create", map[string]any{"harness": "agy", "working_dir": "-"})
	var info harness.SessionInfo
	if err := json.Unmarshal(created.Result, &info); err != nil {
		t.Fatal(err)
	}
	writeWSFrame(t, e.ws, `{"jsonrpc":"2.0","method":"session/create","id":"native","params":{"working_dir":"-"}}`)
	for _, res := range []string{fmt.Sprintf(`{"session_id":%q}`, info.SessionID), "{}"} {
		req := decodeRawMap(t, awaitUpstreamWrite(t, conn))
		conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req["id"], res))
	}
	if readWSReply(t, e.ws, "native").Error == nil {
		t.Fatal("accepted reserved id")
	}
	if b, ok := e.bindings.Lookup(info.SessionID); !ok || b.Deleted {
		t.Error("legitimate binding lost")
	}
	serveNativeList(t, conn, []nativeListRow{{id: "av-imposter", raw: `{"session_id":"av-imposter"}`}})
	list := wsRequest(t, e.ws, "list", "session/list", map[string]any{})
	if list.Error != nil || strings.Contains(string(list.Result), "av-imposter") || !strings.Contains(string(list.Result), info.SessionID) {
		t.Fatalf("list: %s, %v", list.Result, list.Error)
	}
}

func TestProxyReplyScopeAndDisconnect(t *testing.T) {
	e, _, _ := newAVProxyEnv(t, "")
	p := newProxy(e.up, derbyExtension{}, "test")
	p.avenor = &avenorRouter{engine: e.engine, gate: e.gate}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := newProxyConn(p, 9, ctx, cancel, nil, nil, newByteQueue(16, 1<<20))
	info, err := e.engine.Create(ctx, harness.CreateRequest{Harness: "agy", WorkingDir: e.root, ProjectID: "test"}, c)
	if err != nil {
		t.Fatal(err)
	}
	params, _ := json.Marshal(map[string]string{"session_id": info.SessionID, "text": "hello"})
	prompt, other := &proxyRequest{proxyConn: c}, &proxyRequest{proxyConn: c}
	if _, err := e.engine.Dispatch("run/prompt", params, prompt); err != nil {
		t.Fatal(err)
	}
	other.runAfterReply()
	if len(e.fs.SubscribeRequests()) != 0 {
		t.Fatal("unrelated reply started ingestion")
	}
	prompt.runAfterReply()
	if len(e.fs.SubscribeRequests()) != 1 {
		t.Fatal("prompt did not release ingestion")
	}
	if err := c.Request("permission/ask", nil, func(harness.EngineResponse) {}); err != nil {
		t.Fatal(err)
	}
	c.closeClient()
	if len(c.localServerReqs) != 0 {
		t.Error("pending callbacks retained")
	}
	detach, _ := json.Marshal(map[string]string{"session_id": info.SessionID})
	if _, err := e.engine.Dispatch("session/detach", detach, c); err == nil || err.DataCode != harness.DataNotAttached {
		t.Fatalf("attachment survived close: %v", err)
	}
}

func TestProxyAvenorClaudeAndCodexSessions(t *testing.T) {
	for _, tc := range []struct {
		harness        string
		backend        string
		resumeThinking bool
	}{
		{harness: "claude", backend: "claude", resumeThinking: false},
		{harness: "codex", backend: "codex-app-server", resumeThinking: true},
	} {
		t.Run(tc.harness, func(t *testing.T) {
			env, _, _ := newAVProxyEnv(t, "")
			ws := env.ws

			created := wsRequest(t, ws, "create", "derby/harness.create", map[string]any{
				"harness": tc.harness, "working_dir": "-", "model": "test-model", "thinking": "high",
			})
			if created.Error != nil {
				t.Fatalf("harness.create %s: %+v", tc.harness, created.Error)
			}
			var info harness.SessionInfo
			if err := json.Unmarshal(created.Result, &info); err != nil {
				t.Fatalf("create result %s: %v", created.Result, err)
			}
			if !strings.HasPrefix(info.SessionID, "av-") {
				t.Fatalf("session id = %q, want av- prefix", info.SessionID)
			}
			row, ok := env.bindings.Lookup(info.SessionID)
			if !ok || row.Harness != tc.harness || row.Deleted {
				t.Fatalf("binding = %+v ok=%v, want harness %s", row, ok, tc.harness)
			}
			bindingsReply := wsRequest(t, ws, "bindings", "derby/conversations.bindings", map[string]any{"session_ids": []string{info.SessionID}})
			if bindingsReply.Error != nil {
				t.Fatalf("bindings: %+v", bindingsReply.Error)
			}
			if !strings.Contains(string(bindingsReply.Result), `"harness":"`+tc.harness+`"`) {
				t.Fatalf("bindings result = %s, want harness %s", bindingsReply.Result, tc.harness)
			}

			prompt := wsRequest(t, ws, "prompt-1", "run/prompt", map[string]any{"session_id": info.SessionID, "text": "first"})
			if prompt.Error != nil {
				t.Fatalf("first prompt: %+v", prompt.Error)
			}
			var pr struct {
				RunID string `json:"run_id"`
			}
			if err := json.Unmarshal(prompt.Result, &pr); err != nil || pr.RunID == "" {
				t.Fatalf("first prompt result = %s (%v)", prompt.Result, err)
			}
			spawns := env.fs.SpawnRequests()
			if len(spawns) != 1 {
				t.Fatalf("spawns after first prompt = %d, want 1", len(spawns))
			}
			first := spawns[0].Params
			if first["backend"] != tc.backend || first["thinking"] != "high" {
				t.Fatalf("first spawn params = %v, want backend=%s thinking=high", first, tc.backend)
			}
			if sessionID, ok := first["session_id"]; ok && sessionID != "" {
				t.Fatalf("first spawn session_id = %v, want none", sessionID)
			}

			cancel := wsRequest(t, ws, "cancel", "run/cancel", map[string]any{"session_id": info.SessionID, "run_id": pr.RunID})
			if cancel.Error != nil {
				t.Fatalf("cancel: %+v", cancel.Error)
			}
			prompt2 := wsRequest(t, ws, "prompt-2", "run/prompt", map[string]any{"session_id": info.SessionID, "text": "second"})
			if prompt2.Error != nil {
				t.Fatalf("second prompt: %+v", prompt2.Error)
			}
			spawns = env.fs.SpawnRequests()
			if len(spawns) != 2 {
				t.Fatalf("spawns after resume = %d, want 2", len(spawns))
			}
			second := spawns[1].Params
			if second["backend"] != tc.backend {
				t.Fatalf("resume backend = %v, want %s", second["backend"], tc.backend)
			}
			if sessionID, _ := second["session_id"].(string); sessionID == "" {
				t.Fatalf("resume params = %v, want backend session id", second)
			}
			thinking, hasThinking := second["thinking"]
			if tc.resumeThinking {
				if !hasThinking || thinking != "high" {
					t.Fatalf("resume thinking = %v (present=%v), want high", thinking, hasThinking)
				}
			} else if hasThinking {
				t.Fatalf("resume thinking = %v, want omitted", thinking)
			}
		})
	}
}

func TestHarnessCatalogProxyClaudeAndCodexModels(t *testing.T) {
	codexPath := filepath.Join(t.TempDir(), "models_cache.json")
	if err := os.WriteFile(codexPath, []byte(`{"models":[{"slug":"gpt-5-codex","display_name":"GPT-5 Codex","visibility":"list"},{"slug":"hidden","display_name":"Hidden","visibility":"hide"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	surface := &harnessCatalogSurface{
		prober: harness.NewCatalogProber(),
		options: harness.CatalogOptions{
			Now:             func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
			CodexModelsPath: codexPath,
		},
	}
	ws, _ := newCatalogProxy(t, surface)
	for _, tc := range []struct {
		harness string
		wantIDs []string
	}{
		{harness: "claude", wantIDs: []string{"sonnet", "opus", "haiku", "opusplan"}},
		{harness: "codex", wantIDs: []string{"gpt-5-codex"}},
	} {
		reply := wsRequest(t, ws, tc.harness, "derby/harness.models", map[string]any{"harness": tc.harness})
		if reply.Error != nil {
			t.Fatalf("harness.models %s: %+v", tc.harness, reply.Error)
		}
		var result harness.HarnessModelsResult
		if err := json.Unmarshal(reply.Result, &result); err != nil {
			t.Fatalf("decode models %s: %v", tc.harness, err)
		}
		if result.Harness != tc.harness || result.Error != "" || len(result.Models) != len(tc.wantIDs) {
			t.Fatalf("models %s = %+v, want ids %v", tc.harness, result, tc.wantIDs)
		}
		for i, id := range tc.wantIDs {
			if result.Models[i].ID != id {
				t.Fatalf("models %s[%d] = %+v, want id %s", tc.harness, i, result.Models[i], id)
			}
		}
	}
	for _, name := range []string{"claude", "codex", "poo"} {
		reply := wsRequest(t, ws, "usage-"+name, "derby/harness.usage", map[string]any{"harness": name})
		if reply.Error == nil || reply.Error.Code != codeServerError || rpcDataCode(reply.Error.Data) != "unsupported" {
			t.Fatalf("harness.usage %s error = %+v, want unsupported", name, reply.Error)
		}
	}
}
