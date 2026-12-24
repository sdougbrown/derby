package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const (
	testSessionID     = "av-01ARZ3NDEKTSV4RRFFQ69G5FA0"
	turn1RunID        = "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	turn2RunID        = "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	turn1SubID        = "sub-turn-1"
	turn2SubID        = "sub-turn-2"
	turn1Text         = "read note.txt and write done to out.txt"
	turn2Text         = "hello"
	fullAssistantText = "Read [note.txt](file:///work/note.txt) (\"hello\") and wrote `done` to [out.txt](file:///work/out.txt)."
)

type translatedFixture struct {
	Name    string        `json:"name"`
	Events  []Event       `json:"events"`
	History []HistoryItem `json:"history"`
}

type translatedFile struct {
	Fixtures []translatedFixture `json:"fixtures"`
}

func intPtr(value int) *int { return &value }

func loadFixtureEvents(t *testing.T, name string) []AvenorEvent {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "agy", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var events []AvenorEvent
	for index, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event AvenorEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("%s line %d: %v", name, index+1, err)
		}
		events = append(events, event)
	}
	if len(events) == 0 {
		t.Fatalf("%s has no events", name)
	}
	return events
}

func translateFixtures(t *testing.T) translatedFile {
	t.Helper()
	turn1 := loadFixtureEvents(t, "turn1-tools.events.ndjson")
	turn2 := loadFixtureEvents(t, "turn2-respawn-session-id.events.ndjson")
	state := State{SessionID: testSessionID}

	at1 := time.Date(2026, 12, 22, 8, 8, 0, 0, time.UTC)
	state, events, history := Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: at1,
	})
	turn1Events := append([]Event(nil), events...)
	turn1History := append([]HistoryItem(nil), history...)
	for _, event := range turn1 {
		state, events, history = Step(state, event)
		turn1Events = append(turn1Events, events...)
		turn1History = append(turn1History, history...)
	}
	if state.Run != nil {
		t.Fatalf("turn1 left an open run: %+v", state.Run)
	}

	at2 := time.Date(2026, 12, 22, 8, 9, 20, 0, time.UTC)
	state, events, history = Admit(state, AdmitInfo{
		RunID: turn2RunID, SubmissionID: turn2SubID, Text: turn2Text, At: at2,
	})
	turn2Events := append([]Event(nil), events...)
	turn2History := append([]HistoryItem(nil), history...)
	for _, event := range turn2 {
		state, events, history = Step(state, event)
		turn2Events = append(turn2Events, events...)
		turn2History = append(turn2History, history...)
	}
	if state.Run != nil {
		t.Fatalf("turn2 left an open run: %+v", state.Run)
	}

	return translatedFile{Fixtures: []translatedFixture{
		{Name: "turn1-tools", Events: turn1Events, History: turn1History},
		{Name: "turn2-respawn", Events: turn2Events, History: turn2History},
	}}
}

func goldenPath() string {
	return filepath.Join("testdata", "agy", "translated.json")
}

func loadGolden(t *testing.T) translatedFile {
	t.Helper()
	data, err := os.ReadFile(goldenPath())
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var golden translatedFile
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatalf("golden JSON: %v", err)
	}
	return golden
}

func saveGolden(t *testing.T, file translatedFile) {
	t.Helper()
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden: %v", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(goldenPath(), data, 0o644); err != nil {
		t.Fatalf("write golden: %v", err)
	}
}

func goldenForTests(t *testing.T, live translatedFile) translatedFile {
	t.Helper()
	if os.Getenv("DERBY_BLESS") == "1" {
		saveGolden(t, live)
		return live
	}
	return loadGolden(t)
}

