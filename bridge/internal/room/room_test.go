package room

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type scriptedPrompt struct {
	Head   Head
	Prompt string
}

type scriptedAnswer struct {
	Head     Head
	AskID    string
	Decision string
}

type scriptedSteer struct {
	Head Head
	Text string
}

type scriptedDriver struct {
	mu        sync.Mutex
	nextSess  int
	creates   []HeadSpec
	valid     map[string]struct{ Harness, WorkingDir string }
	createErr map[string]error
	onCreate  func(roomID string)
	prompts   []scriptedPrompt
	steers    []scriptedSteer
	cancels   []Head
	answers   []scriptedAnswer
	binds     []string
	closed    []string
	handoffs  map[string]string
	canSteer  func(Head) bool
	steerFn   func(context.Context, Head, string) error
	behavior  func(context.Context, *scriptedDriver, Head, string, HeadCallbacks) (PromptResult, error)
	answerFn  func(Head, string, string) (bool, error)
}

func (d *scriptedDriver) CreateHead(_ context.Context, _, _, roomID string, spec HeadSpec) (string, error) {
	if d.onCreate != nil {
		d.onCreate(roomID)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.creates = append(d.creates, spec)
	if err := d.createErr[spec.Name]; err != nil {
		return "", err
	}
	d.nextSess++
	return fmt.Sprintf("sess-%d", d.nextSess), nil
}

func (d *scriptedDriver) ValidateExistingSession(_ context.Context, sessionID string) (string, string, error) {
	d.mu.Lock()
	row, ok := d.valid[sessionID]
	d.mu.Unlock()
	if !ok {
		return "", "", &EngineError{Code: CodeServerError, DataCode: DataNotFound, Message: "session not found"}
	}
	return row.Harness, row.WorkingDir, nil
}

func (d *scriptedDriver) Prompt(ctx context.Context, head Head, prompt string, cb HeadCallbacks) (PromptResult, error) {
	d.mu.Lock()
	d.prompts = append(d.prompts, scriptedPrompt{Head: head, Prompt: prompt})
	behavior := d.behavior
	d.mu.Unlock()
	if behavior != nil {
		return behavior(ctx, d, head, prompt, cb)
	}
	return PromptResult{FinalText: "reply from " + head.Name, StopReason: "end_turn"}, nil
}

func (d *scriptedDriver) BindSessionToRoom(sessionID, roomID string) error {
	d.mu.Lock()
	d.binds = append(d.binds, sessionID+"@"+roomID)
	d.mu.Unlock()
	return nil
}

func (d *scriptedDriver) CanSteer(head Head) bool {
	if d.canSteer != nil {
		return d.canSteer(head)
	}
	return head.Harness == HarnessPoo
}

func (d *scriptedDriver) Steer(ctx context.Context, head Head, text string) error {
	d.mu.Lock()
	d.steers = append(d.steers, scriptedSteer{Head: head, Text: text})
	fn := d.steerFn
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, head, text)
	}
	return nil
}

func (d *scriptedDriver) ReadSessionHandoff(_ context.Context, sessionID, _, _ string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.handoffs[sessionID], nil
}

func (d *scriptedDriver) CloseHeadSession(_ context.Context, _, sessionID string) error {
	d.mu.Lock()
	d.closed = append(d.closed, sessionID)
	d.mu.Unlock()
	return nil
}

func (d *scriptedDriver) closedSnapshot() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.closed...)
}

func (d *scriptedDriver) steerSnapshot() []scriptedSteer {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]scriptedSteer(nil), d.steers...)
}

func (d *scriptedDriver) Cancel(_ context.Context, head Head) error {
	d.mu.Lock()
	d.cancels = append(d.cancels, head)
	d.mu.Unlock()
	return nil
}

func (d *scriptedDriver) AnswerPermission(_ context.Context, head Head, askID, decision string) (bool, error) {
	d.mu.Lock()
	d.answers = append(d.answers, scriptedAnswer{Head: head, AskID: askID, Decision: decision})
	fn := d.answerFn
	d.mu.Unlock()
	if fn != nil {
		return fn(head, askID, decision)
	}
	return true, nil
}

func (d *scriptedDriver) promptSnapshot() []scriptedPrompt {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]scriptedPrompt, len(d.prompts))
	copy(out, d.prompts)
	return out
}

func (d *scriptedDriver) cancelSnapshot() []Head {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Head(nil), d.cancels...)
}

func (d *scriptedDriver) answerSnapshot() []scriptedAnswer {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]scriptedAnswer(nil), d.answers...)
}

type recordedNotification struct {
	Method string
	Params any
}

type collectTarget struct {
	mu      sync.Mutex
	notes   []recordedNotification
	fail    bool
	calls   int
	dropped bool
}

func (t *collectTarget) Notify(method string, params any) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls++
	if t.fail {
		return errors.New("connection closed")
	}
	t.notes = append(t.notes, recordedNotification{Method: method, Params: params})
	return nil
}

func (t *collectTarget) snapshot() []recordedNotification {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]recordedNotification, len(t.notes))
	copy(out, t.notes)
	return out
}

func (t *collectTarget) callCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

func (t *collectTarget) setFail(fail bool) {
	t.mu.Lock()
	t.fail = fail
	t.mu.Unlock()
}

func openTestManager(t *testing.T, root string, driver *scriptedDriver, configure ...func(*Options)) *Manager {
	t.Helper()
	if root == "" {
		root = t.TempDir()
	}
	opts := Options{
		StateRoot: root,
		Driver:    driver,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	for _, fn := range configure {
		fn(&opts)
	}
	mgr, err := NewManager(context.Background(), opts)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func createTestRoom(t *testing.T, mgr *Manager, req CreateRequest) Detail {
	t.Helper()
	if req.Name == "" {
		req.Name = "room"
	}
	if req.WorkingDir == "" {
		req.WorkingDir = t.TempDir()
	}
	detail, err := mgr.Create(context.Background(), req)
	if err != nil {
		t.Fatalf("Create: %+v", err)
	}
	return detail
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func waitRoom(t *testing.T, mgr *Manager, roomID, what string, cond func(GetPage) bool) GetPage {
	t.Helper()
	var last GetPage
	waitFor(t, what, func() bool {
		page, err := mgr.Get(roomID, 0, 1000, nil)
		if err != nil {
			return false
		}
		last = page
		return cond(page)
	})
	return last
}

func eventsByKind(events []Event, kind string) []Event {
	out := make([]Event, 0)
	for _, ev := range events {
		if ev.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

func headPrompt(prompts []scriptedPrompt, name string, index int) (string, bool) {
	seen := 0
	for _, prompt := range prompts {
		if prompt.Head.Name != name {
			continue
		}
		if seen == index {
			return prompt.Prompt, true
		}
		seen++
	}
	return "", false
}

func TestCreateReservesRoomIDWithoutPublishingDuringHeadCreation(t *testing.T) {
	root := t.TempDir()
	driver := &scriptedDriver{}
	const first = "rm-01ARZ3NDEKTSV4RRFFQ69G5FAV"
	const second = "rm-01ARZ3NDEKTSV4RRFFQ69G5FAW"
	mgr := openTestManager(t, root, driver, func(opts *Options) {
		attempts := 0
		opts.NewID = func() string {
			attempts++
			if attempts <= 2 {
				return first
			}
			return second
		}
	})
	req := CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}}
	driver.onCreate = func(id string) {
		driver.onCreate = nil
		if _, err := os.Lstat(filepath.Join(root, "rooms", id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("room visible before the head was created: %v", err)
		}
		if other := createTestRoom(t, mgr, req); other.RoomID == id {
			t.Fatalf("overlapping create reused %s", id)
		}
	}
	createTestRoom(t, mgr, req)
	if rooms := mgr.List(); len(rooms) != 2 {
		t.Fatalf("rooms after overlapping creates = %+v, want two", rooms)
	}
}

func TestNewManagerCleansInterruptedCreationAndLoadsPublishedRooms(t *testing.T) {
	root := t.TempDir()
	mgr := openTestManager(t, root, &scriptedDriver{})
	detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}})
	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(root, "rooms", ".creating-rm-01ARZ3NDEKTSV4RRFFQ69G5FAV")
	if err := os.Mkdir(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "meta.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	reopened := openTestManager(t, root, &scriptedDriver{})
	if rooms := reopened.List(); len(rooms) != 1 || rooms[0].RoomID != detail.RoomID {
		t.Fatalf("rooms after restart = %+v, want only %s", rooms, detail.RoomID)
	}
	if _, err := os.Lstat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging directory was not removed: %v", err)
	}
}

func TestNewManagerRejectsPublishedRoomWithoutMetadata(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "rooms", "rm-01ARZ3NDEKTSV4RRFFQ69G5FAV")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := NewManager(context.Background(), Options{StateRoot: root, Driver: &scriptedDriver{}})
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "meta.json") {
		t.Fatalf("NewManager error = %v, want missing meta.json", err)
	}
}

