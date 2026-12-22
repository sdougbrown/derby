package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"tailscale.com/feature/buildfeatures"
)

type fakeRunner struct {
	run func(string, []string) ([]byte, []byte, error)
}

func (f fakeRunner) Run(_ context.Context, path string, args ...string) ([]byte, []byte, error) {
	if f.run == nil {
		return nil, nil, nil
	}
	return f.run(path, args)
}

type healthTransport func(*http.Request) (*http.Response, error)

func (f healthTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func stubHealth(t *testing.T, spec serviceSpec, status func() int) {
	t.Helper()
	const endpoint = "https://derby-test-1.example.ts.net"
	if err := writeManagedFileAtomic(filepath.Join(spec.Config.Service.TSNetStateDir, serviceEndpointName), []byte(endpoint), 0600); err != nil {
		t.Fatal(err)
	}
	old := nodeHealthClient.Transport
	t.Cleanup(func() { nodeHealthClient.Transport = old })
	nodeHealthClient.Transport = healthTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.String() != endpoint+"/health" {
			t.Fatalf("unexpected probe %s %s", req.Method, req.URL)
		}
		return &http.Response{StatusCode: status(), Body: http.NoBody}, nil
	})
}

func TestV2ServiceDefinitions(t *testing.T) {
	spec := newManagedServiceSpec(t)
	for kind, restart := range map[string]string{"systemd": "Restart=on-failure", "launchd": "<key>KeepAlive</key>"} {
		data, err := renderServiceDefinitionFor(spec, kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{restart, spec.ManagedBinary, "serve", "--tailnet-hostname", "derby-test", "--owner-login", "user@example.com", "--auth-key-file", spec.Config.Service.AuthKeyFile, "--tsnet-state-dir", spec.Config.Service.TSNetStateDir, "--poo-settings", spec.Config.Service.PooSettings} {
			if !strings.Contains(string(data), value) {
				t.Errorf("%s missing %s", kind, value)
			}
		}
		for _, value := range []string{"tskey-", "tailscale serve", "47821"} {
			if strings.Contains(string(data), value) {
				t.Errorf("unexpected %s in %s", value, kind)
			}
		}
	}
}

func localServiceSpec(t *testing.T) serviceSpec {
	t.Helper()
	spec := newManagedServiceSpec(t)
	spec.Config.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: spec.Config.Service.PooSocket, PooSettings: spec.Config.Service.PooSettings}
	return spec
}

func TestLocalServiceDefinitions(t *testing.T) {
	spec := localServiceSpec(t)
	for _, kind := range []string{"launchd", "systemd"} {
		data, err := renderServiceDefinitionFor(spec, kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, arg := range []string{"--home", spec.Home, "--config", spec.ManagedConfig, "serve", "--local-socket", spec.Config.Service.LocalSocket, "--poo-settings", spec.Config.Service.PooSettings} {
			if !strings.Contains(string(data), arg) {
				t.Fatalf("missing %s in %s", arg, data)
			}
		}
		for _, arg := range []string{"tailnet", "owner-login", "auth-key", "tsnet", "tskey", filepath.Join(spec.Home, "key")} {
			if strings.Contains(string(data), arg) {
				t.Fatalf("found %s in %s", arg, data)
			}
		}
	}
}

func TestLocalServiceRefusesBeforeManager(t *testing.T) {
	for _, scenario := range []string{"mixed", "unsafe-runtime", "socket-link", "mode", "managed-link", "drift"} {
		t.Run(scenario, func(t *testing.T) {
			spec := localServiceSpec(t)
			if err := ensurePrivateDir(spec.InstallRoot); err != nil {
				t.Fatal(err)
			}
			c := spec.Config.Service
			var err error
			commands := []string{"install", "update", "restart", "check"}
			switch scenario {
			case "mixed":
				c.OwnerLogin = "wrong"
			case "unsafe-runtime":
				err = os.Chmod(filepath.Dir(c.LocalSocket), 0755)
			case "socket-link":
				err = os.Symlink(spec.Home, c.LocalSocket)
			case "mode":
				err = os.WriteFile(spec.ManagedConfig, nil, 0700)
			case "managed-link":
				err = os.Symlink(spec.Home, spec.ManagedBinary)
			case "drift":
				commands = []string{"restart", "uninstall"}
				err = writeManagedFileAtomicWithParentPolicy(spec.DefinitionPath, []byte("changed"), 0600, true)
			}
			if err != nil {
				t.Fatal(err)
			}
			runner := fakeRunner{run: func(string, []string) ([]byte, []byte, error) { t.Fatal("contacted manager"); return nil, nil, nil }}
			for _, cmd := range commands {
				args := []string{cmd}
				if cmd == "install" || cmd == "update" {
					args = append(args, "--binary", "/release")
				}
				if code := runServiceCommand(t.Context(), spec, args, &bytes.Buffer{}, &bytes.Buffer{}, runner); code != 1 {
					t.Errorf("%s exit %d", cmd, code)
				}
			}
		})
	}
}

func TestVersionReportsStartupGuard(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"version"}, &stdout, &stderr, nil)
	var features map[string]bool
	if code != 0 || json.Unmarshal(stdout.Bytes(), &features) != nil {
		t.Fatalf("version: %s %s", &stdout, &stderr)
	}
	if enabled, ok := features["has_peer_api_server"]; !ok || enabled != buildfeatures.HasPeerAPIServer {
		t.Fatalf("version: %s", &stdout)
	}
}

