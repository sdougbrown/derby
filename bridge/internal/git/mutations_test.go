package git

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunnerStageUnstageAndCommitUseSafeAtomicIndex(t *testing.T) {
	root, runner := gitRepository(t)
	ctx := context.Background()
	head, err := runner.HeadSHA(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "filter-ran")
	gitCommand(t, root, "config", "filter.evil.clean", "touch "+marker)
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt filter=evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("approved content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	paths, err := runner.Stage(ctx, root, head, []string{"tracked.txt"})
	if err != nil || len(paths) != 1 {
		t.Fatalf("paths=%v err=%v", paths, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("clean filter executed: %v", err)
	}
	cached := gitCommand(t, root, "show", ":tracked.txt")
	if cached != "approved content\n" {
		t.Fatalf("cached=%q", cached)
	}
	if _, err := runner.Unstage(ctx, root, head, []string{"tracked.txt"}); err != nil {
		t.Fatal(err)
	}
	if cached := gitCommand(t, root, "show", ":tracked.txt"); cached != "base\n" {
		t.Fatalf("unstaged=%q", cached)
	}
	if _, err := runner.Stage(ctx, root, head, []string{"tracked.txt"}); err != nil {
		t.Fatal(err)
	}
	hookMarker := filepath.Join(root, "hook-ran")
	hook := filepath.Join(root, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+hookMarker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	gitCommand(t, root, "config", "commit.gpgSign", "true")
	gitCommand(t, root, "config", "gpg.program", "touch "+hookMarker)
	commit, err := runner.Commit(ctx, root, head, "safe local commit")
	if err != nil || len(commit) != 40 {
		t.Fatalf("commit=%q err=%v", commit, err)
	}
	if subject := strings.TrimSpace(gitCommand(t, root, "log", "-1", "--format=%s")); subject != "safe local commit" {
		t.Fatalf("subject=%q", subject)
	}
	if _, err := os.Stat(hookMarker); !os.IsNotExist(err) {
		t.Fatalf("hook or signer executed: %v", err)
	}
	if _, err := runner.Commit(ctx, root, head, "stale"); !errors.Is(err, ErrStaleHead) {
		t.Fatalf("stale err=%v", err)
	}
}

func TestRunnerStageFailureLeavesIndexUnchanged(t *testing.T) {
	root, runner := gitRepository(t)
	head, err := runner.HeadSHA(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	beforeHash := sha256.Sum256(before)
	if err := os.WriteFile(filepath.Join(root, "valid.txt"), []byte("valid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "unsafe")); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Stage(context.Background(), root, head, []string{"valid.txt", "unsafe"}); err == nil {
		t.Fatal("unsafe stage succeeded")
	}
	after, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(after) != beforeHash {
		t.Fatal("index changed after failed multi-path stage")
	}
}

func TestRunnerUnstageRestoresDeletionAndNewFile(t *testing.T) {
	root, runner := gitRepository(t)
	head, _ := runner.HeadSHA(context.Background(), root)
	if err := os.Remove(filepath.Join(root, "tracked.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Stage(context.Background(), root, head, []string{"tracked.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Stage(context.Background(), root, head, []string{"new.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Unstage(context.Background(), root, head, []string{"tracked.txt", "new.txt"}); err != nil {
		t.Fatal(err)
	}
	if value := gitCommand(t, root, "show", ":tracked.txt"); value != "base\n" {
		t.Fatalf("tracked=%q", value)
	}
	command := exec.Command("/usr/bin/git", "-C", root, "show", ":new.txt")
	if err := command.Run(); err == nil {
		t.Fatal("new path remained staged")
	}
}
