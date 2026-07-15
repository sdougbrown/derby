//go:build darwin

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
)

type terminalBuffer struct {
	bytes.Buffer
}

func (*terminalBuffer) derbyTerminalOutput() {}

type fakeLaunchdState struct {
	bootstrapped   bool
	listening      bool
	definitionPath string
	managedBinary  string
	lsof           func([]string) ([]byte, []byte, error)
	tailscale      func([]string) ([]byte, []byte, error)
}

func (state *fakeLaunchdState) run(path string, args []string) ([]byte, []byte, error) {
	switch path {
	case launchctlPath:
		if len(args) >= 2 && args[0] == "print" && strings.Contains(args[1], serviceName()) {
			if !state.bootstrapped {
				return nil, []byte("Could not find service"), errors.New("missing")
			}
			return []byte("service = {\n\tpath = " + state.definitionPath + "\n\ttype = LaunchAgent\n\tprogram = " + state.managedBinary + "\n\tstate = running\n}\n"), nil, nil
		}
		if len(args) >= 2 && args[0] == "print" && strings.HasPrefix(args[1], "gui/") {
			return []byte("gui/501 = {\n\ttype = login\n}\n"), nil, nil
		}
		if len(args) >= 1 && args[0] == "bootout" {
			state.bootstrapped = false
			state.listening = false
			return nil, nil, nil
		}
		if len(args) >= 1 && args[0] == "bootstrap" {
			state.bootstrapped = true
			return nil, nil, nil
		}
		if len(args) >= 1 && args[0] == "kickstart" {
			state.listening = true
			return nil, nil, nil
		}
		return nil, nil, nil
	case lsofPath:
		if state.lsof != nil {
			return state.lsof(args)
		}
		if state.listening {
			return []byte("p123\ncderbyd\nn127.0.0.1:47821\nTST=LISTEN\n"), nil, nil
		}
		return nil, nil, nil
	case "/usr/local/bin/tailscale":
		if state.tailscale != nil {
			return state.tailscale(args)
		}
	}
	return nil, nil, nil
}