func TestServiceRefusesUnsafeNodePaths(t *testing.T) {
	for _, test := range []string{"public-key-file", "symlink", "state-overlap", "v1-default"} {
		t.Run(test, func(t *testing.T) {
			spec := newManagedServiceSpec(t)
			c := spec.Config.Service
			switch test {
			case "public-key-file":
				if err := os.Chmod(c.AuthKeyFile, 0644); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Symlink(t.TempDir(), c.TSNetStateDir); err != nil {
					t.Fatal(err)
				}
			case "state-overlap":
				c.TSNetStateDir = filepath.Join(spec.Config.Roots.StateRoot, "node")
			case "v1-default":
				defaults, err := config.Default(spec.Home)
				if err != nil {
					t.Fatal(err)
				}
				spec.Config.Roots.StateRoot = defaults.Roots.StateRoot
			}
			runner := fakeRunner{run: func(string, []string) ([]byte, []byte, error) { t.Fatal("contacted manager"); return nil, nil, nil }}
			if _, err := installOrUpdateService(t.Context(), runner, spec, "/invalid", false); err == nil {
				t.Fatal("accepted unsafe paths")
			}
		})
	}
}

func TestBoundedCommandBufferCapsRetainedOutput(t *testing.T) {
	t.Parallel()

	buffer := boundedCommandBuffer{limit: 4}
	written, err := buffer.Write([]byte("abcdefgh"))
	if err != nil || written != 8 || buffer.String() != "abcd" || !buffer.overflow {
		t.Fatalf("written=%d err=%v output=%q overflow=%t", written, err, buffer.String(), buffer.overflow)
	}
}

func TestExecCommandRunnerDoesNotPassOwnerToken(t *testing.T) {
	t.Setenv("DERBY_OWNER_TOKEN", "plaintext-secret")

	stdout, stderr, err := (execCommandRunner{}).Run(context.Background(), "/usr/bin/env")
	if err != nil {
		t.Fatalf("env command err=%v stderr=%s", err, stderr)
	}
	if bytes.Contains(stdout, []byte("DERBY_OWNER_TOKEN=")) || bytes.Contains(stderr, []byte("plaintext-secret")) {
		t.Fatalf("owner token reached subprocess output: stdout=%q stderr=%q", stdout, stderr)
	}
}

func TestTerminalDetectionRejectsNullCharacterDevice(t *testing.T) {
	t.Parallel()

	file, err := os.OpenFile("/dev/null", os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		t.Fatalf("/dev/null mode=%v", info.Mode())
	}
	if isTerminalFile(file) {
		t.Fatal("/dev/null must not be accepted as an initiating terminal")
	}
}