func assertJSONEqual(t *testing.T, label string, got, want any) {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("%s marshal got: %v", label, err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("%s marshal want: %v", label, err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("%s differs:\n got: %s\nwant: %s", label, gotJSON, wantJSON)
	}
}

func eventTypes(events []Event) []string {
	types := make([]string, len(events))
	for i, event := range events {
		types[i] = event.Type
	}
	return types
}

func historyTypes(items []HistoryItem) []string {
	types := make([]string, len(items))
	for i, item := range items {
		types[i] = item.Type
	}
	return types
}

func TestTranslateRockyTurnWithTools(t *testing.T) {
	live := translateFixtures(t)
	golden := goldenForTests(t, live)
	if len(golden.Fixtures) != 2 {
		t.Fatalf("golden fixtures = %d, want 2", len(golden.Fixtures))
	}
	assertJSONEqual(t, "turn1 translated fixture", live.Fixtures[0], golden.Fixtures[0])

	fixture := live.Fixtures[0]
	wantEvents := []string{
		"run.started", "turn.started",
		"tool.call", "tool.result",
		"tool.call", "tool.result",
		"message.delta", "message.delta", "message.delta",
		"turn.ended", "usage", "run.settled",
	}
	if got := eventTypes(fixture.Events); !reflect.DeepEqual(got, wantEvents) {
		t.Fatalf("event types = %v, want %v", got, wantEvents)
	}
	wantHistory := []string{
		"message", "tool_call", "tool_result", "tool_call", "tool_result",
		"message", "run_settled",
	}
	if got := historyTypes(fixture.History); !reflect.DeepEqual(got, wantHistory) {
		t.Fatalf("history types = %v, want %v", got, wantHistory)
	}
	for i, event := range fixture.Events {
		if event.Seq != int64(i+1) {
			t.Fatalf("event %d seq = %d, want %d", i, event.Seq, i+1)
		}
		if event.SessionID != testSessionID || event.RunID != turn1RunID {
			t.Fatalf("event %d identity = %s/%s", i, event.SessionID, event.RunID)
		}
		if event.At == "" {
			t.Fatalf("event %d missing at", i)
		}
	}
	for i, item := range fixture.History {
		if item.Seq != int64(i+1) {
			t.Fatalf("history %d seq = %d, want %d", i, item.Seq, i+1)
		}
		if item.RunID == nil || *item.RunID != turn1RunID {
			t.Fatalf("history %d run_id = %v, want %s", i, item.RunID, turn1RunID)
		}
		if item.At == nil || *item.At == "" {
			t.Fatalf("history %d missing at", i)
		}
	}

	first := fixture.Events[0]
	if first.Trigger == nil || *first.Trigger != "prompt" ||
		first.PromptHash == nil || *first.PromptHash != sha256Hex(turn1Text) ||
		first.SubmissionID == nil || *first.SubmissionID != turn1SubID {
		t.Fatalf("run.started = %+v", first)
	}
	user := fixture.History[0]
	if user.Role == nil || *user.Role != "user" || user.Text == nil || *user.Text != turn1Text ||
		user.RunID == nil || *user.RunID != first.RunID {
		t.Fatalf("user history = %+v", user)
	}

	readCall := fixture.Events[2]
	if readCall.Handle == nil || *readCall.Handle != "call_13913835816144207994" ||
		readCall.Tool == nil || *readCall.Tool != "read_file" ||
		readCall.Summary == nil || *readCall.Summary != "File note.txt" ||
		readCall.Arguments == nil || *readCall.Arguments != `{"Path":"/work/note.txt"}` {
		t.Fatalf("read tool.call = %+v", readCall)
	}
	readResult := fixture.Events[3]
	if readResult.Handle == nil || *readResult.Handle != "call_13913835816144207994" ||
		readResult.Tool == nil || *readResult.Tool != "read_file" ||
		readResult.Outcome == nil || *readResult.Outcome != "ok" ||
		readResult.Text == nil || *readResult.Text != "Showing lines 1-1 of 1\nhello" {
		t.Fatalf("read tool.result = %+v", readResult)
	}
	writeCall := fixture.Events[4]
	if writeCall.Tool == nil || *writeCall.Tool != "write_file" ||
		writeCall.Summary == nil || *writeCall.Summary != "File out.txt" ||
		writeCall.Arguments == nil ||
		*writeCall.Arguments != `{"Content":"done\n","Overwrite":true,"Path":"/work/out.txt"}` {
		t.Fatalf("write tool.call = %+v", writeCall)
	}
	writeResult := fixture.Events[5]
	if writeResult.Tool == nil || *writeResult.Tool != "write_file" ||
		writeResult.Outcome == nil || *writeResult.Outcome != "ok" ||
		writeResult.Text == nil || *writeResult.Text != "{}" {
		t.Fatalf("write tool.result = %+v", writeResult)
	}
	fullText := "Read [note.txt](file:///work/note.txt) (\"hello\") and wrote `done` to [out.txt](file:///work/out.txt)."
	for i := 6; i <= 8; i++ {
		delta := fixture.Events[i]
		if delta.Kind == nil || *delta.Kind != "text" ||
			delta.MessageID == nil || *delta.MessageID != "step-5" ||
			delta.Attempt == nil || *delta.Attempt != 1 {
			t.Fatalf("message.delta %d = %+v", i, delta)
		}
	}
	if text := *fixture.Events[6].Text + *fixture.Events[7].Text + *fixture.Events[8].Text; text != fullText {
		t.Fatalf("assistant deltas = %q, want %q", text, fullText)
	}
	turnEnded := fixture.Events[9]
	if turnEnded.Turn == nil || *turnEnded.Turn != 1 {
		t.Fatalf("turn.ended = %+v", turnEnded)
	}
	usage := fixture.Events[10]
	if usage.Request == nil || *usage.Request != 1 || usage.Turn == nil || *usage.Turn != 1 ||
		usage.InputTokens == nil || *usage.InputTokens != 25186 ||
		usage.OutputTokens == nil || *usage.OutputTokens != 393 ||
		usage.CacheReadTokens == nil || *usage.CacheReadTokens != 37035 {
		t.Fatalf("usage = %+v", usage)
	}
	settled := fixture.Events[11]
	if settled.Reason == nil || *settled.Reason != "end_turn" ||
		settled.Detail == nil || settled.Detail.Source != "avenor" ||
		settled.Detail.Text == nil || *settled.Detail.Text != fullText {
		t.Fatalf("run.settled = %+v", settled)
	}
	if fixture.History[1].Summary == nil || *fixture.History[1].Summary != "File note.txt" {
		t.Fatalf("tool_call history = %+v", fixture.History[1])
	}
	if fixture.History[4].Summary == nil || *fixture.History[4].Summary != "{}" {
		t.Fatalf("write tool_result history = %+v", fixture.History[4])
	}
	assistant := fixture.History[5]
	if assistant.Role == nil || *assistant.Role != "assistant" ||
		assistant.Text == nil || *assistant.Text != fullText {
		t.Fatalf("assistant history = %+v", assistant)
	}
	if final := fixture.History[6]; final.Reason == nil || *final.Reason != "end_turn" {
		t.Fatalf("settled history = %+v", final)
	}
}

func TestTranslateRespawnTurnWithoutSessionStart(t *testing.T) {
	live := translateFixtures(t)
	golden := goldenForTests(t, live)
	assertJSONEqual(t, "turn2 translated fixture", live.Fixtures[1], golden.Fixtures[1])

	turn2Fixture := loadFixtureEvents(t, "turn2-respawn-session-id.events.ndjson")
	if turn2Fixture[0].Event != "agent.message_chunk" {
		t.Fatalf("turn2 fixture starts with %q, want agent.message_chunk without session.start", turn2Fixture[0].Event)
	}
	fixture := live.Fixtures[1]
	wantEvents := []string{
		"run.started", "turn.started", "message.delta", "turn.ended", "usage", "run.settled",
	}
	if got := eventTypes(fixture.Events); !reflect.DeepEqual(got, wantEvents) {
		t.Fatalf("turn2 event types = %v, want %v", got, wantEvents)
	}
	if got := historyTypes(fixture.History); !reflect.DeepEqual(got, []string{"message", "message", "run_settled"}) {
		t.Fatalf("turn2 history types = %v", got)
	}
	if fixture.Events[0].Type != "run.started" || fixture.Events[0].RunID != turn2RunID ||
		fixture.Events[0].SessionID != testSessionID {
		t.Fatalf("turn2 run.started = %+v", fixture.Events[0])
	}
	if fixture.Events[0].Seq != 13 {
		t.Fatalf("turn2 first seq = %d, want 13 after turn1", fixture.Events[0].Seq)
	}
	if delta := fixture.Events[2]; delta.Text == nil || *delta.Text != "hello" {
		t.Fatalf("turn2 message.delta = %+v", delta)
	}
	if usage := fixture.Events[4]; usage.CacheReadTokens == nil || *usage.CacheReadTokens != 18871 {
		t.Fatalf("turn2 usage = %+v", usage)
	}
	if settled := fixture.Events[5]; settled.Reason == nil || *settled.Reason != "end_turn" {
		t.Fatalf("turn2 run.settled = %+v", settled)
	}
	if fixture.History[0].RunID == nil || *fixture.History[0].RunID != turn2RunID ||
		fixture.History[0].Text == nil || *fixture.History[0].Text != turn2Text {
		t.Fatalf("turn2 user history = %+v", fixture.History[0])
	}
	if fixture.History[1].Role == nil || *fixture.History[1].Role != "assistant" ||
		fixture.History[1].Text == nil || *fixture.History[1].Text != "hello" {
		t.Fatalf("turn2 assistant history = %+v", fixture.History[1])
	}
}

func TestTranslateDuplicateRunEndSettlesOnce(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	settledEvents := 0
	settledHistory := 0
	for _, event := range loadFixtureEvents(t, "turn1-tools.events.ndjson") {
		var events []Event
		var history []HistoryItem
		state, events, history = Step(state, event)
		for _, item := range events {
			if item.Type == "run.settled" {
				settledEvents++
				if item.Reason == nil || *item.Reason != "end_turn" {
					t.Fatalf("settled reason = %v, want end_turn", item.Reason)
				}
			}
		}
		for _, item := range history {
			if item.Type == "run_settled" {
				settledHistory++
			}
		}
	}
	if settledEvents != 1 || settledHistory != 1 {
		t.Fatalf("settlements events=%d history=%d, want 1 each", settledEvents, settledHistory)
	}
	if state.Run != nil {
		t.Fatalf("run still open after duplicate run end: %+v", state.Run)
	}

	state, events, history := Step(state, AvenorEvent{
		Event: "session.end", EndKind: "run", StopReason: "cancelled", TS: 1797926948949,
	})
	if len(events) != 0 || len(history) != 0 || state.Run != nil {
		t.Fatalf("duplicate run end emitted events=%+v history=%+v run=%+v", events, history, state.Run)
	}
	state, events, history = Step(state, AvenorEvent{
		Event: "session.end", StopReason: "end_turn", TS: 1797926949999,
	})
	if len(events) != 0 || len(history) != 0 || state.Run != nil {
		t.Fatalf("turn end without open run emitted events=%+v history=%+v run=%+v", events, history, state.Run)
	}
}

func TestTranslateMissingTurnEnd(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	for _, event := range loadFixtureEvents(t, "turn1-tools.events.ndjson") {
		if event.Event == "session.end" {
			continue
		}
		var events []Event
		var history []HistoryItem
		state, events, history = Step(state, event)
		if len(events) > 0 && events[len(events)-1].Type == "run.settled" {
			t.Fatalf("unexpected settlement before turn end: %+v", events)
		}
		if len(history) > 0 && history[len(history)-1].Type == "run_settled" {
			t.Fatalf("unexpected history settlement before turn end: %+v", history)
		}
	}
	if state.Run == nil {
		t.Fatal("run closed without session.end")
	}

	state, events, history := Interrupt(state)
	if len(events) != 1 || events[0].Type != "run.settled" ||
		events[0].Reason == nil || *events[0].Reason != "interrupted" ||
		events[0].Detail == nil || events[0].Detail.Source != "avenor" ||
		events[0].Detail.Text != nil {
		t.Fatalf("interrupt events = %+v", events)
	}
	if events[0].RunID != turn1RunID || events[0].SessionID != testSessionID || events[0].At == "" {
		t.Fatalf("interrupt event identity = %+v", events[0])
	}
	if len(history) != 2 || history[0].Type != "message" ||
		history[0].Role == nil || *history[0].Role != "assistant" ||
		history[0].Text == nil || *history[0].Text != fullAssistantText ||
		history[1].Type != "run_settled" ||
		history[1].Reason == nil || *history[1].Reason != "interrupted" ||
		history[1].RunID == nil || *history[1].RunID != turn1RunID {
		t.Fatalf("interrupt history = %+v", history)
	}
	if state.Run != nil {
		t.Fatalf("run still open after interrupt: %+v", state.Run)
	}

	state, events, history = Interrupt(state)
	if len(events) != 0 || len(history) != 0 {
		t.Fatalf("second interrupt emitted events=%+v history=%+v", events, history)
	}
	state, events, history = Step(state, AvenorEvent{
		Event: "session.end", StopReason: "end_turn", TS: 1797926949999,
	})
	if len(events) != 0 || len(history) != 0 || state.Run != nil {
		t.Fatalf("session.end after interrupt emitted events=%+v history=%+v", events, history)
	}
}

func TestTranslateToolUpdateWithoutTitle(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	state, events, history := Step(state, AvenorEvent{
		Event: "tool.call", TS: 1000, ToolCallID: "call_x", Kind: "read",
		Name: "read_file", Title: "File note.txt",
		RawInput: json.RawMessage(`{"Path":"/work/note.txt"}`),
	})
	if len(events) != 1 || events[0].Type != "tool.call" || len(history) != 1 ||
		history[0].Type != "tool_call" {
		t.Fatalf("tool.call events=%+v history=%+v", events, history)
	}
	state, events, history = Step(state, AvenorEvent{
		Event: "tool.call_update", TS: 1001, ToolCallID: "call_x", Status: "completed",
		Content: json.RawMessage(`[{"type":"content","content":{"type":"text","text":"hello"}}]`),
	})
	if len(events) != 1 || events[0].Type != "tool.result" {
		t.Fatalf("tool.result events = %+v", events)
	}
	result := events[0]
	if result.Handle == nil || *result.Handle != "call_x" ||
		result.Tool == nil || *result.Tool != "read_file" ||
		result.Outcome == nil || *result.Outcome != "ok" ||
		result.Text == nil || *result.Text != "hello" {
		t.Fatalf("tool.result = %+v", result)
	}
	if len(history) != 1 || history[0].Type != "tool_result" ||
		history[0].Tool == nil || *history[0].Tool != "read_file" ||
		history[0].Summary == nil || *history[0].Summary != "hello" {
		t.Fatalf("tool_result history = %+v", history)
	}
	if tool, ok := state.Run.Tools["call_x"]; !ok || tool.Tool != "read_file" || !tool.Done {
		t.Fatalf("remembered tool = %+v", state.Run.Tools["call_x"])
	}
}

func TestTranslateLargeToolOutputTruncated(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	state, _, _ = Step(state, AvenorEvent{
		Event: "tool.call", TS: 1000, ToolCallID: "call_big", Kind: "bash", Name: "bash",
		Title: "Run big", RawInput: json.RawMessage(`{"command":"true"}`),
	})
	payload := strings.Repeat("é", 20000)
	if len(payload) != 40000 {
		t.Fatalf("payload bytes = %d, want 40000", len(payload))
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	content := json.RawMessage(fmt.Sprintf(
		`[{"type":"content","content":{"type":"text","text":%s}}]`, encoded,
	))
	state, events, history := Step(state, AvenorEvent{
		Event: "tool.call_update", TS: 1001, ToolCallID: "call_big",
		Status: "completed", Content: content,
	})
	if len(events) != 1 || events[0].Type != "tool.result" || len(history) != 1 {
		t.Fatalf("events=%+v history=%+v", events, history)
	}
	result := events[0]
	if result.Text == nil || len(*result.Text) > maxToolResultBytes {
		t.Fatalf("result text byte length = %d, want <= %d", len(*result.Text), maxToolResultBytes)
	}
	if !utf8.ValidString(*result.Text) {
		t.Fatal("truncated result is not valid UTF-8")
	}
	if result.ElidedChars == nil || *result.ElidedChars != 3616 {
		t.Fatalf("elided_chars = %v, want 3616", result.ElidedChars)
	}
	if history[0].Summary == nil || *history[0].Summary != *result.Text ||
		history[0].ElidedChars == nil || *history[0].ElidedChars != 3616 {
		t.Fatalf("tool_result history = %+v", history[0])
	}
	if state.Run == nil || !state.Run.Tools["call_big"].Done {
		t.Fatalf("tool state = %+v", state.Run)
	}
}

func TestTranslateCancelled(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	state, events, history := Step(state, AvenorEvent{
		Event: "agent.message_chunk", TS: 1000, MessageID: "step-1",
		Content: json.RawMessage(`{"type":"text","text":"partial"}`),
	})
	if len(events) != 1 || events[0].Type != "message.delta" || len(history) != 0 {
		t.Fatalf("chunk events=%+v history=%+v", events, history)
	}
	state, events, history = Step(state, AvenorEvent{
		Event: "session.end", EndKind: "run", StopReason: "cancelled", ExitCode: intPtr(130), TS: 2000,
	})
	wantEvents := []string{"turn.ended", "run.settled"}
	if got := eventTypes(events); !reflect.DeepEqual(got, wantEvents) {
		t.Fatalf("cancel event types = %v, want %v", got, wantEvents)
	}
	if events[1].Reason == nil || *events[1].Reason != "cancelled" ||
		events[1].Detail == nil || events[1].Detail.Source != "avenor" {
		t.Fatalf("cancelled settlement = %+v", events[1])
	}
	if got := historyTypes(history); !reflect.DeepEqual(got, []string{"message", "run_settled"}) {
		t.Fatalf("cancel history types = %v", got)
	}
	if history[0].Role == nil || *history[0].Role != "assistant" ||
		history[0].Text == nil || *history[0].Text != "partial" {
		t.Fatalf("cancelled assistant history = %+v", history[0])
	}
	if history[1].Reason == nil || *history[1].Reason != "cancelled" {
		t.Fatalf("cancelled run_settled history = %+v", history[1])
	}
	if state.Run != nil {
		t.Fatalf("run still open after cancel: %+v", state.Run)
	}
}

func TestTranslateProviderError(t *testing.T) {
	for _, stopReason := range []string{"error", "failed"} {
		t.Run(stopReason, func(t *testing.T) {
			state := State{SessionID: testSessionID}
			state, _, _ = Admit(state, AdmitInfo{
				RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
			})
			state, events, history := Step(state, AvenorEvent{
				Event: "avenor.error", Source: "backend", Message: "boom", TS: 1000,
			})
			if len(events) != 0 || len(history) != 0 {
				t.Fatalf("avenor.error alone emitted events=%+v history=%+v", events, history)
			}
			if state.Run == nil {
				t.Fatal("avenor.error alone settled the run")
			}
			state, events, history = Step(state, AvenorEvent{
				Event: "session.end", StopReason: stopReason, ExitCode: intPtr(1), TS: 2000,
			})
			wantEvents := []string{"turn.ended", "run.settled"}
			if got := eventTypes(events); !reflect.DeepEqual(got, wantEvents) {
				t.Fatalf("provider error event types = %v, want %v", got, wantEvents)
			}
			if events[1].Reason == nil || *events[1].Reason != "provider_error" ||
				events[1].Detail == nil || events[1].Detail.Source != "avenor" {
				t.Fatalf("provider error settlement = %+v", events[1])
			}
			if len(history) != 1 || history[0].Type != "run_settled" ||
				history[0].Reason == nil || *history[0].Reason != "provider_error" {
				t.Fatalf("provider error history = %+v", history)
			}
			if state.Run != nil {
				t.Fatalf("run still open after provider error: %+v", state.Run)
			}
		})
	}
}

func TestTranslatePermissionAsk(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	state, events, history := Step(state, AvenorEvent{
		Event: "permission.request", TS: 1000, RequestID: "req-1",
		Kind: "read", Tool: "read_file", Description: "Read note.txt",
		Options: []AvenorOption{{OptionID: "allow_once", Kind: "allow"}},
	})
	if len(events) != 1 || events[0].Type != "permission.asked" ||
		events[0].AskID == nil || *events[0].AskID != testSessionID+"-1" ||
		events[0].Class == nil || *events[0].Class != "read_only" ||
		events[0].Reason == nil || *events[0].Reason != "policy" ||
		events[0].Summary == nil || *events[0].Summary != "Read note.txt" ||
		events[0].Tool == nil || *events[0].Tool != "read_file" {
		t.Fatalf("permission.asked = %+v", events)
	}
	if len(history) != 1 || history[0].Type != "permission" ||
		history[0].AskID == nil || *history[0].AskID != testSessionID+"-1" ||
		history[0].Reason == nil || *history[0].Reason != "policy" {
		t.Fatalf("permission history = %+v", history)
	}
	if state.NextAskSeq != 2 {
		t.Fatalf("next ask seq = %d, want 2", state.NextAskSeq)
	}

	state, events, _ = Step(state, AvenorEvent{
		Event: "permission.request", TS: 1001, RequestID: "req-2",
		Kind: "edit", Tool: "write_file", Command: "write out.txt",
	})
	if len(events) != 1 || events[0].AskID == nil || *events[0].AskID != testSessionID+"-2" ||
		events[0].Class == nil || *events[0].Class != "side_effecting" ||
		events[0].Summary == nil || *events[0].Summary != "write out.txt" {
		t.Fatalf("second permission.asked = %+v", events)
	}
}

func TestStepDoesNotMutateInput(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	textEvent := AvenorEvent{
		Event: "agent.message_chunk", TS: 1000,
		Content: json.RawMessage(`{"type":"text","text":"hello"}`),
	}
	firstState, firstEvents, firstHistory := Step(state, textEvent)
	secondState, secondEvents, secondHistory := Step(state, textEvent)
	if !reflect.DeepEqual(firstState, secondState) ||
		!reflect.DeepEqual(firstEvents, secondEvents) ||
		!reflect.DeepEqual(firstHistory, secondHistory) {
		t.Fatalf("repeated step differed:\nfirst=%+v %+v %+v\nsecond=%+v %+v %+v",
			firstState, firstEvents, firstHistory, secondState, secondEvents, secondHistory)
	}
	if state.Run.AssistantText != "" {
		t.Fatalf("Step mutated input AssistantText to %q", state.Run.AssistantText)
	}

	toolEvent := AvenorEvent{
		Event: "tool.call", TS: 1001, ToolCallID: "call_1", Kind: "read", Name: "read_file",
		RawInput: json.RawMessage(`{"Path":"/work/note.txt"}`),
	}
	firstState, firstEvents, firstHistory = Step(state, toolEvent)
	secondState, secondEvents, secondHistory = Step(state, toolEvent)
	if !reflect.DeepEqual(firstState, secondState) ||
		!reflect.DeepEqual(firstEvents, secondEvents) ||
		!reflect.DeepEqual(firstHistory, secondHistory) {
		t.Fatalf("repeated tool step differed:\nfirst=%+v %+v %+v\nsecond=%+v %+v %+v",
			firstState, firstEvents, firstHistory, secondState, secondEvents, secondHistory)
	}
	if state.Run.Tools != nil {
		t.Fatalf("Step mutated input Tools to %+v", state.Run.Tools)
	}
}

func TestInterruptPersistsPartialAssistant(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	state, _, _ = Step(state, AvenorEvent{
		Event: "agent.message_chunk", TS: 1000,
		Content: json.RawMessage(`{"type":"text","text":"partial answer"}`),
	})
	state, _, _ = Step(state, AvenorEvent{
		Event: "agent.thought_chunk", TS: 1001,
		Content: json.RawMessage(`{"type":"text","text":"partial thought"}`),
	})
	state, events, history := Interrupt(state)
	if len(events) != 1 || events[0].Type != "run.settled" ||
		events[0].Reason == nil || *events[0].Reason != "interrupted" {
		t.Fatalf("interrupt events = %+v", events)
	}
	if len(history) != 2 ||
		history[0].Type != "message" ||
		history[0].Role == nil || *history[0].Role != "assistant" ||
		history[0].Text == nil || *history[0].Text != "partial answer" ||
		history[0].Thinking == nil || *history[0].Thinking != "partial thought" ||
		history[1].Type != "run_settled" ||
		history[1].Reason == nil || *history[1].Reason != "interrupted" {
		t.Fatalf("interrupt history = %+v", history)
	}
	if state.Run != nil {
		t.Fatalf("run still open after interrupt: %+v", state.Run)
	}
}

func TestToolResultKeepsRememberedName(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	state, _, _ = Step(state, AvenorEvent{
		Event: "tool.call", TS: 1000, ToolCallID: "call_x", Kind: "read", Name: "read_file",
		RawInput: json.RawMessage(`{"Path":"/work/note.txt"}`),
	})
	state, events, history := Step(state, AvenorEvent{
		Event: "tool.call_update", TS: 1001, ToolCallID: "call_x", Kind: "read",
		Status: "completed", Content: json.RawMessage(`[{"type":"content","content":{"type":"text","text":"hello"}}]`),
	})
	if len(events) != 1 || events[0].Type != "tool.result" ||
		events[0].Tool == nil || *events[0].Tool != "read_file" {
		t.Fatalf("known handle tool.result = %+v", events)
	}
	if len(history) != 1 || history[0].Tool == nil || *history[0].Tool != "read_file" {
		t.Fatalf("known handle tool_result history = %+v", history)
	}

	for _, tc := range []struct {
		handle string
		name   string
		kind   string
		want   string
	}{
		{handle: "call_name", name: "run_cmd", kind: "bash", want: "run_cmd"},
		{handle: "call_kind", kind: "bash", want: "bash"},
		{handle: "call_none", want: "tool"},
	} {
		state, events, history = Step(state, AvenorEvent{
			Event: "tool.call_update", TS: 1002, ToolCallID: tc.handle,
			Name: tc.name, Kind: tc.kind, Status: "completed",
			Content: json.RawMessage(`[{"type":"content","content":{"type":"text","text":"ok"}}]`),
		})
		if len(events) != 1 || events[0].Type != "tool.result" ||
			events[0].Tool == nil || *events[0].Tool != tc.want {
			t.Fatalf("unknown handle %s tool.result = %+v, want %q", tc.handle, events, tc.want)
		}
		if len(history) != 1 || history[0].Tool == nil || *history[0].Tool != tc.want {
			t.Fatalf("unknown handle %s history = %+v, want %q", tc.handle, history, tc.want)
		}
	}
}

func TestHistoryPreservesTextToolTextOrder(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, history := Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	var all []HistoryItem
	all = append(all, history...)
	steps := []AvenorEvent{
		{Event: "agent.message_chunk", TS: 1000, Content: json.RawMessage(`{"type":"text","text":"first"}`)},
		{Event: "tool.call", TS: 1001, ToolCallID: "call_1", Kind: "read", Name: "read_file",
			RawInput: json.RawMessage(`{"Path":"/work/note.txt"}`)},
		{Event: "tool.call_update", TS: 1002, ToolCallID: "call_1", Status: "completed",
			Content: json.RawMessage(`[{"type":"content","content":{"type":"text","text":"result"}}]`)},
		{Event: "agent.message_chunk", TS: 1003, Content: json.RawMessage(`{"type":"text","text":"second"}`)},
		{Event: "session.end", TS: 1004, StopReason: "end_turn"},
	}
	for _, event := range steps {
		state, _, history = Step(state, event)
		all = append(all, history...)
	}
	wantTypes := []string{"message", "message", "tool_call", "tool_result", "message", "run_settled"}
	if got := historyTypes(all); !reflect.DeepEqual(got, wantTypes) {
		t.Fatalf("history types = %v, want %v", got, wantTypes)
	}
	if all[0].Role == nil || *all[0].Role != "user" ||
		all[1].Role == nil || *all[1].Role != "assistant" ||
		all[1].Text == nil || *all[1].Text != "first" ||
		all[4].Role == nil || *all[4].Role != "assistant" ||
		all[4].Text == nil || *all[4].Text != "second" {
		t.Fatalf("ordered assistant history = %+v", all)
	}
}

func TestSyntheticMessageIDStableAcrossChunks(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	var ids []string
	stepID := func(event AvenorEvent) {
		t.Helper()
		var events []Event
		state, events, _ = Step(state, event)
		for _, ev := range events {
			if ev.Type == "message.delta" {
				if ev.MessageID == nil {
					t.Fatalf("message.delta missing message_id: %+v", ev)
				}
				ids = append(ids, *ev.MessageID)
			}
		}
	}
	text := func(text string) AvenorEvent {
		return AvenorEvent{Event: "agent.message_chunk", TS: 1000,
			Content: json.RawMessage(`{"type":"text","text":"` + text + `"}`)}
	}
	thought := func(text string) AvenorEvent {
		return AvenorEvent{Event: "agent.thought_chunk", TS: 1001,
			Content: json.RawMessage(`{"type":"text","text":"` + text + `"}`)}
	}
	stepID(text("a"))
	stepID(text("b"))
	stepID(thought("c"))
	stepID(thought("d"))
	state, _, _ = Step(state, AvenorEvent{
		Event: "tool.call", TS: 1002, ToolCallID: "call_1", Kind: "read", Name: "read_file",
		RawInput: json.RawMessage(`{}`),
	})
	stepID(text("e"))
	stepID(text("f"))
	state, _, _ = Step(state, AvenorEvent{Event: "session.end", TS: 1003, StopReason: "end_turn"})

	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn2RunID, SubmissionID: turn2SubID, Text: turn2Text, At: fixedClock(),
	})
	stepID(text("g"))
	want := []string{"step-1", "step-1", "step-2", "step-2", "step-3", "step-3", "step-1"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("synthetic message ids = %v, want %v", ids, want)
	}
}

