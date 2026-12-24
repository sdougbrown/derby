package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func dispatchWorktreeRPC(t *testing.T, ext derbyExtension, method string, params any) (any, *rpcError) {
	t.Helper()
	raw, err := json.Marshal(params)
	mustReadFixture(t, err)
	return ext.Dispatch(method, raw, nil)
}

func TestWorktreeReadsAndPatchTargetLinkedWorktree(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	ext := derbyExtension{catalog: seedReadCatalog(t, cfg, root)}
	linked := filepath.Join(filepath.Dir(root), "linked")
	gitReadFixture(t, root, "worktree", "add", "-q", "-b", "feat/linked", linked)
	writeReadFixture(t, linked, "README.md", "Linked working\n")
	writeReadFixture(t, linked, "linked-untracked.txt", "new\n")

	got, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.worktrees", map[string]string{"project_id": "derby"})
	if rpcErr != nil {
		t.Fatalf("git.worktrees: %+v", rpcErr)
	}
	var worktrees struct {
		Items []struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			PathDisplay    string `json:"path_display"`
			Branch         string `json:"branch"`
			HeadSHA        string `json:"head_sha"`
			IsMain         bool   `json:"is_main"`
			Dirty          bool   `json:"dirty"`
			ModifiedCount  int    `json:"modified_count"`
			UntrackedCount int    `json:"untracked_count"`
			Merged         bool   `json:"merged"`
			Prunable       bool   `json:"prunable"`
		} `json:"items"`
	}
	mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, got), &worktrees))
	if len(worktrees.Items) != 2 {
		t.Fatalf("worktrees=%+v", worktrees.Items)
	}
	linkedID := ""
	for _, item := range worktrees.Items {
		if item.IsMain {
			if item.ID != "main" || item.Branch != "main" || item.Dirty {
				t.Fatalf("main worktree=%+v", item)
			}
			continue
		}
		linkedID = item.ID
		if linkedID == "" || linkedID == "main" || item.Branch != "feat/linked" || !item.Dirty || item.ModifiedCount != 1 || item.UntrackedCount != 1 {
			t.Fatalf("linked worktree=%+v", item)
		}
	}
	if linkedID == "" {
		t.Fatal("missing linked worktree")
	}

	status, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.status", map[string]string{"project_id": "derby", "worktree_id": linkedID})
	if rpcErr != nil {
		t.Fatalf("linked git.status: %+v", rpcErr)
	}
	encoded := writeFixtureJSON(t, status)
	var statusView struct {
		Head struct {
			Branch string `json:"branch"`
		} `json:"head"`
		Unstaged []struct {
			Path string `json:"path"`
		} `json:"unstaged"`
		Untracked []string `json:"untracked"`
	}
	mustReadFixture(t, json.Unmarshal(encoded, &statusView))
	if statusView.Head.Branch != "feat/linked" || len(statusView.Unstaged) != 1 || statusView.Unstaged[0].Path != "README.md" || len(statusView.Untracked) != 1 || statusView.Untracked[0] != "linked-untracked.txt" {
		t.Fatalf("linked status=%s", encoded)
	}
	mainStatus, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.status", map[string]string{"project_id": "derby"})
	if rpcErr != nil {
		t.Fatalf("main git.status: %+v", rpcErr)
	}
	encoded = writeFixtureJSON(t, mainStatus)
	mustReadFixture(t, json.Unmarshal(encoded, &statusView))
	if statusView.Head.Branch != "main" || len(statusView.Unstaged) != 0 || len(statusView.Untracked) != 0 {
		t.Fatalf("main status=%s", encoded)
	}
	mainAlias, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.status", map[string]string{"project_id": "derby", "worktree_id": "main"})
	if rpcErr != nil {
		t.Fatalf("main alias git.status: %+v", rpcErr)
	}
	encoded = writeFixtureJSON(t, mainAlias)
	mustReadFixture(t, json.Unmarshal(encoded, &statusView))
	if statusView.Head.Branch != "main" || len(statusView.Unstaged) != 0 || len(statusView.Untracked) != 0 {
		t.Fatalf("main alias status=%s", encoded)
	}

	diff, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.diff", map[string]string{"project_id": "derby", "worktree_id": linkedID, "scope": "working", "path": "README.md"})
	if rpcErr != nil {
		t.Fatalf("linked git.diff: %+v", rpcErr)
	}
	diffJSON := writeFixtureJSON(t, diff)
	if !strings.Contains(string(diffJSON), "+Linked working") {
		t.Fatalf("linked diff=%s", diffJSON)
	}
	read, rpcErr := dispatchWorktreeRPC(t, ext, "derby/source.read", map[string]string{"project_id": "derby", "worktree_id": linkedID, "path": "README.md"})
	if rpcErr != nil {
		t.Fatalf("linked source.read: %+v", rpcErr)
	}
	var linkedRead struct {
		PreviewText string `json:"preview_text"`
		SHA256      string `json:"sha256"`
	}
	mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, read), &linkedRead))
	if linkedRead.PreviewText != "Linked working\n" {
		t.Fatalf("linked read=%+v", linkedRead)
	}
	mainReadResult, rpcErr := dispatchWorktreeRPC(t, ext, "derby/source.read", map[string]string{"project_id": "derby", "path": "README.md"})
	if rpcErr != nil {
		t.Fatalf("main source.read: %+v", rpcErr)
	}
	var mainRead struct {
		PreviewText string `json:"preview_text"`
		SHA256      string `json:"sha256"`
	}
	mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, mainReadResult), &mainRead))
	if mainRead.PreviewText != "Original" {
		t.Fatalf("main read=%+v", mainRead)
	}

	invalid := "wt_000000000000"
	for _, tc := range []struct {
		method string
		params map[string]string
	}{
		{method: "derby/git.status", params: map[string]string{"project_id": "derby", "worktree_id": invalid}},
		{method: "derby/git.diff", params: map[string]string{"project_id": "derby", "worktree_id": invalid, "scope": "working", "path": "README.md"}},
		{method: "derby/source.read", params: map[string]string{"project_id": "derby", "worktree_id": invalid, "path": "README.md"}},
		{method: "derby/source.patch", params: map[string]string{"project_id": "derby", "worktree_id": invalid, "path": "README.md", "original_sha256": mainRead.SHA256, "new_text": "Nope\n", "idempotency_key": "key-worktree-invalid"}},
	} {
		if _, rpcErr := dispatchWorktreeRPC(t, ext, tc.method, tc.params); rpcErr == nil || rpcDataCode(rpcErr.Data) != "not_found" {
			t.Fatalf("%s invalid worktree: %+v", tc.method, rpcErr)
		}
	}

	patchParams := map[string]string{
		"project_id":      "derby",
		"worktree_id":     linkedID,
		"path":            "README.md",
		"original_sha256": linkedRead.SHA256,
		"new_text":        "Patched\n",
		"idempotency_key": "key-worktree-patch-1",
	}
	patch, rpcErr := dispatchWorktreeRPC(t, ext, "derby/source.patch", patchParams)
	if rpcErr != nil {
		t.Fatalf("linked source.patch: %+v", rpcErr)
	}
	patchJSON := writeFixtureJSON(t, patch)
	if strings.Contains(string(patchJSON), `"idempotency_replayed":true`) {
		t.Fatalf("unexpected replay=%s", patchJSON)
	}
	if body, err := os.ReadFile(filepath.Join(linked, "README.md")); err != nil || string(body) != "Patched\n" {
		t.Fatalf("linked file=%q err=%v", body, err)
	}
	if body, err := os.ReadFile(filepath.Join(root, "README.md")); err != nil || string(body) != "Original" {
		t.Fatalf("main file=%q err=%v", body, err)
	}
	mainPatchParams := map[string]string{
		"project_id":      "derby",
		"path":            "README.md",
		"original_sha256": mainRead.SHA256,
		"new_text":        "Main patched\n",
		"idempotency_key": "key-worktree-patch-1",
	}
	if _, rpcErr := dispatchWorktreeRPC(t, ext, "derby/source.patch", mainPatchParams); rpcErr == nil || rpcDataCode(rpcErr.Data) != "idempotency_key_conflict" {
		t.Fatalf("cross-worktree key reuse: %+v", rpcErr)
	}
}

