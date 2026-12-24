package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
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
	<-m.recoveryDone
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

func (e *engineEnv) file(events ...map[string]any) {
	var lines []byte
	for _, ev := range events {
		b, _ := json.Marshal(ev)
		lines = append(append(lines, b...), '\n')
	}
	if err := osWriteFile(e.spawnRequests()[0].Params["on_event"].(string), lines); err != nil {
		e.t.Fatal(err)
	}
}
func TestEngineTerminalFailureKeepsCursor(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, _ := e.start()
	a := e.mgr.sessions[id]
	e.failAppend(id, 1)
	a.mu.Lock()
	link := a.link
	a.processEventLocked(link, AvenorEvent{Event: "session.end", Seq: 1, EndKind: "run"})
	a.mu.Unlock()
	if e.live(id).Admission != "broken" || link.lastSeq != 0 || a.link != link || link.sub != nil {
		t.Fatalf("state=%+v cursor=%d", e.live(id), link.lastSeq)
	}
}
func TestGapCancelsPermissionAndWaitsForTerminalStatus(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, rt := e.start()
	e.fs.DeferCancel()
	e.fs.SetStatus(rt, map[string]any{"status": "running", "pending_permission": true})
	a := e.mgr.sessions[id]
	a.mu.Lock()
	link := a.link
	a.processEventLocked(link, AvenorEvent{Event: "session.start", SessionID: "source", Seq: 1})
	a.processEventLocked(link, AvenorEvent{Event: "permission.request", RequestID: "blocked", Seq: 2})
	a.gapLocked(link, 4)
	a.mu.Unlock()
	if got := e.fs.CancelRequests(); len(got) != 1 {
		t.Errorf("cancel requests: %v", got)
	}
	batches := a.journal.Batches(0)
	last := batches[len(batches)-1]
	if last.Link == nil || !last.Link.Retired || len(last.Ev) == 0 || last.Ev[len(last.Ev)-1].Type != "permission.answered" {
		t.Error("retirement and permission expiry not committed together")
	}
	e.fs.SetStatus(rt, map[string]any{"status": "idle"})
	e.reopen()
	if e.live(id).Admission != "closing" {
		t.Fatal("lost teardown on restart")
	}
	if _, err := e.prompt(e.client, id, "busy", "again"); err == nil || err.DataCode != DataBusy {
		t.Fatalf("parked is not terminal: %v", err)
	}
	e.fs.SetStatus(rt, map[string]any{"status": "ended"})
	if _, err := e.prompt(e.client, id, "next", "again"); err != nil {
		t.Fatal(err)
	}
	if got := e.spawnRequests(); len(got) != 2 || got[1].Params["session_id"] != "source" {
		t.Fatal("did not resume original backend")
	}
}

func TestPromptRetriesFailedGapCancel(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, rt := e.start()
	e.fs.FailCancels(1)
	e.fs.SetStatus(rt, map[string]any{"status": "running", "pending_permission": true})
	a := e.mgr.sessions[id]
	a.mu.Lock()
	link := a.link
	a.processEventLocked(link, AvenorEvent{Event: "session.start", SessionID: "source", Seq: 1})
	a.processEventLocked(link, AvenorEvent{Event: "permission.request", RequestID: "blocked", Seq: 2})
	a.gapLocked(link, 4)
	a.mu.Unlock()
	if got := e.fs.CancelRequests(); len(got) != 0 {
		t.Fatalf("failed cancel recorded: %v", got)
	}
	if _, err := e.prompt(e.client, id, "next", "again"); err != nil {
		t.Fatalf("prompt did not retry teardown cancel: %v", err)
	}
	if got := e.fs.CancelRequests(); len(got) != 1 || got[0] != rt {
		t.Fatalf("cancel requests: %v", got)
	}
	if got := e.spawnRequests(); len(got) != 2 || got[1].Params["session_id"] != "source" {
		t.Fatal("did not resume original backend")
	}
}