func TestEmptyRawOutputPreserved(t *testing.T) {
	state := State{SessionID: testSessionID}
	state, _, _ = Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: turn1Text, At: fixedClock(),
	})
	for _, tc := range []struct {
		name      string
		handle    string
		rawOutput string
		content   string
		want      string
	}{
		{
			name: "empty object with diff", handle: "call_obj", rawOutput: `{}`,
			content: `[{"type":"diff","path":"/work/out.txt"}]`, want: "{}",
		},
		{
			name: "empty array", handle: "call_arr", rawOutput: `[]`,
			want: "[]",
		},
		{
			name: "null uses diff", handle: "call_null", rawOutput: `null`,
			content: `[{"type":"diff","path":"/work/out.txt"}]`, want: "edited /work/out.txt",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := AvenorEvent{
				Event: "tool.call_update", TS: 1000, ToolCallID: tc.handle, Status: "completed",
				Content: json.RawMessage(tc.content),
			}
			if tc.rawOutput != "" {
				event.RawOutput = json.RawMessage(tc.rawOutput)
			}
			_, events, history := Step(state, event)
			if len(events) != 1 || events[0].Type != "tool.result" ||
				events[0].Text == nil || *events[0].Text != tc.want {
				t.Fatalf("tool.result = %+v, want text %q", events, tc.want)
			}
			if len(history) != 1 || history[0].Summary == nil || *history[0].Summary != tc.want {
				t.Fatalf("tool_result history = %+v, want summary %q", history, tc.want)
			}
		})
	}
}

