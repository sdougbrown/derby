package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func webDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	hashes := map[string]string{}
	for _, name := range []string{"index.html", "loader.js", "app.js", "app_bg.wasm", "app-webgl.js", "app-webgl_bg.wasm", "snippets/lib/inline.js", "fonts/face.ttf", "fonts/LICENSE.txt"} {
		path := filepath.Join(dir, name)
		mustReadFixture(t, os.MkdirAll(filepath.Dir(path), 0700))
		mustReadFixture(t, os.WriteFile(path, []byte(name), 0600))
		hashes[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
	}
	data, err := json.Marshal(hashes)
	mustReadFixture(t, err)
	mustReadFixture(t, os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0600))
	return dir
}

func testWeb(t *testing.T) http.Handler { return webApp(os.DirFS(webDir(t))) }

func TestWebAssets(t *testing.T) {
	app := testWeb(t)
	for name, typ := range map[string]string{"index.html": "text/html", "app_bg.wasm": "application/wasm", "snippets/lib/inline.js": "text/javascript", "fonts/face.ttf": "font/ttf", "fonts/LICENSE.txt": "text/plain"} {
		url := "/" + name
		if name == "index.html" {
			url = "/"
		}
		r := httptest.NewRequest("GET", url, nil)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != 200 || w.Body.String() != name || !strings.HasPrefix(w.Header().Get("Content-Type"), typ) || !strings.Contains(w.Header().Get("Cache-Control"), "no-cache") {
			t.Errorf("%s: %d %v %s", name, w.Code, w.Header(), w.Body)
		}
		r.Header.Set("If-None-Match", w.Header().Get("ETag"))
		w = httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != 304 {
			t.Errorf("%s: revalidation got %d", name, w.Code)
		}
	}
	for _, url := range []string{"/missing", "/fonts/", "/manifest.json", "/../index.html", "/fonts/%2e%2e/app.js", "/fonts%5cface.ttf"} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != 404 {
			t.Errorf("%s: got %d", url, w.Code)
		}
	}
}

func TestIncompleteWebBundle(t *testing.T) {
	for _, kind := range []string{"missing", "partial", "symlink", "corrupt"} {
		dir := webDir(t)
		path := filepath.Join(dir, "snippets/lib/inline.js")
		switch kind {
		case "missing":
			dir = t.TempDir()
		case "partial":
			mustReadFixture(t, os.Remove(path))
		case "corrupt":
			mustReadFixture(t, os.WriteFile(path, []byte("corrupt"), 0600))
		case "symlink":
			outside := filepath.Join(t.TempDir(), "outside")
			mustReadFixture(t, os.Rename(filepath.Dir(path), outside))
			mustReadFixture(t, os.Symlink(outside, filepath.Dir(path)))
		}
		w := httptest.NewRecorder()
		webApp(os.DirFS(dir)).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != 503 || !strings.Contains(w.Body.String(), `"code":"web_not_packaged"`) {
			t.Errorf("%s: %d %s", kind, w.Code, w.Body)
		}
	}
}
