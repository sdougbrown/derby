package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
	"github.com/sdougbrown/poo/core"
)

var ErrAttachmentUnavailable = errors.New("upload attachment unavailable")

// ResolvedAttachment is one upload's verified bytes and recorded media type.
type ResolvedAttachment struct {
	Data      []byte
	MediaType string
}

// ResolveAttachments runs after the owner gate and native session lookup.
// All sessions on the instance have the same owner; the entire batch must be
// published, live and usable as native image input before any bytes are returned.
func (s *CatalogService) ResolveAttachments(ctx context.Context, sessionID string, blobIDs []string) ([][]byte, error) {
	resolved, err := s.ResolveUploadAttachments(ctx, sessionID, blobIDs)
	if err != nil {
		return nil, err
	}
	data := make([][]byte, len(resolved))
	for i, attachment := range resolved {
		data[i] = attachment.Data
	}
	return data, nil
}

// ResolveUploadAttachments returns the verified bytes and recorded media type
// for each blob ID in request order. The whole batch succeeds or fails together.
func (s *CatalogService) ResolveUploadAttachments(ctx context.Context, sessionID string, blobIDs []string) ([]ResolvedAttachment, error) {
	if sessionID == "" || len(blobIDs) > core.MaxInputImages {
		return nil, ErrAttachmentUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	batch, err := s.attachmentBatch(blobIDs)
	if err != nil {
		return nil, err
	}
	resolved := make([]ResolvedAttachment, len(batch))
	for i, upload := range batch {
		attachment, err := s.readVerifiedAttachment(ctx, upload)
		if err != nil {
			return nil, err
		}
		resolved[i] = attachment
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return resolved, nil
}

func (s *CatalogService) readVerifiedAttachment(ctx context.Context, upload uploads.Record) (ResolvedAttachment, error) {
	if err := ctx.Err(); err != nil {
		return ResolvedAttachment{}, err
	}
	file, err := s.openUpload(upload)
	if err != nil {
		return ResolvedAttachment{}, ErrAttachmentUnavailable
	}
	data := make([]byte, upload.ByteLength)
	_, readErr := io.ReadFull(file, data)
	closeErr := file.Close()
	digest := sha256.Sum256(data)
	if readErr != nil || closeErr != nil || hex.EncodeToString(digest[:]) != *upload.SHA256 {
		return ResolvedAttachment{}, ErrAttachmentUnavailable
	}
	if _, err := core.CheckAttachment(core.Attachment{Modality: core.ModalityImage, MediaType: upload.MediaType, Data: data}); err != nil {
		return ResolvedAttachment{}, ErrAttachmentUnavailable
	}
	return ResolvedAttachment{Data: data, MediaType: upload.MediaType}, nil
}

func (s *CatalogService) attachmentBatch(blobIDs []string) ([]uploads.Record, error) {
	s.mu.RLock()
	snapshot, err := s.loadUploadSnapshot()
	s.mu.RUnlock()
	if err != nil {
		return nil, ErrAttachmentUnavailable
	}
	return validateAttachmentBatch(snapshot, blobIDs, s.now())
}

func validateAttachmentBatch(snapshot uploadCatalog, blobIDs []string, now time.Time) ([]uploads.Record, error) {
	if len(blobIDs) > core.MaxInputImages {
		return nil, ErrAttachmentUnavailable
	}
	byID := make(map[string]uploads.Record, len(snapshot.Uploads))
	for _, upload := range snapshot.Uploads {
		byID[upload.UploadID] = upload
	}
	batch := make([]uploads.Record, len(blobIDs))
	reserved := reservedUploadIDs(snapshot, now)
	remaining := int64(core.MaxImageBytes)
	for i, id := range blobIDs {
		upload, found := byID[id]
		if !found || domain.ValidatePrefixedID("blob_id", id, "upl") != nil || upload.State != uploads.StateClaimable || uploadReservationExpired(upload, reserved, now) ||
			upload.ByteLength <= 0 || upload.ByteLength > remaining || !core.IsMediaType(core.ModalityImage, upload.MediaType) {
			return nil, ErrAttachmentUnavailable
		}
		remaining -= upload.ByteLength
		batch[i] = upload
	}
	return batch, nil
}
