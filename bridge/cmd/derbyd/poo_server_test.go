package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
)

func stubPooServerAt(t *testing.T, socket string) {
	t.Helper()
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				for {
					line, err := reader.ReadBytes('\n')
					if err != nil {
						return
					}
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					if json.Unmarshal(line, &req) != nil {
						return
					}
					if req.Method != "poo/initialize" {
						continue
					}
					reply, err := json.Marshal(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"protocol_version": 1,
							"build": map[string]any{
								"name":        "poo",
								"version":     pooFixtureVersion,
								"poo_version": pooFixtureVersion,
							},
						},
					})
					if err != nil {
						return
					}
					if _, err := conn.Write(append(reply, '\n')); err != nil {
						return
					}
				}
			}(conn)
		}
	}()
}

func stubPooSocket(t *testing.T) string {
	t.Helper()
	socket := localPath(t)
	stubPooServerAt(t, socket)
	return socket
}

type offlinePooCommandRunner struct{}

func (offlinePooCommandRunner) Output(context.Context, string, ...string) (string, error) {
	return "", errors.New("systemd offline")
}

func (offlinePooCommandRunner) Run(context.Context, string, ...string) error {
	return errors.New("systemd offline")
}

type pooCommandCall struct {
	name string
	args []string
}

type fakePooCommandRunner struct {
	mu       sync.Mutex
	outputFn func(name string, args []string) (string, error)
	runFn    func(name string, args []string) error
	runs     []pooCommandCall
}

func (f *fakePooCommandRunner) Output(_ context.Context, name string, args ...string) (string, error) {
	if f.outputFn == nil {
		return "", errors.New("unexpected output call")
	}
	return f.outputFn(name, args)
}

func (f *fakePooCommandRunner) Run(_ context.Context, name string, args ...string) error {
	f.mu.Lock()
	f.runs = append(f.runs, pooCommandCall{name: name, args: append([]string(nil), args...)})
	f.mu.Unlock()
	if f.runFn == nil {
		return nil
	}
	return f.runFn(name, args)
}

func (f *fakePooCommandRunner) Runs() []pooCommandCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pooCommandCall(nil), f.runs...)
}

func testServeConfig(t *testing.T) config.Config {
	t.Helper()
	root := privateTestRoot(t)
	cfg := readFixtureConfig(t, root)
	cfg.Roots.StateRoot = root
	return cfg
}

func loopbackTestIngress() func(context.Context) (ingress, error) {
	return func(context.Context) (ingress, error) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return ingress{}, err
		}
		return ingress{Listener: ln, owner: acceptOwner{}, url: "http://" + ln.Addr().String(), closeNode: func() error { return nil }}, nil
	}
}

func findPooServerPID(t *testing.T, socket string) int {
	t.Helper()
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pidText, command, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(pidText)
		if err != nil {
			continue
		}
		if strings.Contains(command, "server --listen "+socket) {
			return pid
		}
	}
	t.Fatalf("no poo server process listening on %s", socket)
	return 0
}

func killProcessGroup(t *testing.T, pid int) {
	t.Helper()
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	deadline := time.Now().Add(5 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("process %d still present after kill", pid)
			return
		}
		<-ticker.C
	}
}

