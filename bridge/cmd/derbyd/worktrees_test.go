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
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
	"github.com/sdougbrown/derby/bridge/internal/harness"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/room"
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
	resolver := newSessionDirResolver(bindings, func(_ context.Context, id string) (string, error) {
		dir, ok := knownDirs[id]
		if !ok {
			return "", os.ErrNotExist
		}
		return dir, nil
	})
	ext := derbyExtension{
		bindings:   bindings,
		catalog:    catalog,
		sessionDir: resolver.Lookup,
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
	mustReadFixture(t, bindings.Publish("s-legacy", "derby", ""))
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	mustReadFixture(t, err)
	oldDir := filepath.Join(workspace, "old")
	keepDir := filepath.Join(workspace, "keep")
	legacyDir := filepath.Join(workspace, "legacy")
	linkDir := filepath.Join(workspace, "symlink")
	for _, dir := range []string{oldDir, keepDir, legacyDir} {
		mustReadFixture(t, os.Mkdir(dir, 0o700))
	}
	mustReadFixture(t, os.Symlink(keepDir, linkDir))

	gate := testGate(t, bindings, func() ([]projects.ProjectRecord, error) { return nil, nil }, t.TempDir(), "")
	row := func(id, dir string) fakeListRow {
		raw, err := json.Marshal(map[string]any{"session_id": id, "working_dir": dir, "mode": "logged", "created_at": "t", "open": false})
		mustReadFixture(t, err)
		return fakeListRow{id: id, raw: string(raw)}
	}

	conn1, ws1 := startGateProxy(t, gate)
	serveFakeListPages(t, conn1, []fakeListRow{
		row("s-old", oldDir),
		row("s-keep", keepDir),
		row("s-legacy", legacyDir),
		row("s-link", linkDir),
		row("s-rel", "relative/path"),
	}, 10)
	req1, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "l1", "method": "session/list", "params": map[string]any{"limit": 10}})
	mustReadFixture(t, err)
	writeWSFrame(t, ws1, string(req1))
	if reply := decodeTestFrame(t, readWSFrame(t, ws1)); reply.Error != nil {
		t.Fatalf("session/list 1: %+v", reply.Error)
	}
	ctx := t.Context()
	if got := gate.sessionDirs.Lookup(ctx, "s-old"); got != oldDir {
		t.Fatalf("after sweep 1: s-old=%q want %q", got, oldDir)
	}
	if got := gate.sessionDirs.Lookup(ctx, "s-keep"); got != keepDir {
		t.Fatalf("after sweep 1: s-keep=%q want %q", got, keepDir)
	}
	if got := gate.sessionDirs.Lookup(ctx, "s-link"); got != "" {
		t.Fatalf("expected symlinked dir rejected, got %q", got)
	}
	if got := gate.sessionDirs.Lookup(ctx, "s-rel"); got != "" {
		t.Fatalf("expected relative dir rejected, got %q", got)
	}
	if row, ok := bindings.Lookup("s-legacy"); !ok || row.Dir != legacyDir {
		t.Fatalf("expected s-legacy backfilled durably into Binding.Dir, got ok=%v row=%+v", ok, row)
	}

	conn2, ws2 := startGateProxy(t, gate)
	serveFakeListPages(t, conn2, []fakeListRow{row("s-keep", keepDir)}, 5)
	req2, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "l2", "method": "session/list", "params": map[string]any{"limit": 5}})
	mustReadFixture(t, err)
	writeWSFrame(t, ws2, string(req2))
	if reply := decodeTestFrame(t, readWSFrame(t, ws2)); reply.Error != nil {
		t.Fatalf("session/list 2: %+v", reply.Error)
	}
	if got := gate.sessionDirs.Lookup(ctx, "s-old"); got != "" {
		t.Fatalf("expected s-old evicted after full sweep, got %q", got)
	}
	if got := gate.sessionDirs.Lookup(ctx, "s-keep"); got != keepDir {
		t.Fatalf("expected s-keep retained, got %q", got)
	}
	if got := gate.sessionDirs.Lookup(ctx, "s-legacy"); got != legacyDir {
		t.Fatalf("expected s-legacy still resolved from durable Binding.Dir, got %q", got)
	}
	// Verify gone directory stays visible for bindings attribution but refused by Resolve,
	// and a nonexistent path under a symlinked parent is still rejected.
	mustReadFixture(t, os.RemoveAll(keepDir))
	if got := gate.sessionDirs.Lookup(ctx, "s-keep"); got != keepDir {
		t.Fatalf("expected deleted dir retained for worktree_gone lookup, got %q", got)
	}
	if _, err := gate.sessionDirs.Resolve(ctx, "s-keep"); !errors.Is(err, ledger.ErrUnsafe) {
		t.Fatalf("expected Resolve to refuse deleted dir with ErrUnsafe, got %v", err)
	}
	if got, _ := validateObservedSessionDir(filepath.Join(linkDir, "gone-child")); got != "" {
		t.Fatalf("expected nonexistent path under symlinked parent rejected, got %q", got)
	}

	// Verify cold-start seed runs once via listAll, backfills legacy bindings, and caches unbound rows.
	coldBindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "cold-bindings.json"))
	mustReadFixture(t, err)
	mustReadFixture(t, coldBindings.Publish("cold-legacy", "derby", ""))
	listCalls := 0
	cold := newSessionDirResolver(coldBindings, nil)
	cold.listAll = func(context.Context) (map[string]string, error) {
		listCalls++
		return map[string]string{
			"cold-legacy":  legacyDir,
			"cold-unbound": oldDir,
		}, nil
	}
	if got := cold.Lookup(ctx, "cold-legacy"); got != legacyDir {
		t.Fatalf("cold-legacy=%q want %q", got, legacyDir)
	}
	if got := cold.Lookup(ctx, "cold-unbound"); got != oldDir {
		t.Fatalf("cold-unbound=%q want %q", got, oldDir)
	}
	if got := cold.Lookup(ctx, "cold-missing"); got != "" {
		t.Fatalf("cold-missing=%q want empty", got)
	}
	if listCalls != 1 {
		t.Fatalf("listCalls=%d want 1", listCalls)
	}
	if row, ok := coldBindings.Lookup("cold-legacy"); !ok || row.Dir != legacyDir {
		t.Fatalf("cold-legacy not backfilled: ok=%v row=%+v", ok, row)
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

func TestWorktreeCreateRemoveRPCAndBusyRefusal(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	ext := derbyExtension{catalog: seedReadCatalog(t, cfg, root)}
	got, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.create_worktree", map[string]any{
		"project_id": "derby", "name": "linked", "branch": "feat/linked",
	})
	if rpcErr != nil {
		t.Fatalf("create_worktree: %+v", rpcErr)
	}
	var created struct {
		Worktree struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Branch  string `json:"branch"`
			Path    string `json:"path_display"`
			IsMain  bool   `json:"is_main"`
			HeadSHA string `json:"head_sha"`
		} `json:"worktree"`
	}
	mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, got), &created))
	target := filepath.Join(cfg.Roots.WorkspaceRoot, "_wt", "derby-linked")
	if created.Worktree.ID == "" || created.Worktree.ID == "main" || created.Worktree.Name != "derby-linked" || created.Worktree.Branch != "feat/linked" || created.Worktree.IsMain || len(created.Worktree.HeadSHA) != 40 {
		t.Fatalf("created=%+v target=%s", created.Worktree, target)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("created worktree path: %v", err)
	}

	if _, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.create_worktree", map[string]any{
		"project_id": "derby", "name": "linked",
	}); rpcErr == nil || rpcDataCode(rpcErr.Data) != "conflict" {
		t.Fatalf("duplicate create refusal = %+v", rpcErr)
	}
	if _, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.create_worktree", map[string]any{
		"project_id": "derby", "name": "bad..name",
	}); rpcErr == nil || rpcDataCode(rpcErr.Data) != "invalid_request" {
		t.Fatalf("bad name refusal = %+v", rpcErr)
	}

	writeReadFixture(t, target, "README.md", "Changed\n")
	writeReadFixture(t, target, "untracked.txt", "New\n")
	if _, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.remove_worktree", map[string]any{
		"project_id": "derby", "worktree_id": created.Worktree.ID,
	}); rpcErr == nil || rpcDataCode(rpcErr.Data) != "worktree_dirty" || !strings.Contains(rpcErr.Message, "1 modified and 1 untracked") || !strings.Contains(string(rpcErr.Data), "1 modified and 1 untracked") {
		t.Fatalf("dirty refusal = %+v", rpcErr)
	}

	busyCalls := 0
	ext.liveSessionsInDir = func(_ context.Context, dir string) (int, error) {
		busyCalls++
		if derbygit.CanonicalWorktreePath(dir) == derbygit.CanonicalWorktreePath(target) {
			return 1, nil
		}
		return 0, nil
	}
	if _, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.remove_worktree", map[string]any{
		"project_id": "derby", "worktree_id": created.Worktree.ID, "force": true, "delete_branch": true,
	}); rpcErr == nil || rpcDataCode(rpcErr.Data) != "worktree_busy" {
		t.Fatalf("busy refusal with force = %+v", rpcErr)
	}
	if busyCalls == 0 {
		t.Fatal("live session check was skipped")
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("busy worktree was removed: %v", err)
	}

	ext.liveSessionsInDir = func(context.Context, string) (int, error) { return 0, nil }
	removed, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.remove_worktree", map[string]any{
		"project_id": "derby", "worktree_id": created.Worktree.ID, "force": true, "delete_branch": true,
	})
	if rpcErr != nil {
		t.Fatalf("force remove: %+v", rpcErr)
	}
	var result struct {
		Removed       bool `json:"removed"`
		BranchDeleted bool `json:"branch_deleted"`
	}
	mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, removed), &result))
	if !result.Removed || !result.BranchDeleted {
		t.Fatalf("remove result = %+v", result)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("worktree path remains: %v", err)
	}
	if branches := gitReadFixture(t, root, "branch", "--list", "feat/linked"); strings.Contains(branches, "feat/linked") {
		t.Fatalf("branch remains: %q", branches)
	}

	for _, tc := range []struct {
		params map[string]any
		code   string
	}{
		{map[string]any{"project_id": "derby", "worktree_id": "main"}, "invalid_request"},
		{map[string]any{"project_id": "derby", "worktree_id": "wt_000000000000"}, "not_found"},
		{map[string]any{"project_id": "unknown", "worktree_id": "wt_000000000000"}, "not_found"},
	} {
		if _, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.remove_worktree", tc.params); rpcErr == nil || rpcDataCode(rpcErr.Data) != tc.code {
			t.Fatalf("remove %v refusal = %+v, want %s", tc.params, rpcErr, tc.code)
		}
	}
}

