package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

const (
	maxInputImages = 10_000
	maxImageBytes  = 5 << 20
)

var imageMediaTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
	"image/webp": true,
}

func imageMediaType(head []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", true
	case bytes.HasPrefix(head, []byte("\xff\xd8\xff")):
		return "image/jpeg", true
	case bytes.HasPrefix(head, []byte("GIF87a")), bytes.HasPrefix(head, []byte("GIF89a")):
		return "image/gif", true
	case len(head) > 12 && bytes.HasPrefix(head, []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")):
		return "image/webp", true
	}
	return "", false
}

func checkImageAttachment(mediaType string, data []byte) (string, error) {
	if len(data) > maxImageBytes {
		return "", fmt.Errorf("the attachment is %d bytes, larger than the %d a model takes", len(data), maxImageBytes)
	}
	media, ok := imageMediaType(data)
	if !ok {
		return "", fmt.Errorf("the bytes are not an image the session reads")
	}
	if mediaType != "" && mediaType != media {
		return "", fmt.Errorf("the image is declared %q, and its bytes are %q", mediaType, media)
	}
	if !imageMediaTypes[media] {
		return "", fmt.Errorf("the bytes are %q, which no provider takes", media)
	}
	return media, nil
}

var ErrAttachmentUnavailable = errors.New("upload attachment unavailable")

// ResolvedAttachment is one upload's verified bytes and recorded media type.
type ResolvedAttachment struct {
	Data      []byte
	MediaType string
}

// ResolveUploadAttachments returns the verified bytes and recorded media type
// for each blob ID in request order. The whole batch succeeds or fails together.
func (s *CatalogService) ResolveUploadAttachments(ctx context.Context, sessionID string, blobIDs []string) ([]ResolvedAttachment, error) {
	if sessionID == "" || len(blobIDs) > maxInputImages {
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
	if _, err := checkImageAttachment(upload.MediaType, data); err != nil {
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
	if len(blobIDs) > maxInputImages {
		return nil, ErrAttachmentUnavailable
	}
	byID := make(map[string]uploads.Record, len(snapshot.Uploads))
	for _, upload := range snapshot.Uploads {
		byID[upload.UploadID] = upload
	}
	batch := make([]uploads.Record, len(blobIDs))
	reserved := reservedUploadIDs(snapshot, now)
	remaining := int64(maxImageBytes)
	for i, id := range blobIDs {
		upload, found := byID[id]
		if !found || domain.ValidatePrefixedID("blob_id", id, "upl") != nil || upload.State != uploads.StateClaimable || uploadReservationExpired(upload, reserved, now) ||
			upload.ByteLength <= 0 || upload.ByteLength > remaining || !imageMediaTypes[upload.MediaType] {
			return nil, ErrAttachmentUnavailable
		}
		remaining -= upload.ByteLength
		batch[i] = upload
	}
	return batch, nil
}
