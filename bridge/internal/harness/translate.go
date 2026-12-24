package harness

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const maxToolResultBytes = 32 * 1024

// AvenorEvent is the subset of Avenor event fields the translator consumes.
type AvenorEvent struct {
	Event         string          `json:"event"`
	Seq           int64           `json:"seq"`
	TS            int64           `json:"ts"`
	RunID         string          `json:"run_id"`
	SessionID     string          `json:"session_id"`
	RuntimeID     string          `json:"runtime_id"`
	RunLabel      string          `json:"run_label"`
	Source        string          `json:"source"`
	SessionUpdate string          `json:"session_update"`
	Phase         string          `json:"phase"`
	MessageID     string          `json:"messageId"`
	Content       json.RawMessage `json:"content"`
	Delta         json.RawMessage `json:"delta"`
	ToolCallID    string          `json:"toolCallId"`
	ToolUseID     string          `json:"tool_use_id"`
	ItemID        string          `json:"item_id"`
	Kind          string          `json:"kind"`
	Name          string          `json:"name"`
	Title         string          `json:"title"`
	Status        string          `json:"status"`
	RawInput      json.RawMessage `json:"rawInput"`
	Input         json.RawMessage `json:"input"`
	RawOutput     json.RawMessage `json:"rawOutput"`
	StopReason    string          `json:"stop_reason"`
	EndKind       string          `json:"end_kind"`
	FinalOutput   string          `json:"final_output"`
	ExitCode      *int            `json:"exit_code"`
	Usage         *AvenorUsage    `json:"usage"`
	Question      string          `json:"question"`
	Description   string          `json:"description"`
	Command       string          `json:"command"`
	Tool          string          `json:"tool"`
	RequestID     string          `json:"request_id"`
	Options       []AvenorOption  `json:"options"`
	Message       string          `json:"message"`
	Text          string          `json:"text"`
}

// AvenorUsage is the usage object on Avenor session.end events.
type AvenorUsage struct {
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	CachedReadTokens  *int64 `json:"cached_read_tokens"`
	CachedWriteTokens *int64 `json:"cached_write_tokens"`
	ThoughtTokens     *int64 `json:"thought_tokens"`
	TotalTokens       *int64 `json:"total_tokens"`
}

// AvenorOption is one permission option on a permission.request.
type AvenorOption struct {
	OptionID        string `json:"optionId"`
	Kind            string `json:"kind"`
	Label           string `json:"label"`
	RequiresMessage bool   `json:"requiresMessage"`
}

// AdmitInfo is the Derby-minted admission accepted into a new run.
type AdmitInfo struct {
	RunID        string
	SubmissionID string
	Text         string
	At           time.Time
}

// Admit starts an accepted run: run.started, turn.started, and the user
// history row. RunID is Derby's ULID, never Avenor's run id.
func Admit(state State, info AdmitInfo) (State, []Event, []HistoryItem) {
	if info.RunID == "" || state.Run != nil {
		return state, nil, nil
	}
	state = cloneState(state)
	at := eventAt(info.At, state.LastAt)
	state.NextSeq = normalizeNext(state.NextSeq)
	state.NextHistorySeq = normalizeNext(state.NextHistorySeq)
	var events []Event
	var hist []HistoryItem

	seq := state.NextSeq
	state.NextSeq++
	events = append(events, Event{
		Type:         "run.started",
		SessionID:    state.SessionID,
		RunID:        info.RunID,
		Seq:          seq,
		At:           at,
		Trigger:      pstr("prompt"),
		PromptHash:   pstr(sha256Hex(info.Text)),
		SubmissionID: optionalString(info.SubmissionID),
	})
	seq = state.NextSeq
	state.NextSeq++
	events = append(events, Event{
		Type:      "turn.started",
		SessionID: state.SessionID,
		RunID:     info.RunID,
		Seq:       seq,
		At:        at,
		Turn:      pint64(1),
	})
	hseq := state.NextHistorySeq
	state.NextHistorySeq++
	hist = append(hist, HistoryItem{
		Type:  "message",
		Seq:   hseq,
		RunID: pstr(info.RunID),
		Role:  pstr("user"),
		Text:  pstr(info.Text),
		At:    pstr(at),
	})
	state.LastAt = at
	state.Run = &RunState{
		RunID:        info.RunID,
		SubmissionID: info.SubmissionID,
		Turn:         1,
	}
	return state, events, hist
}

