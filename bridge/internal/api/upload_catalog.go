package api

import (
	"os"
	"path/filepath"

	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

// The v2 catalog commits uploads, HTTP idempotency records and durable
// submission reservations in a single rename.
type uploadCatalog struct {
	Uploads                []uploads.Record        `json:"uploads"`
	Reservations           []idempotencyRecord     `json:"reservations"`
	SubmissionReservations []submissionReservation `json:"submission_reservations,omitempty"`
	SubmissionAcceptances  []submissionAcceptance  `json:"submission_acceptances,omitempty"`
}

func (s *CatalogService) uploadCatalogPath() string {
	return filepath.Join(filepath.Dir(s.uploadsDir()), "uploads.json")
}

func (s *CatalogService) loadUploadSnapshot() (uploadCatalog, error) {
	var catalog uploadCatalog
	path := s.uploadCatalogPath()
	if err := requirePrivateUploadFile(path); err != nil {
		if os.IsNotExist(err) {
			return catalog, nil
		}
		return catalog, err
	}
	catalog, err := store.ReadJSON[uploadCatalog](path)
	if err != nil {
		return catalog, err
	}
	for _, upload := range catalog.Uploads {
		if err := upload.Validate(); err != nil {
			return catalog, err
		}
	}
	for _, reservation := range catalog.Reservations {
		if err := reservation.Validate(); err != nil {
			return catalog, err
		}
	}
	for _, reservation := range catalog.SubmissionReservations {
		if err := reservation.Validate(); err != nil {
			return catalog, err
		}
	}
	for _, acceptance := range catalog.SubmissionAcceptances {
		if err := acceptance.Validate(); err != nil {
			return catalog, err
		}
	}
	return catalog, nil
}
func (s *CatalogService) writeUploadSnapshot(catalog uploadCatalog) error {
	return store.WriteJSONAtomic(s.uploadCatalogPath(), catalog)
}
