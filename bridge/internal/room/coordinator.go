package room

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/platform"
)

const (
	defaultTurnTimeout = 15 * time.Minute
	defaultGetLimit    = 200
	maxGetLimit        = 1000
	maxRoomHeads       = 32
	maxQueuedFollowUps = 16
	closeWaitTimeout   = 15 * time.Second
)

// HeadCallbacks are the streaming hooks a head driver reports while prompting.
type HeadCallbacks struct {
	OnDelta              func(text string)
	OnTool               func(tool, status string)
	OnPermission         func(ask PendingAsk)
	OnPermissionResolved func(askID string)
}

// PromptResult is one head activation's outcome.
type PromptResult struct {
	FinalText  string
	StopReason string
	Blocked    bool
}

// HeadDriver lets the room engine drive real Derby sessions without importing
// poo or Avenor.
type HeadDriver interface {
	CreateHead(ctx context.Context, workingDir, projectID, roomID string, spec HeadSpec) (sessionID string, err error)
	ValidateExistingSession(ctx context.Context, sessionID string) (harness, workingDir string, err error)
	Prompt(ctx context.Context, head Head, prompt string, cb HeadCallbacks) (PromptResult, error)
	Cancel(ctx context.Context, head Head) error
	AnswerPermission(ctx context.Context, head Head, askID, decision string) (bool, error)
}

// Target is one connection the room engine can notify.
type Target interface {
	Notify(method string, params any) error
}

type sessionRoomBinder interface {
	BindSessionToRoom(sessionID, roomID string) error
}

type headSteerer interface {
	CanSteer(head Head) bool
	Steer(ctx context.Context, head Head, text string) error
}

type sessionHandoffReader interface {
	ReadSessionHandoff(ctx context.Context, sessionID, harness, workingDir string) (string, error)
}

type sessionCloser interface {
	CloseHeadSession(ctx context.Context, harness, sessionID string) error
}

// Options configures a room Manager.
type Options struct {
	StateRoot   string
	Driver      HeadDriver
	Clock       func() time.Time
	TurnTimeout time.Duration
	Logger      *slog.Logger
	NewID       func() string
}

// CreateRequest is the validated room creation input.
type CreateRequest struct {
	Name           string
	ProjectID      string
	WorkingDir     string
	Heads          []HeadSpec
	MaxDepth       int
	MaxAuto        int
	ParallelFanout bool
}

// Manager owns every durable room beneath one state root.
type Manager struct {
	roomsDir    string
	driver      HeadDriver
	clock       func() time.Time
	turnTimeout time.Duration
	logger      *slog.Logger
	newID       func() string
	rootCtx     context.Context
	cancel      context.CancelFunc
	syncDir     func(string) error
	afterSync   func()

	mu         sync.RWMutex
	rooms      map[string]*roomActor
	stagingIDs map[string]struct{}
	closed     bool
	wg         sync.WaitGroup
}

// NewManager opens existing non-deleted rooms and prepares the room store.
func NewManager(ctx context.Context, opts Options) (*Manager, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(opts.StateRoot) == "" {
		return nil, errors.New("room manager: state root is required")
	}
	if opts.Driver == nil {
		return nil, errors.New("room manager: head driver is required")
	}
	root, err := filepath.Abs(opts.StateRoot)
	if err != nil {
		return nil, fmt.Errorf("room manager: state root: %w", err)
	}
	roomsDir := filepath.Join(root, "rooms")
	if err := ensureRoomDir(roomsDir); err != nil {
		return nil, fmt.Errorf("room manager: rooms directory: %w", err)
	}
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	turnTimeout := opts.TurnTimeout
	if turnTimeout <= 0 {
		turnTimeout = defaultTurnTimeout
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	newID := opts.NewID
	if newID == nil {
		newID = func() string { return newRoomID(clock()) }
	}
	rootCtx, cancel := context.WithCancel(ctx)
	m := &Manager{
		roomsDir:    roomsDir,
		driver:      opts.Driver,
		clock:       clock,
		turnTimeout: turnTimeout,
		logger:      logger,
		newID:       newID,
		rootCtx:     rootCtx,
		cancel:      cancel,
		syncDir:     platform.SyncDir,
		rooms:       map[string]*roomActor{},
		stagingIDs:  map[string]struct{}{},
	}
	entries, err := os.ReadDir(roomsDir)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("room manager: read rooms: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(roomsDir, entry.Name())
		if id, staging := strings.CutPrefix(entry.Name(), creatingPrefix); staging && ValidRoomID(id) {
			if err := os.RemoveAll(dir); err != nil {
				logger.Warn("room: clean up interrupted creation", "room", id, "error", err)
			} else {
				logger.Debug("room: removed interrupted creation", "room", id)
			}
			continue
		}
		if !ValidRoomID(entry.Name()) {
			continue
		}
		meta, err := readRoomMeta(dir)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("room manager: open room %s: %w", entry.Name(), err)
		}
		if meta.RoomID != entry.Name() || !ValidRoomID(meta.RoomID) {
			cancel()
			return nil, fmt.Errorf("room manager: room %s meta names %q", entry.Name(), meta.RoomID)
		}
		if meta.Deleted {
			continue
		}
		if meta.MaxDepth <= 0 {
			meta.MaxDepth = DefaultMaxDepth
		}
		if meta.MaxAuto <= 0 {
			meta.MaxAuto = DefaultMaxAuto
		}
		for i := range meta.Heads {
			meta.Heads[i].Status = StatusIdle
			meta.Heads[i].ActiveTool = ""
		}
		journal, events, counts, nextSeq, err := openRoomJournal(dir)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("room manager: room %s journal: %w", entry.Name(), err)
		}
		actor := newRoomActor(m, dir, meta, journal, events, counts, nextSeq)
		m.rooms[meta.RoomID] = actor
	}
	return m, nil
}

func newRoomActor(m *Manager, dir string, meta roomMeta, journal *roomJournal, events []Event, counts map[string]int, nextSeq int64) *roomActor {
	return &roomActor{
		mgr:               m,
		dir:               dir,
		journal:           journal,
		meta:              meta,
		events:            events,
		counts:            counts,
		nextSeq:           nextSeq,
		activeRuns:        map[string]*headRun{},
		activeTurnCancels: map[*turnLaunch]context.CancelFunc{},
		relayReserved:     map[string]*relayGroup{},
		queues:            map[string][]queuedFollowUp{},
		addingHeads:       map[string]struct{}{},
		pendingAsks:       map[string]PendingAsk{},
		subs:              map[Target]struct{}{},
	}
}

// Close cancels active turns and waits for them to stop.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.cancel()
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-time.After(closeWaitTimeout):
		return errors.New("room manager: active turns did not stop")
	}
}

type headRun struct {
	head    Head
	ctx     context.Context
	cancel  context.CancelFunc
	aborted atomic.Bool
}

func newHeadRun(parent context.Context, head Head) *headRun {
	ctx, cancel := context.WithCancel(parent)
	return &headRun{head: head, ctx: ctx, cancel: cancel}
}

type relayGroup struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func newRelayGroup(parent context.Context) *relayGroup {
	ctx, cancel := context.WithCancel(parent)
	return &relayGroup{ctx: ctx, cancel: cancel}
}

type queuedFollowUp struct {
	event             Event
	addressedDirectly bool
}

type roomActor struct {
	mgr     *Manager
	dir     string
	journal *roomJournal

	mu                sync.Mutex
	notifyMu          sync.Mutex
	meta              roomMeta
	events            []Event
	counts            map[string]int
	nextSeq           int64
	activeTurns       int
	activeRuns        map[string]*headRun
	activeTurnCancels map[*turnLaunch]context.CancelFunc
	relayReserved     map[string]*relayGroup
	queues            map[string][]queuedFollowUp
	addingHeads       map[string]struct{}
	pendingAsks       map[string]PendingAsk
	pendingAskOrder   []string
	subs              map[Target]struct{}
}

func (m *Manager) driverCanSteer(head Head) bool {
	if steerer, ok := m.driver.(headSteerer); ok {
		return steerer.CanSteer(head)
	}
	return false
}

func (m *Manager) readSessionHandoff(ctx context.Context, sessionID, harness, workingDir string) string {
	reader, ok := m.driver.(sessionHandoffReader)
	if !ok || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	digest, err := reader.ReadSessionHandoff(ctx, sessionID, harness, workingDir)
	if err != nil {
		m.logger.Warn("room: read attached session handoff", "session", sessionID, "harness", harness, "error", err)
		return ""
	}
	return strings.TrimSpace(digest)
}

func (m *Manager) closeHeadSessionBestEffort(harness, sessionID string) {
	closer, ok := m.driver.(sessionCloser)
	if !ok || strings.TrimSpace(sessionID) == "" {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := closer.CloseHeadSession(closeCtx, harness, sessionID); err != nil {
		m.logger.Warn("room: dispose orphaned head session", "harness", harness, "session", sessionID, "error", err)
	}
}

func (m *Manager) beginTurn() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.wg.Add(1)
	return true
}

