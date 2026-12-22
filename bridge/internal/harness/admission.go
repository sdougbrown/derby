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

	finishUnknown := func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		entry := a.admits[opID]
		if entry == nil || entry.outcome != nil {
			return
		}
		out := &OutcomeRecord{OpID: opID, Status: "unknown"}
		state := cloneState(a.state)
		if a.journal != nil {
			_ = a.journal.Append(Batch{Kind: BatchOutcome, Outcome: out, State: &state})
		}
		entry.outcome = out
	}
	finishRefused := func(code string) {
		a.mu.Lock()
		defer a.mu.Unlock()
		entry := a.admits[opID]
		if entry == nil || entry.outcome != nil {
			return
		}
		out := &OutcomeRecord{OpID: opID, Status: "refused", ErrorCode: code}
		state := cloneState(a.state)
		if a.journal != nil {
			_ = a.journal.Append(Batch{Kind: BatchOutcome, Outcome: out, State: &state})
		}
		entry.outcome = out
	}

	if a.manager.supervisor == nil || rec.Gen == "" {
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
		finishRefused("refused")
		return
	}
	rt := stringFromMap(matched, "runtime_id")
	backend := stringFromMap(matched, "session_id")
	onEvent := stringFromMap(matched, "on_event", "event_path")
	if rt == "" {
		finishRefused("refused")
		return
	}

	a.mu.Lock()
	entry = a.admits[opID]
	if entry == nil || entry.outcome != nil {
		a.mu.Unlock()
		return
	}
	runID := a.manager.newID()
	state, events, hist := Admit(a.state, AdmitInfo{
		RunID:        runID,
		SubmissionID: rec.SubmissionID,
		Text:         rec.Text,
		At:           a.manager.clock(),
	})
	state.SessionID = a.id
	linkRec := LinkRecord{Gen: gen, RT: rt, BackendSessionID: backend, OnEvent: onEvent}
	outcome := &OutcomeRecord{
		OpID:             opID,
		Status:           "accepted",
		RunID:            runID,
		RT:               rt,
		Gen:              gen,
		BackendSessionID: backend,
		OnEvent:          onEvent,
	}
	if a.journal != nil {
		batch := Batch{
			Kind:    BatchOutcome,
			Outcome: outcome,
			Link:    &linkRec,
			Ev:      events,
			Hist:    hist,
			State:   &state,
		}
		if err := a.journal.Append(batch); err != nil {
			a.manager.logger.Error("harness journal append failed", "session", a.id, "error", err)
			a.mu.Unlock()
			return
		}
	}
	a.state = state
	entry.outcome = outcome
	if backend != "" {
		a.backendSessionID = backend
	}
	link := &linkState{rec: linkRec}
	a.link = link
	a.publishEventsLocked(events)
	a.bumpRevLocked()
	a.notifyLiveStateLocked()
	_ = a.startSubscriptionLocked(ctx, link)
	_ = a.resyncFromFileLocked(link)
	a.mu.Unlock()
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

func isDefinitiveRuntimeAbsent(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	if strings.Contains(text, "not found") || strings.Contains(text, "has ended") || strings.Contains(text, "no such runtime") {
		return true
	}
	var rpcErr *avenor.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == -32000 {
		return strings.Contains(strings.ToLower(rpcErr.Message), "not found") ||
			strings.Contains(strings.ToLower(rpcErr.Message), "has ended")
	}
	return false
}

