package main

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestDeleteHidesBeforeListLimitsAndAcrossRestart(t *testing.T) {
	root := t.TempDir()
	bindingsPath := filepath.Join(t.TempDir(), "bindings.json")
	bindings, err := store.OpenBindings(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{"s1", "s2", "s3", "s4"}
	for _, id := range ids {
		if err := bindings.Publish(id, "demo", ""); err != nil {
			t.Fatal(err)
		}
	}
	ext := derbyExtension{bindings: bindings}
	deleted := ids[3]
	deleteSession := func(ext derbyExtension, id string) {
		t.Helper()
		params, _ := json.Marshal(map[string]string{"session_id": id})
		result, err := ext.Dispatch("derby/conversations.delete", params, nil)
		if err != nil || result != (struct{}{}) {
			t.Fatalf("delete %s: %+v, %v", id, result, err)
		}
	}
	deleteSession(ext, deleted)
	if _, err := ext.Dispatch("derby/conversations.delete", json.RawMessage(`{"session_id":"never-known"}`), nil); err == nil || err.Code != codeServerError || rpcDataCode(err.Data) != "not_found" {
		t.Fatalf("delete unknown: %+v", err)
	}
	rows := make([]fakeListRow, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		rows = append(rows, fakeListRow{
			id:  ids[i],
			raw: `{"session_id":"` + ids[i] + `","working_dir":"/w/` + ids[i] + `","mode":"logged","created_at":"t","open":false}`,
		})
	}
	assertPage := func(gate *sessionGate, before, want string, more bool) {
		t.Helper()
		conn, ws := startGateProxy(t, gate)
		serveFakeListPages(t, conn, rows, 2)
		params := map[string]any{"limit": 1}
		if before != "" {
			params["before"] = before
		}
		request, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "l1", "method": "session/list", "params": params})
		if err != nil {
			t.Fatal(err)
		}
		writeWSFrame(t, ws, string(request))
		reply := decodeTestFrame(t, readWSFrame(t, ws))
		if reply.Error != nil {
			t.Fatalf("list before %q: %+v", before, reply.Error)
		}
		var listed struct {
			Sessions []struct {
				SessionID string `json:"session_id"`
			} `json:"sessions"`
			HasMore bool `json:"has_more"`
		}
		if err := json.Unmarshal(reply.Result, &listed); err != nil {
			t.Fatal(err)
		}
		if len(listed.Sessions) != 1 || listed.Sessions[0].SessionID != want || listed.HasMore != more {
			t.Fatalf("page before %q = %+v, want %s more=%t", before, listed, want, more)
		}
	}
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	assertPage(gate, "", ids[2], true)

	reopened, err := store.OpenBindings(bindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	ext = derbyExtension{bindings: reopened}
	deleteSession(ext, deleted)
	gate = testGate(t, reopened, func() ([]projects.ProjectRecord, error) { return nil, nil }, root, "")
	assertPage(gate, "", ids[2], true)
	assertPage(gate, ids[2], ids[1], true)
	assertPage(gate, ids[1], ids[0], false)
	raw, _ := json.Marshal(map[string][]string{"session_ids": {deleted, ids[1]}})
	assertBindings(t, ext, raw, `{"bindings":[{"session_id":"`+ids[1]+`","project_id":"demo"}]}`)
}

func TestBindingsReturnsOnlyVisibleRowsAndValidatesBatch(t *testing.T) {
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("project-session", "demo", ""); err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("isolated-session", "", ""); err != nil {
		t.Fatal(err)
	}
	ext := derbyExtension{bindings: bindings}
	raw, _ := json.Marshal(map[string][]string{"session_ids": {"project-session", "never-known", "isolated-session"}})
	assertBindings(t, ext, raw, `{"bindings":[{"session_id":"project-session","project_id":"demo"},{"session_id":"isolated-session"}]}`)
	assertBindings(t, ext, json.RawMessage(`{"session_ids":[]}`), `{"bindings":[]}`)
	oversize, _ := json.Marshal(map[string][]string{"session_ids": make([]string, 501)})
	for _, tc := range []struct {
		params json.RawMessage
		rpc    int
		code   string
	}{
		{json.RawMessage(`{}`), -32602, "invalid_params"},
		{json.RawMessage(`{"session_ids":null}`), -32602, "invalid_params"},
		{json.RawMessage(`{"session_ids":[null]}`), -32602, "invalid_params"},
		{json.RawMessage(`{"session_ids":[],"extra":true}`), -32602, "unknown_field"},
		{oversize, -32602, "invalid_params"},
		{json.RawMessage(`{"session_ids":[""]}`), -32000, "invalid_request"},
	} {
		if _, e := ext.Dispatch("derby/conversations.bindings", tc.params, nil); e == nil || e.Code != tc.rpc || rpcDataCode(e.Data) != tc.code {
			t.Errorf("bindings(%s): %+v, want %d/%s", tc.params, e, tc.rpc, tc.code)
		}
	}
}

func assertBindings(t *testing.T, ext derbyExtension, params json.RawMessage, want string) {
	t.Helper()
	result, e := ext.Dispatch("derby/conversations.bindings", params, nil)
	if e != nil {
		t.Fatal(e)
	}
	encoded, err := json.Marshal(result)
	if err != nil || string(encoded) != want {
		t.Fatalf("bindings: %s, %v; want %s", encoded, err, want)
	}
}
