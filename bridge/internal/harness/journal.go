package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/platform"
)

const (
	MetaFile        = "meta.json"
	OpeningFile     = "opening"
	JournalFile     = "journal.ndjson"
	JournalLockFile = "journal.lock"

	BatchAdmit   = "admit"
	BatchOutcome = "outcome"
	BatchIngest  = "ingest"
	BatchAsk     = "ask"
	BatchAnswer  = "answer"
	BatchLink    = "link"

	defaultHistoryLimit = 64
)

var (
	ErrJournalBroken = errors.New("harness journal broken")
	ErrJournalLocked = errors.New("harness journal locked")
	ErrMetaExists    = errors.New("harness meta already exists")
	ErrJournalClosed = errors.New("harness journal closed")
	ErrNoSession     = errors.New("harness session not found")
)

type journalFile interface {
	Write([]byte) (int, error)
	Sync() error
	Truncate(int64) error
	Close() error
}

// Meta is the immutable session metadata written before any create reply.
type Meta struct {
	ID                string `json:"id"`
	Harness           string `json:"harness"`
	Model             string `json:"model,omitempty"`
	Thinking          string `json:"thinking,omitempty"`
	Placement         string `json:"placement,omitempty"`
	PlacementArgvHash string `json:"placement_argv_hash,omitempty"`
	CanonicalDir      string `json:"canonical_dir"`
	ProjectID         string `json:"project_id"`
	CreatedAt         string `json:"created_at"`
}

// SourceRange is the consumed Avenor event range for an ingest batch.
type SourceRange struct {
	Gen  string `json:"gen,omitempty"`
	RT   string `json:"rt,omitempty"`
	From int64  `json:"from"`
	To   int64  `json:"to"`
}

// AdmitRecord is the payload of an admit batch.
type AdmitRecord struct {
	Kind         string `json:"kind,omitempty"`
	RT           string `json:"rt,omitempty"`
	OpID         string `json:"op_id"`
	SubmissionID string `json:"submission_id"`
	Fingerprint  string `json:"fingerprint,omitempty"`
	Gen          string `json:"gen,omitempty"`
	Text         string `json:"text"`
}

// OutcomeRecord is the payload of an outcome batch.
type OutcomeRecord struct {
	OpID             string `json:"op_id,omitempty"`
	Status           string `json:"status"`
	ErrorCode        string `json:"error_code,omitempty"`
	RunID            string `json:"run_id,omitempty"`
	RT               string `json:"rt,omitempty"`
	Gen              string `json:"gen,omitempty"`
	BackendSessionID string `json:"backend_session_id,omitempty"`
	OnEvent          string `json:"on_event,omitempty"`
}

// LinkRecord records the runtime attached to the session.
type LinkRecord struct {
	Gen              string `json:"gen"`
	RT               string `json:"rt"`
	BackendSessionID string `json:"backend_session_id"`
	OnEvent          string `json:"on_event"`
	Degraded         bool   `json:"degraded,omitempty"`
	Retired          bool   `json:"retired,omitempty"`
}

