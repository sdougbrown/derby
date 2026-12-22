//go:build derby_e2e

package avenor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/e2etest"
)

func TestRealSupervisorSpawnFollowUp(t *testing.T) {
	avenorPath, err := exec.LookPath("avenor")
	if err != nil {
		e2etest.SkipOrFailf(t, "real-supervisor e2e skipped: avenor binary not found on PATH")
	}
	avenorPath, err = filepath.Abs(avenorPath)
	if err != nil {
		t.Fatalf("resolve avenor path: %v", err)
	}
	if _, err := exec.LookPath("poo"); err != nil {
		e2etest.SkipOrFailf(t, "real-supervisor e2e skipped: poo binary not found on PATH")
	}

	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	home := filepath.Join(root, "home")
	runtimeDir := filepath.Join(root, "run")
	logRoot := filepath.Join(root, "logs")
	sessionDir := filepath.Join(root, "sessions")
	for _, dir := range []string{filepath.Join(workDir, ".poo"), home, runtimeDir, sessionDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	requests := make(chan string, 8)
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply := "unmatched reply"
		switch {
		case strings.Contains(string(body), "second prompt"):
			reply = "follow-up reply"
		case strings.Contains(string(body), "first prompt"):
			reply = "first reply"
		}
		select {
		case requests <- reply:
		default:
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{
			"choices": []any{map[string]any{
				"index": 0,
				"delta": map[string]any{"role": "assistant", "content": reply},
			}},
		})
		fmt.Fprintf(w, "data: %s\n\n", chunk)
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(modelServer.Close)

	settingsPath := filepath.Join(workDir, ".poo", "settings.json")
	settings := map[string]any{
		"version": 1,
		"endpoints": map[string]any{
			"fake": map[string]any{"endpoint": modelServer.URL + "/v1"},
		},
		"models": map[string]any{
			"test-model": map[string]any{
				"endpoint":      "fake",
				"model_id":      "test-model",
				"api":           "chat_completions",
				"tools_mode":    "native",
				"ops":           []string{"chat"},
				"context_limit": 200000,
			},
		},
		"roles":   map[string]any{"chat": "test-model"},
		"session": map[string]any{"mode": "logged", "dir": sessionDir},
	}
	settingsData, err := json.Marshal(settings)
	if err != nil {
		t.Fatalf("encode poo settings: %v", err)
	}
	if err := os.WriteFile(settingsPath, settingsData, 0o600); err != nil {
		t.Fatalf("write poo settings: %v", err)
	}

	derbyd := filepath.Join(t.TempDir(), "derbyd")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", derbyd, "../../cmd/derbyd").CombinedOutput(); err != nil {
		t.Fatalf("build derbyd: %v %s", err, out)
	}
	const secret = "private-env-sentinel"
	sup := &Supervisor{DerbydBinary: derbyd, ExtraEnv: map[string]string{"TEST_SECRET": secret},
		StateRoot:    root,
		LogRoot:      logRoot,
		AvenorBinary: avenorPath,
		Env: map[string]string{
			"PATH":            os.Getenv("PATH"),
			"HOME":            home,
			"XDG_RUNTIME_DIR": runtimeDir,
		},
		forceChild: true,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	control, generation, err := sup.Ensure(ctx)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	t.Cleanup(func() {
		_ = control.Close()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer stopCancel()
		if err := sup.Stop(stopCtx); err != nil {
			t.Errorf("stop supervisor: %v", err)
		}
		if t.Failed() {
			if data, err := os.ReadFile(filepath.Join(logRoot, "avenor-supervisor.log")); err == nil {
				t.Logf("avenor-supervisor.log:\n%s", data)
			}
		}
	})
	if runtime.GOOS == "linux" {
		pid := sup.proc.proc.(*execProcess).cmd.Process.Pid
		read := func(file string) string {
			data, err := os.ReadFile(fmt.Sprintf("/proc/%d/%s", pid, file))
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		if strings.Contains(read("cmdline"), secret) || !strings.Contains(read("environ"), "TEST_SECRET="+secret+"\x00") {
			t.Fatal("expected secret only in child environment")
		}
	}
	if generation == "" {
		t.Fatal("Ensure returned an empty generation")
	}

	spawned, err := control.Spawn(ctx, SpawnParams{
		Backend:        "poo",
		Prompt:         "first prompt",
		Dir:            workDir,
		Model:          "test-model",
		Label:          "derby-op-1",
		IdempotencyKey: "op-1",
		OnEvent:        filepath.Join(root, "events.ndjson"),
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if spawned.RuntimeID == "" || spawned.SessionID == "" {
		t.Fatalf("Spawn result = %+v, want runtime and session ids", spawned)
	}

	subscription, err := control.Subscribe(ctx, spawned.RuntimeID, true, 256, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	t.Cleanup(func() { _ = subscription.Close() })

	waitTurn := func(want string) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		sawReply := false
		for {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				t.Fatalf("timed out waiting for turn reply %q", want)
			}
			timer := time.NewTimer(remaining)
			select {
			case event, ok := <-subscription.Events():
				timer.Stop()
				if !ok {
					t.Fatalf("subscription closed before %q: %v", want, subscription.Err())
				}
				encoded, _ := json.Marshal(event)
				if strings.Contains(string(encoded), want) {
					sawReply = true
				}
				if event["event"] != "session.end" {
					continue
				}
				if endKind, _ := event["end_kind"].(string); endKind == "run" {
					continue
				}
				if !sawReply {
					t.Fatalf("turn ended without reply %q; last event: %s", want, encoded)
				}
				return
			case <-timer.C:
				t.Fatalf("timed out waiting for turn reply %q", want)
			}
		}
	}

	waitTurn("first reply")
	select {
	case reply := <-requests:
		if reply != "first reply" {
			t.Fatalf("first model request reply = %q", reply)
		}
	default:
		t.Fatal("model endpoint did not receive the first turn")
	}

	if err := control.Prompt(ctx, spawned.RuntimeID, "second prompt", "follow-up", "op-2"); err != nil {
		t.Fatalf("follow-up Prompt: %v", err)
	}
	waitTurn("follow-up reply")
}