func TestRunTokenRotatePersistsOnlyDigestAndRestartsManagedService(t *testing.T) {
	cfg := presetCLIConfig(t)
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	home := filepath.Dir(filepath.Dir(cfg.Roots.ConfigRoot))
	avenor := writeExecutable(t, filepath.Join(t.TempDir(), "avenor"))
	opencode := writeExecutable(t, filepath.Join(t.TempDir(), "opencode"))
	lookup := func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	}
	spec, err := resolveServiceSpec(cfg, home, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, definition, 0o600); err != nil {
		t.Fatal(err)
	}
	state := &fakeLaunchdState{bootstrapped: true, listening: true, definitionPath: spec.DefinitionPath, managedBinary: spec.ManagedBinary}
	state.tailscale = func(args []string) ([]byte, []byte, error) {
		return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
	}
	previousResolveFixed := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previousResolveFixed }()
	var stdout terminalBuffer
	var stderr bytes.Buffer
	code := runTokenWithRunner(context.Background(), cfg, "test", home, []string{"rotate"}, &stdout, &stderr, lookup, fakeRunner{run: state.run})
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var result tokenOperationResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Token == "" || result.Generation < 1 || result.Endpoint != "https://laptop.example.ts.net" {
		t.Fatalf("result=%+v", result)
	}
	credential, err := os.ReadFile(filepath.Join(cfg.Roots.StateRoot, "owner-credential.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(credential, []byte(result.Token)) || bytes.Contains(credential, []byte("previous_token_sha256")) {
		t.Fatalf("plaintext or unexpected previous digest persisted: %s", credential)
	}
	if !state.bootstrapped || !state.listening {
		t.Fatalf("service was not restarted: %+v", state)
	}

	stdout.Reset()
	stderr.Reset()
	code = runTokenWithRunner(context.Background(), cfg, "test", home, []string{"rotate"}, &stdout, &stderr, lookup, fakeRunner{run: state.run})
	if code != 0 {
		t.Fatalf("second rotate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var second tokenOperationResult
	if err := json.Unmarshal(stdout.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if second.Token == result.Token || second.Generation <= result.Generation {
		t.Fatalf("second=%+v first=%+v", second, result)
	}

	stdout.Reset()
	stderr.Reset()
	code = runTokenWithRunner(context.Background(), cfg, "test", home, []string{"rollback"}, &stdout, &stderr, lookup, fakeRunner{run: state.run})
	if code != 0 {
		t.Fatalf("rollback code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var rollback tokenOperationResult
	if err := json.Unmarshal(stdout.Bytes(), &rollback); err != nil {
		t.Fatal(err)
	}
	if rollback.Token != "" || rollback.Generation <= second.Generation {
		t.Fatalf("rollback=%+v", rollback)
	}
}

func TestRunTokenRotateStopsFailedRestartBeforeCredentialRollback(t *testing.T) {
	cfg := presetCLIConfig(t)
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	home := filepath.Dir(filepath.Dir(cfg.Roots.ConfigRoot))
	service, lock, err := openCredentialService(cfg, "test")
	if err != nil {
		t.Fatal(err)
	}
	initialToken, _, err := service.RotateOwnerCredential()
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}

	avenor := writeExecutable(t, filepath.Join(t.TempDir(), "avenor"))
	opencode := writeExecutable(t, filepath.Join(t.TempDir(), "opencode"))
	lookup := func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	}
	spec, err := resolveServiceSpec(cfg, home, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, definition, 0o600); err != nil {
		t.Fatal(err)
	}
	state := &fakeLaunchdState{bootstrapped: true, listening: true, definitionPath: spec.DefinitionPath, managedBinary: spec.ManagedBinary}
	state.tailscale = func(args []string) ([]byte, []byte, error) {
		return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
	}
	kickstarts := 0
	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if path == launchctlPath && len(args) > 0 && args[0] == "kickstart" {
			kickstarts++
			if kickstarts == 1 {
				return nil, []byte("failed"), errors.New("failed")
			}
		}
		return state.run(path, args)
	}}
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()
	var stdout terminalBuffer
	var stderr bytes.Buffer
	code := runTokenWithRunner(context.Background(), cfg, "test", home, []string{"rotate"}, &stdout, &stderr, lookup, runner)
	if code == 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "rollback completed") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if kickstarts != 2 || !state.bootstrapped || !state.listening {
		t.Fatalf("kickstarts=%d state=%+v", kickstarts, state)
	}
	credentialBytes, err := os.ReadFile(filepath.Join(cfg.Roots.StateRoot, "owner-credential.json"))
	if err != nil {
		t.Fatal(err)
	}
	var credential struct {
		TokenSHA256 string `json:"token_sha256"`
	}
	if err := json.Unmarshal(credentialBytes, &credential); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(initialToken))
	if credential.TokenSHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("credential digest was not rolled back: %s", credential.TokenSHA256)
	}
}

func TestRunTokenRotateRestoresServiceWhenStopFailsBeforeMutation(t *testing.T) {
	cfg := presetCLIConfig(t)
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	home := filepath.Dir(filepath.Dir(cfg.Roots.ConfigRoot))
	avenor := writeExecutable(t, filepath.Join(t.TempDir(), "avenor"))
	opencode := writeExecutable(t, filepath.Join(t.TempDir(), "opencode"))
	lookup := func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	}
	spec, err := resolveServiceSpec(cfg, home, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, definition, 0o600); err != nil {
		t.Fatal(err)
	}
	state := &fakeLaunchdState{bootstrapped: true, listening: true, definitionPath: spec.DefinitionPath, managedBinary: spec.ManagedBinary}
	state.tailscale = func([]string) ([]byte, []byte, error) {
		return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
	}
	kickstarts := 0
	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if path == launchctlPath && len(args) > 0 {
			switch args[0] {
			case "bootout":
				return nil, []byte("failed"), errors.New("failed")
			case "kickstart":
				kickstarts++
			}
		}
		return state.run(path, args)
	}}
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	var stdout terminalBuffer
	var stderr bytes.Buffer
	code := runTokenWithRunner(context.Background(), cfg, "test", home, []string{"rotate"}, &stdout, &stderr, lookup, runner)
	if code == 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "stop service") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if kickstarts != 1 || !state.bootstrapped || !state.listening {
		t.Fatalf("kickstarts=%d state=%+v", kickstarts, state)
	}
	if _, err := os.Lstat(filepath.Join(cfg.Roots.StateRoot, "owner-credential.json")); !os.IsNotExist(err) {
		t.Fatalf("credential mutated after stop failure: %v", err)
	}
}

