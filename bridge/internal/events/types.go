package events

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const (
	SchemaVersion           = "derby.event.v1"
	terminalReserveBytes    = 16 << 10
	compactTargetBytes      = 5 << 20
	maxSnapshotPayloadBytes = 4 << 20
	maxAnswerBytes          = 1 << 20
	maxReasoningBytes       = 256 << 10
)

var (
	ErrJournalLimit    = errors.New("event journal size limit exceeded")
	ErrMalformedCursor = errors.New("malformed event cursor")
	journalPathLocks   = struct {
		sync.Mutex
		entries map[string]*journalPathLockEntry
	}{entries: make(map[string]*journalPathLockEntry)}
)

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

type journalPathLockEntry struct {
	mu   sync.Mutex
	refs int
}

type EventCursor struct {
	StreamID string
	EventID  int64
}

func (c EventCursor) String() string {
	if c.StreamID == "" || c.EventID < 1 {
		return ""
	}
	return fmt.Sprintf("%s:%d", c.StreamID, c.EventID)
}

func ParseCursor(value string) (EventCursor, error) {
	if value == "" || value != strings.TrimSpace(value) {
		return EventCursor{}, ErrMalformedCursor
	}
	streamID, rawID, ok := strings.Cut(value, ":")
	if !ok {
		return EventCursor{}, ErrMalformedCursor
	}
	cursor := EventCursor{StreamID: streamID}
	if err := domain.ValidatePrefixedID("stream_id", cursor.StreamID, "str"); err != nil {
		return EventCursor{}, ErrMalformedCursor
	}
	if rawID == "" || rawID[0] < '1' || rawID[0] > '9' {
		return EventCursor{}, ErrMalformedCursor
	}
	for i := 1; i < len(rawID); i++ {
		if rawID[i] < '0' || rawID[i] > '9' {
			return EventCursor{}, ErrMalformedCursor
		}
	}
	eventID, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || eventID < 1 {
		return EventCursor{}, ErrMalformedCursor
	}
	cursor.EventID = eventID
	return cursor, nil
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

func (e *Envelope) UnmarshalJSON(data []byte) error {
	type envelopeAlias Envelope
	var decoded envelopeAlias
	if err := decodeStrictJSON(data, &decoded); err != nil {
		return err
	}
	*e = Envelope(decoded)
	return nil
}

func (e Envelope) Cursor() EventCursor {
	return EventCursor{StreamID: e.StreamID, EventID: e.EventID}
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
	if hasForbiddenReasoningKeys(object) {
		return domain.ValidationError{Field: "payload", Code: "invalid_value", Message: "hidden reasoning is forbidden"}
	}
	return validatePayload(e.Type, e.Payload)
}

type AttachmentRef struct {
	UploadID  string `json:"upload_id"`
	Filename  string `json:"filename"`
	MediaType string `json:"media_type"`
	SizeBytes int64  `json:"size_bytes"`
}

func (a AttachmentRef) Validate() error {
	if err := domain.ValidatePrefixedID("upload_id", a.UploadID, "upl"); err != nil {
		return err
	}
	if err := validateUTF8Bytes("filename", a.Filename, 255, true); err != nil {
		return err
	}
	if err := domain.ValidateMediaType("media_type", a.MediaType); err != nil {
		return err
	}
	if a.SizeBytes < 0 || a.SizeBytes > 26214400 {
		return domain.ValidationError{Field: "size_bytes", Code: "invalid_value", Message: "attachment size exceeds limit"}
	}
	return nil
}

type JobSnapshotJob struct {
	ID                   string                      `json:"id"`
	ConversationID       string                      `json:"conversation_id"`
	State                jobs.State                  `json:"state"`
	CreatedAt            string                      `json:"created_at"`
	UpdatedAt            string                      `json:"updated_at"`
	StartedAt            string                      `json:"started_at,omitempty"`
	EndedAt              string                      `json:"ended_at,omitempty"`
	FailureCode          string                      `json:"failure_code,omitempty"`
	RetryOf              *string                     `json:"retry_of,omitempty"`
	ResolvedRunConfig    runconfig.ResolvedRunConfig `json:"resolved_run_config"`
	AnswerText           string                      `json:"answer_text,omitempty"`
	ReasoningSummaryText string                      `json:"reasoning_summary_text,omitempty"`
	Prompt               string                      `json:"prompt,omitempty"`
	Attachments          []AttachmentRef             `json:"attachments,omitempty"`
	ActiveTool           string                      `json:"active_tool,omitempty"`
}

type JobSnapshotPayload struct {
	ConversationID string         `json:"conversation_id"`
	Job            JobSnapshotJob `json:"job"`
}

func (p JobSnapshotPayload) MarshalJSON() ([]byte, error) {
	type snapshotAlias JobSnapshotPayload
	encoded, err := json.Marshal(snapshotAlias(p))
	if err != nil {
		return nil, err
	}
	var object map[string]any
	if err := json.Unmarshal(encoded, &object); err != nil {
		return nil, err
	}
	job, _ := object["job"].(map[string]any)
	resolved, _ := job["resolved_run_config"].(map[string]any)
	for _, key := range []string{"backend_instance_id", "agent_profile", "model", "reasoning_level", "project_id", "project_root_hash"} {
		if resolved[key] == nil {
			delete(resolved, key)
		}
	}
	return json.Marshal(object)
}

func (p JobSnapshotPayload) Validate() error {
	if err := domain.ValidatePrefixedID("conversation_id", p.ConversationID, "conv"); err != nil {
		return err
	}
	if err := p.Job.Validate(); err != nil {
		return err
	}
	if p.Job.ConversationID != p.ConversationID {
		return domain.ValidationError{Field: "job.conversation_id", Code: "invalid_value", Message: "must match payload conversation_id"}
	}
	return nil
}

func (j JobSnapshotJob) Validate() error {
	if err := domain.ValidatePrefixedID("id", j.ID, "job"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("conversation_id", j.ConversationID, "conv"); err != nil {
		return err
	}
	if err := j.State.Validate("state"); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("created_at", j.CreatedAt); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("updated_at", j.UpdatedAt); err != nil {
		return err
	}
	if j.StartedAt != "" {
		if err := domain.ValidateTimestamp("started_at", j.StartedAt); err != nil {
			return err
		}
	}
	if j.EndedAt != "" {
		if err := domain.ValidateTimestamp("ended_at", j.EndedAt); err != nil {
			return err
		}
	}
	if j.RetryOf != nil {
		if err := domain.ValidatePrefixedID("retry_of", *j.RetryOf, "job"); err != nil {
			return err
		}
	}
	if err := validateUTF8Bytes("failure_code", j.FailureCode, 128, false); err != nil {
		return err
	}
	if err := j.ResolvedRunConfig.Validate(); err != nil {
		return err
	}
	if err := validateUTF8Bytes("answer_text", j.AnswerText, maxAnswerBytes, false); err != nil {
		return err
	}
	if err := validateUTF8Bytes("reasoning_summary_text", j.ReasoningSummaryText, maxReasoningBytes, false); err != nil {
		return err
	}
	if err := validateUTF8Bytes("prompt", j.Prompt, maxAnswerBytes, false); err != nil {
		return err
	}
	if len(j.Attachments) > 10 {
		return domain.ValidationError{Field: "attachments", Code: "invalid_value", Message: "attachment count exceeds limit"}
	}
	for i, attachment := range j.Attachments {
		if err := attachment.Validate(); err != nil {
			return domain.ValidationError{Field: fmt.Sprintf("attachments[%d]", i), Code: "invalid_value", Message: err.Error()}
		}
	}
	if err := validateUTF8Bytes("active_tool", j.ActiveTool, 256, false); err != nil {
		return err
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

func validatePayload(eventType EventType, payload json.RawMessage) error {
	return validateFrozenPayload(eventType, payload)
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

type CompactionResult struct {
	StreamID     string
	SnapshotOnly bool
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
	var journal *Journal
	err := withJournalPathLock(path, func() error {
		loaded, err := store.RecoverNDJSON[Envelope](path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		next := int64(1)
		currentStream := streamID
		for i, event := range loaded.Records {
			if err := event.Validate(); err != nil {
				return fmt.Errorf("journal event %d: %w", i+1, err)
			}
			if i == 0 {
				currentStream = event.StreamID
			}
			if event.StreamID != currentStream || event.JobID != jobID || event.EventID != int64(i+1) {
				return fmt.Errorf("journal identity or sequence mismatch at event %d", i+1)
			}
			next++
		}
		journal = &Journal{path: path, streamID: currentStream, jobID: jobID, maxBytes: int64(maxBytes), now: now, nextID: next}
		return nil
	})
	return journal, err
}

func (j *Journal) StreamID() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.streamID
}

func (j *Journal) NextEventID() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.nextID
}

func (j *Journal) Load() ([]Envelope, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var records []Envelope
	err := withJournalPathLock(j.path, func() error {
		if err := j.refreshLocked(); err != nil {
			return err
		}
		var err error
		records, err = j.loadRecordsLocked()
		return err
	})
	return records, err
}

func (j *Journal) Replay(cursor *EventCursor) ([]Envelope, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var replay []Envelope
	matched := false
	err := withJournalPathLock(j.path, func() error {
		if err := j.refreshLocked(); err != nil {
			return err
		}
		records, err := j.loadRecordsLocked()
		if err != nil || len(records) == 0 {
			replay = records
			return err
		}
		if cursor != nil {
			for i := range records {
				if records[i].StreamID == cursor.StreamID && records[i].EventID == cursor.EventID {
					if start := latestSnapshotAtOrBefore(records, i); start >= 0 {
						replay = cloneEnvelopes(records[start:])
						matched = true
						return nil
					}
					break
				}
			}
		}
		start := latestSnapshotAtOrBefore(records, len(records)-1)
		if start < 0 {
			start = 0
		}
		replay = cloneEnvelopes(records[start:])
		return nil
	})
	return replay, matched, err
}

func (j *Journal) Append(eventType EventType, payload any) (Envelope, error) {
	return j.appendValidated(eventType, payload)
}

func (j *Journal) AppendSnapshot(snapshot JobSnapshotPayload) (Envelope, error) {
	if err := snapshot.Validate(); err != nil {
		return Envelope{}, err
	}
	return j.appendValidated(EventTypeJobSnapshot, snapshot)
}

func (j *Journal) AppendState(state jobs.State, previous *jobs.State, reasonCode, message string) (Envelope, error) {
	payload := JobStatePayload{State: state, PreviousState: previous, ReasonCode: reasonCode, Message: message}
	if err := payload.Validate(); err != nil {
		return Envelope{}, err
	}
	return j.appendValidated(EventTypeJobState, payload)
}

func (j *Journal) AppendAnswerStart(messageID string) (Envelope, error) {
	payload := AnswerStartPayload{MessageID: messageID, MIMEType: "text/markdown"}
	if err := payload.Validate(); err != nil {
		return Envelope{}, err
	}
	return j.appendValidated(EventTypeAnswerStart, payload)
}

func (j *Journal) AppendAnswerDelta(messageID, delta string) (Envelope, error) {
	payload := AnswerDeltaPayload{MessageID: messageID, Delta: delta}
	if err := payload.Validate(); err != nil {
		return Envelope{}, err
	}
	return j.appendValidated(EventTypeAnswerDelta, payload)
}

func (j *Journal) AppendAnswerEnd(messageID, text, finishReason string) (Envelope, error) {
	sum := sha256.Sum256([]byte(text))
	payload := AnswerEndPayload{MessageID: messageID, TextSHA256: hex.EncodeToString(sum[:]), FinishReason: finishReason}
	if err := payload.Validate(); err != nil {
		return Envelope{}, err
	}
	return j.appendValidated(EventTypeAnswerEnd, payload)
}

func (j *Journal) Compact(currentSnapshot JobSnapshotPayload) (CompactionResult, error) {
	if err := currentSnapshot.Validate(); err != nil {
		return CompactionResult{}, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	var result CompactionResult
	err := withJournalPathLock(j.path, func() error {
		if err := j.refreshLocked(); err != nil {
			return err
		}
		records, err := j.loadRecordsLocked()
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		targetBytes := int64(compactTargetBytes)
		if quarter := j.maxBytes / 4; quarter > 0 && quarter < targetBytes {
			targetBytes = quarter
		}
		current, err := j.newEnvelopeLocked(EventTypeJobSnapshot, currentSnapshot)
		if err != nil {
			return err
		}
		retained := []Envelope(nil)
		snapshotOnly := false
		for i := len(records) - 1; i >= 0; i-- {
			if records[i].Type != EventTypeJobSnapshot {
				continue
			}
			tail := records[i:]
			size, sizeErr := encodedRecordsSize(tail)
			if sizeErr != nil {
				return sizeErr
			}
			if size <= targetBytes {
				retained = cloneEnvelopes(tail)
				break
			}
		}
		if len(retained) == 0 {
			retained = []Envelope{current}
			snapshotOnly = true
		}
		streamID, err := randomStreamID()
		if err != nil {
			return err
		}
		rewritten := make([]Envelope, len(retained))
		for i := range retained {
			rewritten[i] = retained[i]
			rewritten[i].StreamID = streamID
			rewritten[i].EventID = int64(i + 1)
			if snapshotOnly {
				rewritten[i].OccurredAt = current.OccurredAt
				rewritten[i].Payload = current.Payload
			}
		}
		if err := safeWriteNDJSONAtomic(j.path, rewritten); err != nil {
			return err
		}
		j.streamID = streamID
		j.nextID = int64(len(rewritten) + 1)
		result = CompactionResult{StreamID: streamID, SnapshotOnly: snapshotOnly}
		return nil
	})
	return result, err
}

func (j *Journal) appendValidated(eventType EventType, payload any) (Envelope, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var event Envelope
	err := withJournalPathLock(j.path, func() error {
		if err := j.refreshLocked(); err != nil {
			return err
		}
		var err error
		event, err = j.newEnvelopeLocked(eventType, payload)
		if err != nil {
			return err
		}
		line, err := json.Marshal(event)
		if err != nil {
			return err
		}
		var current int64
		if info, statErr := os.Stat(j.path); statErr == nil {
			current = info.Size()
		} else if !os.IsNotExist(statErr) {
			return statErr
		}
		limit := j.maxBytes
		if eventType == EventTypeAnswerStart || eventType == EventTypeAnswerDelta {
			limit -= terminalReserveBytes
		}
		if limit < 0 || current+int64(len(line))+1 > limit {
			return ErrJournalLimit
		}
		if err := store.AppendValidatedNDJSON(j.path, event); err != nil {
			return err
		}
		j.nextID++
		return nil
	})
	return event, err
}

func (j *Journal) newEnvelopeLocked(eventType EventType, payload any) (Envelope, error) {
	var encoded []byte
	switch value := payload.(type) {
	case json.RawMessage:
		encoded = append([]byte(nil), value...)
	default:
		var err error
		encoded, err = json.Marshal(payload)
		if err != nil {
			return Envelope{}, err
		}
	}
	event := Envelope{SchemaVersion: SchemaVersion, StreamID: j.streamID, EventID: j.nextID, JobID: j.jobID, Type: eventType, OccurredAt: j.now().Format(time.RFC3339), Payload: encoded}
	if err := event.Validate(); err != nil {
		return Envelope{}, err
	}
	return event, nil
}

func (j *Journal) loadRecordsLocked() ([]Envelope, error) {
	loaded, err := store.ReadNDJSON[Envelope](j.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if loaded.Recovered {
		return nil, fmt.Errorf("%w: journal partial tail appeared after open", store.ErrNDJSONCorrupt)
	}
	for i := range loaded.Records {
		if err := loaded.Records[i].Validate(); err != nil {
			return nil, fmt.Errorf("journal event %d: %w", i+1, err)
		}
		if loaded.Records[i].StreamID != j.streamID || loaded.Records[i].JobID != j.jobID || loaded.Records[i].EventID != int64(i+1) {
			return nil, fmt.Errorf("journal identity or sequence mismatch at event %d", i+1)
		}
	}
	return loaded.Records, nil
}

func (j *Journal) refreshLocked() error {
	loaded, err := store.ReadNDJSON[Envelope](j.path)
	if os.IsNotExist(err) {
		j.nextID = 1
		return nil
	}
	if err != nil {
		return err
	}
	if loaded.Recovered {
		return fmt.Errorf("%w: journal partial tail appeared after open", store.ErrNDJSONCorrupt)
	}
	if len(loaded.Records) == 0 {
		j.nextID = 1
		return nil
	}
	j.streamID = loaded.Records[0].StreamID
	for i := range loaded.Records {
		if err := loaded.Records[i].Validate(); err != nil {
			return fmt.Errorf("journal event %d: %w", i+1, err)
		}
		if loaded.Records[i].StreamID != j.streamID || loaded.Records[i].JobID != j.jobID || loaded.Records[i].EventID != int64(i+1) {
			return fmt.Errorf("journal identity or sequence mismatch at event %d", i+1)
		}
	}
	j.nextID = int64(len(loaded.Records) + 1)
	return nil
}

func withJournalPathLock(path string, fn func() error) error {
	journalPathLocks.Lock()
	entry := journalPathLocks.entries[path]
	if entry == nil {
		entry = &journalPathLockEntry{}
		journalPathLocks.entries[path] = entry
	}
	entry.refs++
	journalPathLocks.Unlock()

	entry.mu.Lock()
	defer func() {
		entry.mu.Unlock()
		journalPathLocks.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(journalPathLocks.entries, path)
		}
		journalPathLocks.Unlock()
	}()
	return fn()
}

func latestSnapshotAtOrBefore(records []Envelope, index int) int {
	for i := index; i >= 0; i-- {
		if records[i].Type == EventTypeJobSnapshot {
			return i
		}
	}
	return -1
}

func cloneEnvelopes(records []Envelope) []Envelope {
	cloned := make([]Envelope, len(records))
	copy(cloned, records)
	return cloned
}

func encodedRecordsSize(records []Envelope) (int64, error) {
	var total int64
	for _, record := range records {
		line, err := json.Marshal(record)
		if err != nil {
			return 0, err
		}
		total += int64(len(line) + 1)
	}
	return total, nil
}

func randomStreamID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "str_" + hex.EncodeToString(buf), nil
}

func safeWriteNDJSONAtomic(path string, records []Envelope) error {
	var buf bytes.Buffer
	for _, record := range records {
		line, err := json.Marshal(record)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || !platform.OwnedByCurrentUser(dirInfo) {
		return fmt.Errorf("journal directory is unsafe")
	}
	if dirInfo.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) {
			return fmt.Errorf("journal path is unsafe")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	file, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	cleanup := func(result error) error {
		_ = file.Close()
		_ = os.Remove(tempPath)
		return result
	}
	if err := file.Chmod(0o600); err != nil {
		return cleanup(err)
	}
	if _, err := file.Write(buf.Bytes()); err != nil {
		return cleanup(err)
	}
	if err := file.Sync(); err != nil {
		return cleanup(err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return platform.SyncDir(dir)
}

func hasForbiddenReasoningKeys(v any) bool {
	switch value := v.(type) {
	case map[string]json.RawMessage:
		for key, raw := range value {
			switch strings.ToLower(key) {
			case "chain_of_thought", "cot", "hidden_reasoning", "reasoning", "encrypted_content", "thinking":
				return true
			}
			var child any
			if json.Unmarshal(raw, &child) == nil && hasForbiddenReasoningKeys(child) {
				return true
			}
		}
	case map[string]any:
		for key, child := range value {
			switch strings.ToLower(key) {
			case "chain_of_thought", "cot", "hidden_reasoning", "reasoning", "encrypted_content", "thinking":
				return true
			}
			if hasForbiddenReasoningKeys(child) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if hasForbiddenReasoningKeys(child) {
				return true
			}
		}
	}
	return false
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