func isDefinitivePromptRejection(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{"not found", "has ended", "not parked", "not idle", "not running"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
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
	if a.linkPaused() {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataBusy, "the session is admitting a run")
	}
	a.mu.Unlock()

	if a.manager.supervisor == nil {
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "avenor supervisor unavailable")
	}
	control, gen, err := a.manager.supervisor.Ensure(ctx)
	if err != nil {
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "avenor supervisor unavailable: %v", err)
	}
	defer func() { _ = control.Close() }()

	a.mu.Lock()
	if a.state.Run != nil {
		a.mu.Unlock()
		return nil, engineErr(EngineCodeServerError, DataBusy, "the session %q is running", a.id)
	}
	if a.link != nil && a.link.rec.Gen != gen {
		a.handleGenerationLossLocked(a.link, errGenerationChanged)
	}
	if a.closing {
		if link := a.link; link != nil && link.rec.Gen == gen {
			status, statusErr := control.Status(ctx, link.rec.RT)
			statusStr := ""
			if statusErr == nil {
				statusStr = strings.ToLower(stringFromMap(status, "status"))
			}
			terminal := statusErr != nil && isDefinitiveRuntimeAbsent(statusErr)
			if statusErr == nil && (statusStr == "ended" || statusStr == "done" || statusStr == "failed" || statusStr == "killed" || statusStr == "timeout" || statusStr == "") {
				terminal = true
			}
			if terminal {
				a.finishCancelTeardownLocked(link)
			}
		} else {
			a.closing = false
		}
		if a.closing {
			a.mu.Unlock()
			return nil, engineErr(EngineCodeServerError, DataBusy, "the session %q is closing", a.id)
		}
	}

	// Journal admission before any spawn or prompt reaches Avenor.
	opID := a.manager.newID()
	admit := AdmitRecord{
		OpID:         opID,
		SubmissionID: p.SubmissionID,
		Fingerprint:  fingerprint,
		Gen:          gen,
		Text:         p.Text,
	}
	stateCopy := cloneState(a.state)
	if a.journal != nil {
		if err := a.journal.Append(Batch{Kind: BatchAdmit, Admit: &admit, State: &stateCopy}); err != nil {
			a.mu.Unlock()
			return nil, engineErr(EngineCodeServerError, DataUnavailable, "journal admission: %v", err)
		}
	}
	entry := &admitState{rec: admit, order: a.nextAdmit}
	a.nextAdmit++
	a.admits[opID] = entry
	a.admitOrder = append(a.admitOrder, opID)
	if p.SubmissionID != "" {
		a.submissions[p.SubmissionID] = opID
	}

	finishOutcome := func(outcome *OutcomeRecord, admitEvents []Event, hist []HistoryItem, newState *State, link *linkState, hold chan struct{}) {
		if newState == nil {
			s := cloneState(a.state)
			newState = &s
		}
		if newState.SessionID == "" {
			newState.SessionID = a.id
		}
		batch := Batch{Kind: BatchOutcome, Outcome: outcome, Ev: admitEvents, Hist: hist, State: newState}
		if link != nil {
			rec := link.rec
			batch.Link = &rec
		}
		if a.journal != nil {
			if err := a.journal.Append(batch); err != nil {
				a.manager.logger.Error("harness journal append failed", "session", a.id, "error", err)
				a.degraded = true
			}
		}
		entry.outcome = outcome
		if outcome.Status == "accepted" {
			a.state = *newState
			if outcome.BackendSessionID != "" {
				a.backendSessionID = outcome.BackendSessionID
			}
			if link != nil {
				a.link = link
			}
		}
		if hold != nil && link != nil {
			release := func() {
				a.publishEventsLocked(admitEvents)
				if link.paused == hold {
					close(link.paused)
					link.paused = nil
				}
			}
			if target != nil {
				afterReply(target, func() {
					a.mu.Lock()
					release()
					a.mu.Unlock()
				})
			} else {
				release()
			}
		} else if len(admitEvents) > 0 {
			a.publishEventsLocked(admitEvents)
		}
		if outcome.Status == "accepted" {
			a.bumpRevLocked()
			a.notifyLiveStateLocked()
		}
	}

	// Try the warm follow-up path on a verified parked runtime.
	if link := a.link; link != nil && link.rec.Gen == gen {
		status, statusErr := control.Status(ctx, link.rec.RT)
		if statusErr != nil {
			if isDefinitiveRuntimeAbsent(statusErr) {
				_ = a.resyncFromFileLocked(link)
				a.retireLinkLocked(link, true)
			} else {
				outcome := &OutcomeRecord{OpID: opID, Status: "unknown"}
				finishOutcome(outcome, nil, nil, nil, nil, nil)
				a.mu.Unlock()
				return nil, outcomeReplyError("unknown", "unknown_outcome", statusErr.Error())
			}
		} else {
			_ = a.resyncFromFileLocked(link)
			statusStr := strings.ToLower(stringFromMap(status, "status"))
			phase := strings.ToLower(stringFromMap(status, "phase"))
			parked := (statusStr == "idle" || statusStr == "parked") && (phase == "" || phase == "done" || phase == "parked")
			if a.link != link {
				// resync retired the link
			} else if statusStr == "ended" || statusStr == "done" || statusStr == "failed" || statusStr == "killed" || statusStr == "timeout" {
				a.retireLinkLocked(link, true)
			} else if !parked {
				// Definitive rejection: the hinted runtime is not parked.
				a.retireLinkLocked(link, true)
			} else {
				if link.paused == nil {
					link.paused = make(chan struct{})
				}
				hold := link.paused
				promptErr := control.Prompt(ctx, link.rec.RT, p.Text, "follow-up", opID)
				if promptErr == nil {
					runID := a.manager.newID()
					state, events, hist := Admit(a.state, AdmitInfo{
						RunID: runID, SubmissionID: p.SubmissionID, Text: p.Text, At: a.manager.clock(),
					})
					outcome := &OutcomeRecord{
						OpID: opID, Status: "accepted", RunID: runID,
						RT: link.rec.RT, Gen: link.rec.Gen,
						BackendSessionID: link.rec.BackendSessionID, OnEvent: link.rec.OnEvent,
					}
					finishOutcome(outcome, events, hist, &state, link, hold)
					a.mu.Unlock()
					return struct {
						RunID string `json:"run_id"`
					}{RunID: runID}, nil
				}
				if link.paused == hold {
					close(link.paused)
					link.paused = nil
				}
				if isDefinitivePromptRejection(promptErr) {
					_ = a.resyncFromFileLocked(link)
					a.retireLinkLocked(link, true)
				} else if isTransportError(promptErr) {
					outcome := &OutcomeRecord{OpID: opID, Status: "unknown"}
					finishOutcome(outcome, nil, nil, nil, nil, nil)
					a.mu.Unlock()
					return nil, outcomeReplyError("unknown", "unknown_outcome", promptErr.Error())
				} else {
					outcome := &OutcomeRecord{OpID: opID, Status: "refused", ErrorCode: "unavailable"}
					finishOutcome(outcome, nil, nil, nil, nil, nil)
					a.mu.Unlock()
					return nil, outcomeReplyError("refused", "unavailable", promptErr.Error())
				}
			}
		}
	}

	// Respawn with the backend session id (M6).
	onEventDir := filepath.Join(a.dir, "events")
	if err := os.MkdirAll(onEventDir, 0o700); err != nil {
		outcome := &OutcomeRecord{OpID: opID, Status: "refused", ErrorCode: "unavailable"}
		finishOutcome(outcome, nil, nil, nil, nil, nil)
		a.mu.Unlock()
		return nil, outcomeReplyError("refused", "unavailable", err.Error())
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
		if isTransportError(spawnErr) {
			outcome := &OutcomeRecord{OpID: opID, Status: "unknown"}
			finishOutcome(outcome, nil, nil, nil, nil, nil)
			a.mu.Unlock()
			return nil, outcomeReplyError("unknown", "unknown_outcome", spawnErr.Error())
		}
		outcome := &OutcomeRecord{OpID: opID, Status: "refused", ErrorCode: "unavailable"}
		finishOutcome(outcome, nil, nil, nil, nil, nil)
		a.mu.Unlock()
		return nil, outcomeReplyError("refused", "unavailable", spawnErr.Error())
	}
	if spawned.RuntimeID == "" {
		outcome := &OutcomeRecord{OpID: opID, Status: "refused", ErrorCode: "refused"}
		finishOutcome(outcome, nil, nil, nil, nil, nil)
		a.mu.Unlock()
		return nil, outcomeReplyError("refused", "refused", "spawn returned no runtime id")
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
	hold := make(chan struct{})
	link := &linkState{rec: linkRec, paused: hold}
	runID := a.manager.newID()
	state, events, hist := Admit(a.state, AdmitInfo{
		RunID: runID, SubmissionID: p.SubmissionID, Text: p.Text, At: a.manager.clock(),
	})
	outcome := &OutcomeRecord{
		OpID: opID, Status: "accepted", RunID: runID,
		RT: spawned.RuntimeID, Gen: gen,
		BackendSessionID: backendSessionID, OnEvent: onEvent,
	}
	finishOutcome(outcome, events, hist, &state, link, hold)
	if err := a.startSubscriptionLocked(ctx, link); err != nil {
		a.manager.logger.Warn("engine could not subscribe to spawned runtime", "session", a.id, "runtime", spawned.RuntimeID, "error", err)
	}
	a.mu.Unlock()
	return struct {
		RunID string `json:"run_id"`
	}{RunID: runID}, nil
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
