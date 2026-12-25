package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type hookBindings struct {
	*store.Bindings
	mu            sync.Mutex
	beforePublish func(id string)
	publishErr    error
	hideErr       error
}

func (h *hookBindings) Publish(id, projectID, dir string) error {
	return h.publish(id, func() error {
		return h.Bindings.Publish(id, projectID, dir)
	})
}

func (h *hookBindings) PublishWithHarnessPlacement(id, projectID, dir, harness, placement string) error {
	return h.publish(id, func() error {
		return h.Bindings.PublishWithHarnessPlacement(id, projectID, dir, harness, placement)
	})
}

func (h *hookBindings) publish(id string, write func() error) error {
	h.mu.Lock()
	beforePublish := h.beforePublish
	publishErr := h.publishErr
	h.mu.Unlock()
	if beforePublish != nil {
		beforePublish(id)
	}
	if publishErr != nil {
		return publishErr
	}
	return write()
}

func (h *hookBindings) Hide(id string) error {
	h.mu.Lock()
	hideErr := h.hideErr
	h.mu.Unlock()
	if hideErr != nil {
		return hideErr
	}
	return h.Bindings.Hide(id)
}

func (h *hookBindings) setHideErr(err error) {
	h.mu.Lock()
	h.hideErr = err
	h.mu.Unlock()
}

func testGateProject(t *testing.T, id, root string) projects.ProjectRecord {
	t.Helper()
	canonical, err := ledger.CanonicalRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	return projects.ProjectRecord{
		ProjectID: id,
		RootPath:  canonical,
		RootHash:  ledger.RootHash(canonical),
	}
}

func testGate(t *testing.T, bindings gateBindings, listProjects func() ([]projects.ProjectRecord, error), root, profile string) *sessionGate {
	t.Helper()
	gate, err := newSessionGate(bindings, listProjects, root, profile, nil)
	if err != nil {
		t.Fatal(err)
	}
	return gate
}

func startGateProxy(t *testing.T, gate *sessionGate) (*fakeUpstreamConn, *websocket.Conn) {
	t.Helper()
	up := newFakeUpstream()
	p := newProxy(up, derbyExtension{}, "test-version")
	p.gate = gate
	ws, _ := startTestProxy(t, p)
	return awaitFakeConn(t, up), ws
}

func decodeGateRequest(t *testing.T, line []byte) (json.RawMessage, string, map[string]json.RawMessage) {
	t.Helper()
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(line, &req); err != nil {
		t.Fatalf("decode upstream request %s: %v", line, err)
	}
	return req.ID, req.Method, decodeRawMap(t, req.Params)
}

func gateParamString(t *testing.T, params map[string]json.RawMessage, name string) string {
	t.Helper()
	raw, ok := params[name]
	if !ok {
		t.Fatalf("params missing %q: %v", name, params)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("param %q = %s: %v", name, raw, err)
	}
	return value
}

