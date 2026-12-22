package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
)

type resolvedNotification struct {
	SessionID  string `json:"session_id"`
	AskID      string `json:"ask_id"`
	Decision   string `json:"decision"`
	AnsweredBy string `json:"answered_by,omitempty"`
}

type askParams struct {
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id"`
	AskID     string `json:"ask_id"`
	Tool      string `json:"tool"`
	Summary   string `json:"summary"`
	Class     string `json:"class"`
	Reason    string `json:"reason"`
}

func (a *sessionActor) recordAskLocked(rec *AskRecord) {
	entry := a.asks[rec.AskID]
	if entry == nil {
		entry = &askState{rec: *rec}
		a.asks[rec.AskID] = entry
		a.askOrder = append(a.askOrder, rec.AskID)
	} else {
		entry.rec = *rec
	}
}

func (a *sessionActor) deliverAskToClientsLocked(rec *AskRecord, _ []Event) {
	ask := a.asks[rec.AskID]
	if ask == nil || ask.answered {
		return
	}
	for i := range a.clients {
		att := a.clients[i]
		if att.live {
			a.sendAskToTargetLocked(ask, att.target)
		}
	}
}

func targetSent(ask *askState, target Target) bool {
	for _, sent := range ask.sent {
		if sent == target {
			return true
		}
	}
	return false
}

func removeTarget(list []Target, target Target) []Target {
	out := list[:0]
	for _, item := range list {
		if item != target {
			out = append(out, item)
		}
	}
	return out
}

func (a *sessionActor) sendAskToTargetLocked(ask *askState, target Target) {
	if target == nil || ask.answered || targetSent(ask, target) {
		return
	}
	askCapable, ok := target.(AskTarget)
	if !ok || !askCapable.PermissionAnswers() {
		return
	}
	requester, ok := target.(RequestTarget)
	if !ok {
		return
	}
	runID := ask.rec.RunID
	if runID == "" && a.state.Run != nil {
		runID = a.state.Run.RunID
	}
	reason := ask.rec.Reason
	if reason == "" {
		reason = "policy"
	}
	class := ask.rec.Class
	if class == "" {
		class = "side_effecting"
	}
	params := askParams{
		SessionID: a.id,
		RunID:     runID,
		AskID:     ask.rec.AskID,
		Tool:      ask.rec.Tool,
		Summary:   ask.rec.Summary,
		Class:     class,
		Reason:    reason,
	}
	ask.sent = append(ask.sent, target)
	askID := ask.rec.AskID
	err := requester.Request("permission/ask", params, func(resp EngineResponse) {
		if len(resp.Error) > 0 && string(resp.Error) != "null" {
			return
		}
		var answer struct {
			Decision string `json:"decision"`
			Message  string `json:"message"`
		}
		if err := json.Unmarshal(resp.Result, &answer); err != nil {
			return
		}
		if answer.Decision != "allow" && answer.Decision != "deny" {
			return
		}
		go a.resolveAsk(askID, target, answer.Decision, answer.Message)
	})
	if err != nil {
		ask.sent = removeTarget(ask.sent, target)
	}
}

func (a *sessionActor) deliverPendingAsksToLocked(att *clientAttachment) {
	if att == nil || !att.live {
		return
	}
	for _, askID := range a.askOrder {
		ask := a.asks[askID]
		if ask == nil || ask.answered {
			continue
		}
		a.sendAskToTargetLocked(ask, att.target)
	}
}

func (a *sessionActor) clearTargetFromAsksLocked(target Target) {
	for _, ask := range a.asks {
		if !ask.answered {
			ask.sent = removeTarget(ask.sent, target)
		}
	}
}

// CloseClient detaches a closed connection from every session it was watching
// and retires any ask delivery it held so another client can answer.
func (m *Manager) CloseClient(target Target) {
	if target == nil {
		return
	}
	m.mu.RLock()
	actors := make([]*sessionActor, 0, len(m.sessions))
	for _, actor := range m.sessions {
		actors = append(actors, actor)
	}
	m.mu.RUnlock()
	for _, actor := range actors {
		actor.mu.Lock()
		out := actor.clients[:0]
		for _, att := range actor.clients {
			if att.target != target {
				out = append(out, att)
			}
		}
		actor.clients = out
		actor.clearTargetFromAsksLocked(target)
		actor.mu.Unlock()
	}
}