func TestBindingsEnrichWorktreeSessionsAndMarkGone(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	catalog := seedReadCatalog(t, cfg, root)
	linked := filepath.Join(filepath.Dir(root), "linked")
	gone := filepath.Join(filepath.Dir(root), "gone")
	gitReadFixture(t, root, "worktree", "add", "-q", "-b", "feat/linked", linked)
	gitReadFixture(t, root, "worktree", "add", "-q", "-b", "feat/gone", gone)
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	mustReadFixture(t, err)
	mustReadFixture(t, bindings.Publish("bound-wt", "derby", linked))
	mustReadFixture(t, bindings.Publish("bound-gone", "derby", gone))
	knownDirs := map[string]string{
		"external":      linked,
		"external-gone": gone,
	}
	ext := derbyExtension{
		bindings: bindings,
		catalog:  catalog,
		sessionDir: func(id string) string {
			return knownDirs[id]
		},
	}
	type rowView struct {
		SessionID    string `json:"session_id"`
		ProjectID    string `json:"project_id"`
		WorktreeID   string `json:"worktree_id"`
		WorktreeName string `json:"worktree_name"`
		WorktreeGone bool   `json:"worktree_gone"`
	}
	bindingsFor := func(ids ...string) map[string]rowView {
		t.Helper()
		got, rpcErr := dispatchWorktreeRPC(t, ext, "derby/conversations.bindings", map[string][]string{"session_ids": ids})
		if rpcErr != nil {
			t.Fatalf("conversations.bindings: %+v", rpcErr)
		}
		var result struct {
			Bindings []rowView `json:"bindings"`
		}
		mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, got), &result))
		rows := make(map[string]rowView, len(result.Bindings))
		for _, item := range result.Bindings {
			rows[item.SessionID] = item
		}
		return rows
	}

	rows := bindingsFor("bound-wt", "external", "bound-gone", "external-gone")
	bound := rows["bound-wt"]
	if bound.ProjectID != "derby" || bound.WorktreeID == "" || bound.WorktreeName != "feat/linked" || bound.WorktreeGone {
		t.Fatalf("bound=%+v", bound)
	}
	external := rows["external"]
	if external.ProjectID != "derby" || external.WorktreeID != bound.WorktreeID || external.WorktreeName != "feat/linked" || external.WorktreeGone {
		t.Fatalf("external=%+v", external)
	}
	boundGone := rows["bound-gone"]
	if boundGone.ProjectID != "derby" || boundGone.WorktreeID == "" || boundGone.WorktreeName != "feat/gone" || boundGone.WorktreeGone {
		t.Fatalf("bound-gone=%+v", boundGone)
	}
	externalGone := rows["external-gone"]
	if externalGone.ProjectID != "derby" || externalGone.WorktreeID != boundGone.WorktreeID || externalGone.WorktreeName != "feat/gone" {
		t.Fatalf("external-gone=%+v", externalGone)
	}

	mustReadFixture(t, os.RemoveAll(gone))
	rows = bindingsFor("bound-gone", "external-gone")
	if row := rows["bound-gone"]; row.WorktreeID != boundGone.WorktreeID || row.WorktreeName != "feat/gone" || !row.WorktreeGone {
		t.Fatalf("prunable bound-gone=%+v", row)
	}
	if row := rows["external-gone"]; row.ProjectID != "derby" || row.WorktreeID != boundGone.WorktreeID || !row.WorktreeGone {
		t.Fatalf("prunable external-gone=%+v", row)
	}

	gitReadFixture(t, root, "worktree", "prune")
	rows = bindingsFor("bound-gone")
	if row := rows["bound-gone"]; row.WorktreeID != "" || row.WorktreeName != "gone" || !row.WorktreeGone {
		t.Fatalf("pruned bound-gone=%+v", row)
	}
	if _, ok := bindingsFor("external-gone")["external-gone"]; ok {
		t.Fatal("unbound external session with unknown directory was returned")
	}
}

