package harness

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
)

func (a *sessionActor) startupRecovery(ctx context.Context) {
	if a.broken != nil || a.journal == nil {
		return
	}
	a.mu.Lock()
	var pending []string
	for _, opID := range a.admitOrder {
		entry := a.admits[opID]
		if entry != nil && entry.rec.OpID != "" && entry.outcome == nil {
			pending = append(pending, opID)
		}
	}
	link := a.link
	runWithoutLink := link == nil && a.state.Run != nil
	a.mu.Unlock()

	for _, opID := range pending {
		a.reconcileAdmit(ctx, opID)
	}
	if runWithoutLink {
		a.mu.Lock()
		if a.link == nil && a.state.Run != nil {
			a.interruptRunLocked(nil)
			a.bumpRevLocked()
			a.notifyLiveStateLocked()
		}
		a.mu.Unlock()
	}
	a.mu.Lock()
	link = a.link
	a.mu.Unlock()
	if link != nil {
		a.recoverLink(ctx, link)
	}
}

func (a *sessionActor) reconcileAdmit(ctx context.Context, opID string) {
	a.mu.Lock()
	entry := a.admits[opID]
	if entry == nil || entry.outcome != nil {
		a.mu.Unlock()
		return
	}
	rec := entry.rec
	a.mu.Unlock()

	finish := func(status, code string) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.recordOutcomeLocked(entry, &OutcomeRecord{OpID: opID, Status: status, ErrorCode: code}, nil)
	}
	finishUnknown := func() { finish("unknown", "") }
	// A warm prompt never changes the original spawn label.
	if rec.Kind == "prompt" || a.manager.supervisor == nil || rec.Gen == "" {
		finishUnknown()
		return
	}
	control, gen, err := a.manager.supervisor.Attach(ctx)
	if err != nil || gen != rec.Gen {
		if control != nil {
			_ = control.Close()
		}
		finishUnknown()
		return
	}
	defer func() { _ = control.Close() }()
	rows, err := control.List(ctx)
	if err != nil {
		finishUnknown()
		return
	}
	label := "derby-" + opID
	var matched map[string]any
	for _, row := range rows {
		if existing, _ := row["label"].(string); existing == label {
			matched = row
			break
		}
	}
	if matched == nil {
		finish("refused", "refused")
		return
	}
	rt := stringFromMap(matched, "runtime_id")
	backend := stringFromMap(matched, "session_id")
	onEvent := stringFromMap(matched, "on_event", "event_path")
	if rt == "" {
		finishUnknown()
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if onEvent == "" {
		onEvent = filepath.Join(a.dir, "events", opID+".ndjson")
	}
	a.recordOutcomeLocked(entry, &OutcomeRecord{OpID: opID, Status: "accepted"}, &linkState{rec: LinkRecord{Gen: gen, RT: rt, BackendSessionID: backend, OnEvent: onEvent}})
}

func (a *sessionActor) recordOutcomeLocked(entry *admitState, out *OutcomeRecord, link *linkState) ([]Event, *EngineError) {
	state := cloneState(a.state)
	batch := Batch{Kind: BatchOutcome, Outcome: out, State: &state}
	if link != nil {
		out.RunID = a.manager.newID()
		rec := link.rec
		out.RT, out.Gen, out.BackendSessionID, out.OnEvent = rec.RT, rec.Gen, rec.BackendSessionID, rec.OnEvent
		batch.Link = &rec
		state, batch.Ev, batch.Hist = Admit(a.state, AdmitInfo{RunID: out.RunID, SubmissionID: entry.rec.SubmissionID, Text: entry.rec.Text, At: a.manager.clock()})
	}
	if err := a.appendLocked(batch); err != nil {
		return nil, err
	}
	entry.outcome = out
	if link != nil {
		a.state = state
		a.link = link
		if out.BackendSessionID != "" {
			a.backendSessionID = out.BackendSessionID
		}
		a.bumpRevLocked()
	}
	return batch.Ev, nil
}