// AnswerInfo describes one permission ask decision.
type AnswerInfo struct {
	AskID      string
	RunID      string
	Decision   string
	Reason     string
	AnsweredBy string
	Provenance string
	Message    string
	At         time.Time
}

// ResolvePermission records a permission answer as one event and history row.
func ResolvePermission(state State, info AnswerInfo) (State, []Event, []HistoryItem) {
	state = cloneState(state)
	at := eventAt(info.At, state.LastAt)
	state.NextSeq = normalizeNext(state.NextSeq)
	state.NextHistorySeq = normalizeNext(state.NextHistorySeq)
	runID := info.RunID
	if state.Run != nil && state.Run.RunID != "" {
		runID = state.Run.RunID
	}
	if runID == "" {
		return state, nil, nil
	}
	event := Event{
		Type:       "permission.answered",
		SessionID:  state.SessionID,
		RunID:      runID,
		Seq:        state.NextSeq,
		At:         at,
		AskID:      pstr(info.AskID),
		AnsweredBy: pstr(info.AnsweredBy),
		Provenance: pstr(info.Provenance),
		Reason:     pstr(info.Reason),
		Decision:   pstr(info.Decision),
	}
	if info.Message != "" {
		event.Message = pstr(info.Message)
	}
	state.NextSeq++
	hist := HistoryItem{
		Type:     "permission",
		Seq:      state.NextHistorySeq,
		RunID:    pstr(runID),
		AskID:    pstr(info.AskID),
		Decision: pstr(info.Decision),
		Reason:   pstr(info.Reason),
		At:       pstr(at),
	}
	state.NextHistorySeq++
	if at != state.LastAt {
		state.LastAt = at
	}
	return state, []Event{event}, []HistoryItem{hist}
}

// Interrupt settles an open run once after generation loss.
func Interrupt(state State) (State, []Event, []HistoryItem) {
	if state.Run == nil {
		return state, nil, nil
	}
	state = cloneState(state)
	at := eventAt(time.Time{}, state.LastAt)
	out := newStepOutput(&state, at)
	flushAssistant(out, state.Run, "")
	out.event(Event{
		Type:   "run.settled",
		Reason: pstr("interrupted"),
		Detail: &SettleDetail{Source: "avenor"},
	})
	out.history(HistoryItem{Type: "run_settled", Reason: pstr("interrupted")})
	state.Run = nil
	out.finish(&state)
	return state, out.events, out.hist
}

