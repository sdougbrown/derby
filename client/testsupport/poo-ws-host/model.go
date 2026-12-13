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
	"github.com/sdougbrown/poo/session"
	"github.com/sdougbrown/poo/session/sqlite"
	"github.com/sdougbrown/poo/wire/conformance"
)

func fixture(ctx context.Context, root string, c *control) (*server.Server, func(), error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, nil, err
	}
	if err := config.RegisterStoreBackend("sqlite", func(dir string, settings config.DurableSettings, build core.BuildInfo) (session.Store, error) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		return sqlite.New(filepath.Join(dir, "sessions.db"), sqlite.WithBuild(build),
			sqlite.WithLeaseOptions(sqlite.LeaseOptions{TTL: settings.LeaseTTL}),
			sqlite.WithDurableOptions(session.DurableOptions{MaxResumptions: settings.MaxResumptions}))
	}); err != nil {
		return nil, nil, err
	}
	model := conformance.NewFakeEndpoint(
		conformance.ScriptedAnswer{ToolCalls: []conformance.ToolCall{{Name: "mark", Arguments: map[string]any{}}}},
		conformance.ScriptedAnswer{Text: "permission turn complete"},
		conformance.ScriptedAnswer{Text: "held turn complete"},
	)
	target, err := url.Parse(model.URL())
	if err != nil {
		model.Close()
		return nil, nil, err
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
		proxy.ServeHTTP(w, r)
	}))
	close := func() { gate.Close(); model.Close() }
	path := filepath.Join(root, "settings.json")
	if err := model.WriteSettings(path, "fixture", 32768, map[string]any{
		"endpoints": map[string]any{"fake": map[string]string{"endpoint": gate.URL + "/v1"}},
		"session": map[string]any{"dir": root, "mode": "durable", "user_prompt": false,
			"durable": map[string]any{"store": "sqlite"}},
	}); err != nil {
		close()
		return nil, nil, err
	}
	settings, err := config.Load(path)
	if err != nil {
		close()
		return nil, nil, err
	}
	srv, err := server.New(server.Options{
		Settings: settings, WorkingDir: root, DefaultProfile: "fixture",
		Build:    core.BuildInfo{Name: "poo-ws-host", Version: "0.0.1"},
		Profiles: []profile.Profile{{Name: "fixture", Tools: []string{"mark"}, Unmatched: "ask"}},
		Tools:    map[string]config.ToolFactory{"mark": func(config.ToolOptions) core.Tool { return mark{} }},
	})
	if err != nil {
		close()
		return nil, nil, err
	}
	return srv, close, nil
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
