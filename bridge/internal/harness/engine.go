package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
	"github.com/sdougbrown/derby/bridge/internal/placement"
)

const (
	EngineCodeInvalidParams  = -32602
	EngineCodeMethodNotFound = -32601
	EngineCodeInternalError  = -32603
	EngineCodeServerError    = -32000
	EngineCodeNotInitialized = -32002

	DataInvalidParams         = "invalid_params"
	DataUnknownField          = "unknown_field"
	DataMethodNotFound        = "method_not_found"
	DataSessionNotFound       = "session_not_found"
	DataSessionBroken         = "session_broken"
	DataSessionClosed         = "session_closed"
	DataNotAttached           = "not_attached"
	DataBusy                  = "busy"
	DataSubmissionConflict    = "submission_conflict"
	DataRunNotFound           = "run_not_found"
	DataUnsupportedAttachment = "unsupported_attachment"
	DataUnsupported           = "unsupported"
	DataUnavailable           = "unavailable"
	DataPlacementStale        = "placement_stale"
	DataPlacementUnavailable  = "placement_unavailable"
	DataInternalError         = "internal_error"
	DataNotInitialized        = "not_initialized"
)

const (
	SessionModeLogged = "logged"

	engineCallTimeout = 15 * time.Second
	openEventLimit    = 256
)

// EngineError is one JSON-RPC refusal produced by the engine.
type EngineError struct {
	Code     int
	DataCode string
	Message  string
}

func (e *EngineError) Error() string { return e.Message }

func engineErr(code int, dataCode, format string, args ...any) *EngineError {
	return &EngineError{Code: code, DataCode: dataCode, Message: fmt.Sprintf(format, args...)}
}

// Supervisor is the owner connection source the engine uses. Ensure may start
// the supervisor; Attach only dials an existing one.
type Supervisor interface {
	Ensure(ctx context.Context) (*avenor.Control, string, error)
	Attach(ctx context.Context) (*avenor.Control, string, error)
}

// PolicySource supplies the effective placement policy and the policy binding
// recorded with the current supervisor generation.
type PolicySource interface {
	LoadPolicy() (placement.Policy, error)
	PolicyForGeneration(string) (placement.Binding, bool)
}

// Target is one client connection the engine can notify.
type Target interface {
	Notify(method string, params any) error
}

// AskTarget reports whether the connection negotiated permission_answers.
type AskTarget interface {
	PermissionAnswers() bool
}

// ReplyTarget defers work until the response to the current request has been
// queued on the connection.
type ReplyTarget interface {
	AfterReply(func())
}

// EngineResponse is the raw reply to a server-initiated request.
type EngineResponse struct {
	Result json.RawMessage
	Error  json.RawMessage
}

// RequestTarget sends a server-initiated JSON-RPC request to the client.
type RequestTarget interface {
	Request(method string, params any, done func(EngineResponse)) error
}

// Options configures a Manager.
type Options struct {
	StateRoot  string
	Supervisor Supervisor
	Policy     PolicySource
	Backend    string
	Clock      Clock
	Logger     *slog.Logger
	NewID      func() string
	// HoldIngest, when set, is consulted once per runtime subscription before
	// its receiver drains events. Tests use it to force overflow deterministically.
	HoldIngest func(runtimeID string) <-chan struct{}
}

// Manager owns every Avenor session actor beneath one state root.
type Manager struct {
	stateRoot   string
	sessionsDir string
	supervisor  Supervisor
	policy      PolicySource
	backend     string
	clock       Clock
	logger      *slog.Logger
	newID       func() string
	holdIngest  func(string) <-chan struct{}

	cancel       context.CancelFunc
	recoveryDone chan struct{}
	recoveryCtx  context.Context
	sweepDone    chan struct{}
	mu           sync.RWMutex
	sessions     map[string]*sessionActor
	closed       bool
}

// ModelRoles mirrors poo's chat/decider/compaction role names.
type ModelRoles struct {
	Chat       string `json:"chat,omitempty"`
	Decider    string `json:"decider,omitempty"`
	Compaction string `json:"compaction,omitempty"`
}