func TestSessionGateRebuildsKnownDirsOnFullListSweep(t *testing.T) {
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	mustReadFixture(t, err)
	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, t.TempDir(), "")
	row := func(id, dir string) fakeListRow {
		raw, err := json.Marshal(map[string]any{"session_id": id, "working_dir": dir, "mode": "logged", "created_at": "t", "open": false})
		mustReadFixture(t, err)
		return fakeListRow{id: id, raw: string(raw)}
	}

	conn1, ws1 := startGateProxy(t, gate)
	serveFakeListPages(t, conn1, []fakeListRow{row("s-old", "/tmp/old"), row("s-keep", "/tmp/keep")}, 5)
	req1, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "l1", "method": "session/list", "params": map[string]any{"limit": 5}})
	mustReadFixture(t, err)
	writeWSFrame(t, ws1, string(req1))
	if reply := decodeTestFrame(t, readWSFrame(t, ws1)); reply.Error != nil {
		t.Fatalf("session/list 1: %+v", reply.Error)
	}
	if gate.KnownDir("s-old") != "/tmp/old" || gate.KnownDir("s-keep") != "/tmp/keep" {
		t.Fatalf("after sweep 1: old=%q keep=%q", gate.KnownDir("s-old"), gate.KnownDir("s-keep"))
	}

	conn2, ws2 := startGateProxy(t, gate)
	serveFakeListPages(t, conn2, []fakeListRow{row("s-keep", "/tmp/keep")}, 5)
	req2, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "l2", "method": "session/list", "params": map[string]any{"limit": 5}})
	mustReadFixture(t, err)
	writeWSFrame(t, ws2, string(req2))
	if reply := decodeTestFrame(t, readWSFrame(t, ws2)); reply.Error != nil {
		t.Fatalf("session/list 2: %+v", reply.Error)
	}
	if gate.KnownDir("s-old") != "" {
		t.Fatalf("expected s-old evicted after full sweep, got %q", gate.KnownDir("s-old"))
	}
	if gate.KnownDir("s-keep") != "/tmp/keep" {
		t.Fatalf("expected s-keep retained, got %q", gate.KnownDir("s-keep"))
	}
}