func TestGateCreateResolvesProjectSlug(t *testing.T) {
	root := t.TempDir()
	bindingsPath := filepath.Join(t.TempDir(), "bindings.json")
	bindings, err := store.OpenBindings(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	projectDir := t.TempDir()
	project := testGateProject(t, "demo", projectDir)
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) {
		return []projects.ProjectRecord{project}, nil
	}, root, "configured-profile")
	conn, ws := startGateProxy(t, gate)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"c1","method":"session/create","params":{"working_dir":"demo","profile":"","mode":"logged","name":"demo run"}}`)
	reqID, method, params := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	var createKey string
	if err := json.Unmarshal(reqID, &createKey); err != nil || !strings.HasPrefix(createKey, "c1-") || method != "session/create" {
		t.Fatalf("upstream create = id %s method %q, want a proxy-minted c1-* id", reqID, method)
	}
	if got := gateParamString(t, params, "working_dir"); got != project.RootPath {
		t.Fatalf("forwarded working_dir = %q, want canonical root %q", got, project.RootPath)
	}
	if got := gateParamString(t, params, "profile"); got != "configured-profile" {
		t.Fatalf("forwarded profile = %q, want configured-profile", got)
	}
	if got := gateParamString(t, params, "name"); got != "demo run" {
		t.Fatalf("forwarded name = %q", got)
	}
	if got := gateParamString(t, params, "mode"); got != "logged" {
		t.Fatalf("forwarded mode = %q", got)
	}

	result := `{"session_id":"s1","name":"demo run","mode":"logged","working_dir":` + quoteJSON(t, project.RootPath) + `}`
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, reqID, result))
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error != nil || string(reply.ID) != `"c1"` || string(reply.Result) != result {
		t.Fatalf("create reply = %+v", reply)
	}

	row, ok := bindings.Lookup("s1")
	if !ok || row.ProjectID != "demo" || row.Dir != project.RootPath || row.Deleted {
		t.Fatalf("binding = %+v, %v", row, ok)
	}
	reopened, err := store.OpenBindings(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	row, ok = reopened.Lookup("s1")
	if !ok || row.ProjectID != "demo" || row.Dir != project.RootPath || row.Deleted {
		t.Fatalf("reopened binding = %+v, %v", row, ok)
	}
}

func TestGateCreateTempWorkspace(t *testing.T) {
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	conn, ws := startGateProxy(t, gate)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"c1","method":"session/create","params":{"working_dir":"-"}}`)
	reqID, method, params := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	if method != "session/create" {
		t.Fatalf("upstream method = %q", method)
	}
	dir1 := gateParamString(t, params, "working_dir")
	if filepath.Dir(dir1) != filepath.Join(root, "workspaces") || !strings.HasPrefix(filepath.Base(dir1), "session-") {
		t.Fatalf("temp workspace = %q, want under %q", dir1, filepath.Join(root, "workspaces"))
	}
	info, err := os.Stat(dir1)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("temp workspace %q stat = %+v, %v", dir1, info, err)
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"session_id":"s1"}}`, reqID))
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error != nil {
		t.Fatalf("create reply error = %+v", reply.Error)
	}
	row, ok := bindings.Lookup("s1")
	if !ok || row.Dir != dir1 || row.ProjectID != "" || row.Deleted {
		t.Fatalf("binding = %+v, %v", row, ok)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"c2","method":"session/create","params":{"working_dir":"-"}}`)
	reqID, _, params = decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	dir2 := gateParamString(t, params, "working_dir")
	if dir2 == dir1 {
		t.Fatalf("second workspace reused %q", dir2)
	}
	if _, err := os.Stat(dir2); err != nil {
		t.Fatalf("second workspace missing before upstream error: %v", err)
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"create failed","data":{"code":"store_error"}}}`, reqID))
	failed := decodeTestFrame(t, readWSFrame(t, ws))
	if failed.Error == nil || failed.Error.Message != "create failed" {
		t.Fatalf("failed create reply = %+v", failed)
	}
	if _, err := os.Stat(dir2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed temp workspace still exists: %v", err)
	}
	if _, err := os.Stat(dir1); err != nil {
		t.Fatalf("published temp workspace removed: %v", err)
	}
	if _, ok := bindings.Lookup("s2"); ok {
		t.Fatal("failed create persisted a binding")
	}
}

func TestGateCreateRefusesRawDirAndSessionDir(t *testing.T) {
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	projectDir := t.TempDir()
	project := testGateProject(t, "demo", projectDir)
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) {
		return []projects.ProjectRecord{project}, nil
	}, root, "")
	conn, ws := startGateProxy(t, gate)

	rawDir := `{"jsonrpc":"2.0","id":"raw","method":"session/create","params":{"working_dir":` + quoteJSON(t, project.RootPath) + `}}`
	writeWSFrame(t, ws, rawDir)
	rawReply := decodeTestFrame(t, readWSFrame(t, ws))
	if rawReply.Error == nil || rawReply.Error.Code != codeServerError || rpcDataCode(rawReply.Error.Data) != "path_not_allowed" {
		t.Fatalf("raw dir reply = %+v", rawReply)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"missing","method":"session/create","params":{"working_dir":"unregistered"}}`)
	missingReply := decodeTestFrame(t, readWSFrame(t, ws))
	if missingReply.Error == nil || missingReply.Error.Code != codeServerError || rpcDataCode(missingReply.Error.Data) != "not_found" {
		t.Fatalf("unregistered slug reply = %+v", missingReply)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"override","method":"session/create","params":{"working_dir":"-","session_dir":"/elsewhere"}}`)
	overrideReply := decodeTestFrame(t, readWSFrame(t, ws))
	if overrideReply.Error == nil || overrideReply.Error.Code != codeInvalidParams || rpcDataCode(overrideReply.Error.Data) != "invalid_params" || overrideReply.Error.Message != "session_dir overrides are not allowed" {
		t.Fatalf("session_dir reply = %+v", overrideReply)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"load-override","method":"session/load","params":{"session_id":"plain","session_dir":"/elsewhere"}}`)
	loadOverride := decodeTestFrame(t, readWSFrame(t, ws))
	if loadOverride.Error == nil || loadOverride.Error.Code != codeInvalidParams || rpcDataCode(loadOverride.Error.Data) != "invalid_params" || loadOverride.Error.Message != "session_dir overrides are not allowed" {
		t.Fatalf("load session_dir reply = %+v", loadOverride)
	}
	for _, bad := range []string{"../escape", "a/b", `a\b`, "..", ".", ""} {
		writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"load-bad","method":"session/load","params":{"session_id":`+quoteJSON(t, bad)+`}}`)
		badReply := decodeTestFrame(t, readWSFrame(t, ws))
		if badReply.Error == nil || badReply.Error.Code != codeInvalidParams || rpcDataCode(badReply.Error.Data) != "invalid_params" {
			t.Fatalf("load %q reply = %+v", bad, badReply)
		}
	}
	if writes := conn.written(); len(writes) != 0 {
		t.Fatalf("refused request reached upstream: %q", writes)
	}
	entries, err := os.ReadDir(filepath.Join(root, "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("refused create left workspaces: %v", entries)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"load-ok","method":"session/load","params":{"session_id":"plain"}}`)
	loadID, loadMethod, loadParams := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	var loadKey string
	if err := json.Unmarshal(loadID, &loadKey); err != nil || !strings.HasPrefix(loadKey, "c1-") || loadMethod != "session/load" || gateParamString(t, loadParams, "session_id") != "plain" {
		t.Fatalf("upstream load = id %s method %q params %v, want a proxy-minted c1-* id", loadID, loadMethod, loadParams)
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"session_id":"plain","mode":"logged"}}`, loadID))
	loadReply := decodeTestFrame(t, readWSFrame(t, ws))
	if loadReply.Error != nil || string(loadReply.ID) != `"load-ok"` || string(loadReply.Result) != `{"session_id":"plain","mode":"logged"}` {
		t.Fatalf("load reply = %+v", loadReply)
	}
}

func TestGateCreatePublishFailureCompensates(t *testing.T) {
	root := t.TempDir()
	bindingsPath := filepath.Join(t.TempDir(), "bindings.json")
	bindings, err := store.OpenBindings(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	wrapped := &hookBindings{Bindings: bindings, publishErr: errors.New("injected publish failure")}
	gate := testGate(t, wrapped, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	conn, ws := startGateProxy(t, gate)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"c1","method":"session/create","params":{"working_dir":"-"}}`)
	reqID, _, params := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	workspace := gateParamString(t, params, "working_dir")
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"session_id":"hidden-1"}}`, reqID))

	closeID, closeMethod, closeParams := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	if closeMethod != "session/close" || gateParamString(t, closeParams, "session_id") != "hidden-1" {
		t.Fatalf("compensating request = %s %s %v", closeID, closeMethod, closeParams)
	}
	var closeKey string
	if err := json.Unmarshal(closeID, &closeKey); err != nil || !strings.HasPrefix(closeKey, "d1-") {
		t.Fatalf("compensating id = %s, want proxy-minted d1-*", closeID)
	}
	if string(closeID) == string(reqID) {
		t.Fatalf("compensating request reused client id %s", closeID)
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{}}`, closeID))

	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error == nil || reply.Error.Code != codeServerError || rpcDataCode(reply.Error.Data) != "service_unavailable" {
		t.Fatalf("publish failure reply = %+v", reply)
	}
	if _, err := os.Stat(workspace); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("publish failure workspace still exists: %v", err)
	}
	row, ok := bindings.Lookup("hidden-1")
	if !ok || !row.Deleted {
		t.Fatalf("binding after hide = %+v, %v", row, ok)
	}
	reopened, err := store.OpenBindings(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	row, ok = reopened.Lookup("hidden-1")
	if !ok || !row.Deleted {
		t.Fatalf("reopened binding after hide = %+v, %v", row, ok)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"l1","method":"session/list","params":{}}`)
	listID, listMethod, _ := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	var listKey string
	if err := json.Unmarshal(listID, &listKey); err != nil || !strings.HasPrefix(listKey, "c1-") || listMethod != "session/list" {
		t.Fatalf("upstream list = id %s method %q, want a proxy-minted c1-* id", listID, listMethod)
	}
	rows := `[{"session_id":"hidden-1","working_dir":"/x","mode":"logged","created_at":"t","open":false},{"session_id":"visible-1","working_dir":"/y","mode":"logged","created_at":"t","open":false}]`
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"sessions":%s,"has_more":false}}`, listID, rows))
	listReply := decodeTestFrame(t, readWSFrame(t, ws))
	if listReply.Error != nil {
		t.Fatalf("list reply = %+v", listReply)
	}
	var listed struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
		HasMore bool `json:"has_more"`
	}
	if err := json.Unmarshal(listReply.Result, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Sessions) != 1 || listed.Sessions[0].SessionID != "visible-1" || listed.HasMore {
		t.Fatalf("listed = %+v, want only visible-1", listed)
	}
}

