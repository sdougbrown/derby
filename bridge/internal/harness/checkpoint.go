package harness

import "strings"

// Streaming text is an append-only sequence between flushes. Checkpoints
// reference the preceding bytes rather than duplicating them every 64 rows.
type textPrefix struct {
	Assistant int `json:"assistant,omitempty"`
	Thinking  int `json:"thinking,omitempty"`
}

func (b *Batch) compact(previous State) {
	if b.State == nil {
		return
	}
	state := *b.State
	checkpoint := b.B%64 == 0 || eventsOrHistorySettled(b.Ev, b.Hist)
	if r, p := state.Run, previous.Run; !checkpoint && r != nil && p != nil && r.RunID == p.RunID {
		delta := *r
		delta.Tools = nil
		for k, v := range r.Tools {
			if old, ok := p.Tools[k]; !ok || old != v {
				if delta.Tools == nil {
					delta.Tools = make(map[string]ToolState)
				}
				delta.Tools[k] = v
			}
		}
		state.Run = &delta
	} else {
		state = cloneState(state)
	}
	if r, p := state.Run, previous.Run; r != nil && p != nil && r.RunID == p.RunID {
		prefix := textPrefix{}
		if strings.HasPrefix(r.AssistantText, p.AssistantText) {
			prefix.Assistant = len(p.AssistantText)
			r.AssistantText = strings.Clone(r.AssistantText[prefix.Assistant:])
		}
		if strings.HasPrefix(r.ThinkingText, p.ThinkingText) {
			prefix.Thinking = len(p.ThinkingText)
			r.ThinkingText = strings.Clone(r.ThinkingText[prefix.Thinking:])
		}
		if prefix != (textPrefix{}) {
			b.Prefix = &prefix
		}
	}
	if checkpoint {
		b.State = &state
	} else {
		b.State = nil
		b.Delta = &state
	}
}

func restoreState(batches []Batch) State {
	start := len(batches) - 1
	for start > 0 && batches[start].State == nil {
		start--
	}
	if start < 0 {
		return State{}
	}
	var state State
	// Resolve a checkpoint's text references directly from journal fragments.
	var text, thinking strings.Builder
	if prefix := batches[start].Prefix; prefix != nil {
		first := start
		for first > 0 && (batches[first].Prefix != nil || batches[first].reducer() == nil) {
			first--
		}
		for _, b := range batches[first:start] {
			appendText(&text, &thinking, b)
		}
	}
	for _, b := range batches[start:] {
		next := b.reducer()
		if next == nil {
			continue
		}
		prev := state.Run
		state = cloneState(*next)
		appendText(&text, &thinking, b)
		if r := state.Run; r != nil {
			r.AssistantText = text.String()
			r.ThinkingText = thinking.String()
			if b.Delta != nil && prev != nil && prev.RunID == r.RunID && prev.Tools != nil {
				changes := r.Tools
				r.Tools = prev.Tools
				for k, v := range changes {
					r.Tools[k] = v
				}
			}
		}
	}
	return state
}

func (b Batch) reducer() *State {
	if b.State != nil {
		return b.State
	}
	return b.Delta
}

func appendText(text, thinking *strings.Builder, b Batch) {
	state := b.reducer()
	if state == nil {
		return
	}
	if b.Prefix == nil || b.Prefix.Assistant == 0 {
		text.Reset()
	}
	if b.Prefix == nil || b.Prefix.Thinking == 0 {
		thinking.Reset()
	}
	if state.Run != nil {
		text.WriteString(state.Run.AssistantText)
		thinking.WriteString(state.Run.ThinkingText)
	}
}
