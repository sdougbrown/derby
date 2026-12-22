package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
)

func stubPooSocket(t *testing.T) string {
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
	return socket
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
		select {
		case <-t.Context().Done():
			t.Errorf("waiting for process %d after kill: %v", pid, t.Context().Err())
			return
		case <-ticker.C:
		}
	}
}

func TestAutoSpawnStartsPooServer(t *testing.T) {
	binary := pooFixtureBinary(t)
	cfg := testServeConfig(t)
	socket := localPath(t)
	settings := filepath.Join(t.TempDir(), "poo.json")
	writePooFixtureSettings(t, settings, filepath.Join(t.TempDir(), "sessions"))
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: socket, PooBinary: binary, PooSettings: settings}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- serveV2(ctx, cfg, "test", serveOptions{localMode: true, listen: func(context.Context) (ingress, error) {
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
	pid := findPooServerPID(t, socket)
	t.Cleanup(func() { killProcessGroup(t, pid) })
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
	t.Setenv("PATH", t.TempDir())
	cfg := testServeConfig(t)
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: localPath(t)}
	called := false
	err := serveV2(t.Context(), cfg, "test", serveOptions{localMode: true, listen: func(context.Context) (ingress, error) {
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
	err := serveV2(t.Context(), cfg, "test", serveOptions{localMode: true, listen: func(context.Context) (ingress, error) {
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
		done <- serveV2(ctx, cfg, "test", serveOptions{listen: func(context.Context) (ingress, error) {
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