func TestRunTokenRotateRefusesNonTerminalFileBeforeMutation(t *testing.T) {
	cfg := presetCLIConfig(t)
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	home := filepath.Dir(filepath.Dir(cfg.Roots.ConfigRoot))
	output, err := os.CreateTemp(t.TempDir(), "token-output-")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	var stderr bytes.Buffer
	code := runTokenWithRunner(context.Background(), cfg, "test", home, []string{"rotate"}, output, &stderr, nil, fakeRunner{})
	if code == 0 || !strings.Contains(stderr.String(), "non-terminal") {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if _, err := os.Lstat(filepath.Join(cfg.Roots.StateRoot, "owner-credential.json")); !os.IsNotExist(err) {
		t.Fatalf("credential mutated before terminal check: %v", err)
	}
}

func TestRunServiceInstallStagesManagedFiles(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	binary := writeExecutable(t, filepath.Join(t.TempDir(), "derbyd"))
	avenor := writeExecutable(t, filepath.Join(t.TempDir(), "avenor"))
	opencode := writeExecutable(t, filepath.Join(t.TempDir(), "opencode"))
	lookup := func(key string) (string, bool) {
		switch key {
		case "HOME":
			return home, true
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	}
	spec, err := resolveServiceSpec(cfg, home, lookup)
	if err != nil {
		t.Fatal(err)
	}

	serveStatusCalls := 0
	bootstrapped := false
	listening := false
	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		switch path {
		case launchctlPath:
			if len(args) >= 2 && args[0] == "print" && strings.Contains(args[1], serviceName()) {
				if !bootstrapped {
					return nil, []byte("Could not find service"), errors.New("missing")
				}
				return []byte("service = {\n\tpath = " + spec.DefinitionPath + "\n\ttype = LaunchAgent\n\tprogram = " + spec.ManagedBinary + "\n\tstate = running\n}\n"), nil, nil
			}
			if len(args) >= 2 && args[0] == "print" && strings.HasPrefix(args[1], "gui/") {
				return []byte("gui/501 = {\n\ttype = login\n}\n"), nil, nil
			}
			if len(args) >= 1 && args[0] == "bootstrap" {
				bootstrapped = true
				return nil, nil, nil
			}
			if len(args) >= 1 && args[0] == "kickstart" {
				listening = true
				return nil, nil, nil
			}
		case lsofPath:
			if listening {
				return []byte("p123\ncderbyd\nn127.0.0.1:47821\nTST=LISTEN\n"), nil, nil
			}
			return nil, nil, nil
		case "/usr/local/bin/tailscale":
			if len(args) == 3 && args[0] == "serve" && args[1] == "status" && args[2] == "--json" {
				serveStatusCalls++
				if serveStatusCalls == 1 {
					return []byte(`{}`), nil, nil
				}
				return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
			}
			if len(args) == 4 && args[0] == "serve" && args[1] == "--bg" && args[2] == "--yes" && args[3] == "127.0.0.1:47821" {
				return nil, nil, nil
			}
		}
		return nil, nil, nil
	}}

	var stdout, stderr bytes.Buffer
	code := runServiceWithRunner(context.Background(), cfg, home, []string{"install", "--binary", binary}, &stdout, &stderr, lookup, runner)
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var result serviceOperationResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.Activation.Blocked {
		t.Fatalf("activation unexpectedly blocked: %+v", result)
	}
	if result.Checks == nil || !result.Checks.Manager.Healthy || !result.Checks.Listener.Healthy {
		t.Fatalf("service checks are not healthy: %+v", result)
	}
	if data, err := os.ReadFile(result.Paths.ManagedConfig); err != nil || !strings.Contains(string(data), `"tailnet_hostname": "laptop.example.ts.net"`) {
		t.Fatalf("managed config err=%v data=%s", err, data)
	}
	if data, err := os.ReadFile(result.Paths.DefinitionPath); err != nil || !strings.Contains(string(data), "--config") || !strings.Contains(string(data), "<key>PATH</key>") || !strings.Contains(string(data), filepath.Dir(opencode)+":"+filepath.Dir(avenor)+":/usr/bin:/bin") {
		t.Fatalf("definition err=%v data=%s", err, data)
	}
}