func TestWorktreeCreateHookRunsAndRollsBackOnFailure(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := filepath.Join(t.TempDir(), "post-create")
	script := "#!/bin/sh\nprintf '%s\\n%s\\n' \"$1\" \"$2\" > " + marker + "\n"
	mustReadFixture(t, os.WriteFile(hook, []byte(script), 0o755))
	cfg.Worktrees.PostCreateHook = hook
	ext := derbyExtension{catalog: seedReadCatalog(t, cfg, root)}
	got, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.create_worktree", map[string]any{
		"project_id": "derby", "name": "hooked",
	})
	if rpcErr != nil {
		t.Fatalf("hooked create: %+v", rpcErr)
	}
	var created struct {
		Worktree struct {
			Path string `json:"path_display"`
		} `json:"worktree"`
	}
	mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, got), &created))
	recorded, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("hook marker: %v", err)
	}
	if !strings.Contains(string(recorded), root) || !strings.Contains(string(recorded), filepath.Join(cfg.Roots.WorkspaceRoot, "_wt", "derby-hooked")) {
		t.Fatalf("hook args = %q", recorded)
	}

	failRoot, _ := readFixtureCheckout(t)
	failCfg := readFixtureConfig(t, failRoot)
	failing := filepath.Join(t.TempDir(), "failing-hook")
	mustReadFixture(t, os.WriteFile(failing, []byte("#!/bin/sh\necho boom >&2\nexit 3\n"), 0o755))
	failCfg.Worktrees.PostCreateHook = failing
	failExt := derbyExtension{catalog: seedReadCatalog(t, failCfg, failRoot)}
	_, rpcErr = dispatchWorktreeRPC(t, failExt, "derby/git.create_worktree", map[string]any{
		"project_id": "derby", "name": "failing",
	})
	if rpcErr == nil || rpcDataCode(rpcErr.Data) != "service_unavailable" || !strings.Contains(rpcErr.Message, "boom") {
		t.Fatalf("hook failure refusal = %+v", rpcErr)
	}
	failTarget := filepath.Join(failCfg.Roots.WorkspaceRoot, "_wt", "derby-failing")
	if _, err := os.Stat(failTarget); !os.IsNotExist(err) {
		t.Fatalf("hook failure left worktree: %v", err)
	}
	if branches := gitReadFixture(t, failRoot, "branch", "--list", "failing"); strings.Contains(branches, "failing") {
		t.Fatalf("hook failure left branch: %q", branches)
	}

	if _, rpcErr := dispatchWorktreeRPC(t, failExt, "derby/git.create_worktree", map[string]any{
		"project_id": "derby", "name": "nohook", "run_hook": false,
	}); rpcErr != nil {
		t.Fatalf("run_hook false: %+v", rpcErr)
	}
}

