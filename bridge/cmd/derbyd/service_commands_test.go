package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/config"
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

func TestEvaluateServeStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		raw        string
		configured bool
		safe       bool
		detail     string
	}{
		{name: "exact legacy derby mapping", raw: `{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`, configured: true, safe: true, detail: "tailscale serve targets Derby loopback"},
		{name: "exact current derby mapping", raw: `{"TCP":{"443":{"HTTPS":true}},"Web":{"laptop.example.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:47821"}}}}}`, configured: true, safe: true, detail: "tailscale serve targets Derby loopback"},
		{name: "forward identity caps rejected", raw: `{"accept_app_caps":["identity"]}`, configured: false, safe: false, detail: "tailscale serve exposes forwarding or identity capabilities"},
		{name: "nested forward identity rejected", raw: `{"TCP":{"443":{"Target":"http://127.0.0.1:47821","ForwardIdentity":true}}}`, configured: false, safe: false, detail: "tailscale serve exposes forwarding or identity capabilities"},
		{name: "funnel rejected", raw: `{"TCP":{"443":{"HTTPS":true}},"Web":{"laptop.example.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:47821"}}}},"AllowFunnel":{"laptop.example.ts.net:443":true}}`, configured: false, safe: true, detail: "tailscale serve has unexpected funnel configuration"},
		{name: "extra tcp mapping rejected", raw: `{"TCP":{"443":{"Target":"http://127.0.0.1:47821"},"8443":{"Target":"http://127.0.0.1:47821"}}}`, configured: false, safe: true, detail: "tailscale serve has unexpected TCP mappings"},
		{name: "unknown current-shape top-level key rejected", raw: `{"TCP":{"443":{"HTTPS":true}},"Web":{"laptop.example.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:47821"}}}},"Cache":{}}`, configured: false, safe: true, detail: "tailscale serve has unexpected top-level mappings"},
		{name: "wrong target rejected", raw: `{"TCP":{"443":{"Target":"http://127.0.0.1:49000"}}}`, configured: false, safe: true, detail: "tailscale serve targets an unexpected loopback endpoint"},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			status, err := evaluateServeStatus([]byte(tc.raw), "127.0.0.1:47821")
			if err != nil {
				t.Fatalf("evaluateServeStatus returned error: %v", err)
			}
			if status.Configured != tc.configured || status.ForwardIdentitySafe != tc.safe || status.Detail != tc.detail {
				t.Fatalf("status=%+v", status)
			}
		})
	}
}

