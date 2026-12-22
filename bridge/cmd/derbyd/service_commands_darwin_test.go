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
	bootstrapped      bool
	listening         bool
	definitionPath    string
	managedBinary     string
	afterBootoutStale int
	stalePrints       int
}

func (state *fakeLaunchdState) run(path string, args []string) ([]byte, []byte, error) {
	switch path {
	case launchctlPath:
		if len(args) >= 2 && args[0] == "print" && strings.Contains(args[1], serviceName()) {
			if state.stalePrints > 0 {
				state.stalePrints--
			} else if !state.bootstrapped {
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
			state.stalePrints = state.afterBootoutStale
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

	}
	return nil, nil, nil
}

func TestStopManagedServiceWaitsForLaunchdBootout(t *testing.T) {
	previousResolve := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previousResolve }()
	previousTimeout, previousInterval := launchdStopTimeout, launchdStopPollInterval
	launchdStopTimeout, launchdStopPollInterval = time.Second, time.Millisecond
	defer func() {
		launchdStopTimeout, launchdStopPollInterval = previousTimeout, previousInterval
	}()

	spec := serviceSpec{Name: serviceName(), DefinitionPath: "/tmp/derby.plist", ManagedBinary: "/tmp/derbyd"}
	state := &fakeLaunchdState{
		bootstrapped:      true,
		definitionPath:    spec.DefinitionPath,
		managedBinary:     spec.ManagedBinary,
		afterBootoutStale: 2,
	}
	installed, err := stopManagedService(context.Background(), fakeRunner{run: state.run}, spec)
	if err != nil || !installed || state.bootstrapped || state.stalePrints != 0 {
		t.Fatalf("installed=%t bootstrapped=%t stale=%d err=%v", installed, state.bootstrapped, state.stalePrints, err)
	}
}

func TestUpdateRepairsCompleteUnbootstrappedService(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	spec := newManagedServiceSpec(t)
	stubHealth(t, spec, func() int { return 204 })
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	configBytes, err := json.MarshalIndent(spec.Config, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	configBytes = append(configBytes, '\n')
	if err := writeManagedFileAtomicWithParentPolicy(spec.DefinitionPath, definition, 0o600, true); err != nil {
		t.Fatal(err)
	}
	if err := writeManagedFileAtomic(spec.ManagedBinary, []byte("old"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeManagedFileAtomic(spec.ManagedConfig, configBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	binary := writeExecutable(t, filepath.Join(spec.Home, "release"))
	state := &fakeLaunchdState{bootstrapped: false, definitionPath: spec.DefinitionPath, managedBinary: spec.ManagedBinary}
	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if path == launchctlPath {
			return state.run(path, args)
		}
		if len(args) == 1 && args[0] == "version" {
			return []byte(`{"has_peer_api_server":false}`), nil, nil
		}
		t.Fatalf("unexpected command %s %v", path, args)
		return nil, nil, nil
	}}
	result, err := installOrUpdateService(context.Background(), runner, spec, binary, true)
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if result.Operation != "update" || result.Checks == nil || !result.Checks.Healthy || !state.bootstrapped {
		t.Fatalf("result=%+v state=%+v", result, state)
	}
}

func TestUpdateRefusesWithoutCompleteManagedFiles(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	spec := newManagedServiceSpec(t)
	state := &fakeLaunchdState{bootstrapped: false}
	if _, err := installOrUpdateService(context.Background(), fakeRunner{run: state.run}, spec, "/release", true); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("err=%v", err)
	}
}

func TestRunTokenRotatePersistsOnlyDigestAndRestartsManagedService(t *testing.T) {
	cfg := ownerCLIConfig(t)
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	home := filepath.Dir(filepath.Dir(cfg.Roots.ConfigRoot))
	cfg.Service = &config.ServiceConfig{TailnetHostname: "derby-test", OwnerLogin: "user@example.com", AuthKeyFile: filepath.Join(home, "key"), TSNetStateDir: t.TempDir(), PooSocket: stubPooSocket(t)}
	spec, err := resolveServiceBaseSpec(cfg, home)
	stubHealth(t, spec, func() int { return 204 })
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
	previousResolveFixed := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previousResolveFixed }()
	var stdout terminalBuffer
	var stderr bytes.Buffer
	code := runToken(context.Background(), cfg, home, []string{"rotate"}, &stdout, &stderr, fakeRunner{run: state.run})
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var result tokenOperationResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Token == "" || result.Generation < 1 || result.Endpoint != "https://derby-test-1.example.ts.net" {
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
	code = runToken(context.Background(), cfg, home, []string{"rotate"}, &stdout, &stderr, fakeRunner{run: state.run})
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
	code = runToken(context.Background(), cfg, home, []string{"rollback"}, &stdout, &stderr, fakeRunner{run: state.run})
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
	cfg := ownerCLIConfig(t)
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	home := filepath.Dir(filepath.Dir(cfg.Roots.ConfigRoot))
	service, lock, err := openCredentialService(cfg)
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

	cfg.Service = &config.ServiceConfig{TailnetHostname: "derby-test", OwnerLogin: "user@example.com", AuthKeyFile: filepath.Join(home, "key"), TSNetStateDir: t.TempDir(), PooSocket: stubPooSocket(t)}
	spec, err := resolveServiceBaseSpec(cfg, home)
	stubHealth(t, spec, func() int { return 204 })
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
	code := runToken(context.Background(), cfg, home, []string{"rotate"}, &stdout, &stderr, runner)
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
	cfg := ownerCLIConfig(t)
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	home := filepath.Dir(filepath.Dir(cfg.Roots.ConfigRoot))
	cfg.Service = &config.ServiceConfig{TailnetHostname: "derby-test", OwnerLogin: "user@example.com", AuthKeyFile: filepath.Join(home, "key"), TSNetStateDir: t.TempDir(), PooSocket: stubPooSocket(t)}
	spec, err := resolveServiceBaseSpec(cfg, home)
	stubHealth(t, spec, func() int { return 204 })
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
	code := runToken(context.Background(), cfg, home, []string{"rotate"}, &stdout, &stderr, runner)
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
	cfg := ownerCLIConfig(t)
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	home := filepath.Dir(filepath.Dir(cfg.Roots.ConfigRoot))
	output, err := os.CreateTemp(t.TempDir(), "token-output-")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	var stderr bytes.Buffer
	code := runToken(context.Background(), cfg, home, []string{"rotate"}, output, &stderr, fakeRunner{})
	if code == 0 || !strings.Contains(stderr.String(), "non-terminal") {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if _, err := os.Lstat(filepath.Join(cfg.Roots.StateRoot, "owner-credential.json")); !os.IsNotExist(err) {
		t.Fatalf("credential mutated before terminal check: %v", err)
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
	code := runService(context.Background(), cfg, home, []string{"logs", "--lines", "1"}, &stdout, &stderr, fakeRunner{})
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "beta") || !strings.Contains(stdout.String(), "delta") {
		t.Fatalf("unexpected logs output: %s", stdout.String())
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
