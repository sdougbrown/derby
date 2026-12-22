package avenor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
)

func rewriteOwnerRecord(t *testing.T, socketPath string, mutate func(map[string]any)) {
	t.Helper()
	path := OwnerRecordPath(socketPath)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read owner record: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode owner record: %v", err)
	}
	mutate(document)
	data, err = json.Marshal(document)
	if err != nil {
		t.Fatalf("encode owner record: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write owner record: %v", err)
	}
}

func TestOwnerDialExposesCapability(t *testing.T) {
	ctx := context.Background()
	socketPath := filepath.Join(shortSocketsDir(t), "owner.sock")
	fs := avenortest.NewAt(t, socketPath)

	control, err := DialOwner(ctx, socketPath)
	if err != nil {
		t.Fatalf("DialOwner: %v", err)
	}
	t.Cleanup(func() { _ = control.Close() })
	if got, want := control.CapabilityID(), fs.CapabilityID(); got != want {
		t.Fatalf("CapabilityID = %q, want %q", got, want)
	}
	if calls := fs.AuthCalls(); calls != 1 {
		t.Fatalf("authenticate_owner calls = %d, want 1", calls)
	}
}

func TestOwnerRecordRejectsWrongMode(t *testing.T) {
	socketPath := filepath.Join(shortSocketsDir(t), "owner.sock")
	avenortest.NewAt(t, socketPath)
	if err := os.Chmod(OwnerRecordPath(socketPath), 0o644); err != nil {
		t.Fatalf("chmod owner record: %v", err)
	}

	_, err := DialOwner(context.Background(), socketPath)
	if !errors.Is(err, ErrStaleOwnerRecord) {
		t.Fatalf("DialOwner error = %v, want ErrStaleOwnerRecord", err)
	}
}

func TestOwnerRecordRejectsWrongSocket(t *testing.T) {
	socketPath := filepath.Join(shortSocketsDir(t), "owner.sock")
	avenortest.NewAt(t, socketPath)
	rewriteOwnerRecord(t, socketPath, func(record map[string]any) {
		record["socket"] = socketPath + ".somewhere-else"
	})

	_, err := DialOwner(context.Background(), socketPath)
	if !errors.Is(err, ErrStaleOwnerRecord) {
		t.Fatalf("DialOwner error = %v, want ErrStaleOwnerRecord", err)
	}
}

func TestOwnerRecordRejectsSwappedSocket(t *testing.T) {
	dir := shortSocketsDir(t)
	socketPath := filepath.Join(dir, "owner.sock")
	swappedPath := filepath.Join(dir, "swapped.sock")
	avenortest.NewAt(t, socketPath)
	swapped := avenortest.NewAt(t, swappedPath)

	previous := beforeOwnerAttachDial
	beforeOwnerAttachDial = func() {
		if err := os.Remove(socketPath); err != nil {
			t.Errorf("remove original socket: %v", err)
			return
		}
		if err := os.Rename(swappedPath, socketPath); err != nil {
			t.Errorf("swap socket into place: %v", err)
		}
	}
	t.Cleanup(func() { beforeOwnerAttachDial = previous })

	_, err := DialOwner(context.Background(), socketPath)
	if !errors.Is(err, ErrStaleOwnerRecord) {
		t.Fatalf("DialOwner error = %v, want ErrStaleOwnerRecord", err)
	}
	if calls := swapped.AuthCalls(); calls != 0 {
		t.Fatalf("swapped socket received %d authenticate_owner calls, want 0", calls)
	}
}

func TestOwnerAuthWrongSecret(t *testing.T) {
	socketPath := filepath.Join(shortSocketsDir(t), "owner.sock")
	fs := avenortest.NewAt(t, socketPath)
	rewriteOwnerRecord(t, socketPath, func(record map[string]any) {
		record["secret"] = "wrong-secret"
	})

	_, err := DialOwner(context.Background(), socketPath)
	if !errors.Is(err, ErrOwnerUnauthenticated) {
		t.Fatalf("DialOwner error = %v, want ErrOwnerUnauthenticated", err)
	}
	var authErr *OwnerAuthError
	if !errors.As(err, &authErr) || authErr.Code != CodeOwnerUnauthenticated {
		t.Fatalf("DialOwner error = %#v, want OwnerAuthError code %d", err, CodeOwnerUnauthenticated)
	}
	if calls := fs.AuthCalls(); calls != 1 {
		t.Fatalf("authenticate_owner calls = %d, want 1", calls)
	}
}