func TestEvaluateServeStatusRejectsUnexpectedTailnetHostname(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"TCP":{"443":{"HTTPS":true}},"Web":{"other.example.ts.net:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:47821"}}}}}`)
	status, err := evaluateServeStatus(raw, config.DefaultBindAddr, "laptop.example.ts.net")
	if err != nil {
		t.Fatal(err)
	}
	if status.Configured || !strings.Contains(status.Detail, "hostname") {
		t.Fatalf("status=%+v", status)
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

func TestUninstallServiceStopsManagerBeforeClearingManagedServe(t *testing.T) {
	spec := newManagedServiceSpec(t)
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spec.DefinitionPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec.DefinitionPath, definition, 0o600); err != nil {
		t.Fatal(err)
	}
	previousResolveFixed := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previousResolveFixed }()

	installed := true
	managerRemoved := false
	serveReset := false
	_, err = uninstallService(context.Background(), fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if len(args) == 3 && args[0] == "serve" && args[1] == "status" && args[2] == "--json" {
			if serveReset {
				return []byte(`{}`), nil, nil
			}
			return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
		}
		if len(args) == 2 && args[0] == "serve" && args[1] == "reset" {
			if !managerRemoved {
				t.Fatal("tailscale Serve was cleared before manager teardown")
			}
			serveReset = true
			return nil, nil, nil
		}
		if len(args) >= 1 && args[0] == "show-user" {
			return []byte("yes\n"), nil, nil
		}
		if len(args) >= 2 && args[0] == "--user" && args[1] == "show" {
			if installed {
				return []byte("LoadState=loaded\nUnitFileState=enabled\nActiveState=active\nFragmentPath=" + spec.DefinitionPath + "\n"), nil, nil
			}
			return []byte("LoadState=not-found\nUnitFileState=not-found\nActiveState=inactive\nFragmentPath=\n"), nil, nil
		}
		if len(args) >= 3 && args[0] == "--user" && args[1] == "disable" && args[2] == "--now" {
			installed = false
			managerRemoved = true
			return nil, nil, nil
		}
		if len(args) >= 2 && args[0] == "print" && strings.Contains(args[1], serviceName()) {
			if !installed {
				return nil, []byte("Could not find service"), errors.New("missing")
			}
			return []byte("service = {\n\tpath = " + spec.DefinitionPath + "\n\ttype = LaunchAgent\n\tprogram = " + spec.ManagedBinary + "\n}\n"), nil, nil
		}
		if len(args) >= 2 && args[0] == "print" {
			return []byte("gui/501 = {\n\ttype = login\n}\n"), nil, nil
		}
		if len(args) >= 1 && args[0] == "bootout" {
			installed = false
			managerRemoved = true
			return nil, nil, nil
		}
		return nil, nil, nil
	}}, spec)
	if err != nil {
		t.Fatalf("uninstallService returned error: %v", err)
	}
	if !managerRemoved || !serveReset {
		t.Fatalf("managerRemoved=%t serveReset=%t runtime=%s", managerRemoved, serveReset, runtime.GOOS)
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

func TestResolveServiceSpecRejectsRelativeConfiguredExecutable(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(cwd) }()

	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	relativeAvenor := filepath.Join("bin", "avenor")
	relativeOpenCode := filepath.Join("bin", "opencode")
	writeExecutable(t, filepath.Join(root, relativeAvenor))
	writeExecutable(t, filepath.Join(root, relativeOpenCode))

	_, err = resolveServiceSpec(cfg, home, func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return relativeAvenor, true
		case "DERBY_OPENCODE_BINARY":
			return relativeOpenCode, true
		default:
			return "", false
		}
	})
	if err == nil || !strings.Contains(err.Error(), "path must be absolute") {
		t.Fatalf("err=%v", err)
	}
}

func TestResolveServiceSpecRejectsOpenCodeNameUnavailableToAvenor(t *testing.T) {
	t.Parallel()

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
	opencode := writeExecutable(t, filepath.Join(t.TempDir(), "opencode-real"))
	_, err = resolveServiceSpec(cfg, home, func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	})
	if err == nil || !strings.Contains(err.Error(), "must name an opencode executable") {
		t.Fatalf("err=%v", err)
	}
}

func TestServiceRuntimeSearchPathMakesOpenCodeAvailableToAvenor(t *testing.T) {
	t.Parallel()

	spec := serviceSpec{AvenorBinary: "/opt/derby/avenor/avenor", OpenCodeBinary: "/opt/derby/opencode/opencode"}
	path, err := serviceRuntimeSearchPath(spec)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/opt/derby/opencode:/opt/derby/avenor:/usr/bin:/bin" {
		t.Fatalf("path=%q", path)
	}
}

func TestResolveServiceSpecRejectsSymlinkedConfiguredExecutable(t *testing.T) {
	t.Parallel()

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
	link := filepath.Join(t.TempDir(), "opencode-link")
	if err := os.Symlink(writeExecutable(t, filepath.Join(t.TempDir(), "opencode")), link); err != nil {
		t.Fatal(err)
	}
	_, err = resolveServiceSpec(cfg, home, func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return link, true
		default:
			return "", false
		}
	})
	if err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("err=%v", err)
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
	cfgAvenor := writeExecutable(t, filepath.Join(root, "avenor"))
	cfgOpenCode := writeExecutable(t, filepath.Join(root, "opencode"))
	spec, err := resolveServiceSpec(cfg, home, func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return cfgAvenor, true
		case "DERBY_OPENCODE_BINARY":
			return cfgOpenCode, true
		default:
			return "", false
		}
	})
	if err != nil {
		t.Fatalf("resolveServiceSpec returned error: %v", err)
	}
	expected := serviceDefinitionPathForConfigHome(xdgConfigHome)
	if spec.DefinitionPath != expected {
		t.Fatalf("definition path = %q, want %q", spec.DefinitionPath, expected)
	}
}

func TestRunServiceUninstallFailsClosedWithoutRuntimeExecutables(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	avenor := writeExecutable(t, filepath.Join(root, "avenor"))
	opencode := writeExecutable(t, filepath.Join(root, "opencode"))
	spec, err := resolveServiceSpec(cfg, home, func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	})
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

	missingAvenor := filepath.Join(root, "missing-avenor")
	missingOpenCode := filepath.Join(root, "missing-opencode")
	calls := 0
	var stdout, stderr bytes.Buffer
	code := runServiceWithRunner(context.Background(), cfg, home, []string{"uninstall"}, &stdout, &stderr, func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return missingAvenor, true
		case "DERBY_OPENCODE_BINARY":
			return missingOpenCode, true
		default:
			return "", false
		}
	}, fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		calls++
		return nil, nil, nil
	}})
	if code == 0 {
		t.Fatalf("expected uninstall failure stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
	if calls != 0 {
		t.Fatalf("manager calls=%d", calls)
	}
	data, readErr := os.ReadFile(spec.DefinitionPath)
	if readErr != nil || string(data) != string(definition) {
		t.Fatalf("definition readErr=%v data=%q", readErr, string(data))
	}
}

func TestServeTransactionRollsBackUnsafePostcondition(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	statusCalls := 0
	resetCalled := false
	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if len(args) == 3 && args[0] == "serve" && args[1] == "status" && args[2] == "--json" {
			statusCalls++
			switch statusCalls {
			case 1:
				return []byte(`{}`), nil, nil
			case 2:
				return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821","ForwardIdentity":true}}}`), nil, nil
			default:
				return []byte(`{}`), nil, nil
			}
		}
		if len(args) == 4 && args[0] == "serve" && args[1] == "--bg" && args[2] == "--yes" && args[3] == "127.0.0.1:47821" {
			return nil, nil, nil
		}
		if len(args) == 2 && args[0] == "serve" && args[1] == "reset" {
			resetCalled = true
			return nil, nil, nil
		}
		return nil, nil, nil
	}}
	txn, err := beginServeTransaction(context.Background(), runner, serviceSpec{BindAddr: config.DefaultBindAddr})
	if err != nil {
		t.Fatalf("beginServeTransaction returned error: %v", err)
	}
	_, err = txn.ensureConfigured(context.Background(), runner)
	if err == nil || !strings.Contains(err.Error(), "postcondition failed") {
		t.Fatalf("err=%v", err)
	}
	if !resetCalled {
		t.Fatal("expected tailscale serve reset")
	}
}

