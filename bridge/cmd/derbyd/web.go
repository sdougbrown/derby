package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
)

// Validate the entire immutable bundle once, including transitive imports.
// WalkDir never follows symlinks. Production serves only embed.FS files.
func webHashes(root fs.FS) map[string]string {
	if root == nil {
		return nil
	}
	hashes := make(map[string]string)
	var manifest map[string]string
	err := fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() && !d.IsDir() {
			return fs.ErrInvalid
		}
		if d.IsDir() {
			return nil
		}
		if name == "manifest.json" {
			data, err := fs.ReadFile(root, name)
			if err != nil {
				return err
			}
			return json.Unmarshal(data, &manifest)
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		digest := sha256.New()
		if n, err := io.Copy(digest, f); err != nil || n == 0 {
			return fs.ErrInvalid
		}
		hashes[name] = fmt.Sprintf("%x", digest.Sum(nil))
		return nil
	})
	if err != nil || !maps.Equal(hashes, manifest) {
		return nil
	}
	for _, name := range []string{"index.html", "app.js", "app_bg.wasm", "loader.js", "app-webgl.js", "app-webgl_bg.wasm"} {
		if hashes[name] == "" {
			return nil
		}
	}
	return hashes
}

func webApp(root fs.FS) http.Handler {
	hashes := webHashes(root)
	unavailable := api.WithRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.WriteError(w, r, &api.APIError{Status: http.StatusServiceUnavailable, Code: "web_not_packaged", Message: "Web app not packaged"})
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		if hashes == nil && name == "index.html" {
			unavailable.ServeHTTP(w, r)
			return
		}
		hash, ok := hashes[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		f, err := root.Open(name)
		if err != nil {
			unavailable.ServeHTTP(w, r)
			return
		}
		defer f.Close()
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("ETag", `"`+hash+`"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		// Font extensions are not in Go's built-in MIME table.
		switch ext := path.Ext(name); ext {
		case ".webmanifest":
			w.Header().Set("Content-Type", "application/manifest+json")
		case ".ttf", ".woff", ".woff2", ".otf":
			w.Header().Set("Content-Type", "font/"+ext[1:])
		}
		http.ServeContent(w, r, name, time.Time{}, f.(io.ReadSeeker))
	})
}