func (a *sessionActor) recoverLink(ctx context.Context, link *linkState) {
	a.mu.Lock()
	if a.link != link {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	if a.manager.supervisor == nil {
		a.mu.Lock()
		a.handleGenerationLossLocked(link, errors.New("no supervisor"))
		a.mu.Unlock()
		return
	}
	control, gen, err := a.manager.supervisor.Attach(ctx)
	if err != nil {
		a.mu.Lock()
		a.handleGenerationLossLocked(link, err)
		a.mu.Unlock()
		return
	}
	if gen != link.rec.Gen {
		_ = control.Close()
		a.mu.Lock()
		a.handleGenerationLossLocked(link, errGenerationChanged)
		a.mu.Unlock()
		return
	}
	status, statusErr := control.Status(ctx, link.rec.RT)
	_ = control.Close()

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.link != link {
		return
	}
	if statusErr != nil {
		if isDefinitiveRuntimeAbsent(statusErr) {
			a.handleRuntimeGoneLocked(link)
			return
		}
		a.handleGenerationLossLocked(link, statusErr)
		return
	}
	_ = a.resyncFromFileLocked(link)
	if a.link != link {
		return
	}
	statusStr := strings.ToLower(stringFromMap(status, "status"))
	if statusStr == "ended" || statusStr == "done" || statusStr == "failed" || statusStr == "killed" || statusStr == "timeout" {
		a.handleRuntimeGoneLocked(link)
		return
	}
	if pending, _ := status["pending_permission"].(bool); pending {
		a.reconcilePendingAskLocked(link.rec.Gen, link.rec.RT, status)
	}
	// Re-attach a live subscription; replay covers any events after the file read.
	if err := a.startSubscriptionLocked(ctx, link); err != nil {
		if err.Code == EngineCodeServerError && err.Message == errGenerationChanged.Error() {
			a.handleGenerationLossLocked(link, errGenerationChanged)
		} else if isDefinitiveRuntimeAbsent(err) {
			a.handleRuntimeGoneLocked(link)
		}
	}
}

func (a *sessionActor) handleRuntimeGoneLocked(link *linkState) {
	_ = a.resyncFromFileLocked(link)
	if a.state.Run != nil {
		a.interruptRunLocked(link)
	}
	a.expireAsksLocked(link.rec.Gen, link.rec.RT)
	if a.link == link {
		a.retireLinkLocked(link, true)
	}
	a.closing = false
	a.bumpRevLocked()
	a.notifyLiveStateLocked()
}

func ended(status map[string]any) bool {
	switch strings.ToLower(stringFromMap(status, "status")) {
	case "ended", "done", "failed", "killed", "timeout":
		return true
	}
	return false
}
func isDefinitiveRuntimeAbsent(err error) bool {
	var rpc *avenor.RPCError
	if !errors.As(err, &rpc) {
		return false
	}
	text := strings.ToLower(rpc.Message)
	return strings.Contains(text, "runtime") && (strings.Contains(text, "not found") || strings.Contains(text, "has ended") || strings.Contains(text, "no such runtime"))
}
func isDefinitivePromptRejection(err error) bool {
	if isTransportError(err) {
		return false
	}
	text := strings.ToLower(err.Error())
	return isDefinitiveRuntimeAbsent(err) || strings.Contains(text, "not parked") || strings.Contains(text, "not idle")
}

func isTransportError(err error) bool {
	if err == nil {
		return false
	}
	var rpcErr *avenor.RPCError
	if errors.As(err, &rpcErr) {
		return false
	}
	return true
}

func outcomeReplyError(status, code, detail string) *EngineError {
	switch status {
	case "refused":
		dataCode := code
		if dataCode == "" {
			dataCode = "refused"
		}
		return engineErr(EngineCodeServerError, dataCode, "prompt refused: %s", detail)
	default:
		return engineErr(EngineCodeServerError, "unknown_outcome", "prompt outcome is unknown: %s", detail)
	}
}

type promptParams struct {
	SubmissionID string            `json:"submission_id"`
	SessionID    string            `json:"session_id"`
	Text         string            `json:"text"`
	Attachments  []json.RawMessage `json:"attachments"`
	Delivered    json.RawMessage   `json:"delivered"`
}

func (a *sessionActor) prompt(ctx context.Context, p promptParams, target Target) (any, *EngineError) {
	if p.SessionID == "" {
		return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "session_id is required")
	}
	if p.Text == "" {
		return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "the prompt text is required")
	}
	if len(p.Attachments) > 0 {
		return nil, engineErr(EngineCodeInvalidParams, DataUnsupportedAttachment, "avenor sessions do not accept attachments")
	}
	if p.SubmissionID != "" && !validSubmissionID(p.SubmissionID) {
		return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "submission_id must be nonblank and at most 128 bytes")
	}
	actor, lookupErr := a.manager.lookup(p.SessionID)
	if lookupErr != nil {
		return nil, lookupErr
	}
	if actor != a {
		return nil, sessionNotFound(p.SessionID)
	}

	a.mu.Lock()
	if a.broken != nil {
		err := engineErr(EngineCodeServerError, DataSessionBroken, "session journal is broken: %v", a.broken)
		a.mu.Unlock()
		return nil, err
	}
	if a.closed {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "harness engine is closed")
	}
	if a.state.Closed || a.closedSession {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataSessionClosed, "the session %q is closed", a.id)
	}
	fingerprint := submissionFingerprint("run/prompt", p.Text)
	if p.SubmissionID != "" {
		if opID, ok := a.submissions[p.SubmissionID]; ok {
			entry := a.admits[opID]
			if entry == nil {
				a.mu.Unlock()
				return nil, engineErr(EngineCodeServerError, DataBusy, "submission admission is in progress")
			}
			if entry.rec.Fingerprint != "" && entry.rec.Fingerprint != fingerprint {
				a.mu.Unlock()
				return nil, engineErr(EngineCodeServerError, DataSubmissionConflict, "the submission ID names different input")
			}
			if entry.outcome == nil {
				a.mu.Unlock()
				return nil, engineErr(EngineCodeServerError, DataBusy, "submission admission is in progress")
			}
			outcome := entry.outcome
			a.mu.Unlock()
			return promptOutcomeReply(outcome)
		}
	}
	if a.state.Run != nil {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataBusy, "the session %q is running", a.id)
	}
	if a.hasUnreconciledAdmitLocked() {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataBusy, "the session has an unreconciled admission")
	}
	if a.linkPaused() || a.reserving {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataBusy, "the session is admitting a run")
	}
	if a.manager.supervisor == nil {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "avenor supervisor unavailable")
	}
	a.reserving = true
	a.mu.Unlock()
	control, gen, err := a.manager.supervisor.Ensure(ctx)
	var release func()
	defer func() {
		if control != nil {
			_ = control.Close()
		}
		if release != nil {
			afterReply(target, release)
		}
	}()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reserving = false
	if err != nil || a.closed {
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "avenor unavailable: %v", err)
	}
	if a.link != nil && a.link.rec.Gen != gen {
		a.handleGenerationLossLocked(a.link, errGenerationChanged)
	}
	if err := a.brokenErrorLocked(); err != nil {
		return nil, err
	}
	opID := a.manager.newID()
	admit := AdmitRecord{Kind: "spawn", OpID: opID, SubmissionID: p.SubmissionID, Fingerprint: fingerprint, Gen: gen, Text: p.Text}
	if link := a.link; link != nil {
		status, statusErr := control.Status(ctx, link.rec.RT)
		_ = a.resyncFromFileLocked(link)
		if err := a.brokenErrorLocked(); err != nil {
			return nil, err
		}
		if a.link == link {
			phase := strings.ToLower(stringFromMap(status, "phase"))
			s := strings.ToLower(stringFromMap(status, "status"))
			switch {
			case isDefinitiveRuntimeAbsent(statusErr) || ended(status):
				a.finishCancelTeardownLocked(link)
			case a.closing:
				return nil, engineErr(EngineCodeServerError, DataBusy, "session closing")
			case statusErr != nil:
				return nil, outcomeReplyError("unknown", "", statusErr.Error())
			case (s == "idle" || s == "parked") && (phase == "" || phase == "done" || phase == "parked"):
				admit.Kind = "prompt"
				admit.RT = link.rec.RT
			default:
				return nil, engineErr(EngineCodeServerError, DataBusy, "runtime not verified parked")
			}
		}
	}
	stateCopy := cloneState(a.state)
	if err := a.appendLocked(Batch{Kind: BatchAdmit, Admit: &admit, State: &stateCopy}); err != nil {
		return nil, err
	}
	entry := &admitState{rec: admit, order: a.nextAdmit}
	a.nextAdmit++
	a.admits[opID] = entry
	a.admitOrder = append(a.admitOrder, opID)
	if p.SubmissionID != "" {
		a.submissions[p.SubmissionID] = opID
	}
	fail := func(cause error, unknown bool) (any, *EngineError) {
		out := &OutcomeRecord{OpID: opID, Status: "refused", ErrorCode: DataUnavailable}
		if unknown {
			out.Status = "unknown"
			out.ErrorCode = ""
		}
		if _, err := a.recordOutcomeLocked(entry, out, nil); err != nil {
			return nil, err
		}
		return nil, outcomeReplyError(out.Status, out.ErrorCode, cause.Error())
	}
	accept := func(link *linkState) (any, *EngineError) {
		out := &OutcomeRecord{OpID: opID, Status: "accepted"}
		events, err := a.recordOutcomeLocked(entry, out, link)
		if err != nil {
			return nil, err
		}
		hold := make(chan struct{})
		link.paused = hold
		release = func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.closed || link.paused != hold {
				return
			}
			a.publishEventsLocked(events)
			close(hold)
			link.paused = nil
			a.notifyLiveStateLocked()
		}
		if link.sub == nil {
			if err := a.startSubscriptionLocked(ctx, link); err != nil {
				a.manager.logger.Warn("subscribe failed", "error", err)
			}
		}
		return promptOutcomeReply(out)
	}
	if link := a.link; link != nil {
		err := control.Prompt(ctx, link.rec.RT, p.Text, "follow-up", opID)
		if err == nil {
			return accept(link)
		}
		if !isDefinitivePromptRejection(err) {
			return fail(err, isTransportError(err))
		}
		a.handleRuntimeGoneLocked(link)
		// A fallback spawn is recoverable by label, unlike the rejected prompt.
		admit.Kind = "spawn"
		admit.RT = ""
		stateCopy = cloneState(a.state)
		if err := a.appendLocked(Batch{Kind: BatchAdmit, Admit: &admit, State: &stateCopy}); err != nil {
			return nil, err
		}
		entry.rec = admit
	}
	// Respawn with the backend session id (M6).
	onEventDir := filepath.Join(a.dir, "events")
	if err := os.MkdirAll(onEventDir, 0700); err != nil {
		return fail(err, false)
	}
	path := filepath.Join(onEventDir, opID+".ndjson")
	backendSessionID := a.backendSessionID
	spawnParams := avenor.SpawnParams{
		Backend:        a.manager.backend,
		Prompt:         p.Text,
		Dir:            a.meta.CanonicalDir,
		Model:          a.meta.Model,
		Thinking:       a.meta.Thinking,
		SessionID:      backendSessionID,
		Label:          "derby-" + opID,
		IdempotencyKey: opID,
		OnEvent:        path,
	}
	spawned, spawnErr := control.Spawn(ctx, spawnParams)
	if spawnErr != nil {
		return fail(spawnErr, isTransportError(spawnErr))
	}
	if spawned.RuntimeID == "" {
		return fail(errors.New("spawn returned no runtime id"), true)
	}
	if spawned.SessionID != "" {
		backendSessionID = spawned.SessionID
	}
	onEvent := spawned.OnEvent
	if onEvent == "" {
		onEvent = path
	}
	linkRec := LinkRecord{
		Gen: gen, RT: spawned.RuntimeID,
		BackendSessionID: backendSessionID, OnEvent: onEvent,
	}
	return accept(&linkState{rec: linkRec})
}

