package harness

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
)

const recoveryCallTimeout = 5 * time.Second

func (a *sessionActor) startupRecovery(ctx context.Context) {
	a.mu.Lock()
	if a.broken != nil || a.journal == nil {
		a.mu.Unlock()
		return
	}
	var pending []string
	for _, opID := range a.admitOrder {
		entry := a.admits[opID]
		if entry != nil && entry.rec.OpID != "" && entry.outcome == nil {
			pending = append(pending, opID)
		}
	}
	link := a.link
	if a.degraded != nil {
		a.cancelDegradedLocked(ctx)
	}
	runWithoutLink := link == nil && a.state.Run != nil
	a.mu.Unlock()

	for _, opID := range pending {
		if ctx.Err() != nil {
			return
		}
		a.reconcileAdmit(ctx, opID)
	}
	if ctx.Err() != nil {
		return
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
	active := link != nil && a.broken == nil
	a.mu.Unlock()
	if active {
		a.recoverLink(ctx, link)
	}
	a.mu.Lock()
	if ctx.Err() == nil && a.link == nil && a.broken == nil {
		a.expireAsksLocked("", "")
	}
	a.mu.Unlock()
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
		if ctx.Err() != nil {
			return
		}
		a.recordOutcomeLocked(entry, &OutcomeRecord{OpID: opID, Status: status, ErrorCode: code}, nil)
	}
	finishUnknown := func() { finish("unknown", "") }
	// A warm prompt never changes the original spawn label.
	if rec.Kind == "prompt" || a.manager.supervisor == nil || rec.Gen == "" {
		finishUnknown()
		return
	}
	call, cancel := context.WithTimeout(ctx, recoveryCallTimeout)
	defer cancel()
	control, gen, err := a.manager.supervisor.Attach(call)
	if err != nil || gen != rec.Gen {
		if control != nil {
			_ = control.Close()
		}
		finishUnknown()
		return
	}
	defer func() { _ = control.Close() }()
	rows, err := control.List(call)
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
	if ctx.Err() != nil {
		return
	}
	if onEvent == "" {
		onEvent = filepath.Join(a.dir, "events", opID+".ndjson")
	}
	events, errOutcome := a.recordOutcomeLocked(entry, &OutcomeRecord{OpID: opID, Status: "accepted"}, &linkState{rec: LinkRecord{Gen: gen, RT: rt, BackendSessionID: backend, OnEvent: onEvent}})
	if errOutcome == nil {
		a.publishEventsLocked(events)
		a.notifyLiveStateLocked()
	}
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
		a.degraded = nil
		a.link = link
		if out.BackendSessionID != "" {
			a.backendSessionID = out.BackendSessionID
		}
		a.bumpRevLocked()
	}
	return batch.Ev, nil
}

