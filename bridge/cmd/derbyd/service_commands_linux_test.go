//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRunServiceInstallFailureDisablesSystemdUnit(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	spec := newManagedServiceSpec(t)
	binary := writeExecutable(t, filepath.Join(t.TempDir(), "derbyd"))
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
				loaded, enabled, active = true, true, false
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
		if args[0] == "version" {
			return []byte(`{"has_peer_api_server":false}`), nil, nil
		}
		t.Fatalf("unexpected command: %s %v", path, args)
		return nil, nil, nil
	}}
	var stdout, stderr bytes.Buffer
	code := runServiceCommand(context.Background(), spec, []string{"install", "--binary", binary}, &stdout, &stderr, runner)
	if code == 0 || !disableCalled || loaded || enabled || active {
		t.Fatalf("code=%d disabled=%t loaded=%t enabled=%t active=%t stdout=%s stderr=%s", code, disableCalled, loaded, enabled, active, stdout.String(), stderr.String())
	}
	for _, path := range []string{spec.ManagedBinary, spec.ManagedConfig, spec.DefinitionPath} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("managed path remains after failed install: %s err=%v", path, err)
		}
	}
}

func TestV2ServiceLifecycle(t *testing.T) {
	testServiceLifecycle(t, newManagedServiceSpec)
}

func TestLocalServiceLifecycle(t *testing.T) {
	testServiceLifecycle(t, localServiceSpec)
}

func testServiceLifecycle(t *testing.T, makeSpec func(*testing.T) serviceSpec) {
	for _, scenario := range []string{"peer-api", "rollback", "failed-rollback", "side-by-side", "unhealthy-check"} {
		t.Run(scenario, func(t *testing.T) {
			spec := makeSpec(t)
			local := spec.localSocket() != ""
			var server *http.Server
			var unhealthy atomic.Bool
			status := func(start int) int {
				if unhealthy.Load() {
					return 503
				}
				if start >= 2 && (scenario == "failed-rollback" || (scenario == "rollback" && start == 2)) {
					return 403
				}
				return 204
			}
			binary := writeExecutable(t, filepath.Join(spec.Home, "release"))
			legacy := writeExecutable(t, filepath.Join(spec.Config.Roots.ConfigRoot, "service", "derbyd"))
			legacyUnit := writeExecutable(t, filepath.Join(filepath.Dir(spec.DefinitionPath), "derby.service"))
			starts := 0
			active := false
			peerAPI := scenario == "peer-api"
			runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
				switch path {
				case loginctlPath:
					if local {
						t.Fatal("checked linger for local service")
					}
					return []byte("yes"), nil, nil
				case systemctlPath:
					if args[0] != "--user" || (args[1] != "daemon-reload" && !strings.Contains(strings.Join(args, " "), "derby-v2.service")) {
						t.Fatalf("wrong unit: %v", args)
					}
					switch args[1] {
					case "show":
						if _, err := os.Stat(spec.DefinitionPath); os.IsNotExist(err) {
							return []byte("LoadState=not-found\n"), nil, nil
						}
						state := "inactive"
						if active {
							state = "active"
						}
						enabled := "enabled"
						if !active {
							enabled = "disabled"
						}
						return []byte("LoadState=loaded\nUnitFileState=" + enabled + "\nActiveState=" + state + "\nFragmentPath=" + spec.DefinitionPath + "\n"), nil, nil
					case "enable", "restart":
						if active && args[1] == "enable" {
							t.Fatal("updated or rolled back without stopping")
						}
						active = true
						starts++
						if local {
							if server != nil {
								_ = server.Close()
							}
							entry, err := openLocal(spec.localSocket(), spec.Config.Roots.StateRoot, "test", io.Discard)
							if err != nil {
								t.Fatal(err)
							}
							start := starts
							server = &http.Server{ConnContext: entry.connContext, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
								if r.Method != "GET" || r.URL.Path != "/health" || !entry.owner.IsOwner(r.Context(), r) {
									t.Errorf("invalid health request: %v", r)
								}
								w.WriteHeader(status(start))
							})}
							t.Cleanup(func() { _ = server.Close() })
							go server.Serve(entry.Listener)
						}
					case "stop", "disable":
						if server != nil {
							_ = server.Close()
						}
						active = false
					case "daemon-reload":
					default:
						t.Fatalf("unexpected systemctl %v", args)
					}
					return nil, nil, nil
				default:
					if len(args) != 1 || args[0] != "version" || path == binary {
						t.Fatalf("unexpected command %s %v", path, args)
					}
					if peerAPI {
						return []byte(`{"has_peer_api_server":true}`), nil, nil
					}
					return []byte(`{"has_peer_api_server":false}`), nil, nil
				}
			}}
			if !local {
				stubHealth(t, spec, func() int { return status(starts) })
			}
			call := func(want int, args ...string) string {
				t.Helper()
				var stdout, stderr bytes.Buffer
				if code := runServiceCommand(t.Context(), spec, args, &stdout, &stderr, runner); code != want {
					t.Fatalf("%v code=%d %s %s", args, code, &stdout, &stderr)
				}
				if local && want == 0 && args[0] != "uninstall" {
					var result serviceOperationResult
					if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
						t.Fatal(err)
					}
					c := result.Checks
					if c == nil || !c.DefinitionMatches || !c.Manager.Healthy || !c.Healthy || c.HTTPStatus != 204 || c.Endpoint != "unix:"+spec.localSocket() {
						t.Fatal(stdout.String())
					}
				}
				return stderr.String()
			}
			if peerAPI {
				if msg := call(1, "install", "--binary", binary); !strings.Contains(msg, "ts_omit_peerapiserver") || starts != 0 {
					t.Fatal(msg)
				}
				peerAPI = false
			}
			if msg := call(0, "install", "--binary", binary); strings.Contains(msg, "loginctl enable-linger") == local || (local && !strings.Contains(msg, "unix:"+spec.localSocket())) {
				t.Fatal(msg)
			}
			read := func(path string) string {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			oldBinary, oldConfig := read(spec.ManagedBinary), read(spec.ManagedConfig)
			if err := os.WriteFile(binary, []byte("replacement"), 0700); err != nil {
				t.Fatal(err)
			}
			spec.Config.Sessions.Profile = "interactive"
			switch scenario {
			case "peer-api":
				peerAPI = true
				if msg := call(1, "update", "--binary", binary); !strings.Contains(msg, "ts_omit_peerapiserver") || !active || starts != 1 {
					t.Fatal(msg)
				}
			case "rollback", "failed-rollback":
				msg := call(1, "update", "--binary", binary)
				failed := scenario == "failed-rollback"
				if starts != 3 || active == failed || !strings.Contains(msg, "HTTP 403") || strings.Contains(msg, "ROLLBACK FAILED") != failed {
					t.Fatalf("starts=%d active=%t error=%s", starts, active, msg)
				}
				if read(spec.ManagedBinary) != oldBinary || read(spec.ManagedConfig) != oldConfig {
					t.Fatal("bundle not restored")
				}
			case "side-by-side":
				call(0, "update", "--binary", binary)
				if read(spec.RollbackBinary) != oldBinary || read(spec.RollbackConfig) != oldConfig || read(spec.ManagedBinary) != "replacement" || !strings.Contains(read(spec.ManagedConfig), "interactive") {
					t.Fatal("update did not preserve both releases")
				}
				call(0, "restart")
				call(0, "check")
			case "unhealthy-check":
				call(0, "check")
				unhealthy.Store(true)
				var stdout, stderr bytes.Buffer
				if code := runServiceCommand(t.Context(), spec, []string{"check"}, &stdout, &stderr, runner); code != 1 {
					t.Fatalf("unhealthy check exited %d", code)
				}
				if msg := stdout.String() + stderr.String(); !strings.Contains(msg, "503") {
					t.Fatalf("unhealthy check did not name the status: %s", msg)
				}
				unhealthy.Store(false)
			}
			call(0, "uninstall")
			if active || read(legacy) != oldBinary || read(legacyUnit) != oldBinary {
				t.Fatal("uninstall left v2 running or changed v1")
			}
		})
	}
}

