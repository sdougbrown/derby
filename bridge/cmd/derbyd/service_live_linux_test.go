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
	"tailscale.com/client/local"
)

func TestLiveService(t *testing.T) {
	if _, ci := os.LookupEnv("CI"); ci || os.Getenv("DERBY_LIVE_SERVICE") != "1" {
		t.Skip("requires DERBY_LIVE_SERVICE=1 outside CI")
	}
	owner := os.Getenv("DERBY_LIVE_TAILNET_OWNER")
	authKeyFile := os.Getenv("DERBY_LIVE_AUTHKEY_FILE")
	if owner == "" || authKeyFile == "" {
		t.Skip("requires DERBY_LIVE_TAILNET_OWNER and DERBY_LIVE_AUTHKEY_FILE")
	}
	client := new(local.Client)
	status, err := client.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if status.Self.HostName != "grace" || status.User[status.Self.UserID].LoginName != owner {
		t.Fatal("requires owner on grace")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	binary := filepath.Join(root, "derbyd")
	build := exec.CommandContext(t.Context(), "go", "build", "-tags", "ts_omit_peerapiserver,derby_live_service", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, output)
	}
	name := "derby-test-" + strings.ToLower(rand.Text()[:10])
	cfg, err := config.Default(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = filepath.Join(root, "state-v2")
	cfg.Service = &config.ServiceConfig{TailnetHostname: name, OwnerLogin: owner, AuthKeyFile: authKeyFile, TSNetStateDir: filepath.Join(root, "node"), PooSettings: filepath.Join(root, "poo.json")}
	model := conformance.NewFakeEndpoint(conformance.ScriptedAnswer{Text: "fixture"})
	defer model.Close()
	if err := model.WriteSettings(cfg.Service.PooSettings, "fixture", 32768, map[string]any{"profile": "base", "session": map[string]string{"dir": filepath.Join(root, "sessions")}}); err != nil {
		t.Fatal(err)
	}
	spec, err := resolveServiceBaseSpec(cfg, root)
	if err != nil {
		t.Fatal(err)
	}
	spec.Name = name + ".service"
	spec.DefinitionPath = filepath.Join(filepath.Dir(serviceDefinitionPath(home)), spec.Name)
	if _, err := os.Lstat(spec.DefinitionPath); !os.IsNotExist(err) {
		t.Fatal("test definition not vacant")
	}
	runner := execCommandRunner{}
	if installed, err := managedServiceInstalled(t.Context(), runner, spec); err != nil || installed {
		t.Fatalf("test unit not vacant: %v", err)
	}
	t.Logf("test unit %s", spec.Name)
	call := func(args ...string) serviceOperationResult {
		t.Helper()
		var out, stderr bytes.Buffer
		code := runServiceCommand(t.Context(), spec, args, &out, &stderr, runner)
		if args[0] == "update" {
			if code != 1 || !strings.Contains(stderr.String(), "rollback completed") {
				t.Fatalf("update: code %d %s", code, &stderr)
			}
			t.Log(stderr.String())
			return serviceOperationResult{}
		}
		if code != 0 {
			t.Fatalf("%s: %s %s", args[0], &stderr, &out)
		}
		var result serviceOperationResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	t.Cleanup(func() {
		if _, err := os.Lstat(spec.DefinitionPath); !os.IsNotExist(err) {
			if _, err := uninstallService(context.Background(), runner, spec); err != nil {
				t.Errorf("cleanup %s: %v", spec.Name, err)
			}
		}
	})
	call("install", "--binary", binary)
	endpoint := call("check").Checks.Endpoint
	t.Logf("healthy: %s", endpoint)
	if err := os.WriteFile(filepath.Join(cfg.Service.TSNetStateDir, "logout-on-close"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(root, "broken")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\nif [ \"$1\" = version ]; then exec \"$HOME/derbyd\" version; fi\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	call("update", "--binary", broken)
	if got := call("check").Checks.Endpoint; got != endpoint {
		t.Fatalf("rollback changed endpoint: %s", got)
	}
	t.Log("healthy after rollback")
	call("uninstall")
	for _, path := range []string{spec.DefinitionPath, spec.InstallRoot} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("left behind %s", path)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for {
		status, err := client.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		listed := false
		for _, peer := range status.Peer {
			if peer.HostName == name || "https://"+strings.TrimSuffix(peer.DNSName, ".") == endpoint {
				listed = true
			}
		}
		if !listed {
			t.Log("ephemeral node gone")
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("ephemeral node still listed")
		case <-time.After(200 * time.Millisecond):
		}
	}
}
