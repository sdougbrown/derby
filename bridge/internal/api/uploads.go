package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

const (
	uploadSniffBytes             = 512
	uploadSweepInterval          = time.Minute
	uploadMaintenancePassTimeout = 30 * time.Second
)

type createUploadRequest struct {
	Filename  string `json:"filename"`
	MediaType string `json:"media_type"`
	SizeBytes int64  `json:"size_bytes"`
}

type uploadView struct {
	ID        string  `json:"id"`
	Filename  string  `json:"filename"`
	MediaType string  `json:"media_type"`
	SizeBytes int64   `json:"size_bytes"`
	State     string  `json:"state"`
	CreatedAt string  `json:"created_at"`
	ExpiresAt string  `json:"expires_at"`
	SHA256    *string `json:"sha256,omitempty"`
	MediaID   *string `json:"media_id,omitempty"`
	*uploads.Retention
}

type uploadByteRange struct {
	start int64
	end   int64
}

type uploadSniffWriter struct {
	hash hash.Hash
	buf  []byte
}

func (w *uploadSniffWriter) Write(p []byte) (int, error) {
	if len(w.buf) < uploadSniffBytes {
		remaining := uploadSniffBytes - len(w.buf)
		if remaining > len(p) {
			remaining = len(p)
		}
		w.buf = append(w.buf, p[:remaining]...)
	}
	return w.hash.Write(p)
}

func (s *CatalogService) mapUploadRecord(record uploads.Record) uploadView {
	view := uploadView{
		ID:        record.UploadID,
		Filename:  record.Filename,
		MediaType: record.MediaType,
		SizeBytes: record.ByteLength,
		State:     string(record.State),
		CreatedAt: record.CreatedAt,
		ExpiresAt: record.ExpiresAt,
		SHA256:    record.SHA256,
	}
	if record.State == uploads.StateClaimable {
		mediaID := deterministicMediaID(record.UploadID)
		view.MediaID = &mediaID
	}
	if record.State == uploads.StateClaimable {
		view.State = "published"
	}
	if record.State == uploads.StateSwept {
		view.State = "expired"
	}
	if record.Retention != nil {
		view.State = "retained"
		view.Retention = record.Retention
	}
	return view
}

func (s *CatalogService) uploadsDir() string {
	return filepath.Join(s.config.Roots.StateRoot, "uploads")
}

func deterministicMediaID(uploadID string) string {
	return "med_" + strings.TrimPrefix(uploadID, "upl_")
}

// safeNormalizeFilename reduces an untrusted display filename to a portable
// ASCII basename. The original client value is never used as a path.
func safeNormalizeFilename(raw string) string {
	if raw == "" {
		return "upload"
	}
	var normalized strings.Builder
	for _, char := range raw {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
			normalized.WriteRune(char)
		case char == '.', char == '-', char == '_':
			normalized.WriteRune(char)
		default:
			normalized.WriteByte('_')
		}
	}
	name := strings.Trim(normalized.String(), ".")
	if name == "" {
		return "upload"
	}
	return name
}

func safeNormalizeMediaType(raw string) string {
	trimmed := strings.TrimSpace(raw)
	mediaType, parameters, err := mime.ParseMediaType(trimmed)
	if err != nil || len(parameters) != 0 || mediaType == "" {
		return ""
	}
	mediaType = strings.ToLower(mediaType)
	if err := domain.ValidateMediaType("media_type", mediaType); err != nil {
		return ""
	}
	return mediaType
}

func inlineDisposition(filename string) string {
	// safeNormalizeFilename restricts this value to an ASCII basename without
	// quotes, controls, separators, or header metacharacters.
	return `inline; filename="` + filename + `"`
}