func TestUpdateRepairsCompleteUnloadedService(t *testing.T) {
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
	loaded, enabled, active := false, false, false
	runner := fakeRunner{run: func(path string, args []string) ([]byte, []byte, error) {
		switch path {
		case loginctlPath:
			return []byte("yes\n"), nil, nil
		case systemctlPath:
			if len(args) < 2 || args[0] != "--user" {
				t.Fatalf("unexpected systemctl %v", args)
			}
			switch args[1] {
			case "daemon-reload":
				_, statErr := os.Lstat(spec.DefinitionPath)
				loaded = statErr == nil
			case "enable":
				enabled, active = true, true
			case "show":
				state := "not-found"
				if loaded {
					state = "loaded"
				}
				unit := "not-found"
				if enabled {
					unit = "enabled"
				}
				activeState := "inactive"
				if active {
					activeState = "active"
				}
				return []byte("LoadState=" + state + "\nUnitFileState=" + unit + "\nActiveState=" + activeState + "\nFragmentPath=" + spec.DefinitionPath + "\n"), nil, nil
			default:
				t.Fatalf("unexpected systemctl %v", args)
			}
			return nil, nil, nil
		default:
			if len(args) == 1 && args[0] == "version" {
				return []byte(`{"has_peer_api_server":false}`), nil, nil
			}
			t.Fatalf("unexpected command %s %v", path, args)
			return nil, nil, nil
		}
	}}
	result, err := installOrUpdateService(context.Background(), runner, spec, binary, true)
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if result.Operation != "update" || result.Checks == nil || !result.Checks.Healthy || !loaded || !enabled || !active {
		t.Fatalf("result=%+v loaded=%t enabled=%t active=%t", result, loaded, enabled, active)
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
	if !strings.Contains(joined, "systemctl --user daemon-reload") || !strings.Contains(joined, "systemctl --user enable --now derby-v2.service") {
		t.Fatalf("calls:\n%s", joined)
	}
}

func TestStopAndUninstallManagedServiceVerifySystemdState(t *testing.T) {
	previous := resolveFixedServiceCommand
	resolveFixedServiceCommand = func(candidates []string) (string, error) { return candidates[0], nil }
	defer func() { resolveFixedServiceCommand = previous }()

	active := true
	enabled := true
	spec := serviceSpec{Name: serviceName(), DefinitionPath: "/tmp/derby-v2.service"}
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
			return []byte("LoadState=loaded\nUnitFileState=" + map[bool]string{true: "enabled", false: "disabled"}[enabled] + "\nActiveState=" + map[bool]string{true: "active", false: "inactive"}[active] + "\nFragmentPath=/tmp/derby-v2.service\n"), nil, nil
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
			return []byte("LoadState=loaded\nUnitFileState=enabled\nActiveState=inactive\nFragmentPath=/tmp/derby-v2.service\n"), nil, nil
		}
		return nil, nil, nil
	}}, serviceSpec{Name: serviceName(), DefinitionPath: "/tmp/derby-v2.service"})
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