func parseFixtureEvents(t *testing.T, name, raw string) []AvenorEvent {
	t.Helper()
	var events []AvenorEvent
	if err := json.Unmarshal([]byte(raw), &events); err != nil {
		t.Fatalf("%s events: %v", name, err)
	}
	if len(events) == 0 {
		t.Fatalf("%s has no events", name)
	}
	return events
}

func claudeFixtureEvents(t *testing.T) []AvenorEvent {
	t.Helper()
	return parseFixtureEvents(t, "claude", `[
		{"event":"agent.thought_chunk","ts":1000,"delta":"I should inspect the repo."},
		{"event":"tool.call","ts":1001,"kind":"tool","status":"running","tool_use_id":"toolu_01","title":"Bash","input":{"command":"ls -la"}},
		{"event":"tool.call_update","ts":1002,"kind":"tool","status":"completed","tool_use_id":"toolu_01","delta":"README.md\nmain.go"},
		{"event":"agent.message_chunk","ts":1003,"delta":"Listed the files."},
		{"event":"permission.request","ts":1004,"request_id":"req-claude","kind":"tool","tool":"Bash","description":"run ls -la","options":[{"optionId":"1","kind":"allow","label":"Yes"},{"optionId":"2","kind":"allow","label":"Yes, and don't ask again for ls commands"},{"optionId":"3","kind":"reject","label":"No, and tell Claude what to do differently (esc)"}]},
		{"event":"session.end","ts":1005,"stop_reason":"end_turn","final_output":"Listed the files."}
	]`)
}

