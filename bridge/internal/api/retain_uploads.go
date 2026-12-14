package api

import (
	"errors"

	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

// RetainUploads preserves the first recorded acceptance without restricting
// later use of the same upload. The single catalog write commits the batch.
func (s *CatalogService) RetainUploads(blobIDs []string, receipt uploads.Retention) error {
	if len(blobIDs) == 0 || !s.v2 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		return err
	}
	byID := make(map[string]int, len(snapshot.Work.Uploads))
	for i, upload := range snapshot.Work.Uploads {
		byID[upload.UploadID] = i
	}
	changed := false
	var unavailable error
	for _, id := range blobIDs {
		i, found := byID[id]
		if !found || snapshot.Work.Uploads[i].State != uploads.StateClaimable {
			unavailable = errAttachmentUnavailable
			continue
		}
		if snapshot.Work.Uploads[i].Retention == nil {
			snapshot.Work.Uploads[i].Retention = &receipt
			if err := snapshot.Work.Uploads[i].Validate(); err != nil {
				return err
			}
			changed = true
		}
	}
	if changed {
		return errors.Join(s.writeUploadSnapshot(snapshot), unavailable)
	}
	return unavailable
}
