package harness

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
)

var errGenerationChanged = errors.New("avenor generation changed")

func (s *subscriptionRun) terminate() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		close(s.stop)
		if s.sub != nil {
			_ = s.sub.Close()
		}
		if s.control != nil {
			_ = s.control.Close()
		}
	})
}

func (a *sessionActor) runSubscription(link *linkState, sr *subscriptionRun) {
	defer close(sr.done)
	if hold := a.manager.holdIngest; hold != nil {
		if ch := hold(link.rec.RT); ch != nil {
			select {
			case <-ch:
			case <-sr.stop:
				return
			}
		}
	}
	for {
		select {
		case raw, ok := <-sr.sub.Events():
			if !ok {
				err := sr.sub.Err()
				if errors.Is(err, avenor.ErrLagged) {
					a.handleSubscriptionLag(link, sr)
				} else {
					a.handleGenerationLoss(link, sr, err)
				}
				return
			}
			a.ingestRaw(link, sr, raw)
		case <-sr.stop:
			return
		}
	}
}

func decodeAvenorEvent(raw map[string]any) (AvenorEvent, bool) {
	data, err := json.Marshal(raw)
	if err != nil {
		return AvenorEvent{}, false
	}
	var ev AvenorEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		return AvenorEvent{}, false
	}
	if ev.Event == "" {
		return AvenorEvent{}, false
	}
	return ev, true
}

func (a *sessionActor) waitUnpaused(link *linkState, sr *subscriptionRun) bool {
	for {
		a.mu.Lock()
		if a.closed || a.link != link || link.sub != sr {
			a.mu.Unlock()
			return false
		}
		paused := link.paused
		if paused == nil {
			return true
		}
		a.mu.Unlock()
		select {
		case <-paused:
		case <-sr.stop:
			return false
		}
	}
}

func (a *sessionActor) ingestRaw(link *linkState, sr *subscriptionRun, raw map[string]any) {
	ev, ok := decodeAvenorEvent(raw)
	if !ok {
		return
	}
	if sr == nil || !a.waitUnpaused(link, sr) {
		return
	}
	defer a.mu.Unlock()
	if ev.Seq > link.lastSeq+1 {
		_ = a.resyncFromFileLocked(link)
		if a.link != link || a.broken != nil {
			return
		}
		if ev.Seq > link.lastSeq+1 {
			a.gapLocked(link, ev.Seq)
			return
		}
	}
	a.processEventLocked(link, ev)
}
func (a *sessionActor) gapLocked(link *linkState, next int64) {
	if a.link != link {
		return
	}
	a.manager.logger.Error("unresolved avenor source gap", "session", a.id, "last", link.lastSeq, "next", next)
	link.rec.Degraded = true
	a.processEventLocked(link, AvenorEvent{Event: "session.end", StopReason: "error", EndKind: "run"})
	a.cancelDegradedLocked(a.manager.recoveryCtx)
}

// startSubscription attaches a dedicated control connection per runtime and
// assigns the live subscription to link. Caller must hold a.mu.
func (a *sessionActor) startSubscriptionLocked(ctx context.Context, link *linkState) {
	if a.link != link || a.broken != nil || link.sub != nil {
		return
	}
	budget := engineCallTimeout
	if a.recovering.Load() {
		budget = recoveryCallTimeout
	}
	call, stop := context.WithTimeout(ctx, budget)
	err := a.subscribeLocked(call, link)
	stop()
	if err == nil {
		return
	}
	retry, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if err := a.subscribeLocked(retry, link); err != nil {
		if ctx.Err() == context.Canceled || a.recovering.Load() && ctx.Err() != nil {
			return
		}
		a.handleGenerationLossLocked(link, err)
		return
	}
	_ = a.resyncFromFileLocked(link)
}
func (a *sessionActor) subscribeLocked(ctx context.Context, link *linkState) *EngineError {
	if a.manager.supervisor == nil {
		return engineErr(EngineCodeServerError, DataUnavailable, "avenor supervisor unavailable")
	}
	control, gen, err := a.manager.supervisor.Attach(ctx)
	if err != nil {
		return engineErr(EngineCodeServerError, DataUnavailable, "attach avenor supervisor: %v", err)
	}
	if gen != link.rec.Gen {
		_ = control.Close()
		return &EngineError{Code: EngineCodeServerError, DataCode: DataUnavailable, Message: errGenerationChanged.Error()}
	}
	sub, err := control.Subscribe(ctx, link.rec.RT, true, openEventLimit, link.lastSeq)
	if err != nil {
		_ = control.Close()
		return engineErr(EngineCodeServerError, DataUnavailable, "subscribe runtime %s: %v", link.rec.RT, err)
	}
	sr := &subscriptionRun{control: control, sub: sub, stop: make(chan struct{}), done: make(chan struct{})}
	link.sub = sr
	go a.runSubscription(link, sr)
	return nil
}

