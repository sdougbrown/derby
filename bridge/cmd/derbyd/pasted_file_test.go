package main

import (
	"bytes"
	"encoding/json"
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
	catalog.BindPastedFiles(mux, bindingSessionDirectory(bindings))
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