// Step reduces one Avenor event into poo events and history rows.
func Step(state State, ev AvenorEvent) (State, []Event, []HistoryItem) {
	state = cloneState(state)
	at := eventTimeForTS(state, ev.TS)
	if at != state.LastAt {
		state.LastAt = at
	}
	if state.Run == nil {
		return state, nil, nil
	}
	out := newStepOutput(&state, at)
	switch ev.Event {
	case "agent.message_chunk":
		text := chunkText(ev)
		messageID := chunkMessageID(state.Run, firstNonEmpty(ev.MessageID, ev.ItemID), "text")
		state.Run.AssistantText += text
		out.event(Event{
			Type:      "message.delta",
			Kind:      pstr("text"),
			MessageID: pstr(messageID),
			Attempt:   pint64(1),
			Text:      pstr(text),
		})
	case "agent.thought_chunk":
		text := chunkText(ev)
		messageID := chunkMessageID(state.Run, firstNonEmpty(ev.MessageID, ev.ItemID), "thinking")
		state.Run.ThinkingText += text
		out.event(Event{
			Type:      "message.delta",
			Kind:      pstr("thinking"),
			MessageID: pstr(messageID),
			Attempt:   pint64(1),
			Text:      pstr(text),
		})
	case "tool.call":
		flushAssistant(out, state.Run, "")
		state.Run.MessageID = ""
		state.Run.MessageKind = ""
		handle := firstNonEmpty(ev.ToolCallID, ev.ToolUseID, ev.ItemID)
		tool := firstNonEmpty(ev.Name, ev.Title, ev.Kind, "tool")
		arguments := compactJSON(firstNonEmptyRaw(ev.RawInput, ev.Input), "{}")
		if state.Run.Tools == nil {
			state.Run.Tools = make(map[string]ToolState)
		}
		state.Run.Tools[handle] = ToolState{Tool: tool}
		out.event(Event{
			Type:      "tool.call",
			Handle:    pstr(handle),
			Tool:      pstr(tool),
			Summary:   optionalString(ev.Title),
			Arguments: pstr(arguments),
		})
		item := HistoryItem{
			Type:   "tool_call",
			Handle: pstr(handle),
			Tool:   pstr(tool),
			Text:   pstr(arguments),
		}
		if ev.Title != "" {
			item.Summary = pstr(ev.Title)
		}
		out.history(item)
	case "tool.call_update":
		handle := firstNonEmpty(ev.ToolCallID, ev.ToolUseID, ev.ItemID)
		remembered := state.Run.Tools[handle]
		if remembered.Done {
			break
		}
		var outcome string
		switch ev.Status {
		case "completed":
			outcome = "ok"
		case "failed":
			outcome = "error"
		default:
			out.finish(&state)
			return state, out.events, out.hist
		}
		tool := firstNonEmpty(remembered.Tool, ev.Name, ev.Title, ev.Kind, "tool")
		text, elided := toolResultText(ev)
		resultEvent := Event{
			Type:    "tool.result",
			Handle:  pstr(handle),
			Tool:    pstr(tool),
			Outcome: pstr(outcome),
			Text:    pstr(text),
		}
		if elided > 0 {
			resultEvent.ElidedChars = pint64(elided)
		}
		out.event(resultEvent)
		resultHistory := HistoryItem{
			Type:    "tool_result",
			Handle:  pstr(handle),
			Tool:    pstr(tool),
			Outcome: pstr(outcome),
			Text:    pstr(text),
			Summary: pstr(text),
		}
		if elided > 0 {
			resultHistory.ElidedChars = pint64(elided)
		}
		out.history(resultHistory)
		if state.Run.Tools == nil {
			state.Run.Tools = make(map[string]ToolState)
		}
		state.Run.Tools[handle] = ToolState{Tool: tool, Done: true}
	case "permission.request":
		state.NextAskSeq = normalizeNext(state.NextAskSeq)
		askID := fmt.Sprintf("%s-%d", state.SessionID, state.NextAskSeq)
		state.NextAskSeq++
		class := "side_effecting"
		if strings.Contains(strings.ToLower(ev.Kind), "read") {
			class = "read_only"
		}
		tool := firstNonEmpty(ev.Tool, ev.Kind, "tool")
		summary := firstNonEmpty(ev.Description, ev.Command, ev.Question, ev.Message)
		out.event(Event{
			Type:    "permission.asked",
			AskID:   pstr(askID),
			Class:   pstr(class),
			Reason:  pstr("policy"),
			Summary: pstr(summary),
			Tool:    pstr(tool),
		})
		out.history(HistoryItem{
			Type:   "permission",
			AskID:  pstr(askID),
			Reason: pstr("policy"),
			Text:   pstr(summary),
			Tool:   pstr(tool),
		})
	case "session.end":
		reason := settleReason(ev)
		out.event(Event{Type: "turn.ended", Turn: pint64(state.Run.Turn)})
		if ev.Usage != nil {
			usage := Event{
				Type:         "usage",
				Request:      pint64(1),
				Turn:         pint64(state.Run.Turn),
				InputTokens:  pint64(ev.Usage.InputTokens),
				OutputTokens: pint64(ev.Usage.OutputTokens),
			}
			if ev.Usage.CachedReadTokens != nil {
				cache := *ev.Usage.CachedReadTokens
				usage.CacheReadTokens = pint64(cache)
			}
			out.event(usage)
		}
		detail := &SettleDetail{Source: "avenor"}
		if ev.FinalOutput != "" {
			detail.Text = pstr(ev.FinalOutput)
		}
		out.event(Event{
			Type:   "run.settled",
			Reason: pstr(reason),
			Detail: detail,
		})
		flushAssistant(out, state.Run, ev.FinalOutput)
		out.history(HistoryItem{Type: "run_settled", Reason: pstr(reason)})
		state.Run = nil
	}
	out.finish(&state)
	return state, out.events, out.hist
}

