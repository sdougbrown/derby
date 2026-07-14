package source

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var testForbiddenSegments = []string{".git", "..", ".", "node_modules", "dist", "build", "vendor", "Pods", "DerivedData", ".build", ".gradle", ".ssh", ".aws", ".env", ".npmrc", ".pypirc", ".netrc"}

func openTestBrowser(t *testing.T, root string, max int) *Browser {
	t.Helper()
	browser, err := Open(root, testForbiddenSegments, []string{".env."}, max)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	return browser
}

func TestBrowserListsAndReadsOnlyAllowedUTF8RegularFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "pkg"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "main.go"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".git", "node_modules"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".env.local"), []byte("SECRET=x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "pkg", "main.go"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	browser := openTestBrowser(t, root, 1<<20)
	entries, err := browser.List("")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Path != "pkg" || entries[0].Kind != "directory" {
		t.Fatalf("entries=%+v", entries)
	}
	file, err := browser.ReadText("pkg/main.go", MaxWireTextBytes)
	if err != nil {
		t.Fatal(err)
	}
	if file.Text != "one\ntwo\n" || file.LineCount != 2 || len(file.SHA256) != 64 {
		t.Fatalf("file=%+v", file)
	}
	for _, invalid := range []string{"../secret", "/etc/passwd", "pkg//main.go", ".git/config", ".env.local", "node_modules/a", `pkg\\main.go`} {
		if _, err := browser.ReadText(invalid, MaxWireTextBytes); !errors.Is(err, ErrPathNotAllowed) {
			t.Fatalf("%q err=%v", invalid, err)
		}
	}
	if _, err := browser.ReadText("link", MaxWireTextBytes); !errors.Is(err, ErrPathNotAllowed) {
		t.Fatalf("symlink err=%v", err)
	}
	if _, err := browser.ReadText("pipe", MaxWireTextBytes); !errors.Is(err, ErrPathNotAllowed) {
		t.Fatalf("fifo err=%v", err)
	}
}

func TestBrowserReplaceTextIsOptimisticAtomicAndPreservesMode(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "edit.txt")
	if err := os.WriteFile(path, []byte("before\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	browser := openTestBrowser(t, root, 1<<20)
	before, err := browser.ReadText("edit.txt", MaxWireTextBytes)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := browser.ReplaceText("edit.txt", before.SHA256, "after\n", MaxWireTextBytes)
	if err != nil || updated.Text != "after\n" {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("mode=%v err=%v", info.Mode(), err)
	}
	if _, err := browser.ReplaceText("edit.txt", before.SHA256, "stale", MaxWireTextBytes); !errors.Is(err, ErrStale) {
		t.Fatalf("stale err=%v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "after\n" {
		t.Fatalf("data=%q", data)
	}
}

func TestBrowserRejectsOversizedAndNonUTF8Content(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(strings.Repeat("x", 33)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "binary"), []byte{0xff, 0xfe}, 0o600); err != nil {
		t.Fatal(err)
	}
	browser := openTestBrowser(t, root, 32)
	if _, err := browser.ReadText("large.txt", MaxWireTextBytes); !errors.Is(err, ErrContentTooLarge) {
		t.Fatalf("large err=%v", err)
	}
	if _, err := browser.ReadText("binary", MaxWireTextBytes); !errors.Is(err, ErrNotText) {
		t.Fatalf("binary err=%v", err)
	}
}

func TestBrowserSearchWalkIsBoundedAndSkipsForbiddenTrees(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src", "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("alpha beta\nalpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "nested", "b.txt"), []byte("alpha secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("alpha credential"), 0o600); err != nil {
		t.Fatal(err)
	}
	browser := openTestBrowser(t, root, 1<<20)
	var files []string
	limit, err := browser.WalkText(context.Background(), "src", "*.go", func(file TextFile) bool { files = append(files, file.Path); return true })
	if err != nil || limit || len(files) != 1 || files[0] != "src/a.go" {
		t.Fatalf("files=%v limit=%v err=%v", files, limit, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if timed, err := browser.WalkText(ctx, "", "", func(TextFile) bool { return true }); err != nil || !timed {
		t.Fatalf("timed=%v err=%v", timed, err)
	}
}

func TestBrowserComponentSwapNeverEscapesOpenedRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "secret.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(root, "active")
	if err := os.Rename(real, active); err != nil {
		t.Fatal(err)
	}
	browser := openTestBrowser(t, root, 1<<20)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		spare := filepath.Join(root, "spare")
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := os.Rename(active, spare); err != nil {
				continue
			}
			_ = os.Symlink(outside, active)
			_ = os.Remove(active)
			_ = os.Rename(spare, active)
		}
	}()
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		file, err := browser.ReadText("active/secret.txt", MaxWireTextBytes)
		if err == nil && file.Text != "inside" {
			close(stop)
			wg.Wait()
			t.Fatalf("escaped root: %q", file.Text)
		}
	}
	close(stop)
	wg.Wait()
}