func TestGatePublishAndHideFailureStaysHidden(t *testing.T) {
	root := t.TempDir()
	bindingsPath := filepath.Join(t.TempDir(), "bindings.json")
	bindings, err := store.OpenBindings(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	wrapped := &hookBindings{
		Bindings:   bindings,
		publishErr: errors.New("injected publish failure"),
		hideErr:    errors.New("injected hide failure"),
	}
	gate := testGate(t, wrapped, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	conn, ws := startGateProxy(t, gate)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"c1","method":"session/create","params":{"working_dir":"-"}}`)
	reqID, _, params := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	workspace := gateParamString(t, params, "working_dir")
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"session_id":"hidden-1"}}`, reqID))
	closeID, closeMethod, closeParams := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	if closeMethod != "session/close" || gateParamString(t, closeParams, "session_id") != "hidden-1" {
		t.Fatalf("compensating request = %s %s %v", closeID, closeMethod, closeParams)
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{}}`, closeID))
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error == nil || reply.Error.Code != codeServerError || rpcDataCode(reply.Error.Data) != "service_unavailable" || string(reply.ID) != `"c1"` {
		t.Fatalf("publish and hide failure reply = %+v", reply)
	}
	if _, err := os.Stat(workspace); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed publication workspace still exists: %v", err)
	}
	if row, ok := bindings.Lookup("hidden-1"); ok {
		t.Fatalf("failed publish and hide left a binding: %+v", row)
	}
	if !gate.isHidden("hidden-1") {
		t.Fatal("hidden session was dropped before its tombstone was durable")
	}

	writesBefore := len(conn.written())
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"load-hidden","method":"session/load","params":{"session_id":"hidden-1"}}`)
	loadReply := decodeTestFrame(t, readWSFrame(t, ws))
	if loadReply.Error == nil || rpcDataCode(loadReply.Error.Data) != "not_found" {
		t.Fatalf("hidden session load reply = %+v", loadReply)
	}
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"attach-hidden","method":"session/attach","params":{"session_id":"hidden-1"}}`)
	attachReply := decodeTestFrame(t, readWSFrame(t, ws))
	if attachReply.Error == nil || rpcDataCode(attachReply.Error.Data) != "not_found" {
		t.Fatalf("hidden session attach reply = %+v", attachReply)
	}
	if writes := conn.written(); len(writes) != writesBefore {
		t.Fatalf("hidden session reached upstream: %q", writes[writesBefore:])
	}

	rows := `[{"session_id":"hidden-1","working_dir":"/x","mode":"logged","created_at":"t","open":false},{"session_id":"visible-1","working_dir":"/y","mode":"logged","created_at":"t","open":false}]`
	list := func(t *testing.T, clientID string) {
		t.Helper()
		writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"method":"session/list","params":{}}`, clientID))
		listID, listMethod, _ := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
		if listMethod != "session/list" {
			t.Fatalf("upstream list method = %q", listMethod)
		}
		conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"sessions":%s,"has_more":false}}`, listID, rows))
		listReply := decodeTestFrame(t, readWSFrame(t, ws))
		if listReply.Error != nil || string(listReply.ID) != fmt.Sprintf("%q", clientID) {
			t.Fatalf("list reply = %+v", listReply)
		}
		var listed struct {
			Sessions []struct {
				SessionID string `json:"session_id"`
			} `json:"sessions"`
			HasMore bool `json:"has_more"`
		}
		if err := json.Unmarshal(listReply.Result, &listed); err != nil {
			t.Fatal(err)
		}
		if len(listed.Sessions) != 1 || listed.Sessions[0].SessionID != "visible-1" || listed.HasMore {
			t.Fatalf("listed = %+v, want only visible-1", listed)
		}
	}
	list(t, "l1")
	if row, ok := bindings.Lookup("hidden-1"); ok {
		t.Fatalf("failed hide tombstone appeared after a list: %+v", row)
	}
	if !gate.isHidden("hidden-1") {
		t.Fatal("hidden session was dropped while its hide still failed")
	}

	wrapped.setHideErr(nil)
	list(t, "l2")
	row, ok := bindings.Lookup("hidden-1")
	if !ok || !row.Deleted {
		t.Fatalf("recovered hide binding = %+v, %v", row, ok)
	}
	reopened, err := store.OpenBindings(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	row, ok = reopened.Lookup("hidden-1")
	if !ok || !row.Deleted {
		t.Fatalf("reopened binding after recovered hide = %+v, %v", row, ok)
	}
	if gate.isHidden("hidden-1") {
		t.Fatal("hidden set kept the session after the tombstone became durable")
	}
}

func TestGateForkInheritsBinding(t *testing.T) {
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	parentDir := t.TempDir()
	canonical, err := ledger.CanonicalRoot(parentDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("parent", "demo", canonical); err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	conn, ws := startGateProxy(t, gate)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"f1","method":"session/fork","params":{"session_id":"parent","at_seq":3}}`)
	reqID, method, params := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	var forkKey string
	if err := json.Unmarshal(reqID, &forkKey); err != nil || !strings.HasPrefix(forkKey, "c1-") || method != "session/fork" || gateParamString(t, params, "session_id") != "parent" {
		t.Fatalf("upstream fork = id %s method %q params %v, want a proxy-minted c1-* id", reqID, method, params)
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"session_id":"child","mode":"logged"}}`, reqID))
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error != nil || string(reply.ID) != `"f1"` {
		t.Fatalf("fork reply = %+v", reply)
	}
	row, ok := bindings.Lookup("child")
	if !ok || row.ProjectID != "demo" || row.Dir != canonical || row.Deleted {
		t.Fatalf("fork binding = %+v, %v", row, ok)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"f2","method":"session/fork","params":{"session_id":"parent","session_dir":"/elsewhere"}}`)
	override := decodeTestFrame(t, readWSFrame(t, ws))
	if override.Error == nil || override.Error.Code != codeInvalidParams || rpcDataCode(override.Error.Data) != "invalid_params" {
		t.Fatalf("fork session_dir reply = %+v", override)
	}
	if writes := conn.written(); len(writes) != 1 {
		t.Fatalf("refused fork reached upstream: %q", writes)
	}
}

