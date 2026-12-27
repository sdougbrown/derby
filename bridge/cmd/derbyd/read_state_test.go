package main

import (
	"context"
	"encoding/json"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"path/filepath"
	"testing"
	"time"
)

func TestReadStateSurvivesRestartAndRejectsStaleReads(t *testing.T) {
	dir := t.TempDir()
	bindings, err := store.OpenBindings(filepath.Join(dir, "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := bindings.Publish("s", "", ""); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "read-state.json")
	open := func() derbyExtension {
		r, err := openReadState(path)
		if err != nil {
			t.Fatal(err)
		}
		return derbyExtension{reads: r, bindings: bindings}
	}
	d := open()
	old := json.RawMessage(`{"session_id":"s","last_run_id":"a","last_settled_at":"2026-01-01T12:00:00Z"}`)
	newer := json.RawMessage(`{"session_id":"s","last_run_id":"b","last_settled_at":"2026-01-02T12:00:00Z"}`)
	c := &proxyConn{ctx: t.Context(), outbound: newByteQueue(10, 10000)}
	call := func(m, p string) string {
		v, e := d.Dispatch(m, json.RawMessage(p), c)
		if e != nil {
			t.Fatal(e)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	d.reads.observe([]json.RawMessage{old})
	if got := call(bindingsMethod, `{"session_ids":["s"]}`); got != `{"bindings":[{"session_id":"s"}]}` {
		t.Fatal(got)
	}
	check := func(id string, unread bool) {
		var result struct {
			Bindings []bindingView `json:"bindings"`
		}
		raw := call(bindingsMethod, `{"session_ids":["s"],"include_read_state":true}`)
		if json.Unmarshal([]byte(raw), &result) != nil || len(result.Bindings) != 1 {
			t.Fatal(raw)
		}
		v := result.Bindings[0]
		if v.CompletionID != id || v.Unread == nil || *v.Unread != unread {
			t.Fatal(raw)
		}
	}
	check("a", true)
	const mark = `{"session_id":"s","completion_id":"a"}`
	call(markReadMethod, mark)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	line, ok := c.outbound.pop(ctx)
	var msg struct {
		Method string
		Params struct{ Unread *bool }
	}
	if !ok || json.Unmarshal(line, &msg) != nil || msg.Method != "derby/session.readStateChanged" || msg.Params.Unread == nil || *msg.Params.Unread {
		t.Fatalf("notification: %s", line)
	}
	d.closeConn(c)
	d = open()
	d.reads.observe([]json.RawMessage{old})
	check("a", false)
	d.reads.observe([]json.RawMessage{newer, old})
	call(markReadMethod, mark)
	check("b", true)
}