func unsupportedUploadContentTypeError() *APIError {
	return &APIError{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type", Message: "Content-Type must be application/octet-stream"}
}

func uploadLengthMismatchError(message string) *APIError {
	return &APIError{Status: http.StatusUnprocessableEntity, Code: "upload_length_mismatch", Message: message}
}

func maxUploadBytes(cfg config.Config) int64 {
	return min(int64(cfg.Limits.Uploads.MaxSingleUploadBytes), uploads.MaxContractBytes)
}

func (s *CatalogService) handleReserveUpload(w http.ResponseWriter, r *http.Request) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	var request createUploadRequest
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &request, "request_too_large"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if apiErr := s.validateReserveUploadRequest(request); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	filename := safeNormalizeFilename(request.Filename)
	mediaType := safeNormalizeMediaType(request.MediaType)
	if mediaType == "" {
		WriteError(w, r, &APIError{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type", Message: "media_type is invalid"})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	canonicalHash, err := canonicalRequestHash("reserveUpload", "", request)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if replayed, ok := findIdempotency(snapshot.Reservations, key); ok {
		if replayed.CanonicalHash != canonicalHash {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		writeStoredJSON(w, r, replayed.Status, replayed.Response, true)
		return
	}

	uploadID := deterministicID("upl", "reserveUpload", key)
	if existing, index := findUpload(snapshot.Uploads, uploadID); index >= 0 {
		if existing.State != uploads.StateReserved || existing.Filename != filename || existing.MediaType != mediaType || existing.ByteLength != request.SizeBytes {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		response, err := marshalSuccessEnvelope(s.mapUploadRecord(existing))
		if err != nil {
			WriteError(w, r, serviceUnavailableError(err))
			return
		}
		snapshot.Reservations = append(snapshot.Reservations, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusCreated, Response: response, StoredAt: s.nowRFC3339()})
		if err := s.writeUploadSnapshot(snapshot); err != nil {
			WriteError(w, r, serviceUnavailableError(err))
			return
		}
		writeStoredJSON(w, r, http.StatusCreated, response, true)
		return
	}

	now := s.now().UTC()
	record := uploads.Record{
		UploadID:   uploadID,
		State:      uploads.StateReserved,
		CreatedAt:  now.Format(domain.TimestampLayout),
		ExpiresAt:  now.Add(time.Duration(s.config.Limits.Uploads.UnclaimedRetentionSeconds) * time.Second).Format(domain.TimestampLayout),
		MediaType:  mediaType,
		Filename:   filename,
		ByteLength: request.SizeBytes,
	}
	if err := record.Validate(); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	response, err := marshalSuccessEnvelope(s.mapUploadRecord(record))
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Uploads = append(snapshot.Uploads, record)
	snapshot.Reservations = append(snapshot.Reservations, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusCreated, Response: response, StoredAt: s.nowRFC3339()})
	if err := s.writeUploadSnapshot(snapshot); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	writeStoredJSON(w, r, http.StatusCreated, response, false)
}

func (s *CatalogService) handlePutUploadContent(w http.ResponseWriter, r *http.Request) {
	uploadID := r.PathValue("uploadId")
	if err := domain.ValidatePrefixedID("upload_id", uploadID, "upl"); err != nil {
		WriteError(w, r, notFoundError("upload not found"))
		return
	}
	contentType, parameters, err := mime.ParseMediaType(strings.TrimSpace(r.Header.Get("Content-Type")))
	if err != nil || contentType != "application/octet-stream" || len(parameters) != 0 {
		WriteError(w, r, unsupportedUploadContentTypeError())
		return
	}
	contentLength, hasContentLength, apiErr := parseUploadContentLength(r.Header.Get("Content-Length"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if hasContentLength && contentLength > maxUploadBytes(s.config) {
		WriteError(w, r, &APIError{Status: http.StatusRequestEntityTooLarge, Code: "request_too_large", Message: "upload exceeds maximum size"})
		return
	}

	s.mu.Lock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		s.mu.Unlock()
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	upload, index := findUpload(snapshot.Uploads, uploadID)
	if index < 0 {
		s.mu.Unlock()
		WriteError(w, r, notFoundError("upload not found"))
		return
	}
	expiredReservation := (upload.State == uploads.StateReserved || upload.State == uploads.StateClaimable) && uploadReservationExpired(upload, reservedUploadIDs(snapshot, s.now()), s.now())
	if upload.State == uploads.StateExpired || upload.State == uploads.StateSwept || expiredReservation {
		if upload.State == uploads.StateReserved {
			next, transitionErr := uploads.ApplyTransition(upload.State, uploads.ActionMarkExpired)
			if transitionErr != nil {
				s.mu.Unlock()
				WriteError(w, r, serviceUnavailableError(transitionErr))
				return
			}
			upload.State = next
			snapshot.Uploads[index] = upload
			if err := s.writeUploadSnapshot(snapshot); err != nil {
				s.mu.Unlock()
				WriteError(w, r, serviceUnavailableError(err))
				return
			}
		}
		s.mu.Unlock()
		WriteError(w, r, &APIError{Status: http.StatusGone, Code: "upload_expired", Message: "upload reservation has expired"})
		return
	}
	if upload.State != uploads.StateReserved {
		s.mu.Unlock()
		WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "upload is not in a writable state"})
		return
	}
	next, err := uploads.ApplyTransition(upload.State, uploads.ActionBeginPut)
	if err != nil {
		s.mu.Unlock()
		WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "upload cannot accept content", Err: err})
		return
	}
	upload.State = next
	snapshot.Uploads[index] = upload
	if err := s.writeUploadSnapshot(snapshot); err != nil {
		s.mu.Unlock()
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	s.mu.Unlock()

	publishedRecord, contentPublished, apiErr := s.executeUploadPUT(r, upload, contentLength, hasContentLength)
	if apiErr != nil {
		if !contentPublished {
			if err := s.markUploadWriteFailed(uploadID); err != nil {
				WriteError(w, r, serviceUnavailableError(err))
				return
			}
		}
		WriteError(w, r, apiErr)
		return
	}
	WriteData(w, r, http.StatusCreated, s.mapUploadRecord(publishedRecord))
}

func (s *CatalogService) handleGetUpload(w http.ResponseWriter, r *http.Request) {
	uploadID := r.PathValue("uploadId")
	if err := domain.ValidatePrefixedID("upload_id", uploadID, "upl"); err != nil {
		WriteError(w, r, notFoundError("upload not found"))
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	upload, index := findUpload(snapshot.Uploads, uploadID)
	if index < 0 {
		WriteError(w, r, notFoundError("upload not found"))
		return
	}
	if (upload.State == uploads.StateReserved || upload.State == uploads.StateClaimable) && uploadReservationExpired(upload, reservedUploadIDs(snapshot, s.now()), s.now()) {
		upload.State = uploads.StateExpired
	}
	WriteData(w, r, http.StatusOK, s.mapUploadRecord(upload))
}

func (s *CatalogService) handleGetMedia(w http.ResponseWriter, r *http.Request) {
	mediaID := r.PathValue("mediaId")
	if err := domain.ValidatePrefixedID("media_id", mediaID, "med"); err != nil {
		WriteError(w, r, notFoundError("media not found"))
		return
	}
	uploadID := "upl_" + strings.TrimPrefix(mediaID, "med_")

	s.mu.RLock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		s.mu.RUnlock()
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	upload, index := findUpload(snapshot.Uploads, uploadID)
	now := s.now()
	reserved := reservedUploadIDs(snapshot, now)
	s.mu.RUnlock()
	if index < 0 || mediaID != deterministicMediaID(upload.UploadID) {
		WriteError(w, r, notFoundError("media not found"))
		return
	}
	if upload.State != uploads.StateClaimable {
		WriteError(w, r, notFoundError("media not found"))
		return
	}
	if upload.State == uploads.StateClaimable && uploadReservationExpired(upload, reserved, now) {
		WriteError(w, r, notFoundError("media not found"))
		return
	}
	file, err := s.openVerifiedUpload(upload)
	if err != nil {
		WriteError(w, r, notFoundError("media not found"))
		return
	}
	defer file.Close()
	etag := `"` + *upload.SHA256 + `"`
	rangeHeader := r.Header.Get("Range")
	if rangeHeader == "" {
		s.streamUploadFile(w, r, file, upload, etag, nil)
		return
	}
	parsedRange, err := parseUploadByteRange(rangeHeader, upload.ByteLength)
	if err != nil {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", upload.ByteLength))
		w.Header().Set("ETag", etag)
		WriteError(w, r, &APIError{Status: http.StatusRequestedRangeNotSatisfiable, Code: "range_not_satisfiable", Message: "requested range is not satisfiable"})
		return
	}
	s.streamUploadFile(w, r, file, upload, etag, &parsedRange)
}

// executeUploadPUT streams and publishes content. The returned boolean is true
// once the final content path exists; callers must then leave a writing record
// intact on an error so startup reconciliation can prove the outcome.
func (s *CatalogService) executeUploadPUT(r *http.Request, upload uploads.Record, contentLength int64, hasContentLength bool) (uploads.Record, bool, *APIError) {
	published := false
	if hasContentLength && contentLength != upload.ByteLength {
		return uploads.Record{}, published, uploadLengthMismatchError("Content-Length does not match reserved size_bytes")
	}
	if err := s.ensureUploadsDir(); err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}
	temp, err := os.CreateTemp(s.uploadsDir(), ".upload-"+upload.UploadID+"-*")
	if err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}
	tempPath := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		if !published {
			_ = os.Remove(tempPath)
		}
	}
	defer cleanup()
	if err := temp.Chmod(0o600); err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}

	sniffer := &uploadSniffWriter{hash: sha256.New(), buf: make([]byte, 0, uploadSniffBytes)}
	written, copyErr := io.Copy(io.MultiWriter(temp, sniffer), io.LimitReader(r.Body, upload.ByteLength+1))
	if copyErr != nil {
		return uploads.Record{}, published, &APIError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", Message: "upload content could not be read", Err: copyErr}
	}
	if written != upload.ByteLength {
		return uploads.Record{}, published, uploadLengthMismatchError("content length does not match reserved size_bytes")
	}
	if err := validateDetectedUploadMediaType(upload.MediaType, sniffer.buf); err != nil {
		return uploads.Record{}, published, &APIError{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type", Message: "detected content type does not match media_type", Err: err}
	}
	if err := temp.Sync(); err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}
	if err := temp.Close(); err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}
	finalPath := s.uploadContentPath(upload.UploadID)
	if err := os.Link(tempPath, finalPath); err != nil {
		return uploads.Record{}, published, serviceUnavailableError(fmt.Errorf("publish upload content without replacement: %w", err))
	}
	published = true
	if err := os.Remove(tempPath); err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}
	if err := platform.SyncDir(s.uploadsDir()); err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}

	digest := hex.EncodeToString(sniffer.hash.Sum(nil))
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}
	current, index := findUpload(snapshot.Uploads, upload.UploadID)
	if index < 0 || current.State != uploads.StateWriting {
		return uploads.Record{}, published, serviceUnavailableError(fmt.Errorf("upload publication state changed unexpectedly"))
	}
	next, err := uploads.ApplyTransition(current.State, uploads.ActionPublishSuccess)
	if err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}
	current.State = next
	current.SHA256 = &digest
	if err := current.Validate(); err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}
	snapshot.Uploads[index] = current
	if err := s.writeUploadSnapshot(snapshot); err != nil {
		return uploads.Record{}, published, serviceUnavailableError(err)
	}
	return current, true, nil
}

