package harness

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
)

type stalledRecovery struct {
	Supervisor
	entered chan context.Context
}

func (s stalledRecovery) Attach(ctx context.Context) (*avenor.Control, string, error) {
	s.entered <- ctx
	<-ctx.Done()
	return nil, "", ctx.Err()
}

func TestRecoveryBoundedAndBackground(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, _ := e.start()
	if err := e.mgr.Close(); err != nil {
		t.Fatal(err)
	}
	s := stalledRecovery{e.sup, make(chan context.Context, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	returned := make(chan *Manager, 1)
	go func() {
		m, err := NewManager(ctx, Options{StateRoot: e.root, Supervisor: s})
		if err != nil {
			t.Error(err)
		}
		returned <- m
	}()
	call := <-s.entered
	deadline, ok := call.Deadline()
	if !ok || time.Until(deadline) > 5*time.Second {
		t.Error("missing recovery deadline")
		cancel()
	}
	select {
	case e.mgr = <-returned:
	case <-time.After(3 * time.Second):
		cancel()
		e.mgr = <-returned
		t.Error("startup blocked on recovery")
	}
	defer e.mgr.Close()
	if _, err := e.prompt(e.client, id, "first", "one"); err == nil || err.DataCode != DataBusy {
		t.Fatalf("recovering prompt: %v", err)
	}
}

func TestRecoveryCancelledWritesNothing(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, _ := e.start()
	path := filepath.Join(e.mgr.sessions[id].dir, JournalFile)
	if err := e.mgr.Close(); err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := read()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{})
	unblock := make(chan struct{})
	e.fs.BeforeStatus(func() { close(entered); <-unblock })
	go func() { <-entered; cancel(); close(unblock) }()
	m, err := NewManager(ctx, Options{StateRoot: e.root, Supervisor: e.sup})
	if err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, read()) {
		t.Fatal("cancelled recovery changed the journal")
	}
}