func TestGateForkRefusesHiddenSource(t *testing.T) {
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("tombstoned", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := bindings.Hide("tombstoned"); err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	gate.markHidden("pending-hidden")
	conn, ws := startGateProxy(t, gate)

	for _, tc := range []struct {
		id, source string
		code       int
		dataCode   string
	}{
		{"tombstone", "tombstoned", codeServerError, "not_found"},
		{"pending", "pending-hidden", codeServerError, "not_found"},
		{"invalid", "../escape", codeInvalidParams, dataInvalidParams},
	} {
		writeWSFrame(t, ws, fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"method":"session/fork","params":{"session_id":%q}}`, tc.id, tc.source))
		reply := decodeTestFrame(t, readWSFrame(t, ws))
		if reply.Error == nil || reply.Error.Code != tc.code || rpcDataCode(reply.Error.Data) != tc.dataCode {
			t.Fatalf("fork %s reply = %+v, want %d/%s", tc.source, reply, tc.code, tc.dataCode)
		}
	}
	if writes := conn.written(); len(writes) != 0 {
		t.Fatalf("refused fork reached upstream: %q", writes)
	}
	if row, ok := bindings.Lookup("pending-hidden"); ok {
		t.Fatalf("refused fork published a binding: %+v", row)
	}
}

type fakeListRow struct {
	id  string
	raw string
}

type recordedListRequest struct {
	id       string
	limit    int
	before   string
	liveOnly bool
}

type listResponder struct {
	mu       sync.Mutex
	requests []recordedListRequest
	errCh    chan error
}

func (r *listResponder) record(req recordedListRequest) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	r.mu.Unlock()
}

func (r *listResponder) requestsSnapshot() []recordedListRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedListRequest(nil), r.requests...)
}

func serveFakeListPages(t *testing.T, conn *fakeUpstreamConn, rows []fakeListRow, pageSize int) *listResponder {
	t.Helper()
	recorder := &listResponder{errCh: make(chan error, 1)}
	stop := make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	shutdown := func() {
		once.Do(func() { close(stop) })
		<-done
	}
	t.Cleanup(shutdown)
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
				var params struct {
					Limit    int    `json:"limit"`
					Before   string `json:"before"`
					LiveOnly bool   `json:"live_only"`
				}
				if err := json.Unmarshal(req.Params, &params); err != nil {
					recorder.errCh <- err
					return
				}
				var id string
				if err := json.Unmarshal(req.ID, &id); err != nil {
					recorder.errCh <- err
					return
				}
				recorder.record(recordedListRequest{id: id, limit: params.Limit, before: params.Before, liveOnly: params.LiveOnly})
				var page []fakeListRow
				hasMore := false
				for _, row := range rows {
					if params.Before != "" && row.id >= params.Before {
						continue
					}
					if len(page) == pageSize {
						hasMore = true
						break
					}
					page = append(page, row)
				}
				var b strings.Builder
				b.WriteString(`{"jsonrpc":"2.0","id":`)
				b.Write(req.ID)
				b.WriteString(`,"result":{"sessions":[`)
				for i, row := range page {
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
					recorder.errCh <- errors.New("connection closed before list reply")
					return
				case <-stop:
					return
				}
			}
		}
	}()
	return recorder
}

func TestGateListSkipsHiddenAndPagesExactly(t *testing.T) {
	row := func(id, extra string) fakeListRow {
		return fakeListRow{id: id, raw: `{ "session_id": "` + id + `", "working_dir": "/w/` + id + `", "mode": "logged", "created_at": "2026-01-01T00:00:00Z", "open": false` + extra + ` }`}
	}
	run := func(t *testing.T, rows []fakeListRow, hidden []string, wantIDs []string, wantMore bool) {
		t.Helper()
		root := t.TempDir()
		bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range hidden {
			if err := bindings.Hide(id); err != nil {
				t.Fatal(err)
			}
		}
		gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
		conn, ws := startGateProxy(t, gate)
		responder := serveFakeListPages(t, conn, rows, 2)

		writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"l1","method":"session/list","params":{"limit":3}}`)
		reply := decodeTestFrame(t, readWSFrame(t, ws))
		if reply.Error != nil {
			t.Fatalf("list reply = %+v", reply)
		}
		var listed struct {
			Sessions []json.RawMessage `json:"sessions"`
			HasMore  bool              `json:"has_more"`
		}
		if err := json.Unmarshal(reply.Result, &listed); err != nil {
			t.Fatalf("decode list result %s: %v", reply.Result, err)
		}
		if listed.HasMore != wantMore {
			t.Fatalf("has_more = %v, want %v (result %s)", listed.HasMore, wantMore, reply.Result)
		}
		if len(listed.Sessions) != len(wantIDs) {
			t.Fatalf("rows = %d, want %d (%s)", len(listed.Sessions), len(wantIDs), reply.Result)
		}
		byID := map[string]fakeListRow{}
		for _, row := range rows {
			byID[row.id] = row
		}
		for i, raw := range listed.Sessions {
			if string(raw) != byID[wantIDs[i]].raw {
				t.Fatalf("row %d = %s, want byte-for-byte %s", i, raw, byID[wantIDs[i]].raw)
			}
		}
		requests := responder.requestsSnapshot()
		if len(requests) < 2 {
			t.Fatalf("upstream list requests = %+v, want paging past the first page", requests)
		}
		if !strings.HasPrefix(requests[0].id, "c1-") || requests[0].limit != 50 || requests[0].before != "" {
			t.Fatalf("first upstream list request = %+v, want a proxy-minted c1-* id", requests[0])
		}
		for _, req := range requests[1:] {
			if !strings.HasPrefix(req.id, "d1-") || req.limit != 50 {
				t.Fatalf("paged upstream list request = %+v", req)
			}
		}
		if reqs := responder.requestsSnapshot(); len(reqs) < 2 || reqs[1].before != rows[1].id {
			t.Fatalf("second page before = %q, want last row id %q", reqs[1].before, rows[1].id)
		}
	}

	t.Run("more visible rows exist", func(t *testing.T) {
		rows := []fakeListRow{
			row("s8", `, "extra": {"n": 1.50}`),
			row("s7", `, "extra": {"hidden": true}`),
			row("s6", ``),
			row("s5", ``),
			row("s4", ``),
			row("s3", ``),
		}
		run(t, rows, []string{"s7", "s4"}, []string{"s8", "s6", "s5"}, true)
	})
	t.Run("only hidden rows remain", func(t *testing.T) {
		rows := []fakeListRow{
			row("s8", `, "extra": {"n": 1.50}`),
			row("s7", ``),
			row("s6", ``),
			row("s5", ``),
			row("s4", ``),
			row("s3", ``),
		}
		run(t, rows, []string{"s7", "s4", "s3"}, []string{"s8", "s6", "s5"}, false)
	})
}

func TestGateListWaitsForPublication(t *testing.T) {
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
	listAtLock := make(chan struct{})
	var listOnce sync.Once
	gate.beforeListLock = func() { listOnce.Do(func() { close(listAtLock) }) }
	conn, ws := startGateProxy(t, gate)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"c1","method":"session/create","params":{"working_dir":"-"}}`)
	reqID, _, params := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	if gateParamString(t, params, "working_dir") == "" {
		t.Fatal("create forwarded an empty working_dir")
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"session_id":"new-session"}}`, reqID))
	<-atPublish

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"l1","method":"session/list","params":{"limit":10}}`)
	<-listAtLock
	select {
	case line := <-conn.wrote:
		t.Fatalf("list reached upstream while publication was blocked: %s", line)
	case <-time.After(200 * time.Millisecond):
	}
	if lines := conn.written(); len(lines) != 1 {
		t.Fatalf("upstream received %d frames while publication was blocked, want only the create request", len(lines))
	}
	close(releasePublish)

	listID, listMethod, _ := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	var listKey string
	if err := json.Unmarshal(listID, &listKey); err != nil || !strings.HasPrefix(listKey, "c1-") || listMethod != "session/list" {
		t.Fatalf("upstream list = id %s method %q, want a proxy-minted c1-* id", listID, listMethod)
	}
	row, ok := bindings.Lookup("new-session")
	if !ok || row.Deleted {
		t.Fatalf("list reached upstream before publication: binding = %+v, %v", row, ok)
	}
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"sessions":[{"session_id":"new-session","working_dir":"/w","mode":"logged","created_at":"t","open":false}],"has_more":false}}`, listID))

	seen := map[string]bool{}
	for len(seen) < 2 {
		frame := decodeTestFrame(t, readWSFrame(t, ws))
		if frame.Error != nil {
			t.Fatalf("frame error = %+v", frame.Error)
		}
		var key string
		if err := json.Unmarshal(frame.ID, &key); err != nil {
			t.Fatalf("frame id %s: %v", frame.ID, err)
		}
		seen[key] = true
		if key == "l1" {
			var listed struct {
				Sessions []struct {
					SessionID string `json:"session_id"`
				} `json:"sessions"`
			}
			if err := json.Unmarshal(frame.Result, &listed); err != nil {
				t.Fatal(err)
			}
			if len(listed.Sessions) != 1 || listed.Sessions[0].SessionID != "new-session" {
				t.Fatalf("list reply = %s", frame.Result)
			}
		}
	}
}

