package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

const (
	idempotencySchema = "derby.idempotency.v1"
)

var idempotencyKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$`)

type CatalogOptions struct {
	Config  config.Config
	Version string
	Now     func() time.Time
}

type CatalogService struct {
	config            config.Config
	version           string
	now               func() time.Time
	paths             statePaths
	mu                sync.RWMutex
	uploadSweepCancel context.CancelFunc
	uploadSweepDone   <-chan struct{}
	uploadSweepErr    error
}

type statePaths struct {
	Version         string
	Idempotency     string
	Projects        string
	Tasks           string
	Automations     string
	OwnerCredential string
	Transaction     string
}

type stateSnapshot struct {
	Version     store.VersionStore
	Idempotency idempotencyCatalog
	Projects    store.ProjectCatalog
	Tasks       store.TaskCatalog
	Automations store.AutomationCatalog
}

type idempotencyCatalog struct {
	domain.StoreHeader
	Records []idempotencyRecord `json:"records"`
}

type idempotencyRecord struct {
	Key           string          `json:"key"`
	CanonicalHash string          `json:"canonical_hash"`
	Status        int             `json:"status"`
	Response      json.RawMessage `json:"response"`
	StoredAt      string          `json:"stored_at"`
	PatchRoot     string          `json:"patch_root,omitempty"`
}

type pageMetaView struct {
	PageSize      int    `json:"page_size"`
	NextPageToken string `json:"next_page_token,omitempty"`
}

type listView[T any] struct {
	Items []T          `json:"items"`
	Page  pageMetaView `json:"page"`
}

func NewCatalogService(opts CatalogOptions) (*CatalogService, error) {
	if err := opts.Config.Validate(); err != nil {
		return nil, err
	}
	now := opts.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}
	root := strings.TrimSpace(opts.Config.Roots.StateRoot)
	if root == "" {
		return nil, fmt.Errorf("config roots.state_root is required")
	}
	return &CatalogService{
		config:  opts.Config,
		version: version,
		now:     now,
		paths: statePaths{
			Version:         filepath.Join(root, "version.json"),
			Idempotency:     filepath.Join(root, "idempotency.json"),
			Projects:        filepath.Join(root, "projects.json"),
			Tasks:           filepath.Join(root, "tasks.json"),
			Automations:     filepath.Join(root, "automations.json"),
			OwnerCredential: filepath.Join(root, "owner-credential.json"),
			Transaction:     filepath.Join(root, "catalog-transaction.json"),
		},
	}, nil
}

func (s *CatalogService) Paths() statePaths {
	return s.paths
}

func (s *CatalogService) RecoverPendingCatalogTransaction() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.recoverCatalogTransaction(); err != nil {
		return err
	}
	_, err := s.loadSnapshot()
	return err
}

func (s *CatalogService) readSnapshot(ctx context.Context) (stateSnapshot, *APIError) {
	if err := ctx.Err(); err != nil {
		return stateSnapshot{}, serviceUnavailableError(err)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return stateSnapshot{}, serviceUnavailableError(err)
	}
	return snapshot, nil
}

func (s *CatalogService) loadSnapshot() (stateSnapshot, error) {
	if _, err := os.Lstat(s.paths.Transaction); err == nil {
		return stateSnapshot{}, fmt.Errorf("pending catalog transaction requires recovery")
	} else if !os.IsNotExist(err) {
		return stateSnapshot{}, err
	}
	version, err := store.ReadJSON[store.VersionStore](s.paths.Version)
	if err != nil {
		return stateSnapshot{}, err
	}
	if err := version.ValidateV2(); err != nil {
		return stateSnapshot{}, err
	}
	return s.loadProjectState(version)
}

func (s *CatalogService) loadProjectState(version store.VersionStore) (stateSnapshot, error) {
	projects, err := s.loadProjectCatalog(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	tasks, err := s.loadTaskCatalog(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	automations, err := s.loadAutomationCatalog(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	for _, header := range []domain.StoreHeader{projects.StoreHeader, tasks.StoreHeader, automations.StoreHeader} {
		if header.DeploymentID != version.DeploymentID || header.ActivationEpoch != version.ActivationEpoch {
			return stateSnapshot{}, fmt.Errorf("%s catalog deployment identity does not match version.json", header.SchemaVersion)
		}
	}
	keys, err := s.loadIdempotencyCatalog(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	if keys.DeploymentID != version.DeploymentID || keys.ActivationEpoch != version.ActivationEpoch {
		return stateSnapshot{}, fmt.Errorf("idempotency catalog deployment identity does not match version.json")
	}
	return stateSnapshot{Version: version, Projects: projects, Tasks: tasks, Automations: automations, Idempotency: keys}, nil
}

func (s *CatalogService) loadIdempotencyCatalog(version store.VersionStore) (idempotencyCatalog, error) {
	catalog, err := loadOptionalJSON(s.paths.Idempotency, idempotencyCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: idempotencySchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Records: []idempotencyRecord{}})
	if err != nil {
		return idempotencyCatalog{}, err
	}
	if err := catalog.Validate(); err != nil {
		return idempotencyCatalog{}, err
	}
	return catalog, nil
}

func (s *CatalogService) loadProjectCatalog(version store.VersionStore) (store.ProjectCatalog, error) {
	catalog, err := loadOptionalJSON(s.paths.Projects, store.ProjectCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.ProjectsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Projects: []projects.ProjectRecord{}})
	if err != nil {
		return store.ProjectCatalog{}, err
	}
	return catalog, catalog.Validate()
}

func (s *CatalogService) loadTaskCatalog(version store.VersionStore) (store.TaskCatalog, error) {
	catalog, err := loadOptionalJSON(s.paths.Tasks, store.TaskCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.TasksSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Tasks: []projects.TaskRecord{}})
	if err != nil {
		return store.TaskCatalog{}, err
	}
	return catalog, catalog.Validate()
}

func (s *CatalogService) loadAutomationCatalog(version store.VersionStore) (store.AutomationCatalog, error) {
	catalog, err := loadOptionalJSON(s.paths.Automations, store.AutomationCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.AutomationsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Automations: []projects.AutomationRecord{}})
	if err != nil {
		return store.AutomationCatalog{}, err
	}
	return catalog, catalog.Validate()
}

func loadOptionalJSON[T any](path string, zero T) (T, error) {
	if _, err := os.Stat(path); err == nil {
		return store.ReadJSON[T](path)
	} else if os.IsNotExist(err) {
		return zero, nil
	} else {
		return zero, err
	}
}

func (s *CatalogService) ReadDeadline() time.Duration {
	return time.Duration(s.config.Limits.HTTP.WriteTimeoutSeconds) * time.Second
}

type PageQuery struct {
	size, token          string
	defaultSize, maxSize int
	tokenLimit           int
}

func (s *CatalogService) PublishedPage(size *int64, token string) PageQuery {
	maxSize := min(100, s.config.Pagination.MaxPageSize)
	page := PageQuery{token: token, defaultSize: min(50, maxSize, s.config.Pagination.DefaultPageSize), maxSize: maxSize, tokenLimit: 512}
	if size != nil {
		page.size = strconv.FormatInt(*size, 10)
	}
	return page
}

func (p PageQuery) parse() (int, int, *APIError) {
	pageSize := p.defaultSize
	if raw := strings.TrimSpace(p.size); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > p.maxSize {
			return 0, 0, &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "invalid page_size"}
		}
		pageSize = parsed
	}
	start := 0
	if p.tokenLimit > 0 && utf8.RuneCountInString(p.token) > p.tokenLimit {
		return 0, 0, &APIError{Status: http.StatusBadRequest, Code: "invalid_pagination", Message: "invalid page_token"}
	}
	if raw := strings.TrimSpace(p.token); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return 0, 0, &APIError{Status: http.StatusBadRequest, Code: "invalid_pagination", Message: "invalid page_token"}
		}
		start = parsed
	}
	return pageSize, start, nil
}

func slicePage[T any](items []T, start, pageSize int) ([]T, string) {
	if start >= len(items) {
		return []T{}, ""
	}
	end := start + pageSize
	if end > len(items) {
		end = len(items)
	}
	next := ""
	if end < len(items) {
		next = strconv.Itoa(end)
	}
	return items[start:end], next
}

func validateIdempotencyKey(value string) (string, *APIError) {
	key := strings.TrimSpace(value)
	if !idempotencyKeyPattern.MatchString(key) {
		return "", &APIError{Status: http.StatusBadRequest, Code: "invalid_idempotency_key", Message: "Idempotency-Key must match Derby requirements"}
	}
	return key, nil
}

func canonicalRequestHash(operation, resource string, body any) (string, error) {
	encoded, err := json.Marshal(struct {
		Operation string `json:"operation"`
		Resource  string `json:"resource"`
		Body      any    `json:"body"`
	}{Operation: operation, Resource: resource, Body: body})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func deterministicID(prefix, operation, seed string) string {
	sum := sha256.Sum256([]byte(operation + ":" + seed))
	return prefix + "_" + hex.EncodeToString(sum[:12])
}

func decodeCatalogJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any, oversizedErrorCode string) *APIError {
	apiErr := DecodeJSONBody(w, r, maxBytes, dst)
	if apiErr == nil {
		return nil
	}
	if apiErr.Code == "request_body_too_large" && oversizedErrorCode != "" {
		apiErr.Code = oversizedErrorCode
		if oversizedErrorCode == "invalid_request" {
			apiErr.Status = http.StatusBadRequest
		}
	}
	return apiErr
}

func marshalSuccessEnvelope(data any) (json.RawMessage, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(SuccessEnvelope{Data: data}); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

func writeStoredJSON(w http.ResponseWriter, r *http.Request, status int, body json.RawMessage, replayed bool) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-ID", RequestID(r.Context()))
	w.Header().Set("Idempotency-Replayed", strconv.FormatBool(replayed))
	w.WriteHeader(status)
	_, _ = w.Write(append(append([]byte{}, body...), '\n'))
}

func (c idempotencyCatalog) Validate() error {
	if err := c.StoreHeader.Validate(idempotencySchema); err != nil {
		return err
	}
	for _, record := range c.Records {
		if err := record.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (r idempotencyRecord) Validate() error {
	if !idempotencyKeyPattern.MatchString(r.Key) {
		return domain.ValidationError{Field: "key", Code: "invalid_identifier", Message: r.Key}
	}
	if err := domain.ValidateHex64("canonical_hash", r.CanonicalHash); err != nil {
		return err
	}
	if r.Status < 200 || r.Status > 299 {
		return domain.ValidationError{Field: "status", Code: "invalid_value", Message: "status must be 2xx"}
	}
	if !json.Valid(r.Response) {
		return domain.ValidationError{Field: "response", Code: "invalid_value", Message: "response must be valid JSON"}
	}
	return domain.ValidateTimestamp("stored_at", r.StoredAt)
}

func (s *CatalogService) writeIdempotency(snapshot stateSnapshot) error {
	snapshot.Idempotency.UpdatedAt = s.nowRFC3339()
	return store.WriteJSONAtomic(s.paths.Idempotency, snapshot.Idempotency)
}

func findUpload(records []uploads.Record, uploadID string) (uploads.Record, int) {
	for index, record := range records {
		if record.UploadID == uploadID {
			return record, index
		}
	}
	return uploads.Record{}, -1
}

func findIdempotency(records []idempotencyRecord, key string) (idempotencyRecord, bool) {
	for _, record := range records {
		if record.Key == key {
			return record, true
		}
	}
	return idempotencyRecord{}, false
}

func notFoundError(message string) *APIError {
	return &APIError{Status: http.StatusNotFound, Code: "not_found", Message: message}
}

func idempotencyConflictError() *APIError {
	return &APIError{Status: http.StatusConflict, Code: "idempotency_key_conflict", Message: "Idempotency-Key was already used with a different request"}
}

func serviceUnavailableError(err error) *APIError {
	return &APIError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", Message: "service state is unavailable", Err: err}
}

func (s *CatalogService) nowRFC3339() string {
	return s.now().UTC().Format(domain.TimestampLayout)
}