func TestWorktreeSelectorAcrossSessionHarnessAndRoomCreate(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	catalog := seedReadCatalog(t, cfg, root)
	ext := derbyExtension{catalog: catalog}
	linked := filepath.Join(cfg.Roots.WorkspaceRoot, "_wt", "derby-linked")
	wt, apiErr := catalog.CreateWorktree(t.Context(), "derby", api.CreateWorktreeRequest{Name: "linked"})
	if apiErr != nil {
		t.Fatalf("create worktree: %+v", apiErr)
	}
	if _, err := os.Stat(linked); err != nil {
		t.Fatalf("linked worktree missing: %v", err)
	}
	selector := "derby:" + wt.ID
	resolver, err := derbygit.NewReadRunner(cfg.Validation.Project.ForbiddenPathSegments, cfg.Validation.Project.ForbiddenPathPrefixes)
	mustReadFixture(t, err)
	project := testGateProject(t, "derby", root)
	listProjects := func() ([]projects.ProjectRecord, error) { return []projects.ProjectRecord{project}, nil }

	gate := testGate(t, mustBindings(t), listProjects, privateTestRoot(t), "")
	gate.worktrees = resolver
	conn, ws := startGateProxy(t, gate)
	result := `{"session_id":"s-wt","name":"linked run","mode":"logged","working_dir":` + quoteJSON(t, linked) + `}`
	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"c1","method":"session/create","params":{"working_dir":`+quoteJSON(t, selector)+`}}`)
	reqID, method, params := decodeGateRequest(t, awaitUpstreamWrite(t, conn))
	if method != "session/create" || gateParamString(t, params, "working_dir") != linked {
		t.Fatalf("session/create forwarded method=%q params=%v", method, params)
	}
	conn.send(t, `{"jsonrpc":"2.0","id":`+string(reqID)+`,"result":`+result+`}`)
	reply := decodeTestFrame(t, readWSFrame(t, ws))
	if reply.Error != nil {
		t.Fatalf("session/create reply: %+v", reply.Error)
	}
	binding, ok := gate.bindings.Lookup("s-wt")
	if !ok || binding.ProjectID != "derby" || binding.Dir != linked {
		t.Fatalf("session binding = %+v ok=%v", binding, ok)
	}

	driver := &cmdRoomDriver{}
	roomManager, err := room.NewManager(context.Background(), room.Options{StateRoot: t.TempDir(), Driver: driver, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	mustReadFixture(t, err)
	t.Cleanup(func() { _ = roomManager.Close() })
	roomGate := testGate(t, mustBindings(t), listProjects, privateTestRoot(t), "")
	roomGate.worktrees = resolver
	roomExt := derbyExtension{bindings: roomGate.bindings.(*store.Bindings), room: newRoomSurface(roomManager, roomGate)}
	paramsRaw, _ := json.Marshal(map[string]any{
		"name": "worktree room", "working_dir": selector,
		"heads": []any{map[string]any{"name": "a", "harness": "poo"}},
	})
	roomResult, rerr := roomExt.Dispatch("derby/room.create", paramsRaw, nil)
	if rerr != nil {
		t.Fatalf("room.create worktree selector: %+v", rerr)
	}
	encoded, _ := json.Marshal(roomResult)
	var created struct {
		Room struct {
			ProjectID  string `json:"project_id"`
			WorkingDir string `json:"working_dir"`
		} `json:"room"`
	}
	mustReadFixture(t, json.Unmarshal(encoded, &created))
	if created.Room.ProjectID != "derby" || created.Room.WorkingDir != linked {
		t.Fatalf("room detail = %+v", created.Room)
	}

	// derby/harness.create uses the same gate selector resolution.
	fs := avenortest.NewAt(t, filepath.Join(privateTestRoot(t), "avenor", "derby.sock"))
	engine, err := harness.NewManager(context.Background(), harness.Options{StateRoot: privateTestRoot(t), Supervisor: &cmdEngineSupervisor{fs: fs}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	mustReadFixture(t, err)
	t.Cleanup(func() { _ = engine.Close() })
	gate.engine = engine
	harnessRouter := &avenorRouter{engine: engine, gate: gate, bindings: gate.bindings}
	harnessParams, _ := json.Marshal(map[string]any{"harness": "agy", "working_dir": selector})
	target := nilHarnessTarget{}
	harnessResult, herr := harnessRouter.create(harnessParams, target)
	if herr != nil {
		t.Fatalf("harness.create worktree selector: %+v", herr)
	}
	encoded, _ = json.Marshal(harnessResult)
	var info struct {
		SessionID string `json:"session_id"`
	}
	mustReadFixture(t, json.Unmarshal(encoded, &info))
	row, ok := gate.bindings.Lookup(info.SessionID)
	if !ok || row.ProjectID != "derby" || row.Dir != linked {
		t.Fatalf("harness binding = %+v ok=%v", row, ok)
	}
	_ = ext
}

type nilHarnessTarget struct{}

func (nilHarnessTarget) Notify(string, any) error { return nil }

func mustBindings(t *testing.T) *store.Bindings {
	t.Helper()
	bindings, err := store.OpenBindings(filepath.Join(t.TempDir(), "bindings.json"))
	mustReadFixture(t, err)
	return bindings
}

func TestLiveSessionCountInDirAndDirWithin(t *testing.T) {
	base := t.TempDir()
	wt := filepath.Join(base, "wt")
	sub := filepath.Join(wt, "nested")
	sibling := filepath.Join(base, "wt-other")
	mustReadFixture(t, os.MkdirAll(sub, 0o700))
	mustReadFixture(t, os.MkdirAll(sibling, 0o700))

	if !dirWithin(wt, wt) {
		t.Fatal("exact dir must be within itself")
	}
	if !dirWithin(sub, wt) {
		t.Fatal("nested subdir must be within worktree")
	}
	if dirWithin(sibling, wt) {
		t.Fatal("sibling prefix dir must not match worktree")
	}
	if dirWithin(base, wt) {
		t.Fatal("parent dir must not match worktree")
	}

	// Fake unix-socket poo server serving two live_only pages.
	sockPath := filepath.Join(t.TempDir(), "poo.sock")
	ln, err := net.Listen("unix", sockPath)
	mustReadFixture(t, err)
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		scanner := bufio.NewScanner(conn)
		writeResp := func(id json.RawMessage, res any) {
			raw, _ := json.Marshal(res)
			line := `{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + string(raw) + "}\n"
			_, _ = conn.Write([]byte(line))
		}
		page := 0
		for scanner.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params struct {
					LiveOnly bool   `json:"live_only"`
					Before   string `json:"before"`
				} `json:"params"`
			}
			if json.Unmarshal(scanner.Bytes(), &req) != nil {
				continue
			}
			switch req.Method {
			case "poo/initialize":
				writeResp(req.ID, map[string]any{"protocol_version": 1, "build": map[string]any{"name": "poo", "version": "1.0"}})
			case "session/list":
				if !req.Params.LiveOnly {
					t.Errorf("expected live_only=true")
				}
				page++
				if page == 1 {
					writeResp(req.ID, map[string]any{
						"sessions": []map[string]any{
							{"session_id": "s3", "working_dir": wt, "live": true},
							{"session_id": "s2", "working_dir": sibling, "live": true},
							{"session_id": "av-dup", "working_dir": wt, "live": true},
						},
						"has_more": true,
					})
				} else {
					writeResp(req.ID, map[string]any{
						"sessions": []map[string]any{
							{"session_id": "s1", "working_dir": sub, "live": true},
							{"session_id": "s0", "working_dir": wt, "live": false},
						},
						"has_more": false,
					})
				}
			}
		}
	}()

	fs := avenortest.NewAt(t, filepath.Join(privateTestRoot(t), "avenor", "derby.sock"))
	engine, err := harness.NewManager(context.Background(), harness.Options{StateRoot: privateTestRoot(t), Supervisor: &cmdEngineSupervisor{fs: fs}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	mustReadFixture(t, err)
	t.Cleanup(func() { _ = engine.Close() })
	liveWT, herr := engine.Create(t.Context(), harness.CreateRequest{Harness: harness.HarnessAgy, WorkingDir: wt}, nilHarnessTarget{})
	if herr != nil {
		t.Fatalf("engine.Create in wt: %+v", herr)
	}
	liveSibling, herr := engine.Create(t.Context(), harness.CreateRequest{Harness: harness.HarnessAgy, WorkingDir: sibling}, nilHarnessTarget{})
	if herr != nil {
		t.Fatalf("engine.Create in sibling: %+v", herr)
	}
	if _, herr := engine.Create(t.Context(), harness.CreateRequest{Harness: harness.HarnessAgy, WorkingDir: wt}, nilHarnessTarget{}); herr != nil {
		t.Fatalf("engine.Create idle in wt: %+v", herr)
	}
	for _, sessionID := range []string{liveWT.SessionID, liveSibling.SessionID} {
		promptRaw, err := json.Marshal(map[string]any{"session_id": sessionID, "text": "hi"})
		mustReadFixture(t, err)
		if _, herr := engine.Dispatch("run/prompt", promptRaw, nilHarnessTarget{}); herr != nil {
			t.Fatalf("engine.Dispatch prompt %s: %+v", sessionID, herr)
		}
	}

	gate, err := newSessionGate(mustBindings(t), func() ([]projects.ProjectRecord, error) { return nil, nil }, privateTestRoot(t), "", new(admissions))
	mustReadFixture(t, err)
	releaseClaim := gate.claimDir(sub)

	counter := liveSessionCountInDir(engine, sockPath, "test", gate.claimedCountInDir)
	count, err := counter(t.Context(), wt)
	if err != nil {
		t.Fatalf("liveSessionCountInDir: %v", err)
	}
	if count != 4 {
		t.Fatalf("live count=%d want 4 (2 poo + 1 live engine + 1 active claim in-tree)", count)
	}
	releaseClaim()
	if got := gate.claimedCountInDir(wt); got != 0 {
		t.Fatalf("claimedCountInDir after release=%d want 0", got)
	}

	// Unreachable socket fails closed rather than returning 0.
	broken := liveSessionCountInDir(nil, filepath.Join(t.TempDir(), "missing.sock"), "test", nil)
	if _, err := broken(t.Context(), wt); err == nil {
		t.Fatal("expected error when poo socket is unreachable")
	}
}

func TestResolveWorkingDirSelectorEdges(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	resolver, err := derbygit.NewReadRunner(cfg.Validation.Project.ForbiddenPathSegments, cfg.Validation.Project.ForbiddenPathPrefixes)
	mustReadFixture(t, err)
	project := testGateProject(t, "derby", root)
	listProjects := func() ([]projects.ProjectRecord, error) { return []projects.ProjectRecord{project}, nil }

	gate := testGate(t, mustBindings(t), listProjects, privateTestRoot(t), "")
	gate.worktrees = resolver

	for _, bad := range []string{":wt_123", "derby:", ":"} {
		if _, _, _, rpcErr := gate.resolveWorkingDir(bad); rpcErr == nil || rpcErr.Code != codeInvalidParams {
			t.Fatalf("selector %q: err=%+v want invalid_params", bad, rpcErr)
		}
	}
	if _, _, _, rpcErr := gate.resolveWorkingDir("unknown:wt_0123456789ab"); rpcErr == nil || !strings.Contains(string(rpcErr.Data), `"not_found"`) {
		t.Fatalf("unknown project selector: err=%+v", rpcErr)
	}
	if _, _, _, rpcErr := gate.resolveWorkingDir("derby:wt_000000000000"); rpcErr == nil || !strings.Contains(string(rpcErr.Data), `"not_found"`) {
		t.Fatalf("unknown worktree selector: err=%+v", rpcErr)
	}
	projectID, dir, ws, rpcErr := gate.resolveWorkingDir("derby:main")
	if rpcErr != nil || projectID != "derby" || dir != project.RootPath || ws != "" {
		t.Fatalf("derby:main => (%q,%q,%q,%+v)", projectID, dir, ws, rpcErr)
	}

	nilResolverGate := testGate(t, mustBindings(t), listProjects, privateTestRoot(t), "")
	if _, _, _, rpcErr := nilResolverGate.resolveWorkingDir("derby:wt_0123456789ab"); rpcErr == nil || !strings.Contains(string(rpcErr.Data), `"service_unavailable"`) {
		t.Fatalf("nil resolver selector: err=%+v", rpcErr)
	}

	// Catalog-backed cached resolver hits the warm index without touching git.
	catalog := seedReadCatalog(t, cfg, root)
	wt, apiErr := catalog.CreateWorktree(t.Context(), "derby", api.CreateWorktreeRequest{Name: "cached-sel"})
	if apiErr != nil {
		t.Fatalf("CreateWorktree: %+v", apiErr)
	}
	if _, apiErr := catalog.RegisteredWorktrees(t.Context()); apiErr != nil {
		t.Fatalf("RegisteredWorktrees warm: %+v", apiErr)
	}
	cachedGate := testGate(t, mustBindings(t), listProjects, privateTestRoot(t), "")
	cachedGate.cachedWorktree = catalog.CachedWorktreePath
	pid, resolvedPath, _, rpcErr := cachedGate.resolveWorkingDir("derby:" + wt.ID)
	if rpcErr != nil || pid != "derby" || resolvedPath != filepath.Join(cfg.Roots.WorkspaceRoot, "_wt", "derby-cached-sel") {
		t.Fatalf("cached resolver => (%q,%q,%+v)", pid, resolvedPath, rpcErr)
	}
}

func TestWorktreeCreateHookTimeoutRollsBack(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	hookPath := filepath.Join(t.TempDir(), "slow-hook.sh")
	mustReadFixture(t, os.WriteFile(hookPath, []byte("#!/bin/sh\nsleep 30\n"), 0o700))
	cfg.Worktrees.PostCreateHook = hookPath
	cfg.Worktrees.PostCreateTimeoutSeconds = 5

	catalog := seedReadCatalog(t, cfg, root)
	_, apiErr := catalog.CreateWorktree(t.Context(), "derby", api.CreateWorktreeRequest{Name: "timeout-wt", Branch: "feat/timeout-wt"})
	if apiErr == nil || apiErr.Code != "service_unavailable" || !strings.Contains(apiErr.Message, "timed out") {
		t.Fatalf("timeout apiErr=%+v", apiErr)
	}
	target := filepath.Join(cfg.Roots.WorkspaceRoot, "_wt", "derby-timeout-wt")
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("timed-out worktree was not rolled back: %v", err)
	}
	runner, err := derbygit.NewReadRunner(cfg.Validation.Project.ForbiddenPathSegments, cfg.Validation.Project.ForbiddenPathPrefixes)
	mustReadFixture(t, err)
	if exists, err := runner.BranchExists(t.Context(), root, "feat/timeout-wt"); err != nil || exists {
		t.Fatalf("timed-out branch was not rolled back: exists=%v err=%v", exists, err)
	}
}