func (s *CatalogService) markUploadWriteFailed(uploadID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		return err
	}
	upload, index := findUpload(snapshot.Uploads, uploadID)
	if index < 0 {
		return fmt.Errorf("upload disappeared while recording write failure")
	}
	if upload.State != uploads.StateWriting {
		return nil
	}
	next, err := uploads.ApplyTransition(upload.State, uploads.ActionFailShortWrite)
	if err != nil {
		return err
	}
	upload.State = next
	snapshot.Uploads[index] = upload
	return s.writeUploadSnapshot(snapshot)
}

func (s *CatalogService) openUpload(upload uploads.Record) (*os.File, error) {
	if upload.SHA256 == nil {
		return nil, fmt.Errorf("upload hash is unavailable")
	}
	if err := s.verifyUploadsDir(); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(s.uploadContentPath(upload.UploadID), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*os.File, error) {
		_ = file.Close()
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return fail(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) || info.Size() != upload.ByteLength {
		return fail(fmt.Errorf("upload content is unsafe or inconsistent"))
	}
	return file, nil
}

func (s *CatalogService) openVerifiedUpload(upload uploads.Record) (*os.File, error) {
	file, err := s.openUpload(upload)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*os.File, error) {
		_ = file.Close()
		return nil, err
	}
	digest := sha256.New()
	if _, err := io.CopyN(digest, file, upload.ByteLength); err != nil {
		return fail(err)
	}
	if hex.EncodeToString(digest.Sum(nil)) != *upload.SHA256 {
		return fail(fmt.Errorf("upload content hash mismatch"))
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return fail(err)
	}
	return file, nil
}

