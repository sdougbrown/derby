package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/config"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
	"github.com/sdougbrown/derby/bridge/internal/testutil"
)

const oracleTestToken = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

func TestOracleDropsReconnectsAndPollsToCompletion(t *testing.T) {
	root := seedOracleState(t)
	home := filepath.Join(t.TempDir(), "home")
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = root
	fake := derbyruntime.NewFakeRuntime()
	server, _, err := api.NewCatalogServer(api.CatalogServerOptions{Config: cfg, Version: "test", Token: oracleTestToken, Runtime: api.RuntimeOptions{Agent: fake, CancelGrace: 10 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() { _ = server.Serve(listener) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()
	baseURL := "http://" + listener.Addr().String()
	conversationID := createConversation(t, baseURL, oracleTestToken)
	jobID := createJob(t, baseURL, oracleTestToken, conversationID)
	runtimeRun := waitOracleRun(t, fake, jobID)
	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(context.Background(), []string{"--base-url", baseURL, "--job-id", jobID, "--drop-after", "1", "--poll-interval", "10ms"}, &stdout, &stderr, func(key string) (string, bool) {
			if key == "DERBY_OWNER_TOKEN" {
				return oracleTestToken, true
			}
			return "", false
		})
	}()
	if err := runtimeRun.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	runtimeRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("code = %d stderr=%s", code, stderr.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("oracle did not exit stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
	if !bytes.Contains(stdout.Bytes(), []byte(`"state":"completed"`)) || !bytes.Contains(stdout.Bytes(), []byte("hello")) {
		t.Fatalf("stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
}

func seedOracleState(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	copyFixture(t, root, "version.json", "contracts/fixtures/stores/v1/version.valid.json")
	copyFixture(t, root, "backends.json", "contracts/fixtures/stores/v1/backends.valid.json")
	copyFixture(t, root, "run-presets.json", "contracts/fixtures/stores/v1/run-presets.valid.json")
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

func copyFixture(t *testing.T, root, name, fixture string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(testutil.RepoRoot(t), fixture))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func createConversation(t *testing.T, baseURL, token string) string {
	t.Helper()
	body := bytes.NewBufferString(`{"selection":{"preset_id":"preset_20260712aa01c001"}}`)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/conversations", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "idem-oracle-conversation")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status=%d body=%s", resp.StatusCode, data)
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data.ID
}

func createJob(t *testing.T, baseURL, token, conversationID string) string {
	t.Helper()
	body := bytes.NewBufferString(`{"prompt":"test prompt"}`)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/conversations/"+conversationID+"/jobs", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "idem-oracle-job")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", resp.StatusCode, data)
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data.ID
}

func waitOracleRun(t *testing.T, fake *derbyruntime.FakeRuntime, jobID string) *derbyruntime.FakeRun {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if run, ok := fake.Run(jobID); ok {
			return run
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("runtime %s did not launch", jobID)
	return nil
}