func TestSourcePatchMainWorktreeNormalizesIdempotencyKey(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	ext := derbyExtension{catalog: seedReadCatalog(t, cfg, root)}

	readResp, rpcErr := dispatchWorktreeRPC(t, ext, "derby/source.read", map[string]any{
		"project_id": "derby",
		"path":       "README.md",
	})
	if rpcErr != nil {
		t.Fatalf("source.read: %+v", rpcErr)
	}
	var readView struct {
		SHA256 string `json:"sha256"`
	}
	mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, readResp), &readView))

	first, rpcErr := dispatchWorktreeRPC(t, ext, "derby/source.patch", map[string]any{
		"project_id":      "derby",
		"idempotency_key": "patch-main-alias-1",
		"path":            "README.md",
		"original_sha256": readView.SHA256,
		"new_text":        "updated main\n",
	})
	if rpcErr != nil {
		t.Fatalf("source.patch omitted worktree_id: %+v", rpcErr)
	}
	replay, rpcErr := dispatchWorktreeRPC(t, ext, "derby/source.patch", map[string]any{
		"project_id":      "derby",
		"worktree_id":     "main",
		"idempotency_key": "patch-main-alias-1",
		"path":            "README.md",
		"original_sha256": readView.SHA256,
		"new_text":        "updated main\n",
	})
	if rpcErr != nil {
		t.Fatalf("source.patch worktree_id=main retry should replay, got: %+v", rpcErr)
	}
	var firstView, replayView struct {
		AuditRecordID       string `json:"audit_record_id"`
		IdempotencyReplayed bool   `json:"idempotency_replayed"`
		SHA256              string `json:"sha256"`
	}
	mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, first), &firstView))
	mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, replay), &replayView))
	if firstView.IdempotencyReplayed || !replayView.IdempotencyReplayed {
		t.Fatalf("expected replay=true on main alias retry: first=%+v replay=%+v", firstView, replayView)
	}
	if firstView.AuditRecordID != replayView.AuditRecordID || firstView.SHA256 != replayView.SHA256 {
		t.Fatalf("replay payload mismatch: first=%+v replay=%+v", firstView, replayView)
	}
}
