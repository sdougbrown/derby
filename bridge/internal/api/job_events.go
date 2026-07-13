package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/events"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
)

const projectionCheckpointInterval = 250 * time.Millisecond

func (s *CatalogService) handleStreamJobEvents(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("jobId")
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	if _, err := s.currentJobSnapshot(jobID, nil); err != nil {
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteError(w, r, serviceUnavailableError(fmt.Errorf("streaming is unavailable")))
		return
	}
	journal, err := s.openJobJournal(jobID)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if err := s.ensureJournalBaseline(jobID, journal); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	subscription, err := s.eventHub.Subscribe(jobID)
	if err != nil {
		if errors.Is(err, events.ErrHubFull) || errors.Is(err, events.ErrHubClosed) {
			WriteError(w, r, serviceUnavailableError(err))
			return
		}
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	defer subscription.Close()
	var cursor *events.EventCursor
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		parsed, parseErr := events.ParseCursor(raw)
		if parseErr == nil {
			cursor = &parsed
		}
	}
	replay, _, err := journal.Replay(cursor)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	controller := http.NewResponseController(w)
	refreshWriteDeadline := func() error {
		return controller.SetWriteDeadline(time.Now().Add(s.sseWriteLimit))
	}
	if err := refreshWriteDeadline(); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	lastSent := events.EventCursor{}
	for _, event := range replay {
		if err := refreshWriteDeadline(); err != nil {
			return
		}
		if err := writeSSEEvent(w, event); err != nil {
			return
		}
		flusher.Flush()
		lastSent = event.Cursor()
		if isTerminalSnapshot(event) {
			return
		}
	}
	keepalive := time.NewTicker(s.sseKeepalive)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			if err := refreshWriteDeadline(); err != nil {
				return
			}
			if _, err := w.Write([]byte(": keepalive\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case event, ok := <-subscription.Events():
			if !ok {
				return
			}
			if lastSent.StreamID != "" {
				if event.StreamID != lastSent.StreamID {
					return
				}
				if event.EventID <= lastSent.EventID {
					continue
				}
			}
			if err := refreshWriteDeadline(); err != nil {
				return
			}
			if err := writeSSEEvent(w, event); err != nil {
				return
			}
			flusher.Flush()
			lastSent = event.Cursor()
			if isTerminalSnapshot(event) {
				return
			}
		}
	}
}

func writeSSEEvent(w http.ResponseWriter, event events.Envelope) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "id: %s\ndata: %s\n\n", event.Cursor().String(), data)
	return err
}

func isTerminalSnapshot(event events.Envelope) bool {
	if event.Type != events.EventTypeJobSnapshot {
		return false
	}
	var payload events.JobSnapshotPayload
	if json.Unmarshal(event.Payload, &payload) != nil {
		return false
	}
	return payload.Job.State.Terminal()
}

func (s *CatalogService) closeEventStreams() {
	if s == nil || s.eventHub == nil {
		return
	}
	s.eventHub.Close()
}

func (s *CatalogService) publishEvent(event events.Envelope) {
	if s == nil || s.eventHub == nil {
		return
	}
	s.eventHub.Publish(event)
}

func (s *CatalogService) resetEventSubscribers(jobID string) {
	if s == nil || s.eventHub == nil {
		return
	}
	s.eventHub.Reset(jobID)
}

func (s *CatalogService) openJobJournal(jobID string) (*events.Journal, error) {
	return events.OpenJournal(s.journalPath(jobID), streamID(jobID), jobID, s.config.Limits.Events.MaxJournalBytes, s.now)
}

func (s *CatalogService) ensureJournalBaseline(jobID string, journal *events.Journal) error {
	records, err := journal.Load()
	if err != nil {
		return err
	}
	snapshot, err := s.currentJobSnapshot(jobID, nil)
	if err != nil {
		return err
	}
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].Type != events.EventTypeJobSnapshot {
			continue
		}
		if !snapshot.Job.State.Terminal() {
			return nil
		}
		var retained events.JobSnapshotPayload
		if json.Unmarshal(records[i].Payload, &retained) == nil && retained.Job.State == snapshot.Job.State && retained.Job.UpdatedAt == snapshot.Job.UpdatedAt && retained.Job.AnswerText == snapshot.Job.AnswerText && retained.Job.FailureCode == snapshot.Job.FailureCode {
			return nil
		}
		break
	}
	if _, err := journal.AppendSnapshot(snapshot); err == nil {
		return nil
	} else if !errors.Is(err, events.ErrJournalLimit) {
		return err
	}
	result, err := journal.Compact(snapshot)
	if err != nil {
		return err
	}
	s.resetEventSubscribers(jobID)
	if result.SnapshotOnly {
		return nil
	}
	_, err = journal.AppendSnapshot(snapshot)
	return err
}

