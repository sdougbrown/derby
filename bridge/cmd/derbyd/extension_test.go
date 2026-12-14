package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/protocol"
)

func TestDeleteHidesBeforeListLimitsAndAcrossRestart(t *testing.T) {
	f, srv, root, _ := testFactory(t)
	ids := []string{createSession(t, f, "demo"), createSession(t, f, "demo"), createSession(t, f, "demo"), createSession(t, f, "demo")}
	sort.Strings(ids)
	ext := derbyExtension{bindings: f.bindings}
	deleted := ids[3]
	params, _ := json.Marshal(map[string]string{"session_id": deleted})
	for i := range 2 {
		result, err := ext.Dispatch("derby/conversations.delete", params, nil)
		if err != nil || result != (struct{}{}) {
			t.Fatalf("delete %d: %+v, %v", i, result, err)
		}
	}
	bindingFile := filepath.Join(root, "sessions", "bindings.json")
	before, err := os.Stat(bindingFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ext.Dispatch("derby/conversations.delete", params, nil); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(bindingFile)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("repeat delete rewrote the bindings: %v", err)
	}
	if _, err := ext.Dispatch("derby/conversations.delete", json.RawMessage(`{"session_id":"never-known"}`), nil); err == nil || err.Code != protocol.CodeServerError || err.Data.Code != "not_found" {
		t.Fatalf("delete unknown: %+v", err)
	}

	assertPage := func(f *sessionFactory, before, want string, more bool) {
		t.Helper()
		page, err := f.ListSessions(t.Context(), protocol.ListParams{Before: before, Limit: 1})
		if err != nil || len(page.Sessions) != 1 || page.Sessions[0].SessionID != want || page.HasMore != more {
			t.Fatalf("page before %s: %+v, %v", before, page, err)
		}
	}
	assertPage(f, "", ids[2], true)
	f, err = newSessionFactory(srv, srv, f.projects, root, filepath.Join(root, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	assertPage(f, "", ids[2], true)
	assertPage(f, ids[2], ids[1], true)
	assertPage(f, ids[1], ids[0], false)
	ext = derbyExtension{bindings: f.bindings}
	raw, _ := json.Marshal(map[string][]string{"session_ids": {deleted, ids[1]}})
	assertBindings(t, ext, raw, `{"bindings":[{"session_id":"`+ids[1]+`","project_id":"demo"}]}`)

	sess, info, err := f.Load(t.Context(), protocol.LoadParams{SessionID: deleted}, wire.FactoryEnv{})
	if err != nil || sess.ID() != deleted {
		t.Fatalf("native load by deleted ID: %v", err)
	}
	defer info.Release()
	defer sess.Close()
}

func TestBindingsReturnsOnlyVisibleRowsAndValidatesBatch(t *testing.T) {
	f, _, _, _ := testFactory(t)
	ext := derbyExtension{bindings: f.bindings}
	project := createSession(t, f, "demo")
	isolated := createSession(t, f, "-")
	raw, _ := json.Marshal(map[string][]string{"session_ids": {project, "never-known", isolated}})
	assertBindings(t, ext, raw, `{"bindings":[{"session_id":"`+project+`","project_id":"demo"},{"session_id":"`+isolated+`"}]}`)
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
		if _, e := ext.Dispatch("derby/conversations.bindings", tc.params, nil); e == nil || e.Code != tc.rpc || e.Data.Code != tc.code {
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