func TestProxyClientIDCannotCollideWithInternal(t *testing.T) {
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := bindings.Hide("s2"); err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	conn, ws := startGateProxy(t, gate)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"l1","method":"session/list","params":{"limit":1}}`)
	firstID, firstMethod, _ := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	var firstKey string
	if err := json.Unmarshal(firstID, &firstKey); err != nil || !strings.HasPrefix(firstKey, "c1-") || firstMethod != "session/list" {
		t.Fatalf("upstream list = id %s method %q, want a proxy-minted c1-* id", firstID, firstMethod)
	}
	firstPage := `[{"session_id":"s3","working_dir":"/w","mode":"logged","created_at":"t","open":false},{"session_id":"s2","working_dir":"/w","mode":"logged","created_at":"t","open":false}]`
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"sessions":%s,"has_more":true}}`, firstID, firstPage))

	internalID, internalMethod, internalParams := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	if internalMethod != "session/list" || string(internalID) != `"d1-1"` {
		t.Fatalf("internal page request = id %s method %q", internalID, internalMethod)
	}
	if got := gateParamString(t, internalParams, "before"); got != "s2" {
		t.Fatalf("internal page before = %q, want s2", got)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"d1-1","method":"session/get","params":{"session_id":"plain-d"}}`)
	directDID, directDMethod, _ := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"c1","method":"session/get","params":{"session_id":"plain-c"}}`)
	directCID, directCMethod, _ := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	for name, got := range map[string]json.RawMessage{"d1-1 client": directDID, "c1 client": directCID} {
		var key string
		if err := json.Unmarshal(got, &key); err != nil || !strings.HasPrefix(key, "c1-") {
			t.Fatalf("%s upstream id = %s, want a proxy-minted c1-* id", name, got)
		}
	}
	if directDMethod != "session/get" || directCMethod != "session/get" || string(directDID) == string(directCID) || string(directDID) == string(internalID) {
		t.Fatalf("upstream requests collided: d=%s/%s c=%s/%s internal=%s", directDID, directDMethod, directCID, directCMethod, internalID)
	}

	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"sessions":[{"session_id":"s1","working_dir":"/w","mode":"logged","created_at":"t","open":false}],"has_more":false}}`, internalID))
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"session_id":"plain-c"}}`, directCID))
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"session_id":"plain-d"}}`, directDID))

	seen := map[string]bool{}
	for len(seen) < 3 {
		frame := decodeTestFrame(t, readWSFrame(t, ws))
		if frame.Error != nil {
			t.Fatalf("frame error = %+v", frame.Error)
		}
		var key string
		if err := json.Unmarshal(frame.ID, &key); err != nil {
			t.Fatalf("frame id %s: %v", frame.ID, err)
		}
		if seen[key] {
			t.Fatalf("duplicate reply id %q", key)
		}
		seen[key] = true
		switch key {
		case "d1-1":
			if string(frame.Result) != `{"session_id":"plain-d"}` {
				t.Fatalf("d1-1 reply = %s, want plain-d", frame.Result)
			}
		case "c1":
			if string(frame.Result) != `{"session_id":"plain-c"}` {
				t.Fatalf("c1 reply = %s, want plain-c", frame.Result)
			}
		case "l1":
			var listed struct {
				Sessions []struct {
					SessionID string `json:"session_id"`
				} `json:"sessions"`
				HasMore bool `json:"has_more"`
			}
			if err := json.Unmarshal(frame.Result, &listed); err != nil {
				t.Fatal(err)
			}
			if len(listed.Sessions) != 1 || listed.Sessions[0].SessionID != "s3" || !listed.HasMore {
				t.Fatalf("list reply = %s, want s3 with has_more", frame.Result)
			}
		default:
			t.Fatalf("unexpected reply id %q", key)
		}
	}
}

func TestGateRefusesWhileDraining(t *testing.T) {
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	requests := new(admissions)
	requests.seal()
	gate, err := newSessionGate(bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "", requests)
	if err != nil {
		t.Fatal(err)
	}
	conn, ws := startGateProxy(t, gate)

	requestsToSend := []string{
		`{"jsonrpc":"2.0","id":"create","method":"session/create","params":{"working_dir":"-"}}`,
		`{"jsonrpc":"2.0","id":"fork","method":"session/fork","params":{"session_id":"parent"}}`,
		`{"jsonrpc":"2.0","id":"load","method":"session/load","params":{"session_id":"plain"}}`,
		`{"jsonrpc":"2.0","id":"list","method":"session/list","params":{}}`,
	}
	for _, frame := range requestsToSend {
		writeWSFrame(t, ws, frame)
		reply := decodeTestFrame(t, readWSFrame(t, ws))
		if reply.Error == nil || reply.Error.Code != codeServerError || rpcDataCode(reply.Error.Data) != "service_unavailable" {
			t.Fatalf("draining reply for %s = %+v", reply.ID, reply)
		}
	}
	if writes := conn.written(); len(writes) != 0 {
		t.Fatalf("draining gate reached upstream: %q", writes)
	}
	entries, err := os.ReadDir(filepath.Join(root, "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("draining create left workspaces: %v", entries)
	}
}

func quoteJSON(t *testing.T, value string) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestGateCreateTempWorkspaceAgainstPooServer(t *testing.T) {
	fixture := startPooServerFixture(t)
	root := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	p := newProxy(unixUpstream{path: fixture.socket}, derbyExtension{}, "test-version")
	p.gate = gate
	ws, _ := startTestProxy(t, p)

	readFrame := func() []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		kind, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read websocket frame: %v", err)
		}
		if kind != websocket.MessageText {
			t.Fatalf("frame kind = %v", kind)
		}
		return data
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"derby-proxy-test","version":"1"},"protocol_versions":[1]}}`)
	initReply := decodeTestFrame(t, readFrame())
	if initReply.Error != nil {
		t.Fatalf("initialize error = %+v", initReply.Error)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"c1","method":"session/create","params":{"working_dir":"-"}}`)
	createReply := decodeTestFrame(t, readFrame())
	if createReply.Error != nil {
		t.Fatalf("create error = %+v", createReply.Error)
	}
	var created struct {
		SessionID  string `json:"session_id"`
		WorkingDir string `json:"working_dir"`
	}
	if err := json.Unmarshal(createReply.Result, &created); err != nil {
		t.Fatalf("decode create result %s: %v", createReply.Result, err)
	}
	if created.SessionID == "" {
		t.Fatalf("create result named no session: %s", createReply.Result)
	}
	row, ok := bindings.Lookup(created.SessionID)
	if !ok || row.Deleted || row.Dir == "" {
		t.Fatalf("create binding = %+v, %v", row, ok)
	}
	if filepath.Dir(row.Dir) != filepath.Join(root, "workspaces") || !strings.HasPrefix(filepath.Base(row.Dir), "session-") {
		t.Fatalf("binding dir = %q, want temp workspace under %q", row.Dir, filepath.Join(root, "workspaces"))
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"l1","method":"session/list","params":{}}`)
	listReply := decodeTestFrame(t, readFrame())
	if listReply.Error != nil {
		t.Fatalf("list error = %+v", listReply.Error)
	}
	var listed struct {
		Sessions []struct {
			SessionID  string `json:"session_id"`
			WorkingDir string `json:"working_dir"`
		} `json:"sessions"`
		HasMore bool `json:"has_more"`
	}
	if err := json.Unmarshal(listReply.Result, &listed); err != nil {
		t.Fatalf("decode list result %s: %v", listReply.Result, err)
	}
	found := false
	for _, session := range listed.Sessions {
		if session.SessionID == created.SessionID {
			found = true
			if session.WorkingDir != row.Dir && session.WorkingDir != created.WorkingDir {
				t.Fatalf("listed working_dir = %q, binding dir = %q", session.WorkingDir, row.Dir)
			}
		}
	}
	if !found {
		t.Fatalf("session/list did not return created session %q: %s", created.SessionID, listReply.Result)
	}

	resolver := bindingSessionDirectory(bindings, nil)
	dir, err := resolver(t.Context(), created.SessionID)
	if err != nil {
		t.Fatalf("binding resolver: %v", err)
	}
	canonical, err := ledger.CanonicalRoot(row.Dir)
	if err != nil || dir != canonical || dir != row.Dir {
		t.Fatalf("resolved dir = %q, want canonical %q (root %q, %v)", dir, row.Dir, canonical, err)
	}
}