// SessionInfo is the create and load result shape.
type SessionInfo struct {
	SessionID        string     `json:"session_id"`
	Name             string     `json:"name,omitempty"`
	Mode             string     `json:"mode"`
	SessionDir       string     `json:"session_dir,omitempty"`
	Models           ModelRoles `json:"models"`
	Opening          int64      `json:"opening,omitempty"`
	HistoryBeforeSeq int64      `json:"history_before_seq,omitempty"`
	Warnings         []string   `json:"warnings,omitempty"`
}

// SessionCaps is the derby/session.caps result.
type SessionCaps struct {
	Steer          bool `json:"steer"`
	Interrupt      bool `json:"interrupt"`
	Fork           bool `json:"fork"`
	Attachments    bool `json:"attachments"`
	ConfigureModel bool `json:"configure_model"`
	Subthreads     bool `json:"subthreads"`
}

// SessionRow is one Avenor row in session/list.
type SessionRow struct {
	SessionID    string `json:"session_id"`
	Name         string `json:"name,omitempty"`
	WorkingDir   string `json:"working_dir"`
	Mode         string `json:"mode"`
	CreatedAt    string `json:"created_at"`
	LastActivity string `json:"last_activity,omitempty"`
	Open         bool   `json:"open"`
	Live         bool   `json:"live"`
	Running      bool   `json:"running"`
}

// CreateRequest is the resolved creation input. WorkingDir is canonical.
type CreateRequest struct {
	Harness    string `json:"harness"`
	WorkingDir string `json:"working_dir"`
	ProjectID  string `json:"project_id"`
	Model      string `json:"model"`
	Thinking   string `json:"thinking"`
	Placement  string `json:"placement"`
}

type linkState struct {
	rec     LinkRecord
	lastSeq int64
	paused  chan struct{}
	sub     *subscriptionRun
}

type subscriptionRun struct {
	control *avenor.Control
	sub     *avenor.Subscription
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
}

func (s *subscriptionRun) close() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		close(s.stop)
		if s.sub != nil {
			_ = s.sub.Close()
		}
		if s.control != nil {
			_ = s.control.Close()
		}
		<-s.done
	})
}

type admitState struct {
	rec     AdmitRecord
	outcome *OutcomeRecord
	order   int
}

type askState struct {
	rec        AskRecord
	answered   bool
	decision   string
	answeredBy string
	provenance string
	sent       []Target
}

type clientAttachment struct {
	target Target
	live   bool
	cursor int64
}

type sessionActor struct {
	manager *Manager
	id      string
	dir     string
	meta    Meta
	journal *Journal
	users   int
	lastUse time.Time
	opening int
	broken  error

	mu               sync.Mutex
	state            State
	link             *linkState
	admits           map[string]*admitState
	admitOrder       []string
	submissions      map[string]string
	asks             map[string]*askState
	askOrder         []string
	clients          []*clientAttachment
	rev              int64
	closed           bool
	closedSession    bool
	recovering       atomic.Bool
	recoveryMu       sync.Mutex
	reserving        bool
	closing          bool
	degraded         *LinkRecord
	backendSessionID string
	nextAdmit        int
}

// NewManager indexes sessions and starts reconciliation without waiting for Avenor.
func NewManager(ctx context.Context, opts Options) (*Manager, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(opts.StateRoot) == "" {
		return nil, errors.New("harness engine: state root is required")
	}
	root, err := filepath.Abs(opts.StateRoot)
	if err != nil {
		return nil, fmt.Errorf("harness engine: state root: %w", err)
	}
	m := &Manager{
		stateRoot:   root,
		sessionsDir: filepath.Join(root, "avenor-sessions"),
		supervisor:  opts.Supervisor,
		backend:     opts.Backend,
		clock:       opts.Clock,
		logger:      opts.Logger,
		newID:       opts.NewID,
		holdIngest:  opts.HoldIngest,
		sessions:    map[string]*sessionActor{},
	}
	if opts.Policy != nil {
		m.policy = opts.Policy
	} else if source, ok := opts.Supervisor.(PolicySource); ok {
		m.policy = source
	}
	if m.clock == nil {
		m.clock = time.Now
	}
	if m.logger == nil {
		m.logger = slog.Default()
	}
	if m.newID == nil {
		m.newID = func() string { return newULID(m.clock()) }
	}
	entries, err := os.ReadDir(m.sessionsDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("harness engine: read sessions: %w", err)
		}
	} else {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			id := entry.Name()
			dir := filepath.Join(m.sessionsDir, id)
			actor := m.indexActor(dir, id)
			if actor == nil {
				continue
			}
			m.sessions[actor.id] = actor
		}
	}
	var pending []*sessionActor
	for _, a := range m.sessions {
		if a.recovering.Load() {
			pending = append(pending, a)
		}
	}
	ctx, m.cancel = context.WithCancel(ctx)
	m.sweepDone = make(chan struct{})
	go m.sweep(ctx)
	m.recoveryDone = make(chan struct{})
	m.recoveryCtx = ctx
	go m.recoverSessions(ctx, pending)
	return m, nil
}