func TestRunServiceCheckEmitsJSONAndExitsNonzeroWhenUnhealthy(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	avenor := writeExecutable(t, filepath.Join(t.TempDir(), "avenor"))
	opencode := writeExecutable(t, filepath.Join(t.TempDir(), "opencode"))
	lookup := func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	}
	spec, err := resolveServiceSpec(cfg, home, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, definition, 0o600); err != nil {
		t.Fatal(err)
	}
	state := &fakeLaunchdState{}
	state.tailscale = func(args []string) ([]byte, []byte, error) {
		return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
	}
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()
	var stdout, stderr bytes.Buffer
	code := runServiceWithRunner(context.Background(), cfg, home, []string{"check"}, &stdout, &stderr, lookup, fakeRunner{run: state.run})
	if code != 1 || stderr.Len() != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var result serviceOperationResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if serviceCheckHealthy(result) || result.Checks == nil || result.Checks.Manager.Healthy || result.Checks.Listener.Healthy {
		t.Fatalf("result=%+v", result)
	}
}

func TestRunServiceLogsDoesNotRequireRuntimeExecutables(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	spec, err := resolveServiceBaseSpec(cfg, home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spec.StdoutPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.StdoutPath, []byte("alpha\nbeta\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.StderrPath, []byte("gamma\ndelta\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runServiceWithRunner(context.Background(), cfg, home, []string{"logs", "--lines", "1"}, &stdout, &stderr, func(string) (string, bool) {
		return "", false
	}, fakeRunner{})
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "beta") || !strings.Contains(stdout.String(), "delta") {
		t.Fatalf("unexpected logs output: %s", stdout.String())
	}
}

func TestRunServiceUpdateRestoresServiceWhenStopFailsBeforePublication(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	binary := writeExecutable(t, filepath.Join(t.TempDir(), "derbyd-new"))
	avenor := writeExecutable(t, filepath.Join(t.TempDir(), "avenor"))
	opencode := writeExecutable(t, filepath.Join(t.TempDir(), "opencode"))
	lookup := func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	}
	spec, err := resolveServiceSpec(cfg, home, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(spec.InstallRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.ManagedBinary, []byte("old-binary\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.ManagedConfig, []byte("old-config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, definition, 0o600); err != nil {
		t.Fatal(err)
	}
	state := &fakeLaunchdState{bootstrapped: true, listening: true, definitionPath: spec.DefinitionPath, managedBinary: spec.ManagedBinary}
	state.tailscale = func([]string) ([]byte, []byte, error) {
		return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
	}
	kickstarts := 0
	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if path == launchctlPath && len(args) > 0 {
			switch args[0] {
			case "bootout":
				return nil, []byte("failed"), errors.New("failed")
			case "kickstart":
				kickstarts++
			}
		}
		return state.run(path, args)
	}}

	var stdout, stderr bytes.Buffer
	code := runServiceWithRunner(context.Background(), cfg, home, []string{"update", "--binary", binary}, &stdout, &stderr, lookup, runner)
	if code == 0 || !strings.Contains(stderr.String(), "bootout") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if kickstarts != 1 || !state.bootstrapped || !state.listening {
		t.Fatalf("kickstarts=%d state=%+v", kickstarts, state)
	}
	if data, err := os.ReadFile(spec.ManagedBinary); err != nil || string(data) != "old-binary\n" {
		t.Fatalf("managed binary err=%v data=%q", err, data)
	}
	if data, err := os.ReadFile(spec.ManagedConfig); err != nil || string(data) != "old-config\n" {
		t.Fatalf("managed config err=%v data=%q", err, data)
	}
}

