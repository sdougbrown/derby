package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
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
)

func TestSIGTERMDuringPooStartupNeverBinds(t *testing.T) {
	const helperRoot = "DERBY_TEST_CANCEL_STATE"
	if root := os.Getenv(helperRoot); root != "" {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		defer cancel()
		observed := make(chan struct{})
		go func() {
			<-ctx.Done()
			fmt.Println("signal observed")
			close(observed)
		}()
		lookup := func(key string) (string, bool) {
			if key == "DERBY_STATE_ROOT" {
				return root, true
			}
			return os.LookupEnv(key)
		}
		cfg, err := config.Load("", root, lookup)
		if err != nil {
			t.Fatal(err)
		}
		opts := serveOptions{lookupEnv: lookup, listen: func(context.Context) (ingress, error) {
			t.Fatal("listener opened after cancellation")
			return ingress{}, nil
		}}
		if err := serveV2(ctx, cfg, "test", opts, os.Stdout); err != nil {
			t.Fatal(err)
		}
		<-observed
		return
	}

	root := privateTestRoot(t)
	socket := filepath.Join(t.TempDir(), "poo.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSIGTERMDuringPooStartupNeverBinds$")
	cmd.Env = append(os.Environ(), helperRoot+"="+root, "POO_SERVER="+socket)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	var serverConn net.Conn
	select {
	case serverConn = <-accepted:
	case <-ctx.Done():
		t.Fatal("child never dialed the poo socket")
	}
	defer serverConn.Close()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	out := bufio.NewReader(stdout)
	if line, err := out.ReadString('\n'); err != nil || line != "signal observed\n" {
		t.Fatalf("child failed to observe SIGTERM before setup completed: %q, %v", line, err)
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
	if _, err := os.Stat(filepath.Join(root, "version.json")); err != nil {
		t.Fatalf("storage setup did not complete: %v", err)
	}
}