func TestOwnerTypedMethods(t *testing.T) {
	ctx := context.Background()
	socketPath := filepath.Join(shortSocketsDir(t), "methods.sock")
	fs := avenortest.NewAt(t, socketPath)
	control, err := DialOwner(ctx, socketPath)
	if err != nil {
		t.Fatalf("DialOwner: %v", err)
	}
	t.Cleanup(func() { _ = control.Close() })

	spawned, err := control.Spawn(ctx, SpawnParams{
		Backend:        "poo",
		Prompt:         "first prompt",
		Dir:            "/work",
		Model:          "test-model",
		Thinking:       "high",
		SessionID:      "ses-existing",
		Label:          "derby-op-1",
		IdempotencyKey: "op-1",
		AutoApprove:    true,
		OnEvent:        "/work/events.ndjson",
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if spawned.RuntimeID != "rt_1" || spawned.SessionID != "ses-existing" || spawned.OnEvent != "/work/events.ndjson" {
		t.Fatalf("Spawn result = %+v", spawned)
	}
	placed, err := control.SpawnMCP(ctx, SpawnMCPParams{
		SpawnParams: SpawnParams{Backend: "poo", Prompt: "placed prompt", Dir: "/work"},
		Placement:   "safe",
	})
	if err != nil {
		t.Fatalf("SpawnMCP: %v", err)
	}
	if placed.RuntimeID != "rt_2" {
		t.Fatalf("SpawnMCP runtime = %q, want rt_2", placed.RuntimeID)
	}
	spawns := fs.SpawnRequests()
	if len(spawns) != 2 || spawns[0].Method != "spawn" || spawns[1].Method != "spawn_mcp" {
		t.Fatalf("spawn requests = %+v", spawns)
	}
	wantKeys := []string{
		"auto_approve", "backend", "dir", "idempotency_key", "label",
		"model", "on_event", "prompt", "session_id", "thinking",
	}
	gotKeys := make([]string, 0, len(spawns[0].Params))
	for key := range spawns[0].Params {
		gotKeys = append(gotKeys, key)
	}
	if len(gotKeys) != len(wantKeys) {
		t.Fatalf("spawn param keys = %v, want %v", gotKeys, wantKeys)
	}
	for _, key := range wantKeys {
		if _, ok := spawns[0].Params[key]; !ok {
			t.Fatalf("spawn params lack %q: %v", key, spawns[0].Params)
		}
	}
	if spawns[0].Params["auto_approve"] != true || spawns[0].Params["idempotency_key"] != "op-1" {
		t.Fatalf("spawn params = %v", spawns[0].Params)
	}
	if spawns[1].Params["placement"] != "safe" {
		t.Fatalf("spawn_mcp placement = %v", spawns[1].Params["placement"])
	}

	if err := control.Prompt(ctx, spawned.RuntimeID, "follow up", "follow-up", "op-2"); err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	prompts := fs.PromptRequests()
	if len(prompts) != 1 || prompts[0] != (avenortest.PromptRequest{RuntimeID: "rt_1", Text: "follow up", Mode: "follow-up", RequestID: "op-2"}) {
		t.Fatalf("prompt requests = %+v", prompts)
	}

	status, err := control.Status(ctx, spawned.RuntimeID)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status["runtime_id"] != spawned.RuntimeID || status["status"] != "running" {
		t.Fatalf("Status = %v", status)
	}
	if err := control.AnswerPermission(ctx, spawned.RuntimeID, "req-1", "allow_once"); err != nil {
		t.Fatalf("AnswerPermission: %v", err)
	}
	answers := fs.AnswerRequests()
	if len(answers) != 1 || answers[0] != (avenortest.AnswerRequest{RuntimeID: "rt_1", RequestID: "req-1", OptionID: "allow_once"}) {
		t.Fatalf("answer requests = %+v", answers)
	}
	if err := control.Cancel(ctx, spawned.RuntimeID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if cancels := fs.CancelRequests(); len(cancels) != 1 || cancels[0] != spawned.RuntimeID {
		t.Fatalf("cancel requests = %v", cancels)
	}
}