func TestClearManagedServeRemovesExactDerbyMapping(t *testing.T) {
	t.Parallel()

	statusCalls := 0
	resetCalled := false
	err := clearManagedServe(context.Background(), fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if len(args) == 3 && args[0] == "serve" && args[1] == "status" && args[2] == "--json" {
			statusCalls++
			if statusCalls == 1 {
				return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:47821"}}}`), nil, nil
			}
			return []byte(`{}`), nil, nil
		}
		if len(args) == 2 && args[0] == "serve" && args[1] == "reset" {
			resetCalled = true
			return nil, nil, nil
		}
		return nil, nil, nil
	}}, "/usr/local/bin/tailscale", config.DefaultBindAddr)
	if err != nil {
		t.Fatalf("clearManagedServe returned error: %v", err)
	}
	if !resetCalled {
		t.Fatal("expected tailscale serve reset")
	}
}

func TestRejectUnexpectedServeStateFailsClosed(t *testing.T) {
	t.Parallel()

	err := rejectUnexpectedServeState(context.Background(), fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		return []byte(`{"TCP":{"443":{"Target":"http://127.0.0.1:49000"}}}`), nil, nil
	}}, "/usr/local/bin/tailscale", config.DefaultBindAddr)
	if err == nil || !strings.Contains(err.Error(), "drift") {
		t.Fatalf("err=%v", err)
	}
}

func min(left, right int) int {
	if left < right {
		return left
	}
	return right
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
	cfg.Network.TailnetHostname = "laptop.example.ts.net"
	avenor := writeExecutable(t, filepath.Join(root, "avenor"))
	opencode := writeExecutable(t, filepath.Join(root, "opencode"))
	spec, err := resolveServiceSpec(cfg, home, func(key string) (string, bool) {
		switch key {
		case "DERBY_AVENOR_BINARY":
			return avenor, true
		case "DERBY_OPENCODE_BINARY":
			return opencode, true
		default:
			return "", false
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return spec
}