func (a *sessionActor) handleSubscriptionLag(link *linkState, sr *subscriptionRun) {
	if !a.waitUnpaused(link, sr) {
		return
	}
	defer a.mu.Unlock()
	if err := a.resyncFromFileLocked(link); err != nil && a.link == link && a.broken == nil {
		a.gapLocked(link, 0)
	}
	link.sub = nil
	sr.terminate()
	ctx, cancel := context.WithTimeout(context.Background(), engineCallTimeout)
	defer cancel()
	a.startSubscriptionLocked(ctx, link)
}

func (a *sessionActor) handleGenerationLoss(link *linkState, sr *subscriptionRun, cause error) {
	if !a.waitUnpaused(link, sr) {
		return
	}
	defer a.mu.Unlock()
	a.handleGenerationLossLocked(link, cause)
}

func (a *sessionActor) handleGenerationLossLocked(link *linkState, cause error) {
	if a.link != link || a.broken != nil {
		return
	}
	if cause != nil {
		a.manager.logger.Warn("avenor generation lost", "session", a.id, "runtime", link.rec.RT, "error", cause)
	}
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

func (a *sessionActor) retireLinkLocked(link *linkState, persist bool) {
	if a.link != link || a.broken != nil {
		return
	}
	retired := link.rec
	retired.Retired = true
	state := cloneState(a.state)
	if persist && a.appendLocked(Batch{Kind: BatchLink, Link: &retired, State: &state}) != nil {
		return
	}
	if link.paused != nil {
		close(link.paused)
		link.paused = nil
	}
	sr := link.sub
	link.sub = nil
	a.link = nil
	if sr != nil {
		sr.terminate()
	}
}

func (a *sessionActor) interruptRunLocked(link *linkState) {
	if a.state.Run == nil {
		return
	}
	state, events, hist := Interrupt(a.state)
	a.appendIngestLocked(link, events, hist, state)
}

func (a *sessionActor) appendIngestLocked(link *linkState, events []Event, hist []HistoryItem, state State) {
	if a.journal == nil {
		return
	}
	if state.SessionID == "" {
		state.SessionID = a.id
	}
	batch := Batch{
		Kind:  BatchIngest,
		Ev:    events,
		Hist:  hist,
		State: &state,
	}
	if a.appendLocked(batch) != nil {
		return
	}
	a.state = state
	if events != nil || hist != nil {
		a.publishEventsLocked(events)
	}
}

func (a *sessionActor) seenAskLocked(link *linkState, id string) bool {
	for _, ask := range a.asks {
		if ask.rec.Gen == link.rec.Gen && ask.rec.RT == link.rec.RT && ask.rec.RequestID == id {
			return true
		}
	}
	return false
}

func (a *sessionActor) processEventLocked(link *linkState, ev AvenorEvent) {
	if a.link != link || a.broken != nil || ev.Seq > 0 && ev.Seq <= link.lastSeq {
		return
	}
	terminalRun := ev.Event == "session.end" && ev.EndKind == "run"
	var events []Event
	var hist []HistoryItem
	var state State
	var askRec *AskRecord
	if ev.Event == "permission.request" && ev.RequestID != "" && a.seenAskLocked(link, ev.RequestID) {
		if ev.Seq == 0 {
			return
		}
		state = a.state
	} else if ev.Event == "permission.request" {
		state, events, hist = Step(a.state, ev)
		if len(events) > 0 && events[0].Type == "permission.asked" && events[0].AskID != nil {
			opts, _ := json.Marshal(ev.Options)
			askID := *events[0].AskID
			runID := ""
			if a.state.Run != nil {
				runID = a.state.Run.RunID
			}
			askEvent := events[0]
			tool, summary, class, reason := "", "", "side_effecting", "policy"
			if askEvent.Tool != nil {
				tool = *askEvent.Tool
			}
			if askEvent.Summary != nil {
				summary = *askEvent.Summary
			}
			if askEvent.Class != nil {
				class = *askEvent.Class
			}
			if askEvent.Reason != nil {
				reason = *askEvent.Reason
			}
			askRec = &AskRecord{
				AskID:     askID,
				Gen:       link.rec.Gen,
				RT:        link.rec.RT,
				RunID:     runID,
				RequestID: ev.RequestID,
				Tool:      tool,
				Summary:   summary,
				Class:     class,
				Reason:    reason,
				Options:   opts,
			}
		}
	} else {
		state, events, hist = Step(a.state, ev)
	}
	batch := Batch{Kind: BatchIngest, State: &state, Ev: events, Hist: hist, Src: &SourceRange{Gen: link.rec.Gen, RT: link.rec.RT, From: ev.Seq, To: ev.Seq}}
	if askRec != nil {
		batch.Kind = BatchAsk
		batch.Ask = askRec
	}
	if ev.Event == "session.start" && ev.SessionID != "" {
		rec := link.rec
		rec.BackendSessionID = ev.SessionID
		batch.Link = &rec
	}
	if terminalRun {
		rec := link.rec
		rec.Retired = true
		batch.Link = &rec
		for _, id := range a.askOrder {
			ask := a.asks[id]
			if ask == nil || ask.answered || ask.rec.Gen != rec.Gen || ask.rec.RT != rec.RT {
				continue
			}
			answer := AnswerRecord{AskID: id, Decision: "deny", Reason: "policy", AnsweredBy: "derby", Provenance: "expired"}
			batch.Expiries = append(batch.Expiries, answer)
			next, evs, rows := ResolvePermission(state, AnswerInfo{AskID: id, RunID: ask.rec.RunID, Decision: answer.Decision, Reason: answer.Reason, AnsweredBy: answer.AnsweredBy, Provenance: answer.Provenance, At: a.manager.clock()})
			state = next
			batch.Ev = append(batch.Ev, evs...)
			batch.Hist = append(batch.Hist, rows...)
		}
	}
	if a.appendLocked(batch) != nil {
		return
	}
	a.state = state
	if ev.Seq > 0 {
		link.lastSeq = ev.Seq
	}
	if batch.Link != nil && !terminalRun {
		link.rec.BackendSessionID = ev.SessionID
		a.backendSessionID = ev.SessionID
	}
	if askRec != nil {
		a.recordAskLocked(askRec)
	}
	a.publishEventsLocked(batch.Ev)
	for _, answer := range batch.Expiries {
		a.markAnsweredLocked(a.asks[answer.AskID], answer, nil)
	}
	if askRec != nil {
		a.deliverAskToClientsLocked(askRec, events)
	}
	settled := eventsOrHistorySettled(events, hist)
	if terminalRun {
		if link.rec.Degraded {
			a.degraded = batch.Link
		}
		a.retireLinkLocked(link, false)
		a.closing = false
	}
	if settled || terminalRun {
		a.bumpRevLocked()
		a.notifyLiveStateLocked()
	}
}

func eventsOrHistorySettled(events []Event, hist []HistoryItem) bool {
	for _, ev := range events {
		if ev.Type == "run.settled" {
			return true
		}
	}
	for _, item := range hist {
		if item.Type == "run_settled" {
			return true
		}
	}
	return false
}

func (a *sessionActor) resyncFromFileLocked(link *linkState) error {
	if link == nil {
		return errors.New("no link")
	}
	if strings.TrimSpace(link.rec.OnEvent) == "" {
		return errors.New("no on_event path")
	}
	events, err := readAvenorEvents(link.rec.OnEvent, link.lastSeq)
	if err != nil {
		return err
	}
	for _, ev := range events {
		if ev.Seq > 0 && ev.Seq <= link.lastSeq {
			continue
		}
		if ev.Seq > 0 && ev.Seq > link.lastSeq+1 {
			a.gapLocked(link, ev.Seq)
			return errors.New("on_event file has a gap")
		}
		a.processEventLocked(link, ev)
		if a.broken != nil {
			return a.broken
		}
		if a.link != link {
			// The event retired the link; stop consuming its file.
			return nil
		}
	}
	return nil
}

func readAvenorEvents(path string, afterSeq int64) ([]AvenorEvent, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []AvenorEvent
	reader := bufio.NewReader(bytes.NewReader(data))
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var ev AvenorEvent
				if jsonErr := json.Unmarshal(trimmed, &ev); jsonErr != nil {
					if err != nil {
						// Torn final line.
						break
					}
					return nil, jsonErr
				}
				if ev.Event != "" && (afterSeq <= 0 || ev.Seq > afterSeq) {
					out = append(out, ev)
				}
			}
		}
		if err != nil {
			break
		}
	}
	return out, nil
}

func (a *sessionActor) publishEventsLocked(events []Event) {
	if len(events) == 0 {
		return
	}
	for i := range a.clients {
		att := a.clients[i]
		if !att.live {
			continue
		}
		for _, ev := range events {
			if ev.Seq <= att.cursor {
				continue
			}
			if err := att.target.Notify("event", ev); err != nil {
				att.live = false
				continue
			}
			att.cursor = ev.Seq
		}
	}
}

func (a *sessionActor) notifyLiveStateLocked() {
	if a.broken != nil {
		return
	}
	params := struct {
		SessionID string `json:"session_id"`
		Opening   int64  `json:"opening"`
		Rev       int64  `json:"rev"`
	}{SessionID: a.id, Opening: int64(a.opening), Rev: a.rev}
	for i := range a.clients {
		att := a.clients[i]
		if !att.live {
			continue
		}
		if err := att.target.Notify("session/live_state_changed", params); err != nil {
			att.live = false
		}
	}
}

func afterReply(target Target, fn func()) {
	if target == nil {
		fn()
		return
	}
	if hook, ok := target.(ReplyTarget); ok {
		hook.AfterReply(fn)
		return
	}
	fn()
}
