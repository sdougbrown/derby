// Package harness holds the on-disk session journal and the pure Avenor
// event translator. It has no poo or Avenor runtime dependencies.
package harness

import "time"

// Clock is an injected wall clock for tests.
type Clock func() time.Time

// Event is one poo event synthesized from an Avenor session.
type Event struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id"`
	Seq       int64  `json:"seq"`
	At        string `json:"at"`

	Attempt         *int64        `json:"attempt,omitempty"`
	Kind            *string       `json:"kind,omitempty"`
	MessageID       *string       `json:"message_id,omitempty"`
	Text            *string       `json:"text,omitempty"`
	Trigger         *string       `json:"trigger,omitempty"`
	PromptHash      *string       `json:"prompt_hash,omitempty"`
	SubmissionID    *string       `json:"submission_id,omitempty"`
	Turn            *int64        `json:"turn,omitempty"`
	Handle          *string       `json:"handle,omitempty"`
	Tool            *string       `json:"tool,omitempty"`
	Summary         *string       `json:"summary,omitempty"`
	Arguments       *string       `json:"arguments,omitempty"`
	Outcome         *string       `json:"outcome,omitempty"`
	ElidedChars     *int64        `json:"elided_chars,omitempty"`
	Request         *int64        `json:"request,omitempty"`
	InputTokens     *int64        `json:"input_tokens,omitempty"`
	OutputTokens    *int64        `json:"output_tokens,omitempty"`
	CacheReadTokens *int64        `json:"cache_read_tokens,omitempty"`
	Reason          *string       `json:"reason,omitempty"`
	Detail          *SettleDetail `json:"detail,omitempty"`
	AskID           *string       `json:"ask_id,omitempty"`
	Class           *string       `json:"class,omitempty"`
	AnsweredBy      *string       `json:"answered_by,omitempty"`
	Provenance      *string       `json:"provenance,omitempty"`
	Decision        *string       `json:"decision,omitempty"`
	Message         *string       `json:"message,omitempty"`
	Parent          *string       `json:"parent,omitempty"`
	Backgroundable  *bool         `json:"backgroundable,omitempty"`
}

// SettleDetail is the run.settled detail object.
type SettleDetail struct {
	Source string  `json:"source"`
	Text   *string `json:"text,omitempty"`
}

// HistoryItem is one poo history row.
type HistoryItem struct {
	Type        string  `json:"type"`
	Seq         int64   `json:"seq"`
	RunID       *string `json:"run_id,omitempty"`
	Role        *string `json:"role,omitempty"`
	Text        *string `json:"text,omitempty"`
	Thinking    *string `json:"thinking,omitempty"`
	Handle      *string `json:"handle,omitempty"`
	Tool        *string `json:"tool,omitempty"`
	Summary     *string `json:"summary,omitempty"`
	Outcome     *string `json:"outcome,omitempty"`
	AskID       *string `json:"ask_id,omitempty"`
	Decision    *string `json:"decision,omitempty"`
	Reason      *string `json:"reason,omitempty"`
	ElidedChars *int64  `json:"elided_chars,omitempty"`
	Turn        *int64  `json:"turn,omitempty"`
	Origin      *string `json:"origin,omitempty"`
	At          *string `json:"at,omitempty"`
	Parent      *string `json:"parent,omitempty"`
}

// State is the reducer snapshot persisted with each journal batch.
type State struct {
	SessionID      string    `json:"session_id,omitempty"`
	NextSeq        int64     `json:"next_seq,omitempty"`
	NextHistorySeq int64     `json:"next_history_seq,omitempty"`
	NextAskSeq     int64     `json:"next_ask_seq,omitempty"`
	LastAt         string    `json:"last_at,omitempty"`
	Closed         bool      `json:"closed,omitempty"`
	Run            *RunState `json:"run,omitempty"`
}

// RunState is the open run tracked by the reducer.
type RunState struct {
	RunID         string               `json:"run_id"`
	SubmissionID  string               `json:"submission_id,omitempty"`
	Turn          int64                `json:"turn,omitempty"`
	AssistantText string               `json:"assistant_text,omitempty"`
	ThinkingText  string               `json:"thinking_text,omitempty"`
	NextMessage   int64                `json:"next_message,omitempty"`
	MessageID     string               `json:"message_id,omitempty"`
	MessageKind   string               `json:"message_kind,omitempty"`
	Tools         map[string]ToolState `json:"tools,omitempty"`
}

// ToolState remembers a tool call so updates can omit the name and title.
type ToolState struct {
	Tool string `json:"tool,omitempty"`
	Done bool   `json:"done,omitempty"`
}

func cloneState(state State) State {
	if state.Run != nil {
		run := cloneRun(*state.Run)
		state.Run = &run
	}
	return state
}

func cloneRun(run RunState) RunState {
	if run.Tools != nil {
		tools := make(map[string]ToolState, len(run.Tools))
		for handle, tool := range run.Tools {
			tools[handle] = tool
		}
		run.Tools = tools
	}
	return run
}
