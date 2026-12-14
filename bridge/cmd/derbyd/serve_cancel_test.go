package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/poo/wire/conformance"
)

type refuseOwner struct{}

func (refuseOwner) IsOwner(context.Context, *http.Request) bool { return false }

func TestSIGTERMDuringSettingsReadNeverBinds(t *testing.T) {
	const helperRoot = "DERBY_TEST_CANCEL_STATE"
	if root := os.Getenv(helperRoot); root != "" {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		defer cancel()
		go func() {
			<-ctx.Done()
			fmt.Println("signal observed")
		}()
		cfg, err := config.Load("", root, func(key string) (string, bool) {
			return root, key == "DERBY_STATE_ROOT"
		})
		if err != nil {
			t.Fatal(err)
		}
		opts := serveOptions{addr: os.Getenv("DERBY_TEST_CANCEL_ADDR"), settingsPath: os.Getenv("DERBY_TEST_CANCEL_FIFO"), owner: refuseOwner{}}
		if err := serveV2(ctx, cfg, "test", opts, os.Stdout); err != nil {
			t.Fatal(err)
		}
		return
	}

	root, input := privateTestRoot(t), t.TempDir()
	fifo := filepath.Join(input, "settings.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	model := conformance.NewFakeEndpoint()
	defer model.Close()
	file := filepath.Join(input, "model.json")
	if err := model.WriteSettings(file, "fixture", 32768, nil); err != nil {
		t.Fatal(err)
	}
	settings, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// An occupied address makes any bind attempt observable, even without a readiness line.
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSIGTERMDuringSettingsReadNeverBinds$")
	cmd.Env = append(os.Environ(), helperRoot+"="+root, "DERBY_TEST_CANCEL_FIFO="+fifo, "DERBY_TEST_CANCEL_ADDR="+occupied.Addr().String())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	// Opening the write end rendezvous with config.Load; no settings bytes have been sent yet.
	opened := make(chan error, 1)
	writer := make(chan *os.File)
	go func() {
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			opened <- err
			return
		}
		select {
		case writer <- w:
		case <-ctx.Done():
			_ = w.Close()
		}
	}()
	var w *os.File
	select {
	case w = <-writer:
	case err := <-opened:
		t.Fatal(err)
	case <-ctx.Done():
		// Unblock the FIFO writer even if the child never opened the reader.
		if reader, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = reader.Close()
		}
		t.Fatal("child never reached the settings read")
	}
	defer w.Close()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	out := bufio.NewReader(stdout)
	if line, err := out.ReadString('\n'); err != nil || line != "signal observed\n" {
		t.Fatalf("child failed to observe SIGTERM before setup completed: %q, %v", line, err)
	}
	if _, err := w.Write(settings); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	rest, err := io.ReadAll(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil || strings.Contains(string(rest), "listening on") {
		t.Fatalf("serve did not shut down cleanly without binding: %v\n%s", err, rest)
	}
	lock, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatalf("shutdown didn't release the state lock: %v", err)
	}
	defer lock.Close()
	if _, err := os.Stat(filepath.Join(root, "sessions", "sessions.db")); err != nil {
		t.Fatalf("storage setup did not complete: %v", err)
	}
}