func TestRunServiceUpdateRollsBackPublishedFilesOnServeFailure(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	binary := writeExecutable(t, filepath.Join(t.TempDir(), "derbyd-new"))
	avenor := writeExecutable(t, filepath.Join(t.TempDir(), "avenor"))
	opencode := writeExecutable(t, filepath.Join(t.TempDir(), "opencode"))
	lookup := func(key string) (string, bool) {
		switch key {
		case "HOME":
			return home, true
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	}
	spec, err := resolveServiceSpec(cfg, home, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(spec.InstallRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.ManagedBinary, []byte("old-binary\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.ManagedConfig, []byte("old-config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.RollbackBinary, []byte("older-binary\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.RollbackConfig, []byte("older-config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, definition, 0o600); err != nil {
		t.Fatal(err)
	}

	state := &fakeLaunchdState{bootstrapped: true, listening: true, definitionPath: spec.DefinitionPath, managedBinary: spec.ManagedBinary}
	state.tailscale = func(args []string) ([]byte, []byte, error) {
		if len(args) == 3 && args[0] == "serve" && args[1] == "status" && args[2] == "--json" {
			return []byte(`{}`), nil, nil
		}
		if len(args) == 4 && args[0] == "serve" && args[1] == "--bg" && args[2] == "--yes" && args[3] == "127.0.0.1:47821" {
			return nil, []byte("denied"), errors.New("denied")
		}
		return nil, nil, nil
	}
	runner := fakeRunner{run: state.run}

	var stdout, stderr bytes.Buffer
	code := runServiceWithRunner(context.Background(), cfg, home, []string{"update", "--binary", binary}, &stdout, &stderr, lookup, runner)
	if code == 0 {
		t.Fatalf("expected update failure stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
	if data, err := os.ReadFile(spec.ManagedBinary); err != nil || string(data) != "old-binary\n" {
		t.Fatalf("managed binary err=%v data=%q", err, string(data))
	}
	if data, err := os.ReadFile(spec.ManagedConfig); err != nil || string(data) != "old-config\n" {
		t.Fatalf("managed config err=%v data=%q", err, string(data))
	}
	if data, err := os.ReadFile(spec.DefinitionPath); err != nil || string(data) != string(definition) {
		t.Fatalf("definition err=%v data=%q", err, string(data))
	}
	if data, err := os.ReadFile(spec.RollbackBinary); err != nil || string(data) != "older-binary\n" {
		t.Fatalf("rollback binary err=%v data=%q", err, string(data))
	}
	if data, err := os.ReadFile(spec.RollbackConfig); err != nil || string(data) != "older-config\n" {
		t.Fatalf("rollback config err=%v data=%q", err, string(data))
	}
}

func TestRunServiceUpdateResetsServeAfterLaterFailure(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	binary := writeExecutable(t, filepath.Join(t.TempDir(), "derbyd-new"))
	avenor := writeExecutable(t, filepath.Join(t.TempDir(), "avenor"))
	opencode := writeExecutable(t, filepath.Join(t.TempDir(), "opencode"))
	lookup := func(key string) (string, bool) {
		switch key {
		case "HOME":
			return home, true
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	}
	spec, err := resolveServiceSpec(cfg, home, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(spec.InstallRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.ManagedBinary, []byte("old-binary\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.ManagedConfig, []byte("old-config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, definition, 0o600); err != nil {
		t.Fatal(err)
	}

	serveStatusCalls := 0
	resetCalled := false
	lsofCalls := 0
	state := &fakeLaunchdState{bootstrapped: true, listening: true, definitionPath: spec.DefinitionPath, managedBinary: spec.ManagedBinary}
	state.lsof = func(_ []string) ([]byte, []byte, error) {
		if !state.listening {
			return nil, nil, nil
		}
		lsofCalls++
		if lsofCalls == 2 {
			return nil, []byte("boom"), errors.New("boom")
		}
		return []byte("p123\ncderbyd\nn127.0.0.1:47821\nTST=LISTEN\n"), nil, nil
	}
	state.tailscale = func(args []string) ([]byte, []byte, error) {
		if len(args) == 3 && args[0] == "serve" && args[1] == "status" && args[2] == "--json" {
			serveStatusCalls++
			if serveStatusCalls == 1 {
				return []byte(`{}`), nil, nil
			}
			if serveStatusCalls == 2 {
				return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
			}
			return []byte(`{}`), nil, nil
		}
		if len(args) == 4 && args[0] == "serve" && args[1] == "--bg" && args[2] == "--yes" && args[3] == "127.0.0.1:47821" {
			return nil, nil, nil
		}
		if len(args) == 2 && args[0] == "serve" && args[1] == "reset" {
			resetCalled = true
			return nil, nil, nil
		}
		return nil, nil, nil
	}
	runner := fakeRunner{run: state.run}

	var stdout, stderr bytes.Buffer
	code := runServiceWithRunner(context.Background(), cfg, home, []string{"update", "--binary", binary}, &stdout, &stderr, lookup, runner)
	if code == 0 {
		t.Fatalf("expected update failure stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
	if !resetCalled {
		t.Fatal("expected tailscale serve reset")
	}
	if data, err := os.ReadFile(spec.ManagedBinary); err != nil || string(data) != "old-binary\n" {
		t.Fatalf("managed binary err=%v data=%q", err, string(data))
	}
	if data, err := os.ReadFile(spec.ManagedConfig); err != nil || string(data) != "old-config\n" {
		t.Fatalf("managed config err=%v data=%q", err, string(data))
	}
	if data, err := os.ReadFile(spec.DefinitionPath); err != nil || string(data) != string(definition) {
		t.Fatalf("definition err=%v data=%q", err, string(data))
	}
}

func TestInspectManagerStateReportsAbsentLaunchAgentUnhealthy(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	check, err := inspectManagerState(context.Background(), fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if len(args) >= 2 && args[0] == "print" && strings.HasPrefix(args[1], "gui/") {
			if strings.Contains(args[1], serviceName()) {
				return nil, []byte("Could not find service"), errors.New("missing")
			}
			return []byte("gui/501 = {\n\ttype = login\n}\n"), nil, nil
		}
		return nil, nil, nil
	}}, serviceSpec{Name: serviceName(), DefinitionPath: "/tmp/derby.plist"})
	if err != nil {
		t.Fatalf("inspectManagerState returned error: %v", err)
	}
	if check.Healthy {
		t.Fatalf("expected unhealthy manager check: %+v", check)
	}
	if check.Detail != "launch agent is not bootstrapped" {
		t.Fatalf("detail=%q", check.Detail)
	}
}

func TestUninstallServiceClearsExactServeMapping(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	spec := newManagedServiceSpec(t)
	if err := os.MkdirAll(spec.InstallRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.ManagedBinary, []byte("binary\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.ManagedConfig, []byte("config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, definition, 0o600); err != nil {
		t.Fatal(err)
	}

	statusCalls := 0
	resetCalled := false
	state := &fakeLaunchdState{}
	state.tailscale = func(args []string) ([]byte, []byte, error) {
		if len(args) == 3 && args[0] == "serve" && args[1] == "status" && args[2] == "--json" {
			statusCalls++
			if statusCalls < 3 {
				return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
			}
			return []byte(`{}`), nil, nil
		}
		if len(args) == 2 && args[0] == "serve" && args[1] == "reset" {
			resetCalled = true
			return nil, nil, nil
		}
		return nil, nil, nil
	}
	_, err = uninstallService(context.Background(), fakeRunner{run: state.run}, spec)
	if err != nil {
		t.Fatalf("uninstallService returned error: %v", err)
	}
	if !resetCalled {
		t.Fatal("expected tailscale serve reset")
	}
	for _, path := range []string{spec.ManagedBinary, spec.ManagedConfig, spec.DefinitionPath} {
		if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
			t.Fatalf("path %s statErr=%v", path, statErr)
		}
	}
}

func TestUninstallServiceReactivatesManagerWhenServeClearFails(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	spec := newManagedServiceSpec(t)
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, definition, 0o600); err != nil {
		t.Fatal(err)
	}
	state := &fakeLaunchdState{bootstrapped: true, listening: true, definitionPath: spec.DefinitionPath, managedBinary: spec.ManagedBinary}
	state.tailscale = func(args []string) ([]byte, []byte, error) {
		if len(args) == 3 && args[0] == "serve" && args[1] == "status" {
			return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
		}
		if len(args) == 2 && args[0] == "serve" && args[1] == "reset" {
			return nil, []byte("reset failed"), errors.New("reset failed")
		}
		return nil, nil, nil
	}
	_, err = uninstallService(context.Background(), fakeRunner{run: state.run}, spec)
	if err == nil || !strings.Contains(err.Error(), "reset failed") {
		t.Fatalf("err=%v", err)
	}
	if !state.bootstrapped || !state.listening {
		t.Fatalf("manager was not restored: %+v", state)
	}
}

func TestWaitForStoppedServiceRejectsResidualNonLoopbackListener(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	state := &fakeLaunchdState{}
	state.lsof = func([]string) ([]byte, []byte, error) {
		return []byte("p123\ncderbyd\nn0.0.0.0:47821\nTST=LISTEN\n"), nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	err := waitForLocalService(ctx, fakeRunner{run: state.run}, serviceSpec{Name: serviceName(), BindAddr: config.DefaultBindAddr}, false)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err=%v", err)
	}
}

func TestReadServiceLogsCapsCombinedDarwinOutput(t *testing.T) {
	dir := t.TempDir()
	spec := serviceSpec{StdoutPath: filepath.Join(dir, "stdout.log"), StderrPath: filepath.Join(dir, "stderr.log")}
	data := bytes.Repeat([]byte("service output line\n"), maxServiceLogBytes/8)
	if err := os.WriteFile(spec.StdoutPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.StderrPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := readServiceLogs(context.Background(), fakeRunner{}, spec, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if len(output) > maxServiceLogBytes || !bytes.HasPrefix(output, []byte("[Derby truncated service logs")) {
		t.Fatalf("output length=%d prefix=%q", len(output), output[:min(len(output), 64)])
	}
}

func TestValidateLaunchdServiceStateRejectsPathDrift(t *testing.T) {
	t.Parallel()

	spec := serviceSpec{DefinitionPath: "/Users/test/Library/LaunchAgents/derby.plist", ManagedBinary: "/Users/test/derbyd"}
	valid := []byte("service = {\n\tpath = " + spec.DefinitionPath + "\n\ttype = LaunchAgent\n\tprogram = " + spec.ManagedBinary + "\n}\n")
	if err := validateLaunchdServiceState(valid, spec); err != nil {
		t.Fatal(err)
	}
	invalid := []byte("service = {\n\tpath = /tmp/other.plist\n\ttype = LaunchAgent\n\tprogram = " + spec.ManagedBinary + "\n}\n")
	if err := validateLaunchdServiceState(invalid, spec); err == nil || !strings.Contains(err.Error(), "drift") {
		t.Fatalf("err=%v", err)
	}
}

func TestInspectListenerTreatsLsofNoMatchesAsNoListener(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	check, err := inspectListener(context.Background(), fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		return nil, nil, errors.New("exit status 1")
	}}, serviceSpec{BindAddr: config.DefaultBindAddr})
	if err != nil || check.Healthy || check.Detail != "no listener found" {
		t.Fatalf("check=%+v err=%v", check, err)
	}
}

func TestParseDarwinLsofRejectsNonLoopback(t *testing.T) {
	t.Parallel()

	check := parseDarwinLsof("p123\ncderbyd\nn0.0.0.0:47821\nTST=LISTEN\n", "127.0.0.1:47821")
	if check.Healthy {
		t.Fatalf("expected non-loopback listener rejection: %+v", check)
	}
}

func TestParseDarwinLsofRejectsNonDerbyListener(t *testing.T) {
	t.Parallel()

	check := parseDarwinLsof("p123\ncpython\nn127.0.0.1:47821\nTST=LISTEN\n", "127.0.0.1:47821")
	if check.Healthy {
		t.Fatalf("expected non-Derby listener rejection: %+v", check)
	}
}

func TestUninstallManagedServiceAllowsAbsentLaunchAgent(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	state := &fakeLaunchdState{}
	if err := uninstallManagedService(context.Background(), fakeRunner{run: state.run}, serviceSpec{Name: serviceName()}); err != nil {
		t.Fatalf("uninstallManagedService returned error: %v", err)
	}
}

func TestUninstallManagedServiceFailsClosedOnUnexpectedLaunchctlError(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if len(args) >= 2 && args[0] == "print" && strings.Contains(args[1], serviceName()) {
			return nil, []byte("boom"), errors.New("boom")
		}
		if len(args) >= 2 && args[0] == "print" {
			return []byte("gui/501 = {\n\ttype = login\n}\n"), nil, nil
		}
		return nil, nil, nil
	}}
	err := uninstallManagedService(context.Background(), runner, serviceSpec{Name: serviceName()})
	if err == nil || !strings.Contains(err.Error(), "launchctl print") {
		t.Fatalf("err=%v", err)
	}
}