func codexFixtureEvents(t *testing.T) []AvenorEvent {
	t.Helper()
	return parseFixtureEvents(t, "codex", `[
		{"event":"agent.thought_chunk","ts":2000,"delta":"Need to run shell.","item_id":"rs_1","turn_id":"t1"},
		{"event":"tool.call","ts":2001,"kind":"tool","status":"running","item_id":"call_1","title":"shell","delta":"ls"},
		{"event":"tool.call_update","ts":2002,"kind":"tool","status":"completed","item_id":"call_1","title":"shell","delta":"README.md"},
		{"event":"agent.message_chunk","ts":2003,"delta":"Done.","item_id":"msg_1","turn_id":"t1"},
		{"event":"permission.request","ts":2004,"request_id":"req-codex","kind":"tool","tool":"shell","description":"run shell","options":[{"optionId":"reject","kind":"reject"},{"optionId":"allow","kind":"allow"}]},
		{"event":"session.end","ts":2005,"stop_reason":"end_turn","final_output":"Done."}
	]`)
}

func translateHarnessFixture(t *testing.T, name string, events []AvenorEvent) translatedFixture {
	t.Helper()
	state := State{SessionID: testSessionID}
	state, fixtureEvents, history := Admit(state, AdmitInfo{
		RunID: turn1RunID, SubmissionID: turn1SubID, Text: "prompt", At: fixedClock(),
	})
	for _, event := range events {
		var stepEvents []Event
		var stepHistory []HistoryItem
		state, stepEvents, stepHistory = Step(state, event)
		fixtureEvents = append(fixtureEvents, stepEvents...)
		history = append(history, stepHistory...)
	}
	if state.Run != nil {
		t.Fatalf("%s left an open run: %+v", name, state.Run)
	}
	return translatedFixture{Name: name, Events: fixtureEvents, History: history}
}

