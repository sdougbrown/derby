//go:build derby_web

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"tailscale.com/client/local"
)

func TestLiveTailnetWeb(t *testing.T) {
	if _, ci := os.LookupEnv("CI"); ci || os.Getenv("DERBY_LIVE_TAILNET_WEB") != "1" {
		t.Skip("SKIP: set DERBY_LIVE_TAILNET_WEB=1 on grace outside CI")
	}
	owner := os.Getenv("DERBY_LIVE_TAILNET_OWNER")
	authKeyFile := os.Getenv("DERBY_LIVE_AUTHKEY_FILE")
	if owner == "" || authKeyFile == "" {
		t.Skip("SKIP: set DERBY_LIVE_TAILNET_OWNER and DERBY_LIVE_AUTHKEY_FILE")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Minute)
	defer cancel()
	client := new(local.Client)
	status, err := client.Status(ctx)
	mustReadFixture(t, err)
	if status.Self.HostName != "grace" || status.User[status.Self.UserID].LoginName != owner {
		t.Fatal("requires owner on grace")
	}
	if status.CurrentTailnet == nil || status.CurrentTailnet.MagicDNSSuffix == "" {
		t.Fatal("requires MagicDNS suffix on the tailnet")
	}
	suffix := strings.TrimPrefix(status.CurrentTailnet.MagicDNSSuffix, ".")
	home, err := os.UserHomeDir()
	mustReadFixture(t, err)
	binary := filepath.Join(t.TempDir(), "derbyd")
	build := exec.CommandContext(ctx, "go", "build", "-tags", "ts_omit_peerapiserver,derby_web,derby_e2e", "-o", binary, ".")
	build.Stderr = os.Stderr
	mustReadFixture(t, build.Run())
	for _, login := range []string{owner, "other-owner@example.invalid"} {
		t.Run(login, func(t *testing.T) {
			root := t.TempDir()
			name := "derby-test-" + strings.ToLower(rand.Text()[:10])
			t.Logf("ephemeral node: %s", name)
			cmd := exec.CommandContext(ctx, binary, "--home", root, "serve",
				"--e2e-live-tailnet", "--e2e-logout-on-close", "--e2e-fixture-dir", root,
				"--poo-settings", browserSettings(t, false), "--tailnet-hostname", name, "--owner-login", login,
				"--auth-key-file", authKeyFile,
				"--tsnet-state-dir", filepath.Join(root, "tsnet"))
			cmd.Dir = root
			cmd.Env = []string{"HOME=" + root, "XDG_CONFIG_HOME=" + root, "DERBY_LIVE_TAILNET=1", "DERBY_LIVE_TAILNET_WEB=1",
				"DERBY_STATE_ROOT=" + filepath.Join(root, "data"), "DERBY_BACKUP_ROOT=" + filepath.Join(root, "backups")}
			cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
			cmd.WaitDelay = 20 * time.Second
			var logs bytes.Buffer
			cmd.Stderr = &logs
			stdout, err := cmd.StdoutPipe()
			mustReadFixture(t, err)
			mustReadFixture(t, cmd.Start())
			want := refuseOrigin
			if login != owner {
				want = refuseLogin
			}
			defer func() {
				_ = cmd.Process.Signal(syscall.SIGTERM)
				if err := cmd.Wait(); err != nil {
					t.Errorf("derbyd shutdown: %v", err)
				}
				if !strings.Contains(logs.String(), "reason="+string(want)) {
					t.Errorf("missing refusal reason: %s", want)
				}
				confirmLogout(t, client, name)
			}()
			line, err := bufio.NewReader(stdout).ReadString('\n')
			mustReadFixture(t, err)
			origin := "https://" + name + "." + suffix
			if strings.TrimSpace(line) != "listening on "+origin {
				t.Fatal("unexpected HTTPS readiness")
			}
			if login == owner {
				checkBrowserRefusals(t, ctx, http.DefaultClient, origin, "https://other.example.net", "null")
				runBrowser(t, ctx, origin, "live")
			} else {
				checkBrowserRefusals(t, ctx, http.DefaultClient, origin, origin)
				runBrowser(t, ctx, origin, "forbidden")
			}
		})
	}
}

func confirmLogout(t *testing.T, client *local.Client, name string) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for {
		status, err := client.Status(ctx)
		mustReadFixture(t, err)
		listed := false
		for _, peer := range status.Peer {
			if peer.HostName == name {
				listed = true
			}
		}
		if !listed {
			t.Logf("%s absent from tailscale status", name)
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s still listed", name)
		case <-time.After(200 * time.Millisecond):
		}
	}
}
