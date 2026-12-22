package harness

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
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

func TestRecoveryContinuesAfterPassDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		for i := range 7 {
			meta := testMeta()
			meta.ID = "av-" + newULID(fixedClock().Add(time.Duration(i)*time.Second))
			dir := filepath.Join(root, "avenor-sessions", meta.ID)
			if err := Create(dir, meta); err != nil {
				t.Fatal(err)
			}
			j, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := j.Append(Batch{Kind: BatchAdmit, Admit: &AdmitRecord{Kind: "spawn", OpID: "op", Gen: "g"}}); err != nil {
				t.Fatal(err)
			}
			if err := j.Close(); err != nil {
				t.Fatal(err)
			}
		}
		s := stalledRecovery{entered: make(chan context.Context, 20)}
		start := time.Now()
		m, err := NewManager(t.Context(), Options{StateRoot: root, Supervisor: s})
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		select {
		case <-m.recoveryDone:
		case <-time.After(time.Minute):
			t.Fatal("continuation never finished")
		}
		for _, a := range m.sessions {
			if a.recovering.Load() {
				t.Fatal("left recovering after first pass")
			}
		}
		if len(s.entered) < 7 || time.Since(start) < 36*time.Second {
			t.Fatalf("%d calls in %v", len(s.entered), time.Since(start))
		}
	})
}

func TestPromptAndCloseRecoverOnDemand(t *testing.T) {
	for _, method := range []string{"run/prompt", "session/close"} {
		t.Run(method, func(t *testing.T) {
			e := newEngineEnv(t, nil)
			id := e.create()
			a := e.mgr.sessions[id]
			a.recovering.Store(true)
			params := map[string]string{"session_id": id}
			if method == "run/prompt" {
				params["text"] = "go"
			}
			if _, err := e.dispatch(method, params, e.client); err != nil {
				t.Fatal(err)
			}
			if a.recovering.Load() {
				t.Fatal("did not reconcile")
			}
		})
	}
}

type pausedRecovery struct {
	Supervisor
	once             sync.Once
	entered, release chan struct{}
}

func (s *pausedRecovery) Attach(ctx context.Context) (*avenor.Control, string, error) {
	s.once.Do(func() {
		close(s.entered)
		select {
		case <-s.release:
		case <-ctx.Done():
		}
	})
	return s.Supervisor.Attach(ctx)
}

func attachDuringRecovery(t *testing.T, matched bool) (*testClient, *sessionActor, int64) {
	t.Helper()
	e := newEngineEnv(t, nil)
	id := e.create()
	a := e.mgr.sessions[id]
	if err := a.journal.Append(Batch{Kind: BatchAdmit, Admit: &AdmitRecord{Kind: "spawn", OpID: "op", Gen: e.fs.CapabilityID(), Text: "hello"}, State: &a.state}); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.Close(); err != nil {
		t.Fatal(err)
	}
	if matched {
		e.fs.SetRows(map[string]any{"label": "derby-op", "runtime_id": "rt", "status": "running"})
	}
	s := &pausedRecovery{Supervisor: e.sup, entered: make(chan struct{}), release: make(chan struct{})}
	m, err := NewManager(t.Context(), Options{StateRoot: e.root, Supervisor: s})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	e.mgr = m
	<-s.entered
	client := newTestClient(false)
	if _, err := e.dispatch("session/attach", attachParams{SessionID: id}, client); err != nil {
		t.Fatal(err)
	}
	a = m.sessions[id]
	before := a.rev
	close(s.release)
	<-m.recoveryDone
	return client, a, before
}
func TestRecoveryClearsBusyWithLiveRevision(t *testing.T) {
	c, a, before := attachDuringRecovery(t, false)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.rev <= before || a.admissionLocked() != "open" {
		t.Errorf("rev %d -> %d, admission %s", before, a.rev, a.admissionLocked())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !slices.ContainsFunc(c.notifications, func(n testNotification) bool { return n.Method == "session/live_state_changed" }) {
		t.Fatal("missing live state change")
	}
}
func TestRecoveryPublishesAcceptedRunToAttachment(t *testing.T) {
	c, _, _ := attachDuringRecovery(t, true)
	if got := c.eventTypes(); len(got) < 2 || !slices.Equal(got[:2], []string{"run.started", "turn.started"}) {
		t.Fatalf("events: %v", got)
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