func promptOutcomeReply(outcome *OutcomeRecord) (any, *EngineError) {
	switch outcome.Status {
	case "accepted":
		return struct {
			RunID string `json:"run_id"`
		}{RunID: outcome.RunID}, nil
	case "refused":
		code := outcome.ErrorCode
		if code == "" {
			code = "refused"
		}
		return nil, engineErr(EngineCodeServerError, code, "submission was refused")
	default:
		return nil, engineErr(EngineCodeServerError, "unknown_outcome", "submission outcome is unknown")
	}
}

type cancelParams struct {
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id"`
}

func (a *sessionActor) cancel(ctx context.Context, p cancelParams) (any, *EngineError) {
	if p.SessionID == "" || p.RunID == "" {
		return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "session_id and run_id are required")
	}
	actor, lookupErr := a.manager.lookup(p.SessionID)
	if lookupErr != nil {
		return nil, lookupErr
	}
	if actor != a {
		return nil, sessionNotFound(p.SessionID)
	}
	a.mu.Lock()
	if a.broken != nil {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataSessionBroken, "session journal is broken")
	}
	if a.state.Run == nil || a.state.Run.RunID != p.RunID {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataRunNotFound, "the session %q has no active run %q", a.id, p.RunID)
	}
	link := a.link
	if link == nil {
		// No runtime is attached; settle the stranded run once.
		a.closing = false
		state, events, hist := Step(a.state, AvenorEvent{Event: "session.end", StopReason: "cancelled", EndKind: "run"})
		a.appendIngestLocked(nil, events, hist, state, nil)
		a.bumpRevLocked()
		a.notifyLiveStateLocked()
		a.mu.Unlock()
		return struct{}{}, nil
	}
	a.closing = true
	a.bumpRevLocked()
	a.notifyLiveStateLocked()
	rt := link.rec.RT
	gen := link.rec.Gen
	a.mu.Unlock()

	if a.manager.supervisor == nil {
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "avenor supervisor unavailable")
	}
	control, currentGen, err := a.manager.supervisor.Ensure(ctx)
	if err != nil {
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "avenor supervisor unavailable: %v", err)
	}
	defer func() { _ = control.Close() }()
	if currentGen != gen {
		a.mu.Lock()
		if a.link == link {
			a.handleGenerationLossLocked(link, errGenerationChanged)
		}
		a.mu.Unlock()
		return struct{}{}, nil
	}
	cancelErr := control.Cancel(ctx, rt)
	if cancelErr != nil && !isDefinitiveRuntimeAbsent(cancelErr) {
		if isTransportError(cancelErr) {
			return nil, engineErr(EngineCodeServerError, DataUnavailable, "cancel run: %v", cancelErr)
		}
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "cancel run: %v", cancelErr)
	}

	// Observe the runtime's terminal state when the supervisor already reports it.
	status, statusErr := control.Status(ctx, rt)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.link != link {
		return struct{}{}, nil
	}
	if cancelErr != nil && isDefinitiveRuntimeAbsent(cancelErr) {
		a.finishCancelTeardownLocked(link)
		return struct{}{}, nil
	}
	if statusErr == nil {
		statusStr := strings.ToLower(stringFromMap(status, "status"))
		if statusStr == "ended" || statusStr == "done" || statusStr == "failed" || statusStr == "killed" || statusStr == "timeout" || statusStr == "" {
			a.finishCancelTeardownLocked(link)
			return struct{}{}, nil
		}
	}
	return struct{}{}, nil
}

