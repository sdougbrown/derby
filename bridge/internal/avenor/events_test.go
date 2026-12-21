package avenor

import (
	"context"
	"errors"
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSummarizeEvents(t *testing.T) {
	t.Run("kinds", func(t *testing.T) {
		longText := strings.Repeat("é", 2000)
		tests := []struct {
			name        string
			event       map[string]any
			ok          bool
			summary     string
			toolCallID  string
			status      string
			summaryLong bool
		}{
			{
				name:    "message chunk",
				event:   map[string]any{"event": "agent.message_chunk", "seq": 1, "ts": 10, "content": map[string]any{"text": "hello"}},
				ok:      true,
				summary: "hello",
			},
			{
				name:    "thought chunk",
				event:   map[string]any{"event": "agent.thought_chunk", "seq": 2, "content": map[string]any{"text": "pondering"}},
				ok:      true,
				summary: "pondering",
			},
			{
				name:       "tool call",
				event:      map[string]any{"event": "tool.call", "seq": 3, "toolCallId": "t1", "title": "bash", "kind": "bash", "status": "pending"},
				ok:         true,
				summary:    "bash bash",
				toolCallID: "t1",
				status:     "pending",
			},
			{
				name:       "tool call update",
				event:      map[string]any{"event": "tool.call_update", "seq": 4, "toolCallId": "t1", "status": "completed"},
				ok:         true,
				summary:    "t1 completed",
				toolCallID: "t1",
				status:     "completed",
			},
			{
				name:    "permission request",
				event:   map[string]any{"event": "permission.request", "seq": 5, "question": "Run this command?", "tool": "bash"},
				ok:      true,
				summary: "Run this command? bash",
			},
			{
				name:    "agent status",
				event:   map[string]any{"event": "agent.status", "seq": 6, "phase": "working"},
				ok:      true,
				summary: "working",
			},
			{
				name:    "session end",
				event:   map[string]any{"event": "session.end", "seq": 7, "stop_reason": "end_turn"},
				ok:      true,
				summary: "end_turn",
			},
			{
				name:  "session end without reason",
				event: map[string]any{"event": "session.end", "seq": 8},
				ok:    true,
			},
			{
				name:  "unknown event",
				event: map[string]any{"event": "custom.thing", "seq": 9},
				ok:    false,
			},
			{
				name:        "capped chunk",
				event:       map[string]any{"event": "agent.message_chunk", "seq": 10, "content": map[string]any{"text": longText}},
				ok:          true,
				summaryLong: true,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, ok := Summarize(tt.event)
				if ok != tt.ok {
					t.Fatalf("ok = %v, want %v", ok, tt.ok)
				}
				if !ok {
					return
				}
				if tt.summaryLong {
					if len(got.Summary) > maxEventSummaryBytes || !utf8.ValidString(got.Summary) {
						t.Fatalf("summary len=%d valid=%v", len(got.Summary), utf8.ValidString(got.Summary))
					}
					return
				}
				if got.Summary != tt.summary || got.ToolCallID != tt.toolCallID || got.Status != tt.status {
					t.Fatalf("Summarize = %+v, want summary=%q id=%q status=%q", got, tt.summary, tt.toolCallID, tt.status)
				}
				if got.Seq != int64Field(tt.event, "seq") || got.Event != stringField(tt.event, "event") {
					t.Fatalf("envelope = %+v", got)
				}
			})
		}
	})

	t.Run("dedupe and paging", func(t *testing.T) {
		ctx := context.Background()
		dir := shortSocketsDir(t)
		fs := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "events-session"))
		fs.SetRows(runRow("rt_1", "status", "running"))
		raw := []map[string]any{
			{"event": "agent.message_chunk", "seq": 1, "content": map[string]any{"text": "hello"}},
			{"event": "avenor.message.delta", "seq": 2, "text": "hello"},
			{"event": "tool.call", "seq": 3, "toolCallId": "t1", "title": "bash", "kind": "bash", "status": "pending"},
			{"event": "avenor.tool.start", "seq": 4, "toolCallId": "t1", "title": "bash", "kind": "bash", "status": "pending"},
			{"event": "tool.call_update", "seq": 5, "toolCallId": "t1", "status": "completed"},
			{"event": "avenor.tool.end", "seq": 6, "toolCallId": "t1", "status": "completed"},
			{"event": "agent.thought_chunk", "seq": 7, "content": map[string]any{"text": "thinking"}},
			{"event": "avenor.message.update", "seq": 8, "assistantMessageEvent": map[string]any{"type": "thinking_delta", "delta": "thinking"}},
			{"event": "avenor.message.delta", "seq": 9, "text": "independent"},
			{"event": "avenor.tool.end", "seq": 10, "toolCallId": "t9", "status": "completed"},
			{"event": "permission.request", "seq": 11, "question": "Allow?", "tool": "bash"},
			{"event": "session.end", "seq": 12, "stop_reason": "end_turn"},
		}
		fs.SetHistory("rt_1", raw, 12)

		page, err := RunEvents(ctx, dir, "events-session", "rt_1", 0, 50)
		if err != nil {
			t.Fatalf("RunEvents: %v", err)
		}
		if page.LatestSeq != 12 || page.HasMore {
			t.Fatalf("page = latest %d has_more %v", page.LatestSeq, page.HasMore)
		}
		var seqs []int64
		for _, ev := range page.Events {
			seqs = append(seqs, ev.Seq)
		}
		want := []int64{1, 3, 5, 7, 9, 10, 11, 12}
		if !reflect.DeepEqual(seqs, want) {
			t.Fatalf("kept seqs = %v, want %v", seqs, want)
		}

		page, err = RunEvents(ctx, dir, "events-session", "rt_1", 10, 1)
		if err != nil {
			t.Fatalf("RunEvents incremental: %v", err)
		}
		if len(page.Events) != 1 || page.Events[0].Seq != 11 || !page.HasMore {
			t.Fatalf("incremental page = %+v", page)
		}

		if _, err := RunEvents(ctx, dir, "events-session", "unknown-rt", 0, 10); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown runtime err = %v, want ErrNotFound", err)
		}
		if _, err := RunEvents(ctx, dir, "no-supervisor", "rt_1", 0, 10); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing supervisor err = %v, want ErrNotFound", err)
		}
	})

	t.Run("nested runtime", func(t *testing.T) {
		ctx := context.Background()
		dir := shortSocketsDir(t)
		root := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "root-session"))
		child := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "nested-session"))
		root.SetRows(runRow("rt_parent", "backend", "poo", "session_id", "nested-session"))
		child.SetRows(runRow("rt_nested", "status", "ended"))
		child.SetHistory("rt_nested", []map[string]any{
			{"event": "agent.status", "seq": 1, "phase": "done"},
		}, 1)
		child.SetResult("rt_nested", map[string]any{"final_output": "nested answer", "sentinel_file": "/secret"})

		page, err := RunEvents(ctx, dir, "root-session", "rt_nested", 0, 10)
		if err != nil {
			t.Fatalf("RunEvents nested: %v", err)
		}
		if len(page.Events) != 1 || page.Events[0].Summary != "done" {
			t.Fatalf("nested page = %+v", page)
		}
		result, err := RunResult(ctx, dir, "root-session", "rt_nested")
		if err != nil {
			t.Fatalf("RunResult nested: %v", err)
		}
		if result.Status != "ended" || result.FinalOutput != "nested answer" || result.Truncated {
			t.Fatalf("nested result = %+v", result)
		}
	})

	t.Run("result cap", func(t *testing.T) {
		ctx := context.Background()
		dir := shortSocketsDir(t)
		fs := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "result-session"))
		fs.SetRows(runRow("rt_big", "status", "ended"))
		fs.SetResult("rt_big", map[string]any{
			"final_output":  strings.Repeat("x", maxFinalOutputBytes+100),
			"sentinel_file": "/secret/sentinel.env",
		})

		result, err := RunResult(ctx, dir, "result-session", "rt_big")
		if err != nil {
			t.Fatalf("RunResult: %v", err)
		}
		if len(result.FinalOutput) != maxFinalOutputBytes || !result.Truncated {
			t.Fatalf("final_output len=%d truncated=%v", len(result.FinalOutput), result.Truncated)
		}
	})
}