func (a *sessionActor) resolveAsk(askID string, winner Target, requested, message string) {
	ctx, cancel := context.WithTimeout(context.Background(), engineCallTimeout)
	defer cancel()

	a.mu.Lock()
	if a.broken != nil {
		a.mu.Unlock()
		return
	}
	ask := a.asks[askID]
	if ask == nil {
		a.mu.Unlock()
		a.notifyResolved(winner, askID, "defer", "")
		return
	}
	if ask.answered {
		decision, answeredBy := ask.decision, ask.answeredBy
		a.mu.Unlock()
		a.notifyResolved(winner, askID, decision, answeredBy)
		return
	}
	if a.closedSession || a.state.Closed {
		a.expireAskLocked(ask, "deny", "policy", "expired", "")
		a.mu.Unlock()
		a.notifyResolved(winner, askID, "deny", "derby")
		return
	}
	options := parseOptions(ask.rec.Options)
	optionID, finalDecision, answeredBy, ok := choosePermissionOption(options, requested, message)
	if !ok {
		// No unambiguous option exists: deny through Derby when possible and
		// expire the ask if the runtime is already unavailable.
		a.expireAskLocked(ask, "deny", "policy", "expired", "")
		rt := ask.rec.RT
		gen := ask.rec.Gen
		a.mu.Unlock()
		a.cancelBlockedRuntime(ctx, gen, rt)
		a.notifyResolved(winner, askID, "deny", "derby")
		return
	}
	if a.manager.supervisor == nil {
		a.expireAskLocked(ask, finalDecision, "policy", "expired", message)
		a.mu.Unlock()
		a.notifyResolved(winner, askID, finalDecision, "derby")
		return
	}
	control, gen, err := a.manager.supervisor.Ensure(ctx)
	if err != nil {
		a.expireAskLocked(ask, finalDecision, "policy", "expired", message)
		a.mu.Unlock()
		a.notifyResolved(winner, askID, finalDecision, "derby")
		return
	}
	defer func() { _ = control.Close() }()
	if gen != ask.rec.Gen {
		a.expireAskLocked(ask, "deny", "policy", "expired", "")
		rt, askGen := ask.rec.RT, ask.rec.Gen
		a.mu.Unlock()
		a.cancelBlockedRuntime(ctx, askGen, rt)
		a.notifyResolved(winner, askID, "deny", "derby")
		return
	}
	err = control.AnswerPermissionWithMessage(ctx, ask.rec.RT, ask.rec.RequestID, optionID, message)
	if err != nil {
		if isStalePermissionError(err) {
			a.expireAskLocked(ask, "deny", "policy", "expired", "")
			rt, askGen := ask.rec.RT, ask.rec.Gen
			a.mu.Unlock()
			a.cancelBlockedRuntime(ctx, askGen, rt)
			a.notifyResolved(winner, askID, "deny", "derby")
			return
		}
		// A transport failure leaves the ask unusable from this control plane.
		a.expireAskLocked(ask, "deny", "policy", "expired", "")
		a.mu.Unlock()
		a.notifyResolved(winner, askID, "deny", "derby")
		return
	}
	provenance := "client"
	if answeredBy == "derby" {
		provenance = "client"
	}
	a.completeAnswerLocked(ask, finalDecision, answeredBy, provenance, "policy", message, winner)
	a.mu.Unlock()
}

func (a *sessionActor) cancelBlockedRuntime(ctx context.Context, gen, rt string) {
	if a.manager.supervisor == nil || rt == "" {
		return
	}
	control, current, err := a.manager.supervisor.Ensure(ctx)
	if err != nil {
		return
	}
	defer func() { _ = control.Close() }()
	if gen != "" && current != gen {
		return
	}
	_ = control.Cancel(ctx, rt)
}