// AskRecord records a pending permission ask.
type AskRecord struct {
	AskID     string          `json:"ask_id"`
	Gen       string          `json:"gen,omitempty"`
	RT        string          `json:"rt,omitempty"`
	RunID     string          `json:"run_id,omitempty"`
	RequestID string          `json:"request_id"`
	Tool      string          `json:"tool,omitempty"`
	Summary   string          `json:"summary,omitempty"`
	Class     string          `json:"class,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Options   json.RawMessage `json:"options,omitempty"`
}

// AnswerRecord records a resolved permission ask.
type AnswerRecord struct {
	AskID      string `json:"ask_id"`
	Decision   string `json:"decision"`
	Reason     string `json:"reason,omitempty"`
	AnsweredBy string `json:"answered_by,omitempty"`
	Provenance string `json:"provenance,omitempty"`
	Message    string `json:"message,omitempty"`
}

// Batch is one committed journal line.
type Batch struct {
	B        int64          `json:"b"`
	Kind     string         `json:"kind"`
	Src      *SourceRange   `json:"src,omitempty"`
	Ev       []Event        `json:"ev,omitempty"`
	Hist     []HistoryItem  `json:"hist,omitempty"`
	State    *State         `json:"state,omitempty"`
	Delta    *State         `json:"delta,omitempty"`
	Prefix   *textPrefix    `json:"prefix,omitempty"`
	Admit    *AdmitRecord   `json:"admit,omitempty"`
	Outcome  *OutcomeRecord `json:"outcome,omitempty"`
	Link     *LinkRecord    `json:"link,omitempty"`
	Ask      *AskRecord     `json:"ask,omitempty"`
	Answer   *AnswerRecord  `json:"answer,omitempty"`
	Expiries []AnswerRecord `json:"expiries,omitempty"`
}

// Journal is the single-writer view of one session directory.
type Journal struct {
	dir     string
	meta    Meta
	opening int

	mu       sync.RWMutex
	file     journalFile
	lockFile *os.File
	size     int64
	batches  []Batch
	state    State
	index    journalIndex
	closed   bool
	broken   bool
}

// Create creates a session directory, syncs each newly created directory's
// parent, and publishes meta.json without replacing an existing file. An
// optional clock supplies CreatedAt when it is empty.
func Create(dir string, meta Meta, clock ...Clock) error {
	if meta.CreatedAt == "" {
		now := time.Now
		if len(clock) > 0 && clock[0] != nil {
			now = clock[0]
		}
		meta.CreatedAt = now().UTC().Format(time.RFC3339)
	}
	if err := validateMeta(meta); err != nil {
		return err
	}
	if err := createDirSync(dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return publishMeta(dir, data)
}

func validateMeta(meta Meta) error {
	if strings.TrimSpace(meta.ID) == "" {
		return errors.New("harness meta id is required")
	}
	if strings.TrimSpace(meta.Harness) == "" {
		return errors.New("harness meta harness is required")
	}
	if meta.CreatedAt == "" {
		return errors.New("harness meta created_at is required")
	}
	if _, err := time.Parse(time.RFC3339, meta.CreatedAt); err != nil {
		return fmt.Errorf("harness meta created_at: %w", err)
	}
	return nil
}

func createDirSync(dir string, perm os.FileMode) error {
	cleaned := filepath.Clean(dir)
	var missing []string
	current := cleaned
	for {
		info, err := os.Stat(current)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("session path is not a directory: %s", current)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		missing = append(missing, current)
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	for i := len(missing) - 1; i >= 0; i-- {
		path := missing[i]
		if err := os.Mkdir(path, perm); err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return err
		}
		if err := platform.SyncDir(filepath.Dir(path)); err != nil {
			return err
		}
	}
	return nil
}

func publishMeta(dir string, data []byte) error {
	path := filepath.Join(dir, MetaFile)
	file, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	cleanup := func(closeErr error) error {
		_ = file.Close()
		_ = os.Remove(tempPath)
		return closeErr
	}
	if err := file.Chmod(0o600); err != nil {
		return cleanup(err)
	}
	if _, err := file.Write(data); err != nil {
		return cleanup(err)
	}
	if err := file.Sync(); err != nil {
		return cleanup(err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err := os.Link(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		if errors.Is(err, os.ErrExist) {
			return ErrMetaExists
		}
		return err
	}
	if err := os.Remove(tempPath); err != nil {
		return err
	}
	return platform.SyncDir(dir)
}

// Open recovers journal.ndjson under an exclusive per-session lock, bumps the
// persisted opening, and returns the single-writer handle.
func Open(dir string) (*Journal, error) {
	rootInfo, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoSession
	}
	if err != nil {
		return nil, err
	}
	if !rootInfo.IsDir() {
		return nil, ErrNoSession
	}
	meta, err := readMeta(dir)
	if err != nil {
		return nil, err
	}
	lockFile, err := lockJournal(dir)
	if err != nil {
		return nil, err
	}
	releaseLock := func() {
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
	}
	journalPath := filepath.Join(dir, JournalFile)
	batches, err := recoverJournal(journalPath)
	if err != nil {
		releaseLock()
		return nil, err
	}
	opening, err := readOpening(dir)
	if err != nil {
		releaseLock()
		return nil, err
	}
	opening++
	if err := writeOpening(dir, opening); err != nil {
		releaseLock()
		return nil, err
	}
	file, err := os.OpenFile(journalPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		releaseLock()
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		releaseLock()
		return nil, err
	}
	if err := platform.SyncDir(dir); err != nil {
		_ = file.Close()
		releaseLock()
		return nil, err
	}
	var index journalIndex
	for _, b := range batches {
		index = index.next(b)
	}
	return &Journal{index: index,
		dir:      dir,
		meta:     meta,
		opening:  opening,
		file:     file,
		lockFile: lockFile,
		size:     info.Size(),
		batches:  batches,
		state:    restoreState(batches),
	}, nil
}

func lockJournal(dir string) (*os.File, error) {
	path := filepath.Join(dir, JournalLockFile)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrJournalLocked
		}
		return nil, err
	}
	return file, nil
}

// Dir returns the session directory.
func (j *Journal) Dir() string { return j.dir }

// Meta returns the immutable metadata loaded at Open.
func (j *Journal) Meta() Meta { return j.meta }

// Opening returns the opening number for this Open call.
func (j *Journal) Opening() int { return j.opening }

// Close releases the single-writer file handle and session lock.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil
	}
	j.closed = true
	var first error
	if j.file != nil {
		if err := j.file.Close(); err != nil {
			first = err
		}
		j.file = nil
	}
	if j.lockFile != nil {
		if err := syscall.Flock(int(j.lockFile.Fd()), syscall.LOCK_UN); err != nil && first == nil {
			first = err
		}
		if err := j.lockFile.Close(); err != nil && first == nil {
			first = err
		}
		j.lockFile = nil
	}
	return first
}

// Append assigns the next batch number, writes one JSON line, and fsyncs it
// before returning. Callers publish only after Append succeeds.
func (j *Journal) Append(batch Batch) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return ErrJournalClosed
	}
	if j.broken {
		return ErrJournalBroken
	}
	if err := validBatchKind(batch.Kind); err != nil {
		return err
	}
	next := int64(len(j.batches) + 1)
	if batch.B == 0 {
		batch.B = next
	} else if batch.B != next {
		return fmt.Errorf("%w: batch %d out of order, want %d", ErrJournalBroken, batch.B, next)
	}
	index := j.index.next(batch)
	// Publish activation before the WAL, deactivation only after sync. A crash
	// can cause a redundant recovery, never a missed one.
	if index.active() && !j.index.active() {
		if err := j.saveIndex(index); err != nil {
			return err
		}
	}
	nextState := batch.State
	batch.compact(j.state)
	line, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	before := j.size
	if _, err := j.file.Write(line); err != nil {
		if j.truncateLocked(before) != nil {
			j.broken = true
		}
		return err
	}
	if err := j.file.Sync(); err != nil {
		if j.truncateLocked(before) != nil {
			j.broken = true
		}
		return err
	}
	j.size = before + int64(len(line))
	if nextState != nil {
		j.state = cloneState(*nextState)
	}
	j.batches = append(j.batches, batch)
	if !index.active() && index != j.index {
		if err := j.saveIndex(index); err != nil {
			j.broken = true
			return err
		}
	}
	j.index = index
	return nil
}

func (j *Journal) truncateLocked(size int64) error {
	if err := j.file.Truncate(size); err != nil {
		return err
	}
	return j.file.Sync()
}

// Batches returns committed batches after afterB.
func (j *Journal) Batches(afterB int64) []Batch {
	j.mu.RLock()
	defer j.mu.RUnlock()
	out := make([]Batch, 0)
	for _, batch := range j.batches {
		if batch.B > afterB {
			cloned := batch
			if batch.Delta != nil {
				state := cloneState(*batch.Delta)
				cloned.Delta = &state
			}
			if batch.State != nil {
				state := cloneState(*batch.State)
				cloned.State = &state
			}
			out = append(out, cloned)
		}
	}
	return out
}

// Events returns events at or before the committed watermark upToSeq.
func (j *Journal) Events(upToSeq int64) []Event {
	j.mu.RLock()
	defer j.mu.RUnlock()
	if upToSeq <= 0 {
		return nil
	}
	out := make([]Event, 0)
	for _, batch := range j.batches {
		for _, event := range batch.Ev {
			if event.Seq > 0 && event.Seq <= upToSeq {
				out = append(out, event)
			}
		}
	}
	return out
}

// EventWatermark returns the highest committed event seq.
func (j *Journal) EventWatermark() int64 {
	j.mu.RLock()
	defer j.mu.RUnlock()
	var watermark int64
	for _, batch := range j.batches {
		for _, event := range batch.Ev {
			if event.Seq > watermark {
				watermark = event.Seq
			}
		}
	}
	return watermark
}

// HistoryWatermark returns the highest committed history record seq.
func (j *Journal) HistoryWatermark() int64 {
	j.mu.RLock()
	defer j.mu.RUnlock()
	var watermark int64
	for _, batch := range j.batches {
		for _, item := range batch.Hist {
			if item.Seq > watermark {
				watermark = item.Seq
			}
		}
	}
	return watermark
}

// History pages history rows by record seq. Items are returned in ascending
// seq order, newest page first, with hasMore reporting older omitted rows.
func (j *Journal) History(before, limit int64, includeThinking bool) ([]HistoryItem, bool) {
	j.mu.RLock()
	defer j.mu.RUnlock()
	if limit <= 0 {
		limit = defaultHistoryLimit
	}
	items := make([]HistoryItem, 0)
	for _, batch := range j.batches {
		for _, item := range batch.Hist {
			if before > 0 && item.Seq >= before {
				continue
			}
			if !includeThinking {
				thinkingOnly := item.Thinking != nil && *item.Thinking != "" &&
					(item.Text == nil || *item.Text == "")
				item.Thinking = nil
				if thinkingOnly {
					continue
				}
			}
			items = append(items, item)
		}
	}
	sort.SliceStable(items, func(a, b int) bool { return items[a].Seq < items[b].Seq })
	if int64(len(items)) <= limit {
		return items, false
	}
	return items[int64(len(items))-limit:], true
}

// State returns the latest reducer snapshot committed by a batch.
func (j *Journal) State() State {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return cloneState(j.state)
}

func readMeta(dir string) (Meta, error) {
	var meta Meta
	data, err := os.ReadFile(filepath.Join(dir, MetaFile))
	if errors.Is(err, os.ErrNotExist) {
		return meta, ErrNoSession
	}
	if err != nil {
		return meta, err
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, fmt.Errorf("%w: meta: %v", ErrJournalBroken, err)
	}
	if err := validateMeta(meta); err != nil {
		return meta, fmt.Errorf("%w: %v", ErrJournalBroken, err)
	}
	return meta, nil
}

func readOpening(dir string) (int, error) {
	data, err := os.ReadFile(filepath.Join(dir, OpeningFile))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	value, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || value < 0 {
		return 0, fmt.Errorf("harness opening is invalid: %q", strings.TrimSpace(string(data)))
	}
	return value, nil
}

func writeOpening(dir string, opening int) error {
	path := filepath.Join(dir, OpeningFile)
	return writeAtomic(dir, path, []byte(strconv.Itoa(opening)+"\n"))
}

func writeAtomic(dir, path string, data []byte) error {
	file, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	cleanup := func(closeErr error) error {
		_ = file.Close()
		_ = os.Remove(tempPath)
		return closeErr
	}
	if err := file.Chmod(0o600); err != nil {
		return cleanup(err)
	}
	if _, err := file.Write(data); err != nil {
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

func recoverJournal(path string) ([]Batch, error) {
	original, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data := original
	var truncateAt int64 = int64(len(original))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		if last := bytes.LastIndexByte(data, '\n'); last >= 0 {
			truncateAt = int64(last + 1)
		} else {
			truncateAt = 0
		}
		data = data[:truncateAt]
	}
	var batches []Batch
	if len(data) > 0 {
		lines := bytes.Split(data[:len(data)-1], []byte{'\n'})
		for i, line := range lines {
			if len(line) == 0 {
				return nil, fmt.Errorf("%w: blank line %d", ErrJournalBroken, i+1)
			}
			var batch Batch
			if err := json.Unmarshal(line, &batch); err != nil {
				return nil, fmt.Errorf("%w: line %d: %v", ErrJournalBroken, i+1, err)
			}
			if err := validBatchKind(batch.Kind); err != nil {
				return nil, fmt.Errorf("%w: line %d: %v", ErrJournalBroken, i+1, err)
			}
			want := int64(len(batches) + 1)
			if batch.B != want {
				return nil, fmt.Errorf("%w: line %d: batch %d, want %d", ErrJournalBroken, i+1, batch.B, want)
			}
			batches = append(batches, batch)
		}
	}
	if truncateAt < int64(len(original)) {
		file, err := os.OpenFile(path, os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		if err := file.Truncate(truncateAt); err != nil {
			_ = file.Close()
			return nil, err
		}
		if err := file.Sync(); err != nil {
			_ = file.Close()
			return nil, err
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
		if err := platform.SyncDir(filepath.Dir(path)); err != nil {
			return nil, err
		}
	}
	return batches, nil
}

func validBatchKind(kind string) error {
	switch kind {
	case BatchAdmit, BatchOutcome, BatchIngest, BatchAsk, BatchAnswer, BatchLink:
		return nil
	default:
		return fmt.Errorf("invalid batch kind %q", kind)
	}
}