func (s *CatalogService) streamUploadFile(w http.ResponseWriter, r *http.Request, file *os.File, upload uploads.Record, etag string, selectedRange *uploadByteRange) {
	start := int64(0)
	end := upload.ByteLength - 1
	status := http.StatusOK
	if selectedRange != nil {
		start = selectedRange.start
		end = selectedRange.end
		status = http.StatusPartialContent
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, upload.ByteLength))
	}
	length := end - start + 1
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", upload.MediaType)
	disposition := inlineDisposition(upload.Filename)
	switch upload.MediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "text/plain":
	default:
		disposition = `attachment; filename="` + upload.Filename + `"`
	}
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Request-ID", RequestID(r.Context()))
	w.WriteHeader(status)
	_, _ = io.CopyN(w, file, length)
}

func parseUploadByteRange(header string, size int64) (uploadByteRange, error) {
	if len(header) > 128 || !strings.HasPrefix(header, "bytes=") || strings.Contains(header, ",") || size <= 0 {
		return uploadByteRange{}, errors.New("invalid byte range")
	}
	spec := strings.TrimPrefix(header, "bytes=")
	if spec == "" || strings.TrimSpace(spec) != spec {
		return uploadByteRange{}, errors.New("invalid byte range")
	}
	parts := strings.Split(spec, "-")
	if len(parts) != 2 || (parts[0] == "" && parts[1] == "") {
		return uploadByteRange{}, errors.New("invalid byte range")
	}
	if parts[0] == "" {
		suffix, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || suffix <= 0 {
			return uploadByteRange{}, errors.New("invalid suffix range")
		}
		if suffix > size {
			suffix = size
		}
		return uploadByteRange{start: size - suffix, end: size - 1}, nil
	}
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start < 0 || start >= size {
		return uploadByteRange{}, errors.New("invalid range start")
	}
	end := size - 1
	if parts[1] != "" {
		end, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || end < start {
			return uploadByteRange{}, errors.New("invalid range end")
		}
		if end >= size {
			end = size - 1
		}
	}
	return uploadByteRange{start: start, end: end}, nil
}

