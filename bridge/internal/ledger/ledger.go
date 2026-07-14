// Package ledger owns Derby's authoritative per-project status and daily log.
package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const (
	MetadataSchema = "derby.ledger-metadata.v1"
	AuditSchema    = "derby.project-audit.v1"
	StatusFilename = "STATUS.md"
	metadataName   = "metadata.json"
	maxManagedFile = 1 << 20
	maxAuditFile   = 20 << 20
	entryMarker    = "<!-- derby-ledger-entry.v1 -->\n```json\n"
	entryJSONEnd   = "\n```\n"
)

var (
	ErrAssociationExists  = errors.New("ledger association already exists")
	ErrAssociationMissing = errors.New("ledger association is missing")
	ErrCorrupt            = errors.New("ledger is corrupt")
	ErrLimit              = errors.New("ledger limit exceeded")
	ErrUnsafe             = errors.New("ledger path is unsafe")
)

// Status is the authoritative representation rendered to STATUS.md and exposed
// through the frozen ProjectStatus API shape.
type Status struct {
	ProjectID   string   `json:"project_id"`
	State       string   `json:"state"`
	Priority    string   `json:"priority"`
	SourcePath  string   `json:"source_path"`
	Focus       *string  `json:"focus,omitempty"`
	NextActions []string `json:"next_actions,omitempty"`
	Risks       []string `json:"risks,omitempty"`
	Blockers    []string `json:"blockers,omitempty"`
	UpdatedAt   string   `json:"updated_at"`
}

func (s Status) Validate() error {
	if err := domain.ValidateProjectID("project_id", s.ProjectID); err != nil {
		return err
	}
	if strings.TrimSpace(s.State) == "" || len(s.State) > 128 {
		return fieldError("state", "must contain 1 to 128 bytes")
	}
	if strings.TrimSpace(s.Priority) == "" || len(s.Priority) > 64 {
		return fieldError("priority", "must contain 1 to 64 bytes")
	}
	if err := domain.ValidateAbsolutePath("source_path", s.SourcePath); err != nil {
		return err
	}
	if len(s.SourcePath) > 4096 {
		return fieldError("source_path", "must not exceed 4096 bytes")
	}
	if s.Focus != nil && len(*s.Focus) > 8192 {
		return fieldError("focus", "must not exceed 8192 bytes")
	}
	for name, values := range map[string][]string{"next_actions": s.NextActions, "risks": s.Risks, "blockers": s.Blockers} {
		for _, value := range values {
			if len(value) > 8192 {
				return fieldError(name, "items must not exceed 8192 bytes")
			}
		}
	}
	return domain.ValidateTimestamp("updated_at", s.UpdatedAt)
}

func RenderStatus(status Status) ([]byte, error) {
	if err := status.Validate(); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(status)
	if err != nil {
		return nil, err
	}
	return append(append([]byte("---\n"), encoded...), []byte("\n---\n\n# Project Status\n")...), nil
}