func TestAutoSpawnStartsPooServer(t *testing.T) {
	binary := pooFixtureBinary(t)
	cfg := testServeConfig(t)
	socket := localPath(t)
	settings := filepath.Join(t.TempDir(), "poo.json")
	writePooFixtureSettings(t, settings, filepath.Join(t.TempDir(), "sessions"))
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: socket, PooBinary: binary, PooSettings: settings}
	var pidMu sync.Mutex
	pid := 0
	previousChildStarted := pooChildStarted
	pooChildStarted = func(process *os.Process) {
		if process == nil {
			return
		}
		pidMu.Lock()
		pid = process.Pid
		pidMu.Unlock()
		t.Cleanup(func() { killProcessGroup(t, process.Pid) })
	}
	t.Cleanup(func() { pooChildStarted = previousChildStarted })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- serveV2(ctx, cfg, "test", serveOptions{localMode: true, lookupEnv: testEnvLookup(map[string]string{config.PooServerEnv: socket}), listen: func(context.Context) (ingress, error) {
			entry, err := loopbackTestIngress()(context.Background())
			if err == nil {
				ready <- entry.url
			}
			return entry, err
		}}, io.Discard)
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("serve stopped before listening: %v", err)
	case <-ctx.Done():
		t.Fatal("serve never listened")
	}
	pidMu.Lock()
	spawnedPID := pid
	pidMu.Unlock()
	if spawnedPID <= 0 {
		t.Fatal("spawn hook did not capture the poo server process")
	}
	if found := findPooServerPID(t, socket); found != spawnedPID {
		t.Fatalf("listening poo pid = %d, spawned pid = %d", found, spawnedPID)
	}
	pid = spawnedPID
	if info, err := os.Stat(filepath.Join(cfg.Roots.LogRoot, pooServerLogName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("poo log file: %v %v", info, err)
	}
	info, err := pooServerInfo(t.Context(), socket, "test")
	if err != nil || info.version() != pooFixtureVersion {
		t.Fatalf("spawned poo server handshake: %+v %v", info, err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("spawned poo server stopped with derbyd: %v", err)
	}
	if err := pooReachable(t.Context(), socket, "test"); err != nil {
		t.Fatalf("poo server unreachable after derbyd stopped: %v", err)
	}
}

func TestAutoSpawnMissingBinaryRemediation(t *testing.T) {
	cfg := testServeConfig(t)
	socket := localPath(t)
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: socket}
	called := false
	lookupEnv := testEnvLookup(map[string]string{config.PooServerEnv: socket, "PATH": t.TempDir()})
	err := serveV2(t.Context(), cfg, "test", serveOptions{localMode: true, lookupEnv: lookupEnv, listen: func(context.Context) (ingress, error) {
		called = true
		return ingress{}, errors.New("listener must not open")
	}}, io.Discard)
	if called {
		t.Fatal("listener opened without a poo server")
	}
	if err == nil {
		t.Fatal("serve started without a poo binary")
	}
	for _, want := range []string{"poo_binary_missing", "brew install sdougbrown/tap/poo", "mise use -g github:sdougbrown/poo"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
}

func TestAutoSpawnReapsChildOnReadinessFailure(t *testing.T) {
	previous := pooReadyTimeout
	pooReadyTimeout = 500 * time.Millisecond
	t.Cleanup(func() { pooReadyTimeout = previous })

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	script := filepath.Join(dir, "poo")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho $$ > "+pidFile+"\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := testServeConfig(t)
	socket := localPath(t)
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: socket, PooBinary: script}
	called := false
	err := serveV2(t.Context(), cfg, "test", serveOptions{localMode: true, lookupEnv: testEnvLookup(map[string]string{config.PooServerEnv: socket}), listen: func(context.Context) (ingress, error) {
		called = true
		return ingress{}, errors.New("listener must not open")
	}}, io.Discard)
	if called {
		t.Fatal("listener opened after readiness failure")
	}
	if err == nil || !strings.Contains(err.Error(), "poo_server_start_failed") {
		t.Fatalf("serve error = %v", err)
	}
	data, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("read child pid: %v", readErr)
	}
	pid, convErr := strconv.Atoi(strings.TrimSpace(string(data)))
	if convErr != nil {
		t.Fatalf("parse child pid %q: %v", data, convErr)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("unready child %d was not reaped: %v", pid, err)
	}
}

func TestTailnetModeNeverSpawns(t *testing.T) {
	cfg := testServeConfig(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "spawned")
	script := filepath.Join(dir, "poo")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	socket := localPath(t)
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: socket, PooBinary: script}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- serveV2(ctx, cfg, "test", serveOptions{lookupEnv: testEnvLookup(map[string]string{config.PooServerEnv: socket}), listen: func(context.Context) (ingress, error) {
			entry, err := loopbackTestIngress()(context.Background())
			if err == nil {
				ready <- entry.url
			}
			return entry, err
		}}, io.Discard)
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("serve stopped before listening: %v", err)
	case <-ctx.Done():
		t.Fatal("serve never listened")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("tailnet mode spawned poo: %v", err)
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("tailnet mode created a poo socket: %v", err)
	}
}

