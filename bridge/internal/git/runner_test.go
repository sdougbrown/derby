package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var forbiddenSegments = []string{".git", "..", ".", "node_modules", "dist", "build", "vendor", "Pods", "DerivedData", ".build", ".gradle", ".ssh", ".aws", ".env", ".npmrc", ".pypirc", ".netrc"}

func gitCommand(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := exec.Command("/usr/bin/git", append([]string{"-C", root}, args...)...)
	command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, output)
	}
	return string(output)
}

func gitRepository(t *testing.T) (string, *Runner) {
	t.Helper()
	root := t.TempDir()
	gitCommand(t, root, "init", "-q", "-b", "main")
	gitCommand(t, root, "config", "user.name", "Derby Test")
	gitCommand(t, root, "config", "user.email", "derby@example.invalid")
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCommand(t, root, "add", "tracked.txt")
	gitCommand(t, root, "commit", "-q", "-m", "initial")
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	runner, err := NewRunner(state, forbiddenSegments, []string{".env."})
	if err != nil {
		t.Fatal(err)
	}
	return root, runner
}

func TestRunnerStatusIgnoresUpstreamTrackingHeaders(t *testing.T) {
	root, runner := gitRepository(t)
	head := strings.TrimSpace(gitCommand(t, root, "rev-parse", "HEAD"))
	gitCommand(t, root, "remote", "add", "origin", ".")
	gitCommand(t, root, "update-ref", "refs/remotes/origin/main", head)
	gitCommand(t, root, "branch", "--set-upstream-to=origin/main", "main")
	status, err := runner.Status(context.Background(), root)
	if err != nil {
		t.Fatalf("status with upstream: %v", err)
	}
	if status.Head.Branch != "main" || status.Head.CommitSHA != head || status.Head.Dirty {
		t.Fatalf("status=%+v", status)
	}
}