func (m *Manager) lookupActor(roomID string) (*roomActor, *EngineError) {
	if !ValidRoomID(roomID) {
		return nil, invalidParamsError("room_id must match rm-<26-char ULID>")
	}
	m.mu.RLock()
	closed := m.closed
	actor := m.rooms[roomID]
	m.mu.RUnlock()
	if closed {
		return nil, serviceUnavailableError("room manager is closed")
	}
	if actor == nil {
		return nil, notFoundError("room %q not found", roomID)
	}
	return actor, nil
}

// List returns every active non-deleted room summary, newest first.
func (m *Manager) List() []Summary {
	m.mu.RLock()
	actors := make([]*roomActor, 0, len(m.rooms))
	for _, actor := range m.rooms {
		actors = append(actors, actor)
	}
	m.mu.RUnlock()
	out := make([]Summary, 0, len(actors))
	for _, actor := range actors {
		actor.mu.Lock()
		if !actor.meta.Deleted {
			out = append(out, actor.summaryLocked())
		}
		actor.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RoomID > out[j].RoomID })
	return out
}

// Get returns one room detail and a journal page, optionally subscribing target.
func (m *Manager) Get(roomID string, afterSeq int64, limit int, watcher Target) (GetPage, *EngineError) {
	if afterSeq < 0 {
		return GetPage{}, invalidParamsError("after_seq must not be negative")
	}
	if limit < 0 {
		return GetPage{}, invalidParamsError("limit must not be negative")
	}
	if limit == 0 {
		limit = defaultGetLimit
	}
	if limit > maxGetLimit {
		limit = maxGetLimit
	}
	actor, err := m.lookupActor(roomID)
	if err != nil {
		return GetPage{}, err
	}
	actor.mu.Lock()
	defer actor.mu.Unlock()
	if actor.meta.Deleted {
		return GetPage{}, notFoundError("room %q not found", roomID)
	}
	if watcher != nil {
		if actor.subs == nil {
			actor.subs = map[Target]struct{}{}
		}
		actor.subs[watcher] = struct{}{}
	}
	filtered := make([]Event, 0)
	for _, ev := range actor.events {
		if ev.Seq > afterSeq {
			filtered = append(filtered, ev)
		}
	}
	hasMore := len(filtered) > limit
	if hasMore {
		filtered = filtered[:limit]
	}
	events := make([]Event, len(filtered))
	copy(events, filtered)
	nextSeq := afterSeq
	if len(events) > 0 {
		nextSeq = events[len(events)-1].Seq
	}
	return GetPage{
		Room:    actor.detailLocked(),
		Events:  events,
		NextSeq: nextSeq,
		HasMore: hasMore,
	}, nil
}

// Unwatch detaches one connection from every room it watches.
func (m *Manager) Unwatch(target Target) {
	if target == nil {
		return
	}
	m.mu.RLock()
	actors := make([]*roomActor, 0, len(m.rooms))
	for _, actor := range m.rooms {
		actors = append(actors, actor)
	}
	m.mu.RUnlock()
	for _, actor := range actors {
		actor.mu.Lock()
		delete(actor.subs, target)
		actor.mu.Unlock()
	}
}

func (m *Manager) reserveRoomID() (string, *EngineError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", serviceUnavailableError("room manager is closed")
	}
	id := m.newID()
	if !ValidRoomID(id) || m.rooms[id] != nil {
		return "", nil
	}
	if _, staged := m.stagingIDs[id]; staged {
		return "", nil
	}
	m.stagingIDs[id] = struct{}{}
	return id, nil
}

func (m *Manager) releaseRoomID(id string) {
	m.mu.Lock()
	delete(m.stagingIDs, id)
	m.mu.Unlock()
}

// The staging directory reserves the ID on disk while head creation runs without holding m.mu across I/O.
func (m *Manager) stageRoom() (string, string, *EngineError) {
	for i := 0; i < 32; i++ {
		id, err := m.reserveRoomID()
		if err != nil {
			return "", "", err
		}
		if id == "" {
			continue
		}
		if _, statErr := os.Lstat(filepath.Join(m.roomsDir, id)); statErr == nil {
			m.releaseRoomID(id)
			continue
		} else if !errors.Is(statErr, os.ErrNotExist) {
			m.releaseRoomID(id)
			return "", "", serviceUnavailableError("check room directory: %v", statErr)
		}
		dir := filepath.Join(m.roomsDir, creatingPrefix+id)
		if mkErr := createRoomDir(dir); errors.Is(mkErr, os.ErrExist) {
			m.releaseRoomID(id)
			continue
		} else if mkErr != nil {
			m.releaseRoomID(id)
			return "", "", serviceUnavailableError("create room directory: %v", mkErr)
		}
		return id, dir, nil
	}
	return "", "", serviceUnavailableError("could not allocate a room id")
}

// Create validates, creates head sessions, and persists a new room.
func (m *Manager) Create(ctx context.Context, req CreateRequest) (Detail, *EngineError) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return Detail{}, invalidParamsError("name is required")
	}
	workingDir := strings.TrimSpace(req.WorkingDir)
	if workingDir == "" || !filepath.IsAbs(workingDir) {
		return Detail{}, invalidParamsError("working_dir must be an absolute path")
	}
	if len(req.Heads) == 0 {
		return Detail{}, invalidParamsError("heads must contain at least one head")
	}
	if len(req.Heads) > maxRoomHeads {
		return Detail{}, invalidParamsError("heads must contain at most %d heads", maxRoomHeads)
	}
	maxDepth := req.MaxDepth
	if maxDepth < 0 {
		return Detail{}, invalidParamsError("max_depth must be positive")
	}
	if maxDepth == 0 {
		maxDepth = DefaultMaxDepth
	}
	maxAuto := req.MaxAuto
	if maxAuto < 0 {
		return Detail{}, invalidParamsError("max_auto must be positive")
	}
	if maxAuto == 0 {
		maxAuto = DefaultMaxAuto
	}
	seen := map[string]bool{}
	for _, spec := range req.Heads {
		if !ValidHeadName(spec.Name) {
			return Detail{}, invalidParamsError("invalid head name %q", spec.Name)
		}
		key := strings.ToLower(spec.Name)
		if seen[key] {
			return Detail{}, invalidParamsError("duplicate head name %q", spec.Name)
		}
		seen[key] = true
		if spec.SessionID == "" {
			if !ValidHarness(spec.Harness) {
				return Detail{}, invalidParamsError("head %q harness must be %q, %q, %q, or %q", spec.Name, HarnessPoo, HarnessAgy, HarnessClaude, HarnessCodex)
			}
		} else if spec.Harness != "" && !ValidHarness(spec.Harness) {
			return Detail{}, invalidParamsError("head %q harness must be %q, %q, %q, or %q", spec.Name, HarnessPoo, HarnessAgy, HarnessClaude, HarnessCodex)
		}
	}
	roomID, stagingDir, stageErr := m.stageRoom()
	if stageErr != nil {
		return Detail{}, stageErr
	}
	reservedID := roomID
	defer func() {
		if stagingDir != "" {
			if err := os.RemoveAll(stagingDir); err != nil {
				m.logger.Warn("room: clean up failed creation", "room", roomID, "error", err)
			}
		}
		if reservedID != "" {
			m.releaseRoomID(reservedID)
		}
	}()
	heads := make([]storedHead, 0, len(req.Heads))
	type attachedHandoff struct {
		sessionID string
		body      string
	}
	var attachedSessions []string
	var handoffs []attachedHandoff
	for _, spec := range req.Heads {
		head := storedHead{
			Name:      spec.Name,
			Harness:   spec.Harness,
			Model:     spec.Model,
			Reasoning: spec.Reasoning,
			Placement: spec.Placement,
			Role:      spec.Role,
			Status:    StatusIdle,
		}
		if spec.SessionID != "" {
			harnessName, sessionDir, err := m.driver.ValidateExistingSession(ctx, spec.SessionID)
			if err != nil {
				return Detail{}, asEngineError(err, DataUnavailable)
			}
			if harnessName == "" {
				harnessName = spec.Harness
			}
			if !ValidHarness(harnessName) {
				return Detail{}, invalidParamsError("head %q harness must be %q, %q, %q, or %q", spec.Name, HarnessPoo, HarnessAgy, HarnessClaude, HarnessCodex)
			}
			if spec.Harness != "" && spec.Harness != harnessName {
				return Detail{}, invalidParamsError("head %q harness %q does not match session harness %q", spec.Name, spec.Harness, harnessName)
			}
			head.Harness = harnessName
			head.SessionID = spec.SessionID
			attachedSessions = append(attachedSessions, spec.SessionID)
			dirForDigest := sessionDir
			if dirForDigest == "" {
				dirForDigest = workingDir
			}
			if digest := m.readSessionHandoff(ctx, spec.SessionID, harnessName, dirForDigest); digest != "" {
				handoffs = append(handoffs, attachedHandoff{sessionID: spec.SessionID, body: digest})
			}
		} else {
			sessionID, err := m.driver.CreateHead(ctx, workingDir, req.ProjectID, roomID, spec)
			if err != nil {
				return Detail{}, asEngineError(err, DataUnavailable)
			}
			if sessionID == "" {
				return Detail{}, serviceUnavailableError("head driver returned no session id for %q", spec.Name)
			}
			head.SessionID = sessionID
		}
		heads = append(heads, head)
	}
	now := m.clock().UTC().Format(time.RFC3339)
	meta := roomMeta{
		RoomID:         roomID,
		Name:           name,
		ProjectID:      req.ProjectID,
		WorkingDir:     workingDir,
		MaxDepth:       maxDepth,
		MaxAuto:        maxAuto,
		ParallelFanout: req.ParallelFanout,
		Heads:          heads,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	stagedEvents := []Event{}
	stagedCounts := map[string]int{}
	stagedNextSeq := int64(1)
	if len(handoffs) > 0 {
		stagedJournal := newRoomJournal(stagingDir)
		meta.HandoffSeeds = map[string]string{}
		for _, handoff := range handoffs {
			prefix := authorPrefix(KindSystem, AuthorSystem)
			count := stagedCounts[prefix] + 1
			ev := Event{
				ID:     prefix + strconv.Itoa(count),
				Seq:    stagedNextSeq,
				At:     now,
				Author: AuthorSystem,
				Kind:   KindSystem,
				Body:   handoff.body,
				Depth:  0,
			}
			if err := stagedJournal.append(ev); err != nil {
				return Detail{}, serviceUnavailableError("append handoff seed: %v", err)
			}
			stagedCounts[prefix] = count
			stagedNextSeq++
			stagedEvents = append(stagedEvents, ev)
			meta.HandoffSeeds[ev.ID] = handoff.sessionID
		}
	}
	if err := writeRoomMeta(stagingDir, &meta); err != nil {
		return Detail{}, serviceUnavailableError("write room metadata: %v", err)
	}
	roomDir := filepath.Join(m.roomsDir, roomID)
	actor := newRoomActor(m, roomDir, meta, newRoomJournal(roomDir), stagedEvents, stagedCounts, stagedNextSeq)
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return Detail{}, serviceUnavailableError("room manager is closed")
	}
	if err := os.Rename(stagingDir, roomDir); err != nil {
		return Detail{}, serviceUnavailableError("publish room: %v", err)
	}
	if err := m.syncDir(m.roomsDir); err != nil {
		if os.Rename(roomDir, stagingDir) != nil {
			stagingDir = ""
		}
		return Detail{}, serviceUnavailableError("sync rooms directory: %v", err)
	}
	if m.afterSync != nil {
		m.afterSync()
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		if os.Rename(roomDir, stagingDir) == nil {
			_ = m.syncDir(m.roomsDir)
		} else {
			stagingDir = ""
		}
		return Detail{}, serviceUnavailableError("room manager is closed")
	}
	delete(m.stagingIDs, roomID)
	m.rooms[roomID] = actor
	m.mu.Unlock()
	reservedID = ""
	stagingDir = ""
	if binder, ok := m.driver.(sessionRoomBinder); ok {
		for _, sessionID := range attachedSessions {
			if bindErr := binder.BindSessionToRoom(sessionID, roomID); bindErr != nil {
				m.logger.Warn("room: bind attached session", "room", roomID, "session", sessionID, "error", bindErr)
			}
		}
	}
	actor.mu.Lock()
	detail := actor.detailLocked()
	actor.mu.Unlock()
	return detail, nil
}