func TestUnansweredAskKeepsRetiredJournalRecoveryActive(t *testing.T) {
	e := newEngineEnv(t, nil)
	id := e.create()
	a := e.mgr.sessions[id]
	for _, b := range []Batch{
		{Kind: BatchLink, Link: &LinkRecord{Gen: "g", RT: "rt"}},
		{Kind: BatchAsk, Ask: &AskRecord{AskID: "old", Gen: "g", RT: "rt", RunID: "r"}},
		{Kind: BatchLink, Link: &LinkRecord{Gen: "g", RT: "rt", Retired: true}},
	} {
		if err := a.journal.Append(b); err != nil {
			t.Fatal(err)
		}
	}
	e.reopen()
	a = e.mgr.sessions[id]
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.asks["old"] == nil || !a.asks["old"].answered || a.journal.index.active() {
		t.Fatal("startup skipped stale permission expiry or left the index active")
	}
}

func TestGapRetiresLinkAndRespawns(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, rt := e.start()
	a := e.mgr.sessions[id]
	e.file()
	a.mu.Lock()
	link := a.link
	sr := link.sub
	a.processEventLocked(link, AvenorEvent{Event: "session.start", SessionID: "source", Seq: 1})
	a.mu.Unlock()
	a.ingestRaw(link, sr, eventChunk(rt, 5, "lost"))
	e.client.waitEvent(t, "run.settled")
	e.fs.SetStatus(rt, map[string]any{"runtime_id": rt, "status": "ended"})
	e.reopen()
	if _, err := e.prompt(e.client, id, "next", "again"); err != nil {
		t.Fatal(err)
	}
	if got := e.spawnRequests(); len(got) != 2 || got[1].Params["session_id"] != "source" {
		t.Fatal("did not respawn on the original session")
	}
}

func TestAskArrivingDuringRecoveryKept(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, rt := e.start()
	dir := e.mgr.sessions[id].dir
	if err := e.mgr.Close(); err != nil {
		t.Fatal(err)
	}
	ev := map[string]any{"runtime_id": rt, "event": "permission.request", "seq": 1, "request_id": "during-recovery", "tool": "bash"}
	e.file(ev)
	e.fs.BeforeStatus(func() {
		data, _ := os.ReadFile(filepath.Join(dir, JournalFile))
		if bytes.Contains(data, []byte("during-recovery")) {
			e.fs.SetStatus(rt, map[string]any{"status": "running", "pending_permission": true, "permission": ev})
		}
	})
	e.reopen()
	a := e.mgr.sessions[id]
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.askOrder) != 1 || a.asks[a.askOrder[0]].answered {
		t.Fatal("recovery expired the arriving ask")
	}
	a.processEventLocked(a.link, AvenorEvent{Event: "permission.request", RequestID: "during-recovery", Seq: 2})
	if len(a.askOrder) != 1 || a.link.lastSeq != 2 {
		t.Fatal("replay duplicated request or lost cursor")
	}
}

func TestEngineShortFileGap(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, rt := e.start()
	e.file()
	a := e.mgr.sessions[id]
	a.ingestRaw(a.link, a.link.sub, eventChunk(rt, 5, "bad"))
	if e.live(id).Run != nil {
		t.Fatalf("gap skipped: %v", e.client.eventTypes())
	}
	if *e.client.waitEvent(t, "run.settled").Reason != "provider_error" {
		t.Fatal("wrong reason")
	}
}
func TestEngineDropsStaleReceiver(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, _ := e.start()
	a := e.mgr.sessions[id]
	a.handleGenerationLoss(a.link, &subscriptionRun{}, errors.New("old receiver"))
	if e.live(id).Run == nil {
		t.Fatal("replacement retired")
	}
}
func TestEngineSessionStartSurvivesRestart(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, rt := e.start()
	e.push(map[string]any{"event": "session.start", "runtime_id": rt, "seq": 1, "session_id": "source"}, eventRunEnd(rt, 2, "end_turn"))
	e.client.waitEvent(t, "run.settled")
	e.reopen()
	if _, err := e.prompt(e.client, id, "next", "two"); err != nil {
		t.Fatal(err)
	}
	if got := e.spawnRequests()[1].Params["session_id"]; got != "source" {
		t.Fatalf("resume id: %v", got)
	}
}

