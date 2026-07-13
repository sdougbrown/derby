package events

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/testutil"
)

const testStreamID = "str_abcdef1234567890"
const testJobID = "job_abcdef1234567890"
const testMessageID = "msg_abcdef1234567890"

func TestJournalWritesFrozenEnvelopeAndRecoversPartialTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events", testJobID+".ndjson")
	now := func() time.Time { return time.Date(2026, 7, 12, 1, 2, 3, 4, time.UTC) }
	journal, err := OpenJournal(path, testStreamID, testJobID, 1<<20, now)
	if err != nil {
		t.Fatal(err)
	}
	if event, err := journal.AppendSnapshot(testSnapshotPayload(jobs.StateQueued, "")); err != nil {
		t.Fatal(err)
	} else if event.SchemaVersion != SchemaVersion || event.EventID != 1 {
		t.Fatalf("event = %#v", event)
	}
	if _, err := journal.AppendAnswerStart(testMessageID); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"partial":`); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = OpenJournal(path, testStreamID, testJobID, 1<<20, now)
	if err != nil {
		t.Fatal(err)
	}
	if event, err := journal.AppendAnswerDelta(testMessageID, "hello"); err != nil {
		t.Fatal(err)
	} else if event.EventID != 3 {
		t.Fatalf("event id = %d", event.EventID)
	}
	loaded, err := store.ReadNDJSON[Envelope](path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 3 {
		t.Fatalf("records = %d", len(loaded.Records))
	}
	for _, event := range loaded.Records {
		if err := event.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJournalFailsClosedOnIdentityAndInteriorCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.ndjson")
	if err := os.WriteFile(path, []byte("{}\n{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJournal(path, testStreamID, testJobID, 1<<20, nil); err == nil {
		t.Fatal("expected corrupt journal refusal")
	}
}

func TestFrozenEventFixturesValidateThroughRuntimeTypes(t *testing.T) {
	valid, err := filepath.Glob(filepath.Join(testutil.RepoRoot(t), "contracts", "fixtures", "events", "valid", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(valid) == 0 {
		t.Fatal("no valid event fixtures found")
	}
	for _, path := range valid {
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var event Envelope
			if err := json.Unmarshal(data, &event); err != nil {
				t.Fatal(err)
			}
			if err := event.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGeneratedSnapshotOmitsNullOptionalConfiguration(t *testing.T) {
	payload := testSnapshotPayload(jobs.StateWorking, "answer")
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), ":null") {
		t.Fatalf("generated snapshot contains schema-invalid null: %s", encoded)
	}
	event := Envelope{SchemaVersion: SchemaVersion, StreamID: testStreamID, EventID: 1, JobID: testJobID, Type: EventTypeJobSnapshot, OccurredAt: "2026-07-13T12:00:00Z", Payload: encoded}
	if err := event.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotProjectionRejectsInvalidUTF8AndOversizedPayload(t *testing.T) {
	payload := testSnapshotPayload(jobs.StateWorking, "answer")
	payload.Job.AnswerText = string([]byte{0xff})
	if err := payload.Validate(); err == nil {
		t.Fatal("expected invalid UTF-8 snapshot refusal")
	}

	oversized := Envelope{
		SchemaVersion: SchemaVersion,
		StreamID:      testStreamID,
		EventID:       1,
		JobID:         testJobID,
		Type:          EventTypeJobSnapshot,
		OccurredAt:    "2026-07-13T12:00:00Z",
		Payload:       json.RawMessage(`{"padding":"` + strings.Repeat("x", maxSnapshotPayloadBytes) + `"}`),
	}
	if err := oversized.Validate(); err == nil {
		t.Fatal("expected oversized snapshot payload refusal")
	}
}

func TestFrozenPayloadValidationRejectsUnknownAndIncompleteData(t *testing.T) {
	base := Envelope{SchemaVersion: SchemaVersion, StreamID: testStreamID, EventID: 1, JobID: testJobID, OccurredAt: "2026-07-13T12:00:00Z"}
	tests := []struct {
		name      string
		eventType EventType
		payload   string
	}{
		{name: "tool missing required summary", eventType: EventTypeToolStart, payload: `{"tool_call_id":"tool_demo_status","tool_name":"status"}`},
		{name: "reasoning missing supplied summary", eventType: EventTypeReasoningDelta, payload: `{"message_id":"` + testMessageID + `"}`},
		{name: "approval unknown state", eventType: EventTypeApprovalRequested, payload: `{"approval_id":"apr_abcdef1234567890","operation_kind":"git_commit","project_id":"demo","state":"pending","expires_at":"2026-07-13T12:00:00Z"}`},
		{name: "artifact missing media type", eventType: EventTypeArtifactCreated, payload: `{"artifact_id":"art_abcdef1234567890","name":"a.txt","size_bytes":1}`},
		{name: "provider payload passthrough", eventType: EventTypeAnswerDelta, payload: `{"message_id":"` + testMessageID + `","delta":"ok","provider_payload":{"secret":true}}`},
		{name: "null optional configuration", eventType: EventTypeJobSnapshot, payload: `{"conversation_id":"conv_abcdef1234567890","job":{"id":"` + testJobID + `","conversation_id":"conv_abcdef1234567890","state":"working","created_at":"2026-07-13T12:00:00Z","updated_at":"2026-07-13T12:00:00Z","resolved_run_config":{"preset_id":"preset_abcdef1234567890","backend_kind":"pi","backend_instance_id":null,"workflow_kind":"chat","timeout_seconds":60,"permission_mode":"read_only","capability_snapshot":{"revision":1,"checked_at":"2026-07-13T12:00:00Z","session_resume":true,"attachments":true,"supports_agent_profiles":true,"safe_in_session_model_switch":false,"safe_in_session_reasoning_switch":false,"permission_relay":false,"supported_workflows":["chat"]},"config_revision":1,"fallback_policy":"forbidden"}}}`},
		{name: "executable ui field", eventType: EventTypeUICreated, payload: `{"message_id":"` + testMessageID + `","ui":{"schema_version":"derby.ui-blocks.v1","root":{"kind":"text","text":"ok","url":"https://example.invalid"}}}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			event := base
			event.Type = test.eventType
			event.Payload = json.RawMessage(test.payload)
			if err := event.Validate(); err == nil {
				t.Fatal("expected frozen payload refusal")
			}
		})
	}
	withUnknownEnvelopeField := `{"schema_version":"derby.event.v1","stream_id":"` + testStreamID + `","event_id":1,"job_id":"` + testJobID + `","type":"answer.delta","occurred_at":"2026-07-13T12:00:00Z","payload":{"message_id":"` + testMessageID + `","delta":"ok"},"raw_provider":{}}`
	var event Envelope
	if err := json.Unmarshal([]byte(withUnknownEnvelopeField), &event); err == nil {
		t.Fatal("expected unknown envelope field refusal")
	}
}

