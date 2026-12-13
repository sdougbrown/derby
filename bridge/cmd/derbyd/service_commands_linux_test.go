//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/config"
)

func TestRunServiceInstallFailureDisablesSystemdUnit(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Network.TailnetHostname = "host-b.example.ts.net"
	binary := writeExecutable(t, filepath.Join(t.TempDir(), "derbyd"))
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
	loaded, enabled, active := false, false, false
	disableCalled := false
	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if path == loginctlPath {
			return []byte("yes\n"), nil, nil
		}
		if path == systemctlPath {
			if len(args) >= 2 && args[1] == "daemon-reload" {
				_, statErr := os.Lstat(spec.DefinitionPath)
				loaded = statErr == nil
				return nil, nil, nil
			}
			if len(args) >= 3 && args[1] == "enable" && args[2] == "--now" {
				loaded, enabled, active = true, true, true
				return nil, nil, nil
			}
			if len(args) >= 3 && args[1] == "disable" && args[2] == "--now" {
				disableCalled = true
				enabled, active = false, false
				return nil, nil, nil
			}
			if len(args) >= 2 && args[1] == "show" {
				if !loaded {
					return []byte("LoadState=not-found\nUnitFileState=not-found\nActiveState=inactive\nFragmentPath=\n"), nil, nil
				}
				return []byte("LoadState=loaded\nUnitFileState=" + map[bool]string{true: "enabled", false: "disabled"}[enabled] + "\nActiveState=" + map[bool]string{true: "active", false: "inactive"}[active] + "\nFragmentPath=" + spec.DefinitionPath + "\n"), nil, nil
			}
		}
		if path == ssPath {
			if active {
				return []byte("LISTEN 0 4096 127.0.0.1:47821 *:* users:((\"derbyd\",pid=1,fd=3))\n"), nil, nil
			}
			return nil, nil, nil
		}
		if len(args) == 3 && args[0] == "serve" && args[1] == "status" {
			return []byte(`{}`), nil, nil
		}
		if len(args) == 4 && args[0] == "serve" && args[1] == "--bg" {
			return nil, []byte("denied"), errors.New("denied")
		}
		return nil, nil, nil
	}}
	var stdout, stderr bytes.Buffer
	code := runServiceWithRunner(context.Background(), cfg, home, []string{"install", "--binary", binary}, &stdout, &stderr, lookup, runner)
	if code == 0 || !disableCalled || loaded || enabled || active {
		t.Fatalf("code=%d disabled=%t loaded=%t enabled=%t active=%t stdout=%s stderr=%s", code, disableCalled, loaded, enabled, active, stdout.String(), stderr.String())
	}
	for _, path := range []string{spec.ManagedBinary, spec.ManagedConfig, spec.DefinitionPath} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("managed path remains after failed install: %s err=%v", path, err)
		}
	}
}

func TestActivateManagedServiceUsesSystemdUserEnableNow(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	calls := []string{}
	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		calls = append(calls, path+" "+strings.Join(args, " "))
		if path == loginctlPath {
			return []byte("yes\n"), nil, nil
		}
		return nil, nil, nil
	}}
	if err := activateManagedService(context.Background(), runner, serviceSpec{Name: serviceName()}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, "systemctl --user daemon-reload") || !strings.Contains(joined, "systemctl --user enable --now derby.service") {
		t.Fatalf("calls:\n%s", joined)
	}
}

func TestStopAndUninstallManagedServiceVerifySystemdState(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	active := true
	enabled := true
	spec := serviceSpec{Name: serviceName(), DefinitionPath: "/tmp/derby.service"}
	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if path == loginctlPath {
			return []byte("yes\n"), nil, nil
		}
		if len(args) >= 2 && args[1] == "stop" {
			active = false
			return nil, nil, nil
		}
		if len(args) >= 3 && args[1] == "disable" && args[2] == "--now" {
			active = false
			enabled = false
			return nil, nil, nil
		}
		if len(args) >= 2 && args[1] == "show" {
			return []byte("LoadState=loaded\nUnitFileState=" + map[bool]string{true: "enabled", false: "disabled"}[enabled] + "\nActiveState=" + map[bool]string{true: "active", false: "inactive"}[active] + "\nFragmentPath=/tmp/derby.service\n"), nil, nil
		}
		return nil, nil, nil
	}}
	wasInstalled, err := stopManagedService(context.Background(), runner, spec)
	if err != nil || !wasInstalled || active {
		t.Fatalf("stop installed=%t active=%t err=%v", wasInstalled, active, err)
	}
	active = true
	if err := uninstallManagedService(context.Background(), runner, spec); err != nil || active || enabled {
		t.Fatalf("uninstall active=%t enabled=%t err=%v", active, enabled, err)
	}
}