// AddHead creates or attaches one head; other heads may be working concurrently.
func (m *Manager) AddHead(ctx context.Context, roomID string, spec HeadSpec) (Detail, Head, *EngineError) {
	actor, err := m.lookupActor(roomID)
	if err != nil {
		return Detail{}, Head{}, err
	}
	if !ValidHeadName(spec.Name) {
		return Detail{}, Head{}, invalidParamsError("invalid head name %q", spec.Name)
	}
	if spec.SessionID == "" {
		if !ValidHarness(spec.Harness) {
			return Detail{}, Head{}, invalidParamsError("head %q harness must be %q, %q, %q, or %q", spec.Name, HarnessPoo, HarnessAgy, HarnessClaude, HarnessCodex)
		}
	} else if spec.Harness != "" && !ValidHarness(spec.Harness) {
		return Detail{}, Head{}, invalidParamsError("head %q harness must be %q, %q, %q, or %q", spec.Name, HarnessPoo, HarnessAgy, HarnessClaude, HarnessCodex)
	}
	key := strings.ToLower(spec.Name)
	actor.mu.Lock()
	if actor.meta.Deleted {
		actor.mu.Unlock()
		return Detail{}, Head{}, notFoundError("room %q not found", roomID)
	}
	if len(actor.meta.Heads)+len(actor.addingHeads) >= maxRoomHeads {
		actor.mu.Unlock()
		return Detail{}, Head{}, invalidParamsError("heads must contain at most %d heads", maxRoomHeads)
	}
	for _, head := range actor.meta.Heads {
		if strings.ToLower(head.Name) == key {
			actor.mu.Unlock()
			return Detail{}, Head{}, invalidParamsError("head name %q is already in use", spec.Name)
		}
	}
	if _, pending := actor.addingHeads[key]; pending {
		actor.mu.Unlock()
		return Detail{}, Head{}, invalidParamsError("head name %q is already in use", spec.Name)
	}
	actor.addingHeads[key] = struct{}{}
	workingDir := actor.meta.WorkingDir
	projectID := actor.meta.ProjectID
	actor.mu.Unlock()
	reservedName := true
	defer func() {
		if reservedName {
			actor.mu.Lock()
			delete(actor.addingHeads, key)
			actor.mu.Unlock()
		}
	}()
	head := storedHead{
		Name:      spec.Name,
		Harness:   spec.Harness,
		Model:     spec.Model,
		Reasoning: spec.Reasoning,
		Placement: spec.Placement,
		Role:      spec.Role,
		Status:    StatusIdle,
	}
	handoffBody := ""
	createdSession := false
	if spec.SessionID != "" {
		harnessName, sessionDir, validateErr := m.driver.ValidateExistingSession(ctx, spec.SessionID)
		if validateErr != nil {
			return Detail{}, Head{}, asEngineError(validateErr, DataUnavailable)
		}
		if harnessName == "" {
			harnessName = spec.Harness
		}
		if !ValidHarness(harnessName) {
			return Detail{}, Head{}, invalidParamsError("head %q harness must be %q, %q, %q, or %q", spec.Name, HarnessPoo, HarnessAgy, HarnessClaude, HarnessCodex)
		}
		if spec.Harness != "" && spec.Harness != harnessName {
			return Detail{}, Head{}, invalidParamsError("head %q harness %q does not match session harness %q", spec.Name, spec.Harness, harnessName)
		}
		head.Harness = harnessName
		head.SessionID = spec.SessionID
		dirForDigest := sessionDir
		if dirForDigest == "" {
			dirForDigest = workingDir
		}
		handoffBody = m.readSessionHandoff(ctx, spec.SessionID, harnessName, dirForDigest)
	} else {
		sessionID, createErr := m.driver.CreateHead(ctx, workingDir, projectID, roomID, spec)
		if createErr != nil {
			return Detail{}, Head{}, asEngineError(createErr, DataUnavailable)
		}
		if sessionID == "" {
			return Detail{}, Head{}, serviceUnavailableError("head driver returned no session id for %q", spec.Name)
		}
		head.SessionID = sessionID
		createdSession = true
	}
	actor.mu.Lock()
	delete(actor.addingHeads, key)
	reservedName = false
	if actor.meta.Deleted {
		actor.mu.Unlock()
		if createdSession {
			m.closeHeadSessionBestEffort(head.Harness, head.SessionID)
		}
		return Detail{}, Head{}, notFoundError("room %q not found", roomID)
	}
	actor.meta.Heads = append(actor.meta.Heads, head)
	actor.meta.UpdatedAt = m.clock().UTC().Format(time.RFC3339)
	handoffSeedID := ""
	if handoffBody != "" {
		sysPrefix := authorPrefix(KindSystem, AuthorSystem)
		handoffSeedID = sysPrefix + strconv.Itoa(actor.counts[sysPrefix]+2)
		if actor.meta.HandoffSeeds == nil {
			actor.meta.HandoffSeeds = map[string]string{}
		}
		actor.meta.HandoffSeeds[handoffSeedID] = head.SessionID
	}
	if err := writeRoomMeta(actor.dir, &actor.meta); err != nil {
		actor.meta.Heads = actor.meta.Heads[:len(actor.meta.Heads)-1]
		if handoffSeedID != "" {
			delete(actor.meta.HandoffSeeds, handoffSeedID)
		}
		actor.mu.Unlock()
		if createdSession {
			m.closeHeadSessionBestEffort(head.Harness, head.SessionID)
		}
		return Detail{}, Head{}, serviceUnavailableError("write room metadata: %v", err)
	}
	event, appendErr := actor.appendEventLocked(KindSystem, AuthorSystem, fmt.Sprintf("added head %s (%s)", head.Name, head.Harness), nil, nil, 0, "", "", nil)
	if appendErr != nil {
		actor.mu.Unlock()
		return Detail{}, Head{}, serviceUnavailableError("append room event: %v", appendErr)
	}
	var handoffEvent *Event
	if handoffBody != "" {
		ev, hErr := actor.appendEventLocked(KindSystem, AuthorSystem, handoffBody, nil, nil, 0, "", "", nil)
		if hErr != nil {
			actor.mu.Unlock()
			return Detail{}, Head{}, serviceUnavailableError("append handoff seed: %v", hErr)
		}
		handoffEvent = &ev
	}
	detail := actor.detailLocked()
	headCopy := actor.headViewLocked(head)
	actor.mu.Unlock()
	if spec.SessionID != "" {
		if binder, ok := m.driver.(sessionRoomBinder); ok {
			if bindErr := binder.BindSessionToRoom(spec.SessionID, roomID); bindErr != nil {
				m.logger.Warn("room: bind attached session", "room", roomID, "session", spec.SessionID, "error", bindErr)
			}
		}
	}
	actor.broadcast(EventHuman, EventNotification{RoomID: roomID, Event: event})
	if handoffEvent != nil {
		actor.broadcast(EventHuman, EventNotification{RoomID: roomID, Event: *handoffEvent})
	}
	actor.emitState()
	return detail, headCopy, nil
}

