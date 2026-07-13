package events

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const (
	SchemaVersion        = "derby.event.v1"
	terminalReserveBytes = 16 << 10
)

var ErrJournalLimit = errors.New("event journal size limit exceeded")

type EventType string

const (
	EventTypeJobSnapshot       EventType = "job.snapshot"
	EventTypeJobState          EventType = "job.state"
	EventTypeAnswerStart       EventType = "answer.start"
	EventTypeAnswerDelta       EventType = "answer.delta"
	EventTypeAnswerEnd         EventType = "answer.end"
	EventTypeReasoningStart    EventType = "reasoning_summary.start"
	EventTypeReasoningDelta    EventType = "reasoning_summary.delta"
	EventTypeReasoningEnd      EventType = "reasoning_summary.end"
	EventTypeToolStart         EventType = "tool.start"
	EventTypeToolUpdate        EventType = "tool.update"
	EventTypeToolEnd           EventType = "tool.end"
	EventTypeApprovalRequested EventType = "approval.requested"
	EventTypeApprovalResolved  EventType = "approval.resolved"
	EventTypeArtifactCreated   EventType = "artifact.created"
	EventTypeUICreated         EventType = "ui_block.created"
)

var validEventTypes = map[EventType]struct{}{
	EventTypeJobSnapshot: {}, EventTypeJobState: {}, EventTypeAnswerStart: {}, EventTypeAnswerDelta: {}, EventTypeAnswerEnd: {},
	EventTypeReasoningStart: {}, EventTypeReasoningDelta: {}, EventTypeReasoningEnd: {}, EventTypeToolStart: {}, EventTypeToolUpdate: {},
	EventTypeToolEnd: {}, EventTypeApprovalRequested: {}, EventTypeApprovalResolved: {}, EventTypeArtifactCreated: {}, EventTypeUICreated: {},
}

// Envelope is the exact frozen Derby event envelope. Raw Avenor records never
// use this type and are never copied into Payload.
type Envelope struct {
	SchemaVersion string          `json:"schema_version"`
	StreamID      string          `json:"stream_id"`
	EventID       int64           `json:"event_id"`
	JobID         string          `json:"job_id"`
	Type          EventType       `json:"type"`
	OccurredAt    string          `json:"occurred_at"`
	Payload       json.RawMessage `json:"payload"`
}

func (e Envelope) Validate() error {
	if e.SchemaVersion != SchemaVersion {
		return domain.ValidationError{Field: "schema_version", Code: "invalid_value", Message: e.SchemaVersion}
	}
	if err := domain.ValidatePrefixedID("stream_id", e.StreamID, "str"); err != nil {
		return err
	}
	if e.EventID < 1 {
		return domain.ValidationError{Field: "event_id", Code: "invalid_value", Message: "must be positive"}
	}
	if err := domain.ValidatePrefixedID("job_id", e.JobID, "job"); err != nil {
		return err
	}
	if _, ok := validEventTypes[e.Type]; !ok {
		return domain.ValidationError{Field: "type", Code: "invalid_enum", Message: string(e.Type)}
	}
	if err := domain.ValidateTimestamp("occurred_at", e.OccurredAt); err != nil {
		return err
	}
	var object map[string]json.RawMessage
	if len(e.Payload) == 0 || json.Unmarshal(e.Payload, &object) != nil || object == nil {
		return domain.ValidationError{Field: "payload", Code: "invalid_json", Message: "must be a JSON object"}
	}
	return nil
}

type JobStatePayload struct {
	State         jobs.State  `json:"state"`
	PreviousState *jobs.State `json:"previous_state,omitempty"`
	ReasonCode    string      `json:"reason_code,omitempty"`
	Message       string      `json:"message,omitempty"`
}

type AnswerStartPayload struct {
	MessageID string `json:"message_id"`
	MIMEType  string `json:"mime_type,omitempty"`
}
type AnswerDeltaPayload struct {
	MessageID string `json:"message_id"`
	Delta     string `json:"delta"`
}
type AnswerEndPayload struct {
	MessageID    string `json:"message_id"`
	TextSHA256   string `json:"text_sha256"`
	FinishReason string `json:"finish_reason"`
}

func (p JobStatePayload) Validate() error {
	if err := p.State.Validate("state"); err != nil {
		return err
	}
	if p.PreviousState != nil {
		if err := p.PreviousState.Validate("previous_state"); err != nil {
			return err
		}
	}
	if len(p.ReasonCode) > 128 || len(p.Message) > 8192 {
		return domain.ValidationError{Field: "payload", Code: "invalid_value", Message: "state detail exceeds limit"}
	}
	return nil
}
func (p AnswerStartPayload) Validate() error {
	if err := domain.ValidatePrefixedID("message_id", p.MessageID, "msg"); err != nil {
		return err
	}
	if p.MIMEType != "" && p.MIMEType != "text/markdown" {
		return domain.ValidationError{Field: "mime_type", Code: "invalid_value", Message: p.MIMEType}
	}
	return nil
}
func (p AnswerDeltaPayload) Validate() error {
	if err := domain.ValidatePrefixedID("message_id", p.MessageID, "msg"); err != nil {
		return err
	}
	if !utf8.ValidString(p.Delta) || utf8.RuneCountInString(p.Delta) > 32768 {
		return domain.ValidationError{Field: "delta", Code: "invalid_value", Message: "must be valid UTF-8 with at most 32768 characters"}
	}
	return nil
}
func (p AnswerEndPayload) Validate() error {
	if err := domain.ValidatePrefixedID("message_id", p.MessageID, "msg"); err != nil {
		return err
	}
	if err := domain.ValidateHex64("text_sha256", p.TextSHA256); err != nil {
		return err
	}
	switch p.FinishReason {
	case "end_turn", "cancelled", "failed", "timeout", "recovered":
		return nil
	}
	return domain.ValidationError{Field: "finish_reason", Code: "invalid_enum", Message: p.FinishReason}
}