func validateDetectedUploadMediaType(declared string, sample []byte) error {
	if declared == "application/octet-stream" || len(sample) == 0 {
		return nil
	}
	detected, _, err := mime.ParseMediaType(http.DetectContentType(sample))
	if err != nil || detected == "application/octet-stream" || detected == declared {
		return nil
	}
	declaredMajor := strings.SplitN(declared, "/", 2)[0]
	detectedMajor := strings.SplitN(detected, "/", 2)[0]
	if declaredMajor == "image" || declaredMajor == "audio" || declaredMajor == "video" || detectedMajor == "image" || detectedMajor == "audio" || detectedMajor == "video" {
		return fmt.Errorf("detected %s, declared %s", detected, declared)
	}
	if detected == "application/pdf" || declared == "application/pdf" {
		return fmt.Errorf("detected %s, declared %s", detected, declared)
	}
	if detected == "text/plain" && declaredMajor != "text" && !textualApplicationMediaType(declared) {
		return fmt.Errorf("detected %s, declared %s", detected, declared)
	}
	return nil
}

func textualApplicationMediaType(mediaType string) bool {
	switch mediaType {
	case "application/json", "application/ld+json", "application/xml", "application/javascript", "application/x-javascript", "application/yaml", "application/x-yaml", "application/sql":
		return true
	default:
		return strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml")
	}
}

