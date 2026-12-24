package harness

import (
	"context"
	"encoding/json"
	"strings"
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
	clear(list[len(out):])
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
		ask.sent = removeTarget(ask.sent, target)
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
		if len(out) != len(actor.clients) {
			actor.lastUse = actor.manager.clock()
		}
		clear(actor.clients[len(out):])
		actor.clients = out
		actor.clearTargetFromAsksLocked(target)
		actor.mu.Unlock()
	}
}

func (a *sessionActor) resolveAsk(askID string, winner Target, requested, message string) {
	ctx, cancel := context.WithTimeout(context.Background(), engineCallTimeout)
	defer cancel()

	a.mu.Lock()
	if a.broken != nil || a.closed {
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
	defer a.mu.Unlock()
	if !targetSent(ask, winner) {
		return
	}
	option, decision, by, ok := choosePermissionOption(parseOptions(ask.rec.Options), requested, message)
	if ok && a.manager.supervisor != nil && !a.state.Closed {
		control, gen, err := a.manager.supervisor.Ensure(ctx)
		if err == nil {
			defer control.Close()
			if gen == ask.rec.Gen && control.AnswerPermissionWithMessage(ctx, ask.rec.RT, ask.rec.RequestID, option, message) == nil {
				a.completeAnswerLocked(ask, decision, by, "client", "policy", message, winner)
				return
			}
		}
	}
	a.expireAskLocked(ask, "deny", "policy", "expired", "")
	if a.broken != nil || a.manager.supervisor == nil || a.link == nil || a.link.rec.RT != ask.rec.RT || a.link.rec.Gen != ask.rec.Gen {
		return
	}
	// Recheck on a fresh control: a lost answer reply may already have unblocked the runtime.
	check, cancelCheck := context.WithTimeout(context.Background(), engineCallTimeout)
	defer cancelCheck()
	control, gen, err := a.manager.supervisor.Attach(check)
	if err != nil {
		return
	}
	defer control.Close()
	if gen != ask.rec.Gen {
		return
	}
	status, err := control.Status(check, ask.rec.RT)
	if err != nil {
		return
	}
	if pending, request := pendingPermission(status); pending && (request == "" || request == ask.rec.RequestID) {
		if err := control.Cancel(check, ask.rec.RT); err == nil {
			a.closing = true
			a.bumpRevLocked()
			a.notifyLiveStateLocked()
		}
	}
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
		if a.appendLocked(batch) != nil {
			return
		}
	}
	a.state = state
	a.publishEventsLocked(events)
	a.markAnsweredLocked(ask, *answer, winner)
}

func (a *sessionActor) markAnsweredLocked(ask *askState, answer AnswerRecord, winner Target) {
	decision, answeredBy := answer.Decision, answer.AnsweredBy
	ask.sent = nil
	ask.answered = true
	ask.decision = decision
	ask.answeredBy = answeredBy
	ask.provenance = answer.Provenance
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

func isPersistentAllow(opt AvenorOption) bool {
	phrases := []string{
		"always",
		"don't ask again",
		"do not ask again",
		"allow all",
		"for this session",
		"for the session",
	}
	for _, field := range []string{opt.OptionID, opt.Kind, opt.Label} {
		text := strings.ToLower(strings.NewReplacer("_", " ", "-", " ").Replace(field))
		for _, phrase := range phrases {
			if strings.Contains(text, phrase) {
				return true
			}
		}
	}
	return false
}

func choosePermissionOption(options []AvenorOption, requested, message string) (optionID, decision, answeredBy string, ok bool) {
	if len(options) == 0 {
		return "", "", "", false
	}
	findAllowOnce := func() (AvenorOption, bool) {
		var once, allows []AvenorOption
		for _, opt := range options {
			if isPersistentAllow(opt) {
				continue
			}
			if opt.Kind == "allow_once" || opt.OptionID == "allow_once" {
				once = append(once, opt)
			}
			if normalizeOptionKind(opt.Kind) == "allow" || strings.HasPrefix(opt.Kind, "allow_") || strings.HasPrefix(opt.OptionID, "allow_") {
				allows = append(allows, opt)
			}
		}
		var opt AvenorOption
		if len(once) == 1 {
			opt = once[0]
		} else if len(once) == 0 && len(allows) == 1 && normalizeOptionKind(allows[0].Kind) == "allow" {
			opt = allows[0]
		}
		return opt, opt.OptionID != "" && !isPersistentAllow(opt) && (!opt.RequiresMessage || message != "")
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

func pendingPermission(status map[string]any) (bool, string) {
	perm, _ := status["permission"].(map[string]any)
	request := stringFromMap(perm, "request_id", "requestId")
	pending, ok := status["pending_permission"].(bool)
	return pending || !ok && request != "", request
}
func (a *sessionActor) reconcilePendingAskLocked(gen, rt string, status map[string]any) {
	pending, requestID := pendingPermission(status)
	matched := false
	for _, id := range a.askOrder {
		ask := a.asks[id]
		if ask.answered {
			continue
		}
		if pending && requestID != "" && ask.rec.Gen == gen && ask.rec.RT == rt && ask.rec.RequestID == requestID {
			matched = true
			continue
		}
		a.expireAskLocked(ask, "deny", "policy", "expired", "")
	}
	if !pending || matched || requestID == "" || a.state.Run == nil || a.broken != nil {
		return
	}
	perm, _ := status["permission"].(map[string]any)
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
	a.processEventLocked(a.link, ev)
}