func TestJournalReplayFromSnapshotBoundaryAndResetBaseline(t *testing.T) {
	journal := openTestJournal(t, 1<<20)
	first, err := journal.AppendSnapshot(testSnapshotPayload(jobs.StateWorking, "hello"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := journal.AppendAnswerDelta(testMessageID, " world"); err != nil {
		t.Fatal(err)
	}
	second, err := journal.AppendSnapshot(testSnapshotPayload(jobs.StateWorking, "hello world"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := journal.AppendState(jobs.StateCompleted, ptrState(jobs.StateWorking), "", ""); err != nil {
		t.Fatal(err)
	}
	cursor := first.Cursor()
	replay, matched, err := journal.Replay(&cursor)
	if err != nil || !matched {
		t.Fatalf("replay err=%v matched=%t", err, matched)
	}
	if len(replay) != 4 || replay[0].Type != EventTypeJobSnapshot || replay[0].EventID != first.EventID {
		t.Fatalf("replay = %#v", replay)
	}
	stale := EventCursor{StreamID: testStreamID, EventID: 999}
	reset, matched, err := journal.Replay(&stale)
	if err != nil || matched {
		t.Fatalf("reset err=%v matched=%t", err, matched)
	}
	if len(reset) != 2 || reset[0].Type != EventTypeJobSnapshot || reset[0].EventID != second.EventID {
		t.Fatalf("reset = %#v", reset)
	}
}

func TestJournalCursorBeforeFirstSnapshotGetsAuthoritativeReset(t *testing.T) {
	journal := openTestJournal(t, 1<<20)
	state, err := journal.AppendState(jobs.StateWorking, ptrState(jobs.StateQueued), "", "")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := journal.AppendSnapshot(testSnapshotPayload(jobs.StateWorking, "authoritative"))
	if err != nil {
		t.Fatal(err)
	}
	replay, matched, err := journal.Replay(ptrCursor(state.Cursor()))
	if err != nil || matched {
		t.Fatalf("replay err=%v matched=%t", err, matched)
	}
	if len(replay) != 1 || replay[0].EventID != snapshot.EventID || replay[0].Type != EventTypeJobSnapshot {
		t.Fatalf("reset replay = %#v", replay)
	}
}

func TestConcurrentJournalInstancesSerializeReadsAndAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events", testJobID+".ndjson")
	first, err := OpenJournal(path, testStreamID, testJobID, 1<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenJournal(path, testStreamID, testJobID, 1<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for _, journal := range []*Journal{first, second} {
		journal := journal
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if _, err := journal.AppendAnswerDelta(testMessageID, "x"); err != nil {
					errs <- err
					return
				}
				if _, err := journal.Load(); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	records, err := first.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 100 {
		t.Fatalf("records = %d", len(records))
	}
	for i, record := range records {
		if record.EventID != int64(i+1) {
			t.Fatalf("event %d id = %d", i, record.EventID)
		}
	}
	journalPathLocks.Lock()
	defer journalPathLocks.Unlock()
	if len(journalPathLocks.entries) != 0 {
		t.Fatalf("journal lock registry retained %d paths", len(journalPathLocks.entries))
	}
}

func TestParseCursorRequiresCanonicalForm(t *testing.T) {
	valid := testStreamID + ":1"
	if cursor, err := ParseCursor(valid); err != nil || cursor.String() != valid {
		t.Fatalf("cursor=%+v err=%v", cursor, err)
	}
	for _, invalid := range []string{"", " " + valid, valid + " ", testStreamID + ":0", testStreamID + ":01", testStreamID + ":+1", testStreamID + ":1.0"} {
		if _, err := ParseCursor(invalid); !errors.Is(err, ErrMalformedCursor) {
			t.Fatalf("ParseCursor(%q) error = %v", invalid, err)
		}
	}
}

func TestJournalCompactionRotatesStreamAndRetainsNewestFittingSnapshotTail(t *testing.T) {
	journal := openTestJournal(t, 8<<20)
	if _, err := journal.AppendSnapshot(testSnapshotPayload(jobs.StateWorking, "start")); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.AppendAnswerStart(testMessageID); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.AppendAnswerDelta(testMessageID, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.AppendSnapshot(testSnapshotPayload(jobs.StateWorking, "startfirst")); err != nil {
		t.Fatal(err)
	}
	lastBeforeRotation, err := journal.AppendAnswerDelta(testMessageID, "second")
	if err != nil {
		t.Fatal(err)
	}
	before := journal.StreamID()
	result, err := journal.Compact(testSnapshotPayload(jobs.StateWorking, "startfirstsecond"))
	if err != nil {
		t.Fatal(err)
	}
	if result.SnapshotOnly || result.StreamID == before {
		t.Fatalf("unexpected compaction result: %+v", result)
	}
	records, err := journal.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].Type != EventTypeJobSnapshot || records[1].Type != EventTypeAnswerDelta {
		t.Fatalf("records = %#v", records)
	}
	if records[0].StreamID != result.StreamID || records[0].EventID != 1 || records[1].EventID != 2 {
		t.Fatalf("rotated records = %#v", records)
	}
	replay, matched, err := journal.Replay(ptrCursor(lastBeforeRotation.Cursor()))
	if err != nil || matched {
		t.Fatalf("old cursor replay err=%v matched=%t", err, matched)
	}
	if len(replay) != 2 || replay[0].StreamID != result.StreamID || replay[0].EventID != 1 {
		t.Fatalf("rotation reset replay = %#v", replay)
	}
}

func TestJournalCompactionFallsBackToCurrentSnapshotAlone(t *testing.T) {
	journal := openTestJournal(t, 20<<20)
	if _, err := journal.AppendSnapshot(testSnapshotPayload(jobs.StateWorking, "")); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.AppendAnswerStart(testMessageID); err != nil {
		t.Fatal(err)
	}
	chunk := strings.Repeat("x", 32768)
	for i := 0; i < 180; i++ {
		if _, err := journal.AppendAnswerDelta(testMessageID, chunk); err != nil {
			t.Fatalf("append delta %d: %v", i, err)
		}
	}
	result, err := journal.Compact(testSnapshotPayload(jobs.StateWorking, strings.Repeat("x", 1<<20)))
	if err != nil {
		t.Fatal(err)
	}
	if !result.SnapshotOnly {
		t.Fatalf("expected snapshot-only compaction, got %+v", result)
	}
	records, err := journal.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Type != EventTypeJobSnapshot {
		t.Fatalf("records = %#v", records)
	}
}

func TestJournalSizeLimitDoesNotPartiallyAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.ndjson")
	journal, err := OpenJournal(path, testStreamID, testJobID, 500, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := journal.AppendAnswerDelta(testMessageID, strings.Repeat("x", 400)); !errors.Is(err, ErrJournalLimit) {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("journal should not exist after refused append: %v", err)
	}
	previous := jobs.StateWorking
	if _, err := journal.AppendState(jobs.StateFailed, &previous, "journal_limit", "runtime stopped: journal_limit"); err != nil {
		t.Fatalf("terminal reserve was not available: %v", err)
	}
}

func TestReasoningAndUnknownRawFieldsCannotEnterConstructors(t *testing.T) {
	journal := openTestJournal(t, 1<<20)
	if _, err := journal.Append(EventType("chain_of_thought.delta"), map[string]string{"text": "secret"}); err == nil {
		t.Fatal("expected hidden event type refusal")
	}
	if _, err := journal.Append(EventTypeUICreated, jsonRaw(`{"message_id":"`+testMessageID+`","ui":{"thinking":"secret"}}`)); err == nil {
		t.Fatal("expected hidden reasoning payload refusal")
	}
}

func TestBoundedTextPreservesUTF8AndMarksTruncation(t *testing.T) {
	text := NewBoundedText(len(boundedTextMarker) + 5)
	if accepted := text.Append("ééé"); accepted != "éé"+boundedTextMarker {
		t.Fatalf("accepted = %q", accepted)
	}
	if !text.Truncated() || text.String() != "éé\n\n[truncated]" {
		t.Fatalf("text = %q", text.String())
	}
	if accepted := text.Append("ignored"); accepted != "" {
		t.Fatalf("accepted after truncation = %q", accepted)
	}
}

func openTestJournal(t *testing.T, maxBytes int) *Journal {
	t.Helper()
	journal, err := OpenJournal(filepath.Join(t.TempDir(), "journal.ndjson"), testStreamID, testJobID, maxBytes, func() time.Time {
		return time.Date(2026, 7, 13, 12, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatal(err)
	}
	return journal
}

func testSnapshotPayload(state jobs.State, answer string) JobSnapshotPayload {
	return JobSnapshotPayload{
		ConversationID: "conv_abcdef1234567890",
		Job: JobSnapshotJob{
			ID:             testJobID,
			ConversationID: "conv_abcdef1234567890",
			State:          state,
			CreatedAt:      "2026-07-13T12:00:00Z",
			UpdatedAt:      "2026-07-13T12:00:00Z",
			ResolvedRunConfig: runconfig.ResolvedRunConfig{
				PresetID:       "preset_abcdef1234567890",
				BackendKind:    runconfig.BackendPi,
				WorkflowKind:   runconfig.WorkflowChat,
				TimeoutSeconds: 60,
				PermissionMode: "read_only",
				CapabilitySnapshot: runconfig.CapabilitySnapshot{
					Revision:              1,
					CheckedAt:             "2026-07-13T12:00:00Z",
					SessionResume:         true,
					Attachments:           true,
					SupportsAgentProfiles: true,
					SupportedWorkflows:    []runconfig.WorkflowKind{runconfig.WorkflowChat},
				},
				ConfigRevision: 1,
				FallbackPolicy: runconfig.FallbackPolicyForbidden,
			},
			AnswerText: answer,
		},
	}
}

func ptrState(state jobs.State) *jobs.State     { return &state }
func ptrCursor(cursor EventCursor) *EventCursor { return &cursor }
func jsonRaw(value string) json.RawMessage      { return json.RawMessage(value) }