func isStalePermissionError(err error) bool {
	text := strings.ToLower(err.Error())
	for _, marker := range []string{
		"owned by another resolver",
		"already resolved",
		"no registered resolver",
		"no_pending_permission",
		"not pending",
		"not found",
		"has ended",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	var rpcErr *avenor.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == -32001 {
		return true
	}
	return false
}

func (a *sessionActor) expireAsksLocked(gen, rt string) {
	for _, askID := range a.askOrder {
		ask := a.asks[askID]
		if ask == nil || ask.answered {
			continue
		}
		if gen != "" && ask.rec.Gen != gen {
			continue
		}
		if rt != "" && ask.rec.RT != rt {
			continue
		}
		a.expireAskLocked(ask, "deny", "policy", "expired", "")
	}
}

func (a *sessionActor) expireAskLocked(ask *askState, decision, reason, provenance, message string) {
	if ask == nil || ask.answered {
		return
	}
	a.completeAnswerLocked(ask, decision, "derby", provenance, reason, message, nil)
}

func (a *sessionActor) completeAnswerLocked(ask *askState, decision, answeredBy, provenance, reason, message string, winner Target) {
	state := a.state
	events, hist := []Event(nil), []HistoryItem(nil)
	if state.Run != nil || ask.rec.RunID != "" {
		var evs []Event
		state, evs, hist = ResolvePermission(state, AnswerInfo{
			AskID:      ask.rec.AskID,
			RunID:      ask.rec.RunID,
			Decision:   decision,
			Reason:     reason,
			AnsweredBy: answeredBy,
			Provenance: provenance,
			Message:    message,
			At:         a.manager.clock(),
		})
		events = evs
	}
	answer := &AnswerRecord{
		AskID:      ask.rec.AskID,
		Decision:   decision,
		Reason:     reason,
		AnsweredBy: answeredBy,
		Provenance: provenance,
		Message:    message,
	}
	if a.journal != nil {
		batch := Batch{
			Kind:   BatchAnswer,
			Ev:     events,
			Hist:   hist,
			State:  &state,
			Answer: answer,
		}
		if err := a.journal.Append(batch); err != nil {
			a.manager.logger.Error("harness journal append failed", "session", a.id, "error", err)
			a.degraded = true
			return
		}
	}
	a.state = state
	ask.answered = true
	ask.decision = decision
	ask.answeredBy = answeredBy
	ask.provenance = provenance
	a.publishEventsLocked(events)
	for i := range a.clients {
		att := a.clients[i]
		if !att.live || att.target == winner {
			continue
		}
		if askCapable, ok := att.target.(AskTarget); ok && !askCapable.PermissionAnswers() {
			continue
		}
		_ = att.target.Notify("permission/resolved", resolvedNotification{
			SessionID: a.id, AskID: ask.rec.AskID, Decision: decision, AnsweredBy: answeredBy,
		})
	}
}

func (a *sessionActor) notifyResolved(target Target, askID, decision, answeredBy string) {
	if target == nil {
		return
	}
	if decision == "" {
		decision = "defer"
	}
	if a.broken != nil {
		return
	}
	_ = target.Notify("permission/resolved", resolvedNotification{
		SessionID: a.id, AskID: askID, Decision: decision, AnsweredBy: answeredBy,
	})
}

func parseOptions(raw json.RawMessage) []AvenorOption {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var options []AvenorOption
	if err := json.Unmarshal(raw, &options); err != nil {
		return nil
	}
	return options
}

func normalizeOptionKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "allow", "allowed", "accept", "approve":
		return "allow"
	case "reject", "deny", "denied", "refuse":
		return "reject"
	default:
		return strings.ToLower(strings.TrimSpace(kind))
	}
}

