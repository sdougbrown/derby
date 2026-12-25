package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"github.com/sdougbrown/derby/bridge/internal/harness"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/room"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type cmdRoomDriver struct {
	mu       sync.Mutex
	next     int
	prompts  []string
	creates  []room.HeadSpec
	behavior func(context.Context, room.Head, string, room.HeadCallbacks) (room.PromptResult, error)
	cancels  []room.Head
}

func (d *cmdRoomDriver) CreateHead(_ context.Context, _, _, _ string, spec room.HeadSpec) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.creates = append(d.creates, spec)
	d.next++
	return fmt.Sprintf("room-session-%d", d.next), nil
}

func (d *cmdRoomDriver) ValidateExistingSession(_ context.Context, _ string) (string, string, error) {
	return "", "", &room.EngineError{Code: room.CodeServerError, DataCode: room.DataNotFound, Message: "session not found"}
}

func (d *cmdRoomDriver) Prompt(ctx context.Context, head room.Head, prompt string, cb room.HeadCallbacks) (room.PromptResult, error) {
	d.mu.Lock()
	d.prompts = append(d.prompts, prompt)
	behavior := d.behavior
	d.mu.Unlock()
	if behavior != nil {
		return behavior(ctx, head, prompt, cb)
	}
	return room.PromptResult{FinalText: "ok " + head.Name, StopReason: "end_turn"}, nil
}

func (d *cmdRoomDriver) Cancel(_ context.Context, head room.Head) error {
	d.mu.Lock()
	d.cancels = append(d.cancels, head)
	d.mu.Unlock()
	return nil
}

func (d *cmdRoomDriver) AnswerPermission(_ context.Context, _ room.Head, _, _ string) (bool, error) {
	return true, nil
}