func TestServiceCheckReportsPooSocket(t *testing.T) {
	previous := inspectServiceManager
	inspectServiceManager = func(context.Context, commandRunner, serviceSpec) (managerCheck, error) {
		return managerCheck{Scope: "test", Healthy: true, Detail: "ok"}, nil
	}
	t.Cleanup(func() { inspectServiceManager = previous })

	makeSpec := func(t *testing.T) serviceSpec {
		t.Helper()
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
		stubHealth(t, spec, func() int { return 204 })
		return spec
	}

	t.Run("healthy", func(t *testing.T) {
		fixture := startPooServerFixture(t)
		spec := makeSpec(t)
		spec.Config.Service.PooSocket = fixture.socket
		result, err := checkService(t.Context(), fakeRunner{}, spec)
		if err != nil {
			t.Fatal(err)
		}
		checks := result.Checks
		if checks == nil || !checks.Healthy || checks.Poo == nil || !checks.Poo.Healthy {
			t.Fatalf("healthy check result: %+v", checks)
		}
		if checks.Poo.Socket != fixture.socket || !checks.Poo.Reachable || !checks.Poo.HandshakeOK || checks.Poo.Version != pooFixtureVersion {
			t.Fatalf("poo check = %+v", checks.Poo)
		}
	})

	t.Run("unreachable_tailnet", func(t *testing.T) {
		spec := makeSpec(t)
		missing := localPath(t)
		spec.Config.Service.PooSocket = missing
		result, err := checkService(t.Context(), fakeRunner{}, spec)
		if err != nil {
			t.Fatal(err)
		}
		checks := result.Checks
		if checks == nil || checks.Healthy || checks.Poo == nil || checks.Poo.Healthy || checks.Poo.Reachable || checks.Poo.HandshakeOK {
			t.Fatalf("unreachable check result: %+v", checks)
		}
		if checks.Poo.Socket != missing || !strings.Contains(checks.Poo.Detail, missing) || !strings.Contains(checks.Detail, missing) {
			t.Fatalf("poo failure does not report socket: %+v", checks)
		}
	})

	t.Run("local_will_auto_spawn", func(t *testing.T) {
		spec := localServiceSpec(t)
		spec.Config.Service.PooSocket = localPath(t)
		spec.Config.Service.PooBinary = writeExecutable(t, filepath.Join(t.TempDir(), "poo"))
		check := pooServiceCheck(t.Context(), spec)
		if !check.Healthy || !strings.Contains(check.Detail, "will auto-spawn") {
			t.Fatalf("local poo check = %+v", check)
		}
	})

	t.Run("local_missing_binary", func(t *testing.T) {
		spec := localServiceSpec(t)
		spec.Config.Service.PooSocket = localPath(t)
		spec.Config.Service.PooBinary = filepath.Join(t.TempDir(), "absent")
		check := pooServiceCheck(t.Context(), spec)
		if check.Healthy || !strings.Contains(check.Detail, "brew install sdougbrown/tap/poo") || !strings.Contains(check.Detail, "mise use -g github:sdougbrown/poo") {
			t.Fatalf("local missing binary check = %+v", check)
		}
	})
}