func TestReadExpectedManagedFileRejectsOversizedBinary(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "derbyd")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxServiceBinaryBytes + 1); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := readExpectedManagedFile(path, 0o700); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("err=%v", err)
	}
}

func TestEnsurePrivateDirRejectsWritableIntermediateDirectory(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	unsafeParent := filepath.Join(base, "unsafe")
	if err := os.Mkdir(unsafeParent, 0o770); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unsafeParent, 0o770); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(unsafeParent, "service")
	if err := ensurePrivateDir(child); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("err=%v", err)
	}
	if _, err := os.Lstat(child); !os.IsNotExist(err) {
		t.Fatalf("unsafe child was created: %v", err)
	}
}

func TestRejectDefinitionDrift(t *testing.T) {
	t.Parallel()

	spec := serviceSpec{DefinitionPath: filepath.Join(t.TempDir(), "derby.plist")}
	if err := os.WriteFile(spec.DefinitionPath, []byte("unexpected\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rejectDefinitionDrift(spec, []byte("expected\n"), true); err == nil || !strings.Contains(err.Error(), "drift") {
		t.Fatalf("err=%v", err)
	}
}

func TestCaptureManagedFileStatesRejectsUnexpectedMode(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "derbyd")
	if err := os.WriteFile(path, []byte("binary\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := captureManagedFileStates(managedFileState{Path: path, Mode: 0o700}); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("err=%v", err)
	}
}

func TestPublishStagedFileRejectsActiveSymlink(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	staged := filepath.Join(dir, "staged")
	if err := os.WriteFile(staged, []byte("new-binary\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("target\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(dir, "derbyd")
	if err := os.Symlink(target, active); err != nil {
		t.Fatal(err)
	}
	if err := publishStagedFile(staged, active, "", 0o700); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("err=%v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "target\n" {
		t.Fatalf("symlink target changed: %q", data)
	}
}

func TestSharedManagedDirectoryKeepsSafeExistingMode(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "LaunchAgents")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "derby.plist")
	if err := writeManagedFileAtomicWithParentPolicy(path, []byte("definition\n"), 0o600, true); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("shared directory mode changed to %04o", info.Mode().Perm())
	}
}

func TestEnsurePrivateDirRejectsSymlinkedParentComponent(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	realParent := filepath.Join(base, "real")
	if err := os.MkdirAll(realParent, 0o700); err != nil {
		t.Fatal(err)
	}
	linkParent := filepath.Join(base, "link")
	if err := os.Symlink(realParent, linkParent); err != nil {
		t.Fatal(err)
	}
	if err := ensurePrivateDir(filepath.Join(linkParent, "service")); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("err=%v", err)
	}
}

func TestUninstallServiceRejectsDefinitionDriftBeforeManager(t *testing.T) {
	t.Parallel()

	spec := newManagedServiceSpec(t)
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, []byte("unexpected\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, err := uninstallService(context.Background(), fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		calls++
		return nil, nil, nil
	}}, spec)
	if err == nil || !strings.Contains(err.Error(), "drift") {
		t.Fatalf("err=%v", err)
	}
	if calls != 0 {
		t.Fatalf("manager calls=%d", calls)
	}
	data, readErr := os.ReadFile(spec.DefinitionPath)
	if readErr != nil || string(data) != "unexpected\n" {
		t.Fatalf("definition readErr=%v data=%q", readErr, string(data))
	}
}

func TestUninstallServiceLeavesSymlinkedManagedPathUntouched(t *testing.T) {
	t.Parallel()

	spec := newManagedServiceSpec(t)
	if err := os.MkdirAll(spec.InstallRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("target\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, spec.ManagedBinary); err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, err := uninstallService(context.Background(), fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		calls++
		return nil, nil, nil
	}}, spec)
	if err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("err=%v", err)
	}
	if calls != 0 {
		t.Fatalf("manager calls=%d", calls)
	}
	info, statErr := os.Lstat(spec.ManagedBinary)
	if statErr != nil {
		t.Fatalf("Lstat(managed binary) returned error: %v", statErr)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("managed binary mode=%v", info.Mode())
	}
}