func TestBindingSessionDirectory(t *testing.T) {
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	dir := t.TempDir()
	canonical, err := ledger.CanonicalRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("bound", "demo", canonical); err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("nodir", "demo", ""); err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("deleted", "demo", canonical); err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Delete("deleted"); err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("noncanonical", "demo", canonical+string(os.PathSeparator)+"."); err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("relative", "demo", "relative"); err != nil {
		t.Fatal(err)
	}
	linkedDir := filepath.Join(t.TempDir(), "linked")
	if err := os.Mkdir(linkedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkedCanonical, err := ledger.CanonicalRoot(linkedDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("moved", "demo", linkedCanonical); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(linkedDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), linkedDir); err != nil {
		t.Fatal(err)
	}

	resolver := bindingSessionDirectory(bindings, nil)
	got, err := resolver(ctx, "bound")
	if err != nil || got != canonical {
		t.Fatalf("bound = %q, %v, want %q", got, err, canonical)
	}
	for _, id := range []string{"missing", "nodir", "deleted"} {
		if _, err := resolver(ctx, id); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s err = %v, want os.ErrNotExist", id, err)
		}
	}
	for _, id := range []string{"noncanonical", "relative", "moved"} {
		if _, err := resolver(ctx, id); !errors.Is(err, ledger.ErrUnsafe) {
			t.Fatalf("%s err = %v, want ledger.ErrUnsafe", id, err)
		}
	}
}