func TestRunnerStatusCollapsesLargeUntrackedTreesAndSnapshotStaysBounded(t *testing.T) {
	root, runner := gitRepository(t)
	generated := filepath.Join(root, "gen")
	if err := os.Mkdir(generated, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxStatusPaths+1; i++ {
		if err := os.WriteFile(filepath.Join(generated, fmt.Sprintf("f%05d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := runner.Snapshot(context.Background(), root)
	if err != nil || !snapshot.Dirty || snapshot.Branch != "main" || len(snapshot.CommitSHA) != 40 {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
	status, err := runner.Status(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Head.Dirty || len(status.Untracked) != 1 || status.Untracked[0] != "gen" {
		t.Fatalf("status=%+v", status)
	}
}

func TestRunnerStatusIgnoresUnknownBranchHeaders(t *testing.T) {
	state := t.TempDir()
	runner, err := NewRunner(state, forbiddenSegments, []string{".env."})
	if err != nil {
		t.Fatal(err)
	}
	output := []byte("# branch.oid " + strings.Repeat("a", 40) + "\x00# branch.head main\x00# branch.future value\x00")
	status, err := runner.parseStatus(output, false)
	if err != nil || status.Head.Branch != "main" || len(status.Head.CommitSHA) != 40 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestRunnerStatusDiffBranchesAndLog(t *testing.T) {
	root, runner := gitRepository(t)
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("base\nworking\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "staged.txt"), []byte("staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCommand(t, root, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, err := runner.Status(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if status.Head.Branch != "main" || len(status.Head.CommitSHA) != 40 || !status.Head.Dirty || len(status.Staged) != 1 || len(status.Unstaged) != 1 || len(status.Untracked) != 1 {
		t.Fatalf("status=%+v", status)
	}
	working, err := runner.Diff(context.Background(), root, "working", "tracked.txt")
	if err != nil || !strings.Contains(working.Text, "+working") || working.Truncated {
		t.Fatalf("working=%+v err=%v", working, err)
	}
	staged, err := runner.Diff(context.Background(), root, "staged", "staged.txt")
	if err != nil || !strings.Contains(staged.Text, "+staged") {
		t.Fatalf("staged=%+v err=%v", staged, err)
	}
	if _, err := runner.Diff(context.Background(), root, "working", ".git/config"); !errors.Is(err, ErrPathNotAllowed) {
		t.Fatalf("path err=%v", err)
	}
	branches, err := runner.Branches(context.Background(), root)
	if err != nil || branches.Current != "main" || len(branches.Items) != 1 || !branches.Items[0].IsHead {
		t.Fatalf("branches=%+v err=%v", branches, err)
	}
	log, more, err := runner.Log(context.Background(), root, 0, 2)
	if err != nil || more || len(log) != 1 || log[0].Subject != "initial" {
		t.Fatalf("log=%+v more=%v err=%v", log, more, err)
	}
}

func TestRunnerDiffFiltersChangedPaths(t *testing.T) {
	for _, scope := range []string{"working", "staged"} {
		t.Run(scope, func(t *testing.T) {
			root, runner := gitRepository(t)
			write := func(name, text string) {
				t.Helper()
				file := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(text+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write("src/README[é]?", "base")
			write("src/.env.local", "OLD_SECRET_MARKER")
			write("src/.derby-edit-temp", "EDIT_SECRET_MARKER")
			write("src/tree", "visible-deletion")
			if scope == "working" {
				// Git can represent a working-tree deletion, but not an untracked addition.
				write(`src/tre\e`, "INVALID_PATH_MARKER")
			}
			gitCommand(t, root, "add", "--", "src")
			gitCommand(t, root, "commit", "-qm", "seed changes")

			assertDiff := func(selector string, want ...string) {
				t.Helper()
				diff, err := runner.Diff(t.Context(), root, scope, selector)
				if err != nil || diff.Truncated || (len(want) == 0 && diff.Text != "") {
					t.Fatalf("%q: diff=%+v err=%v", selector, diff, err)
				}
				for _, marker := range want {
					if !strings.Contains(diff.Text, marker) {
						t.Errorf("%q: missing %q in %s", selector, marker, diff.Text)
					}
				}
				for _, secret := range []string{".env.local", ".env", ".derby-edit-temp", "SECRET_MARKER", "INVALID_PATH_MARKER"} {
					if strings.Contains(diff.Text, secret) {
						t.Errorf("%q: found %q in %s", selector, secret, diff.Text)
					}
				}
			}
			if err := os.Remove(filepath.Join(root, "src/.env.local")); err != nil {
				t.Fatal(err)
			}
			write("src/.derby-edit-temp", "NEW_SECRET_MARKER")
			if scope == "staged" {
				gitCommand(t, root, "add", "--", "src")
			}
			assertDiff("")
			assertDiff("src")

			write("src/README[é]?", "visible-update")
			if err := os.Remove(filepath.Join(root, "src/tree")); err != nil {
				t.Fatal(err)
			}
			write("src/tree/.env", "DESCENDANT_SECRET_MARKER")
			write(`src/tre\e`, "NEW_INVALID_PATH_MARKER")
			if scope == "staged" {
				gitCommand(t, root, "add", "--", "src")
			}
			assertDiff("", "+visible-update", "-visible-deletion")
			assertDiff("src", "+visible-update", "-visible-deletion")
			assertDiff("src/README[é]?", "+visible-update")
		})
	}
}

func TestRunnerDisablesConfiguredHelpersPagersHooksAndTextconv(t *testing.T) {
	root, runner := gitRepository(t)
	marker := filepath.Join(root, "helper-ran")
	for key, value := range map[string]string{
		"core.fsmonitor":     "touch " + marker,
		"diff.external":      "touch " + marker,
		"pager.diff":         "touch " + marker,
		"diff.evil.textconv": "touch " + marker,
	} {
		gitCommand(t, root, "config", key, value)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt diff=evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Status(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Diff(context.Background(), root, "working", "tracked.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("configured helper executed: %v", err)
	}
}

func TestRunnerSanitizesMaliciousNamesAndBoundsDiff(t *testing.T) {
	root, runner := gitRepository(t)
	if err := os.WriteFile(filepath.Join(root, "bad\nname"), []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env.local"), []byte("SECRET=value"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "visible"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, err := runner.Status(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Untracked) != 1 || status.Untracked[0] != "visible" {
		t.Fatalf("untracked=%q", status.Untracked)
	}
	large := strings.Repeat("old line\n", 140000)
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(large), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCommand(t, root, "add", "large.txt")
	gitCommand(t, root, "commit", "-q", "-m", "large")
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(strings.Repeat("new line\n", 140000)), 0o600); err != nil {
		t.Fatal(err)
	}
	diff, err := runner.Diff(context.Background(), root, "working", "large.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !diff.Truncated || len(diff.Text) > maxDiffBytes || !strings.HasPrefix(diff.Text, "diff --git") {
		t.Fatalf("len=%d truncated=%v", len(diff.Text), diff.Truncated)
	}
}

func TestRunnerRefusesSymlinkGitMetadataAndInitialRepository(t *testing.T) {
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	runner, err := NewRunner(state, forbiddenSegments, []string{".env."})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Status(context.Background(), root); !errors.Is(err, ErrRepositoryUnavailable) {
		t.Fatalf("symlink err=%v", err)
	}
	if err := os.Remove(filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	gitCommand(t, root, "init", "-q")
	if _, err := runner.Status(context.Background(), root); !errors.Is(err, ErrRepositoryUnavailable) {
		t.Fatalf("initial err=%v", err)
	}
	snapshot, err := runner.Snapshot(context.Background(), root)
	if err != nil || snapshot.CommitSHA != "" || snapshot.Branch == "" {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
}

func TestRunnerWorktreesParsesStatusMergedDetachedAndPrunable(t *testing.T) {
	root, runner := gitRepository(t)
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	linked := filepath.Join(parent, "linked")
	detached := filepath.Join(parent, "detached")
	gone := filepath.Join(parent, "gone")
	gitCommand(t, root, "worktree", "add", "-q", "-b", "feat/linked", linked)
	if err := os.WriteFile(filepath.Join(linked, "linked.txt"), []byte("linked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCommand(t, linked, "add", "linked.txt")
	gitCommand(t, linked, "-c", "user.name=Derby Test", "-c", "user.email=derby@example.invalid", "commit", "-q", "-m", "linked work")
	linkedHead := strings.TrimSpace(gitCommand(t, linked, "rev-parse", "HEAD"))
	gitCommand(t, root, "worktree", "add", "-q", "--detach", detached, "HEAD")
	gitCommand(t, root, "worktree", "add", "-q", "-b", "feat/gone", gone, "HEAD")
	if err := os.WriteFile(filepath.Join(linked, "tracked.txt"), []byte("base\nlinked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(linked, "staged.txt"), []byte("staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCommand(t, linked, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(linked, "untracked.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}

	items, err := runner.Worktrees(t.Context(), root)
	if err != nil {
		t.Fatalf("worktrees: %v", err)
	}
	if len(items) != 4 {
		t.Fatalf("items=%+v", items)
	}
	isMain, isLinked, isDetached, isGone := -1, -1, -1, -1
	for i, item := range items {
		switch {
		case item.IsMain:
			isMain = i
		case item.Name == "linked":
			isLinked = i
		case item.Name == "detached":
			isDetached = i
		case item.Name == "gone":
			isGone = i
		}
	}
	if isMain < 0 || isLinked < 0 || isDetached < 0 || isGone < 0 {
		t.Fatalf("items=%+v", items)
	}
	main := items[isMain]
	if main.ID != "main" || main.Path != canonicalRoot || main.Name != filepath.Base(canonicalRoot) || main.Branch != "main" || len(main.HeadSHA) != 40 || main.Dirty || main.Merged || main.Prunable {
		t.Fatalf("main=%+v", main)
	}
	canonicalLinked, err := filepath.EvalSymlinks(linked)
	if err != nil {
		t.Fatal(err)
	}
	linkedItem := items[isLinked]
	if linkedItem.ID != WorktreeID(canonicalLinked, false) || !strings.HasPrefix(linkedItem.ID, "wt_") || len(linkedItem.ID) != len("wt_")+12 {
		t.Fatalf("linked id=%q want=%q", linkedItem.ID, WorktreeID(canonicalLinked, false))
	}
	if linkedItem.Path != canonicalLinked || linkedItem.Branch != "feat/linked" || linkedItem.HeadSHA != linkedHead || !linkedItem.Dirty || linkedItem.ModifiedCount != 2 || linkedItem.UntrackedCount != 1 || linkedItem.Merged || linkedItem.Prunable {
		t.Fatalf("linked=%+v", linkedItem)
	}
	detachedItem := items[isDetached]
	if detachedItem.Branch != "" || detachedItem.HeadSHA != strings.TrimSpace(gitCommand(t, root, "rev-parse", "main")) || !detachedItem.Merged || detachedItem.Dirty || detachedItem.Prunable {
		t.Fatalf("detached=%+v", detachedItem)
	}
	goneItem := items[isGone]
	if !goneItem.Prunable || goneItem.Dirty || goneItem.ModifiedCount != 0 || goneItem.UntrackedCount != 0 || goneItem.Merged {
		t.Fatalf("gone=%+v", goneItem)
	}

	resolved, err := runner.ResolveWorktree(t.Context(), root, linkedItem.ID)
	if err != nil || resolved.Path != canonicalLinked || resolved.IsMain {
		t.Fatalf("resolve linked=%+v err=%v", resolved, err)
	}
	mainResolved, err := runner.ResolveWorktree(t.Context(), root, "main")
	if err != nil || !mainResolved.IsMain || mainResolved.Path != canonicalRoot {
		t.Fatalf("resolve main=%+v err=%v", mainResolved, err)
	}
	emptyResolved, err := runner.ResolveWorktree(t.Context(), root, "")
	if err != nil || !emptyResolved.IsMain || emptyResolved.Path != canonicalRoot {
		t.Fatalf("resolve empty=%+v err=%v", emptyResolved, err)
	}
	if _, err := runner.ResolveWorktree(t.Context(), root, "wt_000000000000"); !errors.Is(err, ErrWorktreeNotFound) {
		t.Fatalf("unknown resolve err=%v", err)
	}
	if _, err := runner.ResolveWorktree(t.Context(), root, goneItem.ID); !errors.Is(err, ErrWorktreeNotFound) {
		t.Fatalf("prunable resolve err=%v", err)
	}
	// Verify locked worktrees (both with and without --reason) still parse cleanly.
	gitCommand(t, root, "worktree", "lock", "--reason", "testing lock reason", linked)
	lockedItems, err := runner.Worktrees(t.Context(), root)
	if err != nil || len(lockedItems) != 4 {
		t.Fatalf("locked with reason worktrees len=%d err=%v", len(lockedItems), err)
	}
	gitCommand(t, root, "worktree", "unlock", linked)
	gitCommand(t, root, "worktree", "lock", linked)
	lockedItems, err = runner.Worktrees(t.Context(), root)
	if err != nil || len(lockedItems) != 4 {
		t.Fatalf("locked worktrees len=%d err=%v", len(lockedItems), err)
	}
}

func TestRunnerCreateAndRemoveWorktreeLifecycle(t *testing.T) {
	ctx := t.Context()
	root, runner := gitRepository(t)
	base := filepath.Join(t.TempDir(), "wt-base")

	target := filepath.Join(base, "repo-one")
	created, createdBranch, err := runner.CreateWorktree(ctx, root, target, "feat/one", "")
	if err != nil || !createdBranch {
		t.Fatalf("create worktree: createdBranch=%v err=%v", createdBranch, err)
	}
	canonicalTarget := CanonicalWorktreePath(target)
	if created.Path != canonicalTarget || created.Name != "repo-one" || created.Branch != "feat/one" || created.IsMain || created.Dirty || len(created.HeadSHA) != 40 {
		t.Fatalf("created=%+v", created)
	}
	if exists, err := runner.BranchExists(ctx, root, "feat/one"); err != nil || !exists {
		t.Fatalf("branch exists=%v err=%v", exists, err)
	}
	if _, _, err := runner.CreateWorktree(ctx, root, target, "feat/two", ""); !errors.Is(err, ErrWorktreeConflict) {
		t.Fatalf("existing target err=%v", err)
	}
	if _, _, err := runner.CreateWorktree(ctx, root, filepath.Join(base, "repo-two"), "feat/one", ""); !errors.Is(err, ErrWorktreeConflict) {
		t.Fatalf("checked-out branch err=%v", err)
	}
	if _, _, err := runner.CreateWorktree(ctx, root, filepath.Join(base, "repo-bad"), "bad branch", ""); !errors.Is(err, ErrInvalidBranch) {
		t.Fatalf("invalid branch err=%v", err)
	}

	gitCommand(t, root, "branch", "existing")
	reused, reusedCreated, err := runner.CreateWorktree(ctx, root, filepath.Join(base, "repo-existing"), "existing", "")
	if err != nil || reusedCreated {
		t.Fatalf("existing branch worktree: createdBranch=%v err=%v", reusedCreated, err)
	}
	if reused.Branch != "existing" || reused.ID == "" {
		t.Fatalf("reused=%+v", reused)
	}
	if deleted, err := runner.RemoveWorktree(ctx, root, reused, false, false); err != nil || deleted {
		t.Fatalf("remove existing branch worktree deleted=%v err=%v", deleted, err)
	}
	if exists, err := runner.BranchExists(ctx, root, "existing"); err != nil || !exists {
		t.Fatalf("existing branch must remain exists=%v err=%v", exists, err)
	}

	if deleted, err := runner.RemoveWorktree(ctx, root, created, false, true); err != nil || !deleted {
		t.Fatalf("clean remove deleted=%v err=%v", deleted, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("worktree path still present: %v", err)
	}
	if exists, err := runner.BranchExists(ctx, root, "feat/one"); err != nil || exists {
		t.Fatalf("deleted branch exists=%v err=%v", exists, err)
	}

	unmergedTarget := filepath.Join(base, "repo-unmerged")
	unmerged, _, err := runner.CreateWorktree(ctx, root, unmergedTarget, "feat/unmerged", "")
	if err != nil {
		t.Fatalf("create unmerged candidate: %v", err)
	}
	gitCommand(t, unmergedTarget, "-c", "user.name=Derby Test", "-c", "user.email=derby@example.invalid", "commit", "-q", "--allow-empty", "-m", "unmerged commit")
	if deleted, err := runner.RemoveWorktree(ctx, root, unmerged, false, true); err != nil || deleted {
		t.Fatalf("clean unmerged remove deleted=%v err=%v", deleted, err)
	}
	if _, err := os.Stat(unmergedTarget); !os.IsNotExist(err) {
		t.Fatalf("unmerged worktree path still present: %v", err)
	}
	if exists, err := runner.BranchExists(ctx, root, "feat/unmerged"); err != nil || !exists {
		t.Fatalf("unmerged branch must remain without force exists=%v err=%v", exists, err)
	}
	gitCommand(t, root, "branch", "-D", "feat/unmerged")

	dirtyTarget := filepath.Join(base, "repo-dirty")
	dirty, _, err := runner.CreateWorktree(ctx, root, dirtyTarget, "feat/dirty", "")
	if err != nil {
		t.Fatalf("create dirty candidate: %v", err)
	}
	gitCommand(t, dirtyTarget, "-c", "user.name=Derby Test", "-c", "user.email=derby@example.invalid", "commit", "-q", "--allow-empty", "-m", "unmerged branch commit")
	if err := os.WriteFile(filepath.Join(dirtyTarget, "tracked.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirtyTarget, "untracked.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var dirtyErr *WorktreeDirtyError
	if _, err := runner.RemoveWorktree(ctx, root, dirty, false, true); !errors.Is(err, ErrWorktreeDirty) || !errors.As(err, &dirtyErr) || dirtyErr.Modified != 1 || dirtyErr.Untracked != 1 {
		t.Fatalf("dirty refusal err=%v", err)
	}
	if _, err := os.Stat(dirtyTarget); err != nil {
		t.Fatalf("dirty worktree removed without force: %v", err)
	}
	if deleted, err := runner.RemoveWorktree(ctx, root, dirty, true, true); err != nil || !deleted {
		t.Fatalf("force purge deleted=%v err=%v", deleted, err)
	}
	if exists, err := runner.BranchExists(ctx, root, "feat/dirty"); err != nil || exists {
		t.Fatalf("force-deleted branch exists=%v err=%v", exists, err)
	}

	pruneTarget := filepath.Join(base, "repo-prune")
	pruned, _, err := runner.CreateWorktree(ctx, root, pruneTarget, "feat/prune", "")
	if err != nil {
		t.Fatalf("create prune candidate: %v", err)
	}
	if err := os.RemoveAll(pruneTarget); err != nil {
		t.Fatal(err)
	}
	listed, err := runner.Worktrees(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	prunable := false
	for _, item := range listed {
		if item.ID == pruned.ID && item.Prunable {
			prunable = true
		}
	}
	if !prunable {
		t.Fatalf("missing prunable entry: %+v", listed)
	}
	if deleted, err := runner.RemoveWorktree(ctx, root, pruned, false, true); err != nil || !deleted {
		t.Fatalf("prune cleanup deleted=%v err=%v", deleted, err)
	}
	if exists, err := runner.BranchExists(ctx, root, "feat/prune"); err != nil || exists {
		t.Fatalf("pruned branch exists=%v err=%v", exists, err)
	}

	main, err := runner.ResolveWorktree(ctx, root, "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RemoveWorktree(ctx, root, main, true, false); !errors.Is(err, ErrWorktreeConflict) {
		t.Fatalf("main refusal err=%v", err)
	}
}
