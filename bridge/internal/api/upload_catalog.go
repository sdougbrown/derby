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
		if upload.State == uploads.StateClaimed || upload.State == uploads.StateConsumed {
			return catalog, fmt.Errorf("legacy upload claim in v2 catalog")
		}
		if err := upload.Validate(); err != nil {
			return catalog, err
		}
	}
	for _, reservation := range catalog.Reservations {
		if err := reservation.Validate(); err != nil {
			return catalog, err
		}
	}
	return catalog, nil
}
func (s *CatalogService) writeUploadSnapshot(catalog uploadCatalog) error {
	return store.WriteJSONAtomic(s.uploadCatalogPath(), catalog)
}