type stepOutput struct {
	sessionID   string
	runID       string
	at          string
	nextSeq     int64
	nextHistSeq int64
	events      []Event
	hist        []HistoryItem
}

func newStepOutput(state *State, at string) *stepOutput {
	state.NextSeq = normalizeNext(state.NextSeq)
	state.NextHistorySeq = normalizeNext(state.NextHistorySeq)
	return &stepOutput{
		sessionID:   state.SessionID,
		runID:       state.Run.RunID,
		at:          at,
		nextSeq:     state.NextSeq,
		nextHistSeq: state.NextHistorySeq,
	}
}

func (o *stepOutput) event(event Event) {
	event.SessionID = o.sessionID
	event.RunID = o.runID
	event.Seq = o.nextSeq
	o.nextSeq++
	event.At = o.at
	o.events = append(o.events, event)
}

func (o *stepOutput) history(item HistoryItem) {
	item.Seq = o.nextHistSeq
	o.nextHistSeq++
	item.RunID = pstr(o.runID)
	item.At = pstr(o.at)
	o.hist = append(o.hist, item)
}

func (o *stepOutput) finish(state *State) {
	state.NextSeq = o.nextSeq
	state.NextHistorySeq = o.nextHistSeq
}

func normalizeNext(value int64) int64 {
	if value < 1 {
		return 1
	}
	return value
}

func eventTimeForTS(state State, ts int64) string {
	if ts > 0 {
		return time.UnixMilli(ts).UTC().Format(time.RFC3339Nano)
	}
	return eventAt(time.Time{}, state.LastAt)
}

func eventAt(at time.Time, fallback string) string {
	if !at.IsZero() {
		return at.UTC().Format(time.RFC3339Nano)
	}
	if fallback != "" {
		return fallback
	}
	return time.Unix(0, 0).UTC().Format(time.RFC3339Nano)
}

func chunkText(ev AvenorEvent) string {
	if text := extractText(ev.Content); text != "" {
		return text
	}
	if text := extractText(ev.Delta); text != "" {
		return text
	}
	return ev.Text
}

func extractText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var direct string
	if json.Unmarshal(trimmed, &direct) == nil {
		return direct
	}
	var object struct {
		Text    string `json:"text"`
		Delta   string `json:"delta"`
		Content *struct {
			Text  string `json:"text"`
			Delta string `json:"delta"`
		} `json:"content"`
	}
	if json.Unmarshal(trimmed, &object) != nil {
		return ""
	}
	if object.Text != "" {
		return object.Text
	}
	if object.Delta != "" {
		return object.Delta
	}
	if object.Content != nil {
		if object.Content.Text != "" {
			return object.Content.Text
		}
		return object.Content.Delta
	}
	return ""
}

func chunkMessageID(run *RunState, messageID, kind string) string {
	if run.MessageKind != kind {
		run.MessageKind = kind
		run.MessageID = ""
	}
	if messageID != "" {
		run.MessageID = messageID
		return messageID
	}
	if run.MessageID == "" {
		run.NextMessage++
		run.MessageID = fmt.Sprintf("step-%d", run.NextMessage)
	}
	return run.MessageID
}

