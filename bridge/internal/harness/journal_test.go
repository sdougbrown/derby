package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func strPtr(value string) *string { return &value }
func int64Ptr(value int64) *int64 { return &value }
func boolPtr(value bool) *bool    { return &value }

func fixedClock() time.Time {
	return time.Date(2026, 12, 22, 9, 30, 0, 0, time.UTC)
}

func testMeta() Meta {
	return Meta{
		ID:           "av-01ARZ3NDEKTSV4RRFFQ69G5FA0",
		Harness:      "agy",
		Model:        "agy-default",
		Thinking:     "high",
		Placement:    "local",
		CanonicalDir: "/work/repo",
		ProjectID:    "proj-1",
		CreatedAt:    fixedClock().Format(time.RFC3339),
	}
}

func TestDeltaStorageScalesWithChangedTools(t *testing.T) {
	tools := make(map[string]ToolState)
	for i := range 4096 {
		tools[fmt.Sprint(i)] = ToolState{Tool: "read"}
	}
	prev := State{Run: &RunState{RunID: "r", Tools: tools}}
	next := cloneState(prev)
	next.Run.Tools["0"] = ToolState{Tool: "read", Done: true}
	var retained [48]Batch
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := range retained {
		b := Batch{B: int64(i + 1), State: &next}
		b.compact(prev)
		if len(b.Delta.Run.Tools) != 1 || !b.Delta.Run.Tools["0"].Done {
			t.Fatal("expected only the changed handle")
		}
		retained[i] = b
	}
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(retained)
	// len alone cannot distinguish a one-entry map from a full map with 4095 deletions.
	if n := after.TotalAlloc - before.TotalAlloc; n > 2<<20 {
		t.Fatalf("48 one-tool deltas allocated %d bytes", n)
	}
}

func TestReopenedCheckpointMatchesFullReplay(t *testing.T) {
	rng := rand.New(rand.NewPCG(71, 13))
	for trial := range 200 {
		j := openTestJournal(t)
		initial := State{SessionID: testMeta().ID}
		admit := AdmitInfo{RunID: "r", At: fixedClock()}
		state, events, hist := Admit(initial, admit)
		if err := j.Append(Batch{Kind: BatchIngest, State: &state, Ev: events, Hist: hist}); err != nil {
			t.Fatal(err)
		}
		inputs := make([]AvenorEvent, 63+trial%3*32+rng.IntN(4))
		var handle string
		for i := range inputs {
			ev := AvenorEvent{Event: "agent.message_chunk", Text: fmt.Sprintf("λ%d:%d", i, rng.Uint32())}
			switch rng.IntN(10) {
			case 0, 1, 2:
				ev.Event = "agent.thought_chunk"
			case 3, 4:
				if handle == "" {
					handle = fmt.Sprint(i)
					ev = AvenorEvent{Event: "tool.call", ToolCallID: handle, Name: "read"}
				} else {
					ev = AvenorEvent{Event: "tool.call_update", ToolCallID: handle, Status: "completed"}
					handle = ""
				}
			}
			inputs[i] = ev
			state, events, hist = Step(state, ev)
			if err := j.Append(Batch{Kind: BatchIngest, State: &state, Ev: events, Hist: hist}); err != nil {
				t.Fatal(err)
			}
		}
		if err := j.Close(); err != nil {
			t.Fatal(err)
		}
		r, err := Open(j.dir)
		if err != nil {
			t.Fatal(err)
		}
		got := r.State()
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		want, _, _ := Admit(initial, admit)
		for _, ev := range inputs {
			want, _, _ = Step(want, ev)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("trial %d after %d events: got %+v run %+v, want %+v run %+v", trial, len(inputs), got, got.Run, want, want.Run)
		}
	}
}