func (s *CatalogService) validateReserveUploadRequest(request createUploadRequest) *APIError {
	if request.Filename == "" {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "filename is required"}
	}
	if len(request.Filename) > 255 {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "filename exceeds maximum length"}
	}
	if request.MediaType == "" {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "media_type is required"}
	}
	if request.SizeBytes < 1 {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "size_bytes must be positive"}
	}
	if request.SizeBytes > maxUploadBytes(s.config) {
		return &APIError{Status: http.StatusRequestEntityTooLarge, Code: "request_too_large", Message: "size_bytes exceeds maximum upload size"}
	}
	return nil
}

func parseUploadContentLength(value string) (int64, bool, *APIError) {
	if value == "" {
		return 0, false, nil
	}
	length, err := strconv.ParseInt(value, 10, 64)
	if err != nil || length < 0 {
		return 0, false, uploadLengthMismatchError("Content-Length is invalid")
	}
	return length, true, nil
}

func uploadReservationExpired(upload uploads.Record, reserved map[string]struct{}, now time.Time) bool {
	if upload.Retention != nil || isReservedUpload(reserved, upload.UploadID) {
		return false
	}
	expiresAt, err := time.Parse(domain.TimestampLayout, upload.ExpiresAt)
	return err == nil && !now.UTC().Before(expiresAt)
}

func (s *CatalogService) uploadContentPath(uploadID string) string {
	return filepath.Join(s.uploadsDir(), uploadID+".bin")
}

func (s *CatalogService) ensureUploadsDir() error {
	created := false
	if err := os.Mkdir(s.uploadsDir(), 0o700); err == nil {
		created = true
	} else if !os.IsExist(err) {
		return err
	}
	if err := s.verifyUploadsDir(); err != nil {
		return err
	}
	if created {
		return platform.SyncDir(filepath.Dir(s.uploadsDir()))
	}
	return nil
}

func (s *CatalogService) verifyUploadsDir() error {
	info, err := os.Lstat(s.uploadsDir())
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 || !platform.OwnedByCurrentUser(info) {
		return fmt.Errorf("upload directory is unsafe")
	}
	return nil
}

func requirePrivateUploadFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) {
		return fmt.Errorf("upload path is unsafe")
	}
	return nil
}

// BindUploadRoutes mounts the transfer handlers on an already authenticated mux.
func (s *CatalogService) BindUploadRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/uploads", s.handleReserveUpload)
	mux.HandleFunc("GET /api/v1/uploads/{uploadId}", s.handleGetUpload)
	mux.HandleFunc("PUT /api/v1/uploads/{uploadId}", s.handlePutUploadContent)
	mux.HandleFunc("GET /api/v1/media/{mediaId}", s.handleGetMedia)
}

// BoundTransfers applies HTTP deadlines without limiting a WebSocket lifetime.
func (s *CatalogService) BoundTransfers(next http.Handler) http.Handler {
	limits := s.config.Limits.HTTP
	bounded := withConcurrencyLimit(next, limits.MaxConcurrentRequests)
	return WithRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		controller := http.NewResponseController(w)
		now := time.Now()
		deadline := now.Add(time.Duration(limits.ReadTimeoutSeconds) * time.Second)
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()
		_ = controller.SetReadDeadline(deadline)
		defer controller.SetReadDeadline(time.Time{})
		_ = controller.SetWriteDeadline(now.Add(time.Duration(limits.WriteTimeoutSeconds) * time.Second))
		defer controller.SetWriteDeadline(time.Time{})
		bounded.ServeHTTP(w, r.WithContext(ctx))
	}))
}