func (s *CatalogService) currentJobSnapshot(jobID string, answerOverride *string) (events.JobSnapshotPayload, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return events.JobSnapshotPayload{}, err
	}
	job, ok := findJob(snapshot.Work.Jobs, jobID)
	if !ok {
		return events.JobSnapshotPayload{}, fmt.Errorf("job not found")
	}
	return buildJobSnapshotPayload(job, snapshot.Messages.Messages, answerOverride), nil
}

func buildJobSnapshotPayload(job jobs.Record, messages []messageRecord, answerOverride *string) events.JobSnapshotPayload {
	prompt := jobPrompt(messages, job.JobID)
	payload := events.JobSnapshotPayload{
		ConversationID: job.ConversationID,
		Job: events.JobSnapshotJob{
			ID:                job.JobID,
			ConversationID:    job.ConversationID,
			State:             job.State,
			CreatedAt:         job.CreatedAt,
			UpdatedAt:         job.UpdatedAt,
			RetryOf:           job.RetryOf,
			ResolvedRunConfig: job.ResolvedRunConfig,
			Prompt:            derefString(prompt.Text),
			Attachments:       mapEventAttachments(prompt.Attachments),
		},
	}
	if answerOverride != nil {
		payload.Job.AnswerText = *answerOverride
	}
	for _, message := range messages {
		if message.JobID == nil || *message.JobID != job.JobID {
			continue
		}
		if answerOverride == nil && message.Role == messageRoleAssistant && message.Text != nil {
			payload.Job.AnswerText = *message.Text
		}
		if message.Role == messageRoleStatus && message.StatusCode != nil {
			payload.Job.FailureCode = *message.StatusCode
		}
	}
	return payload
}

func mapEventAttachments(attachments []attachmentSnapshot) []events.AttachmentRef {
	items := make([]events.AttachmentRef, 0, len(attachments))
	for _, attachment := range attachments {
		items = append(items, events.AttachmentRef{UploadID: attachment.UploadID, Filename: attachment.Filename, MediaType: attachment.MediaType, SizeBytes: attachment.SizeBytes})
	}
	return items
}

func (s *CatalogService) appendJournalEvent(jobID string, journal *events.Journal, appendEvent func() (events.Envelope, error), currentSnapshot func() (events.JobSnapshotPayload, error)) (events.Envelope, bool, error) {
	event, err := appendEvent()
	if err == nil {
		s.publishEvent(event)
		return event, false, nil
	}
	if !errors.Is(err, events.ErrJournalLimit) {
		return events.Envelope{}, false, err
	}
	snapshot, snapshotErr := currentSnapshot()
	if snapshotErr != nil {
		return events.Envelope{}, false, snapshotErr
	}
	result, compactErr := journal.Compact(snapshot)
	if compactErr != nil {
		return events.Envelope{}, false, compactErr
	}
	s.resetEventSubscribers(jobID)
	if result.SnapshotOnly {
		return events.Envelope{}, true, nil
	}
	event, err = appendEvent()
	if err != nil {
		return events.Envelope{}, false, err
	}
	s.publishEvent(event)
	return event, false, nil
}

func (s *CatalogService) maybePersistAnswer(job jobs.Record, messageID, text string, last *time.Time, force bool) error {
	if !force && !shouldCheckpoint(s.now(), last) {
		return nil
	}
	if err := s.persistAnswer(job, messageID, text); err != nil {
		return err
	}
	stampCheckpoint(s.now(), last)
	return nil
}

func (s *CatalogService) maybeCheckpointJobSnapshot(jobID string, answerOverride *string, journal *events.Journal, last *time.Time, force bool) error {
	if !force && !shouldCheckpoint(s.now(), last) {
		return nil
	}
	snapshot, err := s.currentJobSnapshot(jobID, answerOverride)
	if err != nil {
		return err
	}
	_, _, err = s.appendJournalEvent(jobID, journal, func() (events.Envelope, error) {
		return journal.AppendSnapshot(snapshot)
	}, func() (events.JobSnapshotPayload, error) {
		return snapshot, nil
	})
	if err != nil {
		return err
	}
	stampCheckpoint(s.now(), last)
	return nil
}

func shouldCheckpoint(now time.Time, last *time.Time) bool {
	if last == nil || last.IsZero() {
		return true
	}
	return now.Sub(*last) >= projectionCheckpointInterval
}

func stampCheckpoint(now time.Time, last *time.Time) {
	if last == nil {
		return
	}
	*last = now
}
