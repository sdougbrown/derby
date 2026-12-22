package harness

import (
	"context"
	"encoding/json"
)

type loadParams struct {
	SessionID  string `json:"session_id"`
	SessionDir string `json:"session_dir"`
}

type attachParams struct {
	SessionID string `json:"session_id"`
	AfterSeq  int64  `json:"after_seq"`
}

type detachParams struct {
	SessionID string `json:"session_id"`
}

type historyParams struct {
	SessionID       string `json:"session_id"`
	BeforeSeq       int64  `json:"before_seq"`
	Limit           int    `json:"limit"`
	IncludeThinking bool   `json:"include_thinking"`
}

type liveStateParams struct {
	SessionID string `json:"session_id"`
}

type submissionParams struct {
	SessionID    string `json:"session_id"`
	SubmissionID string `json:"submission_id"`
}

type closeParams struct {
	SessionID string `json:"session_id"`
}

type attachResult struct {
	SessionID        string `json:"session_id"`
	Opening          int64  `json:"opening"`
	Replayed         int    `json:"replayed"`
	HistoryBeforeSeq int64  `json:"history_before_seq"`
}

type historyResult struct {
	Items   []HistoryItem `json:"items"`
	HasMore bool          `json:"has_more"`
}

type liveStateSession struct {
	ID string `json:"id"`
}

type liveStateRun struct {
	ID    string `json:"id"`
	Phase string `json:"phase"`
}

type liveStateSnapshot struct {
	Session   liveStateSession `json:"session"`
	Admission string           `json:"admission"`
	Rev       int64            `json:"rev"`
	Truncated bool             `json:"truncated"`
	Run       *liveStateRun    `json:"run,omitempty"`
}

type liveStateResult struct {
	Opening int64             `json:"opening"`
	State   liveStateSnapshot `json:"state"`
}