func TestGateCreateHoldsSessionEventsUntilReplyIsSent(t *testing.T) {
	root := t.TempDir()
	base, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	inPublish := make(chan struct{})
	releasePublish := make(chan struct{})
	bindings := &hookBindings{
		Bindings: base,
		beforePublish: func(id string) {
			if id == "s-order" {
				close(inPublish)
				<-releasePublish
			}
		},
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	conn, ws := startGateProxy(t, gate)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"c1","method":"session/create","params":{"working_dir":"-"}}`)
	reqID, method, _ := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	if method != "session/create" {
		t.Fatalf("upstream method = %q", method)
	}

	// Send the create reply, wait until finishPublication is blocked inside
	// bindings.Publish, then send seq 1 + seq 2 notifications before releasing
	// publication. The client must receive the create reply first, then seq 1, then seq 2.
	conn.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"session_id":"s-order","opening":1}}`, reqID))
	select {
	case <-inPublish:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bindings.Publish")
	}
	conn.send(t, `{"jsonrpc":"2.0","method":"event","params":{"type":"feed.started","session_id":"s-order","seq":1,"feed":"avenor-status","origin":"feed","attempt":1}}`)
	conn.send(t, `{"jsonrpc":"2.0","method":"event","params":{"type":"run.started","session_id":"s-order","seq":2,"run_id":"r1","trigger":"prompt","prompt_hash":"abc"}}`)
	// Also send an unrelated notification to prove upstreamPump read past both held events.
	conn.send(t, `{"jsonrpc":"2.0","method":"event","params":{"type":"run.started","session_id":"other","seq":1,"run_id":"r0","trigger":"prompt","prompt_hash":"xyz"}}`)
	otherFrame := decodeTestFrame(t, readWSFrame(t, ws))
	if otherFrame.Method != "event" || !strings.Contains(string(otherFrame.Params), `"session_id":"other"`) {
		t.Fatalf("expected unrelated session event while s-order is held, got %+v", otherFrame)
	}
	close(releasePublish)

	first := decodeTestFrame(t, readWSFrame(t, ws))
	if string(first.ID) != `"c1"` || first.Error != nil {
		t.Fatalf("first frame = %+v, want session/create reply for c1", first)
	}
	second := decodeTestFrame(t, readWSFrame(t, ws))
	if second.Method != "event" || !strings.Contains(string(second.Params), `"seq":1`) {
		t.Fatalf("second frame = %+v, want seq 1 event", second)
	}
	third := decodeTestFrame(t, readWSFrame(t, ws))
	if third.Method != "event" || !strings.Contains(string(third.Params), `"seq":2`) {
		t.Fatalf("third frame = %+v, want seq 2 event", third)
	}
}