func eventByType(t *testing.T, events []Event, eventType string, index int) Event {
	t.Helper()
	seen := 0
	for _, event := range events {
		if event.Type == eventType {
			seen++
			if seen == index {
				return event
			}
		}
	}
	t.Fatalf("event %s #%d missing from %v", eventType, index, eventTypes(events))
	return Event{}
}

func TestTranslateClaudeEventSequence(t *testing.T) {
	fixture := translateHarnessFixture(t, "claude", claudeFixtureEvents(t))
	wantEvents := []string{
		"run.started", "turn.started",
		"message.delta",
		"tool.call", "tool.result",
		"message.delta",
		"permission.asked",
		"turn.ended", "run.settled",
	}
	if got := eventTypes(fixture.Events); !reflect.DeepEqual(got, wantEvents) {
		t.Fatalf("claude event types = %v, want %v", got, wantEvents)
	}
	thinking := eventByType(t, fixture.Events, "message.delta", 1)
	if thinking.Kind == nil || *thinking.Kind != "thinking" ||
		thinking.Text == nil || *thinking.Text != "I should inspect the repo." ||
		thinking.MessageID == nil || *thinking.MessageID == "" {
		t.Fatalf("claude thought delta = %+v", thinking)
	}
	call := eventByType(t, fixture.Events, "tool.call", 1)
	if call.Handle == nil || *call.Handle != "toolu_01" ||
		call.Tool == nil || *call.Tool != "Bash" ||
		call.Summary == nil || *call.Summary != "Bash" ||
		call.Arguments == nil || *call.Arguments != `{"command":"ls -la"}` {
		t.Fatalf("claude tool.call = %+v", call)
	}
	result := eventByType(t, fixture.Events, "tool.result", 1)
	if result.Handle == nil || *result.Handle != "toolu_01" ||
		result.Tool == nil || *result.Tool != "Bash" ||
		result.Outcome == nil || *result.Outcome != "ok" ||
		result.Text == nil || *result.Text != "README.md\nmain.go" {
		t.Fatalf("claude tool.result = %+v", result)
	}
	textDelta := eventByType(t, fixture.Events, "message.delta", 2)
	if textDelta.Kind == nil || *textDelta.Kind != "text" ||
		textDelta.Text == nil || *textDelta.Text != "Listed the files." {
		t.Fatalf("claude text delta = %+v", textDelta)
	}
	asked := eventByType(t, fixture.Events, "permission.asked", 1)
	if asked.Tool == nil || *asked.Tool != "Bash" ||
		asked.Summary == nil || *asked.Summary != "run ls -la" ||
		asked.Class == nil || *asked.Class != "side_effecting" {
		t.Fatalf("claude permission.asked = %+v", asked)
	}
	settled := eventByType(t, fixture.Events, "run.settled", 1)
	if settled.Reason == nil || *settled.Reason != "end_turn" {
		t.Fatalf("claude run.settled = %+v", settled)
	}
	wantHistory := []string{
		"message", "message", "tool_call", "tool_result", "permission", "message", "run_settled",
	}
	if got := historyTypes(fixture.History); !reflect.DeepEqual(got, wantHistory) {
		t.Fatalf("claude history = %v, want %v", got, wantHistory)
	}
	if item := fixture.History[1]; item.Thinking == nil || *item.Thinking != "I should inspect the repo." {
		t.Fatalf("claude thinking history = %+v", item)
	}
}