func TestAutoSpawnUsesSystemdRunWhenAvailable(t *testing.T) {
	for _, state := range []struct {
		name string
		out  string
	}{
		{name: "running", out: "running\n"},
		{name: "degraded", out: "degraded\n"},
	} {
		t.Run(state.name, func(t *testing.T) {
			socket := localPath(t)
			binary := writeExecutable(t, filepath.Join(t.TempDir(), "poo"))
			cfg := testServeConfig(t)
			cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: socket, PooBinary: binary}
			runner := &fakePooCommandRunner{}
			runner.outputFn = func(name string, args []string) (string, error) {
				if name != "systemctl" {
					t.Fatalf("unexpected output command: %s %q", name, args)
				}
				switch {
				case slices.Equal(args, []string{"--user", "is-system-running"}):
					return state.out, nil
				case slices.Equal(args, []string{"--user", "is-active", pooSystemdUnit(socket)}):
					return "active\n", nil
				default:
					t.Fatalf("unexpected systemctl output: %q", args)
					return "", nil
				}
			}
			runner.runFn = func(name string, args []string) error {
				switch name {
				case "systemd-run":
					stubPooServerAt(t, socket)
					return nil
				case "systemctl":
					if !slices.Equal(args, []string{"--user", "stop", pooSystemdUnit(socket)}) {
						t.Fatalf("unexpected stop args: %q", args)
					}
					return nil
				default:
					t.Fatalf("unexpected run command: %s %q", name, args)
					return nil
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			child, err := spawnPooServer(ctx, cfg, socket, "test", "", testEnvLookup(map[string]string{config.PooServerEnv: socket}), runner)
			if err != nil {
				t.Fatalf("spawnPooServer: %v", err)
			}
			if child.unit != pooSystemdUnit(socket) {
				t.Fatalf("child unit = %q, want %q", child.unit, pooSystemdUnit(socket))
			}
			child.stop()
			runs := runner.Runs()
			if len(runs) != 2 {
				t.Fatalf("runs = %+v, want systemd-run and stop", runs)
			}
			unit := pooSystemdUnit(socket)
			wantArgs := append([]string{"--user", "--collect", "--unit", unit, "--", binary}, "server", "--listen", socket)
			if runs[0].name != "systemd-run" || !slices.Equal(runs[0].args, wantArgs) {
				t.Fatalf("systemd-run = %s %q, want systemd-run %q", runs[0].name, runs[0].args, wantArgs)
			}
			if !slices.Equal(runs[1].args, []string{"--user", "stop", unit}) {
				t.Fatalf("stop = %q, want systemctl --user stop %s", runs[1].args, unit)
			}
		})
	}
}

func TestAutoSpawnStopsSystemdUnitOnReadinessFailure(t *testing.T) {
	socket := localPath(t)
	binary := writeExecutable(t, filepath.Join(t.TempDir(), "poo"))
	cfg := testServeConfig(t)
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: socket, PooBinary: binary}
	unit := pooSystemdUnit(socket)
	runner := &fakePooCommandRunner{
		outputFn: func(name string, args []string) (string, error) {
			if name != "systemctl" {
				t.Fatalf("unexpected output command: %s %q", name, args)
			}
			if slices.Equal(args, []string{"--user", "is-system-running"}) {
				return "running\n", nil
			}
			if slices.Equal(args, []string{"--user", "is-active", unit}) {
				return "active\n", nil
			}
			t.Fatalf("unexpected systemctl output: %q", args)
			return "", nil
		},
		runFn: func(name string, args []string) error {
			if name == "systemctl" && slices.Equal(args, []string{"--user", "stop", unit}) {
				return nil
			}
			return nil
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := spawnPooServer(ctx, cfg, socket, "test", "", testEnvLookup(map[string]string{config.PooServerEnv: socket}), runner); err == nil {
		t.Fatal("spawnPooServer succeeded without a listening server")
	}
	runs := runner.Runs()
	if len(runs) < 2 || runs[0].name != "systemd-run" {
		t.Fatalf("runs = %+v, want systemd-run followed by stop", runs)
	}
	if !slices.Equal(runs[1].args, []string{"--user", "stop", unit}) {
		t.Fatalf("readiness failure stop = %s %q, want systemctl --user stop %s", runs[1].name, runs[1].args, unit)
	}
}

func brokenPooSocket(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	socket := localPath(t)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				handle(conn)
			}(conn)
		}
	}()
	return socket
}

