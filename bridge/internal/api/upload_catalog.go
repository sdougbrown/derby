package api

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

// The v2 catalog commits reservations and their replay records in a single
// rename. It does not load or write the v1 work and job catalogs.
type uploadCatalog struct {
	Uploads      []uploads.Record    `json:"uploads"`
	Reservations []idempotencyRecord `json:"reservations"`
}

func (s *CatalogService) uploadCatalogPath() string {
	return filepath.Join(filepath.Dir(s.uploadsDir()), "uploads.json")
}

func (s *CatalogService) loadUploadSnapshot() (stateSnapshot, error) {
	if !s.v2 {
		return s.loadSnapshot()
	}
	var snapshot stateSnapshot
	path := s.uploadCatalogPath()
	if err := requirePrivateUploadFile(path); err != nil {
		if os.IsNotExist(err) {
			return snapshot, nil
		}
		return snapshot, err
	}
	catalog, err := store.ReadJSON[uploadCatalog](path)
	if err != nil {
		return snapshot, err
	}
	for _, upload := range catalog.Uploads {
		if upload.State == uploads.StateClaimed || upload.State == uploads.StateConsumed {
			return snapshot, fmt.Errorf("legacy upload claim in v2 catalog")
		}
		if err := upload.Validate(); err != nil {
			return snapshot, err
		}
	}
	for _, reservation := range catalog.Reservations {
		if err := reservation.Validate(); err != nil {
			return snapshot, err
		}
	}
	snapshot.Work.Uploads = catalog.Uploads
	snapshot.Idempotency.Records = catalog.Reservations
	return snapshot, nil
}

func (s *CatalogService) writeUploadSnapshot(snapshot stateSnapshot) error {
	if !s.v2 {
		return s.writeWorkAndIdempotency(snapshot)
	}
	return store.WriteJSONAtomic(s.uploadCatalogPath(), uploadCatalog{
		Uploads:      snapshot.Work.Uploads,
		Reservations: snapshot.Idempotency.Records,
	})
}
