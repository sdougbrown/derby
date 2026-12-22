//go:build derby_e2e && linux

package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestE2EFixturePooServerDiesWithDerbyd(t *testing.T) {
	buildDir := t.TempDir()
	binary := filepath.Join(buildDir, "derbyd")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-tags", "derby_e2e,ts_omit_peerapiserver", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build derbyd: %v\n%s", err, out)
	}

	root := t.TempDir()
	fixtureDir := filepath.Join(root, "fixture")
	if err := os.Mkdir(fixtureDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, binary, "--home", root, "serve",
		"--loopback-test-owner", "fixture",
		"--e2e-fixture-dir", fixtureDir)
	cmd.Dir = root
	cmd.Env = append(envWithout(os.Environ(), "POO_SERVER", "POO_SETTINGS", "XDG_CONFIG_HOME"),
		"HOME="+root,
		"XDG_CONFIG_HOME="+root,
		"DERBY_STATE_ROOT="+filepath.Join(root, "data"),
	)
	var stderr lockedBuffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start derbyd: %v", err)
	}
	exited := false
	pooPID := 0
	t.Cleanup(func() {
		if !exited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		if pooPID != 0 && fixtureProcessAlive(pooPID) {
			_ = syscall.Kill(pooPID, syscall.SIGKILL)
		}
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		exited = true
		waitErr := cmd.Wait()
		t.Fatalf("derbyd readiness: %v (wait: %v)\nstderr: %s", err, waitErr, stderr.String())
	}
	if !strings.HasPrefix(line, "listening on ") {
		t.Fatalf("unexpected readiness %q\nstderr: %s", line, stderr.String())
	}
	socket := filepath.Join(fixtureDir, "p.sock")
	pooPID = fixturePooPID(t, socket)

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill derbyd: %v", err)
	}
	exited = true
	_ = cmd.Wait()

	deadline := time.Now().Add(5 * time.Second)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for fixtureProcessAlive(pooPID) {
		if !time.Now().Before(deadline) {
			t.Fatalf("fixture poo server %d outlived derbyd", pooPID)
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatalf("waiting for fixture poo server %d to exit: %v", pooPID, ctx.Err())
		}
	}
}

func fixturePooPID(t *testing.T, socket string) int {
	t.Helper()
	unix, err := os.ReadFile("/proc/net/unix")
	if err != nil {
		t.Fatalf("read /proc/net/unix: %v", err)
	}
	inode := ""
	for _, line := range strings.Split(string(unix), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 8 && fields[7] == socket {
			inode = fields[6]
			break
		}
	}
	if inode == "" {
		t.Fatalf("no unix socket entry for %s", socket)
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatalf("read /proc: %v", err)
	}
	target := "socket:[" + inode + "]"
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		fds, err := os.ReadDir(filepath.Join("/proc", entry.Name(), "fd"))
		if err != nil {
			continue
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join("/proc", entry.Name(), "fd", fd.Name()))
			if err == nil && link == target {
				return pid
			}
		}
	}
	t.Fatalf("no process owns %s (inode %s)", socket, inode)
	return 0
}

func fixtureProcessAlive(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	end := strings.LastIndexByte(string(stat), ')')
	if end < 0 || end+2 >= len(stat) {
		return false
	}
	state := stat[end+2]
	return state != 'Z' && state != 'X'
}