func TestDeliverInterceptCancelDoesNotOrphanHeldEvents(t *testing.T) {
	connCtx, stopConn := context.WithCancel(context.Background())
	defer stopConn()

	uconn := &fakeUpstreamConn{
		wrote:   make(chan []byte, 1),
		toProxy: make(chan []byte, 1),
		closed:  make(chan struct{}),
	}
	c := newProxyConn(&proxy{}, 1, connCtx, stopConn, nil, uconn, newByteQueue(proxyQueueMessages, proxyQueueBytes))

	for i := 0; i < 200; i++ {
		sessionID := fmt.Sprintf("s-race-%d", i)
		callCtx, cancelCall := context.WithCancel(connCtx)
		replyLine := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":"ignored","result":{"session_id":%q}}`, sessionID))
		var env rpcEnvelope
		if err := json.Unmarshal(replyLine, &env); err != nil {
			t.Fatal(err)
		}

		done := make(chan error, 1)
		go func() {
			_, err := c.clientCallWithOptions(callCtx, json.RawMessage(fmt.Sprintf(`"req-%d"`, i)), "session/create", json.RawMessage(`{}`), true)
			done <- err
		}()

		rawReq := <-uconn.wrote
		reqID, _, _ := decodeGateRequest(t, rawReq)
		var mintedKey string
		if err := json.Unmarshal(reqID, &mintedKey); err != nil {
			t.Fatal(err)
		}

		// Race caller cancellation against deliverIntercept.
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			cancelCall()
		}()
		go func() {
			defer wg.Done()
			<-start
			c.deliverIntercept(mintedKey, replyLine, env)
		}()
		close(start)
		wg.Wait()

		err := <-done
		if err == nil {
			// Caller received the reply and owns releasing the held queue.
			c.dropHeldSessionEvents(sessionID)
		}
		c.holdMu.Lock()
		_, orphaned := c.heldEvents[sessionID]
		c.holdMu.Unlock()
		if orphaned {
			t.Fatalf("iteration %d: heldEvents[%q] orphaned after err=%v", i, sessionID, err)
		}
	}
}