// SweepExpiredUploads durably marks an unclaimed upload expired before deleting
// its content, then marks it swept. Writing and claimed uploads are never raced.
func (s *CatalogService) SweepExpiredUploads() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureUploadsDir(); err != nil {
		return err
	}
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		return err
	}
	now := s.now().UTC()
	kept := snapshot.SubmissionReservations[:0]
	pruned := false
	for _, reservation := range snapshot.SubmissionReservations {
		if reservation.Receipt == nil && !reservation.live(now) {
			pruned = true
			continue
		}
		kept = append(kept, reservation)
	}
	if pruned {
		snapshot.SubmissionReservations = kept
	}
	keptAcceptances := snapshot.SubmissionAcceptances[:0]
	for _, acceptance := range snapshot.SubmissionAcceptances {
		if !acceptance.live(now) {
			pruned = true
			continue
		}
		keptAcceptances = append(keptAcceptances, acceptance)
	}
	if pruned {
		snapshot.SubmissionAcceptances = keptAcceptances
		if err := s.writeUploadSnapshot(snapshot); err != nil {
			return err
		}
	}
	reserved := reservedUploadIDs(snapshot, now)
	for index := range snapshot.Uploads {
		upload := snapshot.Uploads[index]
		if upload.State == uploads.StateWriting || upload.State == uploads.StateSwept || upload.State == uploads.StateWriteFailed {
			continue
		}
		if isReservedUpload(reserved, upload.UploadID) {
			continue
		}
		expiryNow := now
		if upload.State == uploads.StateClaimable {
			// Readers stop resolving at expiry, but delay deleting published
			// bytes for one sweep interval so an in-flight acceptance can retain them.
			expiryNow = now.Add(-uploadSweepInterval)
		}
		if upload.State != uploads.StateExpired && !uploadReservationExpired(upload, reserved, expiryNow) {
			continue
		}
		if upload.State != uploads.StateExpired {
			next, err := uploads.ApplyTransition(upload.State, uploads.ActionMarkExpired)
			if err != nil {
				return err
			}
			upload.State = next
			snapshot.Uploads[index] = upload
			if err := s.writeUploadSnapshot(snapshot); err != nil {
				return err
			}
		}
		contentPath := s.uploadContentPath(upload.UploadID)
		if err := requirePrivateUploadFile(contentPath); err == nil {
			if err := os.Remove(contentPath); err != nil {
				return err
			}
			if err := platform.SyncDir(s.uploadsDir()); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		next, err := uploads.ApplyTransition(upload.State, uploads.ActionSweepExpired)
		if err != nil {
			return err
		}
		upload.State = next
		snapshot.Uploads[index] = upload
		if err := s.writeUploadSnapshot(snapshot); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileInterruptedUploads validates the entire managed upload directory and
// resolves only the provable crash window between content publication and the
// writing-to-claimable catalog transition.
func (s *CatalogService) ReconcileInterruptedUploads() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureUploadsDir(); err != nil {
		return err
	}
	snapshot, err := s.loadUploadSnapshot()
	if err != nil {
		return err
	}
	reserved := reservedUploadIDs(snapshot, s.now())
	byID := make(map[string]int, len(snapshot.Uploads))
	for index, upload := range snapshot.Uploads {
		byID[upload.UploadID] = index
	}
	entries, err := os.ReadDir(s.uploadsDir())
	if err != nil {
		return err
	}
	content := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(s.uploadsDir(), name)
		if strings.HasPrefix(name, ".upload-") {
			if err := requirePrivateUploadFile(path); err != nil {
				return err
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			continue
		}
		if !strings.HasSuffix(name, ".bin") {
			return fmt.Errorf("unknown upload state entry %q", name)
		}
		uploadID := strings.TrimSuffix(name, ".bin")
		if err := domain.ValidatePrefixedID("upload_id", uploadID, "upl"); err != nil {
			return fmt.Errorf("invalid upload content entry %q: %w", name, err)
		}
		if _, ok := byID[uploadID]; !ok {
			return fmt.Errorf("upload content %s has no catalog record", uploadID)
		}
		if err := requirePrivateUploadFile(path); err != nil {
			return err
		}
		content[uploadID] = true
	}
	if err := platform.SyncDir(s.uploadsDir()); err != nil {
		return err
	}

	changed := false
	for index := range snapshot.Uploads {
		upload := snapshot.Uploads[index]
		hasContent := content[upload.UploadID]
		switch upload.State {
		case uploads.StateWriting:
			if !hasContent {
				upload.State = uploads.StateWriteFailed
				snapshot.Uploads[index] = upload
				changed = true
				continue
			}
			file, err := os.OpenFile(s.uploadContentPath(upload.UploadID), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err != nil {
				return err
			}
			digest := sha256.New()
			size, copyErr := io.Copy(digest, file)
			closeErr := file.Close()
			if copyErr != nil || closeErr != nil || size != upload.ByteLength {
				if removeErr := os.Remove(s.uploadContentPath(upload.UploadID)); removeErr != nil {
					return removeErr
				}
				upload.State = uploads.StateWriteFailed
				snapshot.Uploads[index] = upload
				changed = true
				continue
			}
			hashValue := hex.EncodeToString(digest.Sum(nil))
			upload.SHA256 = &hashValue
			upload.State = uploads.StateClaimable
			if err := upload.Validate(); err != nil {
				return err
			}
			snapshot.Uploads[index] = upload
			changed = true
		case uploads.StateClaimable:
			if !hasContent {
				return fmt.Errorf("published upload %s has no content", upload.UploadID)
			}
			file, err := s.openVerifiedUpload(upload)
			if err != nil {
				return err
			}
			_ = file.Close()
		case uploads.StateExpired:
			if hasContent && !isReservedUpload(reserved, upload.UploadID) {
				if err := os.Remove(s.uploadContentPath(upload.UploadID)); err != nil {
					return err
				}
			}
		case uploads.StateSwept:
			if hasContent {
				return fmt.Errorf("swept upload %s still has content", upload.UploadID)
			}
		default:
			if hasContent {
				return fmt.Errorf("unpublished upload %s unexpectedly has content", upload.UploadID)
			}
		}
	}
	if changed {
		if err := s.writeUploadSnapshot(snapshot); err != nil {
			return err
		}
	}
	return platform.SyncDir(s.uploadsDir())
}

func (s *CatalogService) StartUploadMaintenance(hooks ...func(context.Context) error) {
	var tick func(context.Context) error
	if len(hooks) > 0 {
		tick = hooks[0]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uploadSweepCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.uploadSweepCancel = cancel
	s.uploadSweepDone = s.runUploadSweeper(ctx, uploadSweepInterval, tick)
}

func (s *CatalogService) StopUploadMaintenance(ctx context.Context) error {
	s.mu.Lock()
	cancel := s.uploadSweepCancel
	done := s.uploadSweepDone
	s.uploadSweepCancel = nil
	s.uploadSweepDone = nil
	s.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// runUploadSweeper runs a bounded periodic sweep until shutdown. The first
// pass runs immediately in the background so startup never waits on it.
func (s *CatalogService) runUploadSweeper(ctx context.Context, interval time.Duration, tick func(context.Context) error) <-chan struct{} {
	if interval <= 0 {
		interval = time.Minute
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runPass := func() {
			passCtx, cancel := context.WithTimeout(ctx, uploadMaintenancePassTimeout)
			err := s.SweepExpiredUploads()
			if tick != nil {
				err = errors.Join(err, tick(passCtx))
			}
			cancel()
			s.mu.Lock()
			s.uploadSweepErr = err
			s.mu.Unlock()
		}
		if ctx.Err() == nil {
			runPass()
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runPass()
			}
		}
	}()
	return done
}