func TestResolveAbsoluteCommandRejectsGroupWritableExecutable(t *testing.T) {
	t.Parallel()

	path := writeExecutable(t, filepath.Join(t.TempDir(), "tailscale"))
	if err := os.Chmod(path, 0o720); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveAbsoluteCommand([]string{path}); err == nil {
		t.Fatal("expected group-writable fixed command to be rejected")
	}
}

func TestResolveAbsoluteCommandRejectsSymlink(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	target := writeExecutable(t, filepath.Join(dir, "tailscale"))
	link := filepath.Join(dir, "tailscale-link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveAbsoluteCommand([]string{link}); err == nil {
		t.Fatal("expected symlinked fixed command to be rejected")
	}
}

func TestTailFileRejectsSymlinkedLogs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	target := filepath.Join(dir, "real.log")
	if err := os.WriteFile(target, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.log")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := tailFile(link, 10); err == nil {
		t.Fatal("expected symlinked log file to be rejected")
	}
}

func TestTailFileBoundsLargeFiles(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "derby.log")
	var data strings.Builder
	for i := 0; i < maxServiceLogBytes/8; i++ {
		data.WriteString("01234567")
	}
	data.WriteString("\nalpha\nbeta\ngamma\n")
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := tailFile(path, 2)
	if err != nil {
		t.Fatalf("tailFile returned error: %v", err)
	}
	if strings.Contains(string(output), "01234567") {
		t.Fatalf("tail output was not bounded: %q", string(output[:min(len(output), 64)]))
	}
	if string(output) != "beta\ngamma\n" {
		t.Fatalf("tail output = %q", string(output))
	}
}

func TestResolveServiceBaseSpecUsesExplicitHome(t *testing.T) {

	root := t.TempDir()
	explicitHome := filepath.Join(root, "explicit-home")
	if err := os.MkdirAll(explicitHome, 0o700); err != nil {
		t.Fatal(err)
	}
	ambientHome := filepath.Join(root, "ambient-home")
	cfg, err := config.Default(explicitHome)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "laptop.example.ts.net"

	t.Setenv("HOME", ambientHome)
	spec, err := resolveServiceBaseSpec(cfg, explicitHome)
	if err != nil {
		t.Fatal(err)
	}
	if spec.DefinitionPath != serviceDefinitionPath(explicitHome) {
		t.Fatalf("definition path = %q, want %q", spec.DefinitionPath, serviceDefinitionPath(explicitHome))
	}
	if strings.Contains(spec.DefinitionPath, ambientHome) {
		t.Fatalf("definition path reread ambient HOME: %q", spec.DefinitionPath)
	}
}

func TestRunServiceBaseSpecUsesXDGConfigHomeForDefinitionPathOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-only definition path")
	}

	root := t.TempDir()
	home := filepath.Join(root, "explicit-home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	xdgConfigHome := filepath.Join(root, "xdg-config")
	t.Setenv("XDG_CONFIG_HOME", xdgConfigHome)
	spec, err := resolveServiceBaseSpec(cfg, home)
	if err != nil {
		t.Fatalf("resolveServiceSpec returned error: %v", err)
	}
	expected := serviceDefinitionPathForConfigHome(xdgConfigHome)
	if spec.DefinitionPath != expected {
		t.Fatalf("definition path = %q, want %q", spec.DefinitionPath, expected)
	}
}

func writeExecutable(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func newManagedServiceSpec(t *testing.T) serviceSpec {
	t.Helper()

	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = filepath.Join(home, "state-v2")
	cfg.Service = &config.ServiceConfig{TailnetHostname: "derby-test", OwnerLogin: "user@example.com", AuthKeyFile: filepath.Join(home, "key"), TSNetStateDir: filepath.Join(home, "node"), PooSocket: stubPooSocket(t), PooSettings: filepath.Join(home, "settings.json")}
	if err := os.WriteFile(cfg.Service.AuthKeyFile, []byte("tskey-auth-fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec, err := resolveServiceBaseSpec(cfg, home)
	if err != nil {
		t.Fatal(err)
	}
	spec.DefinitionPath = serviceDefinitionPathForConfigHome(home)
	return spec
}