func roomTestExtension(t *testing.T, driver room.HeadDriver) (derbyExtension, *room.Manager, *store.Bindings, string) {
	t.Helper()
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	mgr, err := room.NewManager(context.Background(), room.Options{
		StateRoot: root,
		Driver:    driver,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("room.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	ext := derbyExtension{bindings: bindings, room: newRoomSurface(mgr, gate)}
	return ext, mgr, bindings, root
}

func initRoomProxy(t *testing.T, ext derbyExtension) (*fakeUpstreamConn, *websocket.Conn) {
	t.Helper()
	up := newFakeUpstream()
	p := newProxy(up, ext, "test-version")
	ws, _ := startTestProxy(t, p)
	conn := awaitFakeConn(t, up)
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"test","version":"1","capabilities":{"permission_answers":true,"live_state":true}},"protocol_versions":[1]}}`)
	req := decodeRawMap(t, awaitUpstreamWrite(t, conn))
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req["id"], fakeInitializeResult))
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error != nil || string(reply.ID) != `"init"` {
		t.Fatalf("initialize reply = %+v", reply)
	}
	var initialized struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if err := json.Unmarshal(reply.Result, &initialized); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	if got := string(initialized.Capabilities["derby.room"]); got != `{"version":1}` {
		t.Fatalf("capabilities.derby.room = %s, want {\"version\":1}", got)
	}
	return conn, ws
}

func wsRequestCollect(t *testing.T, ws *websocket.Conn, id, method string, params any) (testFrame, []testFrame) {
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
	var notes []testFrame
	for i := 0; i < 200; i++ {
		frame := decodeTestFrame(t, readWSFrame(t, ws))
		if len(frame.ID) > 0 && frame.Method == "" && string(frame.ID) == `"`+id+`"` {
			return frame, notes
		}
		notes = append(notes, frame)
	}
	t.Fatalf("no reply for %s", id)
	return testFrame{}, notes
}

func waitForCmd(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func waitRoomPage(t *testing.T, mgr *room.Manager, roomID, what string, cond func(room.GetPage) bool) room.GetPage {
	t.Helper()
	var last room.GetPage
	waitForCmd(t, what, func() bool {
		page, err := mgr.Get(roomID, 0, 1000, nil)
		if err != nil {
			return false
		}
		last = page
		return cond(page)
	})
	return last
}

func roomHeadOutputs(events []room.Event) []room.Event {
	out := make([]room.Event, 0)
	for _, ev := range events {
		if ev.Kind == room.KindHeadOutput {
			out = append(out, ev)
		}
	}
	return out
}

func TestRoomRPCWatcherAndWorkingDirectoryGate(t *testing.T) {
	driver := &cmdRoomDriver{}
	driver.behavior = func(_ context.Context, _ room.Head, _ string, cb room.HeadCallbacks) (room.PromptResult, error) {
		cb.OnDelta("hel")
		cb.OnDelta("lo")
		cb.OnTool("read_file", "call")
		cb.OnTool("read_file", "result")
		return room.PromptResult{FinalText: "hello", StopReason: "end_turn"}, nil
	}
	ext, _, _, root := roomTestExtension(t, driver)
	advertised := map[string]bool{}
	for _, method := range ext.Methods() {
		advertised[method] = true
	}
	for _, method := range []string{
		"derby/room.list", "derby/room.create", "derby/room.get", "derby/room.add_head",
		"derby/room.send", "derby/room.abort", "derby/room.answer_permission", "derby/room.delete",
	} {
		if !advertised[method] {
			t.Errorf("Methods() missing %s", method)
		}
	}
	if _, ok := (derbyExtension{}).Capabilities()["derby.room"]; ok {
		t.Fatal("derby.room advertised without a room surface")
	}
	conn, ws := initRoomProxy(t, ext)
	baseWrites := len(conn.written())

	// Unregistered working_dir is refused by the same gate sessions use.
	bad := wsRequest(t, ws, "create-bad", "derby/room.create", map[string]any{
		"name":        "bad",
		"working_dir": "not-registered",
		"heads":       []any{map[string]any{"name": "a", "harness": "poo"}},
	})
	if bad.Error == nil || rpcDataCode(bad.Error.Data) != "not_found" {
		t.Fatalf("unregistered working_dir refusal = %+v", bad.Error)
	}

	createReply := wsRequest(t, ws, "create", "derby/room.create", map[string]any{
		"name":        "ws room",
		"working_dir": "-",
		"heads": []any{
			map[string]any{"name": "a", "harness": "poo", "role": "reviewer"},
		},
	})
	if createReply.Error != nil {
		t.Fatalf("room.create: %+v", createReply.Error)
	}
	var created struct {
		Room room.Detail `json:"room"`
	}
	if err := json.Unmarshal(createReply.Result, &created); err != nil {
		t.Fatalf("decode room.create: %v", err)
	}
	detail := created.Room
	if !strings.HasPrefix(detail.RoomID, "rm-") || len(detail.RoomID) != 29 {
		t.Fatalf("room id = %q", detail.RoomID)
	}
	workspaces := filepath.Join(root, "workspaces")
	if !strings.HasPrefix(detail.WorkingDir, workspaces+string(filepath.Separator)) || detail.WorkingDir == "-" {
		t.Fatalf("working_dir = %q, want isolated workspace under %s", detail.WorkingDir, workspaces)
	}
	if len(detail.Heads) != 1 || detail.Heads[0].SessionID == "" || detail.Heads[0].Status != room.StatusIdle {
		t.Fatalf("detail heads = %+v", detail.Heads)
	}
	if writes := conn.written(); len(writes) != baseWrites {
		t.Fatalf("derby/room.* reached poo upstream: %q", writes[baseWrites:])
	}

	listReply := wsRequest(t, ws, "list", "derby/room.list", map[string]any{})
	if listReply.Error != nil {
		t.Fatalf("room.list: %+v", listReply.Error)
	}
	var listed struct {
		Rooms []room.Summary `json:"rooms"`
	}
	if err := json.Unmarshal(listReply.Result, &listed); err != nil || len(listed.Rooms) != 1 || listed.Rooms[0].RoomID != detail.RoomID {
		t.Fatalf("room.list result = %s (%v)", listReply.Result, err)
	}

	getReply := wsRequest(t, ws, "get", "derby/room.get", map[string]any{"room_id": detail.RoomID, "watch": true})
	if getReply.Error != nil {
		t.Fatalf("room.get: %+v", getReply.Error)
	}
	var page room.GetPage
	if err := json.Unmarshal(getReply.Result, &page); err != nil {
		t.Fatalf("decode room.get: %v", err)
	}
	if page.Room.RoomID != detail.RoomID || len(page.Events) != 0 || page.NextSeq != 0 || page.HasMore {
		t.Fatalf("initial get page = %+v", page)
	}

	sendReply, collected := wsRequestCollect(t, ws, "send", "derby/room.send", map[string]any{
		"room_id": detail.RoomID,
		"text":    "hi",
	})
	if sendReply.Error != nil {
		t.Fatalf("room.send: %+v", sendReply.Error)
	}
	var sent struct {
		Event room.Event `json:"event"`
	}
	if err := json.Unmarshal(sendReply.Result, &sent); err != nil || sent.Event.ID != "H1" || sent.Event.Kind != room.KindHumanInput {
		t.Fatalf("room.send result = %s (%v)", sendReply.Result, err)
	}

	frames := append([]testFrame(nil), collected...)
	finalState := func() bool {
		seenOutput := false
		for _, frame := range frames {
			if frame.Method == "derby/room.event" {
				var note room.EventNotification
				if json.Unmarshal(frame.Params, &note) == nil && note.Event.Kind == room.KindHeadOutput && note.Event.Body == "hello" {
					seenOutput = true
				}
			}
			if frame.Method == "derby/room.state" {
				var state room.StateNotification
				if json.Unmarshal(frame.Params, &state) == nil && seenOutput && !state.TurnActive && len(state.ActiveHeads) == 0 && len(state.PendingAsks) == 0 {
					return true
				}
			}
		}
		return false
	}
	for i := 0; i < 200 && !finalState(); i++ {
		frames = append(frames, decodeTestFrame(t, readWSFrame(t, ws)))
	}
	if !finalState() {
		t.Fatal("never saw final idle state after head output")
	}
	phases := map[string]bool{}
	deltas := ""
	sawHuman := false
	sawOutput := false
	for _, frame := range frames {
		switch frame.Method {
		case "derby/room.stream":
			var stream room.StreamNotification
			if json.Unmarshal(frame.Params, &stream) != nil {
				continue
			}
			phases[stream.Phase] = true
			if stream.Phase == room.PhaseDelta {
				deltas += stream.Text
			}
		case "derby/room.event":
			var note room.EventNotification
			if json.Unmarshal(frame.Params, &note) != nil {
				continue
			}
			if note.RoomID != detail.RoomID {
				t.Fatalf("event notification room = %q", note.RoomID)
			}
			if note.Event.ID == "H1" {
				sawHuman = true
			}
			if note.Event.Kind == room.KindHeadOutput && note.Event.Body == "hello" {
				sawOutput = true
			}
		}
	}
	for _, phase := range []string{room.PhaseStart, room.PhaseDelta, room.PhaseTool, room.PhaseEnd} {
		if !phases[phase] {
			t.Errorf("missing stream phase %q (phases=%v)", phase, phases)
		}
	}
	if deltas != "hello" || !sawHuman || !sawOutput {
		t.Fatalf("deltas=%q human=%v output=%v", deltas, sawHuman, sawOutput)
	}

	addReply := wsRequest(t, ws, "add", "derby/room.add_head", map[string]any{
		"room_id": detail.RoomID,
		"head":    map[string]any{"name": "b", "harness": "agy", "model": "m2"},
	})
	if addReply.Error != nil {
		t.Fatalf("room.add_head: %+v", addReply.Error)
	}
	var added struct {
		Room room.Detail `json:"room"`
		Head room.Head   `json:"head"`
	}
	if err := json.Unmarshal(addReply.Result, &added); err != nil || len(added.Room.Heads) != 2 || added.Head.Name != "b" || added.Head.Harness != "agy" {
		t.Fatalf("add_head result = %s (%v)", addReply.Result, err)
	}

	abortReply := wsRequest(t, ws, "abort", "derby/room.abort", map[string]any{"room_id": detail.RoomID})
	if abortReply.Error != nil {
		t.Fatalf("room.abort: %+v", abortReply.Error)
	}
	var aborted struct {
		Aborted bool `json:"aborted"`
	}
	if err := json.Unmarshal(abortReply.Result, &aborted); err != nil || aborted.Aborted {
		t.Fatalf("idle abort = %s (%v)", abortReply.Result, err)
	}

	answerReply := wsRequest(t, ws, "answer", "derby/room.answer_permission", map[string]any{
		"room_id":  detail.RoomID,
		"head":     "a",
		"ask_id":   "missing",
		"decision": "allow",
	})
	if answerReply.Error != nil {
		t.Fatalf("room.answer_permission: %+v", answerReply.Error)
	}
	var answered struct {
		Resolved bool `json:"resolved"`
	}
	if err := json.Unmarshal(answerReply.Result, &answered); err != nil || answered.Resolved {
		t.Fatalf("missing ask answer = %s (%v)", answerReply.Result, err)
	}
	badAnswer := wsRequest(t, ws, "answer-bad", "derby/room.answer_permission", map[string]any{
		"room_id":  detail.RoomID,
		"head":     "a",
		"ask_id":   "x",
		"decision": "maybe",
	})
	if badAnswer.Error == nil || rpcDataCode(badAnswer.Error.Data) != "invalid_params" {
		t.Fatalf("invalid decision refusal = %+v", badAnswer.Error)
	}

	deleteReply := wsRequest(t, ws, "delete", "derby/room.delete", map[string]any{"room_id": detail.RoomID})
	if deleteReply.Error != nil {
		t.Fatalf("room.delete: %+v", deleteReply.Error)
	}
	afterDelete := wsRequest(t, ws, "get-deleted", "derby/room.get", map[string]any{"room_id": detail.RoomID})
	if afterDelete.Error == nil || rpcDataCode(afterDelete.Error.Data) != "not_found" {
		t.Fatalf("get after delete = %+v", afterDelete.Error)
	}
	listAfter := wsRequest(t, ws, "list-after", "derby/room.list", map[string]any{})
	var listedAfter struct {
		Rooms []room.Summary `json:"rooms"`
	}
	if err := json.Unmarshal(listAfter.Result, &listedAfter); err != nil || len(listedAfter.Rooms) != 0 {
		t.Fatalf("list after delete = %s (%v)", listAfter.Result, err)
	}
}

func TestRoomCreateResolvesRegisteredProject(t *testing.T) {
	root := t.TempDir()
	projectRoot := t.TempDir()
	project := testGateProject(t, "demo", projectRoot)
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) {
		return []projects.ProjectRecord{project}, nil
	}, root, "")
	driver := &cmdRoomDriver{}
	mgr, err := room.NewManager(context.Background(), room.Options{
		StateRoot: root,
		Driver:    driver,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	ext := derbyExtension{bindings: bindings, room: newRoomSurface(mgr, gate)}

	params, _ := json.Marshal(map[string]any{
		"name":        "project room",
		"working_dir": "demo",
		"heads":       []any{map[string]any{"name": "a", "harness": "poo"}},
	})
	result, rerr := ext.Dispatch("derby/room.create", params, nil)
	if rerr != nil {
		t.Fatalf("room.create with project slug: %+v", rerr)
	}
	encoded, _ := json.Marshal(result)
	var created struct {
		Room room.Detail `json:"room"`
	}
	if err := json.Unmarshal(encoded, &created); err != nil {
		t.Fatal(err)
	}
	if created.Room.ProjectID != "demo" || created.Room.WorkingDir != project.RootPath {
		t.Fatalf("room detail = %+v, want project demo at %s", created.Room, project.RootPath)
	}

	bad, _ := json.Marshal(map[string]any{
		"name":        "escape room",
		"working_dir": "../escape",
		"heads":       []any{map[string]any{"name": "a", "harness": "poo"}},
	})
	if _, rerr := ext.Dispatch("derby/room.create", bad, nil); rerr == nil || rpcDataCode(rerr.Data) != "path_not_allowed" {
		t.Fatalf("escaping working_dir refusal = %+v, want path_not_allowed", rerr)
	}
}

func TestRoomBindingsIncludeRoomID(t *testing.T) {
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	roomID := "rm-01ARZ3NDEKTSV4RRFFQ69G5FAV"
	if err := bindings.PublishForRoom("sess-room", "demo", "/w/demo", "poo", "", roomID); err != nil {
		t.Fatalf("PublishForRoom: %v", err)
	}
	if err := bindings.Publish("sess-plain", "demo", "/w/plain"); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if err := bindings.PublishForRoom("sess-room", "demo", "/w/demo", "poo", "", roomID); err == nil {
		t.Fatal("PublishForRoom accepted a duplicate session id")
	}
	ext := derbyExtension{bindings: bindings}
	raw, _ := json.Marshal(map[string][]string{"session_ids": {"sess-room", "sess-plain"}})
	assertBindings(t, ext, raw, `{"bindings":[{"session_id":"sess-room","project_id":"demo","harness":"poo","room_id":"`+roomID+`"},{"session_id":"sess-plain","project_id":"demo"}]}`)

	if err := bindings.SetRoom("sess-plain", roomID); err != nil {
		t.Fatalf("SetRoom: %v", err)
	}
	raw, _ = json.Marshal(map[string][]string{"session_ids": {"sess-plain"}})
	assertBindings(t, ext, raw, `{"bindings":[{"session_id":"sess-plain","project_id":"demo","room_id":"`+roomID+`"}]}`)
	if err := bindings.SetRoom("missing-session", roomID); err == nil {
		t.Fatal("SetRoom accepted an unknown session id")
	}
}

func writePooSSEReply(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	chunk, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"role": "assistant", "content": text},
		}},
	})
	fmt.Fprintf(w, "data: %s\n\n", chunk)
	fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func runtimeIDForRoomLabel(t *testing.T, fs *avenortest.Supervisor, label string) string {
	t.Helper()
	ctx := context.Background()
	var found string
	waitForCmd(t, "fake avenor runtime row", func() bool {
		control, err := avenor.DialOwner(ctx, fs.Path())
		if err != nil {
			return false
		}
		defer control.Close()
		rows, err := control.List(ctx)
		if err != nil {
			return false
		}
		for _, row := range rows {
			if existing, _ := row["label"].(string); existing == label {
				found, _ = row["runtime_id"].(string)
				return found != ""
			}
		}
		return false
	})
	return found
}

type roomTestNotifier struct {
	mu    sync.Mutex
	calls int
}

func (n *roomTestNotifier) Notify(string, any) error {
	n.mu.Lock()
	n.calls++
	n.mu.Unlock()
	return nil
}

func (n *roomTestNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.calls
}

func TestRoomCloseConnUnwatches(t *testing.T) {
	driver := &cmdRoomDriver{}
	ext, mgr, _, _ := roomTestExtension(t, driver)
	detail, err := mgr.Create(context.Background(), room.CreateRequest{
		Name:       "watch-close",
		WorkingDir: t.TempDir(),
		Heads:      []room.HeadSpec{{Name: "a", Harness: room.HarnessPoo}},
	})
	if err != nil {
		t.Fatalf("Create: %+v", err)
	}
	notifier := &roomTestNotifier{}
	if _, getErr := mgr.Get(detail.RoomID, 0, 0, notifier); getErr != nil {
		t.Fatalf("Get watch: %+v", getErr)
	}
	if _, _, addErr := mgr.AddHead(context.Background(), detail.RoomID, room.HeadSpec{Name: "b", Harness: room.HarnessPoo}); addErr != nil {
		t.Fatalf("AddHead: %+v", addErr)
	}
	if notifier.count() == 0 {
		t.Fatal("watcher received no notifications")
	}
	before := notifier.count()
	ext.closeConn(notifier)
	if _, _, addErr := mgr.AddHead(context.Background(), detail.RoomID, room.HeadSpec{Name: "c", Harness: room.HarnessPoo}); addErr != nil {
		t.Fatalf("AddHead after closeConn: %+v", addErr)
	}
	if got := notifier.count(); got != before {
		t.Fatalf("notifications after closeConn = %d, want %d", got, before)
	}
}

func TestPooHeadDriverPermissionRoundTrip(t *testing.T) {
	socket := localPath(t)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	serverErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		write := func(value any) error {
			data, err := json.Marshal(value)
			if err != nil {
				return err
			}
			_, err = conn.Write(append(data, '\n'))
			return err
		}
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return
			}
			var env struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(line, &env) != nil || env.Method == "" {
				continue
			}
			switch env.Method {
			case "poo/initialize":
				if err := write(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"protocol_version": 1}}); err != nil {
					serverErr <- err
					return
				}
			case "session/attach":
				if err := write(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"session_id": "sess-1", "opening": 1, "replayed": 0}}); err != nil {
					serverErr <- err
					return
				}
			case "run/prompt":
				if err := write(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"run_id": "run-1"}}); err != nil {
					serverErr <- err
					return
				}
				events := []map[string]any{
					{"jsonrpc": "2.0", "method": "event", "params": map[string]any{"type": "message.delta", "kind": "text", "text": "hi", "run_id": "run-1", "session_id": "sess-1"}},
					{"jsonrpc": "2.0", "method": "event", "params": map[string]any{"type": "tool.call", "tool": "bash", "handle": "h1", "run_id": "run-1", "session_id": "sess-1"}},
					{"jsonrpc": "2.0", "method": "event", "params": map[string]any{"type": "tool.result", "tool": "bash", "handle": "h1", "outcome": "ok", "text": "", "run_id": "run-1", "session_id": "sess-1"}},
					{"jsonrpc": "2.0", "id": "srv-1", "method": "permission/ask", "params": map[string]any{"session_id": "sess-1", "run_id": "run-1", "ask_id": "ask-1", "tool": "bash", "summary": "run tests", "class": "side_effecting", "reason": "policy"}},
				}
				for _, event := range events {
					if err := write(event); err != nil {
						serverErr <- err
						return
					}
				}
				response, err := reader.ReadBytes('\n')
				if err != nil {
					serverErr <- err
					return
				}
				var answer struct {
					JSONRPC string          `json:"jsonrpc"`
					ID      json.RawMessage `json:"id"`
					Result  struct {
						Decision string `json:"decision"`
					} `json:"result"`
				}
				if json.Unmarshal(response, &answer) != nil || string(answer.ID) != `"srv-1"` || answer.Result.Decision != "allow" {
					serverErr <- fmt.Errorf("permission answer = %s", response)
					return
				}
				for _, event := range []map[string]any{
					{"jsonrpc": "2.0", "method": "permission/resolved", "params": map[string]any{"session_id": "sess-1", "ask_id": "ask-1", "decision": "allow"}},
					{"jsonrpc": "2.0", "method": "event", "params": map[string]any{"type": "message.delta", "kind": "text", "text": " done", "run_id": "run-1", "session_id": "sess-1"}},
					{"jsonrpc": "2.0", "method": "event", "params": map[string]any{"type": "run.settled", "run_id": "run-1", "session_id": "sess-1", "reason": "end_turn", "detail": map[string]any{"source": "end_turn", "text": "hi done"}}},
				} {
					if err := write(event); err != nil {
						serverErr <- err
						return
					}
				}
				serverErr <- nil
			}
		}
	}()

	driver := &pooHeadDriver{socket: socket, version: "test-version"}
	head := room.Head{Name: "a", SessionID: "sess-1", Harness: room.HarnessPoo}
	askCh := make(chan room.PendingAsk, 1)
	resolvedCh := make(chan string, 1)
	var toolCalls []string
	var toolMu sync.Mutex
	type promptOutcome struct {
		result room.PromptResult
		err    error
	}
	done := make(chan promptOutcome, 1)
	go func() {
		result, err := driver.Prompt(context.Background(), head, "hello", room.HeadCallbacks{
			OnDelta: func(string) {},
			OnTool: func(tool, status string) {
				toolMu.Lock()
				toolCalls = append(toolCalls, tool+":"+status)
				toolMu.Unlock()
			},
			OnPermission:         func(ask room.PendingAsk) { askCh <- ask },
			OnPermissionResolved: func(askID string) { resolvedCh <- askID },
		})
		done <- promptOutcome{result: result, err: err}
	}()
	select {
	case ask := <-askCh:
		if ask.AskID != "ask-1" || ask.Tool != "bash" || ask.Summary != "run tests" || ask.Head != "a" {
			t.Fatalf("permission ask = %+v", ask)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no permission ask callback")
	}
	resolved, err := driver.AnswerPermission(context.Background(), head, "ask-1", "allow")
	if err != nil || !resolved {
		t.Fatalf("AnswerPermission = %v, %v", resolved, err)
	}
	select {
	case askID := <-resolvedCh:
		if askID != "ask-1" {
			t.Fatalf("resolved ask id = %q", askID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no permission resolved callback")
	}
	select {
	case outcome := <-done:
		if outcome.err != nil {
			t.Fatalf("Prompt: %v", outcome.err)
		}
		if outcome.result.FinalText != "hi done" || outcome.result.StopReason != "end_turn" || outcome.result.Blocked {
			t.Fatalf("Prompt result = %+v", outcome.result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Prompt did not settle")
	}
	select {
	case err := <-serverErr:
		if err != nil {
			t.Fatalf("stub server: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stub server did not finish")
	}
	toolMu.Lock()
	tools := append([]string(nil), toolCalls...)
	toolMu.Unlock()
	if len(tools) != 2 || tools[0] != "bash:call" || tools[1] != "bash:result" {
		t.Fatalf("tool callbacks = %v", tools)
	}
}

func TestRoomMixedPooAndAgyEndToEnd(t *testing.T) {
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writePooSSEReply(w, "poo reply")
	}))
	t.Cleanup(modelServer.Close)
	fixture := startPooServerFixtureWith(t, func(settings string) string {
		return strings.Replace(settings, "http://127.0.0.1:9/v1", modelServer.URL+"/v1", 1)
	})

	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	fs := avenortest.NewAt(t, filepath.Join(root, "avenor", "derby.sock"))
	engine, err := harness.NewManager(context.Background(), harness.Options{
		StateRoot:  root,
		Supervisor: &cmdEngineSupervisor{fs: fs},
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("harness.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	driver := newCompositeHeadDriver(
		&pooHeadDriver{socket: fixture.socket, version: "test-version", bindings: bindings},
		&avenorHeadDriver{engine: engine, bindings: bindings},
	)
	mgr, err := room.NewManager(context.Background(), room.Options{
		StateRoot: root,
		Driver:    driver,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("room.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	ext := derbyExtension{bindings: bindings, engine: engine, room: newRoomSurface(mgr, gate)}
	_, ws := initRoomProxy(t, ext)

	createReply := wsRequest(t, ws, "create", "derby/room.create", map[string]any{
		"name":        "mixed",
		"working_dir": "-",
		"heads": []any{
			map[string]any{"name": "poo-head", "harness": "poo"},
			map[string]any{"name": "agy-head", "harness": "agy", "model": "test-model"},
		},
	})
	if createReply.Error != nil {
		t.Fatalf("room.create mixed: %+v", createReply.Error)
	}
	var created struct {
		Room room.Detail `json:"room"`
	}
	if err := json.Unmarshal(createReply.Result, &created); err != nil {
		t.Fatalf("decode mixed create: %v", err)
	}
	roomID := created.Room.RoomID
	heads := map[string]room.Head{}
	for _, head := range created.Room.Heads {
		heads[head.Name] = head
	}
	pooHead, agyHead := heads["poo-head"], heads["agy-head"]
	if pooHead.SessionID == "" || strings.HasPrefix(pooHead.SessionID, "av-") {
		t.Fatalf("poo head = %+v, want native session id", pooHead)
	}
	if !strings.HasPrefix(agyHead.SessionID, "av-") {
		t.Fatalf("agy head = %+v, want av- session id", agyHead)
	}
	pooBinding, ok := bindings.Lookup(pooHead.SessionID)
	if !ok || pooBinding.RoomID != roomID || pooBinding.Harness != "poo" || pooBinding.Dir != created.Room.WorkingDir {
		t.Fatalf("poo binding = %+v ok=%v", pooBinding, ok)
	}
	agyBinding, ok := bindings.Lookup(agyHead.SessionID)
	if !ok || agyBinding.RoomID != roomID || agyBinding.Harness != "agy" || agyBinding.Dir != created.Room.WorkingDir {
		t.Fatalf("agy binding = %+v ok=%v", agyBinding, ok)
	}
	bindReply := wsRequest(t, ws, "bindings", "derby/conversations.bindings", map[string]any{
		"session_ids": []string{pooHead.SessionID, agyHead.SessionID},
	})
	if bindReply.Error != nil {
		t.Fatalf("conversations.bindings: %+v", bindReply.Error)
	}
	var bindingRows struct {
		Bindings []bindingView `json:"bindings"`
	}
	if err := json.Unmarshal(bindReply.Result, &bindingRows); err != nil || len(bindingRows.Bindings) != 2 {
		t.Fatalf("bindings result = %s (%v)", bindReply.Result, err)
	}
	for _, row := range bindingRows.Bindings {
		if row.RoomID != roomID || row.Harness == "" {
			t.Fatalf("binding row = %+v, want room_id %s", row, roomID)
		}
	}

	sendReply, _ := wsRequestCollect(t, ws, "send", "derby/room.send", map[string]any{
		"room_id": roomID,
		"text":    "hello mixed",
	})
	if sendReply.Error != nil {
		t.Fatalf("room.send mixed: %+v", sendReply.Error)
	}

	waitForCmd(t, "agy head spawn", func() bool { return len(fs.SpawnRequests()) >= 1 })
	spawn := fs.SpawnRequests()[0]
	label, _ := spawn.Params["label"].(string)
	if label == "" {
		t.Fatalf("spawn params = %v", spawn.Params)
	}
	fs.WaitSubscriptionCount(t, 1)
	rt := runtimeIDForRoomLabel(t, fs, label)
	fs.PushEvent(map[string]any{
		"event": "agent.message_chunk", "runtime_id": rt, "seq": 1,
		"content": map[string]any{"type": "text", "text": "agy reply"},
	})
	fs.PushEvent(map[string]any{
		"event": "session.end", "runtime_id": rt, "seq": 2,
		"stop_reason": "end_turn", "final_output": "agy reply",
	})
	page := waitRoomPage(t, mgr, roomID, "mixed turn complete", func(page room.GetPage) bool {
		return !page.Room.TurnActive && len(roomHeadOutputs(page.Events)) == 2
	})
	outputs := roomHeadOutputs(page.Events)
	if len(outputs) != 2 || outputs[0].Author != "poo-head" || outputs[1].Author != "agy-head" {
		t.Fatalf("head outputs = %+v, want poo-head then agy-head (serial relay)", outputs)
	}
	if !strings.Contains(outputs[0].Body, "poo reply") || !strings.Contains(outputs[1].Body, "agy reply") {
		t.Fatalf("head output bodies = %q / %q", outputs[0].Body, outputs[1].Body)
	}
	if outputs[1].StopReason != "end_turn" {
		t.Fatalf("agy head stop_reason = %q", outputs[1].StopReason)
	}
	humanEvents := 0
	for _, ev := range page.Events {
		if ev.Kind == room.KindHumanInput {
			humanEvents++
			if strings.Join(ev.Targets, ",") != "poo-head,agy-head" {
				t.Fatalf("human targets = %v", ev.Targets)
			}
		}
	}
	if humanEvents != 1 {
		t.Fatalf("human events = %d, want 1", humanEvents)
	}

	// Attaching an existing poo or agy session validates it through the real driver.
	if _, attached, addErr := mgr.AddHead(context.Background(), roomID, room.HeadSpec{Name: "poo-copy", Harness: room.HarnessPoo, SessionID: pooHead.SessionID}); addErr != nil || attached.SessionID != pooHead.SessionID {
		t.Fatalf("attach existing poo session = %+v, %+v", attached, addErr)
	}
	if _, attached, addErr := mgr.AddHead(context.Background(), roomID, room.HeadSpec{Name: "agy-copy", Harness: room.HarnessAgy, SessionID: agyHead.SessionID}); addErr != nil || attached.SessionID != agyHead.SessionID {
		t.Fatalf("attach existing agy session = %+v, %+v", attached, addErr)
	}
	journal, err := os.ReadFile(filepath.Join(root, "rooms", roomID, "journal.ndjson"))
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	if !strings.Contains(string(journal), "poo reply") || !strings.Contains(string(journal), "agy reply") {
		t.Fatalf("journal missing head outputs:\n%s", journal)
	}
}

func TestRoomMixedHarnessHeadsAndExistingSessionValidation(t *testing.T) {
	pooFixture := startPooServerFixture(t)
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	fs := avenortest.NewAt(t, filepath.Join(root, "avenor", "derby.sock"))
	engine, err := harness.NewManager(context.Background(), harness.Options{
		StateRoot:  root,
		Supervisor: &cmdEngineSupervisor{fs: fs},
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("harness.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	driver := newCompositeHeadDriver(
		&pooHeadDriver{socket: pooFixture.socket, version: "test-version", bindings: bindings},
		&avenorHeadDriver{engine: engine, bindings: bindings},
	)
	mgr, err := room.NewManager(context.Background(), room.Options{
		StateRoot: root,
		Driver:    driver,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("room.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	ext := derbyExtension{bindings: bindings, engine: engine, room: newRoomSurface(mgr, gate)}
	_, ws := initRoomProxy(t, ext)

	createReply := wsRequest(t, ws, "create", "derby/room.create", map[string]any{
		"name":        "all-harnesses",
		"working_dir": "-",
		"heads": []any{
			map[string]any{"name": "poo-head", "harness": "poo"},
			map[string]any{"name": "agy-head", "harness": "agy", "model": "test-model"},
			map[string]any{"name": "claude-head", "harness": "claude", "model": "sonnet", "reasoning": "high"},
			map[string]any{"name": "codex-head", "harness": "codex", "model": "gpt-5-codex", "reasoning": "medium"},
		},
	})
	if createReply.Error != nil {
		t.Fatalf("room.create all harnesses: %+v", createReply.Error)
	}
	var created struct {
		Room room.Detail `json:"room"`
	}
	if err := json.Unmarshal(createReply.Result, &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	roomID := created.Room.RoomID
	heads := map[string]room.Head{}
	for _, head := range created.Room.Heads {
		heads[head.Name] = head
	}
	if len(heads) != 4 {
		t.Fatalf("heads = %+v, want 4", created.Room.Heads)
	}
	if pooHead := heads["poo-head"]; pooHead.SessionID == "" || strings.HasPrefix(pooHead.SessionID, "av-") {
		t.Fatalf("poo head = %+v, want native session id", pooHead)
	}
	for _, tc := range []struct {
		name    string
		harness string
	}{
		{"agy-head", room.HarnessAgy},
		{"claude-head", room.HarnessClaude},
		{"codex-head", room.HarnessCodex},
	} {
		head := heads[tc.name]
		if !strings.HasPrefix(head.SessionID, "av-") {
			t.Fatalf("%s = %+v, want av- session id", tc.name, head)
		}
		binding, ok := bindings.Lookup(head.SessionID)
		if !ok || binding.RoomID != roomID || binding.Harness != tc.harness || binding.Dir != created.Room.WorkingDir {
			t.Fatalf("%s binding = %+v ok=%v, want harness %s", tc.name, binding, ok, tc.harness)
		}
	}

	for _, tc := range []struct {
		name    string
		harness string
	}{
		{"agy-copy", room.HarnessAgy},
		{"claude-copy", room.HarnessClaude},
		{"codex-copy", room.HarnessCodex},
	} {
		source := heads[roomHarnessHeadName(tc.harness)]
		_, attached, addErr := mgr.AddHead(context.Background(), roomID, room.HeadSpec{
			Name: tc.name, Harness: tc.harness, SessionID: source.SessionID,
		})
		if addErr != nil || attached.SessionID != source.SessionID || attached.Harness != tc.harness {
			t.Fatalf("attach existing %s session = %+v, %+v", tc.harness, attached, addErr)
		}
	}
	if _, _, addErr := mgr.AddHead(context.Background(), roomID, room.HeadSpec{
		Name: "mismatch", Harness: room.HarnessAgy, SessionID: heads["claude-head"].SessionID,
	}); addErr == nil || addErr.DataCode != room.DataInvalidParams {
		t.Fatalf("mismatched harness attach = %+v, want invalid_params", addErr)
	}
}

func roomHarnessHeadName(harnessName string) string {
	switch harnessName {
	case room.HarnessAgy:
		return "agy-head"
	case room.HarnessClaude:
		return "claude-head"
	case room.HarnessCodex:
		return "codex-head"
	default:
		return "poo-head"
	}
}

func TestRoomRemoveHeadAndPerHeadAbortRPC(t *testing.T) {
	driver := &cmdRoomDriver{}
	ext, _, _, _ := roomTestExtension(t, driver)
	createParams, _ := json.Marshal(map[string]any{
		"name":        "rpc-multi",
		"working_dir": "-",
		"heads": []map[string]any{
			{"name": "lead", "harness": room.HarnessPoo},
			{"name": "reviewer", "harness": room.HarnessCodex},
		},
	})
	createRes, rerr := ext.Dispatch("derby/room.create", createParams, nil)
	if rerr != nil {
		t.Fatalf("room.create: %+v", rerr)
	}
	rawCreate, _ := json.Marshal(createRes)
	var created struct {
		Room room.Detail `json:"room"`
	}
	if err := json.Unmarshal(rawCreate, &created); err != nil {
		t.Fatal(err)
	}

	removeParams, _ := json.Marshal(map[string]any{
		"room_id": created.Room.RoomID,
		"head":    "reviewer",
	})
	removeRes, rerr := ext.Dispatch("derby/room.remove_head", removeParams, nil)
	if rerr != nil {
		t.Fatalf("room.remove_head: %+v", rerr)
	}
	rawRemove, _ := json.Marshal(removeRes)
	var removed struct {
		Room room.Detail `json:"room"`
	}
	if err := json.Unmarshal(rawRemove, &removed); err != nil || len(removed.Room.Heads) != 1 || removed.Room.Heads[0].Name != "lead" {
		t.Fatalf("room.remove_head result = %s (%v)", rawRemove, err)
	}

	abortParams, _ := json.Marshal(map[string]any{
		"room_id": created.Room.RoomID,
		"head":    "lead",
	})
	abortRes, rerr := ext.Dispatch("derby/room.abort", abortParams, nil)
	if rerr != nil {
		t.Fatalf("room.abort(head): %+v", rerr)
	}
	rawAbort, _ := json.Marshal(abortRes)
	var aborted struct {
		Aborted bool `json:"aborted"`
	}
	if err := json.Unmarshal(rawAbort, &aborted); err != nil || aborted.Aborted {
		t.Fatalf("idle room.abort(head) = %s (%v)", rawAbort, err)
	}

	emptyHeadAbort, _ := json.Marshal(map[string]any{
		"room_id": created.Room.RoomID,
		"head":    "",
	})
	if _, rerr := ext.Dispatch("derby/room.abort", emptyHeadAbort, nil); rerr == nil || rerr.Code != codeInvalidParams {
		t.Fatalf("room.abort(head=\"\") = %+v, want invalid_params", rerr)
	}
}

func TestPooHeadDriverSteerAndHandoffDigest(t *testing.T) {
	socket := localPath(t)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var steerMu sync.Mutex
	var gotSteerMode, gotSteerText string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				reader := bufio.NewReader(c)
				write := func(v any) {
					b, _ := json.Marshal(v)
					_, _ = c.Write(append(b, '\n'))
				}
				for {
					line, err := reader.ReadBytes('\n')
					if err != nil {
						return
					}
					var env struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
						Params json.RawMessage `json:"params"`
					}
					if json.Unmarshal(line, &env) != nil || env.Method == "" {
						continue
					}
					switch env.Method {
					case "poo/initialize":
						write(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"protocol_version": 1}})
					case "run/message":
						var p struct {
							Mode string `json:"mode"`
							Text string `json:"text"`
						}
						_ = json.Unmarshal(env.Params, &p)
						steerMu.Lock()
						gotSteerMode = p.Mode
						gotSteerText = p.Text
						steerMu.Unlock()
						write(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"input_id": "in-1"}})
					case "session/history":
						write(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{
							"has_more": false,
							"items": []map[string]any{
								{"seq": 1, "type": "message.user", "role": "user", "text": "inspect cache"},
								{"seq": 2, "type": "tool.call", "tool": "read_file"},
								{"seq": 3, "type": "message.assistant", "role": "assistant", "text": "found stale key"},
							},
						}})
					}
				}
			}(conn)
		}
	}()

	driver := &pooHeadDriver{socket: socket, version: "test"}
	head := room.Head{Name: "poo", SessionID: "sess-1", Harness: room.HarnessPoo}
	if !driver.CanSteer(head) {
		t.Fatal("pooHeadDriver.CanSteer = false, want true")
	}
	// Steer without active run returns DataNotFound so Send falls back to starting a run.
	err = driver.Steer(context.Background(), head, "hi")
	var steerEngErr *room.EngineError
	if !errors.As(err, &steerEngErr) || steerEngErr.DataCode != room.DataNotFound {
		t.Fatalf("Steer without active run = %v, want *room.EngineError with data code %q", err, room.DataNotFound)
	}
	run := &pooActiveRun{key: roomHeadKey(head)}
	driver.registerActive(run)
	defer driver.unregisterActive(run)
	if err := driver.Steer(context.Background(), head, "change plan"); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	steerMu.Lock()
	mode, txt := gotSteerMode, gotSteerText
	steerMu.Unlock()
	if mode != "steer" || txt != "change plan" {
		t.Fatalf("run/message got mode=%q text=%q, want steer / change plan", mode, txt)
	}

	digest, err := driver.ReadSessionHandoff(context.Background(), "sess-1", room.HarnessPoo, "/tmp/repo")
	if err != nil {
		t.Fatalf("ReadSessionHandoff: %v", err)
	}
	for _, want := range []string{"Attached session handoff (session sess-1, harness poo, dir /tmp/repo):", "Tools used: read_file", "User: inspect cache", "Assistant: found stale key"} {
		if !strings.Contains(digest, want) {
			t.Errorf("digest missing %q:\n%s", want, digest)
		}
	}
	if got := mapPooDataCode("not_running"); got != room.DataNotFound {
		t.Fatalf("mapPooDataCode(not_running) = %q, want %q", got, room.DataNotFound)
	}
	userRole := "user"
	longText := strings.Repeat("é", 1000)
	longItems := make([]harness.HistoryItem, 0, 20)
	for i := 0; i < 20; i++ {
		longItems = append(longItems, harness.HistoryItem{
			Seq:  int64(i + 1),
			Type: "message.user",
			Role: &userRole,
			Text: &longText,
		})
	}
	bounded := formatSessionHandoff("sess-long", room.HarnessPoo, "/tmp/repo", longItems)
	if len(bounded) > handoffMaxBytes {
		t.Fatalf("formatSessionHandoff len = %d, exceeds %d", len(bounded), handoffMaxBytes)
	}
	if !utf8.ValidString(bounded) {
		t.Fatalf("formatSessionHandoff returned invalid UTF-8")
	}
	if !strings.Contains(bounded, "…") {
		t.Fatalf("formatSessionHandoff did not truncate oversized multi-byte item")
	}
}
