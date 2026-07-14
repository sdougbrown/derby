// Package artifacts stores bounded Derby-owned job artifacts in private,
// content-addressed files. It does not infer artifacts from terminal output or
// add provider-specific runtime fields.
package artifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const (
	SchemaVersion    = "derby.artifact.v1"
	maxArtifactBytes = 50 << 20
)

var ErrLimitExceeded = errors.New("artifact byte limit exceeded")

type Record struct {
	SchemaVersion string `json:"schema_version"`
	ArtifactID    string `json:"artifact_id"`
	JobID         string `json:"job_id"`
	Name          string `json:"name"`
	MediaType     string `json:"media_type"`
	SizeBytes     int64  `json:"size_bytes"`
	SHA256        string `json:"sha256"`
	CreatedAt     string `json:"created_at"`
}

func (r Record) Validate() error {
	if r.SchemaVersion != SchemaVersion {
		return domain.ValidationError{Field: "schema_version", Code: "unsupported_schema_version", Message: r.SchemaVersion}
	}
	if err := domain.ValidatePrefixedID("artifact_id", r.ArtifactID, "art"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("job_id", r.JobID, "job"); err != nil {
		return err
	}
	if len(r.Name) > 255 {
		return domain.ValidationError{Field: "name", Code: "invalid_value", Message: "must not exceed 255 bytes"}
	}
	if err := domain.ValidateFilename("name", r.Name); err != nil {
		return err
	}
	if err := domain.ValidateMediaType("media_type", r.MediaType); err != nil {
		return err
	}
	if err := domain.ValidateNonNegativeInt64("size_bytes", r.SizeBytes); err != nil {
		return err
	}
	if r.SizeBytes > maxArtifactBytes {
		return domain.ValidationError{Field: "size_bytes", Code: "invalid_value", Message: "must not exceed 52428800 bytes"}
	}
	if err := domain.ValidateHex64("sha256", r.SHA256); err != nil {
		return err
	}
	return domain.ValidateTimestamp("created_at", r.CreatedAt)
}

type Store struct {
	root           string
	maxBytesPerJob int64
	now            func() time.Time
	mu             sync.Mutex
}

func NewStore(root string, maxBytesPerJob int64, now func() time.Time) (*Store, error) {
	if !filepath.IsAbs(root) {
		return nil, domain.ValidationError{Field: "artifact_root", Code: "invalid_value", Message: "must be absolute"}
	}
	if maxBytesPerJob < 1 {
		return nil, domain.ValidationError{Field: "max_bytes_per_job", Code: "invalid_value", Message: "must be positive"}
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	result := &Store{root: filepath.Clean(root), maxBytesPerJob: maxBytesPerJob, now: now}
	if err := result.ensureRoot(); err != nil {
		return nil, err
	}
	return result, nil
}

// Recover removes only private temporary files and content files that have no
// metadata (the provable publish-before-metadata crash window). Every other
// unknown, unsafe, corrupt, or incomplete state is refused.
func (s *Store) Recover() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureRoot(); err != nil {
		return err
	}
	jobIDs, err := s.jobIDsLocked()
	if err != nil {
		return err
	}
	seenArtifacts := make(map[string]string)
	for _, jobID := range jobIDs {
		jobDir := s.jobDir(jobID)
		entries, err := os.ReadDir(jobDir)
		if err != nil {
			return err
		}
		metadata := make(map[string]bool)
		content := make(map[string]bool)
		removed := false
		for _, entry := range entries {
			name := entry.Name()
			path := filepath.Join(jobDir, name)
			switch {
			case strings.HasPrefix(name, ".tmp-"):
				if err := requirePrivateRegular(path); err != nil {
					return err
				}
				if err := os.Remove(path); err != nil {
					return err
				}
				removed = true
			case strings.HasSuffix(name, ".json"):
				artifactID := strings.TrimSuffix(name, ".json")
				if err := domain.ValidatePrefixedID("artifact_id", artifactID, "art"); err != nil {
					return fmt.Errorf("invalid artifact metadata entry %q: %w", name, err)
				}
				metadata[artifactID] = true
			case strings.HasSuffix(name, ".bin"):
				artifactID := strings.TrimSuffix(name, ".bin")
				if err := domain.ValidatePrefixedID("artifact_id", artifactID, "art"); err != nil {
					return fmt.Errorf("invalid artifact content entry %q: %w", name, err)
				}
				content[artifactID] = true
			default:
				return fmt.Errorf("unknown artifact state entry %q", filepath.Join(jobID, name))
			}
		}
		for artifactID := range content {
			if metadata[artifactID] {
				continue
			}
			path := s.contentPath(jobID, artifactID)
			if err := requirePrivateRegular(path); err != nil {
				return err
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			removed = true
		}
		for artifactID := range metadata {
			if !content[artifactID] {
				return fmt.Errorf("artifact %s metadata has no content", artifactID)
			}
			if previousJob, duplicate := seenArtifacts[artifactID]; duplicate {
				return fmt.Errorf("artifact %s appears under both %s and %s", artifactID, previousJob, jobID)
			}
			seenArtifacts[artifactID] = jobID
			record, err := s.readRecordAt(jobID, artifactID)
			if err != nil {
				return err
			}
			if err := s.verifyContent(record); err != nil {
				return err
			}
		}
		if removed {
			if err := platform.SyncDir(jobDir); err != nil {
				return err
			}
		}
	}
	return platform.SyncDir(s.root)
}

func (s *Store) Publish(jobID, name, mediaType string, reader io.Reader) (Record, error) {
	if reader == nil {
		return Record{}, fmt.Errorf("artifact reader is required")
	}
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		return Record{}, err
	}
	if len(name) > 255 {
		return Record{}, domain.ValidationError{Field: "name", Code: "invalid_value", Message: "must not exceed 255 bytes"}
	}
	if err := domain.ValidateFilename("name", name); err != nil {
		return Record{}, err
	}
	mediaType, err := normalizeMediaType(mediaType)
	if err != nil {
		return Record{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureRoot(); err != nil {
		return Record{}, err
	}
	if err := s.ensureJobDir(jobID); err != nil {
		return Record{}, err
	}
	used, err := s.usedBytesLocked(jobID)
	if err != nil {
		return Record{}, err
	}

	temp, err := os.CreateTemp(s.jobDir(jobID), ".tmp-artifact-*")
	if err != nil {
		return Record{}, err
	}
	tempPath := temp.Name()
	cleanup := func(result error) (Record, error) {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return Record{}, result
	}
	if err := temp.Chmod(0o600); err != nil {
		return cleanup(err)
	}
	digestWriter := sha256.New()
	streamLimit := s.maxBytesPerJob
	if streamLimit > maxArtifactBytes {
		streamLimit = maxArtifactBytes
	}
	written, err := io.Copy(io.MultiWriter(temp, digestWriter), io.LimitReader(reader, streamLimit+1))
	if err != nil {
		return cleanup(err)
	}
	if written > streamLimit {
		return cleanup(ErrLimitExceeded)
	}
	if err := temp.Sync(); err != nil {
		return cleanup(err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return Record{}, err
	}

	digest := hex.EncodeToString(digestWriter.Sum(nil))
	artifactID := makeArtifactID(jobID, name, digest)
	record := Record{
		SchemaVersion: SchemaVersion,
		ArtifactID:    artifactID,
		JobID:         jobID,
		Name:          name,
		MediaType:     mediaType,
		SizeBytes:     written,
		SHA256:        digest,
		CreatedAt:     s.now().UTC().Format(domain.TimestampLayout),
	}
	if existing, err := s.readRecordAt(jobID, artifactID); err == nil {
		_ = os.Remove(tempPath)
		if !sameArtifact(existing, record) {
			return Record{}, fmt.Errorf("artifact id collision")
		}
		if err := s.verifyContent(existing); err != nil {
			return Record{}, err
		}
		return existing, nil
	} else if !os.IsNotExist(err) {
		_ = os.Remove(tempPath)
		return Record{}, err
	}
	if written > s.maxBytesPerJob-used {
		return cleanup(ErrLimitExceeded)
	}

	contentPath := s.contentPath(jobID, artifactID)
	if err := os.Link(tempPath, contentPath); err != nil {
		return cleanup(fmt.Errorf("publish artifact content without replacement: %w", err))
	}
	if err := os.Remove(tempPath); err != nil {
		return Record{}, err
	}
	if err := platform.SyncDir(s.jobDir(jobID)); err != nil {
		return Record{}, err
	}
	metadataPath := s.metadataPath(jobID, artifactID)
	if err := store.WriteJSONAtomic(metadataPath, record); err != nil {
		// The atomic writer can report a directory-sync error after rename. Keep
		// a complete valid pair; remove only a content-only interrupted pair.
		if committed, readErr := s.readRecordAt(jobID, artifactID); readErr == nil && sameArtifact(committed, record) {
			return Record{}, err
		}
		if _, statErr := os.Lstat(metadataPath); os.IsNotExist(statErr) {
			if removeErr := os.Remove(contentPath); removeErr != nil {
				return Record{}, errors.Join(err, removeErr)
			}
			_ = platform.SyncDir(s.jobDir(jobID))
		}
		return Record{}, err
	}
	return record, nil
}

func (s *Store) List(jobID string) ([]Record, error) {
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked(jobID)
}

func (s *Store) All() ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobIDs, err := s.jobIDsLocked()
	if err != nil {
		return nil, err
	}
	all := make([]Record, 0)
	for _, jobID := range jobIDs {
		records, err := s.listLocked(jobID)
		if err != nil {
			return nil, err
		}
		all = append(all, records...)
	}
	return all, nil
}

func (s *Store) Get(artifactID string) (Record, error) {
	if err := domain.ValidatePrefixedID("artifact_id", artifactID, "art"); err != nil {
		return Record{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	jobID, err := s.findArtifactJobLocked(artifactID)
	if err != nil {
		return Record{}, err
	}
	return s.readRecordAt(jobID, artifactID)
}

// Open verifies metadata, private file identity, size, and SHA-256 before
// returning a descriptor positioned at byte zero.
func (s *Store) Open(artifactID string) (Record, *os.File, error) {
	if err := domain.ValidatePrefixedID("artifact_id", artifactID, "art"); err != nil {
		return Record{}, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	jobID, err := s.findArtifactJobLocked(artifactID)
	if err != nil {
		return Record{}, nil, err
	}
	record, err := s.readRecordAt(jobID, artifactID)
	if err != nil {
		return Record{}, nil, err
	}
	file, err := s.openContent(record)
	if err != nil {
		return Record{}, nil, err
	}
	return record, file, nil
}

func (s *Store) listLocked(jobID string) ([]Record, error) {
	if err := s.verifyJobDir(jobID); err != nil {
		if os.IsNotExist(err) {
			return []Record{}, nil
		}
		return nil, err
	}
	entries, err := os.ReadDir(s.jobDir(jobID))
	if err != nil {
		return nil, err
	}
	metadata := make(map[string]bool)
	content := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case strings.HasSuffix(name, ".json"):
			artifactID := strings.TrimSuffix(name, ".json")
			if err := domain.ValidatePrefixedID("artifact_id", artifactID, "art"); err != nil {
				return nil, err
			}
			metadata[artifactID] = true
		case strings.HasSuffix(name, ".bin"):
			artifactID := strings.TrimSuffix(name, ".bin")
			if err := domain.ValidatePrefixedID("artifact_id", artifactID, "art"); err != nil {
				return nil, err
			}
			content[artifactID] = true
		default:
			return nil, fmt.Errorf("unknown artifact state entry %q", filepath.Join(jobID, name))
		}
	}
	records := make([]Record, 0, len(metadata))
	for artifactID := range metadata {
		if !content[artifactID] {
			return nil, fmt.Errorf("artifact %s metadata has no content", artifactID)
		}
		record, err := s.readRecordAt(jobID, artifactID)
		if err != nil {
			return nil, err
		}
		if err := s.verifyContentFileIdentity(record); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	for artifactID := range content {
		if !metadata[artifactID] {
			return nil, fmt.Errorf("artifact %s content has no metadata; recovery required", artifactID)
		}
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].CreatedAt == records[j].CreatedAt {
			return records[i].ArtifactID < records[j].ArtifactID
		}
		return records[i].CreatedAt < records[j].CreatedAt
	})
	return records, nil
}

func (s *Store) usedBytesLocked(jobID string) (int64, error) {
	records, err := s.listLocked(jobID)
	if err != nil {
		return 0, err
	}
	var used int64
	for _, record := range records {
		if record.SizeBytes > s.maxBytesPerJob-used {
			return 0, ErrLimitExceeded
		}
		used += record.SizeBytes
	}
	return used, nil
}

func (s *Store) readRecordAt(jobID, artifactID string) (Record, error) {
	if err := s.verifyJobDir(jobID); err != nil {
		return Record{}, err
	}
	file, err := os.OpenFile(s.metadataPath(jobID, artifactID), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return Record{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) || info.Size() > 64<<10 {
		return Record{}, fmt.Errorf("artifact metadata is unsafe")
	}
	var record Record
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil {
		return Record{}, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return Record{}, fmt.Errorf("artifact metadata contains trailing data")
	}
	if err := record.Validate(); err != nil {
		return Record{}, err
	}
	if record.JobID != jobID || record.ArtifactID != artifactID {
		return Record{}, fmt.Errorf("artifact metadata identity mismatch")
	}
	return record, nil
}

func (s *Store) findArtifactJobLocked(artifactID string) (string, error) {
	jobIDs, err := s.jobIDsLocked()
	if err != nil {
		return "", err
	}
	found := ""
	for _, jobID := range jobIDs {
		path := s.metadataPath(jobID, artifactID)
		if _, err := os.Lstat(path); err == nil {
			if found != "" {
				return "", fmt.Errorf("duplicate artifact identity %s", artifactID)
			}
			found = jobID
		} else if !os.IsNotExist(err) {
			return "", err
		}
	}
	if found == "" {
		return "", os.ErrNotExist
	}
	return found, nil
}

func (s *Store) jobIDsLocked() ([]string, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	jobIDs := make([]string, 0, len(entries))
	for _, entry := range entries {
		jobID := entry.Name()
		if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
			return nil, fmt.Errorf("unknown artifact root entry %q", jobID)
		}
		if err := s.verifyJobDir(jobID); err != nil {
			return nil, err
		}
		jobIDs = append(jobIDs, jobID)
	}
	sort.Strings(jobIDs)
	return jobIDs, nil
}

func (s *Store) openContent(record Record) (*os.File, error) {
	file, err := os.OpenFile(s.contentPath(record.JobID, record.ArtifactID), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*os.File, error) {
		_ = file.Close()
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) || info.Size() != record.SizeBytes {
		return fail(fmt.Errorf("artifact content is unsafe or inconsistent"))
	}
	digest := sha256.New()
	size, err := io.Copy(digest, file)
	if err != nil {
		return fail(err)
	}
	if size != record.SizeBytes || hex.EncodeToString(digest.Sum(nil)) != record.SHA256 {
		return fail(fmt.Errorf("artifact %s content identity mismatch", record.ArtifactID))
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return fail(err)
	}
	return file, nil
}

func (s *Store) verifyContent(record Record) error {
	file, err := s.openContent(record)
	if err != nil {
		return err
	}
	return file.Close()
}

func (s *Store) verifyContentFileIdentity(record Record) error {
	if err := s.verifyJobDir(record.JobID); err != nil {
		return err
	}
	file, err := os.OpenFile(s.contentPath(record.JobID, record.ArtifactID), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) || info.Size() != record.SizeBytes {
		return fmt.Errorf("artifact content is unsafe or inconsistent")
	}
	return nil
}

func (s *Store) ensureRoot() error {
	created := false
	if err := os.Mkdir(s.root, 0o700); err == nil {
		created = true
	} else if !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(s.root)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 || !platform.OwnedByCurrentUser(info) {
		return fmt.Errorf("artifact root is unsafe")
	}
	if created {
		return platform.SyncDir(filepath.Dir(s.root))
	}
	return nil
}

func (s *Store) ensureJobDir(jobID string) error {
	path := s.jobDir(jobID)
	created := false
	if err := os.Mkdir(path, 0o700); err == nil {
		created = true
	} else if !os.IsExist(err) {
		return err
	}
	if err := s.verifyJobDir(jobID); err != nil {
		return err
	}
	if created {
		return platform.SyncDir(s.root)
	}
	return nil
}

func (s *Store) verifyJobDir(jobID string) error {
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		return err
	}
	info, err := os.Lstat(s.jobDir(jobID))
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 || !platform.OwnedByCurrentUser(info) {
		return fmt.Errorf("artifact job directory is unsafe")
	}
	return nil
}

func requirePrivateRegular(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) {
		return fmt.Errorf("artifact path is unsafe")
	}
	return nil
}

func normalizeMediaType(raw string) (string, error) {
	parsed, parameters, err := mime.ParseMediaType(strings.TrimSpace(raw))
	if err != nil || len(parameters) != 0 {
		return "", domain.ValidationError{Field: "media_type", Code: "invalid_value", Message: raw}
	}
	parsed = strings.ToLower(parsed)
	if err := domain.ValidateMediaType("media_type", parsed); err != nil {
		return "", err
	}
	return parsed, nil
}

func sameArtifact(left, right Record) bool {
	return left.SchemaVersion == right.SchemaVersion && left.ArtifactID == right.ArtifactID && left.JobID == right.JobID && left.Name == right.Name && left.MediaType == right.MediaType && left.SizeBytes == right.SizeBytes && left.SHA256 == right.SHA256
}

func makeArtifactID(jobID, name, digest string) string {
	sum := sha256.Sum256([]byte(jobID + "\x00" + name + "\x00" + digest))
	return "art_" + hex.EncodeToString(sum[:12])
}

func (s *Store) jobDir(jobID string) string {
	return filepath.Join(s.root, jobID)
}

func (s *Store) metadataPath(jobID, artifactID string) string {
	return filepath.Join(s.jobDir(jobID), artifactID+".json")
}

func (s *Store) contentPath(jobID, artifactID string) string {
	return filepath.Join(s.jobDir(jobID), artifactID+".bin")
}