func TestInspectManagerStateRequiresLoadedEnabledActiveUnit(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	check, err := inspectManagerState(context.Background(), fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if len(args) >= 4 && args[0] == "show-user" {
			return []byte("yes\n"), nil, nil
		}
		if len(args) >= 3 && args[1] == "show" {
			return []byte("LoadState=loaded\nUnitFileState=enabled\nActiveState=inactive\nFragmentPath=/tmp/derby.service\n"), nil, nil
		}
		return nil, nil, nil
	}}, serviceSpec{Name: serviceName(), DefinitionPath: "/tmp/derby.service"})
	if err != nil {
		t.Fatalf("inspectManagerState returned error: %v", err)
	}
	if check.Healthy {
		t.Fatalf("expected inactive unit to be unhealthy: %+v", check)
	}
	if !strings.Contains(check.Detail, "ActiveState=inactive") || !strings.Contains(check.Detail, "UnitFileState=enabled") {
		t.Fatalf("detail=%q", check.Detail)
	}
}

func TestParseLinuxSSRejectsNonLoopback(t *testing.T) {
	t.Parallel()

	check := parseLinuxSS("LISTEN 0 4096 0.0.0.0:47821 *:* users:((\"derbyd\",pid=1,fd=3))\n", "127.0.0.1:47821")
	if check.Healthy {
		t.Fatalf("expected non-loopback listener rejection: %+v", check)
	}
}

func TestParseLinuxSSRejectsNonDerbyListener(t *testing.T) {
	t.Parallel()

	check := parseLinuxSS("LISTEN 0 4096 127.0.0.1:47821 *:* users:((\"python\",pid=1,fd=3))\n", "127.0.0.1:47821")
	if check.Healthy {
		t.Fatalf("expected non-Derby listener rejection: %+v", check)
	}
}

func TestParseLinuxSSRejectsMixedListenerProcesses(t *testing.T) {
	t.Parallel()

	check := parseLinuxSS("LISTEN 0 4096 127.0.0.1:47821 *:* users:((\"derbyd\",pid=1,fd=3),(\"python\",pid=2,fd=4))\n", "127.0.0.1:47821")
	if check.Healthy || !strings.Contains(check.Detail, "python") {
		t.Fatalf("expected mixed-process listener rejection: %+v", check)
	}
}

func TestUninstallManagedServiceAllowsAbsentSystemdUnit(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if path == loginctlPath {
			return []byte("yes\n"), nil, nil
		}
		if len(args) >= 2 && args[1] == "show" {
			return []byte("LoadState=not-found\nUnitFileState=not-found\n"), nil, nil
		}
		if len(args) >= 2 && args[1] == "daemon-reload" {
			return nil, nil, nil
		}
		return nil, nil, errors.New("unexpected call")
	}}
	if err := uninstallManagedService(context.Background(), runner, serviceSpec{Name: serviceName()}); err != nil {
		t.Fatalf("uninstallManagedService returned error: %v", err)
	}
}

func TestUninstallManagedServiceFailsClosedOnSystemdErrors(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		if path == loginctlPath {
			return []byte("yes\n"), nil, nil
		}
		if len(args) >= 2 && args[1] == "show" {
			return nil, []byte("boom"), errors.New("boom")
		}
		return nil, nil, nil
	}}
	err := uninstallManagedService(context.Background(), runner, serviceSpec{Name: serviceName()})
	if err == nil || !strings.Contains(err.Error(), "show") {
		t.Fatalf("err=%v", err)
	}
}