func TestServiceCheckReachableButBrokenIsUnhealthy(t *testing.T) {
	t.Run("handshake_failure", func(t *testing.T) {
		socket := brokenPooSocket(t, func(net.Conn) {})
		spec := localServiceSpec(t)
		spec.Config.Service.PooSocket = socket
		spec.Config.Service.PooBinary = writeExecutable(t, filepath.Join(t.TempDir(), "poo"))
		check := pooServiceCheck(t.Context(), spec)
		if check.Healthy || check.Reachable || check.HandshakeOK {
			t.Fatalf("broken poo check = %+v, want unhealthy", check)
		}
		if check.Socket != socket || !strings.Contains(check.Detail, socket) {
			t.Fatalf("broken poo detail = %+v, want socket %s", check, socket)
		}
	})

	t.Run("handshake_timeout", func(t *testing.T) {
		socket := brokenPooSocket(t, func(conn net.Conn) { _, _ = io.Copy(io.Discard, conn) })
		spec := localServiceSpec(t)
		spec.Config.Service.PooSocket = socket
		spec.Config.Service.PooBinary = writeExecutable(t, filepath.Join(t.TempDir(), "poo"))
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		check := pooServiceCheck(ctx, spec)
		if check.Healthy || check.Reachable || check.HandshakeOK {
			t.Fatalf("timed out poo check = %+v, want unhealthy", check)
		}
		if check.Socket != socket || !strings.Contains(check.Detail, socket) {
			t.Fatalf("timed out poo detail = %+v, want socket %s", check, socket)
		}
	})
}

func TestServiceCheckIgnoresShellPooServer(t *testing.T) {
	t.Run("healthy_shell_does_not_mask_missing_service_socket", func(t *testing.T) {
		shellSocket := stubPooSocket(t)
		t.Setenv(config.PooServerEnv, shellSocket)
		spec := newManagedServiceSpec(t)
		spec.Home = shortTempDir(t)
		spec.Config.Service.PooSocket = ""
		want := filepath.Join(spec.Home, ".local", "state", "poo", "server.sock")
		check := pooServiceCheck(t.Context(), spec)
		if check.Healthy || check.Reachable || check.Socket != want || !strings.Contains(check.Detail, want) {
			t.Fatalf("poo check = %+v, want unhealthy socket %s (shell %s ignored)", check, want, shellSocket)
		}
	})

	t.Run("missing_shell_does_not_mask_healthy_service_socket", func(t *testing.T) {
		shellMissing := localPath(t)
		t.Setenv(config.PooServerEnv, shellMissing)
		spec := newManagedServiceSpec(t)
		serviceSocket := spec.Config.Service.PooSocket
		check := pooServiceCheck(t.Context(), spec)
		if !check.Healthy || !check.Reachable || check.Socket != serviceSocket {
			t.Fatalf("poo check = %+v, want healthy service socket %s (shell %s ignored)", check, serviceSocket, shellMissing)
		}
	})

	t.Run("default_resolves_against_service_home", func(t *testing.T) {
		shellSocket := localPath(t)
		t.Setenv(config.PooServerEnv, shellSocket)
		spec := newManagedServiceSpec(t)
		spec.Home = shortTempDir(t)
		spec.Config.Service.PooSocket = ""
		check := pooServiceCheck(t.Context(), spec)
		want := filepath.Join(spec.Home, ".local", "state", "poo", "server.sock")
		if check.Socket != want || !strings.Contains(check.Detail, want) || strings.Contains(check.Detail, shellSocket) {
			t.Fatalf("poo check = %+v, want socket %s (shell %s ignored)", check, want, shellSocket)
		}
	})
}