func ParseStatus(data []byte) (Status, error) {
	var status Status
	if len(data) > maxManagedFile {
		return status, ErrLimit
	}
	if !bytes.HasPrefix(data, []byte("---\n")) {
		return status, fmt.Errorf("%w: status header", ErrCorrupt)
	}
	end := bytes.Index(data[4:], []byte("\n---\n"))
	if end < 0 {
		return status, fmt.Errorf("%w: status footer", ErrCorrupt)
	}
	if err := decodeExact(data[4:4+end], &status); err != nil {
		return status, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if err := status.Validate(); err != nil {
		return status, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	canonical, err := RenderStatus(status)
	if err != nil || !bytes.Equal(data, canonical) {
		return status, fmt.Errorf("%w: status is not canonical", ErrCorrupt)
	}
	return status, nil
}

// Entry is one immutable timestamped record appended to a daily Markdown file.
type Entry struct {
	ProjectID    string   `json:"project_id"`
	OccurredAt   string   `json:"occurred_at"`
	Objective    string   `json:"objective"`
	Changes      []string `json:"changes,omitempty"`
	Decisions    []string `json:"decisions,omitempty"`
	Verification []string `json:"verification,omitempty"`
	Commits      []string `json:"commits,omitempty"`
	Artifacts    []string `json:"artifacts,omitempty"`
	Blockers     []string `json:"blockers,omitempty"`
	NextAction   string   `json:"next_action,omitempty"`
}

func (e Entry) Validate() error {
	if err := domain.ValidateProjectID("project_id", e.ProjectID); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("occurred_at", e.OccurredAt); err != nil {
		return err
	}
	if strings.TrimSpace(e.Objective) == "" || len(e.Objective) > 8192 {
		return fieldError("objective", "must contain 1 to 8192 bytes")
	}
	for name, values := range map[string][]string{"changes": e.Changes, "decisions": e.Decisions, "verification": e.Verification, "commits": e.Commits, "artifacts": e.Artifacts, "blockers": e.Blockers} {
		for _, value := range values {
			if len(value) > 8192 {
				return fieldError(name, "items must not exceed 8192 bytes")
			}
		}
	}
	if len(e.NextAction) > 8192 {
		return fieldError("next_action", "must not exceed 8192 bytes")
	}
	return nil
}

func (e Entry) Date() string { return e.OccurredAt[:10] }

// DayRef is generated metadata for one authoritative daily Markdown file.
type DayRef struct {
	Date      string `json:"date"`
	UpdatedAt string `json:"updated_at"`
	Objective string `json:"objective,omitempty"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// Metadata is regenerated from STATUS.md and daily files; clients never write it.
type Metadata struct {
	SchemaVersion string   `json:"schema_version"`
	ProjectID     string   `json:"project_id"`
	StatusSHA256  string   `json:"status_sha256"`
	StatusUpdated string   `json:"status_updated_at"`
	Days          []DayRef `json:"days"`
	UpdatedAt     string   `json:"updated_at"`
}

func (m Metadata) Validate() error {
	if m.SchemaVersion != MetadataSchema {
		return fieldError("schema_version", "unsupported")
	}
	if err := domain.ValidateProjectID("project_id", m.ProjectID); err != nil {
		return err
	}
	if err := domain.ValidateHex64("status_sha256", m.StatusSHA256); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("status_updated_at", m.StatusUpdated); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("updated_at", m.UpdatedAt); err != nil {
		return err
	}
	for i, day := range m.Days {
		if _, err := time.Parse("2006-01-02", day.Date); err != nil {
			return fieldError("days", "invalid date")
		}
		if err := domain.ValidateTimestamp("days.updated_at", day.UpdatedAt); err != nil {
			return err
		}
		if err := domain.ValidateHex64("days.sha256", day.SHA256); err != nil {
			return err
		}
		if day.SizeBytes <= 0 || day.SizeBytes > maxManagedFile {
			return fieldError("days.size_bytes", "out of bounds")
		}
		if i > 0 && m.Days[i-1].Date >= day.Date {
			return fieldError("days", "must be unique and sorted")
		}
	}
	return nil
}

// AuditRecord is the append-only local-owner project/ledger audit shape.
type AuditRecord struct {
	SchemaVersion string `json:"schema_version"`
	Action        string `json:"action"`
	ProjectID     string `json:"project_id"`
	OccurredAt    string `json:"occurred_at"`
	RootPath      string `json:"root_path,omitempty"`
	RootHash      string `json:"root_hash,omitempty"`
	EntryDate     string `json:"entry_date,omitempty"`
}

func (r AuditRecord) Validate() error {
	if r.SchemaVersion != AuditSchema {
		return fieldError("schema_version", "unsupported")
	}
	switch r.Action {
	case "add", "remove", "status", "append", "reindex":
	default:
		return fieldError("action", "unsupported")
	}
	if err := domain.ValidateProjectID("project_id", r.ProjectID); err != nil {
		return err
	}
	return domain.ValidateTimestamp("occurred_at", r.OccurredAt)
}

// Ledger serializes all access for one state-root/project pair.
type Ledger struct {
	stateRoot string
	projectID string
	path      string
	now       func() time.Time
	mu        *sync.Mutex
}

type Options struct{ Now func() time.Time }

var keyedLocks = struct {
	sync.Mutex
	values map[string]*sync.Mutex
}{values: map[string]*sync.Mutex{}}

func New(stateRoot, projectID string, options ...Options) (*Ledger, error) {
	if err := domain.ValidateProjectID("project_id", projectID); err != nil {
		return nil, err
	}
	now := func() time.Time { return time.Now().UTC() }
	if len(options) > 0 && options[0].Now != nil {
		now = options[0].Now
	}
	root := filepath.Clean(stateRoot)
	key := filepath.Join(root, "ledger", "projects", projectID)
	keyedLocks.Lock()
	mu := keyedLocks.values[key]
	if mu == nil {
		mu = &sync.Mutex{}
		keyedLocks.values[key] = mu
	}
	keyedLocks.Unlock()
	return &Ledger{stateRoot: root, projectID: projectID, path: key, now: now, mu: mu}, nil
}

func (l *Ledger) Path() string { return l.path }

func (l *Ledger) Initialize(status Status, rootHash string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if status.ProjectID != l.projectID {
		return fieldError("project_id", "ledger mismatch")
	}
	if err := domain.ValidateHex64("root_hash", rootHash); err != nil {
		return err
	}
	if _, err := os.Lstat(l.path); err == nil {
		return ErrAssociationExists
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := ensurePrivateDirectory(filepath.Join(l.stateRoot, "ledger")); err != nil {
		return err
	}
	if err := ensurePrivateDirectory(filepath.Join(l.stateRoot, "ledger", "projects")); err != nil {
		return err
	}
	if err := os.Mkdir(l.path, 0o700); err != nil {
		return err
	}
	if err := platform.SyncDir(filepath.Dir(l.path)); err != nil {
		return err
	}
	encoded, err := RenderStatus(status)
	if err != nil {
		return err
	}
	if err := store.WriteFileAtomic(filepath.Join(l.path, StatusFilename), encoded); err != nil {
		return err
	}
	if err := l.reindexLocked(false); err != nil {
		return err
	}
	return l.appendAuditLocked(AuditRecord{SchemaVersion: AuditSchema, Action: "add", ProjectID: l.projectID, OccurredAt: nowString(l.now), RootPath: status.SourcePath, RootHash: rootHash})
}

func (l *Ledger) Status() (Status, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	status, err := l.statusLocked()
	if err != nil {
		return Status{}, err
	}
	metadata, err := l.metadataLocked()
	if err != nil {
		return Status{}, err
	}
	if err := l.verifyMetadataLocked(metadata); err != nil {
		return Status{}, err
	}
	return status, nil
}

func (l *Ledger) statusLocked() (Status, error) {
	data, _, err := readVerified(filepath.Join(l.path, StatusFilename), maxManagedFile)
	if err != nil {
		return Status{}, err
	}
	status, err := ParseStatus(data)
	if err == nil && (status.ProjectID != l.projectID) {
		err = fmt.Errorf("%w: status project mismatch", ErrCorrupt)
	}
	return status, err
}

func (l *Ledger) UpdateStatus(status Status) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if status.ProjectID != l.projectID {
		return fieldError("project_id", "ledger mismatch")
	}
	if _, _, err := readVerified(filepath.Join(l.path, StatusFilename), maxManagedFile); err != nil {
		return err
	}
	if err := l.verifyMetadataLockedMust(); err != nil {
		return err
	}
	encoded, err := RenderStatus(status)
	if err != nil {
		return err
	}
	if err := store.WriteFileAtomic(filepath.Join(l.path, StatusFilename), encoded); err != nil {
		return err
	}
	if err := l.reindexLocked(false); err != nil {
		return err
	}
	return l.appendAuditLocked(AuditRecord{SchemaVersion: AuditSchema, Action: "status", ProjectID: l.projectID, OccurredAt: nowString(l.now)})
}

func (l *Ledger) Append(entry Entry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := entry.Validate(); err != nil {
		return err
	}
	if entry.ProjectID != l.projectID {
		return fieldError("project_id", "ledger mismatch")
	}
	if _, err := l.statusLocked(); err != nil {
		return err
	}
	if err := l.verifyMetadataLockedMust(); err != nil {
		return err
	}
	record, err := renderEntry(entry)
	if err != nil {
		return err
	}
	path := filepath.Join(l.path, entry.Date()+".md")
	file, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|syscall.O_NOFOLLOW, 0)
	created := false
	if os.IsNotExist(err) {
		file, err = os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
		created = err == nil
	}
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) {
		file.Close()
		return ErrUnsafe
	}
	if info.Size()+int64(len(record)) > maxManagedFile {
		file.Close()
		return ErrLimit
	}
	existing, err := io.ReadAll(io.LimitReader(file, maxManagedFile+1))
	if err != nil || int64(len(existing)) != info.Size() {
		file.Close()
		if err != nil {
			return err
		}
		return ErrCorrupt
	}
	if len(existing) == 0 && !created {
		file.Close()
		return ErrCorrupt
	}
	if len(existing) > 0 {
		if _, err := parseDay(existing, l.projectID, entry.Date()); err != nil {
			file.Close()
			return err
		}
	}
	n, err := file.Write(record)
	if err == nil && n != len(record) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := platform.SyncDir(l.path); err != nil {
		return err
	}
	if err := l.reindexLocked(false); err != nil {
		return err
	}
	return l.appendAuditLocked(AuditRecord{SchemaVersion: AuditSchema, Action: "append", ProjectID: l.projectID, OccurredAt: nowString(l.now), EntryDate: entry.Date()})
}

// Day returns all strict entries and the exact Markdown bytes exposed by the API.
func (l *Ledger) Day(date string) ([]Entry, string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return nil, "", fieldError("entry_date", "invalid date")
	}
	metadata, err := l.metadataLocked()
	if err != nil {
		return nil, "", err
	}
	if err := l.verifyMetadataLocked(metadata); err != nil {
		return nil, "", err
	}
	data, _, err := readVerified(filepath.Join(l.path, date+".md"), maxManagedFile)
	if err != nil {
		return nil, "", err
	}
	entries, err := parseDay(data, l.projectID, date)
	return entries, string(data), err
}

func (l *Ledger) List() ([]DayRef, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	metadata, err := l.metadataLocked()
	if err != nil {
		return nil, err
	}
	if err := l.verifyMetadataLocked(metadata); err != nil {
		return nil, err
	}
	return append([]DayRef(nil), metadata.Days...), nil
}

func (l *Ledger) Reindex() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.reindexLocked(false); err != nil {
		return err
	}
	return l.appendAuditLocked(AuditRecord{SchemaVersion: AuditSchema, Action: "reindex", ProjectID: l.projectID, OccurredAt: nowString(l.now)})
}

func (l *Ledger) reindexLocked(_ bool) error {
	statusData, _, err := readVerified(filepath.Join(l.path, StatusFilename), maxManagedFile)
	if err != nil {
		return err
	}
	status, err := ParseStatus(statusData)
	if err != nil {
		return err
	}
	if status.ProjectID != l.projectID {
		return fmt.Errorf("%w: status project mismatch", ErrCorrupt)
	}
	entries, err := os.ReadDir(l.path)
	if err != nil {
		return err
	}
	days := make([]DayRef, 0)
	for _, item := range entries {
		name := item.Name()
		if name == StatusFilename || name == metadataName {
			continue
		}
		if item.Type()&os.ModeSymlink != 0 || item.IsDir() || !strings.HasSuffix(name, ".md") {
			return fmt.Errorf("%w: unknown %s", ErrCorrupt, name)
		}
		date := strings.TrimSuffix(name, ".md")
		if _, err := time.Parse("2006-01-02", date); err != nil {
			return fmt.Errorf("%w: unknown %s", ErrCorrupt, name)
		}
		data, info, err := readVerified(filepath.Join(l.path, name), maxManagedFile)
		if err != nil {
			return err
		}
		records, err := parseDay(data, l.projectID, date)
		if err != nil {
			return err
		}
		last := records[len(records)-1]
		days = append(days, DayRef{Date: date, UpdatedAt: last.OccurredAt, Objective: last.Objective, SHA256: hashBytes(data), SizeBytes: info.Size()})
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Date < days[j].Date })
	updated := status.UpdatedAt
	for _, day := range days {
		if day.UpdatedAt > updated {
			updated = day.UpdatedAt
		}
	}
	metadata := Metadata{SchemaVersion: MetadataSchema, ProjectID: l.projectID, StatusSHA256: hashBytes(statusData), StatusUpdated: status.UpdatedAt, Days: days, UpdatedAt: updated}
	if err := metadata.Validate(); err != nil {
		return err
	}
	return store.WriteJSONAtomic(filepath.Join(l.path, metadataName), metadata)
}

func (l *Ledger) metadataLocked() (Metadata, error) {
	data, _, err := readVerified(filepath.Join(l.path, metadataName), maxManagedFile)
	if err != nil {
		return Metadata{}, err
	}
	var metadata Metadata
	if err := decodeExact(data, &metadata); err != nil {
		return metadata, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if err := metadata.Validate(); err != nil {
		return metadata, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return metadata, nil
}

func (l *Ledger) verifyMetadataLocked(metadata Metadata) error {
	if metadata.ProjectID != l.projectID {
		return fmt.Errorf("%w: metadata project mismatch", ErrCorrupt)
	}
	statusData, _, err := readVerified(filepath.Join(l.path, StatusFilename), maxManagedFile)
	if err != nil {
		return err
	}
	status, err := ParseStatus(statusData)
	if err != nil {
		return err
	}
	if hashBytes(statusData) != metadata.StatusSHA256 || status.UpdatedAt != metadata.StatusUpdated {
		return fmt.Errorf("%w: status metadata mismatch", ErrCorrupt)
	}
	actual := make([]DayRef, 0, len(metadata.Days))
	for _, ref := range metadata.Days {
		data, info, err := readVerified(filepath.Join(l.path, ref.Date+".md"), maxManagedFile)
		if err != nil {
			return err
		}
		records, err := parseDay(data, l.projectID, ref.Date)
		if err != nil {
			return err
		}
		last := records[len(records)-1]
		actual = append(actual, DayRef{Date: ref.Date, UpdatedAt: last.OccurredAt, Objective: last.Objective, SHA256: hashBytes(data), SizeBytes: info.Size()})
	}
	if !equalDayRefs(metadata.Days, actual) {
		return fmt.Errorf("%w: day metadata mismatch", ErrCorrupt)
	}
	items, err := os.ReadDir(l.path)
	if err != nil {
		return err
	}
	allowed := map[string]bool{StatusFilename: true, metadataName: true}
	for _, ref := range metadata.Days {
		allowed[ref.Date+".md"] = true
	}
	for _, item := range items {
		if !allowed[item.Name()] {
			return fmt.Errorf("%w: unknown %s", ErrCorrupt, item.Name())
		}
	}
	return nil
}

// RemoveAssociation archives Derby-owned ledger state and never touches sourcePath.
func (l *Ledger) RemoveAssociation(sourcePath string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	status, err := l.statusLocked()
	if err != nil {
		return "", err
	}
	if status.SourcePath != sourcePath {
		return "", fmt.Errorf("%w: source mismatch", ErrCorrupt)
	}
	if err := l.verifyMetadataLockedMust(); err != nil {
		return "", err
	}
	removed := filepath.Join(l.stateRoot, "ledger", "removed")
	if err := ensurePrivateDirectory(removed); err != nil {
		return "", err
	}
	stamp := l.now().UTC().Format("20060102T150405.000000000Z")
	target := filepath.Join(removed, l.projectID+"-"+stamp)
	for suffix := 2; ; suffix++ {
		if _, err := os.Lstat(target); os.IsNotExist(err) {
			break
		} else if err != nil {
			return "", err
		}
		if suffix > 100 {
			return "", ErrLimit
		}
		target = filepath.Join(removed, fmt.Sprintf("%s-%s-%d", l.projectID, stamp, suffix))
	}
	if err := os.Rename(l.path, target); err != nil {
		return "", err
	}
	if err := platform.SyncDir(filepath.Dir(l.path)); err != nil {
		return target, err
	}
	if err := platform.SyncDir(removed); err != nil {
		return target, err
	}
	if err := l.appendAuditLocked(AuditRecord{SchemaVersion: AuditSchema, Action: "remove", ProjectID: l.projectID, OccurredAt: nowString(l.now), RootPath: sourcePath}); err != nil {
		return target, err
	}
	return target, nil
}

// EnsureRegistrationAudit repairs only the provable crash window where a
// complete initialized ledger exists before its registration audit record.
func (l *Ledger) EnsureRegistrationAudit(rootPath, rootHash string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	status, err := l.statusLocked()
	if err != nil {
		return err
	}
	if status.SourcePath != rootPath || RootHash(rootPath) != rootHash {
		return fmt.Errorf("%w: registration identity", ErrCorrupt)
	}
	metadata, metadataErr := l.metadataLocked()
	if os.IsNotExist(metadataErr) {
		if err := l.reindexLocked(false); err != nil {
			return err
		}
	} else if metadataErr != nil {
		return metadataErr
	} else if err := l.verifyMetadataLocked(metadata); err != nil {
		return err
	}
	path := filepath.Join(l.stateRoot, "ledger", "project-audit.ndjson")
	if data, _, readErr := readVerified(path, maxAuditFile); readErr == nil {
		records, err := decodeAudit(data)
		if err != nil {
			return err
		}
		for _, record := range records {
			if record.Action == "add" && record.ProjectID == l.projectID && record.RootPath == rootPath && record.RootHash == rootHash {
				return nil
			}
		}
	} else if !os.IsNotExist(readErr) {
		return readErr
	}
	return l.appendAuditLocked(AuditRecord{SchemaVersion: AuditSchema, Action: "add", ProjectID: l.projectID, OccurredAt: nowString(l.now), RootPath: rootPath, RootHash: rootHash})
}

func (l *Ledger) verifyMetadataLockedMust() error {
	metadata, err := l.metadataLocked()
	if err != nil {
		return err
	}
	return l.verifyMetadataLocked(metadata)
}

func (l *Ledger) appendAuditLocked(record AuditRecord) error {
	if err := record.Validate(); err != nil {
		return err
	}
	path := filepath.Join(l.stateRoot, "ledger", "project-audit.ndjson")
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	keyedLocks.Lock()
	mu := keyedLocks.values[path]
	if mu == nil {
		mu = &sync.Mutex{}
		keyedLocks.values[path] = mu
	}
	keyedLocks.Unlock()
	mu.Lock()
	defer mu.Unlock()
	if err := ensurePrivateDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	flags := os.O_RDWR | os.O_APPEND | os.O_CREATE | syscall.O_NOFOLLOW
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) {
		file.Close()
		return ErrUnsafe
	}
	if info.Size()+int64(len(encoded)) > maxAuditFile {
		file.Close()
		return ErrLimit
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxAuditFile+1))
	if readErr != nil || int64(len(data)) != info.Size() {
		file.Close()
		if readErr != nil {
			return readErr
		}
		return ErrCorrupt
	}
	loaded, decodeErr := decodeAudit(data)
	if decodeErr != nil {
		file.Close()
		return decodeErr
	}
	for _, retained := range loaded {
		if err := retained.Validate(); err != nil {
			file.Close()
			return fmt.Errorf("%w: audit record: %v", ErrCorrupt, err)
		}
	}
	n, err := file.Write(encoded)
	if err == nil && n != len(encoded) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return platform.SyncDir(filepath.Dir(path))
}

func ValidateAll(stateRoot string, catalog store.ProjectCatalog, tasks store.TaskCatalog, automations store.AutomationCatalog) error {
	if err := validateLedgerRoot(stateRoot); err != nil {
		return err
	}
	expected := map[string]projects.ProjectRecord{}
	roots := map[string]string{}
	for _, project := range catalog.Projects {
		key := strings.ToLower(project.ProjectID)
		if _, ok := expected[key]; ok {
			return fmt.Errorf("duplicate project id %s", project.ProjectID)
		}
		canonical, err := CanonicalRoot(project.RootPath)
		if err != nil {
			return fmt.Errorf("project %s: %w", project.ProjectID, err)
		}
		if canonical != project.RootPath || RootHash(canonical) != project.RootHash {
			return fmt.Errorf("project %s root identity mismatch", project.ProjectID)
		}
		if prior, ok := roots[canonical]; ok {
			return fmt.Errorf("projects %s and %s share root", prior, project.ProjectID)
		}
		roots[canonical] = project.ProjectID
		expected[key] = project
		ledger, _ := New(stateRoot, project.ProjectID)
		if err := verifyPrivateDirectory(ledger.path); err != nil {
			return fmt.Errorf("project %s ledger: %w", project.ProjectID, err)
		}
		metadata, err := ledger.metadataLockedSafe()
		if err != nil {
			return fmt.Errorf("project %s ledger: %w", project.ProjectID, err)
		}
		if err := ledger.verifyMetadataSafe(metadata); err != nil {
			return fmt.Errorf("project %s ledger: %w", project.ProjectID, err)
		}
		status, err := ledger.Status()
		if err != nil {
			return err
		}
		if status.SourcePath != canonical {
			return fmt.Errorf("project %s source mismatch", project.ProjectID)
		}
	}
	projectsDir := filepath.Join(stateRoot, "ledger", "projects")
	items, err := os.ReadDir(projectsDir)
	if os.IsNotExist(err) && len(expected) == 0 {
		items = nil
		err = nil
	}
	if err != nil {
		return err
	}
	for _, item := range items {
		if !item.IsDir() || item.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: projects entry", ErrUnsafe)
		}
		if _, ok := expected[strings.ToLower(item.Name())]; !ok {
			return fmt.Errorf("unknown ledger association %s", item.Name())
		}
	}
	taskIDs := map[string]bool{}
	for _, task := range tasks.Tasks {
		if taskIDs[task.TaskID] {
			return fmt.Errorf("duplicate task id %s", task.TaskID)
		}
		taskIDs[task.TaskID] = true
		if _, ok := expected[strings.ToLower(task.ProjectID)]; !ok {
			return fmt.Errorf("task %s references unknown project", task.TaskID)
		}
	}
	automationIDs := map[string]bool{}
	for _, automation := range automations.Automations {
		if automationIDs[automation.AutomationID] {
			return fmt.Errorf("duplicate automation id %s", automation.AutomationID)
		}
		automationIDs[automation.AutomationID] = true
		if _, ok := expected[strings.ToLower(automation.ProjectID)]; !ok {
			return fmt.Errorf("automation %s references unknown project", automation.AutomationID)
		}
	}
	return nil
}

// RecoverAudit truncates only a partial final NDJSON record while the caller
// holds Derby's exclusive state-root lock. Complete malformed records remain fatal.
func RecoverAudit(stateRoot string) (bool, error) {
	path := filepath.Join(stateRoot, "ledger", "project-audit.ndjson")
	file, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) || info.Size() > maxAuditFile {
		return false, ErrUnsafe
	}
	data, err := io.ReadAll(io.LimitReader(file, maxAuditFile+1))
	if err != nil {
		return false, err
	}
	if int64(len(data)) != info.Size() {
		return false, ErrCorrupt
	}
	if len(data) == 0 || data[len(data)-1] == '\n' {
		_, err := decodeAudit(data)
		return false, err
	}
	last := bytes.LastIndexByte(data, '\n')
	retained := data[:last+1]
	if _, err := decodeAudit(retained); err != nil {
		return false, err
	}
	if err := file.Truncate(int64(len(retained))); err != nil {
		return false, err
	}
	if err := file.Sync(); err != nil {
		return false, err
	}
	if err := platform.SyncDir(filepath.Dir(path)); err != nil {
		return false, err
	}
	return true, nil
}

func validateLedgerRoot(stateRoot string) error {
	root := filepath.Join(stateRoot, "ledger")
	items, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := verifyPrivateDirectory(root); err != nil {
		return err
	}
	hasLedgerState, hasAudit := false, false
	for _, item := range items {
		path := filepath.Join(root, item.Name())
		switch item.Name() {
		case "projects":
			if err := verifyPrivateDirectory(path); err != nil {
				return err
			}
			active, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			hasLedgerState = hasLedgerState || len(active) > 0
		case "removed":
			if err := verifyPrivateDirectory(path); err != nil {
				return err
			}
			archives, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			hasLedgerState = hasLedgerState || len(archives) > 0
			for _, archive := range archives {
				archivePath := filepath.Join(path, archive.Name())
				if archive.Type()&os.ModeSymlink != 0 || !archive.IsDir() {
					return fmt.Errorf("%w: removed entry", ErrUnsafe)
				}
				if err := verifyPrivateDirectory(archivePath); err != nil {
					return err
				}
				files, err := os.ReadDir(archivePath)
				if err != nil {
					return err
				}
				for _, file := range files {
					name := file.Name()
					if name != StatusFilename && name != metadataName && !strings.HasSuffix(name, ".md") {
						return fmt.Errorf("%w: removed file", ErrCorrupt)
					}
					if _, _, err := readVerified(filepath.Join(archivePath, name), maxManagedFile); err != nil {
						return err
					}
				}
				statusData, _, err := readVerified(filepath.Join(archivePath, StatusFilename), maxManagedFile)
				if err != nil {
					return err
				}
				status, err := ParseStatus(statusData)
				if err != nil || !strings.HasPrefix(archive.Name(), status.ProjectID+"-") {
					return fmt.Errorf("%w: removed identity", ErrCorrupt)
				}
				archived := &Ledger{path: archivePath, projectID: status.ProjectID}
				metadata, err := archived.metadataLocked()
				if err != nil {
					return err
				}
				if err := archived.verifyMetadataLocked(metadata); err != nil {
					return err
				}
			}
		case "project-audit.ndjson":
			data, _, err := readVerified(path, maxAuditFile)
			if err != nil {
				return err
			}
			records, err := decodeAudit(data)
			if err != nil {
				return err
			}
			hasAudit = len(records) > 0
			for _, record := range records {
				if err := record.Validate(); err != nil {
					return fmt.Errorf("%w: audit: %v", ErrCorrupt, err)
				}
			}
		default:
			return fmt.Errorf("%w: unknown ledger entry %s", ErrCorrupt, item.Name())
		}
	}
	if hasLedgerState && !hasAudit {
		return fmt.Errorf("%w: ledger audit is missing or empty", ErrCorrupt)
	}
	return nil
}

func (l *Ledger) metadataLockedSafe() (Metadata, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.metadataLocked()
}
func (l *Ledger) verifyMetadataSafe(m Metadata) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.verifyMetadataLocked(m)
}

func CanonicalRoot(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	canonical = filepath.Clean(canonical)
	info, err := os.Lstat(canonical)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("%w: project root", ErrUnsafe)
	}
	return canonical, nil
}

func RootHash(canonical string) string {
	sum := sha256.Sum256([]byte("derby.project-root.v1\x00" + canonical))
	return hex.EncodeToString(sum[:])
}

func renderEntry(entry Entry) ([]byte, error) {
	if err := entry.Validate(); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteString(entryMarker)
	out.Write(encoded)
	out.WriteString(entryJSONEnd)
	out.WriteString("## ")
	out.WriteString(entry.OccurredAt)
	out.WriteString(" — ")
	out.WriteString(singleLine(entry.Objective))
	out.WriteString("\n\n")
	writeList := func(title string, values []string) {
		if len(values) == 0 {
			return
		}
		out.WriteString("### " + title + "\n")
		for _, v := range values {
			out.WriteString("- " + singleLine(v) + "\n")
		}
		out.WriteByte('\n')
	}
	writeList("Changes", entry.Changes)
	writeList("Decisions", entry.Decisions)
	writeList("Verification", entry.Verification)
	writeList("Commits", entry.Commits)
	writeList("Artifacts", entry.Artifacts)
	writeList("Blockers", entry.Blockers)
	if entry.NextAction != "" {
		writeList("Next Action", []string{entry.NextAction})
	}
	return out.Bytes(), nil
}

func parseDay(data []byte, projectID, date string) ([]Entry, error) {
	if len(data) == 0 || len(data) > maxManagedFile {
		return nil, fmt.Errorf("%w: day size", ErrCorrupt)
	}
	parts := bytes.Split(data, []byte(entryMarker))
	if len(parts) < 2 || len(bytes.TrimSpace(parts[0])) != 0 {
		return nil, fmt.Errorf("%w: day marker", ErrCorrupt)
	}
	result := make([]Entry, 0, len(parts)-1)
	for _, part := range parts[1:] {
		end := bytes.Index(part, []byte(entryJSONEnd))
		if end < 0 {
			return nil, fmt.Errorf("%w: entry fence", ErrCorrupt)
		}
		var entry Entry
		if err := decodeExact(part[:end], &entry); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		if err := entry.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		if entry.ProjectID != projectID || entry.Date() != date {
			return nil, fmt.Errorf("%w: entry identity", ErrCorrupt)
		}
		canonical, err := renderEntry(entry)
		if err != nil || !bytes.Equal(append([]byte(entryMarker), part...), canonical) {
			return nil, fmt.Errorf("%w: entry is not canonical", ErrCorrupt)
		}
		result = append(result, entry)
	}
	return result, nil
}

func readVerified(path string, max int64) ([]byte, os.FileInfo, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if before.Mode()&os.ModeSymlink != 0 || !before.Mode().IsRegular() || before.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(before) {
		return nil, nil, ErrUnsafe
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(before, info) || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) {
		return nil, nil, ErrUnsafe
	}
	if info.Size() > max {
		return nil, nil, ErrLimit
	}
	data, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > max {
		return nil, nil, ErrLimit
	}
	return data, info, nil
}

func verifyPrivateDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || info.Mode().Perm() != 0o700 || !platform.OwnedByCurrentUser(info) {
		return ErrUnsafe
	}
	return nil
}

func ensurePrivateDirectory(path string) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || info.Mode().Perm() != 0o700 || !platform.OwnedByCurrentUser(info) {
			return ErrUnsafe
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(path)
	if err := os.Mkdir(path, 0o700); err != nil {
		if os.IsNotExist(err) {
			if err := os.MkdirAll(parent, 0o700); err != nil {
				return err
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				return err
			}
		} else {
			return err
		}
	}
	return platform.SyncDir(parent)
}

func decodeAudit(data []byte) ([]AuditRecord, error) {
	if len(data) == 0 {
		return nil, nil
	}
	if data[len(data)-1] != '\n' {
		return nil, fmt.Errorf("%w: partial audit tail", ErrCorrupt)
	}
	lines := bytes.Split(data[:len(data)-1], []byte{'\n'})
	records := make([]AuditRecord, 0, len(lines))
	for i, line := range lines {
		if len(line) == 0 {
			return nil, fmt.Errorf("%w: blank audit line %d", ErrCorrupt, i+1)
		}
		var record AuditRecord
		if err := decodeExact(line, &record); err != nil {
			return nil, fmt.Errorf("%w: audit line %d: %v", ErrCorrupt, i+1, err)
		}
		records = append(records, record)
	}
	return records, nil
}

func decodeExact(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("extra JSON")
	}
	return nil
}
func hashBytes(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func equalDayRefs(a, b []DayRef) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
func nowString(now func() time.Time) string {
	return now().UTC().Truncate(time.Second).Format(domain.TimestampLayout)
}
func singleLine(value string) string { return strings.Join(strings.Fields(value), " ") }
func fieldError(field, message string) error {
	return domain.ValidationError{Field: field, Code: "invalid_value", Message: message}
}
