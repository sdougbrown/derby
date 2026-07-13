package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const segmentCatalogSchema = "derby.runtime-segments.v1"

type SegmentRecord struct {
	SegmentID         string                `json:"segment_id"`
	ConversationID    string                `json:"conversation_id"`
	JobID             string                `json:"job_id"`
	BackendKind       runconfig.BackendKind `json:"backend_kind"`
	BackendInstanceID *string               `json:"backend_instance_id"`
	BackendGeneration *string               `json:"backend_generation"`
	SessionID         string                `json:"session_id"`
	StartedAt         string                `json:"started_at"`
	LastActiveAt      string                `json:"last_active_at"`
	Active            bool                  `json:"active"`
}

func (r SegmentRecord) Validate() error {
	if err := domain.ValidatePrefixedID("segment_id", r.SegmentID, "seg"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("conversation_id", r.ConversationID, "conv"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("job_id", r.JobID, "job"); err != nil {
		return err
	}
	if err := r.BackendKind.Validate("backend_kind"); err != nil {
		return err
	}
	if r.BackendInstanceID != nil {
		if err := domain.ValidatePrefixedID("backend_instance_id", *r.BackendInstanceID, "bki"); err != nil {
			return err
		}
	}
	if r.BackendKind == runconfig.BackendOpenCodeHTTP && (r.BackendInstanceID == nil || r.BackendGeneration == nil) {
		return domain.ValidationError{Field: "backend_instance_id", Code: "invalid_value", Message: "instance and generation are required for opencode-http"}
	}
	if r.BackendGeneration != nil {
		if err := domain.ValidateHex64("backend_generation", *r.BackendGeneration); err != nil {
			return err
		}
	}
	if r.BackendKind == runconfig.BackendPi && (r.BackendInstanceID != nil || r.BackendGeneration != nil) {
		return domain.ValidationError{Field: "backend_instance_id", Code: "invalid_value", Message: "not valid for Pi"}
	}
	if r.SessionID == "" || len(r.SessionID) > 256 {
		return domain.ValidationError{Field: "session_id", Code: "invalid_value", Message: "must be a bounded runtime-issued identifier"}
	}
	if err := domain.ValidateTimestamp("started_at", r.StartedAt); err != nil {
		return err
	}
	return domain.ValidateTimestamp("last_active_at", r.LastActiveAt)
}

type segmentCatalog struct {
	SchemaVersion string          `json:"schema_version"`
	Segments      []SegmentRecord `json:"segments"`
}
type SegmentStore struct {
	mu       sync.Mutex
	path     string
	now      func() time.Time
	segments []SegmentRecord
}

func NewSegmentStore(stateRoot string, now func() time.Time) (*SegmentStore, error) {
	if err := domain.ValidateAbsolutePath("state_root", stateRoot); err != nil {
		return nil, err
	}
	rootInfo, err := os.Lstat(stateRoot)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("state root is unsafe")
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	path := filepath.Join(stateRoot, "events", "runtime-segments.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(filepath.Dir(path)); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("runtime segment directory is unsafe")
	}
	result := &SegmentStore{path: path, now: now}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("runtime segment catalog is a symlink")
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	catalog, err := store.ReadJSON[segmentCatalog](path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil {
		if catalog.SchemaVersion != segmentCatalogSchema {
			return nil, fmt.Errorf("unsupported runtime segment schema %q", catalog.SchemaVersion)
		}
		seen := map[string]bool{}
		activeConversation := map[string]bool{}
		for _, record := range catalog.Segments {
			if err := record.Validate(); err != nil {
				return nil, err
			}
			if seen[record.SegmentID] {
				return nil, fmt.Errorf("duplicate runtime segment")
			}
			if record.Active && activeConversation[record.ConversationID] {
				return nil, fmt.Errorf("conversation has multiple active runtime segments")
			}
			seen[record.SegmentID] = true
			activeConversation[record.ConversationID] = activeConversation[record.ConversationID] || record.Active
			result.segments = append(result.segments, record)
		}
	}
	return result, nil
}
func (s *SegmentStore) Record(conversationID, jobID string, backendKind runconfig.BackendKind, backendInstanceID, backendGeneration *string, sessionID string) (SegmentRecord, error) {
	if err := domain.ValidatePrefixedID("conversation_id", conversationID, "conv"); err != nil {
		return SegmentRecord{}, err
	}
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		return SegmentRecord{}, err
	}
	if err := backendKind.Validate("backend_kind"); err != nil {
		return SegmentRecord{}, err
	}
	if sessionID == "" || len(sessionID) > 256 {
		return SegmentRecord{}, fmt.Errorf("invalid runtime session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	original := slices.Clone(s.segments)
	now := s.now().UTC().Format(time.RFC3339)
	for i := range s.segments {
		if s.segments[i].ConversationID == conversationID && s.segments[i].Active {
			if s.segments[i].SessionID != sessionID || s.segments[i].BackendKind != backendKind || !sameOptional(s.segments[i].BackendInstanceID, backendInstanceID) || !sameOptional(s.segments[i].BackendGeneration, backendGeneration) {
				s.segments[i].Active = false
				break
			}
			s.segments[i].JobID = jobID
			s.segments[i].LastActiveAt = now
			if err := s.saveLocked(); err != nil {
				s.segments = original
				return SegmentRecord{}, err
			}
			return s.segments[i], nil
		}
	}
	id := segmentID(conversationID, sessionID, backendGeneration)
	record := SegmentRecord{SegmentID: id, ConversationID: conversationID, JobID: jobID, BackendKind: backendKind, BackendInstanceID: cloneOptional(backendInstanceID), BackendGeneration: cloneOptional(backendGeneration), SessionID: sessionID, StartedAt: now, LastActiveAt: now, Active: true}
	if err := record.Validate(); err != nil {
		s.segments = original
		return SegmentRecord{}, err
	}
	s.segments = append(s.segments, record)
	if err := s.saveLocked(); err != nil {
		s.segments = original
		return SegmentRecord{}, err
	}
	return record, nil
}
func (s *SegmentStore) ResumeSession(conversationID string, backendKind runconfig.BackendKind, backendInstanceID, backendGeneration *string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.segments) - 1; i >= 0; i-- {
		record := s.segments[i]
		if record.ConversationID == conversationID && record.Active && record.BackendKind == backendKind && sameOptional(record.BackendInstanceID, backendInstanceID) && sameOptional(record.BackendGeneration, backendGeneration) {
			return record.SessionID, true
		}
	}
	return "", false
}
func (s *SegmentStore) CloseConversation(conversationID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	original := slices.Clone(s.segments)
	changed := false
	for i := range s.segments {
		if s.segments[i].ConversationID == conversationID && s.segments[i].Active {
			s.segments[i].Active = false
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := s.saveLocked(); err != nil {
		s.segments = original
		return err
	}
	return nil
}
func (s *SegmentStore) List() []SegmentRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := append([]SegmentRecord(nil), s.segments...)
	sort.Slice(result, func(i, j int) bool { return result[i].StartedAt < result[j].StartedAt })
	return result
}
func (s *SegmentStore) saveLocked() error {
	return store.WriteJSONAtomic(s.path, segmentCatalog{SchemaVersion: segmentCatalogSchema, Segments: s.segments})
}
func sameOptional(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
func cloneOptional(value *string) *string {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func segmentID(conversationID, sessionID string, generation *string) string {
	generationValue := ""
	if generation != nil {
		generationValue = *generation
	}
	sum := sha256.Sum256([]byte(conversationID + "\x00" + sessionID + "\x00" + generationValue))
	return "seg_" + hex.EncodeToString(sum[:8])
}
