package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/node"
)

func TestNodeInfoMethodAndCapability(t *testing.T) {
	fixture := startPooServerFixture(t)
	options := node.Options{
		PooHandshake: pooHandshake(fixture.socket, nil, "test-version"),
		LookPath: func(bin string) (string, error) {
			switch bin {
			case "avenor", "agy", "claude", "codex":
				return "/usr/bin/" + bin, nil
			default:
				return "", errors.New("not found")
			}
		},
		RunVersion: func(_ context.Context, bin string, _ ...string) (string, error) {
			switch bin {
			case "avenor":
				return "v0.59.0", nil
			case "agy":
				return "1.6.1", nil
			case "claude":
				return "2.1.0", nil
			case "codex":
				return "0.101.0", nil
			default:
				return "", errors.New("no version")
			}
		},
		PolicyPath:     filepath.Join(t.TempDir(), "missing-policy.json"),
		PolicyExplicit: false,
		Hostname:       "rocky",
		OS:             "linux",
		Arch:           "amd64",
		Version:        "test-version",
		Refresh:        true,
	}
	roomErr := errors.New("room manager: missing meta.json")
	ext := derbyExtension{node: newNodeSurface(options, roomErr)}
	p := newProxy(unixUpstream{path: fixture.socket}, ext, "test-version")
	ws, _ := startTestProxy(t, p)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"derby-proxy-test","version":"1"},"protocol_versions":[1]}}`)
	initReply := decodeTestFrame(t, readWSFrame(t, ws))
	if initReply.Error != nil || string(initReply.ID) != `"init"` {
		t.Fatalf("initialize reply = %+v", initReply)
	}
	var initialized struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if err := json.Unmarshal(initReply.Result, &initialized); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	if got, want := string(initialized.Capabilities["derby.node"]), `{"version":1}`; got != want {
		t.Fatalf("capabilities.derby.node = %s, want %s", got, want)
	}
	if _, ok := initialized.Capabilities["derby.room"]; ok {
		t.Fatal("advertised derby.room without a room engine")
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"info","method":"derby/node.info","params":{}}`)
	infoReply := decodeTestFrame(t, readWSFrame(t, ws))
	if infoReply.Error != nil || string(infoReply.ID) != `"info"` {
		t.Fatalf("node info reply = %+v", infoReply)
	}
	var info node.Info
	if err := json.Unmarshal(infoReply.Result, &info); err != nil {
		t.Fatalf("decode node info result %s: %v", infoReply.Result, err)
	}
	if info.Node.Hostname != "rocky" || info.Node.OS != "linux" || info.Node.Arch != "amd64" || info.Node.DerbydVersion != "test-version" {
		t.Fatalf("node = %+v", info.Node)
	}
	if info.RoomError != roomErr.Error() {
		t.Fatalf("room_error = %q, want %q", info.RoomError, roomErr)
	}
	byID := map[string]node.HarnessInfo{}
	for _, harness := range info.Harnesses {
		byID[harness.ID] = harness
	}
	if poo := byID["poo"]; !poo.Detected || !poo.Supported || poo.Version != pooFixtureVersion || poo.Via != "poo-server" {
		t.Fatalf("poo harness = %+v (harnesses %+v)", poo, info.Harnesses)
	}
	if agy := byID["agy"]; !agy.Detected || !agy.Supported || agy.Version != "1.6.1" || agy.Via != "avenor" {
		t.Fatalf("agy harness = %+v", agy)
	}
	if claude := byID["claude"]; !claude.Detected || !claude.Supported || claude.Via != "avenor" || claude.Reason != "" {
		t.Fatalf("claude harness = %+v", claude)
	}
	if codex := byID["codex"]; !codex.Detected || !codex.Supported || codex.Via != "avenor" || codex.Version != "0.101.0" {
		t.Fatalf("codex harness = %+v", codex)
	}
	if !info.Avenor.Detected || info.Avenor.Version != "v0.59.0" {
		t.Fatalf("avenor = %+v", info.Avenor)
	}
	if info.Paddock.Detected || info.PlacementsError != "" || len(info.Placements) != 0 {
		t.Fatalf("paddock/placements = %+v error=%q", info.Paddock, info.PlacementsError)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"bad","method":"derby/node.info","params":{"refresh":"yes"}}`)
	badReply := decodeTestFrame(t, readWSFrame(t, ws))
	if badReply.Error == nil || rpcDataCode(badReply.Error.Data) != "invalid_params" {
		t.Fatalf("invalid refresh refusal = %+v", badReply.Error)
	}
}

func writePolicyFile(t *testing.T, path, id string) {
	t.Helper()
	content := fmt.Sprintf(`{"launch_wrappers":[{"id":%q,"description":"Test wrapper","argv":["/usr/bin/bwrap"]}]}`, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func probePolicy(t *testing.T, opts node.Options) node.Info {
	t.Helper()
	opts.LookPath = func(string) (string, error) { return "", errors.New("not found") }
	opts.RunVersion = func(context.Context, string, ...string) (string, error) {
		return "", errors.New("no version")
	}
	opts.PooHandshake = func(context.Context) (string, error) { return "", errors.New("unreachable") }
	opts.Hostname = "rocky"
	opts.OS = "linux"
	opts.Arch = "amd64"
	opts.Version = "test-version"
	opts.Refresh = true
	return node.Probe(context.Background(), opts)
}

func TestPolicyEnvOverride(t *testing.T) {
	t.Run("env beats implicit config home", func(t *testing.T) {
		xdg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", xdg)
		implicit := filepath.Join(xdg, "avenor", launchWrapperPolicyFileName)
		writePolicyFile(t, implicit, "implicit")
		envPath := filepath.Join(t.TempDir(), "env-policy.json")
		writePolicyFile(t, envPath, "env")
		t.Setenv(envMCPLaunchWrapperPolicy, "  "+envPath+"  ")

		opts := nodeOptions(config.Config{}, "test-version")
		if opts.PolicyPath != envPath || !opts.PolicyExplicit {
			t.Fatalf("policy = (%q, explicit=%t), want (%q, true)", opts.PolicyPath, opts.PolicyExplicit, envPath)
		}
		info := probePolicy(t, opts)
		if info.PlacementsError != "" {
			t.Fatalf("placements_error = %q", info.PlacementsError)
		}
		if len(info.Placements) != 1 || info.Placements[0].ID != "env" {
			t.Fatalf("placements = %+v, want env wrapper", info.Placements)
		}
	})

	t.Run("explicit config beats env", func(t *testing.T) {
		envPath := filepath.Join(t.TempDir(), "env-policy.json")
		writePolicyFile(t, envPath, "env")
		t.Setenv(envMCPLaunchWrapperPolicy, envPath)
		explicitPath := filepath.Join(t.TempDir(), "config-policy.json")
		writePolicyFile(t, explicitPath, "config")
		cfg := config.Config{Avenor: config.AvenorConfig{LaunchWrapperPolicy: explicitPath}}

		opts := nodeOptions(cfg, "test-version")
		if opts.PolicyPath != explicitPath || !opts.PolicyExplicit {
			t.Fatalf("policy = (%q, explicit=%t), want (%q, true)", opts.PolicyPath, opts.PolicyExplicit, explicitPath)
		}
		info := probePolicy(t, opts)
		if len(info.Placements) != 1 || info.Placements[0].ID != "config" {
			t.Fatalf("placements = %+v, want config wrapper", info.Placements)
		}
	})

	t.Run("missing env path is explicit error", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.json")
		t.Setenv(envMCPLaunchWrapperPolicy, missing)
		opts := nodeOptions(config.Config{}, "test-version")
		if opts.PolicyPath != missing || !opts.PolicyExplicit {
			t.Fatalf("policy = (%q, explicit=%t), want (%q, true)", opts.PolicyPath, opts.PolicyExplicit, missing)
		}
		info := probePolicy(t, opts)
		if !strings.Contains(info.PlacementsError, "not found") {
			t.Fatalf("placements_error = %q, want missing policy refusal", info.PlacementsError)
		}
	})

	t.Run("invalid env path is explicit error", func(t *testing.T) {
		invalid := filepath.Join(t.TempDir(), "invalid.json")
		if err := os.WriteFile(invalid, []byte(`{"launch_wrappers": [`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(envMCPLaunchWrapperPolicy, invalid)
		info := probePolicy(t, nodeOptions(config.Config{}, "test-version"))
		if info.PlacementsError == "" {
			t.Fatal("invalid env policy must report placements_error")
		}
	})
}

func TestNodeOptionsHonoursPooServerEnv(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("POO_SERVER", socket)

	serverErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err != nil {
			serverErr <- err
			return
		}
		var request struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			serverErr <- err
			return
		}
		reply := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"build":{"poo_version":"v9.9.9"}}}`, request.ID)
		_, err = conn.Write([]byte(reply + "\n"))
		serverErr <- err
	}()

	opts := nodeOptions(config.Config{}, "test-version")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	version, err := opts.PooHandshake(ctx)
	if err != nil {
		t.Fatalf("PooHandshake through POO_SERVER: %v", err)
	}
	if version != "v9.9.9" {
		t.Fatalf("poo version = %q, want v9.9.9", version)
	}
	if err := <-serverErr; err != nil {
		t.Fatalf("poo server: %v", err)
	}
}
