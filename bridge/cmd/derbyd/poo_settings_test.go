package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	derbyconfig "github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/poo/config"
	"github.com/sdougbrown/poo/config/profile"
	"github.com/sdougbrown/poo/core"
	"github.com/sdougbrown/poo/server"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/conformance"
	"github.com/sdougbrown/poo/wire/protocol"
)

func TestPooSettingsDiscoveryAndOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv(config.EnvSettings, "")
	t.Chdir(t.TempDir())
	dir, err := config.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte("version: 1\nprofile: owner\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	override := filepath.Join(home, "override.yaml")
	if err := os.WriteFile(override, []byte("version: 1\nprofile: override\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"": "owner", override: "override"} {
		settings, err := loadPooSettings(path)
		if err != nil {
			t.Fatal(err)
		}
		if settings.Profile != want {
			t.Fatalf("loadPooSettings(%q) chose %q, want %q", path, settings.Profile, want)
		}
	}
}

func TestInteractiveSessionProfileResolution(t *testing.T) {
	text := func(value string) *string { return &value }
	for _, tc := range []struct {
		name             string
		tui, interactive *string
		want             string
	}{
		{name: "tui_profile wins", tui: text("tui"), interactive: text("both"), want: "tui"},
		{name: "interactive_profile falls back", interactive: text("both"), want: "both"},
		{name: "empty keys count as unset", tui: text(""), interactive: text("both"), want: "both"},
		{name: "profile uses serve fallback", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := &config.Settings{
				Profile:            "code",
				TUIProfile:         tc.tui,
				InteractiveProfile: tc.interactive,
			}
			if got := interactiveSessionProfile(settings); got != tc.want {
				t.Errorf("interactiveSessionProfile = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPooSettingsAcceptsObserverVisibilityAndEmbeddingPrefixes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.yaml")
	body := `version: 1
observe:
  enabled: true
endpoints:
  local:
    endpoint: http://127.0.0.1:1/v1
    skip_probe: true
models:
  embed:
    endpoint: local
    model_id: embed
    ops: [embed]
    embedding_prefixes:
      query: "search_query: "
      document: "search_document: "
roles:
  embed: embed
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := loadPooSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Observe.Enabled == nil || !*settings.Observe.Enabled {
		t.Fatalf("observe.enabled = %#v", settings.Observe.Enabled)
	}
	prefixes := settings.Models["embed"].EmbeddingPrefixes
	if prefixes.Query != "search_query: " || prefixes.Document != "search_document: " {
		t.Fatalf("embedding_prefixes = %+v", prefixes)
	}
}

func TestServeRejectsUnknownSessionProfileBeforeOpeningStores(t *testing.T) {
	root := privateTestRoot(t)
	cfg := derbyConfigWithProfile(t, root, "unknown")
	err := serveV2(t.Context(), cfg, "test", serveOptions{
		settingsPath: sessionProfileSettings(t, ""),
		listen: func(context.Context) (ingress, error) {
			t.Fatal("serve began listening with an unknown session profile")
			return ingress{}, nil
		},
	}, io.Discard)
	var invalid domain.ValidationError
	if !errors.As(err, &invalid) || invalid.Field != "sessions.profile" {
		t.Fatalf("serve returned %v, want a typed sessions.profile error", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("startup touched the state root: %v, %v", entries, err)
	}
}

func derbyConfigWithProfile(t *testing.T, root, name string) derbyconfig.Config {
	t.Helper()
	defaults, err := derbyconfig.Default("")
	if err != nil {
		t.Fatal(err)
	}
	defaults.Roots.StateRoot = root
	body, err := json.Marshal(struct {
		derbyconfig.Config
		Sessions map[string]string `json:"sessions"`
	}{defaults, map[string]string{"profile": name}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "derby.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := derbyconfig.Load(path, t.TempDir(), func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestServeAcceptsDefinedSessionProfileWithoutBuildingIt(t *testing.T) {
	settings := sessionProfileSettings(t, "missing-prompt.md")
	for _, name := range []string{"interactive", "base"} {
		t.Run(name, func(t *testing.T) {
			cfg := derbyConfigWithProfile(t, privateTestRoot(t), name)
			ready := errors.New("reached listen")
			err := serveV2(t.Context(), cfg, "test", serveOptions{
				settingsPath: settings,
				listen:       func(context.Context) (ingress, error) { return ingress{}, ready },
			}, io.Discard)
			if !errors.Is(err, ready) {
				t.Fatalf("serve returned %v before listening with profile %q", err, name)
			}
		})
	}
}

func sessionProfileSettings(t *testing.T, promptFile string) string {
	t.Helper()
	model := conformance.NewFakeEndpoint(conformance.ScriptedAnswer{Text: "fixture answer"})
	t.Cleanup(model.Close)
	dir := t.TempDir()
	interactive := map[string]any{"base": "base", "tools": map[string]any{"disabled": []string{"read"}}}
	if promptFile != "" {
		interactive["prompt_file"] = promptFile
	}
	definitions, err := json.Marshal(map[string]any{"profiles": map[string]any{"interactive": interactive}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), definitions, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.json")
	if err := model.WriteSettings(path, "fixture", 32768, map[string]any{
		"profile": "owner", "repl_profile": "interactive", "tui_profile": "interactive",
		"profiles_files": []string{"profiles.json"},
		"profiles": map[string]any{
			"owner": map[string]string{"base": "search"},
		},
		"session": map[string]string{"dir": filepath.Join(dir, "poo")},
	}); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDerbySessionProfilePrecedence(t *testing.T) {
	settings, err := loadPooSettings(sessionProfileSettings(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, configured, requested, defaultProfile string
		wantRead                                    bool
	}{
		{name: "Derby follows tui_profile", defaultProfile: "interactive"},
		{name: "Derby profile override", configured: "interactive", defaultProfile: "interactive"},
		{name: "explicit choice", configured: "interactive", requested: "owner", defaultProfile: "interactive", wantRead: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := privateTestRoot(t)
			overrides := sessionOverrides(tc.configured, settings, config.Overrides{})
			srv, err := server.New(pooServerOptions(settings, overrides, root, "test"))
			if err != nil {
				t.Fatal(err)
			}
			f, err := newSessionFactory(srv, srv, nil, root, tc.configured)
			if err != nil {
				t.Fatal(err)
			}
			if got := f.DefaultProfile(); got != tc.defaultProfile {
				t.Errorf("advertised default: got %q, want %q", got, tc.defaultProfile)
			}
			check := func(action string, sess *core.Session, info *wire.Info, err error) string {
				t.Helper()
				if err != nil {
					t.Fatalf("%s: %v", action, err)
				}
				if err := errors.Join(sess.Close(), info.Release()); err != nil {
					t.Fatalf("close %s: %v", action, err)
				}
				if got := slices.ContainsFunc(info.Tools, func(tool protocol.ToolInfo) bool { return tool.Name == "read" }); got != tc.wantRead {
					t.Errorf("%s offered read: %t, want %t", action, got, tc.wantRead)
				}
				return sess.ID()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			env := wire.FactoryEnv{}
			sess, info, err := f.Create(ctx, protocol.CreateParams{WorkingDir: "-", Profile: tc.requested}, env)
			if err == nil && tc.requested != "" {
				run, err := sess.Prompt(ctx, "make a branch point")
				if err == nil {
					_, err = sess.WaitRun(ctx, run)
				}
				if err != nil {
					_ = errors.Join(sess.Close(), info.Release())
					t.Fatalf("settle source run: %v", err)
				}
			}
			id := check("create", sess, info, err)
			if tc.requested != "" {
				sess, info, err = f.Fork(ctx, protocol.ForkParams{SessionID: id}, env)
				check("fork", sess, info, err)
				sess, info, err = f.Load(ctx, protocol.LoadParams{SessionID: id}, env)
				check("load", sess, info, err)
			}
		})
	}
}

func TestPooCreateUsesConfiguredProfileUnlessExplicit(t *testing.T) {
	model := conformance.NewFakeEndpoint()
	defer model.Close()
	root := privateTestRoot(t)
	path := filepath.Join(root, "fixture.json")
	if err := model.WriteSettings(path, "fixture", 32768, map[string]any{"profile": "owner", "session": map[string]string{"dir": filepath.Join(root, "poo"), "mode": "ephemeral"}}); err != nil {
		t.Fatal(err)
	}
	settings, err := loadPooSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	opts := pooServerOptions(settings, config.Overrides{}, root, "test")
	opts.Profiles = append(opts.Profiles, profile.Profile{Name: "owner"})
	srv, err := server.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := srv.DefaultProfile(); got != "owner" {
		t.Fatalf("server chose default profile %q, want owner", got)
	}
	for requested, wantRead := range map[string]bool{"": false, "search": true} {
		sess, info, err := srv.Create(t.Context(), protocol.CreateParams{Profile: requested, Mode: "ephemeral"}, wire.FactoryEnv{})
		if err != nil {
			t.Fatal(err)
		}
		if err := sess.Close(); err != nil {
			t.Fatal(err)
		}
		if err := info.Release(); err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(info.Tools, func(tool protocol.ToolInfo) bool { return tool.Name == "read" }); got != wantRead {
			t.Fatalf("create with profile %q offered read: %t, want %t", requested, got, wantRead)
		}
	}
}