func TestAutoSpawnPrefersServiceSettings(t *testing.T) {
	for _, tc := range []struct {
		name      string
		serviceOn bool
	}{
		{name: "config_wins", serviceOn: true},
		{name: "cli_when_config_empty", serviceOn: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settingsDir := t.TempDir()
			serviceSettings := filepath.Join(settingsDir, "service-settings.json")
			cliSettings := filepath.Join(settingsDir, "cli-settings.json")
			service := ""
			if tc.serviceOn {
				service = serviceSettings
			}
			wantSettings := cliSettings
			if tc.serviceOn {
				wantSettings = serviceSettings
			}
			socket := localPath(t)
			binary := writeExecutable(t, filepath.Join(t.TempDir(), "poo"))
			cfg := testServeConfig(t)
			cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: socket, PooBinary: binary, PooSettings: service}
			var captured []string
			runner := &fakePooCommandRunner{}
			runner.outputFn = func(name string, args []string) (string, error) {
				switch {
				case name == "systemctl" && slices.Equal(args, []string{"--user", "is-system-running"}):
					return "running\n", nil
				case name == "systemctl" && len(args) >= 2 && args[1] == "is-active":
					return "active\n", nil
				default:
					t.Fatalf("unexpected output command: %s %q", name, args)
					return "", nil
				}
			}
			runner.runFn = func(name string, args []string) error {
				if name != "systemd-run" {
					t.Fatalf("unexpected run command: %s %q", name, args)
				}
				captured = append([]string(nil), args...)
				stubPooServerAt(t, socket)
				return nil
			}
			old := pooCommands
			pooCommands = runner
			t.Cleanup(func() { pooCommands = old })

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ready, done := make(chan string, 1), make(chan error, 1)
			go func() {
				done <- serveV2(ctx, cfg, "test", serveOptions{
					localMode:    true,
					lookupEnv:    testEnvLookup(map[string]string{config.PooServerEnv: socket}),
					settingsPath: cliSettings,
					listen: func(context.Context) (ingress, error) {
						entry, err := loopbackTestIngress()(context.Background())
						if err == nil {
							ready <- entry.url
						}
						return entry, err
					},
				}, io.Discard)
			}()
			select {
			case <-ready:
			case err := <-done:
				t.Fatalf("serve stopped before listening: %v", err)
			case <-ctx.Done():
				t.Fatal("serve never listened")
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("serve shutdown: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("serve did not stop")
			}
			if !slices.Contains(captured, "--settings") || !slices.Contains(captured, wantSettings) {
				t.Fatalf("systemd-run args %q missing --settings %s", captured, wantSettings)
			}
			for _, other := range []string{service, cliSettings} {
				if other != "" && other != wantSettings && slices.Contains(captured, other) {
					t.Fatalf("systemd-run args %q used unexpected settings %s", captured, other)
				}
			}
		})
	}
}

func TestAutoSpawnLoserTreatsServerAsExternal(t *testing.T) {
	socket := localPath(t)
	binary := writeExecutable(t, filepath.Join(t.TempDir(), "poo"))
	settings := filepath.Join(t.TempDir(), "service-settings.json")
	cfg := testServeConfig(t)
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: socket, PooBinary: binary, PooSettings: settings}
	runner := &fakePooCommandRunner{}
	runner.outputFn = func(name string, args []string) (string, error) {
		switch {
		case name == "systemctl" && slices.Equal(args, []string{"--user", "is-system-running"}):
			return "running\n", nil
		case name == "systemctl" && len(args) >= 2 && args[1] == "is-active":
			return "inactive\n", nil
		default:
			t.Fatalf("unexpected output command: %s %q", name, args)
			return "", nil
		}
	}
	runner.runFn = func(name string, args []string) error {
		if name != "systemd-run" {
			t.Fatalf("unexpected run command: %s %q", name, args)
		}
		stubPooServerAt(t, socket)
		return nil
	}
	oldCommands := pooCommands
	pooCommands = runner
	t.Cleanup(func() { pooCommands = oldCommands })

	var logs lockedBuffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() {
		done <- serveV2(ctx, cfg, "test", serveOptions{
			localMode: true,
			lookupEnv: testEnvLookup(map[string]string{config.PooServerEnv: socket}),
			listen: func(context.Context) (ingress, error) {
				entry, err := loopbackTestIngress()(context.Background())
				if err == nil {
					ready <- entry.url
				}
				return entry, err
			},
		}, io.Discard)
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("serve stopped before listening: %v", err)
	case <-ctx.Done():
		t.Fatal("serve never listened")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
	warning := logs.String()
	if !strings.Contains(warning, "service.poo_settings is ignored") || !strings.Contains(warning, settings) {
		t.Fatalf("missing ignored-settings warning for %s: %s", settings, warning)
	}
}
