package api

import (
	"fmt"

	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

// prepareAttachmentPaths resolves only Derby-managed, durably claimed upload
// content. The paths remain an internal runtime boundary: the installed Avenor
// adapter explicitly rejects them until a versioned attachment contract exists.
func (s *CatalogService) prepareAttachmentPaths(jobID string, attachments []attachmentSnapshot) ([]string, error) {
	s.mu.RLock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	records := make([]uploads.Record, 0, len(attachments))
	seen := make(map[string]struct{}, len(attachments))
	for _, attachment := range attachments {
		if _, duplicate := seen[attachment.UploadID]; duplicate {
			s.mu.RUnlock()
			return nil, fmt.Errorf("duplicate attachment %s", attachment.UploadID)
		}
		seen[attachment.UploadID] = struct{}{}
		upload, index := findUpload(snapshot.Work.Uploads, attachment.UploadID)
		if index < 0 || upload.State != uploads.StateClaimed || upload.ClaimedJobID == nil || *upload.ClaimedJobID != jobID {
			s.mu.RUnlock()
			return nil, fmt.Errorf("attachment %s is not claimed by job %s", attachment.UploadID, jobID)
		}
		if upload.Filename != attachment.Filename || upload.MediaType != attachment.MediaType || upload.ByteLength != attachment.SizeBytes {
			s.mu.RUnlock()
			return nil, fmt.Errorf("attachment %s metadata changed after submission", attachment.UploadID)
		}
		records = append(records, upload)
	}
	s.mu.RUnlock()

	paths := make([]string, 0, len(records))
	for _, upload := range records {
		file, err := s.openVerifiedUpload(upload)
		if err != nil {
			return nil, fmt.Errorf("verify attachment %s: %w", upload.UploadID, err)
		}
		if err := file.Close(); err != nil {
			return nil, fmt.Errorf("close attachment %s: %w", upload.UploadID, err)
		}
		paths = append(paths, s.uploadContentPath(upload.UploadID))
	}
	return paths, nil
}