// RemoveHead detaches an idle head from the room while keeping at least one head.
func (m *Manager) RemoveHead(_ context.Context, roomID, headName string) (Detail, *EngineError) {
	if !ValidHeadName(headName) {
		return Detail{}, invalidParamsError("invalid head name %q", headName)
	}
	actor, err := m.lookupActor(roomID)
	if err != nil {
		return Detail{}, err
	}
	actor.mu.Lock()
	if actor.meta.Deleted {
		actor.mu.Unlock()
		return Detail{}, notFoundError("room %q not found", roomID)
	}
	idx := -1
	lower := strings.ToLower(headName)
	for i, head := range actor.meta.Heads {
		if strings.ToLower(head.Name) == lower {
			idx = i
			break
		}
	}
	if idx < 0 {
		actor.mu.Unlock()
		return Detail{}, notFoundError("head %q not found", headName)
	}
	if len(actor.meta.Heads) <= 1 {
		actor.mu.Unlock()
		return Detail{}, invalidParamsError("cannot remove the last head")
	}
	target := actor.meta.Heads[idx]
	if actor.activeRuns[target.Name] != nil || actor.relayReserved[target.Name] != nil ||
		len(actor.queues[target.Name]) > 0 ||
		target.Status == StatusWorking || target.Status == StatusWaiting {
		actor.mu.Unlock()
		return Detail{}, busyError("head %q is active; stop it first", target.Name)
	}
	previous := append([]storedHead(nil), actor.meta.Heads...)
	actor.meta.Heads = append(actor.meta.Heads[:idx], actor.meta.Heads[idx+1:]...)
	actor.meta.UpdatedAt = m.clock().UTC().Format(time.RFC3339)
	if writeErr := writeRoomMeta(actor.dir, &actor.meta); writeErr != nil {
		actor.meta.Heads = previous
		actor.mu.Unlock()
		return Detail{}, serviceUnavailableError("write room metadata: %v", writeErr)
	}
	delete(actor.queues, target.Name)
	event, appendErr := actor.appendEventLocked(KindSystem, AuthorSystem, fmt.Sprintf("removed head %s", target.Name), nil, nil, 0, "", "", nil)
	if appendErr != nil {
		actor.mu.Unlock()
		return Detail{}, serviceUnavailableError("append room event: %v", appendErr)
	}
	detail := actor.detailLocked()
	actor.mu.Unlock()
	actor.broadcast(EventHuman, EventNotification{RoomID: roomID, Event: event})
	actor.emitState()
	return detail, nil
}

type turnLaunch struct {
	ctx       context.Context
	cancel    context.CancelFunc
	parallel  bool
	preRuns   map[string]*headRun
	relay     *relayGroup
	targets   []string
	addressed bool
}

// Send appends the human input and routes per target: start idle heads,
// steer working steerable heads, or queue follow-ups for working/relaying heads.
func (m *Manager) Send(ctx context.Context, roomID, text string, targets []string) (Event, *EngineError) {
	if strings.TrimSpace(text) == "" {
		return Event{}, invalidParamsError("text is required")
	}
	actor, err := m.lookupActor(roomID)
	if err != nil {
		return Event{}, err
	}
	actor.mu.Lock()
	if actor.meta.Deleted {
		actor.mu.Unlock()
		return Event{}, notFoundError("room %q not found", roomID)
	}
	participants := make([]string, 0, len(actor.meta.Heads))
	for _, head := range actor.meta.Heads {
		participants = append(participants, head.Name)
	}
	resolved, targetErr := resolveTargets(targets, text, participants)
	if targetErr != nil {
		actor.mu.Unlock()
		return Event{}, targetErr
	}
	var steerCandidates []Head
	for _, name := range resolved {
		head, ok := actor.headLocked(name)
		if !ok {
			continue
		}
		if actor.activeRuns[name] != nil && m.driverCanSteer(head) {
			steerCandidates = append(steerCandidates, head)
			continue
		}
		if actor.activeRuns[name] != nil || actor.relayReserved[name] != nil || len(actor.queues[name]) > 0 {
			if len(actor.queues[name]) >= maxQueuedFollowUps {
				actor.mu.Unlock()
				return Event{}, busyError("head %q follow-up queue is full", name)
			}
		}
	}
	actor.mu.Unlock()

	steered := map[string]bool{}
	var steeredOrder []string
	recordDeliveredSteers := func() {
		if len(steeredOrder) == 0 {
			return
		}
		actor.mu.Lock()
		if !actor.meta.Deleted {
			deliveries := make([]SendDelivery, 0, len(steeredOrder))
			for _, name := range steeredOrder {
				deliveries = append(deliveries, SendDelivery{Head: name, Action: DeliverySteered})
			}
			if ev, appErr := actor.appendEventLocked(KindHumanInput, AuthorHuman, text, steeredOrder, nil, 0, "", "", deliveries); appErr == nil {
				actor.mu.Unlock()
				actor.broadcast(EventHuman, EventNotification{RoomID: roomID, Event: ev})
				return
			}
		}
		actor.mu.Unlock()
	}
	if len(steerCandidates) > 0 {
		if steerer, ok := m.driver.(headSteerer); ok {
			for _, head := range steerCandidates {
				steerErr := steerer.Steer(ctx, head, text)
				if steerErr == nil {
					steered[head.Name] = true
					steeredOrder = append(steeredOrder, head.Name)
					continue
				}
				engErr := asEngineError(steerErr, DataUnavailable)
				if engErr.DataCode == DataNotFound || engErr.DataCode == DataUnavailable {
					continue
				}
				recordDeliveredSteers()
				return Event{}, engErr
			}
		}
	}

	if !m.beginTurn() {
		recordDeliveredSteers()
		return Event{}, serviceUnavailableError("room manager is closed")
	}
	launched := false
	defer func() {
		if !launched {
			m.wg.Done()
		}
	}()

	actor.mu.Lock()
	if actor.meta.Deleted {
		actor.mu.Unlock()
		return Event{}, notFoundError("room %q not found", roomID)
	}
	var finalStart []string
	var finalQueue []string
	deliveries := make([]SendDelivery, 0, len(resolved))
	for _, name := range resolved {
		if _, ok := actor.headLocked(name); !ok {
			actor.mu.Unlock()
			recordDeliveredSteers()
			return Event{}, notFoundError("head %q not found", name)
		}
		if steered[name] {
			deliveries = append(deliveries, SendDelivery{Head: name, Action: DeliverySteered})
			continue
		}
		if actor.activeRuns[name] != nil || actor.relayReserved[name] != nil || len(actor.queues[name]) > 0 {
			if len(actor.queues[name]) >= maxQueuedFollowUps {
				actor.mu.Unlock()
				recordDeliveredSteers()
				return Event{}, busyError("head %q follow-up queue is full", name)
			}
			finalQueue = append(finalQueue, name)
			deliveries = append(deliveries, SendDelivery{Head: name, Action: DeliveryQueued})
			continue
		}
		finalStart = append(finalStart, name)
		deliveries = append(deliveries, SendDelivery{Head: name, Action: DeliveryStarted})
	}
	event, appendErr := actor.appendEventLocked(KindHumanInput, AuthorHuman, text, resolved, nil, 0, "", "", deliveries)
	if appendErr != nil {
		actor.mu.Unlock()
		recordDeliveredSteers()
		return Event{}, serviceUnavailableError("append room event: %v", appendErr)
	}
	addressedDirectly := len(resolved) < len(actor.meta.Heads)
	for _, name := range finalQueue {
		actor.queues[name] = append(actor.queues[name], queuedFollowUp{
			event:             event,
			addressedDirectly: addressedDirectly,
		})
	}
	var launch *turnLaunch
	if len(finalStart) > 0 {
		turnCtx, turnCancel := context.WithCancel(m.rootCtx)
		actor.activeTurns++
		parallel := actor.meta.ParallelFanout || len(finalStart) == 1
		launch = &turnLaunch{
			ctx:       turnCtx,
			cancel:    turnCancel,
			parallel:  parallel,
			targets:   finalStart,
			addressed: addressedDirectly,
		}
		actor.activeTurnCancels[launch] = turnCancel
		if parallel {
			launch.preRuns = make(map[string]*headRun, len(finalStart))
			for _, name := range finalStart {
				head, _ := actor.headLocked(name)
				run := newHeadRun(turnCtx, head)
				actor.activeRuns[name] = run
				actor.setHeadStatusLocked(name, StatusWorking, "")
				launch.preRuns[name] = run
			}
		} else {
			rg := newRelayGroup(turnCtx)
			launch.relay = rg
			for _, name := range finalStart {
				actor.relayReserved[name] = rg
			}
		}
	}
	actor.meta.UpdatedAt = m.clock().UTC().Format(time.RFC3339)
	if saveErr := writeRoomMeta(actor.dir, &actor.meta); saveErr != nil {
		m.logger.Warn("room send: write metadata", "room", roomID, "error", saveErr)
	}
	actor.mu.Unlock()
	actor.broadcast(EventHuman, EventNotification{RoomID: roomID, Event: event})
	actor.emitState()
	if launch != nil {
		launched = true
		go func() {
			defer m.wg.Done()
			actor.runTurn(launch, event)
		}()
	}
	return event, nil
}

