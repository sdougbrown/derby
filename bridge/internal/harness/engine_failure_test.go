package harness

import (
	"context"
	"errors"
	"github.com/sdougbrown/derby/bridge/internal/avenor"
	"testing"
)

type failSync struct {
	journalFile
	remaining int
}

func (f *failSync) Sync() error {
	f.remaining--
	if f.remaining == 0 {
		return errors.New("disk full")
	}
	return f.journalFile.Sync()
}
func (e *engineEnv) failAppend(id string, n int) {
	j := e.mgr.sessions[id].journal
	j.mu.Lock()
	defer j.mu.Unlock()
	j.file = &failSync{j.file, n}
}
func (e *engineEnv) live(id string) liveStateSnapshot {
	r, err := e.dispatch("session/live_state", liveStateParams{SessionID: id}, e.client)
	if err != nil {
		e.t.Fatal(err)
	}
	return r.(liveStateResult).State
}
func (e *engineEnv) start() (string, string, string) {
	id := e.create()
	run, err := e.prompt(e.client, id, "first", "one")
	if err != nil {
		e.t.Fatal(err)
	}
	return id, run, e.runtimeID(e.spawnRequests()[0])
}
func (e *engineEnv) reopen() {
	if err := e.mgr.Close(); err != nil {
		e.t.Fatal(err)
	}
	m, err := NewManager(context.Background(), Options{StateRoot: e.root, Supervisor: e.mgr.supervisor})
	if err != nil {
		e.t.Fatal(err)
	}
	e.mgr = m
	e.t.Cleanup(func() { _ = m.Close() })
}
func TestEngineOutcomeFailureBlocksAdmission(t *testing.T) {
	e := newEngineEnv(t, nil)
	id := e.create()
	e.failAppend(id, 2)
	if _, err := e.prompt(e.client, id, "sub", "one"); err == nil || e.live(id).Admission != "broken" || len(e.client.events()) != 0 {
		t.Fatalf("err=%v state=%+v events=%v", err, e.live(id), e.client.eventTypes())
	}
	e.reopen()
	if _, err := e.prompt(e.client, id, "sub", "one"); err != nil || len(e.spawnRequests()) != 1 {
		t.Fatalf("recovery: %v", err)
	}
}

type ensureHook struct {
	Supervisor
	before func() error
}

func (s ensureHook) Ensure(ctx context.Context) (*avenor.Control, string, error) {
	if err := s.before(); err != nil {
		return nil, "", err
	}
	return s.Supervisor.Ensure(ctx)
}
func TestEngineReservesBeforeEnsure(t *testing.T) {
	e := newEngineEnv(t, nil)
	id := e.create()
	e.mgr.supervisor = ensureHook{e.sup, func() error {
		if e.live(id).Admission != "busy" {
			t.Error("admission open during Ensure")
		}
		if _, err := e.dispatch("session/close", closeParams{SessionID: id}, e.client); err == nil || err.DataCode != DataBusy {
			t.Errorf("close: %v", err)
		}
		return nil
	}}
	if _, err := e.prompt(e.client, id, "sub", "one"); err != nil {
		t.Fatal(err)
	}
}
func TestEngineNonparkedStaysBusy(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, rt := e.start()
	e.push(eventEnd(rt, 1))
	e.client.waitEvent(t, "run.settled")
	for _, s := range []string{"running", ""} {
		e.fs.SetStatus(rt, map[string]any{"status": s})
		if _, err := e.prompt(e.client, id, "", "two"); err == nil || err.DataCode != DataBusy || len(e.spawnRequests()) != 1 {
			t.Fatalf("status %q: %v, spawns=%d", s, err, len(e.spawnRequests()))
		}
	}
}
func TestEngineWarmCrashUnknown(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, rt := e.start()
	e.push(eventEnd(rt, 1))
	e.client.waitEvent(t, "run.settled")
	e.fs.SetStatus(rt, map[string]any{"status": "idle"})
	e.failAppend(id, 2)
	_, _ = e.prompt(e.client, id, "warm", "two")
	if len(e.fs.PromptRequests()) != 1 {
		t.Fatal("no warm prompt")
	}
	e.reopen()
	r, err := e.dispatch("session/submission", submissionParams{SessionID: id, SubmissionID: "warm"}, e.client)
	if err != nil || r.(submissionResult).Status != "unknown" {
		t.Fatalf("warm recovery: %+v %v", r, err)
	}
}
