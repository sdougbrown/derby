package events

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/store"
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
	if event, err := journal.AppendState(jobs.StateQueued, nil, "", ""); err != nil {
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
	journal, err := OpenJournal(filepath.Join(t.TempDir(), "journal.ndjson"), testStreamID, testJobID, 1<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The Stage 3 runtime surface exposes only sanitized answer/status/session
	// events. The generic append remains internal to this package and validates
	// only Derby envelope types, never raw backend records.
	if _, err := journal.appendEvent(EventType("chain_of_thought.delta"), map[string]string{"text": "secret"}); err == nil {
		t.Fatal("expected hidden event type refusal")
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
