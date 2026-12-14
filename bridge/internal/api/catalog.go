package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/approvals"
	"github.com/sdougbrown/derby/bridge/internal/artifacts"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/conversations"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/events"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
	"github.com/sdougbrown/derby/bridge/internal/scheduler"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

const (
	messagesSchema    = "derby.messages.v1"
	idempotencySchema = "derby.idempotency.v1"
	presetInputSchema = "derby.run-preset-input.v1"
)

var idempotencyKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$`)

type CatalogOptions struct {
	Config                 config.Config
	V2                     bool
	Version                string
	Now                    func() time.Time
	SSEKeepalive           time.Duration
	EventHubMaxSubscribers int
	EventSubscriberQueue   int
}

type CatalogService struct {
	config            config.Config
	v2                bool
	version           string
	now               func() time.Time
	paths             statePaths
	sseKeepalive      time.Duration
	sseWriteLimit     time.Duration
	eventHub          *events.Hub
	artifactStore     *artifacts.Store
	artifactMu        sync.Mutex
	mu                sync.RWMutex
	uploadSweepCancel context.CancelFunc
	uploadSweepDone   <-chan struct{}
	uploadSweepErr    error
	supervisor        *jobSupervisor
}

type statePaths struct {
	Version          string
	Backends         string
	RunPresets       string
	Conversations    string
	Work             string
	Messages         string
	Idempotency      string
	Projects         string
	Tasks            string
	Automations      string
	Approvals        string
	ApprovalPayloads string
	OwnerCredential  string
	Transaction      string
}

type stateSnapshot struct {
	Version          store.VersionStore
	Backends         store.BackendCatalog
	RunPresets       store.RunPresetCatalog
	Conversations    store.ConversationCatalog
	Work             store.WorkCatalog
	Messages         messageCatalog
	Idempotency      idempotencyCatalog
	Projects         store.ProjectCatalog
	Tasks            store.TaskCatalog
	Automations      store.AutomationCatalog
	Approvals        store.ApprovalCatalog
	ApprovalPayloads approvalPayloadCatalog
}

type messageCatalog struct {
	domain.StoreHeader
	Messages []messageRecord `json:"messages"`
}

type messageRecord struct {
	MessageID      string               `json:"message_id"`
	ConversationID string               `json:"conversation_id"`
	JobID          *string              `json:"job_id"`
	Role           messageRole          `json:"role"`
	CreatedAt      string               `json:"created_at"`
	Text           *string              `json:"text,omitempty"`
	StatusCode     *string              `json:"status_code,omitempty"`
	Attachments    []attachmentSnapshot `json:"attachments,omitempty"`
}

type messageRole string

const (
	messageRoleUser      messageRole = "user"
	messageRoleAssistant messageRole = "assistant"
	messageRoleStatus    messageRole = "status"
)

type attachmentSnapshot struct {
	UploadID  string `json:"upload_id"`
	Filename  string `json:"filename"`
	MediaType string `json:"media_type"`
	SizeBytes int64  `json:"size_bytes"`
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

type renameConversationRequest struct {
	Title string `json:"title"`
}

type createConversationRequest struct {
	Title     *string                   `json:"title,omitempty"`
	Selection conversationSelectionBody `json:"selection"`
}

type conversationSelectionBody struct {
	PresetID       string  `json:"preset_id"`
	ProjectID      *string `json:"project_id,omitempty"`
	AgentProfile   *string `json:"agent_profile,omitempty"`
	Model          *string `json:"model,omitempty"`
	ReasoningLevel *string `json:"reasoning_level,omitempty"`
}

type createJobRequest struct {
	Prompt      *string             `json:"prompt,omitempty"`
	Attachments []string            `json:"attachments,omitempty"`
	Overrides   *createJobOverrides `json:"overrides,omitempty"`
}

type createJobOverrides struct {
	Model          *string `json:"model,omitempty"`
	ReasoningLevel *string `json:"reasoning_level,omitempty"`
}

type systemInfoView struct {
	Service                 string `json:"service"`
	APIVersion              string `json:"api_version"`
	ActivationEpoch         int    `json:"activation_epoch"`
	DeploymentID            string `json:"deployment_id"`
	CapabilityRevision      string `json:"capability_revision"`
	ConfigRevision          string `json:"config_revision"`
	RuntimeKeepaliveSeconds int    `json:"runtime_keepalive_seconds,omitempty"`
}

type capabilityReasonView struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type modelChoiceView struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	ValidationState string `json:"validation_state"`
}

type agentProfileChoiceView struct {
	ID        string                `json:"id"`
	Label     string                `json:"label"`
	Available bool                  `json:"available"`
	Reason    *capabilityReasonView `json:"reason,omitempty"`
}

type runtimeCapabilityView struct {
	BackendKind              string                   `json:"backend_kind"`
	Available                bool                     `json:"available"`
	UnavailableReason        *capabilityReasonView    `json:"unavailable_reason,omitempty"`
	WorkflowKinds            []string                 `json:"workflow_kinds"`
	Supports                 runtimeSupportsView      `json:"supports"`
	ProjectDirectoryBehavior string                   `json:"project_directory_behavior"`
	Concurrency              runtimeConcurrencyView   `json:"concurrency"`
	DiscoveredProfiles       []agentProfileChoiceView `json:"discovered_profiles,omitempty"`
	ModelChoices             []modelChoiceView        `json:"model_choices,omitempty"`
	RefreshedAt              string                   `json:"refreshed_at"`
}

type runtimeSupportsView struct {
	AgentProfileSelection    bool `json:"agent_profile_selection"`
	ModelOverride            bool `json:"model_override"`
	ReasoningOverride        bool `json:"reasoning_override"`
	InSessionModelSwitch     bool `json:"in_session_model_switch"`
	InSessionReasoningSwitch bool `json:"in_session_reasoning_switch"`
	SessionResume            bool `json:"session_resume"`
	PermissionRelay          bool `json:"permission_relay"`
	Attachments              bool `json:"attachments"`
}

type runtimeConcurrencyView struct {
	Scope         string `json:"scope"`
	MaxActiveRuns int    `json:"max_active_runs"`
}

type backendInstanceView struct {
	ID              string                `json:"id"`
	BackendKind     string                `json:"backend_kind"`
	ProjectID       string                `json:"project_id,omitempty"`
	ProjectRootHash string                `json:"project_root_hash,omitempty"`
	HealthStatus    string                `json:"health_status"`
	HealthReason    *capabilityReasonView `json:"health_reason,omitempty"`
	SessionReuse    bool                  `json:"session_reuse"`
	LastCheckedAt   string                `json:"last_checked_at"`
}

type runPresetView struct {
	ID                    string            `json:"id"`
	Revision              int               `json:"revision"`
	Name                  string            `json:"name"`
	Description           string            `json:"description,omitempty"`
	WorkflowKind          string            `json:"workflow_kind"`
	BackendKind           string            `json:"backend_kind"`
	RequiresProject       bool              `json:"requires_project,omitempty"`
	AllowedAgentProfiles  []string          `json:"allowed_agent_profiles,omitempty"`
	DefaultAgentProfile   string            `json:"default_agent_profile,omitempty"`
	ModelChoices          []modelChoiceView `json:"model_choices"`
	DefaultModelID        string            `json:"default_model_id,omitempty"`
	ReasoningChoices      []string          `json:"reasoning_choices,omitempty"`
	DefaultReasoningLevel string            `json:"default_reasoning_level,omitempty"`
	TimeoutSeconds        int               `json:"timeout_seconds"`
	PermissionMode        string            `json:"permission_mode"`
	AttachmentsAllowed    bool              `json:"attachments_allowed"`
}

type conversationView struct {
	ID           string                    `json:"id"`
	Title        string                    `json:"title,omitempty"`
	CreatedAt    string                    `json:"created_at"`
	UpdatedAt    string                    `json:"updated_at"`
	Selection    conversationSelectionView `json:"selection"`
	Lock         conversationLockView      `json:"lock"`
	LatestJobID  string                    `json:"latest_job_id,omitempty"`
	ActiveJobID  string                    `json:"active_job_id,omitempty"`
	UnreadCount  int                       `json:"unread_count"`
	ForkOf       *conversationLinkView     `json:"fork_of,omitempty"`
	PromotedFrom *conversationLinkView     `json:"promoted_from,omitempty"`
}

type conversationLinkView struct {
	ConversationID string `json:"conversation_id"`
	ContextSHA256  string `json:"context_sha256"`
}

type conversationSelectionView struct {
	PresetID       string  `json:"preset_id"`
	ProjectID      *string `json:"project_id,omitempty"`
	AgentProfile   *string `json:"agent_profile,omitempty"`
	Model          *string `json:"model,omitempty"`
	ReasoningLevel *string `json:"reasoning_level,omitempty"`
}

type conversationLockView struct {
	Status                 string   `json:"status"`
	LockedFields           []string `json:"locked_fields"`
	ModelSwitchAllowed     bool     `json:"model_switch_allowed"`
	ReasoningSwitchAllowed bool     `json:"reasoning_switch_allowed"`
}

type jobView struct {
	ID                string                `json:"id"`
	ConversationID    string                `json:"conversation_id"`
	State             string                `json:"state"`
	CreatedAt         string                `json:"created_at"`
	UpdatedAt         string                `json:"updated_at"`
	RetryOf           *string               `json:"retry_of,omitempty"`
	Prompt            string                `json:"prompt,omitempty"`
	Attachments       []attachmentSnapshot  `json:"attachments,omitempty"`
	ResolvedRunConfig resolvedRunConfigView `json:"resolved_run_config"`
	AnswerText        string                `json:"answer_text,omitempty"`
	FailureCode       string                `json:"failure_code,omitempty"`
}

type capabilitySnapshotView struct {
	Revision                     int      `json:"revision"`
	CheckedAt                    string   `json:"checked_at"`
	SessionResume                bool     `json:"session_resume"`
	Attachments                  bool     `json:"attachments"`
	SupportsAgentProfiles        bool     `json:"supports_agent_profiles"`
	SafeInSessionModelSwitch     bool     `json:"safe_in_session_model_switch"`
	SafeInSessionReasoningSwitch bool     `json:"safe_in_session_reasoning_switch"`
	PermissionRelay              bool     `json:"permission_relay"`
	SupportedWorkflows           []string `json:"supported_workflows"`
}

type resolvedRunConfigView struct {
	PresetID           string                 `json:"preset_id"`
	BackendKind        string                 `json:"backend_kind"`
	BackendInstanceID  *string                `json:"backend_instance_id,omitempty"`
	AgentProfile       *string                `json:"agent_profile,omitempty"`
	Model              *string                `json:"model,omitempty"`
	WorkflowKind       string                 `json:"workflow_kind"`
	ReasoningLevel     *string                `json:"reasoning_level,omitempty"`
	TimeoutSeconds     int                    `json:"timeout_seconds"`
	PermissionMode     string                 `json:"permission_mode"`
	ProjectID          *string                `json:"project_id,omitempty"`
	ProjectRootHash    *string                `json:"project_root_hash,omitempty"`
	CapabilitySnapshot capabilitySnapshotView `json:"capability_snapshot"`
	ConfigRevision     int                    `json:"config_revision"`
	FallbackPolicy     string                 `json:"fallback_policy"`
}

type messageView struct {
	ID             string               `json:"id"`
	ConversationID string               `json:"conversation_id"`
	JobID          *string              `json:"job_id,omitempty"`
	Role           string               `json:"role"`
	CreatedAt      string               `json:"created_at"`
	Text           string               `json:"text,omitempty"`
	StatusCode     string               `json:"status_code,omitempty"`
	Attachments    []attachmentSnapshot `json:"attachments,omitempty"`
}

type pageMetaView struct {
	PageSize      int    `json:"page_size"`
	NextPageToken string `json:"next_page_token,omitempty"`
}

type listView[T any] struct {
	Items []T          `json:"items"`
	Page  pageMetaView `json:"page"`
}

type presetInput struct {
	SchemaVersion string                    `json:"schema_version"`
	Preset        runconfig.RunPresetRecord `json:"preset"`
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
	keepalive := opts.SSEKeepalive
	if keepalive <= 0 {
		keepalive = time.Duration(opts.Config.Limits.HTTP.SSEKeepaliveSeconds) * time.Second
	}
	hubMax := opts.EventHubMaxSubscribers
	maxRequests := opts.Config.Limits.HTTP.MaxConcurrentRequests
	if hubMax <= 0 {
		hubMax = maxRequests / 2
		if hubMax < 1 {
			hubMax = 1
		}
		if hubMax > 8 {
			hubMax = 8
		}
	}
	if maxRequests > 1 && hubMax >= maxRequests {
		hubMax = maxRequests - 1
	}
	return &CatalogService{
		config:        opts.Config,
		v2:            opts.V2,
		version:       version,
		now:           now,
		sseKeepalive:  keepalive,
		sseWriteLimit: max(time.Duration(opts.Config.Limits.HTTP.WriteTimeoutSeconds)*time.Second, 2*keepalive),
		eventHub:      events.NewHub(hubMax, opts.EventSubscriberQueue),
		paths: statePaths{
			Version:          filepath.Join(root, "version.json"),
			Backends:         filepath.Join(root, "backends.json"),
			RunPresets:       filepath.Join(root, "run-presets.json"),
			Conversations:    filepath.Join(root, "conversations.json"),
			Work:             filepath.Join(root, "work.json"),
			Messages:         filepath.Join(root, "messages.json"),
			Idempotency:      filepath.Join(root, "idempotency.json"),
			Projects:         filepath.Join(root, "projects.json"),
			Tasks:            filepath.Join(root, "tasks.json"),
			Automations:      filepath.Join(root, "automations.json"),
			Approvals:        filepath.Join(root, "approvals.json"),
			ApprovalPayloads: filepath.Join(root, "approval-payloads.json"),
			OwnerCredential:  filepath.Join(root, "owner-credential.json"),
			Transaction:      filepath.Join(root, "catalog-transaction.json"),
		},
	}, nil
}

func (s *CatalogService) BindRoutes(_ *http.ServeMux, authenticated *http.ServeMux) {
	authenticated.HandleFunc("GET /api/v1/system", s.handleGetSystem)
	authenticated.HandleFunc("GET /api/v1/runtime-capabilities", s.handleListRuntimeCapabilities)
	authenticated.HandleFunc("GET /api/v1/backend-instances", s.handleListBackendInstances)
	authenticated.HandleFunc("GET /api/v1/backend-instances/{backendInstanceId}", s.handleGetBackendInstance)
	authenticated.HandleFunc("GET /api/v1/run-presets", s.handleListRunPresets)
	authenticated.HandleFunc("GET /api/v1/run-presets/{presetId}", s.handleGetRunPreset)
	authenticated.HandleFunc("GET /api/v1/conversations", s.handleListConversations)
	authenticated.HandleFunc("POST /api/v1/conversations", s.handleCreateConversation)
	authenticated.HandleFunc("GET /api/v1/conversations/{conversationId}", s.handleGetConversation)
	authenticated.HandleFunc("PATCH /api/v1/conversations/{conversationId}", s.handleRenameConversation)
	authenticated.HandleFunc("DELETE /api/v1/conversations/{conversationId}", s.handleDeleteConversation)
	authenticated.HandleFunc("GET /api/v1/conversations/{conversationId}/messages", s.handleListConversationMessages)
	authenticated.HandleFunc("GET /api/v1/conversations/{conversationId}/jobs", s.handleListConversationJobs)
	authenticated.HandleFunc("POST /api/v1/conversations/{conversationId}/jobs", s.handleCreateConversationJob)
	authenticated.HandleFunc("POST /api/v1/conversations/{conversationId}/forks", s.handleCreateConversationFork)
	authenticated.HandleFunc("POST /api/v1/conversations/{conversationId}/promotions/preview", s.handlePreviewConversationPromotion)
	authenticated.HandleFunc("POST /api/v1/conversations/{conversationId}/promotions", s.handleCreateConversationPromotion)
	authenticated.HandleFunc("GET /api/v1/jobs", s.handleListJobs)
	authenticated.HandleFunc("GET /api/v1/jobs/{jobId}", s.handleGetJob)
	authenticated.HandleFunc("GET /api/v1/jobs/{jobId}/events", s.handleStreamJobEvents)
	authenticated.HandleFunc("POST /api/v1/jobs/{jobId}/cancel", s.handleCancelJob)
	authenticated.HandleFunc("POST /api/v1/jobs/{jobId}/retry", s.handleRetryJob)
	authenticated.HandleFunc("GET /api/v1/jobs/{jobId}/artifacts", s.handleListJobArtifacts)
	authenticated.HandleFunc("GET /api/v1/artifacts/{artifactId}", s.handleGetArtifact)
	authenticated.HandleFunc("POST /api/v1/uploads", s.handleReserveUpload)
	authenticated.HandleFunc("GET /api/v1/uploads/{uploadId}", s.handleGetUpload)
	authenticated.HandleFunc("PUT /api/v1/uploads/{uploadId}", s.handlePutUploadContent)
	authenticated.HandleFunc("GET /api/v1/media/{mediaId}", s.handleGetMedia)
	authenticated.HandleFunc("GET /api/v1/projects", s.handleListProjects)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}", s.handleGetProject)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/status", s.handleGetProjectStatus)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/ledger", s.handleListProjectLedgerEntries)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/ledger/{entryDate}", s.handleGetProjectLedgerEntry)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/tasks", s.handleListProjectTasks)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/automations", s.handleListProjectAutomations)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/source/entries", s.handleListSourceEntries)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/source/file", s.handleGetSourceFile)
	authenticated.HandleFunc("PATCH /api/v1/projects/{projectId}/source/file", s.handlePatchSourceFile)
	authenticated.HandleFunc("POST /api/v1/projects/{projectId}/source/search", s.handleSearchSource)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/git/status", s.handleGetGitStatus)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/git/diff", s.handleGetGitDiff)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/git/branches", s.handleListGitBranches)
	authenticated.HandleFunc("GET /api/v1/projects/{projectId}/git/log", s.handleListGitLog)
	authenticated.HandleFunc("GET /api/v1/approvals", s.handleListApprovals)
	authenticated.HandleFunc("POST /api/v1/approvals/requests", s.handleCreateApproval)
	authenticated.HandleFunc("GET /api/v1/approvals/{approvalId}", s.handleGetApproval)
	authenticated.HandleFunc("POST /api/v1/approvals/{approvalId}/approve", s.handleApproveApproval)
	authenticated.HandleFunc("POST /api/v1/approvals/{approvalId}/reject", s.handleRejectApproval)
	authenticated.HandleFunc("POST /api/v1/approvals/{approvalId}/execute", s.handleExecuteApproval)
}

func (s *CatalogService) Health(context.Context) (HealthStatus, *APIError) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.uploadSweepErr != nil {
		return HealthStatus{Degraded: true, StoreReady: false}, serviceUnavailableError(s.uploadSweepErr)
	}
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return HealthStatus{StoreReady: false}, serviceUnavailableError(err)
	}
	if err := validateProjectSnapshot(s.config.Roots.StateRoot, snapshot); err != nil {
		return HealthStatus{Degraded: true, StoreReady: false}, serviceUnavailableError(err)
	}
	return HealthStatus{StoreReady: true}, nil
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

func (s *CatalogService) handleGetSystem(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	WriteData(w, r, http.StatusOK, systemInfoView{
		Service:                 "derby",
		APIVersion:              "v1",
		ActivationEpoch:         snapshot.Version.ActivationEpoch,
		DeploymentID:            snapshot.Version.DeploymentID,
		CapabilityRevision:      revisionID("cap", snapshot.Backends.CapabilityRevision),
		ConfigRevision:          revisionID("cfg", maxConfigRevision(snapshot.RunPresets.Presets)),
		RuntimeKeepaliveSeconds: s.config.Limits.HTTP.SSEKeepaliveSeconds,
	})
}

func (s *CatalogService) handleListRuntimeCapabilities(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	items := make([]runtimeCapabilityView, 0, len(snapshot.Backends.Backends))
	for _, backend := range snapshot.Backends.Backends {
		items = append(items, mapRuntimeCapability(backend, s.config.Limits.Jobs.MaxConcurrentJobs))
	}
	WriteData(w, r, http.StatusOK, map[string]any{"items": items})
}

func (s *CatalogService) handleListBackendInstances(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	items, next := slicePage(snapshot.Backends.Instances, start, pageSize)
	views := make([]backendInstanceView, 0, len(items))
	for _, item := range items {
		views = append(views, mapBackendInstance(snapshot.Backends.Backends, item))
	}
	WriteData(w, r, http.StatusOK, listView[backendInstanceView]{Items: views, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}

func (s *CatalogService) handleGetBackendInstance(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	id := r.PathValue("backendInstanceId")
	if err := domain.ValidatePrefixedID("backend_instance_id", id, "bki"); err != nil {
		WriteError(w, r, notFoundError("backend instance not found"))
		return
	}
	instance, ok := findBackendInstance(snapshot.Backends.Instances, id)
	if !ok {
		WriteError(w, r, notFoundError("backend instance not found"))
		return
	}
	WriteData(w, r, http.StatusOK, mapBackendInstance(snapshot.Backends.Backends, instance))
}

func (s *CatalogService) handleListRunPresets(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	items, next := slicePage(snapshot.RunPresets.Presets, start, pageSize)
	views := make([]runPresetView, 0, len(items))
	for _, item := range items {
		view, err := mapRunPreset(snapshot.Backends.Backends, item)
		if err != nil {
			WriteError(w, r, serviceUnavailableError(err))
			return
		}
		views = append(views, view)
	}
	WriteData(w, r, http.StatusOK, listView[runPresetView]{Items: views, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}

func (s *CatalogService) handleGetRunPreset(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	id := r.PathValue("presetId")
	if err := domain.ValidatePrefixedID("preset_id", id, "preset"); err != nil {
		WriteError(w, r, notFoundError("run preset not found"))
		return
	}
	preset, ok := findPreset(snapshot.RunPresets.Presets, id)
	if !ok {
		WriteError(w, r, notFoundError("run preset not found"))
		return
	}
	view, err := mapRunPreset(snapshot.Backends.Backends, preset)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	WriteData(w, r, http.StatusOK, view)
}

func (s *CatalogService) handleListConversations(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	active := make([]conversations.Record, 0, len(snapshot.Conversations.Conversations))
	for _, record := range snapshot.Conversations.Conversations {
		if record.DeletedAt == nil {
			active = append(active, record)
		}
	}
	items, next := slicePage(active, start, pageSize)
	views := make([]conversationView, 0, len(items))
	for _, item := range items {
		views = append(views, mapConversation(item, snapshot.Work.Jobs))
	}
	WriteData(w, r, http.StatusOK, listView[conversationView]{Items: views, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}

func (s *CatalogService) handleRenameConversation(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	conversationID := r.PathValue("conversationId")
	if err := domain.ValidatePrefixedID("conversation_id", conversationID, "conv"); err != nil {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	var req renameConversationRequest
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &req, "invalid_request"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || len(title) > 256 {
		WriteError(w, r, &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "title must be 1-256 characters"})
		return
	}
	conversation, conversationIndex := findConversationIndex(snapshot.Conversations.Conversations, conversationID)
	if conversationIndex < 0 || conversation.DeletedAt != nil {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	conversation.Title = title
	conversation.UpdatedAt = s.nowRFC3339()
	snapshot.Conversations.Conversations[conversationIndex] = conversation
	if err := s.writeConversationsAndIdempotency(snapshot); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	WriteData(w, r, http.StatusOK, mapConversation(conversation, snapshot.Work.Jobs))
}

func (s *CatalogService) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	conversationID := r.PathValue("conversationId")
	if err := domain.ValidatePrefixedID("conversation_id", conversationID, "conv"); err != nil {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	conversation, conversationIndex := findConversationIndex(snapshot.Conversations.Conversations, conversationID)
	if conversationIndex < 0 || conversation.DeletedAt != nil {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	for _, job := range snapshot.Work.Jobs {
		if job.ConversationID != conversationID {
			continue
		}
		if !job.State.Terminal() {
			WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "conversation has an active job"})
			return
		}
	}
	deletedAt := s.nowRFC3339()
	conversation.DeletedAt = &deletedAt
	snapshot.Conversations.Conversations[conversationIndex] = conversation
	if err := s.writeConversationsAndIdempotency(snapshot); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *CatalogService) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	var req createConversationRequest
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &req, "invalid_request"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if apiErr := validateCreateConversationRequest(req); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	canonicalHash, err := canonicalRequestHash("createConversation", "", req)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if replayed, ok := findIdempotency(snapshot.Idempotency.Records, key); ok {
		if replayed.CanonicalHash != canonicalHash {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		writeStoredJSON(w, r, replayed.Status, replayed.Response, true)
		return
	}
	resolved, apiErr := resolveConversationSelection(snapshot, req.Selection)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if req.Selection.ProjectID != nil {
		if _, ok := projectByID(snapshot.Projects.Projects, *req.Selection.ProjectID); !ok {
			WriteError(w, r, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "selected project is unavailable"})
			return
		}
	}
	conversationID := deterministicID("conv", "createConversation", key)
	existing, existingIndex := findConversationIndex(snapshot.Conversations.Conversations, conversationID)
	if existingIndex >= 0 {
		if existing.DeletedAt != nil {
			WriteError(w, r, notFoundError("conversation not found"))
			return
		}
		candidate := buildConversationRecord(conversationID, s.nowRFC3339(), req, resolved)
		if !sameConversationSeed(existing, candidate) {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		responseBody, err := marshalSuccessEnvelope(mapConversation(existing, snapshot.Work.Jobs))
		if err != nil {
			WriteError(w, r, serviceUnavailableError(err))
			return
		}
		snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusCreated, Response: responseBody, StoredAt: s.nowRFC3339()})
		if err := s.writeIdempotency(snapshot); err != nil {
			WriteError(w, r, serviceUnavailableError(err))
			return
		}
		writeStoredJSON(w, r, http.StatusCreated, responseBody, true)
		return
	}
	conversation := buildConversationRecord(conversationID, s.nowRFC3339(), req, resolved)
	snapshot.Conversations.Conversations = append(snapshot.Conversations.Conversations, conversation)
	responseData := mapConversation(conversation, snapshot.Work.Jobs)
	responseBody, err := marshalSuccessEnvelope(responseData)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusCreated, Response: responseBody, StoredAt: s.nowRFC3339()})
	if err := s.writeConversationState(snapshot); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	writeStoredJSON(w, r, http.StatusCreated, responseBody, false)
}

func (s *CatalogService) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	id := r.PathValue("conversationId")
	if err := domain.ValidatePrefixedID("conversation_id", id, "conv"); err != nil {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	conversation, ok := findConversation(snapshot.Conversations.Conversations, id)
	if !ok {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	WriteData(w, r, http.StatusOK, mapConversation(conversation, snapshot.Work.Jobs))
}

func (s *CatalogService) handleListConversationMessages(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	conversationID := r.PathValue("conversationId")
	if _, ok := findConversation(snapshot.Conversations.Conversations, conversationID); !ok {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	filtered := messagesForConversation(snapshot.Messages.Messages, conversationID)
	items, next := slicePage(filtered, start, pageSize)
	views := make([]messageView, 0, len(items))
	for _, item := range items {
		views = append(views, mapMessage(item))
	}
	WriteData(w, r, http.StatusOK, listView[messageView]{Items: views, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}

func (s *CatalogService) handleListConversationJobs(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	conversationID := r.PathValue("conversationId")
	if _, ok := findConversation(snapshot.Conversations.Conversations, conversationID); !ok {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	filtered := jobsForConversation(snapshot.Work.Jobs, conversationID)
	items, next := slicePage(filtered, start, pageSize)
	views := make([]jobView, 0, len(items))
	for _, item := range items {
		views = append(views, mapJobRecord(item, snapshot.Messages.Messages))
	}
	WriteData(w, r, http.StatusOK, listView[jobView]{Items: views, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}

func (s *CatalogService) handleCreateConversationJob(w http.ResponseWriter, r *http.Request) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	conversationID := r.PathValue("conversationId")
	if err := domain.ValidatePrefixedID("conversation_id", conversationID, "conv"); err != nil {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	var req createJobRequest
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &req, "request_too_large"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if apiErr := validateCreateJobRequest(req, min(s.config.Limits.Jobs.MaxAttachmentsPerJob, 10)); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	canonicalHash, err := canonicalRequestHash("createConversationJob", conversationID, req)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	jobID := deterministicID("job", "createConversationJob", conversationID+":"+key)

	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if replayed, ok := findIdempotency(snapshot.Idempotency.Records, key); ok {
		if replayed.CanonicalHash != canonicalHash {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		writeStoredJSON(w, r, replayed.Status, replayed.Response, true)
		return
	}
	conversation, conversationIndex := findConversationIndex(snapshot.Conversations.Conversations, conversationID)
	if conversationIndex < 0 || conversation.DeletedAt != nil {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	if s.supervisor == nil {
		if activeJobID, ok := activeJobID(snapshot.Work.Jobs, conversationID); ok && activeJobID != jobID && !jobState(snapshot.Work.Jobs, activeJobID).Terminal() {
			WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "conversation already has an active job"})
			return
		}
	}
	preset, ok := findPreset(snapshot.RunPresets.Presets, conversation.PresetID)
	if !ok {
		WriteError(w, r, serviceUnavailableError(fmt.Errorf("missing preset %s", conversation.PresetID)))
		return
	}
	backend, ok := findBackend(snapshot.Backends.Backends, preset.BackendKind)
	if !ok {
		WriteError(w, r, serviceUnavailableError(fmt.Errorf("missing backend %s", preset.BackendKind)))
		return
	}
	selectedModel := firstNonNil(req.OverridesModel(), conversation.SelectedModel)
	selectedReasoning := firstNonNil(req.OverridesReasoning(), conversation.SelectedReasoningLevel)
	modelChanged := changedString(conversation.SelectedModel, selectedModel)
	reasoningChanged := changedString(conversation.SelectedReasoningLevel, selectedReasoning)
	if conversation.Lock.State == conversations.LockStateLocked {
		if modelChanged {
			if err := requireSafeConversationChange(conversation.Lock, conversations.ChangeModel); err != nil {
				WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "conversation_locked", Message: "requested model change requires a fork", Err: err})
				return
			}
		}
		if reasoningChanged {
			if err := requireSafeConversationChange(conversation.Lock, conversations.ChangeReasoning); err != nil {
				WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "conversation_locked", Message: "requested reasoning change requires a fork", Err: err})
				return
			}
		}
	}
	instance, apiErr := selectBackendInstance(snapshot.Backends, backend, conversation.ProjectID)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	if modelChanged {
		if err := runconfig.ValidateCompatibility(compatibilityInputForSelection(snapshot.Backends.CapabilityRevision, preset, backend, instance, conversation.ProjectID, conversation.SelectedAgentProfile, selectedModel, runconfig.RequestedChangeModel)); err != nil {
			WriteError(w, r, selectionError(err, false))
			return
		}
	}
	if reasoningChanged {
		if err := runconfig.ValidateCompatibility(compatibilityInputForSelection(snapshot.Backends.CapabilityRevision, preset, backend, instance, conversation.ProjectID, conversation.SelectedAgentProfile, selectedModel, runconfig.RequestedChangeReasoning)); err != nil {
			WriteError(w, r, selectionError(err, false))
			return
		}
	}
	if err := runconfig.ValidateCompatibility(compatibilityInputForSelection(snapshot.Backends.CapabilityRevision, preset, backend, instance, conversation.ProjectID, conversation.SelectedAgentProfile, selectedModel, runconfig.RequestedChangeNone)); err != nil {
		WriteError(w, r, selectionError(err, false))
		return
	}
	if len(req.Attachments) > 0 && !backend.Capabilities.Attachments {
		WriteError(w, r, &APIError{Status: http.StatusUnprocessableEntity, Code: "incompatible_selection", Message: "selected backend does not support attachments"})
		return
	}
	if len(req.Attachments) > 0 && s.supervisor != nil && backend.BackendKind != runconfig.BackendDirect {
		WriteError(w, r, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "runtime attachment relay is not enabled"})
		return
	}
	messageID := deterministicID("msg", "createConversationJob", jobID)
	promptMessage, uploadsChanged, apiErr := buildPromptMessage(snapshot.Work.Uploads, jobID, messageID, conversationID, s.nowRFC3339(), req)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	resolvedRunConfig := buildResolvedRunConfig(snapshot.Backends.CapabilityRevision, preset, backend, instance, conversation.ProjectID, conversation.SelectedAgentProfile, selectedModel, selectedReasoning)
	if s.supervisor != nil {
		if err := s.supervisor.runtime.ValidateConfig(resolvedRunConfig); err != nil {
			WriteError(w, r, runtimeConfigError(err))
			return
		}
	}
	job := jobs.Record{JobID: jobID, ConversationID: conversationID, State: jobs.StateQueued, CreatedAt: s.nowRFC3339(), UpdatedAt: s.nowRFC3339(), ResolvedRunConfig: resolvedRunConfig}
	recovered := false
	jobWasExisting := false
	if existingJob, ok := findJob(snapshot.Work.Jobs, jobID); ok {
		jobWasExisting = true
		if !reflect.DeepEqual(existingJob.ResolvedRunConfig, job.ResolvedRunConfig) || existingJob.ConversationID != job.ConversationID || existingJob.RetryOf != nil {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		job = existingJob
		recovered = true
	} else {
		snapshot.Work.Jobs = append(snapshot.Work.Jobs, job)
	}
	if existingMessage, ok := findMessage(snapshot.Messages.Messages, messageID); ok {
		if !sameMessageSeed(existingMessage, promptMessage) {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		recovered = true
	} else {
		snapshot.Messages.Messages = append(snapshot.Messages.Messages, promptMessage)
	}
	if conversation.ProjectID != nil {
		contextMessageID := deterministicID("msg", "projectContext", jobID)
		existingContext, contextExists := findProjectContextMessage(snapshot.Messages.Messages, jobID)
		if jobWasExisting {
			if !contextExists || existingContext.MessageID != contextMessageID || existingContext.Text == nil || validateProjectContextText(*existingContext.Text) != nil {
				WriteError(w, r, serviceUnavailableError(fmt.Errorf("persisted project context is unavailable")))
				return
			}
		} else {
			if contextExists {
				WriteError(w, r, idempotencyConflictError())
				return
			}
			contextText, err := s.buildProjectContext(snapshot, *conversation.ProjectID)
			if err != nil {
				WriteError(w, r, serviceUnavailableError(err))
				return
			}
			snapshot.Messages.Messages = append(snapshot.Messages.Messages, buildProjectContextMessage(jobID, conversationID, contextMessageID, job.CreatedAt, contextText))
		}
	}
	if uploadsChanged != nil {
		snapshot.Work.Uploads = uploadsChanged
	}
	conversation.SelectedModel = selectedModel
	conversation.SelectedReasoningLevel = selectedReasoning
	conversation.UpdatedAt = s.nowRFC3339()
	if conversation.Lock.State == conversations.LockStateConfigurable {
		conversation.Lock = lockedConversationState(s.nowRFC3339(), preset.BackendKind, conversation.ProjectID, conversation.SelectedAgentProfile, backend.Capabilities)
	}
	snapshot.Conversations.Conversations[conversationIndex] = conversation
	responseBody, err := marshalSuccessEnvelope(mapJobRecord(job, snapshot.Messages.Messages))
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusAccepted, Response: responseBody, StoredAt: s.nowRFC3339()})
	if err := s.writeConversationState(snapshot); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if !recovered && s.supervisor != nil {
		_ = s.supervisor.scheduler.Submit(job)
	}
	writeStoredJSON(w, r, http.StatusAccepted, responseBody, recovered)
}

func (s *CatalogService) handleListJobs(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	stateFilter := strings.TrimSpace(r.URL.Query().Get("state"))
	filtered := snapshot.Work.Jobs
	if stateFilter != "" {
		state := jobs.State(stateFilter)
		if err := state.Validate("state"); err != nil {
			WriteError(w, r, &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "invalid job state filter", Err: err})
			return
		}
		filtered = filterJobsByState(filtered, state)
	}
	items, next := slicePage(filtered, start, pageSize)
	views := make([]jobView, 0, len(items))
	for _, item := range items {
		views = append(views, mapJobRecord(item, snapshot.Messages.Messages))
	}
	WriteData(w, r, http.StatusOK, listView[jobView]{Items: views, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}

func (s *CatalogService) handleGetJob(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	jobID := r.PathValue("jobId")
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	job, ok := findJob(snapshot.Work.Jobs, jobID)
	if !ok {
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	WriteData(w, r, http.StatusOK, mapJobRecord(job, snapshot.Messages.Messages))
}

func (s *CatalogService) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	jobID := r.PathValue("jobId")
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	canonicalHash, err := canonicalRequestHash("cancelJob", jobID, struct{}{})
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if _, err := s.currentJobSnapshot(jobID, nil); err != nil {
		WriteError(w, r, notFoundError("job not found"))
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

	s.mu.Lock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		s.mu.Unlock()
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if replayed, ok := findIdempotency(snapshot.Idempotency.Records, key); ok {
		s.mu.Unlock()
		if replayed.CanonicalHash != canonicalHash {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		writeStoredJSON(w, r, replayed.Status, replayed.Response, true)
		return
	}
	job, index := findJobIndex(snapshot.Work.Jobs, jobID)
	if index < 0 {
		s.mu.Unlock()
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	status := http.StatusOK
	directFinalize := false
	previousState := job.State
	if !job.State.Terminal() && job.State != jobs.StateCancelling {
		outcome, err := jobs.ApplyTransition(job.State, jobs.ActionRequestCancel)
		if err != nil {
			s.mu.Unlock()
			WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "job cannot be cancelled", Err: err})
			return
		}
		if outcome.ToState == jobs.StateCancelling {
			job.State = jobs.StateCancelling
			directFinalize = s.supervisor == nil
			if s.supervisor != nil {
				directFinalize = s.supervisor.scheduler.Cancel(jobID) != scheduler.CancelActive
			}
			if directFinalize {
				finalized, err := jobs.ApplyTransition(job.State, jobs.ActionFinalizeCancel)
				if err != nil {
					s.mu.Unlock()
					WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "job cannot be cancelled", Err: err})
					return
				}
				job.State = finalized.ToState
			}
		}
		job.UpdatedAt = s.nowRFC3339()
		snapshot.Work.Jobs[index] = job
		status = http.StatusAccepted
	}
	responseBody, err := marshalSuccessEnvelope(mapJobRecord(job, snapshot.Messages.Messages))
	if err != nil {
		s.mu.Unlock()
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: status, Response: responseBody, StoredAt: s.nowRFC3339()})
	if err := s.writeWorkAndIdempotency(snapshot); err != nil {
		s.mu.Unlock()
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	s.mu.Unlock()

	if directFinalize {
		currentSnapshot := func() (events.JobSnapshotPayload, error) {
			return s.currentJobSnapshot(jobID, nil)
		}
		if _, _, err := s.appendJournalEvent(jobID, journal, func() (events.Envelope, error) {
			return journal.AppendState(jobs.StateCancelling, &previousState, "cancel_requested", "")
		}, currentSnapshot); err != nil {
			WriteError(w, r, serviceUnavailableError(err))
			return
		}
		cancelling := jobs.StateCancelling
		if _, _, err := s.appendJournalEvent(jobID, journal, func() (events.Envelope, error) {
			return journal.AppendState(jobs.StateCancelled, &cancelling, "cancelled", "runtime cancelled")
		}, currentSnapshot); err != nil {
			WriteError(w, r, serviceUnavailableError(err))
			return
		}
		if err := s.maybeCheckpointJobSnapshot(jobID, nil, journal, nil, true); err != nil {
			WriteError(w, r, serviceUnavailableError(err))
			return
		}
	}
	writeStoredJSON(w, r, status, responseBody, false)
}

func (s *CatalogService) handleRetryJob(w http.ResponseWriter, r *http.Request) {
	key, apiErr := validateIdempotencyKey(r.Header.Get("Idempotency-Key"))
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	jobID := r.PathValue("jobId")
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	canonicalHash, err := canonicalRequestHash("retryJob", jobID, struct{}{})
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	newJobID := deterministicID("job", "retryJob", jobID+":"+key)

	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if replayed, ok := findIdempotency(snapshot.Idempotency.Records, key); ok {
		if replayed.CanonicalHash != canonicalHash {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		writeStoredJSON(w, r, replayed.Status, replayed.Response, true)
		return
	}
	sourceJob, sourceIndex := findJobIndex(snapshot.Work.Jobs, jobID)
	if sourceIndex < 0 {
		WriteError(w, r, notFoundError("job not found"))
		return
	}
	if !sourceJob.State.Terminal() {
		WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "retry source must be terminal"})
		return
	}
	if s.supervisor == nil {
		if activeID, ok := activeJobID(snapshot.Work.Jobs, sourceJob.ConversationID); ok && activeID != sourceJob.JobID && activeID != newJobID && !jobState(snapshot.Work.Jobs, activeID).Terminal() {
			WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "conversation already has an active job"})
			return
		}
	}
	if _, ok := findConversation(snapshot.Conversations.Conversations, sourceJob.ConversationID); !ok {
		WriteError(w, r, notFoundError("conversation not found"))
		return
	}
	sourcePreset, ok := findPreset(snapshot.RunPresets.Presets, sourceJob.ResolvedRunConfig.PresetID)
	if !ok || sourcePreset.ConfigRevision != sourceJob.ResolvedRunConfig.ConfigRevision {
		WriteError(w, r, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "source preset revision is unavailable"})
		return
	}
	backend, ok := findBackend(snapshot.Backends.Backends, sourceJob.ResolvedRunConfig.BackendKind)
	if !ok {
		WriteError(w, r, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "source backend is unavailable"})
		return
	}
	var instance *runconfig.BackendInstanceRecord
	if sourceJob.ResolvedRunConfig.BackendInstanceID != nil {
		found, ok := findBackendInstance(snapshot.Backends.Instances, *sourceJob.ResolvedRunConfig.BackendInstanceID)
		if !ok || found.Availability != runconfig.AvailabilityAvailable {
			WriteError(w, r, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "source backend instance is unavailable"})
			return
		}
		instance = &found
	}
	availableProfiles := availableProfileIDs(backend.Capabilities)
	availableModels := availableModelIDs(backend.Capabilities)
	if err := runconfig.ValidateCompatibility(runconfig.CompatibilityInput{
		SelectedBackendKind:          sourceJob.ResolvedRunConfig.BackendKind,
		SelectedBackendAvailability:  backend.Availability,
		RequiredCapabilityRevision:   sourceJob.ResolvedRunConfig.CapabilitySnapshot.Revision,
		ActualCapabilityRevision:     snapshot.Backends.CapabilityRevision,
		WorkflowKind:                 sourceJob.ResolvedRunConfig.WorkflowKind,
		AgentProfile:                 sourceJob.ResolvedRunConfig.AgentProfile,
		Model:                        sourceJob.ResolvedRunConfig.Model,
		ProjectID:                    sourceJob.ResolvedRunConfig.ProjectID,
		InstanceProjectID:            instanceProjectID(instance),
		SupportsAgentProfiles:        backend.Capabilities.SupportsAgentProfiles,
		SafeInSessionModelSwitch:     backend.Capabilities.SafeInSessionModelSwitch,
		SafeInSessionReasoningSwitch: backend.Capabilities.SafeInSessionReasoningSwitch,
		AvailableProfiles:            availableProfiles,
		AvailableModels:              availableModels,
		SupportedWorkflows:           backend.Capabilities.SupportedWorkflows,
		RequestedChange:              runconfig.RequestedChangeNone,
		FallbackPolicy:               sourceJob.ResolvedRunConfig.FallbackPolicy,
	}); err != nil {
		WriteError(w, r, selectionError(err, true))
		return
	}
	if s.supervisor != nil {
		if err := s.supervisor.runtime.ValidateConfig(sourceJob.ResolvedRunConfig); err != nil {
			WriteError(w, r, runtimeConfigError(err))
			return
		}
	}
	newMessageID := deterministicID("msg", "retryJob", newJobID)
	if err := jobs.ValidateRetryLink(sourceJob.State, jobs.StateQueued, sourceJob.JobID, newJobID); err != nil {
		WriteError(w, r, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "retry request is invalid", Err: err})
		return
	}
	promptSource := jobPrompt(snapshot.Messages.Messages, sourceJob.JobID)
	if len(promptSource.Attachments) > 0 && s.supervisor != nil && sourceJob.ResolvedRunConfig.BackendKind != runconfig.BackendDirect {
		WriteError(w, r, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "runtime attachment relay is not enabled"})
		return
	}
	newJob := jobs.Record{JobID: newJobID, ConversationID: sourceJob.ConversationID, State: jobs.StateQueued, CreatedAt: s.nowRFC3339(), UpdatedAt: s.nowRFC3339(), RetryOf: &sourceJob.JobID, ResolvedRunConfig: sourceJob.ResolvedRunConfig}
	recovered := false
	jobWasExisting := false
	if existing, ok := findJob(snapshot.Work.Jobs, newJobID); ok {
		jobWasExisting = true
		if !reflect.DeepEqual(existing.ResolvedRunConfig, newJob.ResolvedRunConfig) || existing.ConversationID != newJob.ConversationID || existing.RetryOf == nil || *existing.RetryOf != sourceJob.JobID {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		newJob = existing
		recovered = true
	} else {
		snapshot.Work.Jobs = append(snapshot.Work.Jobs, newJob)
	}
	newMessage := messageRecord{MessageID: newMessageID, ConversationID: sourceJob.ConversationID, JobID: &newJobID, Role: messageRoleUser, CreatedAt: s.nowRFC3339(), Text: promptSource.Text, Attachments: promptSource.Attachments}
	if existing, ok := findMessage(snapshot.Messages.Messages, newMessageID); ok {
		if !sameMessageSeed(existing, newMessage) {
			WriteError(w, r, idempotencyConflictError())
			return
		}
		recovered = true
	} else {
		snapshot.Messages.Messages = append(snapshot.Messages.Messages, newMessage)
	}
	if newJob.ResolvedRunConfig.ProjectID != nil {
		contextMessageID := deterministicID("msg", "projectContext", newJobID)
		existingContext, contextExists := findProjectContextMessage(snapshot.Messages.Messages, newJobID)
		if jobWasExisting {
			if !contextExists || existingContext.MessageID != contextMessageID || existingContext.Text == nil || validateProjectContextText(*existingContext.Text) != nil {
				WriteError(w, r, serviceUnavailableError(fmt.Errorf("persisted project context is unavailable")))
				return
			}
		} else {
			if contextExists {
				WriteError(w, r, idempotencyConflictError())
				return
			}
			contextText, err := s.buildProjectContext(snapshot, *newJob.ResolvedRunConfig.ProjectID)
			if err != nil {
				WriteError(w, r, serviceUnavailableError(err))
				return
			}
			snapshot.Messages.Messages = append(snapshot.Messages.Messages, buildProjectContextMessage(newJobID, newJob.ConversationID, contextMessageID, newJob.CreatedAt, contextText))
		}
	}
	updatedUploads, apiErr := reattachRetryUploads(snapshot.Work.Uploads, promptSource.Attachments, sourceJob.JobID, newJobID, s.nowRFC3339())
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	snapshot.Work.Uploads = updatedUploads
	responseBody, err := marshalSuccessEnvelope(mapJobRecord(newJob, snapshot.Messages.Messages))
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	snapshot.Idempotency.Records = append(snapshot.Idempotency.Records, idempotencyRecord{Key: key, CanonicalHash: canonicalHash, Status: http.StatusAccepted, Response: responseBody, StoredAt: s.nowRFC3339()})
	if err := s.writeWorkMessagesAndIdempotency(snapshot); err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if !recovered && s.supervisor != nil {
		_ = s.supervisor.scheduler.Submit(newJob)
	}
	writeStoredJSON(w, r, http.StatusAccepted, responseBody, recovered)
}

func (s *CatalogService) requireSnapshot(w http.ResponseWriter, r *http.Request) (stateSnapshot, *APIError) {
	return s.readSnapshot(r.Context())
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
	if s.v2 {
		if err := version.ValidateV2(); err != nil {
			return stateSnapshot{}, err
		}
		return s.loadProjectState(version)
	}
	if err := version.Validate(); err != nil {
		return stateSnapshot{}, err
	}
	backends, err := store.ReadJSON[store.BackendCatalog](s.paths.Backends)
	if err != nil {
		return stateSnapshot{}, err
	}
	if err := backends.Validate(); err != nil {
		return stateSnapshot{}, err
	}
	runPresets, err := store.ReadJSON[store.RunPresetCatalog](s.paths.RunPresets)
	if err != nil {
		return stateSnapshot{}, err
	}
	if err := runPresets.Validate(); err != nil {
		return stateSnapshot{}, err
	}
	conversationsCatalog, err := s.loadConversationCatalog(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	workCatalog, err := s.loadWorkCatalog(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	messagesCatalog, err := s.loadMessagesCatalog(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	idempotencyCatalog, err := s.loadIdempotencyCatalog(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	projectState, err := s.loadProjectState(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	approvalsCatalog, err := s.loadApprovalCatalog(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	approvalPayloads, err := s.loadApprovalPayloadCatalog(version)
	if err != nil {
		return stateSnapshot{}, err
	}
	if err := validateApprovalPayloadLinks(approvalsCatalog.Approvals, approvalPayloads.Payloads); err != nil {
		return stateSnapshot{}, err
	}
	for _, catalog := range []struct {
		name   string
		header domain.StoreHeader
	}{
		{name: "backends", header: backends.StoreHeader},
		{name: "run_presets", header: runPresets.StoreHeader},
		{name: "conversations", header: conversationsCatalog.StoreHeader},
		{name: "work", header: workCatalog.StoreHeader},
		{name: "messages", header: messagesCatalog.StoreHeader},
		{name: "idempotency", header: idempotencyCatalog.StoreHeader},
		{name: "approvals", header: approvalsCatalog.StoreHeader},
		{name: "approval_payloads", header: approvalPayloads.StoreHeader},
	} {
		if catalog.header.DeploymentID != version.DeploymentID || catalog.header.ActivationEpoch != version.ActivationEpoch {
			return stateSnapshot{}, fmt.Errorf("%s catalog deployment identity does not match version.json", catalog.name)
		}
	}
	return stateSnapshot{Version: version, Backends: backends, RunPresets: runPresets, Conversations: conversationsCatalog, Work: workCatalog, Messages: messagesCatalog, Idempotency: idempotencyCatalog, Projects: projectState.Projects, Tasks: projectState.Tasks, Automations: projectState.Automations, Approvals: approvalsCatalog, ApprovalPayloads: approvalPayloads}, nil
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

func (s *CatalogService) loadConversationCatalog(version store.VersionStore) (store.ConversationCatalog, error) {
	catalog, err := loadOptionalJSON(s.paths.Conversations, store.ConversationCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.ConversationsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Conversations: []conversations.Record{}})
	if err != nil {
		return store.ConversationCatalog{}, err
	}
	if err := catalog.Validate(); err != nil {
		return store.ConversationCatalog{}, err
	}
	return catalog, nil
}

func (s *CatalogService) loadWorkCatalog(version store.VersionStore) (store.WorkCatalog, error) {
	catalog, err := loadOptionalJSON(s.paths.Work, store.WorkCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.WorkSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Jobs: []jobs.Record{}, Uploads: []uploads.Record{}})
	if err != nil {
		return store.WorkCatalog{}, err
	}
	if err := catalog.Validate(); err != nil {
		return store.WorkCatalog{}, err
	}
	return catalog, nil
}

func (s *CatalogService) loadMessagesCatalog(version store.VersionStore) (messageCatalog, error) {
	catalog, err := loadOptionalJSON(s.paths.Messages, messageCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: messagesSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Messages: []messageRecord{}})
	if err != nil {
		return messageCatalog{}, err
	}
	if err := catalog.Validate(); err != nil {
		return messageCatalog{}, err
	}
	return catalog, nil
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

func (s *CatalogService) loadApprovalCatalog(version store.VersionStore) (store.ApprovalCatalog, error) {
	catalog, err := loadOptionalJSON(s.paths.Approvals, store.ApprovalCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.ApprovalsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, OwnerCredentialGeneration: 1, Approvals: []approvals.Record{}})
	if err != nil {
		return store.ApprovalCatalog{}, err
	}
	return catalog, catalog.Validate()
}
func (s *CatalogService) loadApprovalPayloadCatalog(version store.VersionStore) (approvalPayloadCatalog, error) {
	if err := validateApprovalPayloadFileSize(s.paths.ApprovalPayloads); err != nil {
		return approvalPayloadCatalog{}, err
	}
	catalog, err := loadOptionalJSON(s.paths.ApprovalPayloads, approvalPayloadCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: approvalPayloadSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Payloads: []approvalPayload{}})
	if err != nil {
		return approvalPayloadCatalog{}, err
	}
	if err := catalog.Validate(); err != nil {
		return approvalPayloadCatalog{}, err
	}
	if err := validateApprovalPayloadCatalogSize(catalog); err != nil {
		return approvalPayloadCatalog{}, err
	}
	return catalog, nil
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

func (s *CatalogService) httpPage(r *http.Request) PageQuery {
	query := r.URL.Query()
	return PageQuery{size: query.Get("page_size"), token: query.Get("page_token"), defaultSize: s.config.Pagination.DefaultPageSize, maxSize: s.config.Pagination.MaxPageSize}
}

func (s *CatalogService) PublishedPage(size *int64, token string) PageQuery {
	maxSize := min(100, s.config.Pagination.MaxPageSize)
	page := PageQuery{token: token, defaultSize: min(50, maxSize, s.config.Pagination.DefaultPageSize), maxSize: maxSize, tokenLimit: 512}
	if size != nil {
		page.size = strconv.FormatInt(*size, 10)
	}
	return page
}

func (s *CatalogService) parsePagination(r *http.Request) (int, int, *APIError) {
	return s.httpPage(r).parse()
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

func writeRead(w http.ResponseWriter, r *http.Request, data any, err *APIError) {
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, data)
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

func mapRuntimeCapability(backend runconfig.BackendAvailabilityRecord, maxConcurrentJobs int) runtimeCapabilityView {
	view := runtimeCapabilityView{
		BackendKind:   string(backend.BackendKind),
		Available:     backend.Availability == runconfig.AvailabilityAvailable,
		WorkflowKinds: workflowStrings(backend.Capabilities.SupportedWorkflows),
		Supports: runtimeSupportsView{
			AgentProfileSelection:    backend.Capabilities.SupportsAgentProfiles,
			ModelOverride:            true,
			ReasoningOverride:        backend.BackendKind != runconfig.BackendDirect,
			InSessionModelSwitch:     backend.Capabilities.SafeInSessionModelSwitch,
			InSessionReasoningSwitch: backend.Capabilities.SafeInSessionReasoningSwitch,
			SessionResume:            backend.Capabilities.SessionResume,
			PermissionRelay:          backend.Capabilities.PermissionRelay,
			Attachments:              backend.Capabilities.Attachments,
		},
		Concurrency:              runtimeConcurrencyView{Scope: "global", MaxActiveRuns: maxConcurrentJobs},
		ProjectDirectoryBehavior: "none",
		RefreshedAt:              backend.CheckedAt,
	}
	if backend.BackendKind == runconfig.BackendOpenCodeHTTP {
		view.Concurrency = runtimeConcurrencyView{Scope: "instance", MaxActiveRuns: 1}
		view.ProjectDirectoryBehavior = "instance_bound"
	}
	if !view.Available {
		view.UnavailableReason = &capabilityReasonView{Code: "backend_unavailable", Message: "backend is unavailable"}
	}
	for _, profile := range backend.Capabilities.AvailableAgentProfiles {
		choice := agentProfileChoiceView{ID: profile.ProfileID, Label: profile.Label, Available: profile.Status == runconfig.ProfileStatusAvailable}
		if !choice.Available {
			choice.Reason = &capabilityReasonView{Code: "profile_unavailable", Message: "agent profile is unavailable"}
		}
		view.DiscoveredProfiles = append(view.DiscoveredProfiles, choice)
	}
	for _, model := range backend.Capabilities.ModelChoices {
		view.ModelChoices = append(view.ModelChoices, modelChoiceView{ID: model.ModelID, Label: model.Label, ValidationState: string(model.ValidationState)})
	}
	return view
}

func mapBackendInstance(backends []runconfig.BackendAvailabilityRecord, instance runconfig.BackendInstanceRecord) backendInstanceView {
	view := backendInstanceView{
		ID:              instance.BackendInstanceID,
		BackendKind:     string(instance.BackendKind),
		ProjectID:       instance.ProjectID,
		ProjectRootHash: instance.ProjectRootHash,
		HealthStatus:    "unavailable",
		SessionReuse:    capabilityForBackend(backends, instance.BackendKind).SessionResume,
		LastCheckedAt:   instance.LastVerifiedAt,
	}
	if instance.Availability == runconfig.AvailabilityAvailable {
		view.HealthStatus = "healthy"
	} else {
		view.HealthReason = &capabilityReasonView{Code: "backend_unavailable", Message: "backend instance is unavailable"}
	}
	return view
}

func mapRunPreset(backends []runconfig.BackendAvailabilityRecord, preset runconfig.RunPresetRecord) (runPresetView, error) {
	backend, ok := findBackend(backends, preset.BackendKind)
	if !ok {
		return runPresetView{}, fmt.Errorf("backend %s not found", preset.BackendKind)
	}
	view := runPresetView{
		ID:                 preset.PresetID,
		Revision:           preset.ConfigRevision,
		Name:               preset.Name,
		WorkflowKind:       string(preset.WorkflowKind),
		BackendKind:        string(preset.BackendKind),
		RequiresProject:    preset.ProjectRequired,
		TimeoutSeconds:     preset.TimeoutSeconds,
		PermissionMode:     preset.PermissionMode,
		AttachmentsAllowed: backend.Capabilities.Attachments,
	}
	if backend.BackendKind != runconfig.BackendDirect {
		view.ReasoningChoices = []string{"minimal", "standard", "deep"}
	}
	if preset.AgentProfile != nil {
		view.AllowedAgentProfiles = []string{*preset.AgentProfile}
		view.DefaultAgentProfile = *preset.AgentProfile
	}
	for _, model := range backend.Capabilities.ModelChoices {
		view.ModelChoices = append(view.ModelChoices, modelChoiceView{ID: model.ModelID, Label: model.Label, ValidationState: string(model.ValidationState)})
	}
	if preset.Model != nil {
		view.DefaultModelID = *preset.Model
	} else if len(view.ModelChoices) > 0 {
		view.DefaultModelID = view.ModelChoices[0].ID
	}
	if preset.ReasoningLevel != nil {
		view.DefaultReasoningLevel = *preset.ReasoningLevel
	}
	return view, nil
}

func mapConversation(record conversations.Record, jobsCatalog []jobs.Record) conversationView {
	view := conversationView{
		ID:          record.ConversationID,
		Title:       record.Title,
		CreatedAt:   record.CreatedAt,
		UpdatedAt:   record.UpdatedAt,
		Selection:   conversationSelectionView{PresetID: record.PresetID, ProjectID: record.ProjectID, AgentProfile: record.SelectedAgentProfile, Model: record.SelectedModel, ReasoningLevel: record.SelectedReasoningLevel},
		Lock:        mapConversationLock(record.Lock),
		UnreadCount: 0,
	}
	if latest, ok := latestJobForConversation(jobsCatalog, record.ConversationID); ok {
		view.LatestJobID = latest.JobID
		if !latest.State.Terminal() {
			view.ActiveJobID = latest.JobID
		}
	}
	if record.ForkedFrom != nil {
		view.ForkOf = &conversationLinkView{ConversationID: record.ForkedFrom.ConversationID, ContextSHA256: record.ForkedFrom.ContextHash}
	}
	if record.Promotion != nil {
		view.PromotedFrom = &conversationLinkView{ConversationID: record.Promotion.SourceConversationID, ContextSHA256: record.Promotion.ProjectContextHash}
	}
	return view
}

func mapConversationLock(lock conversations.Lock) conversationLockView {
	view := conversationLockView{Status: string(lock.State), LockedFields: []string{}, ModelSwitchAllowed: false, ReasoningSwitchAllowed: false}
	if lock.State != conversations.LockStateLocked {
		return view
	}
	view.LockedFields = append(view.LockedFields, "backend_kind")
	if lock.ProjectID != nil {
		view.LockedFields = append(view.LockedFields, "project_id")
	}
	if lock.AgentProfile != nil {
		view.LockedFields = append(view.LockedFields, "agent_profile")
	}
	view.ModelSwitchAllowed = lock.ModelSwitchPolicy != nil && *lock.ModelSwitchPolicy == runconfig.SwitchPolicyAllowed
	view.ReasoningSwitchAllowed = lock.ReasoningSwitchPolicy != nil && *lock.ReasoningSwitchPolicy == runconfig.SwitchPolicyAllowed
	return view
}

func mapJobRecord(record jobs.Record, messages []messageRecord) jobView {
	view := mapJob(record, jobPrompt(messages, record.JobID))
	for _, message := range messages {
		if message.JobID == nil || *message.JobID != record.JobID {
			continue
		}
		if message.Role == messageRoleAssistant && message.Text != nil {
			view.AnswerText = *message.Text
		}
		if message.Role == messageRoleStatus && message.StatusCode != nil {
			view.FailureCode = *message.StatusCode
		}
	}
	return view
}

func mapJob(record jobs.Record, prompt promptRecord) jobView {
	return jobView{
		ID:                record.JobID,
		ConversationID:    record.ConversationID,
		State:             string(record.State),
		CreatedAt:         record.CreatedAt,
		UpdatedAt:         record.UpdatedAt,
		RetryOf:           record.RetryOf,
		Prompt:            derefString(prompt.Text),
		Attachments:       prompt.Attachments,
		ResolvedRunConfig: mapResolvedRunConfig(record.ResolvedRunConfig),
	}
}

func mapResolvedRunConfig(config runconfig.ResolvedRunConfig) resolvedRunConfigView {
	return resolvedRunConfigView{
		PresetID:          config.PresetID,
		BackendKind:       string(config.BackendKind),
		BackendInstanceID: config.BackendInstanceID,
		AgentProfile:      config.AgentProfile,
		Model:             config.Model,
		WorkflowKind:      string(config.WorkflowKind),
		ReasoningLevel:    config.ReasoningLevel,
		TimeoutSeconds:    config.TimeoutSeconds,
		PermissionMode:    config.PermissionMode,
		ProjectID:         config.ProjectID,
		ProjectRootHash:   config.ProjectRootHash,
		CapabilitySnapshot: capabilitySnapshotView{
			Revision:                     config.CapabilitySnapshot.Revision,
			CheckedAt:                    config.CapabilitySnapshot.CheckedAt,
			SessionResume:                config.CapabilitySnapshot.SessionResume,
			Attachments:                  config.CapabilitySnapshot.Attachments,
			SupportsAgentProfiles:        config.CapabilitySnapshot.SupportsAgentProfiles,
			SafeInSessionModelSwitch:     config.CapabilitySnapshot.SafeInSessionModelSwitch,
			SafeInSessionReasoningSwitch: config.CapabilitySnapshot.SafeInSessionReasoningSwitch,
			PermissionRelay:              config.CapabilitySnapshot.PermissionRelay,
			SupportedWorkflows:           workflowStrings(config.CapabilitySnapshot.SupportedWorkflows),
		},
		ConfigRevision: config.ConfigRevision,
		FallbackPolicy: string(config.FallbackPolicy),
	}
}

func mapMessage(record messageRecord) messageView {
	view := messageView{ID: record.MessageID, ConversationID: record.ConversationID, JobID: record.JobID, Role: string(record.Role), CreatedAt: record.CreatedAt, Attachments: record.Attachments}
	if record.Text != nil {
		view.Text = *record.Text
	}
	if record.StatusCode != nil {
		view.StatusCode = *record.StatusCode
	}
	return view
}

func resolveConversationSelection(snapshot stateSnapshot, selection conversationSelectionBody) (resolvedSelection, *APIError) {
	preset, ok := findPreset(snapshot.RunPresets.Presets, selection.PresetID)
	if !ok {
		return resolvedSelection{}, notFoundError("run preset not found")
	}
	backend, ok := findBackend(snapshot.Backends.Backends, preset.BackendKind)
	if !ok {
		return resolvedSelection{}, serviceUnavailableError(fmt.Errorf("backend %s not found", preset.BackendKind))
	}
	resolved := resolvedSelection{Preset: preset, Backend: backend, ProjectID: selection.ProjectID, AgentProfile: firstNonNil(selection.AgentProfile, preset.AgentProfile), Model: firstNonNil(selection.Model, preset.Model), ReasoningLevel: firstNonNil(selection.ReasoningLevel, preset.ReasoningLevel)}
	if preset.ProjectRequired && resolved.ProjectID == nil {
		return resolvedSelection{}, &APIError{Status: http.StatusUnprocessableEntity, Code: "incompatible_selection", Message: "selected preset requires a project"}
	}
	instance, apiErr := selectBackendInstance(snapshot.Backends, backend, resolved.ProjectID)
	if apiErr != nil {
		return resolvedSelection{}, apiErr
	}
	resolved.Instance = instance
	if err := runconfig.ValidateCompatibility(compatibilityInputForSelection(snapshot.Backends.CapabilityRevision, preset, backend, instance, resolved.ProjectID, resolved.AgentProfile, resolved.Model, runconfig.RequestedChangeNone)); err != nil {
		return resolvedSelection{}, selectionError(err, false)
	}
	return resolved, nil
}

type resolvedSelection struct {
	Preset         runconfig.RunPresetRecord
	Backend        runconfig.BackendAvailabilityRecord
	Instance       *runconfig.BackendInstanceRecord
	ProjectID      *string
	AgentProfile   *string
	Model          *string
	ReasoningLevel *string
}

func buildConversationRecord(conversationID, now string, req createConversationRequest, selection resolvedSelection) conversations.Record {
	title := ""
	if req.Title != nil {
		title = *req.Title
	}
	return conversations.Record{ConversationID: conversationID, CreatedAt: now, UpdatedAt: now, WorkflowKind: selection.Preset.WorkflowKind, Title: title, PresetID: selection.Preset.PresetID, ProjectID: selection.ProjectID, SelectedBackendKind: selection.Preset.BackendKind, SelectedAgentProfile: selection.AgentProfile, SelectedModel: selection.Model, SelectedReasoningLevel: selection.ReasoningLevel, Lock: conversations.Lock{State: conversations.LockStateConfigurable}}
}

func buildResolvedRunConfig(capabilityRevision int, preset runconfig.RunPresetRecord, backend runconfig.BackendAvailabilityRecord, instance *runconfig.BackendInstanceRecord, projectID, agentProfile, model, reasoning *string) runconfig.ResolvedRunConfig {
	var backendInstanceID *string
	var projectRootHash *string
	if instance != nil {
		backendInstanceID = &instance.BackendInstanceID
		projectRootHash = &instance.ProjectRootHash
	}
	return runconfig.ResolvedRunConfig{PresetID: preset.PresetID, BackendKind: preset.BackendKind, BackendInstanceID: backendInstanceID, AgentProfile: agentProfile, Model: model, WorkflowKind: preset.WorkflowKind, ReasoningLevel: reasoning, TimeoutSeconds: preset.TimeoutSeconds, PermissionMode: preset.PermissionMode, ProjectID: projectID, ProjectRootHash: projectRootHash, CapabilitySnapshot: runconfig.CapabilitySnapshot{Revision: capabilityRevision, CheckedAt: backend.CheckedAt, SessionResume: backend.Capabilities.SessionResume, Attachments: backend.Capabilities.Attachments, SupportsAgentProfiles: backend.Capabilities.SupportsAgentProfiles, SafeInSessionModelSwitch: backend.Capabilities.SafeInSessionModelSwitch, SafeInSessionReasoningSwitch: backend.Capabilities.SafeInSessionReasoningSwitch, PermissionRelay: backend.Capabilities.PermissionRelay, SupportedWorkflows: backend.Capabilities.SupportedWorkflows}, ConfigRevision: preset.ConfigRevision, FallbackPolicy: preset.FallbackPolicy}
}

func lockedConversationState(now string, backendKind runconfig.BackendKind, projectID, agentProfile *string, capability runconfig.CapabilityDescriptor) conversations.Lock {
	modelPolicy := runconfig.SwitchPolicyRequiresFork
	if capability.SafeInSessionModelSwitch {
		modelPolicy = runconfig.SwitchPolicyAllowed
	}
	reasoningPolicy := runconfig.SwitchPolicyRequiresFork
	if capability.SafeInSessionReasoningSwitch {
		reasoningPolicy = runconfig.SwitchPolicyAllowed
	}
	return conversations.Lock{State: conversations.LockStateLocked, LockedAt: &now, BackendKind: &backendKind, ProjectID: projectID, AgentProfile: agentProfile, ModelSwitchPolicy: &modelPolicy, ReasoningSwitchPolicy: &reasoningPolicy}
}

func validateCreateConversationRequest(req createConversationRequest) *APIError {
	if req.Title != nil && strings.TrimSpace(*req.Title) == "" {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "title must not be empty"}
	}
	if req.Title != nil && utf8.RuneCountInString(*req.Title) > 256 {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "title exceeds maximum length"}
	}
	if err := domain.ValidatePrefixedID("selection.preset_id", req.Selection.PresetID, "preset"); err != nil {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "selection.preset_id is invalid", Err: err}
	}
	if req.Selection.ProjectID != nil {
		if err := domain.ValidateProjectID("selection.project_id", *req.Selection.ProjectID); err != nil {
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "selection.project_id is invalid", Err: err}
		}
	}
	if req.Selection.AgentProfile != nil {
		if err := domain.ValidatePrefixedID("selection.agent_profile", *req.Selection.AgentProfile, "profile"); err != nil {
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "selection.agent_profile is invalid", Err: err}
		}
	}
	if apiErr := validateOptionalModel("selection.model", req.Selection.Model); apiErr != nil {
		return apiErr
	}
	if req.Selection.ReasoningLevel != nil {
		if err := domain.ValidateReasoningLevel("selection.reasoning_level", req.Selection.ReasoningLevel); err != nil {
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "selection.reasoning_level is invalid", Err: err}
		}
	}
	return nil
}

func validateCreateJobRequest(req createJobRequest, maxAttachments int) *APIError {
	if req.Prompt == nil && len(req.Attachments) == 0 {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "prompt or attachments are required"}
	}
	if req.Prompt != nil {
		if strings.TrimSpace(*req.Prompt) == "" {
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "prompt must not be empty"}
		}
		if utf8.RuneCountInString(*req.Prompt) > 1048576 {
			return &APIError{Status: http.StatusRequestEntityTooLarge, Code: "request_too_large", Message: "prompt exceeds maximum length"}
		}
	}
	if len(req.Attachments) > maxAttachments {
		return &APIError{Status: http.StatusRequestEntityTooLarge, Code: "request_too_large", Message: "too many attachments requested"}
	}
	seen := map[string]struct{}{}
	for _, attachment := range req.Attachments {
		if err := domain.ValidatePrefixedID("attachments", attachment, "upl"); err != nil {
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "attachment IDs are invalid", Err: err}
		}
		if _, ok := seen[attachment]; ok {
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "attachments must be unique"}
		}
		seen[attachment] = struct{}{}
	}
	if req.Overrides != nil {
		if apiErr := validateOptionalModel("overrides.model", req.Overrides.Model); apiErr != nil {
			return apiErr
		}
		if req.Overrides.ReasoningLevel != nil {
			if err := domain.ValidateReasoningLevel("overrides.reasoning_level", req.Overrides.ReasoningLevel); err != nil {
				return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "overrides.reasoning_level is invalid", Err: err}
			}
		}
	}
	return nil
}

func validateOptionalModel(field string, model *string) *APIError {
	if model == nil {
		return nil
	}
	length := utf8.RuneCountInString(*model)
	if length < 1 || length > 256 {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: field + " must contain between 1 and 256 characters"}
	}
	return nil
}

func (r createJobRequest) OverridesModel() *string {
	if r.Overrides == nil {
		return nil
	}
	return r.Overrides.Model
}

func (r createJobRequest) OverridesReasoning() *string {
	if r.Overrides == nil {
		return nil
	}
	return r.Overrides.ReasoningLevel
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

func runtimeConfigError(err error) *APIError {
	var launchError derbyruntime.LaunchError
	if errors.As(err, &launchError) {
		code := "incompatible_selection"
		if launchError.Code == derbyruntime.LaunchCodeBackendUnavailable || launchError.Code == derbyruntime.LaunchCodeCapabilityStale {
			code = "capability_unavailable"
		}
		return &APIError{Status: http.StatusUnprocessableEntity, Code: code, Message: "selected runtime configuration is unavailable", Err: err}
	}
	return &APIError{Status: http.StatusUnprocessableEntity, Code: "incompatible_selection", Message: "selected runtime configuration is invalid", Err: err}
}

func selectionError(err error, retryOnly bool) *APIError {
	compatErr, ok := err.(runconfig.CompatibilityError)
	if !ok {
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "incompatible_selection", Message: "selection is incompatible", Err: err}
	}
	switch compatErr.Code {
	case runconfig.CompatibilityBackendUnavailable:
		if retryOnly {
			return &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "required backend is unavailable", Err: err}
		}
		return &APIError{Status: http.StatusServiceUnavailable, Code: "backend_unavailable", Message: "required backend is unavailable", Err: err}
	case runconfig.CompatibilityCapabilitiesStale:
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "capability snapshot is stale", Err: err}
	default:
		code := "incompatible_selection"
		if retryOnly {
			code = "capability_unavailable"
		}
		return &APIError{Status: http.StatusUnprocessableEntity, Code: code, Message: "selection is incompatible", Err: err}
	}
}

func selectBackendInstance(backends store.BackendCatalog, backend runconfig.BackendAvailabilityRecord, projectID *string) (*runconfig.BackendInstanceRecord, *APIError) {
	if projectID == nil {
		return nil, nil
	}
	if backend.BackendKind != runconfig.BackendOpenCodeHTTP {
		return nil, nil
	}
	for _, instance := range backends.Instances {
		if instance.BackendKind == backend.BackendKind && instance.ProjectID == *projectID && instance.Availability == runconfig.AvailabilityAvailable {
			copy := instance
			return &copy, nil
		}
	}
	return nil, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "no compatible backend instance is available for the selected project"}
}

func compatibilityInputForSelection(capabilityRevision int, preset runconfig.RunPresetRecord, backend runconfig.BackendAvailabilityRecord, instance *runconfig.BackendInstanceRecord, projectID, agentProfile, model *string, requestedChange runconfig.RequestedChange) runconfig.CompatibilityInput {
	return runconfig.CompatibilityInput{
		SelectedBackendKind:          preset.BackendKind,
		SelectedBackendAvailability:  backend.Availability,
		RequiredCapabilityRevision:   capabilityRevision,
		ActualCapabilityRevision:     capabilityRevision,
		WorkflowKind:                 preset.WorkflowKind,
		AgentProfile:                 agentProfile,
		Model:                        model,
		ProjectID:                    projectID,
		InstanceProjectID:            instanceProjectID(instance),
		SupportsAgentProfiles:        backend.Capabilities.SupportsAgentProfiles,
		SafeInSessionModelSwitch:     backend.Capabilities.SafeInSessionModelSwitch,
		SafeInSessionReasoningSwitch: backend.Capabilities.SafeInSessionReasoningSwitch,
		AvailableProfiles:            availableProfileIDs(backend.Capabilities),
		AvailableModels:              availableModelIDs(backend.Capabilities),
		SupportedWorkflows:           backend.Capabilities.SupportedWorkflows,
		RequestedChange:              requestedChange,
		FallbackPolicy:               preset.FallbackPolicy,
	}
}

func availableProfileIDs(capability runconfig.CapabilityDescriptor) []string {
	ids := make([]string, 0, len(capability.AvailableAgentProfiles))
	for _, profile := range capability.AvailableAgentProfiles {
		if profile.Status == runconfig.ProfileStatusAvailable {
			ids = append(ids, profile.ProfileID)
		}
	}
	return ids
}

func availableModelIDs(capability runconfig.CapabilityDescriptor) []string {
	ids := make([]string, 0, len(capability.ModelChoices))
	for _, model := range capability.ModelChoices {
		ids = append(ids, model.ModelID)
	}
	return ids
}

func requireSafeConversationChange(lock conversations.Lock, kind conversations.ChangeKind) error {
	var allowed bool
	var canSafeSwitch bool
	switch kind {
	case conversations.ChangeModel:
		allowed = lock.ModelSwitchPolicy != nil
		canSafeSwitch = allowed && *lock.ModelSwitchPolicy == runconfig.SwitchPolicyAllowed
	case conversations.ChangeReasoning:
		allowed = lock.ReasoningSwitchPolicy != nil
		canSafeSwitch = allowed && *lock.ReasoningSwitchPolicy == runconfig.SwitchPolicyAllowed
	}
	if !allowed {
		return conversations.TransitionError{Code: "fork_required"}
	}
	_, err := conversations.ApplyChange(lock.State, kind, canSafeSwitch)
	return err
}

type promptRecord struct {
	Text        *string
	Attachments []attachmentSnapshot
}

func buildPromptMessage(uploadCatalog []uploads.Record, jobID, messageID, conversationID, now string, req createJobRequest) (messageRecord, []uploads.Record, *APIError) {
	attachments := make([]attachmentSnapshot, 0, len(req.Attachments))
	updatedUploads := slices.Clone(uploadCatalog)
	for _, attachmentID := range req.Attachments {
		upload, index := findUpload(updatedUploads, attachmentID)
		if index < 0 {
			return messageRecord{}, nil, &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "attachment upload was not found"}
		}
		outcome, err := uploads.ApplyTransition(upload.State, uploads.ActionClaimForJob, upload.ClaimedJobID != nil && *upload.ClaimedJobID == jobID)
		if err != nil {
			return messageRecord{}, nil, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "attachment cannot be claimed for the job", Err: err}
		}
		upload.State = outcome.ToState
		upload.ClaimedJobID = &jobID
		upload.ClaimedAt = &now
		updatedUploads[index] = upload
		attachments = append(attachments, attachmentSnapshot{UploadID: upload.UploadID, Filename: upload.Filename, MediaType: upload.MediaType, SizeBytes: upload.ByteLength})
	}
	return messageRecord{MessageID: messageID, ConversationID: conversationID, JobID: &jobID, Role: messageRoleUser, CreatedAt: now, Text: req.Prompt, Attachments: attachments}, updatedUploads, nil
}

func reattachRetryUploads(uploadCatalog []uploads.Record, attachments []attachmentSnapshot, sourceJobID, newJobID, now string) ([]uploads.Record, *APIError) {
	updated := slices.Clone(uploadCatalog)
	for _, attachment := range attachments {
		upload, index := findUpload(updated, attachment.UploadID)
		if index < 0 {
			return nil, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "retry attachment is no longer available"}
		}
		if upload.ClaimedJobID != nil && *upload.ClaimedJobID == sourceJobID {
			outcome, err := uploads.ApplyTransition(upload.State, uploads.ActionReleaseForRetry, false)
			if err != nil {
				return nil, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "attachment cannot be released for retry", Err: err}
			}
			upload.State = outcome.ToState
			upload.ClaimedJobID = nil
			upload.ClaimedAt = nil
		}
		outcome, err := uploads.ApplyTransition(upload.State, uploads.ActionClaimForJob, upload.ClaimedJobID != nil && *upload.ClaimedJobID == newJobID)
		if err != nil {
			return nil, &APIError{Status: http.StatusConflict, Code: "state_conflict", Message: "attachment cannot be reattached for retry", Err: err}
		}
		upload.State = outcome.ToState
		upload.ClaimedJobID = &newJobID
		upload.ClaimedAt = &now
		updated[index] = upload
	}
	return updated, nil
}

func (c messageCatalog) Validate() error {
	if err := c.StoreHeader.Validate(messagesSchema); err != nil {
		return err
	}
	for _, message := range c.Messages {
		if err := message.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (r messageRecord) Validate() error {
	if err := domain.ValidatePrefixedID("message_id", r.MessageID, "msg"); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("conversation_id", r.ConversationID, "conv"); err != nil {
		return err
	}
	if r.JobID != nil {
		if err := domain.ValidatePrefixedID("job_id", *r.JobID, "job"); err != nil {
			return err
		}
	}
	switch r.Role {
	case messageRoleUser, messageRoleAssistant, messageRoleStatus:
	default:
		return domain.ValidationError{Field: "role", Code: "invalid_enum", Message: string(r.Role)}
	}
	if err := domain.ValidateTimestamp("created_at", r.CreatedAt); err != nil {
		return err
	}
	for _, attachment := range r.Attachments {
		if err := attachment.Validate(); err != nil {
			return err
		}
	}
	if r.StatusCode != nil && *r.StatusCode == projectContextStatusCode {
		if r.Role != messageRoleStatus || r.JobID == nil || r.Text == nil {
			return domain.ValidationError{Field: "project_context", Code: "invalid_value", Message: "project context message is incomplete"}
		}
		if err := validateProjectContextText(*r.Text); err != nil {
			return domain.ValidationError{Field: "project_context", Code: "invalid_value", Message: err.Error()}
		}
	}
	return nil
}

func (a attachmentSnapshot) Validate() error {
	return domain.FirstError(
		domain.ValidatePrefixedID("upload_id", a.UploadID, "upl"),
		domain.ValidateFilename("filename", a.Filename),
		domain.ValidateMediaType("media_type", a.MediaType),
		domain.ValidateNonNegativeInt64("size_bytes", a.SizeBytes),
	)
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

func (s *CatalogService) writeConversationState(snapshot stateSnapshot) error {
	now := s.nowRFC3339()
	snapshot.Conversations.UpdatedAt = now
	snapshot.Work.UpdatedAt = now
	snapshot.Messages.UpdatedAt = now
	snapshot.Idempotency.UpdatedAt = now
	return s.writeCatalogTransaction(
		transactionTarget{path: s.paths.Conversations, value: snapshot.Conversations},
		transactionTarget{path: s.paths.Work, value: snapshot.Work},
		transactionTarget{path: s.paths.Messages, value: snapshot.Messages},
		transactionTarget{path: s.paths.Idempotency, value: snapshot.Idempotency},
	)
}

func (s *CatalogService) writeConversationsAndIdempotency(snapshot stateSnapshot) error {
	now := s.nowRFC3339()
	snapshot.Conversations.UpdatedAt = now
	snapshot.Idempotency.UpdatedAt = now
	return s.writeCatalogTransaction(
		transactionTarget{path: s.paths.Conversations, value: snapshot.Conversations},
		transactionTarget{path: s.paths.Idempotency, value: snapshot.Idempotency},
	)
}

func (s *CatalogService) writeWorkAndIdempotency(snapshot stateSnapshot) error {
	now := s.nowRFC3339()
	snapshot.Work.UpdatedAt = now
	snapshot.Idempotency.UpdatedAt = now
	return s.writeCatalogTransaction(
		transactionTarget{path: s.paths.Work, value: snapshot.Work},
		transactionTarget{path: s.paths.Idempotency, value: snapshot.Idempotency},
	)
}

func (s *CatalogService) writeWorkMessagesAndIdempotency(snapshot stateSnapshot) error {
	now := s.nowRFC3339()
	snapshot.Work.UpdatedAt = now
	snapshot.Messages.UpdatedAt = now
	snapshot.Idempotency.UpdatedAt = now
	return s.writeCatalogTransaction(
		transactionTarget{path: s.paths.Work, value: snapshot.Work},
		transactionTarget{path: s.paths.Messages, value: snapshot.Messages},
		transactionTarget{path: s.paths.Idempotency, value: snapshot.Idempotency},
	)
}

func (s *CatalogService) writeIdempotency(snapshot stateSnapshot) error {
	snapshot.Idempotency.UpdatedAt = s.nowRFC3339()
	return store.WriteJSONAtomic(s.paths.Idempotency, snapshot.Idempotency)
}

func findPreset(presets []runconfig.RunPresetRecord, presetID string) (runconfig.RunPresetRecord, bool) {
	for _, preset := range presets {
		if preset.PresetID == presetID {
			return preset, true
		}
	}
	return runconfig.RunPresetRecord{}, false
}

func findBackend(backends []runconfig.BackendAvailabilityRecord, kind runconfig.BackendKind) (runconfig.BackendAvailabilityRecord, bool) {
	for _, backend := range backends {
		if backend.BackendKind == kind {
			return backend, true
		}
	}
	return runconfig.BackendAvailabilityRecord{}, false
}

func capabilityForBackend(backends []runconfig.BackendAvailabilityRecord, kind runconfig.BackendKind) runconfig.CapabilityDescriptor {
	backend, _ := findBackend(backends, kind)
	return backend.Capabilities
}

func findBackendInstance(instances []runconfig.BackendInstanceRecord, id string) (runconfig.BackendInstanceRecord, bool) {
	for _, instance := range instances {
		if instance.BackendInstanceID == id {
			return instance, true
		}
	}
	return runconfig.BackendInstanceRecord{}, false
}

// findConversation resolves an active (non-deleted) conversation. Deleted
// conversations are tombstones: every route behaves as if the record is gone.
func findConversation(records []conversations.Record, conversationID string) (conversations.Record, bool) {
	for _, record := range records {
		if record.ConversationID == conversationID && record.DeletedAt == nil {
			return record, true
		}
	}
	return conversations.Record{}, false
}

func findConversationIndex(records []conversations.Record, conversationID string) (conversations.Record, int) {
	// The index variant is only used by handlers that already resolved an
	// active conversation; deleted records stay unreachable here as well.
	// Deleted records are managed exclusively by the delete handler below.
	for index, record := range records {
		if record.ConversationID == conversationID {
			return record, index
		}
	}
	return conversations.Record{}, -1
}

func findJob(records []jobs.Record, jobID string) (jobs.Record, bool) {
	for _, record := range records {
		if record.JobID == jobID {
			return record, true
		}
	}
	return jobs.Record{}, false
}

func findJobIndex(records []jobs.Record, jobID string) (jobs.Record, int) {
	for index, record := range records {
		if record.JobID == jobID {
			return record, index
		}
	}
	return jobs.Record{}, -1
}

func findMessage(records []messageRecord, messageID string) (messageRecord, bool) {
	for _, record := range records {
		if record.MessageID == messageID {
			return record, true
		}
	}
	return messageRecord{}, false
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

func latestJobForConversation(records []jobs.Record, conversationID string) (jobs.Record, bool) {
	var latest jobs.Record
	found := false
	for _, record := range records {
		if record.ConversationID != conversationID {
			continue
		}
		latest = record
		found = true
	}
	return latest, found
}

func activeJobID(records []jobs.Record, conversationID string) (string, bool) {
	for index := len(records) - 1; index >= 0; index-- {
		record := records[index]
		if record.ConversationID == conversationID && !record.State.Terminal() {
			return record.JobID, true
		}
	}
	return "", false
}

func jobState(records []jobs.Record, jobID string) jobs.State {
	for _, record := range records {
		if record.JobID == jobID {
			return record.State
		}
	}
	return ""
}

func jobsForConversation(records []jobs.Record, conversationID string) []jobs.Record {
	filtered := make([]jobs.Record, 0)
	for _, record := range records {
		if record.ConversationID == conversationID {
			filtered = append(filtered, record)
		}
	}
	return filtered
}

func filterJobsByState(records []jobs.Record, state jobs.State) []jobs.Record {
	filtered := make([]jobs.Record, 0)
	for _, record := range records {
		if record.State == state {
			filtered = append(filtered, record)
		}
	}
	return filtered
}

func messagesForConversation(records []messageRecord, conversationID string) []messageRecord {
	filtered := make([]messageRecord, 0)
	for _, record := range records {
		if record.ConversationID == conversationID {
			filtered = append(filtered, record)
		}
	}
	return filtered
}

func jobPrompt(records []messageRecord, jobID string) promptRecord {
	for _, record := range records {
		if record.JobID != nil && *record.JobID == jobID && record.Role == messageRoleUser {
			return promptRecord{Text: record.Text, Attachments: record.Attachments}
		}
	}
	return promptRecord{Attachments: []attachmentSnapshot{}}
}

func workflowStrings(values []runconfig.WorkflowKind) []string {
	items := make([]string, 0, len(values))
	for _, value := range values {
		items = append(items, string(value))
	}
	return items
}

func revisionID(prefix string, revision int) string {
	if revision < 1 {
		revision = 1
	}
	return fmt.Sprintf("%s_%08x", prefix, revision)
}

func maxConfigRevision(records []runconfig.RunPresetRecord) int {
	max := 1
	for _, record := range records {
		if record.ConfigRevision > max {
			max = record.ConfigRevision
		}
	}
	return max
}

func instanceProjectID(instance *runconfig.BackendInstanceRecord) *string {
	if instance == nil {
		return nil
	}
	return &instance.ProjectID
}

func firstNonNil[T any](values ...*T) *T {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func changedString(current, next *string) bool {
	return derefString(current) != derefString(next)
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func sameConversationSeed(left, right conversations.Record) bool {
	return left.ConversationID == right.ConversationID && left.WorkflowKind == right.WorkflowKind && left.Title == right.Title && left.PresetID == right.PresetID && left.SelectedBackendKind == right.SelectedBackendKind && derefString(left.ProjectID) == derefString(right.ProjectID) && derefString(left.SelectedAgentProfile) == derefString(right.SelectedAgentProfile) && derefString(left.SelectedModel) == derefString(right.SelectedModel) && derefString(left.SelectedReasoningLevel) == derefString(right.SelectedReasoningLevel)
}

func sameMessageSeed(left, right messageRecord) bool {
	return left.ConversationID == right.ConversationID && derefString(left.JobID) == derefString(right.JobID) && left.Role == right.Role && derefString(left.Text) == derefString(right.Text) && reflect.DeepEqual(left.Attachments, right.Attachments)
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

func LoadPresetInput(path string) (presetInput, error) {
	input, err := store.ReadJSON[presetInput](path)
	if err != nil {
		return presetInput{}, err
	}
	if input.SchemaVersion != presetInputSchema {
		return presetInput{}, fmt.Errorf("unsupported preset input schema version %q", input.SchemaVersion)
	}
	if err := input.Preset.Validate(); err != nil {
		return presetInput{}, err
	}
	return input, nil
}

func PresetTemplate() presetInput {
	return presetInput{SchemaVersion: presetInputSchema, Preset: runconfig.RunPresetRecord{PresetID: "preset_aaaaaaaaaaaaaaaa", Name: "Example preset", ConfigRevision: 1, WorkflowKind: runconfig.WorkflowChat, BackendKind: runconfig.BackendPi, Model: stringPtr("runtime-default"), ReasoningLevel: stringPtr("standard"), TimeoutSeconds: 1800, PermissionMode: "read_only", ProjectRequired: false, FallbackPolicy: runconfig.FallbackPolicyForbidden}}
}

func stringPtr(value string) *string {
	return &value
}

func SavePresetInput(path string, input presetInput) error {
	return store.WriteJSONAtomic(path, input)
}

func (s *CatalogService) AddPreset(input presetInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return err
	}
	if input.SchemaVersion != presetInputSchema {
		return fmt.Errorf("unsupported preset input schema version %q", input.SchemaVersion)
	}
	if err := input.Preset.Validate(); err != nil {
		return err
	}
	if _, exists := findPreset(snapshot.RunPresets.Presets, input.Preset.PresetID); exists {
		return fmt.Errorf("preset %s already exists", input.Preset.PresetID)
	}
	backend, ok := findBackend(snapshot.Backends.Backends, input.Preset.BackendKind)
	if !ok {
		return fmt.Errorf("backend %s not found", input.Preset.BackendKind)
	}
	if err := runconfig.ValidateCompatibility(compatibilityInputForSelection(snapshot.Backends.CapabilityRevision, input.Preset, backend, nil, nil, input.Preset.AgentProfile, input.Preset.Model, runconfig.RequestedChangeNone)); err != nil {
		return err
	}
	snapshot.RunPresets.Presets = append(snapshot.RunPresets.Presets, input.Preset)
	snapshot.RunPresets.UpdatedAt = s.nowRFC3339()
	return store.WriteJSONAtomic(s.paths.RunPresets, snapshot.RunPresets)
}

func (s *CatalogService) ListPresetInputs() ([]presetInput, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return nil, err
	}
	items := make([]presetInput, 0, len(snapshot.RunPresets.Presets))
	for _, preset := range snapshot.RunPresets.Presets {
		items = append(items, presetInput{SchemaVersion: presetInputSchema, Preset: preset})
	}
	return items, nil
}

func (s *CatalogService) ShowPresetInput(presetID string) (presetInput, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return presetInput{}, err
	}
	preset, ok := findPreset(snapshot.RunPresets.Presets, presetID)
	if !ok {
		return presetInput{}, fmt.Errorf("preset %s not found", presetID)
	}
	return presetInput{SchemaVersion: presetInputSchema, Preset: preset}, nil
}

func (s *CatalogService) RemovePreset(presetID string) (presetInput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return presetInput{}, err
	}
	for index, preset := range snapshot.RunPresets.Presets {
		if preset.PresetID != presetID {
			continue
		}
		blockers := make([]string, 0)
		for _, conversation := range snapshot.Conversations.Conversations {
			if conversation.PresetID == presetID {
				blockers = append(blockers, conversation.ConversationID)
			}
		}
		if len(blockers) > 0 {
			slices.Sort(blockers)
			return presetInput{}, fmt.Errorf("preset %s is referenced by conversations: %s", presetID, strings.Join(blockers, ", "))
		}
		removed := presetInput{SchemaVersion: presetInputSchema, Preset: preset}
		snapshot.RunPresets.Presets = append(snapshot.RunPresets.Presets[:index], snapshot.RunPresets.Presets[index+1:]...)
		snapshot.RunPresets.UpdatedAt = s.nowRFC3339()
		return removed, store.WriteJSONAtomic(s.paths.RunPresets, snapshot.RunPresets)
	}
	return presetInput{}, fmt.Errorf("preset %s not found", presetID)
}