// Abort cancels either one named head (and its queued follow-ups) or every active head in the room.
func (m *Manager) Abort(ctx context.Context, roomID, headName string) (bool, *EngineError) {
	if headName != "" && !ValidHeadName(headName) {
		return false, invalidParamsError("invalid head name %q", headName)
	}
	actor, err := m.lookupActor(roomID)
	if err != nil {
		return false, err
	}
	aborted, heads, abortErr := actor.abortTurn(headName)
	if abortErr != nil {
		return false, abortErr
	}
	if !aborted {
		return false, nil
	}
	actor.emitState()
	actor.cancelHeads(ctx, heads)
	return true, nil
}

func (a *roomActor) abortTurn(headName string) (bool, []Head, *EngineError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.meta.Deleted {
		return false, nil, notFoundError("room %q not found", a.meta.RoomID)
	}
	if headName != "" {
		head, ok := a.headFoldLocked(headName)
		if !ok {
			return false, nil, notFoundError("head %q not found", headName)
		}
		var heads []Head
		aborted := false
		if run := a.activeRuns[head.Name]; run != nil {
			run.aborted.Store(true)
			run.cancel()
			heads = append(heads, head)
			aborted = true
		}
		if _, reserved := a.relayReserved[head.Name]; reserved {
			delete(a.relayReserved, head.Name)
			aborted = true
		}
		if len(a.queues[head.Name]) > 0 {
			delete(a.queues, head.Name)
			aborted = true
		}
		a.clearPendingAsksForHeadLocked(head.Name)
		return aborted, heads, nil
	}
	heads, aborted := a.cancelAllActiveLocked()
	return aborted, heads, nil
}

func (a *roomActor) cancelAllActiveLocked() ([]Head, bool) {
	aborted := a.activeTurns > 0 || len(a.activeRuns) > 0 || len(a.relayReserved) > 0
	for _, cancel := range a.activeTurnCancels {
		cancel()
	}
	heads := make([]Head, 0, len(a.activeRuns))
	for _, head := range a.meta.Heads {
		if run := a.activeRuns[head.Name]; run != nil {
			run.aborted.Store(true)
			run.cancel()
			heads = append(heads, head.toHead())
		}
	}
	seenRelays := map[*relayGroup]bool{}
	for name, rg := range a.relayReserved {
		if !seenRelays[rg] {
			seenRelays[rg] = true
			rg.cancel()
		}
		delete(a.relayReserved, name)
	}
	for name, q := range a.queues {
		if len(q) > 0 {
			aborted = true
		}
		delete(a.queues, name)
	}
	a.pendingAsks = map[string]PendingAsk{}
	a.pendingAskOrder = nil
	return heads, aborted
}

func (a *roomActor) cancelHeads(ctx context.Context, heads []Head) {
	if len(heads) == 0 {
		return
	}
	cancelCtx := ctx
	var cancel context.CancelFunc
	if cancelCtx == nil {
		cancelCtx = context.Background()
	}
	cancelCtx, cancel = context.WithTimeout(cancelCtx, 5*time.Second)
	defer cancel()
	for _, head := range heads {
		if err := a.mgr.driver.Cancel(cancelCtx, head); err != nil {
			a.mgr.logger.Warn("room: cancel head", "head", head.Name, "error", err)
		}
	}
}

// AnswerPermission routes one operator permission decision back to its head.
func (m *Manager) AnswerPermission(ctx context.Context, roomID, headName, askID, decision string) (bool, *EngineError) {
	if decision != "allow" && decision != "deny" {
		return false, invalidParamsError("decision must be %q or %q", "allow", "deny")
	}
	if strings.TrimSpace(headName) == "" || strings.TrimSpace(askID) == "" {
		return false, invalidParamsError("head and ask_id are required")
	}
	actor, err := m.lookupActor(roomID)
	if err != nil {
		return false, err
	}
	actor.mu.Lock()
	if actor.meta.Deleted {
		actor.mu.Unlock()
		return false, notFoundError("room %q not found", roomID)
	}
	ask, ok := actor.pendingAsks[pendingAskKey(headName, askID)]
	if !ok {
		actor.mu.Unlock()
		return false, nil
	}
	head, ok := actor.headLocked(ask.Head)
	if !ok {
		actor.mu.Unlock()
		return false, nil
	}
	actor.mu.Unlock()
	resolved, answerErr := m.driver.AnswerPermission(ctx, head, askID, decision)
	if answerErr != nil {
		return false, asEngineError(answerErr, DataUnavailable)
	}
	if !resolved {
		return false, nil
	}
	actor.mu.Lock()
	actor.resolvePendingAskLocked(ask.Head, askID)
	actor.mu.Unlock()
	actor.emitState()
	return true, nil
}

// Delete aborts any active turn, tombstones the room, and unlists it.
func (m *Manager) Delete(roomID string) *EngineError {
	actor, err := m.lookupActor(roomID)
	if err != nil {
		return err
	}
	actor.mu.Lock()
	if actor.meta.Deleted {
		actor.mu.Unlock()
		return notFoundError("room %q not found", roomID)
	}
	actor.meta.Deleted = true
	actor.meta.UpdatedAt = m.clock().UTC().Format(time.RFC3339)
	if writeErr := writeRoomMeta(actor.dir, &actor.meta); writeErr != nil {
		actor.meta.Deleted = false
		actor.mu.Unlock()
		return serviceUnavailableError("write room metadata: %v", writeErr)
	}
	active, _ := actor.cancelAllActiveLocked()
	actor.subs = map[Target]struct{}{}
	actor.mu.Unlock()
	m.mu.Lock()
	delete(m.rooms, roomID)
	m.mu.Unlock()
	actor.cancelHeads(context.Background(), active)
	return nil
}

func resolveTargets(explicit []string, text string, participants []string) ([]string, *EngineError) {
	if len(participants) == 0 {
		return nil, invalidParamsError("room has no heads")
	}
	if len(explicit) == 0 {
		return ParseHumanTargets(text, participants), nil
	}
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, raw := range explicit {
		name := strings.TrimSpace(raw)
		if name == "" {
			return nil, invalidParamsError("targets must not contain empty names")
		}
		lower := strings.ToLower(name)
		if lower == "all" || lower == "room" {
			for _, participant := range participants {
				key := strings.ToLower(participant)
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, participant)
			}
			continue
		}
		matched := ""
		for _, participant := range participants {
			if strings.ToLower(participant) == lower {
				matched = participant
				break
			}
		}
		if matched == "" {
			return nil, invalidParamsError("unknown target %q", raw)
		}
		key := strings.ToLower(matched)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, matched)
	}
	if len(out) == 0 {
		return nil, invalidParamsError("targets must name at least one head")
	}
	return out, nil
}

func pendingAskKey(head, askID string) string { return head + "\x00" + askID }

func (a *roomActor) headLocked(name string) (Head, bool) {
	for _, head := range a.meta.Heads {
		if head.Name == name {
			return head.toHead(), true
		}
	}
	return Head{}, false
}

func (a *roomActor) headFoldLocked(name string) (Head, bool) {
	lower := strings.ToLower(name)
	for _, head := range a.meta.Heads {
		if strings.ToLower(head.Name) == lower {
			return head.toHead(), true
		}
	}
	return Head{}, false
}