func TestJournalCheckpointsBoundSize(t *testing.T) {
	j := openTestJournal(t)
	state := State{SessionID: testMeta().ID, Run: &RunState{RunID: "r"}}
	for i := 1; i <= 10000; i++ {
		chunk := fmt.Sprintf("%020d", i)
		state.Run.AssistantText += chunk
		state.NextSeq++
		if err := j.Append(Batch{Kind: BatchIngest, State: &state, Ev: []Event{{Type: "message.delta", Kind: strPtr("text"), Text: strPtr(chunk)}}}); err != nil {
			t.Fatal(err)
		}
		if j.size > 600*int64(i) {
			t.Fatalf("journal size %d after %d chunks", j.size, i)
		}
	}
	t.Logf("%d bytes", j.size)
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Open(j.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if !reflect.DeepEqual(r.State(), state) {
		t.Fatal("checkpoint replay lost text or sequence")
	}
	for _, b := range r.Batches(0) {
		if (b.State != nil) != (b.B%64 == 0) {
			t.Fatalf("unexpected checkpoint at %d", b.B)
		}
	}
	state.Run = nil
	if err := r.Append(Batch{Kind: BatchIngest, State: &state, Ev: []Event{{Type: "run.settled"}}}); err != nil {
		t.Fatal(err)
	}
	if r.Batches(10000)[0].State == nil {
		t.Fatal("missing settlement checkpoint")
	}
}

func openTestJournal(t *testing.T) *Journal {
	t.Helper()
	dir := t.TempDir()
	if err := Create(dir, testMeta(), fixedClock); err != nil {
		t.Fatalf("CreateMeta: %v", err)
	}
	journal, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	return journal
}

func TestJournalAppendAndReopen(t *testing.T) {
	dir := t.TempDir()
	if err := Create(dir, testMeta(), fixedClock); err != nil {
		t.Fatalf("CreateMeta: %v", err)
	}
	journal, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if journal.Opening() != 1 {
		t.Fatalf("opening = %d, want 1", journal.Opening())
	}
	if got := journal.Meta(); !reflect.DeepEqual(got, testMeta()) {
		t.Fatalf("meta = %+v, want %+v", got, testMeta())
	}
	state := &State{
		SessionID:      testMeta().ID,
		NextSeq:        3,
		NextHistorySeq: 2,
		Run: &RunState{
			RunID:        "01ARZ3NDEKTSV4RRFFQ69G5FA1",
			SubmissionID: "sub-1",
			Turn:         1,
			Tools:        map[string]ToolState{"call_1": {Tool: "read_file"}},
		},
	}
	first := Batch{
		Kind: BatchIngest,
		Src:  &SourceRange{Gen: "gen-1", RT: "rt_6", From: 1, To: 4},
		Ev: []Event{{
			Type: "run.started", SessionID: testMeta().ID,
			RunID: "01ARZ3NDEKTSV4RRFFQ69G5FA1", Seq: 1,
			At: fixedClock().Format(time.RFC3339), Trigger: strPtr("prompt"),
			PromptHash: strPtr("hash"), SubmissionID: strPtr("sub-1"),
		}},
		Hist: []HistoryItem{{
			Type: "message", Seq: 1, RunID: strPtr("01ARZ3NDEKTSV4RRFFQ69G5FA1"),
			Role: strPtr("user"), Text: strPtr("hello"),
		}},
		State: &State{SessionID: testMeta().ID, NextSeq: 2, NextHistorySeq: 2},
	}
	if err := journal.Append(first); err != nil {
		t.Fatalf("Append first: %v", err)
	}
	lines := readLines(t, filepath.Join(dir, JournalFile))
	if len(lines) != 1 {
		t.Fatalf("journal lines after append = %d, want 1", len(lines))
	}
	var persisted Batch
	if err := json.Unmarshal(lines[0], &persisted); err != nil {
		t.Fatalf("journal line JSON: %v", err)
	}
	if persisted.B != 1 || persisted.Kind != BatchIngest || len(persisted.Ev) != 1 {
		t.Fatalf("persisted first batch = %+v", persisted)
	}
	if !bytes.HasSuffix(readFile(t, filepath.Join(dir, JournalFile)), []byte("\n")) {
		t.Fatal("journal line is not newline terminated")
	}

	second := Batch{
		Kind: BatchLink,
		Link: &LinkRecord{
			Gen: "gen-1", RT: "rt_6",
			BackendSessionID: "400dedb0-f4d1-4028-a877-861cf2a36a95",
			OnEvent:          "/work/on-event.ndjson",
		},
		State: state,
	}
	second.Ev = []Event{{
		Type: "turn.started", SessionID: testMeta().ID,
		RunID: "01ARZ3NDEKTSV4RRFFQ69G5FA1", Seq: 2,
		At: fixedClock().Format(time.RFC3339), Turn: int64Ptr(1),
	}}
	if err := journal.Append(second); err != nil {
		t.Fatalf("Append second: %v", err)
	}
	batches := journal.Batches(0)
	if len(batches) != 2 || batches[0].B != 1 || batches[1].B != 2 {
		t.Fatalf("Batches(0) = %+v", batches)
	}
	if got := journal.Batches(1); len(got) != 1 || got[0].B != 2 {
		t.Fatalf("Batches(1) = %+v", got)
	}
	if got := journal.Events(2); len(got) != 2 || got[1].Type != "turn.started" {
		t.Fatalf("Events(2) = %+v", got)
	}
	if got := journal.EventWatermark(); got != 2 {
		t.Fatalf("EventWatermark = %d, want 2", got)
	}
	if got := journal.HistoryWatermark(); got != 1 {
		t.Fatalf("HistoryWatermark = %d, want 1", got)
	}
	if got := journal.State(); !reflect.DeepEqual(got, *state) {
		t.Fatalf("State = %+v, want %+v", got, *state)
	}
	snapshot := journal.State()
	snapshot.Run.AssistantText = "mutated"
	snapshot.Run.Tools["call_1"] = ToolState{Tool: "mutated"}
	delete(snapshot.Run.Tools, "call_1")
	if got := journal.State(); !reflect.DeepEqual(got, *state) {
		t.Fatalf("State after mutating returned copy = %+v, want %+v", got, *state)
	}
	if err := journal.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if reopened.Opening() != 2 {
		t.Fatalf("reopened opening = %d, want 2", reopened.Opening())
	}
	batches = reopened.Batches(0)
	if len(batches) != 2 {
		t.Fatalf("reopened batches = %d, want 2", len(batches))
	}
	if got := reopened.State(); !reflect.DeepEqual(got, *state) {
		t.Fatalf("reopened State = %+v, want %+v", got, *state)
	}
	third := Batch{Kind: BatchAnswer, Answer: &AnswerRecord{AskID: testMeta().ID + "-1", Decision: "allow"}}
	if err := reopened.Append(third); err != nil {
		t.Fatalf("Append third after reopen: %v", err)
	}
	if got := reopened.Batches(0); len(got) != 3 || got[2].B != 3 {
		t.Fatalf("batches after third append = %+v", got)
	}
}

func TestJournalDropsTornTail(t *testing.T) {
	for _, tc := range []struct {
		name string
		tail string
	}{
		{name: "partial JSON", tail: `{"b":2,"kind":"ingest","ev":[{"type":"run`},
		{name: "complete JSON without newline", tail: `{"b":2,"kind":"link","link":{"gen":"g","rt":"r","backend_session_id":"s","on_event":"/work/e"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Create(dir, testMeta(), fixedClock); err != nil {
				t.Fatalf("CreateMeta: %v", err)
			}
			journal, err := Open(dir)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			if err := journal.Append(Batch{Kind: BatchAdmit, Admit: &AdmitRecord{OpID: "op-1", SubmissionID: "sub-1", Text: "hi"}}); err != nil {
				t.Fatalf("Append: %v", err)
			}
			if err := journal.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			journalPath := filepath.Join(dir, JournalFile)
			complete := append([]byte(nil), readFile(t, journalPath)...)
			if err := os.WriteFile(journalPath, append(complete, []byte(tc.tail)...), 0o600); err != nil {
				t.Fatalf("write torn tail: %v", err)
			}

			recovered, err := Open(dir)
			if err != nil {
				t.Fatalf("Open with torn tail: %v", err)
			}
			if got := recovered.Batches(0); len(got) != 1 || got[0].B != 1 {
				t.Fatalf("recovered batches = %+v, want only batch 1", got)
			}
			if got := readFile(t, journalPath); !bytes.Equal(got, complete) {
				t.Fatalf("journal was not truncated to the last complete line:\n%q\nwant:\n%q", got, complete)
			}
			if err := recovered.Append(Batch{Kind: BatchLink, Link: &LinkRecord{Gen: "g", RT: "rt", BackendSessionID: "s", OnEvent: "/work/e"}}); err != nil {
				t.Fatalf("Append after recovery: %v", err)
			}
			if err := recovered.Close(); err != nil {
				t.Fatalf("Close recovered: %v", err)
			}
			final, err := Open(dir)
			if err != nil {
				t.Fatalf("reopen after recovery: %v", err)
			}
			defer final.Close()
			if got := final.Batches(0); len(got) != 2 || got[1].B != 2 {
				t.Fatalf("final batches = %+v, want 2 contiguous batches", got)
			}
		})
	}
}

func writeJournalLines(t *testing.T, dir string, lines ...string) {
	t.Helper()
	path := filepath.Join(dir, JournalFile)
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write journal: %v", err)
	}
}

func TestJournalRefusesInteriorCorruption(t *testing.T) {
	valid1 := `{"b":1,"kind":"ingest"}`
	valid2 := `{"b":2,"kind":"ingest"}`
	valid3 := `{"b":3,"kind":"ingest"}`
	for _, tc := range []struct {
		name  string
		lines []string
	}{
		{name: "invalid middle line", lines: []string{valid1, `{"b":2,"kind":`, valid3}},
		{name: "blank middle line", lines: []string{valid1, "", valid3}},
		{name: "invalid last complete line", lines: []string{valid1, valid2, `{"b":3}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Create(dir, testMeta(), fixedClock); err != nil {
				t.Fatalf("CreateMeta: %v", err)
			}
			writeJournalLines(t, dir, tc.lines...)
			before := readFile(t, filepath.Join(dir, JournalFile))
			journal, err := Open(dir)
			if journal != nil {
				_ = journal.Close()
			}
			if !errors.Is(err, ErrJournalBroken) {
				t.Fatalf("Open error = %v, want ErrJournalBroken", err)
			}
			if got := readFile(t, filepath.Join(dir, JournalFile)); !bytes.Equal(got, before) {
				t.Fatal("interior corruption was truncated")
			}
		})
	}
}

func TestJournalRefusesNonContiguousBatches(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
	}{
		{name: "gap", lines: []string{`{"b":1,"kind":"ingest"}`, `{"b":3,"kind":"ingest"}`}},
		{name: "starts at two", lines: []string{`{"b":2,"kind":"ingest"}`}},
		{name: "duplicate", lines: []string{`{"b":1,"kind":"ingest"}`, `{"b":1,"kind":"ingest"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Create(dir, testMeta(), fixedClock); err != nil {
				t.Fatalf("CreateMeta: %v", err)
			}
			writeJournalLines(t, dir, tc.lines...)
			journal, err := Open(dir)
			if journal != nil {
				_ = journal.Close()
			}
			if !errors.Is(err, ErrJournalBroken) {
				t.Fatalf("Open error = %v, want ErrJournalBroken", err)
			}
		})
	}

	journal := openTestJournal(t)
	if err := journal.Append(Batch{Kind: BatchIngest}); err != nil {
		t.Fatalf("Append first: %v", err)
	}
	if err := journal.Append(Batch{B: 3, Kind: BatchIngest}); !errors.Is(err, ErrJournalBroken) {
		t.Fatalf("Append out-of-order error = %v, want ErrJournalBroken", err)
	}
}

func TestJournalHistoryPaging(t *testing.T) {
	journal := openTestJournal(t)
	batches := []Batch{
		{
			Kind: BatchIngest,
			Hist: []HistoryItem{
				{Type: "message", Seq: 1, RunID: strPtr("run-1"), Role: strPtr("user"), Text: strPtr("hi")},
				{Type: "message", Seq: 2, RunID: strPtr("run-1"), Role: strPtr("assistant"), Text: strPtr("answer"), Thinking: strPtr("a thought")},
			},
		},
		{
			Kind: BatchIngest,
			Hist: []HistoryItem{
				{Type: "message", Seq: 3, RunID: strPtr("run-1"), Role: strPtr("assistant"), Thinking: strPtr("only thinking")},
				{Type: "tool_call", Seq: 4, RunID: strPtr("run-1"), Handle: strPtr("call_1"), Tool: strPtr("read_file"), Summary: strPtr("File note.txt")},
			},
		},
		{
			Kind: BatchIngest,
			Hist: []HistoryItem{
				{Type: "tool_result", Seq: 5, RunID: strPtr("run-1"), Handle: strPtr("call_1"), Tool: strPtr("read_file"), Outcome: strPtr("ok"), Summary: strPtr("hello")},
				{Type: "run_settled", Seq: 6, RunID: strPtr("run-1"), Reason: strPtr("end_turn")},
			},
		},
	}
	for i := range batches {
		if err := journal.Append(batches[i]); err != nil {
			t.Fatalf("Append batch %d: %v", i+1, err)
		}
	}

	page, more := journal.History(0, 2, true)
	if got := historySeqs(page); !reflect.DeepEqual(got, []int64{5, 6}) || !more {
		t.Fatalf("first page seqs=%v more=%v, want [5 6] true", got, more)
	}
	page, more = journal.History(5, 2, true)
	if got := historySeqs(page); !reflect.DeepEqual(got, []int64{3, 4}) || !more {
		t.Fatalf("second page seqs=%v more=%v, want [3 4] true", got, more)
	}
	page, more = journal.History(3, 10, true)
	if got := historySeqs(page); !reflect.DeepEqual(got, []int64{1, 2}) || more {
		t.Fatalf("final page seqs=%v more=%v, want [1 2] false", got, more)
	}
	page, more = journal.History(1, 10, true)
	if len(page) != 0 || more {
		t.Fatalf("before 1 page=%+v more=%v, want empty false", page, more)
	}

	withoutThinking, more := journal.History(0, 10, false)
	if got := historySeqs(withoutThinking); !reflect.DeepEqual(got, []int64{1, 2, 4, 5, 6}) || more {
		t.Fatalf("without thinking seqs=%v more=%v, want [1 2 4 5 6] false", got, more)
	}
	if withoutThinking[1].Thinking != nil || withoutThinking[1].Text == nil || *withoutThinking[1].Text != "answer" {
		t.Fatalf("row 2 thinking was not stripped: %+v", withoutThinking[1])
	}
	page, more = journal.History(0, 2, false)
	if got := historySeqs(page); !reflect.DeepEqual(got, []int64{5, 6}) || !more {
		t.Fatalf("filtered page seqs=%v more=%v, want [5 6] true", got, more)
	}
	page, more = journal.History(5, 2, false)
	if got := historySeqs(page); !reflect.DeepEqual(got, []int64{2, 4}) || !more {
		t.Fatalf("filtered second page seqs=%v more=%v, want [2 4] true", got, more)
	}
}

func TestMetaImmutable(t *testing.T) {
	dir := t.TempDir()
	if err := Create(dir, testMeta(), fixedClock); err != nil {
		t.Fatalf("CreateMeta: %v", err)
	}
	metaPath := filepath.Join(dir, MetaFile)
	original := readFile(t, metaPath)
	var decoded Meta
	if err := json.Unmarshal(original, &decoded); err != nil {
		t.Fatalf("meta JSON: %v", err)
	}
	if !reflect.DeepEqual(decoded, testMeta()) {
		t.Fatalf("meta = %+v, want %+v", decoded, testMeta())
	}

	changed := testMeta()
	changed.ID = "av-01ARZ3NDEKTSV4RRFFQ69G5FA9"
	changed.CreatedAt = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	if err := Create(dir, changed, fixedClock); !errors.Is(err, ErrMetaExists) {
		t.Fatalf("second CreateMeta error = %v, want ErrMetaExists", err)
	}
	if got := readFile(t, metaPath); !bytes.Equal(got, original) {
		t.Fatalf("meta changed after refused overwrite:\n%s\nwant:\n%s", got, original)
	}

	journal, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := journal.Append(Batch{Kind: BatchIngest, State: &State{SessionID: testMeta().ID, NextSeq: 1}}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := journal.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := readFile(t, metaPath); !bytes.Equal(got, original) {
		t.Fatalf("meta changed after Open and Append:\n%s\nwant:\n%s", got, original)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !reflect.DeepEqual(names, []string{JournalLockFile, JournalFile, MetaFile, OpeningFile}) {
		t.Fatalf("session directory entries = %v, want [journal.lock journal.ndjson meta.json opening]", names)
	}
}

func historySeqs(items []HistoryItem) []int64 {
	seqs := make([]int64, len(items))
	for i, item := range items {
		seqs[i] = item.Seq
	}
	return seqs
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	return data
}

func readLines(t *testing.T, path string) [][]byte {
	t.Helper()
	data := readFile(t, path)
	data = bytes.TrimSuffix(data, []byte("\n"))
	if len(data) == 0 {
		return nil
	}
	return bytes.Split(data, []byte("\n"))
}

func TestJournalSecondOpenLocked(t *testing.T) {
	dir := t.TempDir()
	if err := Create(dir, testMeta(), fixedClock); err != nil {
		t.Fatalf("Create: %v", err)
	}
	first, err := Open(dir)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, err := Open(dir); !errors.Is(err, ErrJournalLocked) {
		_ = first.Close()
		t.Fatalf("second Open error = %v, want ErrJournalLocked", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("Open after Close: %v", err)
	}
	defer reopened.Close()
	if reopened.Opening() != 2 {
		t.Fatalf("opening after failed second Open = %d, want 2", reopened.Opening())
	}
}

type failingJournalFile struct {
	inner        journalFile
	failWrite    bool
	failSync     bool
	failTruncate bool
}

var errInjectedJournalIO = errors.New("injected journal io failure")

func (f *failingJournalFile) Write(data []byte) (int, error) {
	if f.failWrite {
		return 0, errInjectedJournalIO
	}
	return f.inner.Write(data)
}

func (f *failingJournalFile) Sync() error {
	if f.failSync {
		return errInjectedJournalIO
	}
	return f.inner.Sync()
}

func (f *failingJournalFile) Truncate(size int64) error {
	if f.failTruncate {
		return errInjectedJournalIO
	}
	return f.inner.Truncate(size)
}

func (f *failingJournalFile) Close() error { return f.inner.Close() }

func TestJournalPoisonedAfterFailedRollback(t *testing.T) {
	for _, tc := range []struct {
		name         string
		failWrite    bool
		failSync     bool
		failTruncate bool
	}{
		{name: "write and truncate fail", failWrite: true, failTruncate: true},
		{name: "sync and rollback sync fail", failSync: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Create(dir, testMeta(), fixedClock); err != nil {
				t.Fatalf("Create: %v", err)
			}
			journal, err := Open(dir)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			if err := journal.Append(Batch{Kind: BatchAdmit, Admit: &AdmitRecord{OpID: "op-1", SubmissionID: "sub-1", Text: "hi"}}); err != nil {
				t.Fatalf("Append first: %v", err)
			}
			journal.file = &failingJournalFile{
				inner:        journal.file,
				failWrite:    tc.failWrite,
				failSync:     tc.failSync,
				failTruncate: tc.failTruncate,
			}
			if err := journal.Append(Batch{Kind: BatchLink, Link: &LinkRecord{Gen: "g", RT: "rt", BackendSessionID: "s", OnEvent: "/work/e"}}); err == nil {
				t.Fatal("Append with failed write and rollback succeeded")
			}
			if err := journal.Append(Batch{Kind: BatchIngest}); !errors.Is(err, ErrJournalBroken) {
				t.Fatalf("Append after failed rollback error = %v, want ErrJournalBroken", err)
			}
			if err := journal.Close(); err != nil {
				t.Fatalf("Close poisoned journal: %v", err)
			}
			reopened, err := Open(dir)
			if err != nil {
				t.Fatalf("reopen after poisoned handle: %v", err)
			}
			defer reopened.Close()
			if got := reopened.Batches(0); len(got) != 1 || got[0].B != 1 {
				t.Fatalf("reopened batches = %+v, want only batch 1", got)
			}
			if err := reopened.Append(Batch{Kind: BatchLink, Link: &LinkRecord{Gen: "g", RT: "rt", BackendSessionID: "s", OnEvent: "/work/e"}}); err != nil {
				t.Fatalf("Append after reopen: %v", err)
			}
		})
	}
}

func TestCreateRefusesExistingMeta(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "session")
	if err := Create(dir, testMeta(), fixedClock); err != nil {
		t.Fatalf("Create: %v", err)
	}
	metaPath := filepath.Join(dir, MetaFile)
	original := readFile(t, metaPath)
	changed := testMeta()
	changed.ID = "av-01ARZ3NDEKTSV4RRFFQ69G5FA9"
	if err := Create(dir, changed, fixedClock); !errors.Is(err, ErrMetaExists) {
		t.Fatalf("second Create error = %v, want ErrMetaExists", err)
	}
	if got := readFile(t, metaPath); !bytes.Equal(got, original) {
		t.Fatalf("meta changed after refused second Create:\n%s\nwant:\n%s", got, original)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != MetaFile {
		t.Fatalf("session directory entries = %v, want only meta.json", entries)
	}
}

func TestOpenRefusesMissingMeta(t *testing.T) {
	dir := t.TempDir()
	journal, err := Open(dir)
	if journal != nil {
		_ = journal.Close()
	}
	if !errors.Is(err, ErrNoSession) {
		t.Fatalf("Open missing meta error = %v, want ErrNoSession", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("Open created files in session dir: entries=%v err=%v", entries, err)
	}

	missingDir := filepath.Join(t.TempDir(), "absent")
	journal, err = Open(missingDir)
	if journal != nil {
		_ = journal.Close()
	}
	if !errors.Is(err, ErrNoSession) {
		t.Fatalf("Open missing dir error = %v, want ErrNoSession", err)
	}
	if _, statErr := os.Stat(missingDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Open created missing dir: stat error = %v", statErr)
	}

	corruptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(corruptDir, MetaFile), []byte("{not json\n"), 0o600); err != nil {
		t.Fatalf("write corrupt meta: %v", err)
	}
	journal, err = Open(corruptDir)
	if journal != nil {
		_ = journal.Close()
	}
	if !errors.Is(err, ErrJournalBroken) {
		t.Fatalf("Open corrupt meta error = %v, want ErrJournalBroken", err)
	}
}