type flakyAttach struct {
	Supervisor
	failAt int
}

func (s *flakyAttach) Attach(ctx context.Context) (*avenor.Control, string, error) {
	s.failAt--
	if s.failAt == 0 {
		return nil, "", errors.New("transient")
	}
	return s.Supervisor.Attach(ctx)
}
func TestEngineRetriesSubscription(t *testing.T) {
	e := newEngineEnv(t, nil)
	s := &flakyAttach{e.sup, 1}
	e.mgr.supervisor = s
	id, _, rt := e.start()
	if len(e.fs.SubscribeRequests()) != 1 {
		t.Fatal("no subscription after spawn")
	}
	s.failAt = 2
	e.reopen()
	if len(e.fs.SubscribeRequests()) != 2 {
		t.Fatal("no subscription after restart")
	}
	e.push(eventEnd(rt, 1))
	waitForCondition(t, "settlement", func() bool { return e.live(id).Run == nil })
}

func TestEngineCancelDrainsFile(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, run, rt := e.start()
	e.file(eventChunk(rt, 1, "last"), eventRunEnd(rt, 2, "end_turn"))
	if _, err := e.dispatch("run/cancel", cancelParams{id, run}, e.client); err != nil {
		t.Fatal(err)
	}
	events := e.client.events()
	if events[2].Text == nil || *events[2].Text != "last" || *events[len(events)-1].Reason != "end_turn" {
		t.Fatalf("events: %v", e.client.eventTypes())
	}
}
func TestEngineFailedCancelReopens(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, run, rt := e.start()
	e.mgr.supervisor = ensureHook{e.sup, func() error { return errors.New("offline") }}
	if _, err := e.dispatch("run/cancel", cancelParams{id, run}, e.client); err == nil {
		t.Fatal("cancel succeeded")
	}
	e.push(eventEnd(rt, 1))
	e.client.waitEvent(t, "run.settled")
	if e.live(id).Admission != "open" {
		t.Fatal("closing latched")
	}
}
func TestEngineCloseSettles(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, _ := e.start()
	if _, err := e.dispatch("session/close", closeParams{id}, e.client); err != nil || e.live(id).Run != nil {
		t.Fatalf("close: %v state=%+v", err, e.live(id))
	}
	e.reopen()
	if e.mgr.ListRows()[0].Open {
		t.Fatal("closed session reopened")
	}
}
func TestEngineCloseFailure(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, _, _ := e.start()
	e.mgr.supervisor = ensureHook{e.sup, func() error { return errors.New("offline") }}
	if _, err := e.dispatch("session/close", closeParams{id}, e.client); err == nil {
		t.Error("ignored cancel failure")
	}
	e.mgr.supervisor = e.sup
	e.failAppend(id, 1)
	if _, err := e.dispatch("session/close", closeParams{id}, e.client); err == nil || e.live(id).Admission != "broken" {
		t.Error("ignored persistence failure")
	}
}