func (a *roomActor) setHeadStatusLocked(name, status, activeTool string) bool {
	for i := range a.meta.Heads {
		if a.meta.Heads[i].Name != name {
			continue
		}
		a.meta.Heads[i].Status = status
		a.meta.Heads[i].ActiveTool = activeTool
		return true
	}
	return false
}

func (a *roomActor) hasQueuedLocked() bool {
	for _, q := range a.queues {
		if len(q) > 0 {
			return true
		}
	}
	return false
}

func (a *roomActor) turnActiveLocked() bool {
	return a.activeTurns > 0 || len(a.activeRuns) > 0 || len(a.relayReserved) > 0 || a.hasQueuedLocked()
}

func (a *roomActor) activeHeadsLocked() []string {
	out := make([]string, 0, len(a.activeRuns))
	for _, head := range a.meta.Heads {
		if a.activeRuns[head.Name] != nil {
			out = append(out, head.Name)
		}
	}
	return out
}

func (a *roomActor) headViewLocked(stored storedHead) Head {
	head := stored.toHead()
	head.Steer = a.mgr.driverCanSteer(head)
	head.QueuedCount = len(a.queues[head.Name])
	return head
}

func (a *roomActor) headsSnapshotLocked() []Head {
	heads := make([]Head, len(a.meta.Heads))
	for i, stored := range a.meta.Heads {
		heads[i] = a.headViewLocked(stored)
	}
	return heads
}

func (a *roomActor) setPendingAskLocked(ask PendingAsk) {
	key := pendingAskKey(ask.Head, ask.AskID)
	if _, exists := a.pendingAsks[key]; !exists {
		a.pendingAskOrder = append(a.pendingAskOrder, key)
	}
	a.pendingAsks[key] = ask
	a.setHeadStatusLocked(ask.Head, StatusWaiting, "")
}

func (a *roomActor) resolvePendingAskLocked(head, askID string) bool {
	key := pendingAskKey(head, askID)
	if _, ok := a.pendingAsks[key]; !ok {
		return false
	}
	delete(a.pendingAsks, key)
	out := a.pendingAskOrder[:0]
	for _, existing := range a.pendingAskOrder {
		if existing != key {
			out = append(out, existing)
		}
	}
	clear(a.pendingAskOrder[len(out):])
	a.pendingAskOrder = out
	status := StatusIdle
	if a.activeRuns[head] != nil {
		status = StatusWorking
		for _, ask := range a.pendingAsks {
			if ask.Head == head {
				status = StatusWaiting
				break
			}
		}
	}
	a.setHeadStatusLocked(head, status, "")
	return true
}

func (a *roomActor) clearPendingAsksForHeadLocked(head string) {
	out := a.pendingAskOrder[:0]
	for _, key := range a.pendingAskOrder {
		if ask, ok := a.pendingAsks[key]; ok && ask.Head == head {
			delete(a.pendingAsks, key)
			continue
		}
		out = append(out, key)
	}
	clear(a.pendingAskOrder[len(out):])
	a.pendingAskOrder = out
}

func (a *roomActor) pendingAsksLocked() []PendingAsk {
	out := make([]PendingAsk, 0, len(a.pendingAskOrder))
	for _, key := range a.pendingAskOrder {
		if ask, ok := a.pendingAsks[key]; ok {
			out = append(out, ask)
		}
	}
	return out
}

func (a *roomActor) detailLocked() Detail {
	return Detail{
		RoomID:         a.meta.RoomID,
		Name:           a.meta.Name,
		ProjectID:      a.meta.ProjectID,
		WorkingDir:     a.meta.WorkingDir,
		MaxDepth:       a.meta.MaxDepth,
		MaxAuto:        a.meta.MaxAuto,
		ParallelFanout: a.meta.ParallelFanout,
		Heads:          a.headsSnapshotLocked(),
		TurnActive:     a.turnActiveLocked(),
		ActiveHeads:    a.activeHeadsLocked(),
		PendingAsks:    a.pendingAsksLocked(),
		CreatedAt:      a.meta.CreatedAt,
		UpdatedAt:      a.meta.UpdatedAt,
	}
}

func (a *roomActor) summaryLocked() Summary {
	heads := a.headsSnapshotLocked()
	return Summary{
		RoomID:             a.meta.RoomID,
		Name:               a.meta.Name,
		ProjectID:          a.meta.ProjectID,
		WorkingDir:         a.meta.WorkingDir,
		HeadCount:          len(heads),
		Heads:              heads,
		TurnActive:         a.turnActiveLocked(),
		PendingPermissions: len(a.pendingAsks),
		CreatedAt:          a.meta.CreatedAt,
		UpdatedAt:          a.meta.UpdatedAt,
	}
}

func (a *roomActor) stateNotificationLocked() StateNotification {
	return StateNotification{
		RoomID:      a.meta.RoomID,
		Heads:       a.headsSnapshotLocked(),
		TurnActive:  a.turnActiveLocked(),
		ActiveHeads: a.activeHeadsLocked(),
		PendingAsks: a.pendingAsksLocked(),
	}
}

func (a *roomActor) emitState() {
	a.mu.Lock()
	state := a.stateNotificationLocked()
	a.mu.Unlock()
	a.broadcast(EventState, state)
}

func (a *roomActor) broadcast(method string, params any) {
	a.notifyMu.Lock()
	defer a.notifyMu.Unlock()
	a.mu.Lock()
	targets := make([]Target, 0, len(a.subs))
	for target := range a.subs {
		targets = append(targets, target)
	}
	a.mu.Unlock()
	for _, target := range targets {
		if err := target.Notify(method, params); err != nil {
			a.mu.Lock()
			delete(a.subs, target)
			a.mu.Unlock()
		}
	}
}

func (a *roomActor) appendEventLocked(kind, author, body string, targets, parents []string, depth int, mode, stopReason string, deliveries []SendDelivery) (Event, error) {
	prefix := authorPrefix(kind, author)
	count := a.counts[prefix] + 1
	seq := a.nextSeq
	event := Event{
		ID:         prefix + strconv.Itoa(count),
		Seq:        seq,
		At:         a.mgr.clock().UTC().Format(time.RFC3339),
		Author:     author,
		Kind:       kind,
		Body:       body,
		Targets:    append([]string(nil), targets...),
		Parents:    append([]string(nil), parents...),
		Depth:      depth,
		Mode:       mode,
		StopReason: stopReason,
		Deliveries: append([]SendDelivery(nil), deliveries...),
	}
	if len(event.Targets) == 0 {
		event.Targets = nil
	}
	if len(event.Parents) == 0 {
		event.Parents = nil
	}
	if len(event.Deliveries) == 0 {
		event.Deliveries = nil
	}
	if err := a.journal.append(event); err != nil {
		return Event{}, err
	}
	a.counts[prefix] = count
	a.nextSeq = seq + 1
	a.events = append(a.events, event)
	return event, nil
}

func (a *roomActor) appendEvent(kind, author, body string, targets, parents []string, depth int, mode, stopReason string) (Event, error) {
	a.mu.Lock()
	roomID := a.meta.RoomID
	event, err := a.appendEventLocked(kind, author, body, targets, parents, depth, mode, stopReason, nil)
	a.mu.Unlock()
	if err != nil {
		return Event{}, err
	}
	a.broadcast(EventHuman, EventNotification{RoomID: roomID, Event: event})
	return event, nil
}

func (a *roomActor) appendGovernor(body string, depth int) {
	if _, err := a.appendEvent(KindGovernor, AuthorRoom, body, nil, nil, depth, "", ""); err != nil {
		a.mgr.logger.Error("room: append governor event", "room", a.meta.RoomID, "error", err)
	}
}

func (a *roomActor) eventsSnapshot() []Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Event, len(a.events))
	copy(out, a.events)
	return out
}

func (a *roomActor) headSnapshot(name string) (Head, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.headLocked(name)
}

func (a *roomActor) projectionSnapshot() Projection {
	a.mu.Lock()
	defer a.mu.Unlock()
	heads := make([]Head, len(a.meta.Heads))
	for i, stored := range a.meta.Heads {
		heads[i] = stored.toHead()
	}
	var seeds map[string]string
	if len(a.meta.HandoffSeeds) > 0 {
		seeds = make(map[string]string, len(a.meta.HandoffSeeds))
		for k, v := range a.meta.HandoffSeeds {
			seeds[k] = v
		}
	}
	return Projection{
		RoomName:     a.meta.Name,
		WorkingDir:   a.meta.WorkingDir,
		Heads:        heads,
		HandoffSeeds: seeds,
	}
}

func (a *roomActor) headCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.meta.Heads)
}

func (a *roomActor) eventByID(id string) (Event, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, ev := range a.events {
		if ev.ID == id {
			return ev, true
		}
	}
	return Event{}, false
}

