package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/poo/core"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/protocol"
)

type shutdownTestHub struct {
	close func()
	wait  func(context.Context) error
}

func (h shutdownTestHub) Close() error                   { h.close(); return nil }
func (h shutdownTestHub) Wait(ctx context.Context) error { return h.wait(ctx) }

func TestTimeoutRetainsRootLockUntilTeardown(t *testing.T) {
	root := t.TempDir()
	lock, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	synctest.Test(t, func(t *testing.T) {
		started, release, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
		defer func() { close(release); <-ended }()
		noop := func() error { return nil }
		checkpointed := false
		shutdown := serveShutdown{
			stop: noop, drain: func() {}, stopSockets: noop,
			hub: shutdownTestHub{
				close: func() { go func() { close(started); <-release; close(ended) }() },
				wait:  func(ctx context.Context) error { <-started; <-ctx.Done(); return ctx.Err() },
			},
			checkpoint: func() error { checkpointed = true; return nil }, unlock: lock.Close,
		}
		if err := shutdown.run(); !errors.Is(err, context.DeadlineExceeded) || checkpointed {
			t.Fatalf("timeout result %v; checkpointed=%t", err, checkpointed)
		}
		second, err := store.AcquireStateRootLock(root)
		if err == nil {
			_ = second.Close()
			t.Fatal("second owner acquired the root lock while teardown was still running")
		}
		if !errors.Is(err, store.ErrLockHeld) {
			t.Fatal(err)
		}
	})
}

type releaseFailureFactory struct {
	wire.Factory
	failure error
}

func (f releaseFailureFactory) Create(ctx context.Context, p protocol.CreateParams, env wire.FactoryEnv) (*core.Session, *wire.Info, error) {
	session, info, err := f.Factory.Create(ctx, p, env)
	if err == nil {
		release := info.Release
		info.Release = func() error { return errors.Join(release(), f.failure) }
	}
	return session, info, err
}

func TestShutdownReportsRealHubSessionReleaseFailure(t *testing.T) {
	factory, native, _, _ := testFactory(t)
	failure := errors.New("could not release session")
	factory.Factory = releaseFailureFactory{Factory: native, failure: failure}
	hub := wire.NewHub()
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	deadline := time.Now().Add(10 * time.Second)
	if err := client.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- wire.Serve(wire.Options{In: peer, Out: peer, Hub: hub, Factory: factory})
	}()
	dec := json.NewDecoder(client)
	for _, frame := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"poo/initialize","params":{"client":{"name":"derby-test","version":"1"},"protocol_versions":[1]}}`,
		`{"jsonrpc":"2.0","id":2,"method":"session/create","params":{"working_dir":"-"}}`,
	} {
		if _, err := io.WriteString(client, frame+"\n"); err != nil {
			t.Fatal(err)
		}
		var response protocol.Response
		if err := dec.Decode(&response); err != nil || response.Error != nil || response.Result == nil {
			t.Fatalf("request %s: %+v, %v", frame, response, err)
		}
	}
	_ = client.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Until(deadline)):
		t.Fatal("wire did not drain after EOF")
	}
	noop := func() error { return nil }
	if err := (serveShutdown{stop: noop, drain: func() {}, hub: hub, stopSockets: noop, checkpoint: noop, unlock: noop}).run(); !errors.Is(err, failure) {
		t.Fatalf("shutdown = %v, want release failure", err)
	}
}

func TestShutdownDrainsWritesDespiteSocketDrop(t *testing.T) {
	var requests admissions
	done, ok := requests.begin()
	if !ok {
		t.Fatal("write refused before shutdown")
	}
	defer done()
	steps := make(chan string, 7)
	var clients admissions
	detach, ok := clients.begin()
	if !ok {
		t.Fatal("client refused before shutdown")
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	dropped := make(chan error, 1)
	go func() {
		_, err := server.Read(make([]byte, 1))
		detach()
		dropped <- err
	}()
	sealed := make(chan struct{})
	flushedErr := errors.New("checkpoint failed")
	closeErr := errors.New("session close failed")
	result := make(chan error, 1)
	go func() {
		result <- (serveShutdown{
			stop: func() error { clients.seal(); steps <- "stop"; return nil },
			drain: func() {
				requests.seal()
				close(sealed)
				requests.wait()
				steps <- "drain"
			},
			hub: shutdownTestHub{
				close: func() { steps <- "close" },
				wait:  func(context.Context) error { steps <- "wait"; return closeErr },
			},
			stopSockets: func() error { clients.wait(); return nil },
			checkpoint:  func() error { steps <- "checkpoint"; return flushedErr },
			unlock:      func() error { steps <- "unlock"; return nil },
		}).run()
	}()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	select {
	case <-sealed:
	case <-deadline.C:
		t.Fatal("shutdown never sealed admission")
	}
	if _, ok := requests.begin(); ok {
		t.Fatal("admitted a write while draining")
	}
	if step := <-steps; step != "stop" {
		t.Fatalf("shutdown began with %s", step)
	}
	// The socket drops while the admitted write still owns its entry.
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-dropped:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("client did not detach on drop: %v", err)
		}
	case step := <-steps:
		t.Fatalf("shutdown reached %s before the pending write finished", step)
	case <-deadline.C:
		t.Fatal("client did not detach")
	}
	done()
	for _, want := range []string{"drain", "close", "wait", "checkpoint", "unlock"} {
		select {
		case got := <-steps:
			if got != want {
				t.Fatalf("shutdown step %s; want %s", got, want)
			}
		case <-deadline.C:
			t.Fatalf("shutdown did not reach %s", want)
		}
	}
	if err := <-result; !errors.Is(err, flushedErr) || !errors.Is(err, closeErr) {
		t.Fatalf("shutdown error: %v", err)
	}
}
