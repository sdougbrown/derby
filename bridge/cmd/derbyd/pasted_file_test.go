package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestPastedFiles(t *testing.T) {
	project, err := ledger.CanonicalRoot(t.TempDir())
	mustReadFixture(t, err)
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	mustReadFixture(t, err)
	id := "session-1"
	mustReadFixture(t, bindings.Publish(id, "demo", project))
	cfg := readFixtureConfig(t, privateTestRoot(t))
	cfg.Limits.Uploads.MaxSingleUploadBytes = 1024
	catalog, err := api.NewCatalogService(api.CatalogOptions{Config: cfg})
	mustReadFixture(t, err)
	mux := http.NewServeMux()
	catalog.BindPastedFiles(mux, bindingSessionDirectory(bindings, nil))
	put := func(session, name, content string, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/pasted-files?session_id="+url.QueryEscape(session)+"&filename="+url.QueryEscape(name), bytes.NewBufferString(content))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.ContentLength = -1
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
		var result struct{ Data struct{ Path string } }
		mustReadFixture(t, json.Unmarshal(w.Body.Bytes(), &result))
		return result.Data.Path
	}
	put("unknown", "notes.txt", "hello", 404)
	for _, name := range []string{"../escape", "/absolute", `..\escape`, ".", "..", "bad\nname"} {
		put(id, name, "hello", 400)
	}
	dir := filepath.Join(project, "attachments")
	outside := t.TempDir()
	mustReadFixture(t, os.Symlink(outside, dir))
	put(id, "notes.txt", "hello", 503)
	if files, err := os.ReadDir(outside); err != nil || len(files) != 0 {
		t.Fatal("followed attachment symlink")
	}
	mustReadFixture(t, os.Remove(dir))
	mustReadFixture(t, os.Mkdir(dir, 0700))
	ignore := filepath.Join(dir, ".gitignore")
	mustReadFixture(t, os.Symlink(filepath.Join(outside, "ignore"), ignore))
	put(id, "notes.txt", "hello", 503)
	mustReadFixture(t, os.Remove(ignore))
	put(id, "notes.txt", string(make([]byte, 1025)), 413)
	first := put(id, "notes.txt", "one", 201)
	second := put(id, "notes.txt", "two", 201)
	if first != "attachments/notes.txt" || second != "attachments/notes-1.txt" {
		t.Fatalf("unexpected paths %q %q", first, second)
	}
	for path, want := range map[string]string{first: "one", second: "two", "attachments/.gitignore": "*\n"} {
		got, err := os.ReadFile(filepath.Join(project, path))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", path, got, err)
		}
	}
	_, err = bindings.Delete(id)
	mustReadFixture(t, err)
	put(id, "deleted.txt", "three", 404)
}

func startPastedPooServer(t *testing.T, rows []struct{ id, dir string }) (string, func()) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "poo.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				line, err := reader.ReadBytes('\n')
				if err != nil {
					return
				}
				var initReq struct {
					ID json.RawMessage `json:"id"`
				}
				if json.Unmarshal(line, &initReq) != nil {
					return
				}
				reply, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": initReq.ID, "result": map[string]any{"protocol_version": 1}})
				if _, err := conn.Write(append(reply, '\n')); err != nil {
					return
				}
				for {
					line, err := reader.ReadBytes('\n')
					if err != nil {
						return
					}
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
						Params struct {
							Before string `json:"before"`
						} `json:"params"`
					}
					if json.Unmarshal(line, &req) != nil || req.Method != "session/list" {
						return
					}
					start := 0
					if req.Params.Before != "" {
						for i, row := range rows {
							if row.id == req.Params.Before {
								start = i + 1
								break
							}
						}
					}
					var page string
					hasMore := start+1 < len(rows)
					if start < len(rows) {
						page = fmt.Sprintf(`{"session_id":%q,"working_dir":%q}`, rows[start].id, rows[start].dir)
					}
					body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"sessions":[%s],"has_more":%t}}`, req.ID, page, hasMore)
					if _, err := conn.Write(append([]byte(body), '\n')); err != nil {
						return
					}
				}
			}(conn)
		}
	}()
	var once bool
	stop := func() {
		if once {
			return
		}
		once = true
		_ = ln.Close()
		<-closed
	}
	t.Cleanup(stop)
	return socket, stop
}

func postPastedFile(t *testing.T, mux *http.ServeMux, session, content string) (int, string) {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/v1/pasted-files?session_id="+url.QueryEscape(session)+"&filename=notes.txt", bytes.NewBufferString(content))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.ContentLength = -1
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	var result struct {
		Data struct{ Path string }
	}
	if w.Code == http.StatusCreated {
		mustReadFixture(t, json.Unmarshal(w.Body.Bytes(), &result))
	}
	return w.Code, result.Data.Path
}

func TestPastedFileDirFallsBackToUpstream(t *testing.T) {
	project, err := ledger.CanonicalRoot(t.TempDir())
	mustReadFixture(t, err)
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	mustReadFixture(t, err)
	mustReadFixture(t, bindings.Publish("legacy", "demo", ""))
	socket, _ := startPastedPooServer(t, []struct{ id, dir string }{
		{"other", "/unused"},
		{"legacy", project},
	})
	cfg := readFixtureConfig(t, privateTestRoot(t))
	catalog, err := api.NewCatalogService(api.CatalogOptions{Config: cfg})
	mustReadFixture(t, err)
	mux := http.NewServeMux()
	catalog.BindPastedFiles(mux, bindingSessionDirectory(bindings, pooSessionDirectoryLookup(socket, "test")))
	code, path := postPastedFile(t, mux, "legacy", "one")
	if code != http.StatusCreated || path != "attachments/notes.txt" {
		t.Fatalf("pasted file = %d %q", code, path)
	}
	got, err := os.ReadFile(filepath.Join(project, path))
	if err != nil || string(got) != "one" {
		t.Fatalf("landed file = %q %v", got, err)
	}
	row, ok := bindings.Lookup("legacy")
	if !ok || row.Dir != project || row.ProjectID != "demo" || row.Deleted {
		t.Fatalf("backfilled binding = %+v, %v", row, ok)
	}
}

func TestPastedFileDirForUnboundSession(t *testing.T) {
	project, err := ledger.CanonicalRoot(t.TempDir())
	mustReadFixture(t, err)
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	mustReadFixture(t, err)
	socket, stop := startPastedPooServer(t, []struct{ id, dir string }{
		{"other", "/unused"},
		{"terminal-session", project},
	})
	cfg := readFixtureConfig(t, privateTestRoot(t))
	catalog, err := api.NewCatalogService(api.CatalogOptions{Config: cfg})
	mustReadFixture(t, err)
	mux := http.NewServeMux()
	catalog.BindPastedFiles(mux, bindingSessionDirectory(bindings, pooSessionDirectoryLookup(socket, "test")))
	code, path := postPastedFile(t, mux, "terminal-session", "one")
	if code != http.StatusCreated || path != "attachments/notes.txt" {
		t.Fatalf("pasted file = %d %q", code, path)
	}
	if _, ok := bindings.Lookup("terminal-session"); ok {
		t.Fatal("unbound session gained a binding")
	}
	stop()
	code, path = postPastedFile(t, mux, "terminal-session", "two")
	if code != http.StatusCreated || path != "attachments/notes-1.txt" {
		t.Fatalf("cached pasted file = %d %q", code, path)
	}
	got, err := os.ReadFile(filepath.Join(project, "attachments/notes-1.txt"))
	if err != nil || string(got) != "two" {
		t.Fatalf("cached landed file = %q %v", got, err)
	}
}