func (a *roomActor) runTurn(launch *turnLaunch, humanEvent Event) {
	defer a.finishTurn(launch)
	a.mu.Lock()
	roomParallel := a.meta.ParallelFanout
	a.mu.Unlock()
	label := "relay"
	if roomParallel {
		label = "parallel"
	}
	a.appendGovernor(fmt.Sprintf("fanout -> %s (%s)", strings.Join(launch.targets, ", "), label), 0)
	settled, aborted := a.runInitialRound(launch, humanEvent)
	if aborted || launch.ctx.Err() != nil {
		a.appendGovernor("aborted", 0)
		return
	}
	if blocked, ok := firstBlocked(settled); ok {
		a.appendGovernor(fmt.Sprintf("return to human (head %s ended %s)", blocked.Participant, blockedReason(blocked)), 0)
		return
	}
	a.mu.Lock()
	maxDepth := a.meta.MaxDepth
	maxAuto := a.meta.MaxAuto
	a.mu.Unlock()
	reactedTo := map[string]bool{}
	depth := 0
	budget := maxAuto
	for {
		if launch.ctx.Err() != nil {
			a.appendGovernor("aborted", depth)
			return
		}
		a.mu.Lock()
		deleted := a.meta.Deleted
		participants := make([]string, 0, len(a.meta.Heads))
		for _, head := range a.meta.Heads {
			participants = append(participants, head.Name)
		}
		a.mu.Unlock()
		if deleted {
			return
		}
		decision := (MarkerGovernor{}).Decide(GovernorState{
			HumanInput:      humanEvent.Body,
			Participants:    participants,
			Settled:         settled,
			ReactedTo:       reactedTo,
			Depth:           depth,
			BudgetRemaining: budget,
			MaxDepth:        maxDepth,
		})
		if len(decision.Activate) == 0 {
			a.appendGovernor(fmt.Sprintf("return to human (%s)", decision.Reason), depth)
			return
		}
		idleTargets := a.filterIdleHeads(decision.Activate)
		if len(idleTargets) == 0 {
			a.appendGovernor("return to human (requested peer busy)", depth)
			return
		}
		a.appendGovernor(fmt.Sprintf("activate %s mode=%s: %s", strings.Join(idleTargets, ", "), decision.Mode, decision.Reason), depth)
		speaker, ok := a.eventByID(decision.SpeakerEventID)
		if !ok {
			a.appendGovernor(fmt.Sprintf("return to human (%s)", "speaker event missing"), depth)
			return
		}
		reactedTo[decision.SpeakerEventID] = true
		budget -= len(idleTargets)
		nextDepth := depth + 1
		roundSettled, roundAborted := a.runReactRound(launch.ctx, speaker, idleTargets, decision.Mode, nextDepth, []string{speaker.ID, humanEvent.ID}, decision.Parallel)
		settled = append(settled, roundSettled...)
		depth = nextDepth
		if roundAborted || launch.ctx.Err() != nil {
			a.appendGovernor("aborted", depth)
			return
		}
		if blocked, ok := firstBlocked(roundSettled); ok {
			a.appendGovernor(fmt.Sprintf("return to human (head %s ended %s)", blocked.Participant, blockedReason(blocked)), depth)
			return
		}
	}
}

func (a *roomActor) filterIdleHeads(names []string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(names))
	for _, name := range names {
		if _, ok := a.headLocked(name); !ok {
			continue
		}
		if a.activeRuns[name] != nil || a.relayReserved[name] != nil || len(a.queues[name]) > 0 {
			continue
		}
		out = append(out, name)
	}
	return out
}

func firstBlocked(settled []Activation) (Activation, bool) {
	for _, activation := range settled {
		if activation.Blocked {
			return activation, true
		}
	}
	return Activation{}, false
}

func blockedReason(activation Activation) string {
	if strings.TrimSpace(activation.StopReason) != "" {
		return activation.StopReason
	}
	return "blocked"
}

func (a *roomActor) finishTurn(launch *turnLaunch) {
	a.mu.Lock()
	roomID := a.meta.RoomID
	if launch != nil {
		delete(a.activeTurnCancels, launch)
		if launch.cancel != nil {
			launch.cancel()
		}
		for name, run := range launch.preRuns {
			if a.activeRuns[name] == run {
				delete(a.activeRuns, name)
				a.setHeadStatusLocked(name, StatusIdle, "")
			}
			run.cancel()
		}
		if launch.relay != nil {
			for name, rg := range a.relayReserved {
				if rg == launch.relay {
					delete(a.relayReserved, name)
				}
			}
			launch.relay.cancel()
		}
	}
	if a.activeTurns > 0 {
		a.activeTurns--
	}
	allIdle := !a.turnActiveLocked()
	if allIdle {
		for i := range a.meta.Heads {
			head := &a.meta.Heads[i]
			if head.Status == StatusWorking || head.Status == StatusWaiting {
				head.Status = StatusIdle
			}
			head.ActiveTool = ""
		}
		a.meta.UpdatedAt = a.mgr.clock().UTC().Format(time.RFC3339)
		if err := writeRoomMeta(a.dir, &a.meta); err != nil {
			a.mgr.logger.Warn("room: write metadata after turn", "room", roomID, "error", err)
		}
	}
	a.mu.Unlock()
	a.emitState()
}

func (a *roomActor) runInitialRound(launch *turnLaunch, humanEvent Event) ([]Activation, bool) {
	proj := a.projectionSnapshot()
	if launch.parallel {
		snapshot := a.eventsSnapshot()
		heads := make([]Head, len(launch.targets))
		prompts := make([]string, len(launch.targets))
		for i, name := range launch.targets {
			head, ok := headFromSlice(proj.Heads, name)
			if !ok {
				continue
			}
			heads[i] = head
			prompts[i] = FanoutPrompt(proj, head, snapshot, humanEvent, launch.addressed)
		}
		results := make([][]Activation, len(launch.targets))
		var anyAborted atomic.Bool
		var wg sync.WaitGroup
		for i, name := range launch.targets {
			run := launch.preRuns[name]
			if heads[i].Name == "" || run == nil {
				results[i] = []Activation{{Participant: name, Mode: ModeAnswer, Depth: 0, StopReason: "unknown head", Blocked: true}}
				continue
			}
			wg.Add(1)
			go func(index int, head Head, prompt string, preRun *headRun) {
				defer wg.Done()
				act, aborted := a.activateOne(preRun, head, prompt, ModeAnswer, 0, []string{humanEvent.ID})
				out := []Activation{act}
				extra, qAborted := a.drainHeadQueue(head.Name)
				out = append(out, extra...)
				if aborted || qAborted {
					anyAborted.Store(true)
				}
				results[index] = out
			}(i, heads[i], prompts[i], run)
		}
		wg.Wait()
		settled := make([]Activation, 0, len(launch.targets))
		for _, slice := range results {
			settled = append(settled, slice...)
		}
		return settled, anyAborted.Load()
	}

	// Serial relay: transition each target from relayReserved -> activeRuns one at a time.
	rg := launch.relay
	settled := make([]Activation, 0, len(launch.targets))
	aborted := false
	for _, name := range launch.targets {
		if rg.ctx.Err() != nil {
			aborted = true
			break
		}
		run, head, folded, ok := a.claimRelayHead(rg, name)
		if !ok {
			if rg.ctx.Err() != nil {
				aborted = true
				break
			}
			continue
		}
		proj = a.projectionSnapshot()
		events := a.eventsSnapshot()
		trigger := humanEvent
		parents := []string{humanEvent.ID}
		addressed := launch.addressed
		for _, q := range folded {
			parents = append(parents, q.event.ID)
			trigger = q.event
			if q.addressedDirectly {
				addressed = true
			}
		}
		prompt := FanoutPrompt(proj, head, events, trigger, addressed)
		act, headAborted := a.activateOne(run, head, prompt, ModeAnswer, 0, parents)
		settled = append(settled, act)
		extra, qAborted := a.drainHeadQueue(head.Name)
		settled = append(settled, extra...)
		if (headAborted || qAborted) && rg.ctx.Err() != nil {
			aborted = true
			break
		}
	}
	return settled, aborted
}

func (a *roomActor) claimRelayHead(rg *relayGroup, name string) (*headRun, Head, []queuedFollowUp, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.meta.Deleted || rg.ctx.Err() != nil {
		return nil, Head{}, nil, false
	}
	if a.relayReserved[name] != rg {
		return nil, Head{}, nil, false
	}
	delete(a.relayReserved, name)
	head, ok := a.headLocked(name)
	if !ok || a.activeRuns[name] != nil {
		return nil, Head{}, nil, false
	}
	folded := a.queues[name]
	delete(a.queues, name)
	run := newHeadRun(rg.ctx, head)
	a.activeRuns[name] = run
	a.setHeadStatusLocked(name, StatusWorking, "")
	return run, head, folded, true
}

func (a *roomActor) reserveHeadRun(parent context.Context, name string) (*headRun, Head, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.meta.Deleted || parent.Err() != nil {
		return nil, Head{}, false
	}
	head, ok := a.headLocked(name)
	if !ok || a.activeRuns[name] != nil || a.relayReserved[name] != nil || len(a.queues[name]) > 0 {
		return nil, Head{}, false
	}
	run := newHeadRun(parent, head)
	a.activeRuns[name] = run
	a.setHeadStatusLocked(name, StatusWorking, "")
	return run, head, true
}