func flushAssistant(out *stepOutput, run *RunState, fallbackText string) {
	text := run.AssistantText
	if text == "" {
		text = fallbackText
	}
	if text == "" && run.ThinkingText == "" {
		return
	}
	assistant := HistoryItem{Type: "message", Role: pstr("assistant")}
	if text != "" {
		assistant.Text = pstr(text)
	}
	if run.ThinkingText != "" {
		assistant.Thinking = pstr(run.ThinkingText)
	}
	out.history(assistant)
	run.AssistantText = ""
	run.ThinkingText = ""
}

func toolResultText(ev AvenorEvent) (string, int64) {
	texts, diffs := parseToolContent(ev.Content)
	if text := strings.Join(texts, "\n"); text != "" {
		return truncateToolText(text)
	}
	if output, ok := rawOutputText(ev.RawOutput); ok && output != "" {
		return truncateToolText(output)
	}
	if delta := extractText(ev.Delta); delta != "" {
		return truncateToolText(delta)
	}
	if len(diffs) > 0 {
		lines := make([]string, 0, len(diffs))
		for _, path := range diffs {
			if path == "" {
				lines = append(lines, "edited")
			} else {
				lines = append(lines, "edited "+path)
			}
		}
		return truncateToolText(strings.Join(lines, "\n"))
	}
	return "", 0
}

func parseToolContent(raw json.RawMessage) ([]string, []string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var entries []struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Delta   string          `json:"delta"`
		Path    string          `json:"path"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(trimmed, &entries); err != nil {
		return nil, nil
	}
	var texts, diffs []string
	for _, entry := range entries {
		switch entry.Type {
		case "diff":
			diffs = append(diffs, entry.Path)
		case "content":
			var content struct {
				Type  string `json:"type"`
				Text  string `json:"text"`
				Delta string `json:"delta"`
				Path  string `json:"path"`
			}
			if err := json.Unmarshal(entry.Content, &content); err != nil {
				continue
			}
			if content.Type == "diff" {
				diffs = append(diffs, content.Path)
			} else if content.Text != "" {
				texts = append(texts, content.Text)
			} else if content.Delta != "" {
				texts = append(texts, content.Delta)
			}
		default:
			if entry.Text != "" {
				texts = append(texts, entry.Text)
			} else if entry.Delta != "" {
				texts = append(texts, entry.Delta)
			}
		}
	}
	return texts, diffs
}

func rawOutputText(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	var direct string
	if json.Unmarshal(trimmed, &direct) == nil {
		if direct == "" {
			return "", false
		}
		return direct, true
	}
	var value any
	if err := json.Unmarshal(trimmed, &value); err != nil || value == nil {
		return "", false
	}
	if s, ok := value.(string); ok {
		if s == "" {
			return "", false
		}
		return s, true
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return "", false
	}
	return compact.String(), true
}

func truncateToolText(value string) (string, int64) {
	if len(value) <= maxToolResultBytes {
		return value, 0
	}
	cut := maxToolResultBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	prefix := value[:cut]
	elided := int64(utf8.RuneCountInString(value) - utf8.RuneCountInString(prefix))
	return prefix, elided
}

func firstNonEmptyRaw(values ...json.RawMessage) json.RawMessage {
	for _, value := range values {
		trimmed := bytes.TrimSpace(value)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		return value
	}
	return nil
}

func compactJSON(raw json.RawMessage, fallback string) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fallback
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return fallback
	}
	out := compact.String()
	if out == "" {
		return fallback
	}
	return out
}

func settleReason(ev AvenorEvent) string {
	switch strings.ToLower(strings.TrimSpace(ev.StopReason)) {
	case "end_turn":
		return "end_turn"
	case "cancelled", "canceled", "cancelled_forced":
		return "cancelled"
	case "interrupted":
		return "interrupted"
	case "":
		if ev.ExitCode != nil && *ev.ExitCode != 0 {
			return "provider_error"
		}
		return "end_turn"
	default:
		return "provider_error"
	}
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func pstr(value string) *string { return &value }
func pint64(value int64) *int64 { return &value }
