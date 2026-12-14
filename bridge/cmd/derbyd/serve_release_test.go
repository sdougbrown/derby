package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestReleaseServeRequiresTailnetConfig(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	home := t.TempDir()
	binary := filepath.Join(home, "derbyd")
	if out, err := exec.CommandContext(ctx, "go", "build", "-tags=", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("untagged build: %v\n%s", err, out)
	}
	run := func(wantCode int, args ...string) []byte {
		t.Helper()
		argv := append([]string{"--home", home, "serve"}, args...)
		out, err := exec.CommandContext(ctx, binary, argv...).CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != wantCode {
			t.Errorf("serve %v: %v, want exit %d\n%s", args, err, wantCode, out)
		}
		return out
	}
	if out := run(2, "--help"); bytes.Contains(out, []byte("loopback-test-owner")) {
		t.Errorf("release help advertises the test owner flag:\n%s", out)
	}
	if out := run(2, "--loopback-test-owner", "fixture"); !bytes.Contains(out, []byte("flag provided but not defined")) {
		t.Errorf("release recognized the test owner flag:\n%s", out)
	}
	if out := run(1); !bytes.Contains(out, []byte("tailnet_owner_login_invalid")) || bytes.Contains(out, []byte("listening on")) {
		t.Errorf("release did not refuse the missing owner login:\n%s", out)
	}
	if out := run(1, "--owner-login", "fixture@example.net"); !bytes.Contains(out, []byte("tailnet_hostname_invalid")) {
		t.Errorf("release did not refuse the missing node configuration:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "state", "derby")); !os.IsNotExist(err) {
		t.Fatalf("configuration refusal touched the state root: %v", err)
	}
	image, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(image, []byte("main.loopbackTestOwnerCheck")) || bytes.Contains(image, []byte("X-Test-Owner")) {
		t.Error("release binary links the test owner check")
	}
}