func (a *roomActor) popQueuedFollowUp(name string) (*headRun, Head, queuedFollowUp, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.meta.Deleted || a.mgr.rootCtx.Err() != nil {
		return nil, Head{}, queuedFollowUp{}, false
	}
	q := a.queues[name]
	if len(q) == 0 {
		return nil, Head{}, queuedFollowUp{}, false
	}
	head, ok := a.headLocked(name)
	if !ok || a.activeRuns[name] != nil || a.relayReserved[name] != nil {
		return nil, Head{}, queuedFollowUp{}, false
	}
	item := q[0]
	if len(q) == 1 {
		delete(a.queues, name)
	} else {
		a.queues[name] = q[1:]
	}
	run := newHeadRun(a.mgr.rootCtx, head)
	a.activeRuns[name] = run
	a.setHeadStatusLocked(name, StatusWorking, "")
	return run, head, item, true
}

func (a *roomActor) drainHeadQueue(name string) ([]Activation, bool) {
	var settled []Activation
	anyAborted := false
	for {
		run, head, item, ok := a.popQueuedFollowUp(name)
		if !ok {
			return settled, anyAborted
		}
		proj := a.projectionSnapshot()
		events := a.eventsSnapshot()
		prompt := FanoutPrompt(proj, head, events, item.event, item.addressedDirectly)
		act, aborted := a.activateOne(run, head, prompt, ModeAnswer, 0, []string{item.event.ID})
		settled = append(settled, act)
		if aborted {
			anyAborted = true
		}
	}
}

func (a *roomActor) runReactRound(turnCtx context.Context, trigger Event, targets []string, mode string, depth int, parents []string, parallel bool) ([]Activation, bool) {
	if turnCtx.Err() != nil {
		return nil, true
	}
	proj := a.projectionSnapshot()
	if parallel {
		snapshot := a.eventsSnapshot()
		runs := make([]*headRun, len(targets))
		heads := make([]Head, len(targets))
		prompts := make([]string, len(targets))
		for i, name := range targets {
			run, head, ok := a.reserveHeadRun(turnCtx, name)
			if !ok {
				continue
			}
			runs[i] = run
			heads[i] = head
			prompts[i] = PeerPrompt(proj, head, snapshot, trigger)
		}
		results := make([][]Activation, len(targets))
		var anyAborted atomic.Bool
		var wg sync.WaitGroup
		for i := range targets {
			if runs[i] == nil {
				continue
			}
			wg.Add(1)
			go func(index int, run *headRun, head Head, prompt string) {
				defer wg.Done()
				act, aborted := a.activateOne(run, head, prompt, mode, depth, parents)
				out := []Activation{act}
				extra, qAborted := a.drainHeadQueue(head.Name)
				out = append(out, extra...)
				if aborted || qAborted {
					anyAborted.Store(true)
				}
				results[index] = out
			}(i, runs[i], heads[i], prompts[i])
		}
		wg.Wait()
		settled := make([]Activation, 0, len(targets))
		for _, slice := range results {
			settled = append(settled, slice...)
		}
		return settled, anyAborted.Load()
	}
	settled := make([]Activation, 0, len(targets))
	for _, name := range targets {
		run, head, ok := a.reserveHeadRun(turnCtx, name)
		if !ok {
			if turnCtx.Err() != nil {
				return settled, true
			}
			continue
		}
		proj = a.projectionSnapshot()
		events := a.eventsSnapshot()
		prompt := PeerPrompt(proj, head, events, trigger)
		act, aborted := a.activateOne(run, head, prompt, mode, depth, parents)
		settled = append(settled, act)
		extra, qAborted := a.drainHeadQueue(head.Name)
		settled = append(settled, extra...)
		if aborted || qAborted {
			return settled, true
		}
	}
	return settled, false
}

func headFromSlice(heads []Head, name string) (Head, bool) {
	for _, head := range heads {
		if head.Name == name {
			return head, true
		}
	}
	return Head{}, false
}

func (a *roomActor) activateOne(run *headRun, head Head, prompt, mode string, depth int, parents []string) (Activation, bool) {
	a.mu.Lock()
	roomID := a.meta.RoomID
	if run.aborted.Load() || run.ctx.Err() != nil || a.meta.Deleted {
		if a.activeRuns[head.Name] == run {
			delete(a.activeRuns, head.Name)
		}
		run.cancel()
		a.clearPendingAsksForHeadLocked(head.Name)
		a.setHeadStatusLocked(head.Name, StatusIdle, "")
		a.mu.Unlock()
		a.emitState()
		return Activation{
			Participant: head.Name,
			Mode:        mode,
			Depth:       depth,
			StopReason:  "aborted",
			Blocked:     true,
		}, true
	}
	a.setHeadStatusLocked(head.Name, StatusWorking, "")
	a.mu.Unlock()
	a.emitState()
	a.broadcast(EventStream, StreamNotification{RoomID: roomID, Head: head.Name, Phase: PhaseStart})
	var active atomic.Bool
	active.Store(true)
	callbacks := HeadCallbacks{
		OnDelta: func(text string) {
			if !active.Load() || text == "" {
				return
			}
			a.broadcast(EventStream, StreamNotification{RoomID: roomID, Head: head.Name, Phase: PhaseDelta, Text: text})
		},
		OnTool: func(tool, status string) {
			if !active.Load() {
				return
			}
			if tool == "" {
				tool = "tool"
			}
			a.mu.Lock()
			for i := range a.meta.Heads {
				if a.meta.Heads[i].Name != head.Name {
					continue
				}
				if status == "result" || status == "done" {
					a.meta.Heads[i].ActiveTool = ""
				} else {
					a.meta.Heads[i].ActiveTool = tool
				}
				break
			}
			a.mu.Unlock()
			a.broadcast(EventStream, StreamNotification{RoomID: roomID, Head: head.Name, Phase: PhaseTool, Tool: tool, ToolStatus: status})
		},
		OnPermission: func(ask PendingAsk) {
			if !active.Load() {
				return
			}
			ask.Head = head.Name
			ask.SessionID = head.SessionID
			a.mu.Lock()
			if a.activeRuns[head.Name] == run && !a.meta.Deleted {
				a.setPendingAskLocked(ask)
			}
			a.mu.Unlock()
			a.emitState()
		},
		OnPermissionResolved: func(askID string) {
			if !active.Load() {
				return
			}
			a.mu.Lock()
			changed := a.resolvePendingAskLocked(head.Name, askID)
			a.mu.Unlock()
			if changed {
				a.emitState()
			}
		},
	}
	activationCtx, cancel := context.WithTimeout(run.ctx, a.mgr.turnTimeout)
	result, promptErr := a.mgr.driver.Prompt(activationCtx, head, prompt, callbacks)
	deadlineExceeded := activationCtx.Err() == context.DeadlineExceeded && run.ctx.Err() == nil
	cancel()
	active.Store(false)
	if deadlineExceeded {
		a.cancelHeads(context.Background(), []Head{head})
	}
	finalText := result.FinalText
	stopReason := result.StopReason
	blocked := result.Blocked
	aborted := run.aborted.Load() || run.ctx.Err() != nil
	status := StatusIdle
	switch {
	case aborted:
		if stopReason == "" {
			stopReason = "aborted"
		}
		blocked = true
	case deadlineExceeded:
		if stopReason == "" {
			stopReason = "deadline exceeded"
		}
		blocked = true
		status = StatusErrored
	case promptErr != nil:
		if stopReason == "" {
			stopReason = "error: " + promptErr.Error()
		}
		blocked = true
		status = StatusErrored
	}
	if result.Blocked && stopReason == "" {
		stopReason = "blocked"
	}
	now := a.mgr.clock().UTC().Format(time.RFC3339)
	a.mu.Lock()
	event, appendErr := a.appendEventLocked(KindHeadOutput, head.Name, finalText, nil, parents, depth, mode, stopReason, nil)
	if appendErr != nil {
		a.mgr.logger.Error("room: append head output", "room", roomID, "head", head.Name, "error", appendErr)
	}
	if a.activeRuns[head.Name] == run {
		delete(a.activeRuns, head.Name)
	}
	run.cancel()
	a.clearPendingAsksForHeadLocked(head.Name)
	a.setHeadStatusLocked(head.Name, status, "")
	a.meta.UpdatedAt = now
	a.mu.Unlock()
	a.broadcast(EventStream, StreamNotification{RoomID: roomID, Head: head.Name, Phase: PhaseEnd})
	if appendErr == nil {
		a.broadcast(EventHuman, EventNotification{RoomID: roomID, Event: event})
	}
	a.emitState()
	return Activation{
		Participant: head.Name,
		EventID:     event.ID,
		Mode:        mode,
		Depth:       depth,
		StopReason:  stopReason,
		FinalOutput: finalText,
		Blocked:     blocked,
	}, aborted
}