func (a *sessionActor) finishCancelTeardownLocked(link *linkState) {
	if a.link != link {
		return
	}
	if a.state.Run != nil {
		state, events, hist := Step(a.state, AvenorEvent{Event: "session.end", StopReason: "cancelled", EndKind: "run"})
		a.appendIngestLocked(link, events, hist, state, nil)
	}
	a.expireAsksLocked(link.rec.Gen, link.rec.RT)
	a.retireLinkLocked(link, true)
	a.closing = false
	a.bumpRevLocked()
	a.notifyLiveStateLocked()
}

func (a *sessionActor) closeSession(ctx context.Context) (any, *EngineError) {
	a.mu.Lock()
	if a.broken != nil {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataSessionBroken, "session journal is broken")
	}
	if a.reserving || a.linkPaused() {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataBusy, "admission in progress")
	}
	if a.closedSession || a.state.Closed {
		a.mu.Unlock()
		return struct{}{}, nil
	}
	link := a.link
	rt := ""
	gen := ""
	if link != nil {
		rt, gen = link.rec.RT, link.rec.Gen
	}
	a.state.Closed = true
	a.closedSession = true
	a.closing = false
	state := cloneState(a.state)
	if link != nil {
		retired := link.rec
		retired.Retired = true
		if a.journal != nil {
			_ = a.journal.Append(Batch{Kind: BatchLink, Link: &retired, State: &state})
		}
		if link.paused != nil {
			close(link.paused)
			link.paused = nil
		}
		if link.sub != nil {
			link.sub.terminate()
			link.sub = nil
		}
		a.link = nil
	} else if a.journal != nil {
		_ = a.journal.Append(Batch{Kind: BatchLink, State: &state})
	}
	a.expireAsksLocked("", "")
	a.bumpRevLocked()
	a.notifyLiveStateLocked()
	a.mu.Unlock()
	if rt != "" && a.manager.supervisor != nil {
		control, current, err := a.manager.supervisor.Ensure(ctx)
		if err == nil {
			if current == gen {
				_ = control.Cancel(ctx, rt)
			}
			_ = control.Close()
		}
	}
	return struct{}{}, nil
}
