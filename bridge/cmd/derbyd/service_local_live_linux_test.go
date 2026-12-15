package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/poo/wire/conformance"
)

func TestLiveLocalService(t *testing.T) {
	if _, ci := os.LookupEnv("CI"); ci || os.Getenv("DERBY_LIVE_LOCAL_SERVICE") != "1" {
		t.Skip("requires DERBY_LIVE_LOCAL_SERVICE=1 outside CI")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "release")
	build := exec.CommandContext(t.Context(), "go", "build", "-tags", "ts_omit_peerapiserver", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	cfg, err := config.Default(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "derby")
	socket := filepath.Join(dir, "derbyd.sock")
	discovery := filepath.Join(dir, "local.json")
	cfg.Roots.StateRoot = filepath.Join(root, "state-v2")
	cfg.Service = &config.ServiceConfig{LocalSocket: socket, PooSettings: filepath.Join(root, "poo.json")}
	model := conformance.NewFakeEndpoint(conformance.ScriptedAnswer{Text: "fixture"})
	defer model.Close()
	if err := model.WriteSettings(cfg.Service.PooSettings, "fixture", 32768, map[string]any{"profile": "base", "session": map[string]string{"dir": filepath.Join(root, "sessions")}}); err != nil {
		t.Fatal(err)
	}
	spec, err := resolveServiceBaseSpec(cfg, root)
	if err != nil {
		t.Fatal(err)
	}
	spec.Name = "derby-local-test-" + strings.ToLower(rand.Text()[:12]) + ".service"
	spec.DefinitionPath = filepath.Join(filepath.Dir(serviceDefinitionPath(home)), spec.Name)
	runner := execCommandRunner{}
	if _, err := os.Lstat(spec.DefinitionPath); !os.IsNotExist(err) {
		t.Fatal("test definition not vacant")
	}
	if installed, err := managedServiceInstalled(t.Context(), runner, spec); err != nil || installed {
		t.Fatalf("test unit not vacant: %v", err)
	}
	t.Logf("test unit %s", spec.Name)
	t.Cleanup(func() {
		if _, err := os.Lstat(spec.DefinitionPath); !os.IsNotExist(err) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if _, err := uninstallService(ctx, runner, spec); err != nil {
				t.Errorf("cleanup %s: %v", spec.Name, err)
			}
		}
	})
	call := func(args ...string) {
		t.Helper()
		var out, stderr bytes.Buffer
		code := runServiceCommand(t.Context(), spec, args, &out, &stderr, runner)
		if args[0] == "update" {
			if code != 1 || !strings.Contains(stderr.String(), "rollback completed") {
				t.Fatalf("update: code %d %s", code, &stderr)
			}
			t.Log(stderr.String())
			return
		}
		if code != 0 {
			t.Fatalf("%s: %s %s", args[0], &out, &stderr)
		}
		if args[0] == "uninstall" || args[0] == "logs" {
			return
		}
		var result serviceOperationResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		c := result.Checks
		if c == nil || !c.Healthy || !c.Manager.Healthy || !c.DefinitionMatches || c.HTTPStatus != 204 || c.Endpoint != "unix:"+socket {
			t.Fatal(out.String())
		}
		data, err := os.ReadFile(discovery)
		if err != nil {
			t.Fatal(err)
		}
		var d localDiscovery
		if err := json.Unmarshal(data, &d); err != nil || d.Version != 1 || d.Socket != socket || d.StateRoot != cfg.Roots.StateRoot || d.PID <= 0 {
			t.Fatalf("discovery: %s", data)
		}
		t.Logf("%s: %s HTTP %d, local.json pid %d", args[0], c.Endpoint, c.HTTPStatus, d.PID)
	}
	call("install", "--binary", binary)
	call("restart")
	call("logs", "--lines", "5")
	broken := filepath.Join(root, "broken")
	if err := os.WriteFile(broken, []byte(`#!/bin/sh
if [ "$1" = version ]; then echo '{"has_peer_api_server":false}'; exit 0; fi
exit 1
`), 0700); err != nil {
		t.Fatal(err)
	}
	call("update", "--binary", broken)
	call("check")
	call("uninstall")
	for _, p := range []string{spec.DefinitionPath, spec.InstallRoot, socket, discovery, dir} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("left behind %s: %v", p, err)
		}
	}
}