func (a *sessionActor) recoverLink(ctx context.Context, link *linkState) {
	fail := func(err error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if ctx.Err() == nil {
			a.handleGenerationLossLocked(link, err)
		}
	}
	if a.manager.supervisor == nil {
		fail(errors.New("no supervisor"))
		return
	}
	call, cancel := context.WithTimeout(ctx, recoveryCallTimeout)
	control, gen, err := a.manager.supervisor.Attach(call)
	cancel()
	if err != nil {
		fail(err)
		return
	}
	defer control.Close()
	if gen != link.rec.Gen {
		fail(errGenerationChanged)
		return
	}
	a.mu.Lock()
	if ctx.Err() == nil && a.link == link {
		_ = a.resyncFromFileLocked(link)
	}
	active := a.link == link
	a.mu.Unlock()
	if !active {
		return
	}
	call, cancel = context.WithTimeout(ctx, recoveryCallTimeout)
	status, statusErr := control.Status(call, link.rec.RT)
	cancel()
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil || a.link != link {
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
	if ended(status) {
		a.handleRuntimeGoneLocked(link)
		return
	}
	a.reconcilePendingAskLocked(link.rec.Gen, link.rec.RT, status)
	a.startSubscriptionLocked(ctx, link)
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

func parked(status map[string]any) bool {
	phase := strings.ToLower(stringFromMap(status, "phase"))
	s := strings.ToLower(stringFromMap(status, "status"))
	return (s == "idle" || s == "parked") && (phase == "" || phase == "done" || phase == "parked")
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

func ensureForAdmission(ctx context.Context, s Supervisor) (*avenor.Control, string, func(), error) {
	if owner, ok := s.(interface {
		EnsureForAdmission(context.Context) (*avenor.Control, string, func(), error)
	}); ok {
		return owner.EnsureForAdmission(ctx)
	}
	c, gen, err := s.Ensure(ctx)
	return c, gen, nil, err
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
	if a.recovering.Load() {
		return nil, engineErr(EngineCodeServerError, DataBusy, "session recovery in progress")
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
	control, gen, releaseLease, err := ensureForAdmission(ctx, a.manager.supervisor)
	var release func()
	defer func() {
		if control != nil {
			_ = control.Close()
		}
		if releaseLease != nil {
			releaseLease()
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
			switch {
			case isDefinitiveRuntimeAbsent(statusErr) || ended(status):
				a.finishCancelTeardownLocked(link)
			case a.closing:
				return nil, engineErr(EngineCodeServerError, DataBusy, "session closing")
			case statusErr != nil:
				return nil, outcomeReplyError("unknown", "", statusErr.Error())
			case parked(status):
				admit.Kind = "prompt"
				admit.RT = link.rec.RT
			default:
				return nil, engineErr(EngineCodeServerError, DataBusy, "runtime not verified parked")
			}
		}
	}
	// Never overlap a resumed backend session with a still-running degraded runtime.
	if a.degraded != nil {
		a.checkDegradedLocked(ctx, control, gen, true)
		if err := a.brokenErrorLocked(); err != nil {
			return nil, err
		}
		if a.degraded != nil {
			return nil, engineErr(EngineCodeServerError, DataBusy, "awaiting degraded runtime teardown")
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
	refuse := func(code string, cause error, unknown bool) (any, *EngineError) {
		out := &OutcomeRecord{OpID: opID, Status: "refused", ErrorCode: code}
		if unknown {
			out.Status = "unknown"
			out.ErrorCode = ""
		}
		if _, err := a.recordOutcomeLocked(entry, out, nil); err != nil {
			return nil, err
		}
		return nil, outcomeReplyError(out.Status, out.ErrorCode, cause.Error())
	}
	fail := func(cause error, unknown bool) (any, *EngineError) {
		return refuse(DataUnavailable, cause, unknown)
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
			ctx, cancel := context.WithTimeout(context.Background(), engineCallTimeout)
			defer cancel()
			a.startSubscriptionLocked(ctx, link)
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
	if placementErr := a.manager.checkPlaced(a.meta, gen); placementErr != nil {
		return refuse(placementErr.DataCode, errors.New(placementErr.Message), false)
	}
	onEventDir := filepath.Join(a.dir, "events")
	if err := os.MkdirAll(onEventDir, 0700); err != nil {
		return fail(err, false)
	}
	path := filepath.Join(onEventDir, opID+".ndjson")
	backendSessionID := a.backendSessionID
	backend := a.manager.backend
	if backend == "" {
		var ok bool
		backend, ok = AvenorBackend(a.meta.Harness)
		if !ok {
			backend = HarnessAgy
		}
	}
	thinking := a.meta.Thinking
	if backendSessionID != "" && !SupportsThinkingOnResume(a.meta.Harness) {
		thinking = ""
	}
	spawnParams := avenor.SpawnParams{
		Backend:        backend,
		Prompt:         p.Text,
		Dir:            a.meta.CanonicalDir,
		Model:          a.meta.Model,
		Thinking:       thinking,
		SessionID:      backendSessionID,
		Label:          "derby-" + opID,
		IdempotencyKey: opID,
		OnEvent:        path,
	}
	var (
		spawned  avenor.SpawnResult
		spawnErr error
	)
	if placement := a.meta.Placement; placement != "" {
		spawned, spawnErr = control.SpawnMCP(ctx, avenor.SpawnMCPParams{SpawnParams: spawnParams, Placement: placement})
	} else {
		spawned, spawnErr = control.Spawn(ctx, spawnParams)
	}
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
	defer a.mu.Unlock()
	if a.linkPaused() {
		return nil, engineErr(EngineCodeServerError, DataBusy, "admission pending reply")
	}
	if err := a.cancelLocked(ctx); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}
func (a *sessionActor) cancelDegradedLocked(ctx context.Context) {
	if a.degraded == nil || a.manager.supervisor == nil || a.broken != nil {
		return
	}
	call, cancel := context.WithTimeout(ctx, recoveryCallTimeout)
	defer cancel()
	control, gen, err := a.manager.supervisor.Attach(call)
	if err != nil {
		return
	}
	defer control.Close()
	a.checkDegradedLocked(call, control, gen, true)
}

// A successful cancel only acknowledges the request. Until status confirms
// exit the old runtime can still own the backend session, even when idle.
func (a *sessionActor) checkDegradedLocked(ctx context.Context, control *avenor.Control, gen string, requestCancel bool) {
	old := *a.degraded
	if old.Gen == gen {
		if requestCancel {
			_ = control.Cancel(ctx, old.RT)
		}
		status, err := control.Status(ctx, old.RT)
		if !ended(status) && !isDefinitiveRuntimeAbsent(err) {
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	old.Degraded = false
	if a.appendLocked(Batch{Kind: BatchLink, Link: &old, State: &a.state}) != nil {
		return
	}
	a.degraded = nil
	a.bumpRevLocked()
	a.notifyLiveStateLocked()
}

func (a *sessionActor) cancelLocked(ctx context.Context) *EngineError {
	link := a.link
	if link == nil {
		a.finishCancelTeardownLocked(nil)
		return a.brokenErrorLocked()
	}
	if a.manager.supervisor == nil {
		return engineErr(EngineCodeServerError, DataUnavailable, "no supervisor")
	}
	control, gen, err := a.manager.supervisor.Ensure(ctx)
	if err != nil {
		return engineErr(EngineCodeServerError, DataUnavailable, "cancel: %v", err)
	}
	defer control.Close()
	if gen != link.rec.Gen {
		a.handleGenerationLossLocked(link, errGenerationChanged)
		return a.brokenErrorLocked()
	}
	err = control.Cancel(ctx, link.rec.RT)
	if err != nil && !isDefinitiveRuntimeAbsent(err) {
		if isTransportError(err) {
			a.closing = true
			a.bumpRevLocked()
			a.notifyLiveStateLocked()
		}
		return engineErr(EngineCodeServerError, DataUnavailable, "cancel: %v", err)
	}
	a.closing = true
	if err != nil {
		a.finishCancelTeardownLocked(link)
	} else {
		status, statusErr := control.Status(ctx, link.rec.RT)
		if ended(status) || isDefinitiveRuntimeAbsent(statusErr) {
			a.finishCancelTeardownLocked(link)
		} else {
			a.bumpRevLocked()
			a.notifyLiveStateLocked()
		}
	}
	return a.brokenErrorLocked()
}
func (a *sessionActor) finishCancelTeardownLocked(link *linkState) {
	if link != nil {
		_ = a.resyncFromFileLocked(link)
		if a.link != link || a.broken != nil {
			return
		}
	}
	if a.state.Run != nil {
		state, events, hist := Step(a.state, AvenorEvent{Event: "session.end", StopReason: "cancelled", EndKind: "run"})
		a.appendIngestLocked(link, events, hist, state)
	}
	if link != nil {
		a.expireAsksLocked(link.rec.Gen, link.rec.RT)
		a.retireLinkLocked(link, true)
	}
	if a.broken != nil {
		return
	}
	a.closing = false
	a.bumpRevLocked()
	a.notifyLiveStateLocked()
}
func (a *sessionActor) closeSession(ctx context.Context) (any, *EngineError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.brokenErrorLocked(); err != nil {
		return nil, err
	}
	if a.state.Closed {
		return struct{}{}, nil
	}
	if a.recovering.Load() || a.reserving || a.linkPaused() {
		return nil, engineErr(EngineCodeServerError, DataBusy, "admission pending")
	}
	if a.degraded != nil {
		a.cancelDegradedLocked(ctx)
		if a.degraded != nil {
			return nil, engineErr(EngineCodeServerError, DataBusy, "awaiting degraded runtime teardown")
		}
	}
	if a.link != nil || a.state.Run != nil {
		if err := a.cancelLocked(ctx); err != nil {
			return nil, err
		}
		if a.link != nil {
			return nil, engineErr(EngineCodeServerError, DataBusy, "awaiting runtime teardown")
		}
	}
	a.expireAsksLocked("", "")
	state := cloneState(a.state)
	state.Closed = true
	if err := a.appendLocked(Batch{Kind: BatchLink, State: &state}); err != nil {
		return nil, err
	}
	a.state = state
	a.closedSession = true
	a.bumpRevLocked()
	a.notifyLiveStateLocked()
	return struct{}{}, nil
}
