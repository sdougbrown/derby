package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/sdougbrown/derby/bridge/internal/artifacts"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/events"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
)

type artifactView struct {
	ID        string `json:"id"`
	JobID     string `json:"job_id"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	CreatedAt string `json:"created_at"`
}

func mapArtifactRecord(record artifacts.Record) artifactView {
	return artifactView{
		ID:        record.ArtifactID,
		JobID:     record.JobID,
		Name:      record.Name,
		MediaType: record.MediaType,
		SizeBytes: record.SizeBytes,
		SHA256:    record.SHA256,
		CreatedAt: record.CreatedAt,
	}
}

func (s *CatalogService) initializeArtifactStore() error {
	artifactStore, err := artifacts.NewStore(filepath.Join(s.config.Roots.StateRoot, "artifacts"), int64(s.config.Limits.Artifacts.MaxTotalBytesPerJob), s.now)
	if err != nil {
		return err
	}
	if err := artifactStore.Recover(); err != nil {
		return err
	}
	records, err := artifactStore.All()
	if err != nil {
		return err
	}
	s.mu.RLock()
	snapshot, err := s.loadSnapshot()
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	for _, record := range records {
		if _, found := findJob(snapshot.Work.Jobs, record.JobID); !found {
			return fmt.Errorf("artifact %s references unknown job %s", record.ArtifactID, record.JobID)
		}
	}
	s.artifactStore = artifactStore
	return nil
}

func (s *CatalogService) handleListJobArtifacts(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("jobId")
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	s.mu.RLock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		s.mu.RUnlock()
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	_, found := findJob(snapshot.Work.Jobs, jobID)
	s.mu.RUnlock()
	if !found || s.artifactStore == nil {
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	records, err := s.artifactStore.List(jobID)
	if err != nil {
		WriteError(w, r, notFoundError("artifacts not found"))
		return
	}
	views := make([]artifactView, 0, len(records))
	for _, record := range records {
		views = append(views, mapArtifactRecord(record))
	}
	page, next := slicePage(views, start, pageSize)
	WriteData(w, r, http.StatusOK, listView[artifactView]{Items: page, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}

// BindArtifactRoute mounts the artifact reader on an authenticated mux.
func (s *CatalogService) BindArtifactRoute(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/artifacts/{artifactId}", s.handleGetArtifact)
}

func (s *CatalogService) handleGetArtifact(w http.ResponseWriter, r *http.Request) {
	artifactID := r.PathValue("artifactId")
	// Only v1 has an authoritative artifact producer and job reference.
	if err := domain.ValidatePrefixedID("artifact_id", artifactID, "art"); err != nil || s.v2 || s.artifactStore == nil {
		WriteError(w, r, notFoundError("artifact not found"))
		return
	}
	record, file, err := s.artifactStore.Open(artifactID)
	if err != nil {
		WriteError(w, r, notFoundError("artifact not found"))
		return
	}
	defer file.Close()
	s.mu.RLock()
	snapshot, stateErr := s.loadSnapshot()
	_, jobFound := findJob(snapshot.Work.Jobs, record.JobID)
	s.mu.RUnlock()
	if stateErr != nil || !jobFound {
		WriteError(w, r, notFoundError("artifact not found"))
		return
	}
	etag := `"` + record.SHA256 + `"`
	rangeHeader := r.Header.Get("Range")
	if rangeHeader == "" {
		s.streamArtifactFile(w, r, file, record, etag, nil)
		return
	}
	selectedRange, err := parseUploadByteRange(rangeHeader, record.SizeBytes)
	if err != nil {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", record.SizeBytes))
		w.Header().Set("ETag", etag)
		WriteError(w, r, &APIError{Status: http.StatusRequestedRangeNotSatisfiable, Code: "range_not_satisfiable", Message: "requested range is not satisfiable"})
		return
	}
	s.streamArtifactFile(w, r, file, record, etag, &selectedRange)
}

func (s *CatalogService) streamArtifactFile(w http.ResponseWriter, r *http.Request, file *os.File, record artifacts.Record, etag string, selectedRange *uploadByteRange) {
	start := int64(0)
	length := record.SizeBytes
	status := http.StatusOK
	if selectedRange != nil {
		start = selectedRange.start
		length = selectedRange.end - selectedRange.start + 1
		status = http.StatusPartialContent
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", selectedRange.start, selectedRange.end, record.SizeBytes))
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", record.MediaType)
	w.Header().Set("Content-Disposition", inlineDisposition(record.Name))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Request-ID", RequestID(r.Context()))
	w.WriteHeader(status)
	_, _ = io.CopyN(w, file, length)
}

// publishArtifact is the Derby-owned structured artifact boundary. A caller
// must supply content explicitly while the job is active; terminal scraping and
// undocumented Avenor fields are intentionally not supported.
func (s *CatalogService) publishArtifact(jobID, name, mediaType string, reader io.Reader) (artifacts.Record, error) {
	if s.artifactStore == nil {
		return artifacts.Record{}, fmt.Errorf("artifact store is unavailable")
	}
	if err := s.requireActiveArtifactJob(jobID); err != nil {
		return artifacts.Record{}, err
	}
	journal, err := s.openJobJournal(jobID)
	if err != nil {
		return artifacts.Record{}, err
	}
	if err := s.ensureJournalBaseline(jobID, journal); err != nil {
		return artifacts.Record{}, err
	}
	record, err := s.artifactStore.Publish(jobID, name, mediaType, reader)
	if err != nil {
		return artifacts.Record{}, err
	}

	// Catalog state is acquired before the event-publication mutex, preserving
	// the global catalogs-before-journals/artifacts lock order.
	s.mu.Lock()
	defer s.mu.Unlock()
	s.artifactMu.Lock()
	defer s.artifactMu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return artifacts.Record{}, err
	}
	job, found := findJob(snapshot.Work.Jobs, jobID)
	if !found || (job.State != jobs.StateWorking && job.State != jobs.StateCancelling) {
		return artifacts.Record{}, fmt.Errorf("job %s became terminal before artifact event publication", jobID)
	}
	retained, err := journal.Load()
	if err != nil {
		return artifacts.Record{}, err
	}
	for _, envelope := range retained {
		if envelope.Type != events.EventTypeArtifactCreated {
			continue
		}
		var payload events.ArtifactCreatedPayload
		if json.Unmarshal(envelope.Payload, &payload) == nil && payload.ArtifactID == record.ArtifactID {
			return record, nil
		}
	}
	currentSnapshot := buildJobSnapshotPayload(job, snapshot.Messages.Messages, nil)
	payload := events.ArtifactCreatedPayload{ArtifactID: record.ArtifactID, Name: record.Name, MediaType: record.MediaType, SizeBytes: record.SizeBytes, SHA256: record.SHA256}
	appendEvent := func() (events.Envelope, error) {
		return journal.Append(events.EventTypeArtifactCreated, payload)
	}
	_, absorbed, err := s.appendJournalEvent(jobID, journal, appendEvent, func() (events.JobSnapshotPayload, error) { return currentSnapshot, nil })
	if err != nil {
		return artifacts.Record{}, err
	}
	if absorbed {
		if _, absorbed, err = s.appendJournalEvent(jobID, journal, appendEvent, func() (events.JobSnapshotPayload, error) { return currentSnapshot, nil }); err != nil {
			return artifacts.Record{}, err
		} else if absorbed {
			return artifacts.Record{}, fmt.Errorf("artifact event could not fit after journal compaction")
		}
	}
	return record, nil
}

func (s *CatalogService) requireActiveArtifactJob(jobID string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return err
	}
	job, found := findJob(snapshot.Work.Jobs, jobID)
	if !found {
		return fmt.Errorf("job not found")
	}
	if job.State != jobs.StateWorking && job.State != jobs.StateCancelling {
		return fmt.Errorf("job %s is not active", jobID)
	}
	return nil
}
