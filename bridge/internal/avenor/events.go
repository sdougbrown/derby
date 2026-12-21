package avenor

import (
	"context"
	"errors"
	"os"
	"strings"
	"unicode/utf8"
)

const (
	maxEventSummaryBytes = 2 * 1024
	maxFinalOutputBytes  = 64 * 1024
	defaultEventLimit    = 64
	maxEventLimit        = 200
)

// RunEvent is one summarized, allowlisted runtime event.
type RunEvent struct {
	Seq        int64  `json:"seq"`
	TS         int64  `json:"ts"`
	Event      string `json:"event"`
	Summary    string `json:"summary"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	Status     string `json:"status,omitempty"`
}

// RunEventsPage is the derby/avenor.run_events result.
type RunEventsPage struct {
	RuntimeID string     `json:"runtime_id"`
	Events    []RunEvent `json:"events"`
	LatestSeq int64      `json:"latest_seq"`
	HasMore   bool       `json:"has_more"`
}

// RunOutput is the derby/avenor.run_result result. FinalOutput is capped at
// 64 KiB and Truncated reports whether text was dropped.
type RunOutput struct {
	RuntimeID   string `json:"runtime_id"`
	Status      string `json:"status"`
	FinalOutput string `json:"final_output"`
	Truncated   bool   `json:"truncated"`
}

// RunEvents reads and summarizes one runtime's bounded history window.
func RunEvents(ctx context.Context, socketsDir, sessionID, runtimeID string, afterSeq int64, limit int) (RunEventsPage, error) {
	if limit <= 0 {
		limit = defaultEventLimit
	}
	if limit > maxEventLimit {
		limit = maxEventLimit
	}
	control, _, err := locateRuntime(ctx, socketsDir, sessionID, runtimeID)
	if err != nil {
		return RunEventsPage{}, err
	}
	defer control.Close()

	history, err := control.History(ctx, runtimeID, afterSeq, limit)
	if err != nil {
		return RunEventsPage{}, err
	}
	page := RunEventsPage{
		RuntimeID: runtimeID,
		Events:    []RunEvent{},
		LatestSeq: history.LatestSeq,
	}
	canonical := collectCanonicalSignatures(history.Events)
	var lastSeq int64
	for _, event := range history.Events {
		if seq := int64Field(event, "seq"); seq > lastSeq {
			lastSeq = seq
		}
		name := stringField(event, "event")
		if isCompatibilityEvent(name) && hasCanonicalTwin(event, canonical) {
			continue
		}
		if summary, ok := Summarize(event); ok {
			page.Events = append(page.Events, summary)
		}
	}
	if len(history.Events) > 0 && lastSeq < history.LatestSeq {
		page.HasMore = true
	}
	return page, nil
}

// RunResult returns the lossless terminal reply for runtimeID, capped at 64 KiB.
func RunResult(ctx context.Context, socketsDir, sessionID, runtimeID string) (RunOutput, error) {
	control, row, err := locateRuntime(ctx, socketsDir, sessionID, runtimeID)
	if err != nil {
		return RunOutput{}, err
	}
	defer control.Close()

	raw, err := control.Result(ctx, runtimeID)
	if err != nil {
		return RunOutput{}, err
	}
	result := RunOutput{
		RuntimeID: runtimeID,
		Status:    stringField(row, "status"),
	}
	finalOutput := stringField(raw, "final_output")
	if len(finalOutput) > maxFinalOutputBytes {
		finalOutput = clampText(finalOutput, maxFinalOutputBytes)
		result.Truncated = true
	}
	if truncated, _ := raw["final_output_truncated"].(bool); truncated {
		result.Truncated = true
	}
	result.FinalOutput = finalOutput
	return result, nil
}

func locateRuntime(ctx context.Context, socketsDir, sessionID, runtimeID string) (*Control, map[string]any, error) {
	if runtimeID == "" {
		return nil, nil, ErrNotFound
	}
	rootSock := SupervisorSocket(socketsDir, "poo", sessionID)
	visited := map[string]bool{rootSock: true}
	return locateOnSupervisor(ctx, socketsDir, rootSock, runtimeID, 1, visited)
}

func locateOnSupervisor(ctx context.Context, socketsDir, socketPath, runtimeID string, depth int, visited map[string]bool) (*Control, map[string]any, error) {
	rows, control, err := listSupervisor(ctx, socketPath)
	if err != nil {
		if errors.Is(err, ErrNoSupervisor) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	for _, row := range rows {
		if stringField(row, "runtime_id") == runtimeID {
			return control, row, nil
		}
	}
	if depth < maxRunDepth {
		for _, row := range rows {
			backend := stringField(row, "backend")
			effectiveBackend := stringField(row, "effective_backend")
			if backend != "poo" && effectiveBackend != "poo" {
				continue
			}
			childSession := stringField(row, "session_id")
			if childSession == "" {
				continue
			}
			childSock := SupervisorSocket(socketsDir, "poo", childSession)
			if visited[childSock] {
				continue
			}
			if _, err := os.Stat(childSock); err != nil {
				continue
			}
			visited[childSock] = true
			childControl, childRow, err := locateOnSupervisor(ctx, socketsDir, childSock, runtimeID, depth+1, visited)
			if err == nil && childControl != nil {
				_ = control.Close()
				return childControl, childRow, nil
			}
		}
	}
	_ = control.Close()
	return nil, nil, ErrNotFound
}

// Summarize turns one raw Avenor event into its allowlisted summary row.
// Unknown events return false.
func Summarize(event map[string]any) (RunEvent, bool) {
	name := stringField(event, "event")
	out := RunEvent{
		Seq:   int64Field(event, "seq"),
		TS:    int64Field(event, "ts"),
		Event: name,
	}
	switch name {
	case "agent.message_chunk", "agent.thought_chunk":
		out.Summary = clampText(extractEventText(event), maxEventSummaryBytes)
		return out, true
	case "tool.call":
		title, kind := eventToolTitleKind(event)
		out.Summary = clampText(joinSpace(title, kind), maxEventSummaryBytes)
		out.ToolCallID = eventToolCallID(event)
		out.Status = stringField(event, "status")
		return out, true
	case "tool.call_update":
		id := eventToolCallID(event)
		status := stringField(event, "status")
		out.Summary = clampText(joinSpace(id, status), maxEventSummaryBytes)
		out.ToolCallID = id
		out.Status = status
		return out, true
	case "permission.request":
		out.Summary = clampText(joinSpace(stringField(event, "question"), stringField(event, "tool")), maxEventSummaryBytes)
		return out, true
	case "agent.status":
		out.Summary = clampText(stringField(event, "phase"), maxEventSummaryBytes)
		return out, true
	case "session.end":
		out.Summary = clampText(stringField(event, "stop_reason"), maxEventSummaryBytes)
		return out, true
	case "avenor.message.delta":
		out.Summary = clampText(stringField(event, "text"), maxEventSummaryBytes)
		return out, true
	case "avenor.tool.start":
		title, kind := eventToolTitleKind(event)
		out.Summary = clampText(joinSpace(title, kind), maxEventSummaryBytes)
		out.ToolCallID = eventToolCallID(event)
		out.Status = stringField(event, "status")
		return out, true
	case "avenor.tool.update", "avenor.tool.end":
		id := eventToolCallID(event)
		status := stringField(event, "status")
		out.Summary = clampText(joinSpace(id, status), maxEventSummaryBytes)
		out.ToolCallID = id
		out.Status = status
		return out, true
	case "avenor.message.update":
		source := event
		if nested, ok := event["assistantMessageEvent"].(map[string]any); ok {
			source = nested
		}
		if text := extractEventText(source); text != "" {
			out.Summary = clampText(text, maxEventSummaryBytes)
			return out, true
		}
		id := eventToolCallID(source)
		if id == "" {
			id = eventToolCallID(event)
		}
		title, kind := eventToolTitleKind(source)
		if title == "" {
			title, kind = eventToolTitleKind(event)
		}
		if id == "" && title == "" {
			return RunEvent{}, false
		}
		out.ToolCallID = id
		if title != "" {
			out.Summary = clampText(joinSpace(title, kind), maxEventSummaryBytes)
			return out, true
		}
		status := toolUpdateStatus(source)
		out.Status = status
		out.Summary = clampText(joinSpace(id, status), maxEventSummaryBytes)
		return out, true
	default:
		return RunEvent{}, false
	}
}

func toolUpdateStatus(event map[string]any) string {
	if status := stringField(event, "status"); status != "" {
		return status
	}
	switch stringField(event, "type") {
	case "toolcall_end":
		return "completed"
	case "toolcall_start", "toolcall_delta", "toolcall_update":
		return "running"
	default:
		return ""
	}
}

type canonicalSignatures struct {
	texts          map[string]bool
	toolCallsByID  map[string]bool
	toolCallsBySig map[string]bool
	toolUpdatesID  map[string]bool
	toolUpdatesSig map[string]bool
}

func collectCanonicalSignatures(events []map[string]any) canonicalSignatures {
	sig := canonicalSignatures{
		texts:          map[string]bool{},
		toolCallsByID:  map[string]bool{},
		toolCallsBySig: map[string]bool{},
		toolUpdatesID:  map[string]bool{},
		toolUpdatesSig: map[string]bool{},
	}
	for _, event := range events {
		switch stringField(event, "event") {
		case "agent.message_chunk", "agent.thought_chunk":
			if text := extractEventText(event); text != "" {
				sig.texts[text] = true
			}
		case "tool.call":
			if id := eventToolCallID(event); id != "" {
				sig.toolCallsByID[id] = true
			}
			title, kind := normalizedEventToolTitleKind(event)
			if title != "" || kind != "" {
				sig.toolCallsBySig[title+"\x00"+kind] = true
			}
		case "tool.call_update":
			id := eventToolCallID(event)
			if id != "" {
				status := stringField(event, "status")
				sig.toolUpdatesID[id] = true
				sig.toolUpdatesSig[id+"\x00"+status] = true
			}
		}
	}
	return sig
}

func isCompatibilityEvent(name string) bool {
	return strings.HasPrefix(name, "avenor.message.") || strings.HasPrefix(name, "avenor.tool.")
}

func hasCanonicalTwin(event map[string]any, sig canonicalSignatures) bool {
	name := stringField(event, "event")
	switch name {
	case "avenor.message.delta":
		text := stringField(event, "text")
		return text != "" && sig.texts[text]
	case "avenor.tool.start":
		if id := eventToolCallID(event); id != "" && sig.toolCallsByID[id] {
			return true
		}
		title, kind := normalizedEventToolTitleKind(event)
		return sig.toolCallsBySig[title+"\x00"+kind]
	case "avenor.tool.update", "avenor.tool.end":
		id := eventToolCallID(event)
		if id == "" {
			return false
		}
		if sig.toolUpdatesID[id] {
			return true
		}
		return sig.toolUpdatesSig[id+"\x00"+stringField(event, "status")]
	case "avenor.message.update":
		source := event
		if nested, ok := event["assistantMessageEvent"].(map[string]any); ok {
			source = nested
		}
		if text := extractEventText(source); text != "" && sig.texts[text] {
			return true
		}
		id := eventToolCallID(source)
		if id == "" {
			id = eventToolCallID(event)
		}
		eventType := stringField(source, "type")
		if id != "" {
			switch eventType {
			case "toolcall_start":
				if sig.toolCallsByID[id] {
					return true
				}
			case "toolcall_delta", "toolcall_update", "toolcall_end":
				if sig.toolUpdatesID[id] {
					return true
				}
			}
			if sig.toolCallsByID[id] || sig.toolUpdatesID[id] {
				return true
			}
		}
		title, kind := normalizedEventToolTitleKind(source)
		if title == "" {
			title, kind = normalizedEventToolTitleKind(event)
		}
		return title != "" && sig.toolCallsBySig[title+"\x00"+kind]
	default:
		return false
	}
}

func extractEventText(event map[string]any) string {
	if content, ok := event["content"].(map[string]any); ok {
		if text, _ := content["text"].(string); text != "" {
			return text
		}
	}
	if delta, _ := event["delta"].(string); delta != "" {
		return delta
	}
	if text, _ := event["text"].(string); text != "" {
		return text
	}
	if data, ok := event["data"].(map[string]any); ok {
		if delta, _ := data["delta"].(string); delta != "" {
			return delta
		}
		if text, _ := data["text"].(string); text != "" {
			return text
		}
	}
	return ""
}

func eventToolCallID(event map[string]any) string {
	if id := firstNonEmptyString(event, "toolCallId", "tool_call_id"); id != "" {
		return id
	}
	if toolCall, ok := event["toolCall"].(map[string]any); ok {
		return firstNonEmptyString(toolCall, "id", "toolCallId", "tool_call_id")
	}
	return ""
}

func eventToolTitleKind(event map[string]any) (string, string) {
	title := firstNonEmptyString(event, "title", "toolName", "name")
	if title == "" {
		if toolCall, ok := event["toolCall"].(map[string]any); ok {
			title = firstNonEmptyString(toolCall, "name", "toolName", "title")
		}
	}
	kind := firstNonEmptyString(event, "kind", "toolKind")
	return title, kind
}

func normalizedEventToolTitleKind(event map[string]any) (string, string) {
	title, kind := eventToolTitleKind(event)
	if kind == "" {
		kind = "tool"
	}
	return title, kind
}

func firstNonEmptyString(event map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, _ := event[key].(string); value != "" {
			return value
		}
	}
	return ""
}

func joinSpace(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " ")
}

func clampText(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}
