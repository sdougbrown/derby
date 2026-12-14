package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sdougbrown/poo/config"
	"github.com/sdougbrown/poo/config/profile"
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
	opts := baseServerOptions(settings, root, "test")
	opts.Profiles = append(opts.Profiles, profile.Profile{Name: "owner"})
	srv, err := server.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := srv.DefaultProfile(); got != "owner" {
		t.Fatalf("server chose default profile %q, want owner", got)
	}
	for requested, wantRead := range map[string]bool{"": false, "base": true} {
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
