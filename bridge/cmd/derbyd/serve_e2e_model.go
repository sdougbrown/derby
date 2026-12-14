//go:build derby_e2e

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"

	"github.com/sdougbrown/poo/config"
	"github.com/sdougbrown/poo/config/profile"
	"github.com/sdougbrown/poo/core"
	"github.com/sdougbrown/poo/server"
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
		conformance.ScriptedAnswer{ToolCalls: []conformance.ToolCall{{Name: "mark", Arguments: map[string]any{}}}},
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
	if err := model.WriteSettings(path, "fixture", 32768, map[string]any{
		"session":   map[string]string{"dir": filepath.Join(dir, "poo")},
		"endpoints": map[string]any{"fake": map[string]string{"endpoint": gate.URL + "/v1"}},
	}); err != nil {
		close()
		return "", nil, err
	}
	return path, close, nil
}

func fixtureProfile(opts *server.Options) {
	opts.Profiles = []profile.Profile{{Name: "fixture", Tools: []string{"mark"}, Unmatched: "ask"}}
	opts.DefaultProfile = "fixture"
	opts.Tools = map[string]config.ToolFactory{"mark": func(config.ToolOptions) core.Tool { return mark{} }}
}

type mark struct{}
type markArgs struct{}

func (markArgs) Summary() string { return "mark a fixture response" }
func (mark) Spec() core.ToolSpec {
	return core.ToolSpec{Name: "mark", Description: "Mark a fixture response", Class: core.ClassSideEffecting,
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false}`)}
}
func (mark) Prepare(json.RawMessage, core.PrepareEnv) (core.Prepared, error) { return markArgs{}, nil }
func (mark) Call(context.Context, core.Prepared, core.ToolEnv) (core.ToolResult, error) {
	return core.ToolResult{Text: "marked"}, nil
}