func (m *Manager) recoverSessions(ctx context.Context, pending []*sessionActor) {
	defer close(m.recoveryDone)
	for backoff := time.Second; len(pending) > 0; backoff = min(2*backoff, 30*time.Second) {
		pass, cancel := context.WithTimeout(ctx, 30*time.Second)
		var retry []*sessionActor
		for len(pending) > 0 && pass.Err() == nil {
			a := pending[0]
			pending = pending[1:]
			a.reconcile(pass)
			if a.recovering.Load() {
				retry = append(retry, a)
			}
		}
		cancel()
		pending = append(pending, retry...)
		if len(pending) == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

// A demand recovery and a background pass must never replay the same admit.
func (a *sessionActor) reconcile(ctx context.Context) {
	if !a.recoveryMu.TryLock() {
		return
	}
	defer a.recoveryMu.Unlock()
	if !a.recovering.Load() || ctx.Err() != nil {
		return
	}
	a.mu.Lock()
	a.openLocked()
	a.mu.Unlock()
	a.startupRecovery(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() == nil {
		a.recovering.Store(false)
		a.bumpRevLocked()
		a.notifyLiveStateLocked()
	}
}

func (a *sessionActor) loadJournalLocked() {
	if a.journal == nil {
		return
	}
	batches := a.journal.Batches(0)
	for _, batch := range batches {

		if batch.Admit != nil {
			rec := *batch.Admit
			entry := a.admits[rec.OpID]
			if entry == nil {
				entry = &admitState{rec: rec, order: a.nextAdmit}
				a.nextAdmit++
				a.admits[rec.OpID] = entry
				a.admitOrder = append(a.admitOrder, rec.OpID)
			} else {
				entry.rec = rec
			}
			if rec.SubmissionID != "" {
				a.submissions[rec.SubmissionID] = rec.OpID
			}
		}
		if batch.Outcome != nil {
			rec := *batch.Outcome
			entry := a.admits[rec.OpID]
			if entry == nil {
				entry = &admitState{order: a.nextAdmit}
				a.nextAdmit++
				a.admits[rec.OpID] = entry
				a.admitOrder = append(a.admitOrder, rec.OpID)
			}
			entry.outcome = &rec
		}
		if batch.Link != nil {
			rec := *batch.Link
			if rec.BackendSessionID != "" {
				a.backendSessionID = rec.BackendSessionID
			}
			a.degraded = nil
			if rec.Degraded {
				a.degraded = &rec
			}
			if rec.Retired || rec.RT == "" {
				a.link = nil
			} else {
				if a.link == nil || a.link.rec.Gen != rec.Gen || a.link.rec.RT != rec.RT {
					a.link = &linkState{rec: rec}
				} else {
					a.link.rec = rec
				}
			}
		}
		if batch.Outcome != nil && batch.Outcome.BackendSessionID != "" {
			a.backendSessionID = batch.Outcome.BackendSessionID
		}
		if batch.Outcome != nil && batch.Link == nil && batch.Outcome.Status == "accepted" {
			out := batch.Outcome
			if out.Gen != "" && out.RT != "" {
				rec := LinkRecord{Gen: out.Gen, RT: out.RT, BackendSessionID: out.BackendSessionID, OnEvent: out.OnEvent}
				if a.link == nil || a.link.rec.Gen != rec.Gen || a.link.rec.RT != rec.RT {
					a.link = &linkState{rec: rec}
				}
			}
		}
		if batch.Src != nil && a.link != nil && batch.Src.Gen == a.link.rec.Gen && batch.Src.RT == a.link.rec.RT {
			if batch.Src.To > a.link.lastSeq {
				a.link.lastSeq = batch.Src.To
			}
		}
		if batch.Ask != nil {
			rec := *batch.Ask
			entry := a.asks[rec.AskID]
			if entry == nil {
				entry = &askState{rec: rec}
				a.asks[rec.AskID] = entry
				a.askOrder = append(a.askOrder, rec.AskID)
			} else {
				entry.rec = rec
			}
		}
		answers := batch.Expiries
		if batch.Answer != nil {
			answers = []AnswerRecord{*batch.Answer}
		}
		for _, ans := range answers {
			entry := a.asks[ans.AskID]
			if entry != nil {
				entry.answered = true
				entry.decision = ans.Decision
				entry.answeredBy = ans.AnsweredBy
				entry.provenance = ans.Provenance
			}
		}
	}
	if a.state.SessionID == "" {
		a.state.SessionID = a.id
	}
	if a.state.NextSeq < 1 {
		a.state.NextSeq = 1
	}
	if a.state.NextHistorySeq < 1 {
		a.state.NextHistorySeq = 1
	}
	if a.state.NextAskSeq < 1 {
		a.state.NextAskSeq = 1
	}
}

// Close shuts down every actor and releases all journals and subscriptions.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.cancel()
	actors := make([]*sessionActor, 0, len(m.sessions))
	for _, actor := range m.sessions {
		actors = append(actors, actor)
	}
	m.mu.Unlock()
	<-m.recoveryDone
	<-m.sweepDone
	var first error
	for _, actor := range actors {
		if err := actor.close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (a *sessionActor) close() error {
	a.recoveryMu.Lock()
	defer a.recoveryMu.Unlock()
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	sub := a.linkSubLocked()
	if a.link != nil {
		a.link.sub = nil
	}
	a.clients = nil
	journal := a.journal
	a.mu.Unlock()
	if sub != nil {
		sub.close()
	}
	if journal != nil {
		return journal.Close()
	}
	return nil
}

func (a *sessionActor) linkSubLocked() *subscriptionRun {
	if a.link == nil {
		return nil
	}
	return a.link.sub
}

// Create journals a new Avenor session and attaches the creating connection.
func (m *Manager) Create(ctx context.Context, req CreateRequest, target Target) (SessionInfo, *EngineError) {
	if req.Harness == HarnessPoo && req.Placement != "" {
		return SessionInfo{}, engineErr(EngineCodeInvalidParams, DataInvalidParams, "placement for poo sessions is not supported yet")
	}
	if !IsAvenorHarness(req.Harness) {
		return SessionInfo{}, engineErr(EngineCodeInvalidParams, DataInvalidParams, "harness must be %q, %q, or %q", HarnessAgy, HarnessClaude, HarnessCodex)
	}
	if strings.TrimSpace(req.WorkingDir) == "" {
		return SessionInfo{}, engineErr(EngineCodeInvalidParams, DataInvalidParams, "working_dir is required")
	}
	if !filepath.IsAbs(req.WorkingDir) {
		return SessionInfo{}, engineErr(EngineCodeInvalidParams, DataInvalidParams, "working_dir must be an absolute path")
	}
	if m.supervisor == nil {
		return SessionInfo{}, engineErr(EngineCodeServerError, DataUnavailable, "avenor supervisor unavailable")
	}
	control, gen, err := m.supervisor.Ensure(ctx)
	if err != nil {
		return SessionInfo{}, engineErr(EngineCodeServerError, DataUnavailable, "avenor supervisor unavailable: %v", err)
	}
	_ = control.Close()

	placementHash := ""
	if req.Placement != "" {
		current, placementErr := m.policySnapshot(gen, req.Placement)
		if placementErr != nil {
			return SessionInfo{}, placementErr
		}
		entry, ok := current.Find(req.Placement)
		if !ok {
			return SessionInfo{}, engineErr(EngineCodeInvalidParams, DataInvalidParams, "unknown placement %q", req.Placement)
		}
		placementHash = entry.ArgvHash
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return SessionInfo{}, engineErr(EngineCodeServerError, DataUnavailable, "harness engine is closed")
	}
	id := ""
	for i := 0; i < 16; i++ {
		raw := m.newID()
		candidate := raw
		if !strings.HasPrefix(candidate, "av-") {
			candidate = "av-" + raw
		}
		if !validULIDID(candidate) {
			continue
		}
		if _, exists := m.sessions[candidate]; exists {
			continue
		}
		if _, err := os.Stat(filepath.Join(m.sessionsDir, candidate)); err == nil {
			continue
		}
		id = candidate
		break
	}
	if id == "" {
		return SessionInfo{}, engineErr(EngineCodeInternalError, DataInternalError, "could not allocate a session id")
	}
	dir := filepath.Join(m.sessionsDir, id)
	meta := Meta{
		ID:                id,
		Harness:           req.Harness,
		Model:             req.Model,
		Thinking:          req.Thinking,
		Placement:         req.Placement,
		PlacementArgvHash: placementHash,
		CanonicalDir:      req.WorkingDir,
		ProjectID:         req.ProjectID,
		CreatedAt:         m.clock().UTC().Format(time.RFC3339),
	}
	if err := Create(dir, meta, m.clock); err != nil {
		return SessionInfo{}, engineErr(EngineCodeServerError, DataUnavailable, "create session journal: %v", err)
	}
	journal, err := Open(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		return SessionInfo{}, engineErr(EngineCodeServerError, DataUnavailable, "open session journal: %v", err)
	}
	actor := &sessionActor{
		manager:     m,
		id:          id,
		dir:         dir,
		meta:        meta,
		journal:     journal,
		opening:     journal.Opening(),
		state:       State{SessionID: id, NextSeq: 1, NextHistorySeq: 1, NextAskSeq: 1},
		admits:      map[string]*admitState{},
		submissions: map[string]string{},
		asks:        map[string]*askState{},
		rev:         1,
	}
	actor.lastUse = m.clock()
	m.sessions[id] = actor
	if target != nil {
		actor.clients = append(actor.clients, &clientAttachment{target: clientTarget(target), live: true, cursor: 0})
	}
	info := SessionInfo{
		SessionID:        id,
		Mode:             SessionModeLogged,
		Models:           modelRoles(meta.Model),
		Opening:          int64(actor.opening),
		HistoryBeforeSeq: 1,
	}
	return info, nil
}

func (m *Manager) policySnapshot(gen, id string) (placement.Policy, *EngineError) {
	if m.policy != nil {
		if recorded, ok := m.policy.PolicyForGeneration(gen); ok {
			current, _ := m.policy.LoadPolicy()
			if recorded != current.Binding() {
				return placement.Policy{}, engineErr(EngineCodeServerError, DataPlacementStale, "placement %q is unavailable: the launch wrapper policy changed while the supervisor could not be replaced", id)
			}
			return current, nil
		}
	}
	return placement.Policy{}, engineErr(EngineCodeServerError, DataPlacementUnavailable, "placement %q has no verified supervisor launch", id)
}

func (m *Manager) checkPlaced(meta Meta, gen string) *EngineError {
	if meta.Placement == "" {
		return nil
	}
	current, err := m.policySnapshot(gen, meta.Placement)
	if err != nil {
		return err
	}
	entry, ok := current.Find(meta.Placement)
	if !ok {
		return engineErr(EngineCodeServerError, DataPlacementUnavailable, "placement %q is no longer in the launch wrapper policy", meta.Placement)
	}
	if entry.ArgvHash != meta.PlacementArgvHash {
		return engineErr(EngineCodeServerError, DataPlacementUnavailable, "placement %q argv changed since the session was created", meta.Placement)
	}
	return nil
}

func modelRoles(model string) ModelRoles {
	if model == "" {
		return ModelRoles{}
	}
	return ModelRoles{Chat: model}
}

// Caps returns the fixed capability set for an Avenor session.
func (m *Manager) Caps(id string) (SessionCaps, *EngineError) {
	_, err := m.lookup(id)
	if err != nil {
		return SessionCaps{}, err
	}
	return SessionCaps{Interrupt: true}, nil
}

func (m *Manager) lookup(id string) (*sessionActor, *EngineError) {
	if !validULIDID(id) {
		return nil, sessionNotFound(id)
	}
	m.mu.RLock()
	actor := m.sessions[id]
	m.mu.RUnlock()
	if actor == nil {
		return nil, sessionNotFound(id)
	}
	return actor, nil
}

func sessionNotFound(id string) *EngineError {
	return engineErr(EngineCodeServerError, DataSessionNotFound, "there is no session %q", id)
}

// SessionHarness returns the harness persisted for sessionID.
func (m *Manager) SessionHarness(sessionID string) (string, bool) {
	m.mu.RLock()
	actor := m.sessions[sessionID]
	m.mu.RUnlock()
	if actor == nil {
		return "", false
	}
	actor.mu.Lock()
	defer actor.mu.Unlock()
	return actor.meta.Harness, true
}

// ListRows returns every Avenor session row, sorted descending by id.
func (m *Manager) ListRows() []SessionRow {
	m.mu.RLock()
	actors := make([]*sessionActor, 0, len(m.sessions))
	for _, actor := range m.sessions {
		actors = append(actors, actor)
	}
	m.mu.RUnlock()
	rows := make([]SessionRow, 0, len(actors))
	for _, actor := range actors {
		rows = append(rows, actor.listRow())
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].SessionID > rows[j].SessionID })
	return rows
}

func (a *sessionActor) listRow() SessionRow {
	a.mu.Lock()
	defer a.mu.Unlock()
	row := SessionRow{
		SessionID:    a.id,
		WorkingDir:   a.meta.CanonicalDir,
		Mode:         SessionModeLogged,
		CreatedAt:    a.meta.CreatedAt,
		Open:         a.broken == nil && !a.closedSession,
		Live:         a.link != nil && !a.link.rec.Retired,
		Running:      a.state.Run != nil,
		LastActivity: a.state.LastAt,
	}
	return row
}

func (a *sessionActor) appendLocked(batch Batch) *EngineError {
	if a.broken == nil {
		if err := a.journal.Append(batch); err == nil {
			a.lastUse = a.manager.clock()
			return nil
		} else {
			a.broken = err
		}
		a.manager.logger.Error("harness journal append failed", "session", a.id, "error", a.broken)
		if a.link != nil && a.link.sub != nil {
			a.link.sub.terminate()
			a.link.sub = nil
		}
		a.bumpRevLocked()
	}
	return a.brokenErrorLocked()
}
func (a *sessionActor) brokenErrorLocked() *EngineError {
	if a.broken == nil {
		return nil
	}
	return engineErr(EngineCodeServerError, DataSessionBroken, "session journal is broken: %v", a.broken)
}

func (a *sessionActor) admissionLocked() string {
	if a.broken != nil {
		return "broken"
	}
	if a.state.Closed || a.closedSession {
		return "closing"
	}
	if a.closing || a.degraded != nil {
		return "closing"
	}
	if a.recovering.Load() || a.reserving || a.state.Run != nil || a.hasUnreconciledAdmitLocked() || a.linkPaused() {
		return "busy"
	}
	return "open"
}

// linkPaused reports an admission in flight that holds source events.
func (a *sessionActor) linkPaused() bool {
	return a.link != nil && a.link.paused != nil
}

func (a *sessionActor) hasUnreconciledAdmitLocked() bool {
	for _, id := range a.admitOrder {
		entry := a.admits[id]
		if entry != nil && entry.rec.OpID != "" && entry.outcome == nil {
			return true
		}
	}
	return false
}

func (a *sessionActor) bumpRevLocked() int64 {
	a.rev++
	return a.rev
}

// decodeEngineParams decodes one closed params object.
func decodeEngineParams(raw json.RawMessage, v any) *EngineError {
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return engineErr(EngineCodeInvalidParams, DataInvalidParams, "the params are null")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if strings.Contains(err.Error(), "unknown field") {
			return engineErr(EngineCodeInvalidParams, DataUnknownField, "%s", err.Error())
		}
		return engineErr(EngineCodeInvalidParams, DataInvalidParams, "%s", err.Error())
	}
	if dec.More() {
		return engineErr(EngineCodeInvalidParams, DataInvalidParams, "trailing data after params")
	}
	return nil
}

func validSubmissionID(id string) bool {
	return strings.TrimSpace(id) != "" && len(id) <= 128
}

func submissionFingerprint(method, text string) string {
	canonical, _ := json.Marshal(struct {
		Method string `json:"method"`
		Text   string `json:"text"`
	}{Method: method, Text: text})
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}