func TestWorktreeCreateHookRejectsUnsafeHooks(t *testing.T) {
	hookDir := t.TempDir()
	marker := filepath.Join(hookDir, "ran.marker")
	script := []byte("#!/bin/sh\necho ran > " + marker + "\n")

	missingPath := filepath.Join(hookDir, "missing-hook.sh")

	nonExecPath := filepath.Join(hookDir, "non-exec.sh")
	mustReadFixture(t, os.WriteFile(nonExecPath, script, 0o600))

	execTarget := filepath.Join(hookDir, "exec-target.sh")
	mustReadFixture(t, os.WriteFile(execTarget, script, 0o700))
	symlinkPath := filepath.Join(hookDir, "symlink-hook.sh")
	mustReadFixture(t, os.Symlink(execTarget, symlinkPath))

	worldWritablePath := filepath.Join(hookDir, "world-writable.sh")
	mustReadFixture(t, os.WriteFile(worldWritablePath, script, 0o700))
	mustReadFixture(t, os.Chmod(worldWritablePath, 0o777))

	cases := []struct {
		name     string
		hookPath string
		wantMsg  string
	}{
		{name: "missing", hookPath: missingPath, wantMsg: "no such file"},
		{name: "non-executable", hookPath: nonExecPath, wantMsg: "executable regular file"},
		{name: "symlink", hookPath: symlinkPath, wantMsg: "executable regular file"},
		{name: "world-writable", hookPath: worldWritablePath, wantMsg: "executable regular file"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := readFixtureCheckout(t)
			cfg := readFixtureConfig(t, root)
			cfg.Worktrees.PostCreateHook = tc.hookPath
			ext := derbyExtension{catalog: seedReadCatalog(t, cfg, root)}

			wtName := "unsafe-" + tc.name
			branch := "feat/" + wtName
			_, rpcErr := dispatchWorktreeRPC(t, ext, "derby/git.create_worktree", map[string]any{
				"project_id": "derby",
				"name":       wtName,
				"branch":     branch,
			})
			if rpcErr == nil || rpcDataCode(rpcErr.Data) != "service_unavailable" || !strings.Contains(rpcErr.Message, tc.wantMsg) {
				t.Fatalf("%s create_worktree rpcErr=%+v want service_unavailable containing %q", tc.name, rpcErr, tc.wantMsg)
			}
			target := filepath.Join(cfg.Roots.WorkspaceRoot, "_wt", "derby-"+wtName)
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatalf("%s worktree was not rolled back: %v", tc.name, err)
			}
			runner, err := derbygit.NewReadRunner(cfg.Validation.Project.ForbiddenPathSegments, cfg.Validation.Project.ForbiddenPathPrefixes)
			mustReadFixture(t, err)
			if exists, err := runner.BranchExists(t.Context(), root, branch); err != nil || exists {
				t.Fatalf("%s branch was not rolled back: exists=%v err=%v", tc.name, exists, err)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("%s unsafe hook executed unexpectedly", tc.name)
			}
		})
	}
}