// Journal durably appends bounded, schema-valid Derby events. OpenJournal
// repairs only an interrupted partial final record and fails on interior
// corruption; subsequent records are appended and fsynced without rewriting
// retained history.
type Journal struct {
	mu       sync.Mutex
	path     string
	streamID string
	jobID    string
	maxBytes int64
	now      func() time.Time
	nextID   int64
}

func OpenJournal(path, streamID, jobID string, maxBytes int, now func() time.Time) (*Journal, error) {
	if err := domain.ValidatePrefixedID("stream_id", streamID, "str"); err != nil {
		return nil, err
	}
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		return nil, err
	}
	if maxBytes < 1 {
		return nil, fmt.Errorf("max journal bytes must be positive")
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	loaded, err := store.RecoverNDJSON[Envelope](path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	next := int64(1)
	for i, event := range loaded.Records {
		if err := event.Validate(); err != nil {
			return nil, fmt.Errorf("journal event %d: %w", i+1, err)
		}
		if event.StreamID != streamID || event.JobID != jobID || event.EventID != int64(i+1) {
			return nil, fmt.Errorf("journal identity or sequence mismatch at event %d", i+1)
		}
		next++
	}
	return &Journal{path: path, streamID: streamID, jobID: jobID, maxBytes: int64(maxBytes), now: now, nextID: next}, nil
}

func (j *Journal) appendEvent(eventType EventType, payload any) (Envelope, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	encoded, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, err
	}
	event := Envelope{SchemaVersion: SchemaVersion, StreamID: j.streamID, EventID: j.nextID, JobID: j.jobID, Type: eventType, OccurredAt: j.now().Format(time.RFC3339), Payload: encoded}
	if err := event.Validate(); err != nil {
		return Envelope{}, err
	}
	line, err := json.Marshal(event)
	if err != nil {
		return Envelope{}, err
	}
	var current int64
	if info, statErr := os.Stat(j.path); statErr == nil {
		current = info.Size()
	} else if !os.IsNotExist(statErr) {
		return Envelope{}, statErr
	}
	limit := j.maxBytes
	// Keep room for answer.end and the authoritative terminal state. Without
	// this reserve, a noisy answer could consume the journal and make its own
	// failure/completion boundary impossible to record.
	if eventType == EventTypeAnswerStart || eventType == EventTypeAnswerDelta {
		limit -= terminalReserveBytes
	}
	if limit < 0 || current+int64(len(line))+1 > limit {
		return Envelope{}, ErrJournalLimit
	}
	if err := store.AppendValidatedNDJSON(j.path, event); err != nil {
		return Envelope{}, err
	}
	j.nextID++
	return event, nil
}

func (j *Journal) AppendState(state jobs.State, previous *jobs.State, reasonCode, message string) (Envelope, error) {
	payload := JobStatePayload{State: state, PreviousState: previous, ReasonCode: reasonCode, Message: message}
	if err := payload.Validate(); err != nil {
		return Envelope{}, err
	}
	return j.appendEvent(EventTypeJobState, payload)
}
func (j *Journal) AppendAnswerStart(messageID string) (Envelope, error) {
	payload := AnswerStartPayload{MessageID: messageID, MIMEType: "text/markdown"}
	if err := payload.Validate(); err != nil {
		return Envelope{}, err
	}
	return j.appendEvent(EventTypeAnswerStart, payload)
}
func (j *Journal) AppendAnswerDelta(messageID, delta string) (Envelope, error) {
	payload := AnswerDeltaPayload{MessageID: messageID, Delta: delta}
	if err := payload.Validate(); err != nil {
		return Envelope{}, err
	}
	return j.appendEvent(EventTypeAnswerDelta, payload)
}
func (j *Journal) AppendAnswerEnd(messageID, text, finishReason string) (Envelope, error) {
	sum := sha256.Sum256([]byte(text))
	payload := AnswerEndPayload{MessageID: messageID, TextSHA256: hex.EncodeToString(sum[:]), FinishReason: finishReason}
	if err := payload.Validate(); err != nil {
		return Envelope{}, err
	}
	return j.appendEvent(EventTypeAnswerEnd, payload)
}

// BoundedText accumulates UTF-8 output without ever exceeding its byte limit.
// Once truncated it ignores further input and exposes an explicit marker.
const boundedTextMarker = "\n\n[truncated]"

type BoundedText struct {
	limit     int
	value     []byte
	truncated bool
}

func NewBoundedText(limit int) *BoundedText {
	contentLimit := limit - len(boundedTextMarker)
	if contentLimit < 0 {
		contentLimit = 0
	}
	return &BoundedText{limit: contentLimit}
}
func (b *BoundedText) Append(value string) string {
	if b.truncated || value == "" {
		return ""
	}
	remaining := b.limit - len(b.value)
	if remaining <= 0 {
		b.truncated = true
		return boundedTextMarker
	}
	accepted := value
	if len(accepted) > remaining {
		accepted = accepted[:remaining]
		for !utf8.ValidString(accepted) {
			accepted = accepted[:len(accepted)-1]
		}
		b.truncated = true
	}
	b.value = append(b.value, accepted...)
	if b.truncated {
		return accepted + boundedTextMarker
	}
	return accepted
}
func (b *BoundedText) String() string {
	if b.truncated {
		return string(b.value) + boundedTextMarker
	}
	return string(b.value)
}
func (b *BoundedText) Truncated() bool { return b.truncated }