func TestEngineExactOneTimeAllow(t *testing.T) {
	for _, tc := range []struct {
		opts []AvenorOption
		want string
	}{
		{[]AvenorOption{{OptionID: "x", Kind: "allow_once"}}, "x"},
		{[]AvenorOption{{OptionID: "allow_always", Kind: "allow"}, {OptionID: "allow_all", Kind: "allow"}}, "deny"},
	} {
		id, _, _, _ := choosePermissionOption(append(tc.opts, AvenorOption{OptionID: "deny"}), "allow", "")
		if id != tc.want {
			t.Errorf("%v: got %s want %s", tc.opts, id, tc.want)
		}
	}
}
func askSource(rt string) map[string]any {
	return map[string]any{"event": "permission.request", "runtime_id": rt, "seq": 1, "request_id": "old", "options": []AvenorOption{{Kind: "allow", OptionID: "allow_once"}}}
}
func TestEngineReconcilePermissions(t *testing.T) {
	for _, mode := range []string{"absent", "changed", "status-only"} {
		t.Run(mode, func(t *testing.T) {
			e := newEngineEnv(t, nil)
			id, _, rt := e.start()
			if mode != "status-only" {
				e.push(askSource(rt))
				e.client.waitEvent(t, "permission.asked")
			}
			s := map[string]any{"status": "running"}
			want := 0
			if mode != "absent" {
				s["permission"] = map[string]any{"request_id": "new", "description": "new ask"}
				want = 1
			}
			e.fs.SetStatus(rt, s)
			e.reopen()
			c := newTestClient(true)
			if _, err := e.dispatch("session/attach", attachParams{SessionID: id}, c); err != nil {
				t.Fatal(err)
			}
			if len(c.asks) != want || want == 1 && c.asks[0].Ask.Summary != "new ask" {
				t.Fatalf("%s: asks=%+v", mode, c.asks)
			}
			if mode != "status-only" {
				ev := c.waitEvent(t, "permission.answered")
				if *ev.Decision != "deny" || *ev.Provenance != "expired" {
					t.Fatal(ev)
				}
			}
		})
	}
}
func TestEngineExpiredAnswerChecksBlocked(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		e := newEngineEnv(t, nil)
		e.client.askCapable = true
		id, _, rt := e.start()
		e.push(askSource(rt))
		ask := e.client.waitEvent(t, "permission.asked")
		e.fs.SetStatus(rt, map[string]any{"pending_permission": blocked, "status": "running", "permission": map[string]any{"request_id": "old"}})
		e.mgr.supervisor = ensureHook{e.sup, func() error { return errors.New("offline") }}
		e.mgr.sessions[id].resolveAsk(*ask.AskID, e.client, "allow", "")
		ev := e.client.waitEvent(t, "permission.answered")
		if *ev.Decision != "deny" || *ev.Provenance != "expired" || (len(e.fs.CancelRequests()) > 0) != blocked {
			t.Errorf("blocked=%v decision=%v cancels=%v", blocked, *ev.Decision, e.fs.CancelRequests())
		}
	}
}

type notifyOnly struct{ Target }

func TestEngineImmediateReplyTarget(t *testing.T) {
	e := newEngineEnv(t, nil)
	id := e.create()
	client := notifyOnly{newTestClient(false)}
	for _, method := range []string{"session/attach", "run/prompt"} {
		p := map[string]string{"session_id": id}
		if method == "run/prompt" {
			p["text"] = "hello"
		}
		raw, _ := json.Marshal(p)
		if _, err := e.mgr.Dispatch(method, raw, client); err != nil {
			t.Fatal(err)
		}
	}
	client.Target.(*testClient).waitEvent(t, "run.started")
}

func TestEngineCancelNeedsTerminalStatus(t *testing.T) {
	e := newEngineEnv(t, nil)
	id, run, rt := e.start()
	e.fs.DeferCancel()
	e.fs.SetStatus(rt, map[string]any{})
	if _, err := e.dispatch("run/cancel", cancelParams{id, run}, e.client); err != nil {
		t.Fatal(err)
	}
	if s := e.live(id); s.Admission != "closing" || s.Run == nil {
		t.Fatalf("empty status ended run: %+v", s)
	}
	e.push(eventRunEnd(rt, 1, "cancelled"))
	e.client.waitEvent(t, "run.settled")
	if s := e.live(id); s.Admission != "open" || s.Run != nil {
		t.Fatalf("terminal state: %+v", s)
	}
}
