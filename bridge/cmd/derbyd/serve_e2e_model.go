//go:build derby_e2e

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"

	"github.com/sdougbrown/poo/wire/conformance"
)

func liveFixtureModel(dir string) (string, func(), error) {
	path := filepath.Join(dir, "live-poo.json")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return "", nil, os.ErrExist
	}
	model := conformance.NewFakeEndpoint(conformance.ScriptedAnswer{Text: "tailnet turn complete"})
	if err := model.WriteSettings(path, "fixture", 32768, map[string]any{"profile": "base", "session": map[string]string{"dir": filepath.Join(dir, "poo")}}); err != nil {
		model.Close()
		return "", nil, err
	}
	return path, model.Close, nil
}

func fixtureModel(ctx context.Context, dir string, c *control) (string, func(), error) {
	model := conformance.NewFakeEndpoint(
		conformance.ScriptedAnswer{ToolCalls: []conformance.ToolCall{{Name: "write", Arguments: map[string]any{"path": "mark.txt", "content": "marked"}}}},
		conformance.ScriptedAnswer{Text: "permission turn complete"},
		conformance.ScriptedAnswer{Text: "held turn complete"},
	)
	target, err := url.Parse(model.URL())
	if err != nil {
		model.Close()
		return "", nil, err
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		var release chan struct{}
		if c.armed {
			c.Held, c.armed = true, false
			release = c.release
			close(c.heldSignal)
		}
		c.mu.Unlock()
		if release != nil {
			select {
			case <-release:
			case <-ctx.Done():
				return
			case <-r.Context().Done():
				return
			}
		}
		// The proxy can flush SSE while its transport is still reading the POST
		// body. Keep the HTTP/1 server from draining and closing it on that flush.
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	close := func() { gate.Close(); model.Close() }
	path := filepath.Join(dir, "e2e-poo.json")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		close()
		return "", nil, os.ErrExist
	}
	settings := map[string]any{
		"profile": "fixture",
		"profiles": map[string]any{"fixture": map[string]any{
			"base": "code", "permission": map[string]string{"unmatched": "ask"},
		}},
		"session":   map[string]string{"dir": filepath.Join(dir, "poo")},
		"endpoints": map[string]any{"fake": map[string]string{"endpoint": gate.URL + "/v1"}},
	}
	if os.Getenv("DERBY_E2E_IMAGE_INPUT") == "1" {
		settings["models"] = map[string]any{"fixture": map[string]any{
			"endpoint": "fake", "model_id": "fixture", "api": "chat_completions", "tools_mode": "native",
			"ops": []string{"chat"}, "context_limit": 32768, "inputs": []string{"text", "image"},
		}}
	}
	if err := model.WriteSettings(path, "fixture", 32768, settings); err != nil {
		close()
		return "", nil, err
	}
	return path, close, nil
}