type bindingRecorderDriver struct {
	*scriptedDriver
	bound []string
}

func (d *bindingRecorderDriver) BindSessionToRoom(sessionID, roomID string) error {
	d.bound = append(d.bound, sessionID+"="+roomID)
	return nil
}

func TestCreateDoesNotBindAttachedSessionWhenLaterHeadFails(t *testing.T) {
	root := t.TempDir()
	base := &scriptedDriver{
		valid: map[string]struct{ Harness, WorkingDir string }{
			"sess-existing": {Harness: HarnessPoo, WorkingDir: root},
		},
		createErr: map[string]error{
			"b": errors.New("boom"),
		},
	}
	driver := &bindingRecorderDriver{scriptedDriver: base}
	mgr, openErr := NewManager(context.Background(), Options{StateRoot: root, Driver: driver})
	if openErr != nil {
		t.Fatal(openErr)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	_, err := mgr.Create(context.Background(), CreateRequest{
		Name:       "attach-rollback",
		WorkingDir: root,
		Heads: []HeadSpec{
			{Name: "a", SessionID: "sess-existing"},
			{Name: "b", Harness: HarnessPoo},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Create err = %v, want head b failure", err)
	}
	if len(driver.bound) != 0 {
		t.Fatalf("attached session bound despite failed Create: %v", driver.bound)
	}
	entries, readErr := os.ReadDir(filepath.Join(root, "rooms"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("leftover room entries after failed Create: %v", entries)
	}
}

func TestCreateRollsBackOnSyncDirFailureAndReleasesID(t *testing.T) {
	root := t.TempDir()
	const id = "rm-01ARZ3NDEKTSV4RRFFQ69G5FAV"
	mgr := openTestManager(t, root, &scriptedDriver{}, func(opts *Options) {
		opts.NewID = func() string { return id }
	})
	failOnce := true
	origSync := mgr.syncDir
	mgr.syncDir = func(dir string) error {
		if failOnce {
			failOnce = false
			return errors.New("injected sync failure")
		}
		return origSync(dir)
	}
	req := CreateRequest{Name: "sync-rollback", WorkingDir: root, Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}}
	if _, err := mgr.Create(context.Background(), req); err == nil || err.DataCode != DataServiceUnavailable {
		t.Fatalf("Create err = %v, want service_unavailable", err)
	}
	if rooms := mgr.List(); len(rooms) != 0 {
		t.Fatalf("rooms after SyncDir rollback = %+v, want empty", rooms)
	}
	entries, err := os.ReadDir(filepath.Join(root, "rooms"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("leftover entries after SyncDir rollback: %v", entries)
	}
	// Reserved ID was released so a retry with the same NewID succeeds.
	detail := createTestRoom(t, mgr, req)
	if detail.RoomID != id {
		t.Fatalf("retry RoomID = %s, want %s", detail.RoomID, id)
	}
}

func TestCreateRollsBackWhenManagerClosesInFlight(t *testing.T) {
	t.Run("during head creation", func(t *testing.T) {
		root := t.TempDir()
		started := make(chan struct{})
		release := make(chan struct{})
		driver := &scriptedDriver{
			onCreate: func(string) {
				close(started)
				<-release
			},
		}
		mgr := openTestManager(t, root, driver)
		done := make(chan *EngineError, 1)
		go func() {
			_, err := mgr.Create(context.Background(), CreateRequest{
				Name:       "close-during-head",
				WorkingDir: root,
				Heads:      []HeadSpec{{Name: "a", Harness: HarnessPoo}},
			})
			done <- err
		}()
		select {
		case <-started:
		case err := <-done:
			t.Fatalf("Create finished before CreateHead started: %v", err)
		}
		if err := mgr.Close(); err != nil {
			t.Fatal(err)
		}
		close(release)
		if err := <-done; err == nil || err.DataCode != DataServiceUnavailable {
			t.Fatalf("Create err = %v, want service_unavailable", err)
		}
		if rooms := mgr.List(); len(rooms) != 0 {
			t.Fatalf("rooms after Close race = %+v, want empty", rooms)
		}
		entries, err := os.ReadDir(filepath.Join(root, "rooms"))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("leftover entries after Close during head creation: %v", entries)
		}
	})

	t.Run("between publish rename and map registration", func(t *testing.T) {
		root := t.TempDir()
		mgr := openTestManager(t, root, &scriptedDriver{})
		mgr.afterSync = func() {
			if err := mgr.Close(); err != nil {
				t.Errorf("Close during publish: %v", err)
			}
		}
		_, err := mgr.Create(context.Background(), CreateRequest{
			Name:       "close-after-sync",
			WorkingDir: root,
			Heads:      []HeadSpec{{Name: "a", Harness: HarnessPoo}},
		})
		if err == nil || err.DataCode != DataServiceUnavailable {
			t.Fatalf("Create err = %v, want service_unavailable", err)
		}
		if rooms := mgr.List(); len(rooms) != 0 {
			t.Fatalf("rooms after post-rename Close race = %+v, want empty", rooms)
		}
		entries, readErr := os.ReadDir(filepath.Join(root, "rooms"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if len(entries) != 0 {
			t.Fatalf("leftover entries after post-rename Close race: %v", entries)
		}
	})
}

func TestJournalRecoveryDropsTornTailAndRestoresCounters(t *testing.T) {
	root := t.TempDir()
	driver := &scriptedDriver{}
	mgr := openTestManager(t, root, driver)
	detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo, Role: "architect"}}})
	roomID := detail.RoomID
	human, sendErr := mgr.Send(context.Background(), roomID, "hello", nil)
	if sendErr != nil {
		t.Fatalf("Send: %+v", sendErr)
	}
	if human.ID != "H1" || human.Seq != 1 {
		t.Fatalf("human event = %+v, want H1 seq 1", human)
	}
	page := waitRoom(t, mgr, roomID, "first turn complete", func(page GetPage) bool {
		return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 1
	})
	lastSeq := page.Events[len(page.Events)-1].Seq
	journalPath := filepath.Join(root, "rooms", roomID, "journal.ndjson")
	file, err := os.OpenFile(journalPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"id":"H9","seq":999`); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopenedDriver := &scriptedDriver{}
	reopened := openTestManager(t, root, reopenedDriver)
	list := reopened.List()
	if len(list) != 1 || list[0].RoomID != roomID || list[0].Heads[0].Status != StatusIdle {
		t.Fatalf("reopened list = %+v", list)
	}
	recovered, getErr := reopened.Get(roomID, 0, 1000, nil)
	if getErr != nil {
		t.Fatalf("Get after reopen: %+v", getErr)
	}
	if len(recovered.Events) != len(page.Events) {
		t.Fatalf("recovered events = %d, want %d", len(recovered.Events), len(page.Events))
	}
	raw, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' || strings.Contains(string(raw), `"seq":999`) {
		t.Fatalf("torn final line was not dropped: %q", raw)
	}
	next, sendErr := reopened.Send(context.Background(), roomID, "again", nil)
	if sendErr != nil {
		t.Fatalf("Send after reopen: %+v", sendErr)
	}
	if next.ID != "H2" || next.Seq != lastSeq+1 {
		t.Fatalf("next human event = %+v, want H2 seq %d", next, lastSeq+1)
	}
}

func TestJournalInteriorCorruptionFailsClosed(t *testing.T) {
	root := t.TempDir()
	driver := &scriptedDriver{}
	mgr := openTestManager(t, root, driver)
	detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}})
	path := filepath.Join(root, "rooms", detail.RoomID, "journal.ndjson")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("not-json\n"); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := NewManager(context.Background(), Options{StateRoot: root, Driver: &scriptedDriver{}}); err == nil {
		t.Fatal("NewManager accepted an interior corrupt journal")
	}
}

func TestRoomSerialRelayAndTargetFiltering(t *testing.T) {
	driver := &scriptedDriver{}
	mgr := openTestManager(t, "", driver)
	detail := createTestRoom(t, mgr, CreateRequest{
		Name: "design",
		Heads: []HeadSpec{
			{Name: "a", Harness: HarnessPoo, Role: "architect", Model: "m1"},
			{Name: "b", Harness: HarnessAgy, Role: "reviewer"},
		},
	})
	roomID := detail.RoomID
	human, sendErr := mgr.Send(context.Background(), roomID, "hello team", nil)
	if sendErr != nil {
		t.Fatalf("Send: %+v", sendErr)
	}
	if human.ID != "H1" || strings.Join(human.Targets, ",") != "a,b" {
		t.Fatalf("human event = %+v, want H1 targets a,b", human)
	}
	page := waitRoom(t, mgr, roomID, "serial turn", func(page GetPage) bool {
		return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 2
	})
	prompts := driver.promptSnapshot()
	if len(prompts) != 2 || prompts[0].Head.Name != "a" || prompts[1].Head.Name != "b" {
		t.Fatalf("serial prompts = %+v, want a then b", prompts)
	}
	promptA, promptB := prompts[0].Prompt, prompts[1].Prompt
	for _, want := range []string{`You are head "a"`, `Derby room "design"`, "Your role: architect", "Other heads: b", `<channel source="derby-room" room="design">`, "Room conventions", "hello team", "[trigger]"} {
		if !strings.Contains(promptA, want) {
			t.Errorf("head a prompt missing %q:\n%s", want, promptA)
		}
	}
	for _, want := range []string{"hello team", "reply from a", "You are head \"b\"", "role=architect"} {
		if !strings.Contains(promptB, want) {
			t.Errorf("head b prompt missing %q:\n%s", want, promptB)
		}
	}
	governors := eventsByKind(page.Events, KindGovernor)
	if len(governors) == 0 || !strings.Contains(governors[0].Body, "fanout -> a, b (relay)") {
		t.Fatalf("governor events = %+v, want relay fanout", governors)
	}

	// Human text @a narrows the fanout to a only.
	if _, err := mgr.Send(context.Background(), roomID, "@a take a look", nil); err != nil {
		t.Fatalf("@a send: %+v", err)
	}
	page = waitRoom(t, mgr, roomID, "@a turn", func(page GetPage) bool {
		return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHumanInput)) == 2 && len(driver.promptSnapshot()) == 3
	})
	prompts = driver.promptSnapshot()
	if prompts[2].Head.Name != "a" || !strings.Contains(prompts[2].Prompt, "addressed this message specifically to you") {
		t.Fatalf("@a prompt = %+v", prompts[2])
	}
	lastHuman := eventsByKind(page.Events, KindHumanInput)[1]
	if strings.Join(lastHuman.Targets, ",") != "a" {
		t.Fatalf("@a human event targets = %v", lastHuman.Targets)
	}

	// Explicit targets bypass text scanning.
	if _, err := mgr.Send(context.Background(), roomID, "only b", []string{"b"}); err != nil {
		t.Fatalf("explicit send: %+v", err)
	}
	waitRoom(t, mgr, roomID, "explicit turn", func(page GetPage) bool {
		return !page.Room.TurnActive && len(driver.promptSnapshot()) == 4
	})
	prompts = driver.promptSnapshot()
	if prompts[3].Head.Name != "b" {
		t.Fatalf("explicit target prompt = %+v, want b", prompts[3])
	}
	if _, err := mgr.Send(context.Background(), roomID, "nobody", []string{"ghost"}); err == nil || err.DataCode != DataInvalidParams {
		t.Fatalf("unknown target error = %+v, want invalid_params", err)
	}
}

func TestRoomParallelFanoutSharesPreRoundSnapshot(t *testing.T) {
	driver := &scriptedDriver{}
	started := make(chan string, 2)
	release := make(chan struct{})
	driver.behavior = func(ctx context.Context, _ *scriptedDriver, head Head, _ string, _ HeadCallbacks) (PromptResult, error) {
		started <- head.Name
		select {
		case <-release:
		case <-ctx.Done():
			return PromptResult{}, ctx.Err()
		}
		return PromptResult{FinalText: "reply from " + head.Name, StopReason: "end_turn"}, nil
	}
	mgr := openTestManager(t, "", driver)
	detail := createTestRoom(t, mgr, CreateRequest{
		Heads:          []HeadSpec{{Name: "a", Harness: HarnessPoo}, {Name: "b", Harness: HarnessPoo}},
		ParallelFanout: true,
	})
	if _, err := mgr.Send(context.Background(), detail.RoomID, "parallel hello", nil); err != nil {
		t.Fatalf("Send: %+v", err)
	}
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case name := <-started:
			seen[name] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("only %v started in parallel round", seen)
		}
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("started = %v, want both heads", seen)
	}
	close(release)
	page := waitRoom(t, mgr, detail.RoomID, "parallel turn", func(page GetPage) bool {
		return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 2
	})
	prompts := driver.promptSnapshot()
	promptA, _ := headPrompt(prompts, "a", 0)
	promptB, _ := headPrompt(prompts, "b", 0)
	if !strings.Contains(promptA, "parallel hello") || !strings.Contains(promptB, "parallel hello") {
		t.Fatalf("parallel prompts missing trigger:\nA=%s\nB=%s", promptA, promptB)
	}
	if strings.Contains(promptA, "reply from b") || strings.Contains(promptB, "reply from a") {
		t.Fatalf("parallel prompts leaked peer output:\nA=%s\nB=%s", promptA, promptB)
	}
	governors := eventsByKind(page.Events, KindGovernor)
	if len(governors) == 0 || !strings.Contains(governors[0].Body, "(parallel)") {
		t.Fatalf("governor events = %+v, want parallel fanout", governors)
	}
}

func TestRoomMarkerReactsWithNoEchoDepthAndBudgetCaps(t *testing.T) {
	t.Run("react round serial", func(t *testing.T) {
		driver := &scriptedDriver{}
		driver.behavior = func(_ context.Context, _ *scriptedDriver, head Head, _ string, _ HeadCallbacks) (PromptResult, error) {
			if head.Name == "a" {
				return PromptResult{FinalText: "ask b\n<|room: ask-peer | b|>", StopReason: "end_turn"}, nil
			}
			return PromptResult{FinalText: "b done", StopReason: "end_turn"}, nil
		}
		mgr := openTestManager(t, "", driver)
		detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}, {Name: "b", Harness: HarnessPoo}}})
		if _, err := mgr.Send(context.Background(), detail.RoomID, "go", nil); err != nil {
			t.Fatalf("Send: %+v", err)
		}
		page := waitRoom(t, mgr, detail.RoomID, "react turn", func(page GetPage) bool {
			return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 3
		})
		prompts := driver.promptSnapshot()
		if len(prompts) != 3 {
			t.Fatalf("prompts = %d, want a fanout, b fanout, b react", len(prompts))
		}
		reactPrompt, ok := headPrompt(prompts, "b", 1)
		if !ok || !strings.Contains(reactPrompt, "Peer a just concluded") || !strings.Contains(reactPrompt, "ask b") {
			t.Fatalf("react prompt = %q", reactPrompt)
		}
		governors := eventsByKind(page.Events, KindGovernor)
		foundActivate := false
		for _, ev := range governors {
			if strings.Contains(ev.Body, "activate b mode=react") {
				foundActivate = true
			}
		}
		if !foundActivate {
			t.Fatalf("governor events = %+v, want activate b mode=react", governors)
		}
		last := governors[len(governors)-1]
		if last.Body != "return to human (no peer request)" {
			t.Fatalf("final governor = %q", last.Body)
		}
	})

	t.Run("peer depth cap", func(t *testing.T) {
		driver := &scriptedDriver{}
		driver.behavior = func(_ context.Context, _ *scriptedDriver, head Head, _ string, _ HeadCallbacks) (PromptResult, error) {
			if head.Name == "a" {
				return PromptResult{FinalText: "ask\n<|room: ask-peer|>", StopReason: "end_turn"}, nil
			}
			return PromptResult{FinalText: "ok", StopReason: "end_turn"}, nil
		}
		mgr := openTestManager(t, "", driver)
		detail := createTestRoom(t, mgr, CreateRequest{
			Heads:    []HeadSpec{{Name: "a", Harness: HarnessPoo}, {Name: "b", Harness: HarnessPoo}},
			MaxDepth: 1,
		})
		if _, err := mgr.Send(context.Background(), detail.RoomID, "go", nil); err != nil {
			t.Fatalf("Send: %+v", err)
		}
		page := waitRoom(t, mgr, detail.RoomID, "depth cap turn", func(page GetPage) bool {
			return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 3
		})
		prompts := driver.promptSnapshot()
		if len(prompts) != 3 || prompts[2].Head.Name != "b" {
			t.Fatalf("prompts = %+v, want a fanout, b fanout, a react", prompts)
		}
		governors := eventsByKind(page.Events, KindGovernor)
		if got := governors[len(governors)-1].Body; got != "return to human (peer depth cap)" {
			t.Fatalf("final governor = %q", got)
		}
	})

	t.Run("budget exhausted", func(t *testing.T) {
		driver := &scriptedDriver{}
		driver.behavior = func(_ context.Context, _ *scriptedDriver, _ Head, _ string, _ HeadCallbacks) (PromptResult, error) {
			return PromptResult{FinalText: "ask\n<|room: ask-peer|>", StopReason: "end_turn"}, nil
		}
		mgr := openTestManager(t, "", driver)
		detail := createTestRoom(t, mgr, CreateRequest{
			Heads:   []HeadSpec{{Name: "a", Harness: HarnessPoo}, {Name: "b", Harness: HarnessPoo}},
			MaxAuto: 1,
		})
		if _, err := mgr.Send(context.Background(), detail.RoomID, "go", nil); err != nil {
			t.Fatalf("Send: %+v", err)
		}
		page := waitRoom(t, mgr, detail.RoomID, "budget turn", func(page GetPage) bool {
			return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 3
		})
		prompts := driver.promptSnapshot()
		if len(prompts) != 3 {
			t.Fatalf("prompts = %d, want 3 (two fanout plus one react)", len(prompts))
		}
		countA, countB := 0, 0
		for _, prompt := range prompts {
			if prompt.Head.Name == "a" {
				countA++
			} else {
				countB++
			}
		}
		if countA != 2 || countB != 1 {
			t.Fatalf("prompt counts a=%d b=%d, want a=2 b=1 (no echo)", countA, countB)
		}
		governors := eventsByKind(page.Events, KindGovernor)
		if got := governors[len(governors)-1].Body; got != "return to human (budget exhausted)" {
			t.Fatalf("final governor = %q", got)
		}
	})

	t.Run("single head self marker does not echo", func(t *testing.T) {
		driver := &scriptedDriver{}
		driver.behavior = func(_ context.Context, _ *scriptedDriver, _ Head, _ string, _ HeadCallbacks) (PromptResult, error) {
			return PromptResult{FinalText: "<|room: ask-peer|>", StopReason: "end_turn"}, nil
		}
		mgr := openTestManager(t, "", driver)
		detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}})
		if _, err := mgr.Send(context.Background(), detail.RoomID, "go", nil); err != nil {
			t.Fatalf("Send: %+v", err)
		}
		waitRoom(t, mgr, detail.RoomID, "single head turn", func(page GetPage) bool {
			return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 1
		})
		if got := len(driver.promptSnapshot()); got != 1 {
			t.Fatalf("prompts = %d, want 1 (no self echo)", got)
		}
	})
}

func TestRoomAbortAndDeadlineCancelActiveHead(t *testing.T) {
	t.Run("abort", func(t *testing.T) {
		driver := &scriptedDriver{}
		started := make(chan struct{}, 1)
		driver.behavior = func(ctx context.Context, _ *scriptedDriver, _ Head, _ string, _ HeadCallbacks) (PromptResult, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return PromptResult{FinalText: "partial", StopReason: ""}, ctx.Err()
		}
		mgr := openTestManager(t, "", driver)
		detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}})
		if _, err := mgr.Send(context.Background(), detail.RoomID, "work", nil); err != nil {
			t.Fatalf("Send: %+v", err)
		}
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("head never started")
		}
		aborted, abortErr := mgr.Abort(context.Background(), detail.RoomID, "")
		if abortErr != nil || !aborted {
			t.Fatalf("Abort = %v, %+v", aborted, abortErr)
		}
		page := waitRoom(t, mgr, detail.RoomID, "aborted turn", func(page GetPage) bool {
			return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 1
		})
		if cancels := driver.cancelSnapshot(); len(cancels) != 1 || cancels[0].Name != "a" {
			t.Fatalf("cancels = %+v, want a", cancels)
		}
		outputs := eventsByKind(page.Events, KindHeadOutput)
		if outputs[0].StopReason != "aborted" || outputs[0].Body != "partial" {
			t.Fatalf("aborted output = %+v", outputs[0])
		}
		governors := eventsByKind(page.Events, KindGovernor)
		if got := governors[len(governors)-1].Body; got != "aborted" {
			t.Fatalf("final governor = %q, want aborted", got)
		}
		if page.Room.TurnActive || len(page.Room.ActiveHeads) != 0 {
			t.Fatalf("room after abort = %+v", page.Room)
		}
		if again, err := mgr.Abort(context.Background(), detail.RoomID, ""); err != nil || again {
			t.Fatalf("second Abort = %v, %+v", again, err)
		}
	})

	t.Run("deadline", func(t *testing.T) {
		driver := &scriptedDriver{}
		driver.behavior = func(ctx context.Context, _ *scriptedDriver, _ Head, _ string, _ HeadCallbacks) (PromptResult, error) {
			<-ctx.Done()
			return PromptResult{}, ctx.Err()
		}
		mgr := openTestManager(t, "", driver, func(opts *Options) { opts.TurnTimeout = 30 * time.Millisecond })
		detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}})
		if _, err := mgr.Send(context.Background(), detail.RoomID, "slow", nil); err != nil {
			t.Fatalf("Send: %+v", err)
		}
		page := waitRoom(t, mgr, detail.RoomID, "deadline turn", func(page GetPage) bool {
			return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 1
		})
		if cancels := driver.cancelSnapshot(); len(cancels) != 1 {
			t.Fatalf("cancels = %+v, want one cancel", cancels)
		}
		output := eventsByKind(page.Events, KindHeadOutput)[0]
		if output.StopReason != "deadline exceeded" {
			t.Fatalf("output stop_reason = %q, want deadline exceeded", output.StopReason)
		}
		governors := eventsByKind(page.Events, KindGovernor)
		if got := governors[len(governors)-1].Body; !strings.Contains(got, "head a ended deadline exceeded") {
			t.Fatalf("final governor = %q", got)
		}
		if page.Room.Heads[0].Status != StatusErrored {
			t.Fatalf("head status = %q, want errored", page.Room.Heads[0].Status)
		}
	})
}

func TestManagerCloseStopsActiveTurn(t *testing.T) {
	driver := &scriptedDriver{}
	started := make(chan struct{}, 1)
	driver.behavior = func(ctx context.Context, _ *scriptedDriver, _ Head, _ string, _ HeadCallbacks) (PromptResult, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return PromptResult{}, ctx.Err()
	}
	mgr := openTestManager(t, "", driver)
	detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}})
	if _, err := mgr.Send(context.Background(), detail.RoomID, "work", nil); err != nil {
		t.Fatalf("Send: %+v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("turn never started")
	}
	done := make(chan error, 1)
	go func() { done <- mgr.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not stop the active turn")
	}
}

func TestRoomPermissionAskAndAnswer(t *testing.T) {
	driver := &scriptedDriver{}
	answered := make(chan string, 1)
	var cbMu sync.Mutex
	var storedCB HeadCallbacks
	driver.behavior = func(ctx context.Context, _ *scriptedDriver, _ Head, _ string, cb HeadCallbacks) (PromptResult, error) {
		cbMu.Lock()
		storedCB = cb
		cbMu.Unlock()
		cb.OnPermission(PendingAsk{Head: "a", AskID: "ask-1", Tool: "bash", Summary: "run tests"})
		select {
		case <-answered:
			return PromptResult{FinalText: "approved run", StopReason: "end_turn"}, nil
		case <-ctx.Done():
			return PromptResult{}, ctx.Err()
		}
	}
	driver.answerFn = func(_ Head, askID, decision string) (bool, error) {
		cbMu.Lock()
		cb := storedCB
		cbMu.Unlock()
		if cb.OnPermissionResolved != nil {
			cb.OnPermissionResolved(askID)
		}
		answered <- decision
		return true, nil
	}
	mgr := openTestManager(t, "", driver)
	detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}})
	watcher := &collectTarget{}
	if _, err := mgr.Get(detail.RoomID, 0, 0, watcher); err != nil {
		t.Fatalf("watch: %+v", err)
	}
	if _, err := mgr.Send(context.Background(), detail.RoomID, "run", nil); err != nil {
		t.Fatalf("Send: %+v", err)
	}
	page := waitRoom(t, mgr, detail.RoomID, "pending permission", func(page GetPage) bool {
		return page.Room.TurnActive && len(page.Room.PendingAsks) == 1 && page.Room.PendingAsks[0].AskID == "ask-1" && page.Room.Heads[0].Status == StatusWaiting
	})
	ask := page.Room.PendingAsks[0]
	if ask.Head != "a" || ask.SessionID != "sess-1" || ask.Tool != "bash" || ask.Summary != "run tests" {
		t.Fatalf("pending ask = %+v", ask)
	}
	waitFor(t, "state notification with pending ask", func() bool {
		for _, note := range watcher.snapshot() {
			if note.Method != EventState {
				continue
			}
			state, ok := note.Params.(StateNotification)
			if ok && len(state.PendingAsks) == 1 && state.PendingAsks[0].AskID == "ask-1" {
				return true
			}
		}
		return false
	})
	if _, err := mgr.AnswerPermission(context.Background(), detail.RoomID, "a", "ask-1", "maybe"); err == nil || err.DataCode != DataInvalidParams {
		t.Fatalf("invalid decision error = %+v", err)
	}
	if resolved, err := mgr.AnswerPermission(context.Background(), detail.RoomID, "a", "missing", "allow"); err != nil || resolved {
		t.Fatalf("missing ask = %v, %+v", resolved, err)
	}
	resolved, answerErr := mgr.AnswerPermission(context.Background(), detail.RoomID, "a", "ask-1", "allow")
	if answerErr != nil || !resolved {
		t.Fatalf("AnswerPermission = %v, %+v", resolved, answerErr)
	}
	page = waitRoom(t, mgr, detail.RoomID, "permission turn finished", func(page GetPage) bool {
		return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 1
	})
	if len(page.Room.PendingAsks) != 0 || page.Room.Heads[0].Status != StatusIdle {
		t.Fatalf("room after answer = %+v", page.Room)
	}
	answers := driver.answerSnapshot()
	if len(answers) != 1 || answers[0].Decision != "allow" || answers[0].AskID != "ask-1" {
		t.Fatalf("answers = %+v", answers)
	}
	if body := eventsByKind(page.Events, KindHeadOutput)[0].Body; body != "approved run" {
		t.Fatalf("head output = %q", body)
	}
}

func TestRoomAddHeadDeleteRestartAndWatcherCleanup(t *testing.T) {
	root := t.TempDir()
	driver := &scriptedDriver{
		valid: map[string]struct{ Harness, WorkingDir string }{
			"sess-existing": {Harness: HarnessPoo, WorkingDir: "/tmp/existing"},
		},
	}
	mgr := openTestManager(t, root, driver)
	detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}})
	roomID := detail.RoomID
	watcher := &collectTarget{}
	if _, err := mgr.Get(roomID, 0, 0, watcher); err != nil {
		t.Fatalf("watch: %+v", err)
	}

	updated, head, addErr := mgr.AddHead(context.Background(), roomID, HeadSpec{Name: "b", Harness: HarnessAgy, Model: "m2", Role: "reviewer"})
	if addErr != nil {
		t.Fatalf("AddHead: %+v", addErr)
	}
	if len(updated.Heads) != 2 || head.Name != "b" || head.Harness != HarnessAgy || head.SessionID != "sess-2" || head.Status != StatusIdle {
		t.Fatalf("AddHead detail=%+v head=%+v", updated, head)
	}
	if _, _, err := mgr.AddHead(context.Background(), roomID, HeadSpec{Name: "B", Harness: HarnessPoo}); err == nil || err.DataCode != DataInvalidParams {
		t.Fatalf("duplicate head error = %+v", err)
	}
	if _, _, err := mgr.AddHead(context.Background(), roomID, HeadSpec{Name: "all", Harness: HarnessPoo}); err == nil || err.DataCode != DataInvalidParams {
		t.Fatalf("reserved head error = %+v", err)
	}
	attachedDetail, attachedHead, attachErr := mgr.AddHead(context.Background(), roomID, HeadSpec{Name: "c", Harness: HarnessPoo, SessionID: "sess-existing"})
	if attachErr != nil {
		t.Fatalf("attach head: %+v", attachErr)
	}
	if len(attachedDetail.Heads) != 3 || attachedHead.SessionID != "sess-existing" || attachedHead.Harness != HarnessPoo {
		t.Fatalf("attached head = %+v detail=%+v", attachedHead, attachedDetail)
	}
	driver.mu.Lock()
	binds := append([]string(nil), driver.binds...)
	driver.mu.Unlock()
	if len(binds) != 1 || binds[0] != "sess-existing@"+roomID {
		t.Fatalf("attached session bind calls = %v, want sess-existing@%s", binds, roomID)
	}
	if _, _, err := mgr.AddHead(context.Background(), roomID, HeadSpec{Name: "d", Harness: HarnessPoo, SessionID: "missing"}); err == nil || err.DataCode != DataNotFound {
		t.Fatalf("missing attach error = %+v", err)
	}

	page, getErr := mgr.Get(roomID, 0, 1000, nil)
	if getErr != nil {
		t.Fatalf("Get: %+v", getErr)
	}
	systemEvents := eventsByKind(page.Events, KindSystem)
	if len(systemEvents) != 2 || systemEvents[0].ID != "S1" || systemEvents[0].Body != "added head b (agy)" || systemEvents[1].Body != "added head c (poo)" {
		t.Fatalf("system events = %+v", systemEvents)
	}
	waitFor(t, "add head event notification", func() bool {
		for _, note := range watcher.snapshot() {
			if note.Method == EventHuman {
				if payload, ok := note.Params.(EventNotification); ok && payload.Event.ID == "S1" {
					return true
				}
			}
		}
		return false
	})

	// AddHead succeeds while another head is working.
	started := make(chan struct{}, 1)
	driver.behavior = func(ctx context.Context, _ *scriptedDriver, _ Head, _ string, _ HeadCallbacks) (PromptResult, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return PromptResult{}, ctx.Err()
	}
	if _, err := mgr.Send(context.Background(), roomID, "block", []string{"a"}); err != nil {
		t.Fatalf("Send: %+v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("blocking turn never started")
	}
	if _, _, err := mgr.AddHead(context.Background(), roomID, HeadSpec{Name: "midturn", Harness: HarnessPoo}); err != nil {
		t.Fatalf("AddHead during active run = %+v, want success", err)
	}
	if _, err := mgr.Abort(context.Background(), roomID, ""); err != nil {
		t.Fatalf("Abort: %+v", err)
	}
	waitRoom(t, mgr, roomID, "abort before unsubscribe", func(page GetPage) bool { return !page.Room.TurnActive })

	// Unwatch stops deliveries for this connection.
	before := len(watcher.snapshot())
	mgr.Unwatch(watcher)
	if _, _, err := mgr.AddHead(context.Background(), roomID, HeadSpec{Name: "d", Harness: HarnessPoo}); err != nil {
		t.Fatalf("AddHead after unwatch: %+v", err)
	}
	if got := len(watcher.snapshot()); got != before {
		t.Fatalf("notifications after unwatch = %d, want %d", got, before)
	}

	// A failing target is dropped after its first failure.
	failing := &collectTarget{fail: true}
	if _, err := mgr.Get(roomID, 0, 0, failing); err != nil {
		t.Fatalf("watch failing: %+v", err)
	}
	if _, _, err := mgr.AddHead(context.Background(), roomID, HeadSpec{Name: "e", Harness: HarnessPoo}); err != nil {
		t.Fatalf("AddHead for failing target: %+v", err)
	}
	if got := failing.callCount(); got != 1 {
		t.Fatalf("failing target calls after first failure = %d, want 1", got)
	}
	if _, _, err := mgr.AddHead(context.Background(), roomID, HeadSpec{Name: "f", Harness: HarnessPoo}); err != nil {
		t.Fatalf("AddHead after failure: %+v", err)
	}
	if got := failing.callCount(); got != 1 {
		t.Fatalf("failing target calls after second broadcast = %d, want still 1", got)
	}

	if err := mgr.Delete(roomID); err != nil {
		t.Fatalf("Delete: %+v", err)
	}
	if rooms := mgr.List(); len(rooms) != 0 {
		t.Fatalf("List after delete = %+v", rooms)
	}
	if _, err := mgr.Get(roomID, 0, 0, nil); err == nil || err.DataCode != DataNotFound {
		t.Fatalf("Get after delete = %+v, want not_found", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "rooms", roomID, "meta.json"))
	if err != nil || !strings.Contains(string(raw), `"deleted":true`) {
		t.Fatalf("meta tombstone = %q (%v)", raw, err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := openTestManager(t, root, &scriptedDriver{})
	if rooms := reopened.List(); len(rooms) != 0 {
		t.Fatalf("reopened List = %+v, want deleted room hidden", rooms)
	}
}

func TestRoomValidationAndAttach(t *testing.T) {
	driver := &scriptedDriver{
		valid: map[string]struct{ Harness, WorkingDir string }{
			"sess-existing": {Harness: HarnessAgy, WorkingDir: "/tmp/existing"},
		},
	}
	mgr := openTestManager(t, "", driver)
	if _, err := mgr.Get("../escape", 0, 0, nil); err == nil || err.DataCode != DataInvalidParams {
		t.Fatalf("invalid room id error = %+v", err)
	}
	unknownID := newRoomID(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if _, err := mgr.Get(unknownID, 0, 0, nil); err == nil || err.DataCode != DataNotFound {
		t.Fatalf("unknown room id error = %+v", err)
	}
	cases := []struct {
		name string
		req  CreateRequest
		code string
	}{
		{"empty name", CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}}, DataInvalidParams},
		{"relative working dir", CreateRequest{Name: "r", WorkingDir: "relative", Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}}, DataInvalidParams},
		{"no heads", CreateRequest{Name: "r"}, DataInvalidParams},
		{"bad head name", CreateRequest{Name: "r", WorkingDir: t.TempDir(), Heads: []HeadSpec{{Name: "all", Harness: HarnessPoo}}}, DataInvalidParams},
		{"bad harness", CreateRequest{Name: "r", WorkingDir: t.TempDir(), Heads: []HeadSpec{{Name: "a", Harness: "bogus"}}}, DataInvalidParams},
		{"duplicate head", CreateRequest{Name: "r", WorkingDir: t.TempDir(), Heads: []HeadSpec{{Name: "A", Harness: HarnessPoo}, {Name: "a", Harness: HarnessAgy}}}, DataInvalidParams},
		{"missing attach", CreateRequest{Name: "r", WorkingDir: t.TempDir(), Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo, SessionID: "missing"}}}, DataNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := mgr.Create(context.Background(), tc.req)
			if err == nil || err.DataCode != tc.code {
				t.Fatalf("Create error = %+v, want %s", err, tc.code)
			}
		})
	}
	detail := createTestRoom(t, mgr, CreateRequest{
		WorkingDir: t.TempDir(),
		Heads:      []HeadSpec{{Name: "attached", Harness: "", SessionID: "sess-existing"}},
	})
	if len(detail.Heads) != 1 || detail.Heads[0].SessionID != "sess-existing" || detail.Heads[0].Harness != HarnessAgy {
		t.Fatalf("attached room = %+v", detail)
	}
	driver.mu.Lock()
	binds := append([]string(nil), driver.binds...)
	driver.mu.Unlock()
	if len(binds) != 1 || binds[0] != "sess-existing@"+detail.RoomID {
		t.Fatalf("create attach bind calls = %v, want sess-existing@%s", binds, detail.RoomID)
	}
	// A failing driver create surfaces the driver's refusal and leaves no room.
	driver.createErr = map[string]error{"bad": &EngineError{Code: CodeServerError, DataCode: DataUnavailable, Message: "driver down"}}
	if _, err := mgr.Create(context.Background(), CreateRequest{Name: "fail", WorkingDir: t.TempDir(), Heads: []HeadSpec{{Name: "bad", Harness: HarnessPoo}}}); err == nil || err.DataCode != DataUnavailable {
		t.Fatalf("driver error = %+v", err)
	}
	if rooms := mgr.List(); len(rooms) != 1 {
		t.Fatalf("rooms after failed create = %+v, want only the attached room", rooms)
	}
}

func TestRoomWatcherStreamingAndDrop(t *testing.T) {
	driver := &scriptedDriver{}
	driver.behavior = func(_ context.Context, _ *scriptedDriver, head Head, _ string, cb HeadCallbacks) (PromptResult, error) {
		cb.OnDelta("hel")
		cb.OnDelta("lo")
		cb.OnTool("read_file", "call")
		cb.OnTool("read_file", "result")
		return PromptResult{FinalText: "hello", StopReason: "end_turn"}, nil
	}
	mgr := openTestManager(t, "", driver)
	detail := createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}}})
	watcher := &collectTarget{}
	if _, err := mgr.Get(detail.RoomID, 0, 0, watcher); err != nil {
		t.Fatalf("watch: %+v", err)
	}
	if _, err := mgr.Send(context.Background(), detail.RoomID, "hi", nil); err != nil {
		t.Fatalf("Send: %+v", err)
	}
	page := waitRoom(t, mgr, detail.RoomID, "stream turn", func(page GetPage) bool {
		return !page.Room.TurnActive && len(eventsByKind(page.Events, KindHeadOutput)) == 1
	})
	if output := eventsByKind(page.Events, KindHeadOutput)[0]; output.Body != "hello" {
		t.Fatalf("head output body = %q", output.Body)
	}
	waitFor(t, "stream end notification", func() bool {
		for _, note := range watcher.snapshot() {
			if note.Method == EventStream {
				stream, ok := note.Params.(StreamNotification)
				if ok && stream.Phase == PhaseEnd {
					return true
				}
			}
		}
		return false
	})
	notes := watcher.snapshot()
	phases := map[string]bool{}
	deltas := ""
	events := 0
	states := 0
	for _, note := range notes {
		switch note.Method {
		case EventHuman:
			events++
		case EventState:
			states++
		case EventStream:
			stream := note.Params.(StreamNotification)
			phases[stream.Phase] = true
			if stream.Phase == PhaseDelta {
				deltas += stream.Text
			}
		}
	}
	if !phases[PhaseStart] || !phases[PhaseDelta] || !phases[PhaseTool] || !phases[PhaseEnd] {
		t.Fatalf("stream phases = %v", phases)
	}
	if deltas != "hello" {
		t.Fatalf("stream deltas = %q", deltas)
	}
	if events == 0 || states < 2 {
		t.Fatalf("notifications events=%d states=%d", events, states)
	}
	finalState := notes[len(notes)-1]
	_ = finalState
	foundFinal := false
	for _, note := range notes {
		if note.Method != EventState {
			continue
		}
		state := note.Params.(StateNotification)
		if !state.TurnActive && len(state.ActiveHeads) == 0 {
			foundFinal = true
		}
	}
	if !foundFinal {
		t.Fatal("no final idle state notification")
	}
}

func TestRoomCreateWithRoomIDValidationAndErrorMapping(t *testing.T) {
	// Ensure a driver error keeps its data code and no room directory escapes.
	root := t.TempDir()
	driver := &scriptedDriver{createErr: map[string]error{
		"a": &EngineError{Code: CodeServerError, DataCode: DataPlacementStale, Message: "stale placement"},
	}}
	mgr := openTestManager(t, root, driver)
	_, err := mgr.Create(context.Background(), CreateRequest{
		Name:       "r",
		WorkingDir: t.TempDir(),
		Heads:      []HeadSpec{{Name: "a", Harness: HarnessAgy, Placement: "p1"}},
	})
	if err == nil || err.DataCode != DataPlacementStale {
		t.Fatalf("create error = %+v, want placement_stale", err)
	}
	entries, readErr := os.ReadDir(filepath.Join(root, "rooms"))
	if readErr != nil || len(entries) != 0 {
		t.Fatalf("rooms dir after failed create = %v (%v)", entries, readErr)
	}
}

func TestRoomConcurrentSendSteerFollowUpAndPerHeadAbort(t *testing.T) {
	driver := &scriptedDriver{}
	startedA := make(chan struct{}, 2)
	releaseA := make(chan struct{})
	startedB := make(chan struct{}, 4)
	releaseB1 := make(chan struct{})
	var bCount int
	var bMu sync.Mutex
	driver.behavior = func(ctx context.Context, _ *scriptedDriver, head Head, prompt string, _ HeadCallbacks) (PromptResult, error) {
		switch head.Name {
		case "poo":
			startedA <- struct{}{}
			select {
			case <-releaseA:
				return PromptResult{FinalText: "poo done", StopReason: "end_turn"}, nil
			case <-ctx.Done():
				return PromptResult{FinalText: "poo partial"}, ctx.Err()
			}
		case "codex":
			bMu.Lock()
			bCount++
			n := bCount
			bMu.Unlock()
			startedB <- struct{}{}
			if n == 1 {
				select {
				case <-releaseB1:
					return PromptResult{FinalText: "codex first", StopReason: "end_turn"}, nil
				case <-ctx.Done():
					return PromptResult{FinalText: "codex aborted"}, ctx.Err()
				}
			}
			return PromptResult{FinalText: "codex follow-up: " + prompt, StopReason: "end_turn"}, nil
		default:
			return PromptResult{FinalText: "ok", StopReason: "end_turn"}, nil
		}
	}
	mgr := openTestManager(t, "", driver)
	detail := createTestRoom(t, mgr, CreateRequest{
		Name: "multi",
		Heads: []HeadSpec{
			{Name: "poo", Harness: HarnessPoo},
			{Name: "codex", Harness: HarnessCodex},
		},
	})
	roomID := detail.RoomID
	if !detail.Heads[0].Steer || detail.Heads[1].Steer {
		t.Fatalf("head steer flags = %+v, want poo=true codex=false", detail.Heads)
	}

	// Start poo.
	ev1, sendErr := mgr.Send(context.Background(), roomID, "start poo", []string{"poo"})
	if sendErr != nil || len(ev1.Deliveries) != 1 || ev1.Deliveries[0] != (SendDelivery{Head: "poo", Action: DeliveryStarted}) {
		t.Fatalf("send poo = %+v, %+v", ev1, sendErr)
	}
	<-startedA

	// While poo works, prompt idle codex concurrently.
	ev2, sendErr := mgr.Send(context.Background(), roomID, "start codex", []string{"codex"})
	if sendErr != nil || len(ev2.Deliveries) != 1 || ev2.Deliveries[0] != (SendDelivery{Head: "codex", Action: DeliveryStarted}) {
		t.Fatalf("send codex = %+v, %+v", ev2, sendErr)
	}
	<-startedB

	// Send to All while both work: steers poo and queues follow-up for codex.
	ev3, sendErr := mgr.Send(context.Background(), roomID, "pivot now", []string{"all"})
	if sendErr != nil {
		t.Fatalf("send all while busy = %+v", sendErr)
	}
	wantDeliveries := []SendDelivery{
		{Head: "poo", Action: DeliverySteered},
		{Head: "codex", Action: DeliveryQueued},
	}
	if len(ev3.Deliveries) != 2 || ev3.Deliveries[0] != wantDeliveries[0] || ev3.Deliveries[1] != wantDeliveries[1] {
		t.Fatalf("mixed deliveries = %+v, want %+v", ev3.Deliveries, wantDeliveries)
	}
	if steers := driver.steerSnapshot(); len(steers) != 1 || steers[0].Head.Name != "poo" || steers[0].Text != "pivot now" {
		t.Fatalf("steers = %+v, want 1 steer on poo", steers)
	}
	page, getErr := mgr.Get(roomID, 0, 200, nil)
	if getErr != nil {
		t.Fatalf("Get: %+v", getErr)
	}
	if page.Room.Heads[1].QueuedCount != 1 {
		t.Fatalf("codex queued_count = %d, want 1", page.Room.Heads[1].QueuedCount)
	}

	// Abort ONLY poo; codex keeps running and still drains its queued follow-up!
	aborted, abortErr := mgr.Abort(context.Background(), roomID, "poo")
	if abortErr != nil || !aborted {
		t.Fatalf("Abort(poo) = %v, %+v", aborted, abortErr)
	}
	waitRoom(t, mgr, roomID, "poo aborted while codex stays working", func(p GetPage) bool {
		return p.Room.Heads[0].Status == StatusIdle && p.Room.Heads[1].Status == StatusWorking
	})
	close(releaseB1)
	<-startedB // codex drains queued follow-up
	finalPage := waitRoom(t, mgr, roomID, "codex drained follow-up", func(p GetPage) bool {
		return !p.Room.TurnActive && p.Room.Heads[1].QueuedCount == 0 && len(eventsByKind(p.Events, KindHeadOutput)) == 3
	})
	outputs := eventsByKind(finalPage.Events, KindHeadOutput)
	if !strings.Contains(outputs[2].Body, "pivot now") {
		t.Fatalf("drained follow-up output = %+v, want pivot now in prompt", outputs[2])
	}
	if cancels := driver.cancelSnapshot(); len(cancels) != 1 || cancels[0].Name != "poo" {
		t.Fatalf("cancels = %+v, want only poo", cancels)
	}
}

func TestRoomLateSteerFallsBackToStart(t *testing.T) {
	driver := &scriptedDriver{}
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	driver.behavior = func(ctx context.Context, _ *scriptedDriver, _ Head, _ string, _ HeadCallbacks) (PromptResult, error) {
		started <- struct{}{}
		<-release
		return PromptResult{FinalText: "done", StopReason: "end_turn"}, nil
	}
	var mgr *Manager
	var detail Detail
	driver.steerFn = func(_ context.Context, _ Head, _ string) error {
		// Simulate the run settling right as Steer hits poo.
		close(release)
		waitRoom(t, mgr, detail.RoomID, "first run settled", func(p GetPage) bool {
			return !p.Room.TurnActive
		})
		return notFoundError("run settled")
	}
	mgr = openTestManager(t, "", driver)
	detail = createTestRoom(t, mgr, CreateRequest{Heads: []HeadSpec{{Name: "poo", Harness: HarnessPoo}}})
	if _, err := mgr.Send(context.Background(), detail.RoomID, "first", []string{"poo"}); err != nil {
		t.Fatalf("first send: %+v", err)
	}
	<-started
	ev, err := mgr.Send(context.Background(), detail.RoomID, "late steer", []string{"poo"})
	if err != nil {
		t.Fatalf("late steer send: %+v", err)
	}
	if len(ev.Deliveries) != 1 || ev.Deliveries[0].Action != DeliveryStarted {
		t.Fatalf("late steer delivery = %+v, want started fallback", ev.Deliveries)
	}
	waitRoom(t, mgr, detail.RoomID, "second run settles", func(p GetPage) bool {
		return !p.Room.TurnActive && len(eventsByKind(p.Events, KindHeadOutput)) == 2
	})
}

func TestRoomRelayFoldsQueuedMessageIntoUpcomingTurn(t *testing.T) {
	driver := &scriptedDriver{}
	startedA := make(chan struct{}, 1)
	releaseA := make(chan struct{})
	driver.behavior = func(_ context.Context, _ *scriptedDriver, head Head, _ string, _ HeadCallbacks) (PromptResult, error) {
		if head.Name == "a" {
			startedA <- struct{}{}
			<-releaseA
			return PromptResult{FinalText: "a reply", StopReason: "end_turn"}, nil
		}
		return PromptResult{FinalText: "b reply", StopReason: "end_turn"}, nil
	}
	mgr := openTestManager(t, "", driver)
	detail := createTestRoom(t, mgr, CreateRequest{
		Name:           "relay",
		ParallelFanout: false,
		Heads:          []HeadSpec{{Name: "a", Harness: HarnessCodex}, {Name: "b", Harness: HarnessCodex}},
	})
	if _, err := mgr.Send(context.Background(), detail.RoomID, "initial", nil); err != nil {
		t.Fatalf("initial send: %+v", err)
	}
	<-startedA
	// Target b while b is waiting its relay turn behind a.
	ev, err := mgr.Send(context.Background(), detail.RoomID, "extra note for b", []string{"b"})
	if err != nil {
		t.Fatalf("send b during relay: %+v", err)
	}
	if len(ev.Deliveries) != 1 || ev.Deliveries[0] != (SendDelivery{Head: "b", Action: DeliveryQueued}) {
		t.Fatalf("relay wait delivery = %+v, want queued", ev.Deliveries)
	}
	close(releaseA)
	waitRoom(t, mgr, detail.RoomID, "relay completes", func(p GetPage) bool {
		return !p.Room.TurnActive && len(eventsByKind(p.Events, KindHeadOutput)) == 2
	})
	prompts := driver.promptSnapshot()
	if len(prompts) != 2 {
		t.Fatalf("prompt count = %d, want 2 (b must not double-run)", len(prompts))
	}
	if !strings.Contains(prompts[1].Prompt, "extra note for b") || !strings.Contains(prompts[1].Prompt, "a reply") {
		t.Fatalf("folded b prompt missing context:\n%s", prompts[1].Prompt)
	}
}

func TestRoomRemoveHeadRules(t *testing.T) {
	driver := &scriptedDriver{}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	driver.behavior = func(_ context.Context, _ *scriptedDriver, _ Head, _ string, _ HeadCallbacks) (PromptResult, error) {
		started <- struct{}{}
		<-release
		return PromptResult{FinalText: "done", StopReason: "end_turn"}, nil
	}
	mgr := openTestManager(t, "", driver)
	detail := createTestRoom(t, mgr, CreateRequest{
		Name: "shrink",
		Heads: []HeadSpec{
			{Name: "a", Harness: HarnessPoo},
			{Name: "b", Harness: HarnessCodex},
		},
	})
	if _, err := mgr.RemoveHead(context.Background(), detail.RoomID, "ghost"); err == nil || err.DataCode != DataNotFound {
		t.Fatalf("RemoveHead(ghost) = %+v, want not_found", err)
	}
	if _, err := mgr.Send(context.Background(), detail.RoomID, "work", []string{"b"}); err != nil {
		t.Fatalf("Send(b): %+v", err)
	}
	<-started
	if _, err := mgr.RemoveHead(context.Background(), detail.RoomID, "b"); err == nil || err.DataCode != DataBusy {
		t.Fatalf("RemoveHead(working b) = %+v, want busy", err)
	}
	close(release)
	waitRoom(t, mgr, detail.RoomID, "b idle", func(p GetPage) bool { return !p.Room.TurnActive })

	after, err := mgr.RemoveHead(context.Background(), detail.RoomID, "b")
	if err != nil || len(after.Heads) != 1 || after.Heads[0].Name != "a" {
		t.Fatalf("RemoveHead(b) = %+v, %+v", after, err)
	}
	if _, err := mgr.RemoveHead(context.Background(), detail.RoomID, "a"); err == nil || err.DataCode != DataInvalidParams {
		t.Fatalf("RemoveHead(last head) = %+v, want invalid_params", err)
	}
}

func TestRoomAttachedSessionHandoffSeedsPeerButSkipsSourceHead(t *testing.T) {
	root := t.TempDir()
	driver := &scriptedDriver{
		valid: map[string]struct{ Harness, WorkingDir string }{
			"sess-orig": {Harness: HarnessPoo, WorkingDir: "/tmp/work"},
		},
		handoffs: map[string]string{
			"sess-orig": "Attached session handoff (session sess-orig): User: fix cache bug",
		},
	}
	mgr := openTestManager(t, root, driver)
	detail := createTestRoom(t, mgr, CreateRequest{
		Name:           "promoted",
		ParallelFanout: true,
		Heads: []HeadSpec{
			{Name: "poo", SessionID: "sess-orig"},
			{Name: "codex", Harness: HarnessCodex},
		},
	})
	// Reopen manager from disk to ensure handoff_seeds persists across restarts.
	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}
	driver2 := &scriptedDriver{}
	mgr2 := openTestManager(t, root, driver2)
	if _, err := mgr2.Send(context.Background(), detail.RoomID, "continue together", nil); err != nil {
		t.Fatalf("Send after reopen: %+v", err)
	}
	waitRoom(t, mgr2, detail.RoomID, "both heads answer", func(p GetPage) bool {
		return !p.Room.TurnActive && len(eventsByKind(p.Events, KindHeadOutput)) == 2
	})
	prompts := driver2.promptSnapshot()
	promptPoo, okPoo := headPrompt(prompts, "poo", 0)
	promptCodex, okCodex := headPrompt(prompts, "codex", 0)
	if !okPoo || !okCodex {
		t.Fatalf("missing prompts: poo=%v codex=%v", okPoo, okCodex)
	}
	if strings.Contains(promptPoo, "Attached session handoff") {
		t.Fatalf("source head poo must not receive its own handoff seed:\n%s", promptPoo)
	}
	if !strings.Contains(promptCodex, "Attached session handoff (session sess-orig): User: fix cache bug") {
		t.Fatalf("peer head codex missing handoff seed:\n%s", promptCodex)
	}
}

func TestRoomFollowUpQueuedDuringAbortTeardownStillDrains(t *testing.T) {
	driver := &scriptedDriver{}
	started := make(chan int, 4)
	abortedSeen := make(chan struct{})
	finishTeardown := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	driver.behavior = func(ctx context.Context, _ *scriptedDriver, _ Head, prompt string, _ HeadCallbacks) (PromptResult, error) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		started <- n
		if n == 1 {
			<-ctx.Done()
			close(abortedSeen)
			<-finishTeardown
			return PromptResult{FinalText: "aborted partial"}, ctx.Err()
		}
		return PromptResult{FinalText: "ran: " + prompt, StopReason: "end_turn"}, nil
	}
	mgr := openTestManager(t, "", driver)
	detail := createTestRoom(t, mgr, CreateRequest{
		Name:  "teardown",
		Heads: []HeadSpec{{Name: "codex", Harness: HarnessCodex}},
	})
	if _, err := mgr.Send(context.Background(), detail.RoomID, "first", []string{"codex"}); err != nil {
		t.Fatalf("first send: %+v", err)
	}
	<-started
	if aborted, err := mgr.Abort(context.Background(), detail.RoomID, "codex"); err != nil || !aborted {
		t.Fatalf("Abort: %v, %+v", aborted, err)
	}
	<-abortedSeen
	// Queue a new follow-up while the aborted run is still tearing down.
	ev, err := mgr.Send(context.Background(), detail.RoomID, "after abort", []string{"codex"})
	if err != nil {
		t.Fatalf("send during teardown: %+v", err)
	}
	if len(ev.Deliveries) != 1 || ev.Deliveries[0].Action != DeliveryQueued {
		t.Fatalf("teardown send delivery = %+v, want queued", ev.Deliveries)
	}
	close(finishTeardown)
	if n := <-started; n != 2 {
		t.Fatalf("second run call index = %d, want 2", n)
	}
	page := waitRoom(t, mgr, detail.RoomID, "follow-up drained after abort", func(p GetPage) bool {
		return !p.Room.TurnActive && p.Room.Heads[0].QueuedCount == 0 && len(eventsByKind(p.Events, KindHeadOutput)) == 2
	})
	outputs := eventsByKind(page.Events, KindHeadOutput)
	if !strings.Contains(outputs[1].Body, "after abort") {
		t.Fatalf("second output = %+v, want after abort", outputs[1])
	}
}

func TestAddHeadDisposesCreatedSessionWhenRoomDeletedInFlight(t *testing.T) {
	driver := &scriptedDriver{}
	mgr := openTestManager(t, "", driver)
	detail := createTestRoom(t, mgr, CreateRequest{
		Name:  "delete-race",
		Heads: []HeadSpec{{Name: "a", Harness: HarnessPoo}},
	})
	inCreate := make(chan struct{})
	resumeCreate := make(chan struct{})
	driver.onCreate = func(_ string) {
		close(inCreate)
		<-resumeCreate
	}
	errCh := make(chan *EngineError, 1)
	go func() {
		_, _, err := mgr.AddHead(context.Background(), detail.RoomID, HeadSpec{Name: "b", Harness: HarnessCodex})
		errCh <- err
	}()
	<-inCreate
	if delErr := mgr.Delete(detail.RoomID); delErr != nil {
		t.Fatalf("Delete: %+v", delErr)
	}
	close(resumeCreate)
	if addErr := <-errCh; addErr == nil || addErr.DataCode != DataNotFound {
		t.Fatalf("AddHead after Delete = %+v, want not_found", addErr)
	}
	if closed := driver.closedSnapshot(); len(closed) != 1 || closed[0] != "sess-2" {
		t.Fatalf("closed orphaned sessions = %+v, want [sess-2]", closed)
	}
}