func choosePermissionOption(options []AvenorOption, requested, message string) (optionID, decision, answeredBy string, ok bool) {
	if len(options) == 0 {
		return "", "", "", false
	}
	findAllowOnce := func() (AvenorOption, bool) {
		var candidates []AvenorOption
		for _, opt := range options {
			kind := normalizeOptionKind(opt.Kind)
			if kind != "allow" {
				continue
			}
			id := strings.ToLower(opt.OptionID)
			if strings.Contains(id, "always") {
				continue
			}
			if opt.OptionID == "allow_once" {
				if opt.RequiresMessage && message == "" {
					return AvenorOption{}, false
				}
				return opt, true
			}
			candidates = append(candidates, opt)
		}
		if len(candidates) == 1 {
			opt := candidates[0]
			if opt.RequiresMessage && message == "" {
				return AvenorOption{}, false
			}
			return opt, true
		}
		return AvenorOption{}, false
	}
	findDeny := func() (AvenorOption, bool) {
		var denyKind []AvenorOption
		for _, opt := range options {
			id := strings.ToLower(opt.OptionID)
			kind := normalizeOptionKind(opt.Kind)
			if id == "reject_once" || id == "deny" {
				if opt.RequiresMessage && message == "" {
					continue
				}
				return opt, true
			}
			if kind == "reject" || id == "reject" || id == "deny" {
				denyKind = append(denyKind, opt)
			}
		}
		for _, opt := range denyKind {
			if opt.RequiresMessage && message == "" {
				continue
			}
			return opt, true
		}
		return AvenorOption{}, false
	}
	if requested == "allow" {
		if opt, found := findAllowOnce(); found {
			return opt.OptionID, "allow", "client", true
		}
		if opt, found := findDeny(); found {
			return opt.OptionID, "deny", "derby", true
		}
		return "", "", "", false
	}
	if opt, found := findDeny(); found {
		return opt.OptionID, "deny", "client", true
	}
	return "", "", "", false
}

func stringFromMap(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := m[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

func optionsFromStatus(raw any) []AvenorOption {
	if raw == nil {
		return nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var options []AvenorOption
	if err := json.Unmarshal(data, &options); err != nil {
		return nil
	}
	return options
}

func (a *sessionActor) reconcilePendingAskLocked(gen, rt string, status map[string]any) {
	perm, _ := status["permission"].(map[string]any)
	if perm == nil {
		return
	}
	requestID := stringFromMap(perm, "request_id", "requestId")
	if requestID == "" {
		return
	}
	for _, ask := range a.asks {
		if ask.rec.RequestID == requestID {
			return
		}
	}
	if a.state.Run == nil {
		return
	}
	kind := stringFromMap(perm, "kind", "tool_kind")
	tool := firstNonEmpty(stringFromMap(perm, "tool", "name"), kind, "tool")
	description := firstNonEmpty(
		stringFromMap(perm, "description", "command", "question", "message"),
		stringFromMap(perm, "title"),
	)
	options := optionsFromStatus(perm["options"])
	ev := AvenorEvent{
		Event:       "permission.request",
		RequestID:   requestID,
		Kind:        kind,
		Tool:        tool,
		Description: description,
		Command:     stringFromMap(perm, "command"),
		Question:    stringFromMap(perm, "question"),
		Message:     stringFromMap(perm, "message"),
		Options:     options,
	}
	state, events, hist := Step(a.state, ev)
	if len(events) == 0 || events[0].Type != "permission.asked" || events[0].AskID == nil {
		return
	}
	optionsJSON, _ := json.Marshal(options)
	askEvent := events[0]
	class, reason := "side_effecting", "policy"
	if askEvent.Class != nil {
		class = *askEvent.Class
	}
	askRec := &AskRecord{
		AskID:     *events[0].AskID,
		Gen:       gen,
		RT:        rt,
		RunID:     a.state.Run.RunID,
		RequestID: requestID,
		Tool:      tool,
		Summary:   description,
		Class:     class,
		Reason:    reason,
		Options:   optionsJSON,
	}
	if a.journal != nil {
		batch := Batch{Kind: BatchAsk, Ev: events, Hist: hist, State: &state, Ask: askRec}
		if err := a.journal.Append(batch); err != nil {
			a.manager.logger.Error("harness journal append failed", "session", a.id, "error", err)
			return
		}
	}
	a.state = state
	a.recordAskLocked(askRec)
	a.publishEventsLocked(events)
}