func TestTranslateCodexEventSequence(t *testing.T) {
	fixture := translateHarnessFixture(t, "codex", codexFixtureEvents(t))
	wantEvents := []string{
		"run.started", "turn.started",
		"message.delta",
		"tool.call", "tool.result",
		"message.delta",
		"permission.asked",
		"turn.ended", "run.settled",
	}
	if got := eventTypes(fixture.Events); !reflect.DeepEqual(got, wantEvents) {
		t.Fatalf("codex event types = %v, want %v", got, wantEvents)
	}
	thinking := eventByType(t, fixture.Events, "message.delta", 1)
	if thinking.Kind == nil || *thinking.Kind != "thinking" ||
		thinking.Text == nil || *thinking.Text != "Need to run shell." ||
		thinking.MessageID == nil || *thinking.MessageID != "rs_1" {
		t.Fatalf("codex thought delta = %+v", thinking)
	}
	call := eventByType(t, fixture.Events, "tool.call", 1)
	if call.Handle == nil || *call.Handle != "call_1" ||
		call.Tool == nil || *call.Tool != "shell" ||
		call.Summary == nil || *call.Summary != "shell" ||
		call.Arguments == nil || *call.Arguments != "{}" {
		t.Fatalf("codex tool.call = %+v", call)
	}
	result := eventByType(t, fixture.Events, "tool.result", 1)
	if result.Handle == nil || *result.Handle != "call_1" ||
		result.Tool == nil || *result.Tool != "shell" ||
		result.Outcome == nil || *result.Outcome != "ok" ||
		result.Text == nil || *result.Text != "README.md" {
		t.Fatalf("codex tool.result = %+v", result)
	}
	textDelta := eventByType(t, fixture.Events, "message.delta", 2)
	if textDelta.Kind == nil || *textDelta.Kind != "text" ||
		textDelta.Text == nil || *textDelta.Text != "Done." ||
		textDelta.MessageID == nil || *textDelta.MessageID != "msg_1" {
		t.Fatalf("codex text delta = %+v", textDelta)
	}
	asked := eventByType(t, fixture.Events, "permission.asked", 1)
	if asked.Tool == nil || *asked.Tool != "shell" ||
		asked.Summary == nil || *asked.Summary != "run shell" {
		t.Fatalf("codex permission.asked = %+v", asked)
	}
	settled := eventByType(t, fixture.Events, "run.settled", 1)
	if settled.Reason == nil || *settled.Reason != "end_turn" {
		t.Fatalf("codex run.settled = %+v", settled)
	}
	wantHistory := []string{
		"message", "message", "tool_call", "tool_result", "permission", "message", "run_settled",
	}
	if got := historyTypes(fixture.History); !reflect.DeepEqual(got, wantHistory) {
		t.Fatalf("codex history = %v, want %v", got, wantHistory)
	}
}