type submissionResult struct {
	Status    string `json:"status"`
	RunID     string `json:"run_id,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
}

// Dispatch handles every session-scoped method routed to an Avenor session.
func (m *Manager) Dispatch(method string, raw json.RawMessage, target Target) (any, *EngineError) {
	ctx, cancel := context.WithTimeout(context.Background(), engineCallTimeout)
	defer cancel()
	switch method {
	case "session/load":
		var p loadParams
		if err := decodeEngineParams(raw, &p); err != nil {
			return nil, err
		}
		if p.SessionDir != "" {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "session_dir overrides are not allowed")
		}
		if p.SessionID == "" {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "session_id is required")
		}
		actor, err := m.acquire(p.SessionID, method == "run/prompt")
		if err != nil {
			return nil, err
		}
		defer actor.release()
		return actor.load(ctx, target)
	case "session/attach":
		var p attachParams
		if err := decodeEngineParams(raw, &p); err != nil {
			return nil, err
		}
		if p.SessionID == "" {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "session_id is required")
		}
		if p.AfterSeq < 0 {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "after_seq must not be negative")
		}
		actor, err := m.acquire(p.SessionID, method == "run/prompt")
		if err != nil {
			return nil, err
		}
		defer actor.release()
		return actor.attach(ctx, target, p.AfterSeq)
	case "session/detach":
		var p detachParams
		if err := decodeEngineParams(raw, &p); err != nil {
			return nil, err
		}
		if p.SessionID == "" {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "session_id is required")
		}
		actor, err := m.acquire(p.SessionID, method == "run/prompt")
		if err != nil {
			return nil, err
		}
		defer actor.release()
		return actor.detach(target)
	case "session/history":
		var p historyParams
		if err := decodeEngineParams(raw, &p); err != nil {
			return nil, err
		}
		if p.SessionID == "" {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "session_id is required")
		}
		if p.BeforeSeq < 0 || p.Limit < 0 {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "before_seq and limit must not be negative")
		}
		actor, err := m.acquire(p.SessionID, method == "run/prompt")
		if err != nil {
			return nil, err
		}
		defer actor.release()
		actor.mu.Lock()
		defer actor.mu.Unlock()
		if actor.broken != nil {
			return nil, engineErr(EngineCodeServerError, DataSessionBroken, "session journal is broken: %v", actor.broken)
		}
		limit := p.Limit
		if limit == 0 {
			limit = 100
		}
		if limit > 500 {
			limit = 500
		}
		items, more := actor.journal.History(p.BeforeSeq, int64(limit), p.IncludeThinking)
		if items == nil {
			items = []HistoryItem{}
		}
		return historyResult{Items: items, HasMore: more}, nil
	case "session/live_state":
		var p liveStateParams
		if err := decodeEngineParams(raw, &p); err != nil {
			return nil, err
		}
		if p.SessionID == "" {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "session_id is required")
		}
		actor, err := m.acquire(p.SessionID, method == "run/prompt")
		if err != nil {
			return nil, err
		}
		defer actor.release()
		actor.mu.Lock()
		defer actor.mu.Unlock()
		snapshot := liveStateSnapshot{
			Session:   liveStateSession{ID: actor.id},
			Admission: actor.admissionLocked(),
			Rev:       actor.rev,
			Truncated: true,
		}
		if actor.state.Run != nil {
			snapshot.Run = &liveStateRun{ID: actor.state.Run.RunID, Phase: "active"}
		}
		return liveStateResult{Opening: int64(actor.opening), State: snapshot}, nil
	case "session/submission":
		var p submissionParams
		if err := decodeEngineParams(raw, &p); err != nil {
			return nil, err
		}
		if p.SessionID == "" {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "session_id is required")
		}
		if !validSubmissionID(p.SubmissionID) {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "submission_id must be nonblank and at most 128 bytes")
		}
		actor, err := m.acquire(p.SessionID, method == "run/prompt")
		if err != nil {
			return nil, err
		}
		defer actor.release()
		actor.mu.Lock()
		defer actor.mu.Unlock()
		if actor.broken != nil {
			return nil, engineErr(EngineCodeServerError, DataSessionBroken, "session journal is broken: %v", actor.broken)
		}
		opID := actor.submissions[p.SubmissionID]
		if opID == "" {
			return submissionResult{Status: "unknown"}, nil
		}
		entry := actor.admits[opID]
		if entry == nil || entry.outcome == nil {
			return submissionResult{Status: "unknown"}, nil
		}
		out := entry.outcome
		switch out.Status {
		case "accepted":
			return submissionResult{Status: "accepted", RunID: out.RunID}, nil
		case "refused":
			code := out.ErrorCode
			if code == "" {
				code = "refused"
			}
			return submissionResult{Status: "refused", ErrorCode: code}, nil
		default:
			return submissionResult{Status: "unknown"}, nil
		}
	case "run/prompt":
		var p promptParams
		if err := decodeEngineParams(raw, &p); err != nil {
			return nil, err
		}
		actor, err := m.acquire(p.SessionID, method == "run/prompt")
		if err != nil {
			return nil, err
		}
		defer actor.release()
		return actor.prompt(ctx, p, target)
	case "run/cancel":
		var p cancelParams
		if err := decodeEngineParams(raw, &p); err != nil {
			return nil, err
		}
		actor, err := m.acquire(p.SessionID, method == "run/prompt")
		if err != nil {
			return nil, err
		}
		defer actor.release()
		return actor.cancel(ctx, p)
	case "session/close":
		var p closeParams
		if err := decodeEngineParams(raw, &p); err != nil {
			return nil, err
		}
		if p.SessionID == "" {
			return nil, engineErr(EngineCodeInvalidParams, DataInvalidParams, "session_id is required")
		}
		actor, err := m.acquire(p.SessionID, method == "run/prompt")
		if err != nil {
			return nil, err
		}
		defer actor.release()
		return actor.closeSession(ctx)
	default:
		var fields struct {
			SessionID string `json:"session_id"`
		}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &fields)
		}
		if fields.SessionID != "" {
			if _, err := m.lookup(fields.SessionID); err != nil {
				return nil, err
			}
		}
		return nil, engineErr(EngineCodeMethodNotFound, DataUnsupported, "the method %q is not supported for Avenor sessions", method)
	}
}

func (a *sessionActor) load(ctx context.Context, target Target) (any, *EngineError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.broken != nil {
		return nil, engineErr(EngineCodeServerError, DataSessionBroken, "session journal is broken: %v", a.broken)
	}
	if a.state.Closed || a.closedSession {
		return nil, engineErr(EngineCodeServerError, DataSessionClosed, "the session %q is closed", a.id)
	}
	if target == nil {
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "session/load needs a connection")
	}
	_, historyBefore, attachErr := a.attachLocked(target, 0)
	if attachErr != nil {
		return nil, attachErr
	}
	return SessionInfo{
		SessionID:        a.id,
		Mode:             SessionModeLogged,
		Models:           modelRoles(a.meta.Model),
		Opening:          int64(a.opening),
		HistoryBeforeSeq: historyBefore,
	}, nil
}

func (a *sessionActor) attach(ctx context.Context, target Target, afterSeq int64) (any, *EngineError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.broken != nil {
		return nil, engineErr(EngineCodeServerError, DataSessionBroken, "session journal is broken: %v", a.broken)
	}
	if a.state.Closed || a.closedSession {
		return nil, engineErr(EngineCodeServerError, DataSessionClosed, "the session %q is closed", a.id)
	}
	if target == nil {
		return nil, engineErr(EngineCodeServerError, DataUnavailable, "session/attach needs a connection")
	}
	replayed, historyBefore, attachErr := a.attachLocked(target, afterSeq)
	if attachErr != nil {
		return nil, attachErr
	}
	return attachResult{
		SessionID:        a.id,
		Opening:          int64(a.opening),
		Replayed:         replayed,
		HistoryBeforeSeq: historyBefore,
	}, nil
}

func (a *sessionActor) attachLocked(target Target, afterSeq int64) (int, int64, *EngineError) {
	reply := target
	target = clientTarget(target)
	// Replace any earlier attachment held by this connection.
	out := a.clients[:0]
	for _, att := range a.clients {
		if att.target != target {
			out = append(out, att)
		}
	}
	clear(a.clients[len(out):])
	a.clients = out
	watermark := a.journal.EventWatermark()
	events := a.journal.Events(watermark)
	replayed := 0
	for _, ev := range events {
		if ev.Seq <= afterSeq {
			continue
		}
		if err := target.Notify("event", ev); err != nil {
			return 0, 0, engineErr(EngineCodeServerError, DataUnavailable, "replay notification failed: %v", err)
		}
		replayed++
	}
	historyBefore := a.journal.HistoryWatermark() + 1
	att := &clientAttachment{target: target, live: false, cursor: watermark}
	a.clients = append(a.clients, att)
	a.mu.Unlock()
	afterReply(reply, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		found := false
		for _, current := range a.clients {
			if current == att {
				found = true
				break
			}
		}
		if !found || a.closed {
			return
		}
		att.live = true
		latest := a.journal.EventWatermark()
		for _, ev := range a.journal.Events(latest) {
			if ev.Seq <= att.cursor {
				continue
			}
			if err := att.target.Notify("event", ev); err != nil {
				att.live = false
				return
			}
			att.cursor = ev.Seq
		}
		a.deliverPendingAsksToLocked(att)
	})
	a.mu.Lock()
	return replayed, historyBefore, nil
}

func clientTarget(target Target) Target {
	if req, ok := target.(interface{ ClientTarget() Target }); ok {
		return req.ClientTarget()
	}
	return target
}
func (a *sessionActor) detach(target Target) (any, *EngineError) {
	target = clientTarget(target)
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.clients[:0]
	removed := false
	for _, att := range a.clients {
		if att.target == target {
			removed = true
			continue
		}
		out = append(out, att)
	}
	clear(a.clients[len(out):])
	a.clients = out
	if !removed {
		return nil, engineErr(EngineCodeServerError, DataNotAttached, "the connection holds no attachment to the session %q", a.id)
	}
	a.clearTargetFromAsksLocked(target)
	return struct{}{}, nil
}
