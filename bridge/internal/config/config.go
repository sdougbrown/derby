package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/platform"
)

const (
	SchemaVersion   = "derby.config.v1"
	DefaultBindAddr = "127.0.0.1:47821"
)

var tailnetLabelPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

type Config struct {
	SchemaVersion string           `json:"schema_version"`
	Network       NetworkConfig    `json:"network,omitempty"`
	Roots         RootsConfig      `json:"roots,omitempty"`
	Sessions      SessionsConfig   `json:"sessions,omitempty"`
	Service       *ServiceConfig   `json:"service,omitempty"`
	Avenor        AvenorConfig     `json:"avenor,omitempty"`
	Worktrees     WorktreesConfig  `json:"worktrees,omitempty"`
	Limits        LimitsConfig     `json:"limits"`
	Pagination    PaginationConfig `json:"pagination"`
	Validation    ValidationConfig `json:"validation"`
}

type NetworkConfig struct {
	BindAddr        string `json:"bind_addr,omitempty"`
	TailnetHostname string `json:"tailnet_hostname,omitempty"`
}

type RootsConfig struct {
	WorkspaceRoot string `json:"workspace_root,omitempty"`
	ConfigRoot    string `json:"config_root,omitempty"`
	StateRoot     string `json:"state_root,omitempty"`
	BackupRoot    string `json:"backup_root,omitempty"`
	CacheRoot     string `json:"cache_root,omitempty"`
	LogRoot       string `json:"log_root,omitempty"`
}

type SessionsConfig struct {
	Profile string `json:"profile,omitempty"`
}

// WorktreesConfig holds the single global worktree lifecycle block. BaseDir
// falls back to <roots.workspace_root>/_wt when empty.
type WorktreesConfig struct {
	BaseDir                  string `json:"base_dir,omitempty"`
	PostCreateHook           string `json:"post_create_hook,omitempty"`
	PostCreateTimeoutSeconds int    `json:"post_create_timeout_seconds,omitempty"`
}

type ServiceConfig struct {
	LocalSocket     string `json:"local_socket,omitempty"`
	TailnetHostname string `json:"tailnet_hostname,omitempty"`
	OwnerLogin      string `json:"owner_login,omitempty"`
	AuthKeyFile     string `json:"auth_key_file,omitempty"`
	TSNetStateDir   string `json:"tsnet_state_dir,omitempty"`
	PooSocket       string `json:"poo_socket,omitempty"`
	PooBinary       string `json:"poo_binary,omitempty"`
	PooSettings     string `json:"poo_settings,omitempty"`
}

// AvenorConfig points Derby at Avenor's local supervisor sockets, broker and
// workflow state. Defaults keep local sockets on, leave the hub off and read
// workflows from the default root, so an absent object changes nothing.
type AvenorConfig struct {
	SocketsDir          string            `json:"sockets_dir,omitempty"`
	BrokerURL           string            `json:"broker_url,omitempty"`
	ObserverTokenFile   string            `json:"observer_token_file,omitempty"`
	OperatorTokenFile   string            `json:"operator_token_file,omitempty"`
	WorkflowRoot        string            `json:"workflow_root,omitempty"`
	LaunchWrapperPolicy string            `json:"launch_wrapper_policy,omitempty"`
	SupervisorEnv       map[string]string `json:"supervisor_env,omitempty"`
}

type LimitsConfig struct {
	HTTP      HTTPLimits     `json:"http"`
	Jobs      JobLimits      `json:"jobs"`
	Uploads   UploadLimits   `json:"uploads"`
	Source    SourceLimits   `json:"source"`
	Events    EventLimits    `json:"events"`
	Artifacts ArtifactLimits `json:"artifacts"`
}

type HTTPLimits struct {
	MaxConcurrentRequests int `json:"max_concurrent_requests"`
	MaxRequestHeaderBytes int `json:"max_request_header_bytes"`
	MaxJSONBodyBytes      int `json:"max_json_body_bytes"`
	ReadTimeoutSeconds    int `json:"read_timeout_seconds"`
	WriteTimeoutSeconds   int `json:"write_timeout_seconds"`
	IdleTimeoutSeconds    int `json:"idle_timeout_seconds"`
	SSEKeepaliveSeconds   int `json:"sse_keepalive_seconds"`
}

type JobLimits struct {
	MaxConcurrentJobs    int `json:"max_concurrent_jobs"`
	MaxAttachmentsPerJob int `json:"max_attachments_per_job"`
}

type UploadLimits struct {
	MaxSingleUploadBytes      int `json:"max_single_upload_bytes"`
	UnclaimedRetentionSeconds int `json:"unclaimed_retention_seconds"`
}

type SourceLimits struct {
	MaxTextFileBytes int `json:"max_text_file_bytes"`
	MaxSearchMatches int `json:"max_search_matches"`
}

type EventLimits struct {
	MaxJournalBytes int `json:"max_journal_bytes"`
	MaxStdoutBytes  int `json:"max_stdout_bytes"`
	MaxStderrBytes  int `json:"max_stderr_bytes"`
}

type ArtifactLimits struct {
	MaxTotalBytesPerJob int `json:"max_total_bytes_per_job"`
}

type PaginationConfig struct {
	DefaultPageSize int `json:"default_page_size"`
	MaxPageSize     int `json:"max_page_size"`
}

type ValidationConfig struct {
	Auth        AuthValidation        `json:"auth"`
	GeneratedUI GeneratedUIValidation `json:"generated_ui"`
	Git         GitValidation         `json:"git"`
	Project     ProjectValidation     `json:"project"`
	Source      SourceValidation      `json:"source"`
}

type AuthValidation struct {
	MinimumTokenBits int `json:"minimum_token_bits"`
}

type GeneratedUIValidation struct {
	MaxDepth             int `json:"max_depth"`
	MaxNodes             int `json:"max_nodes"`
	MaxTextBytesPerField int `json:"max_text_bytes_per_field"`
	MaxTotalJSONBytes    int `json:"max_total_json_bytes"`
}

type GitValidation struct {
	CommitMessageMinBytes int `json:"commit_message_min_bytes"`
	CommitMessageMaxBytes int `json:"commit_message_max_bytes"`
}

type ProjectValidation struct {
	SlugPattern           string   `json:"slug_pattern"`
	ForbiddenPathSegments []string `json:"forbidden_path_segments"`
	ForbiddenPathPrefixes []string `json:"forbidden_path_prefixes"`
}

type SourceValidation struct {
	AllowUTF8EditsOnly    bool `json:"allow_utf8_edits_only"`
	RequireOriginalSHA256 bool `json:"require_original_sha256"`
}

type fileConfig struct {
	SchemaVersion *string              `json:"schema_version"`
	Network       *fileNetworkConfig   `json:"network,omitempty"`
	Roots         *fileRootsConfig     `json:"roots,omitempty"`
	Sessions      *SessionsConfig      `json:"sessions,omitempty"`
	Service       *ServiceConfig       `json:"service,omitempty"`
	Avenor        *fileAvenorConfig    `json:"avenor,omitempty"`
	Worktrees     *fileWorktreesConfig `json:"worktrees,omitempty"`
	Limits        *LimitsConfig        `json:"limits"`
	Pagination    *PaginationConfig    `json:"pagination"`
	Validation    *ValidationConfig    `json:"validation"`
}

type fileAvenorConfig struct {
	SocketsDir          *string           `json:"sockets_dir,omitempty"`
	BrokerURL           *string           `json:"broker_url,omitempty"`
	ObserverTokenFile   *string           `json:"observer_token_file,omitempty"`
	OperatorTokenFile   *string           `json:"operator_token_file,omitempty"`
	WorkflowRoot        *string           `json:"workflow_root,omitempty"`
	LaunchWrapperPolicy *string           `json:"launch_wrapper_policy,omitempty"`
	SupervisorEnv       map[string]string `json:"supervisor_env,omitempty"`
}

type fileWorktreesConfig struct {
	BaseDir                  *string `json:"base_dir,omitempty"`
	PostCreateHook           *string `json:"post_create_hook,omitempty"`
	PostCreateTimeoutSeconds *int    `json:"post_create_timeout_seconds,omitempty"`
}

type fileNetworkConfig struct {
	BindAddr        *string `json:"bind_addr,omitempty"`
	TailnetHostname *string `json:"tailnet_hostname,omitempty"`
}

type fileRootsConfig struct {
	WorkspaceRoot *string `json:"workspace_root,omitempty"`
	ConfigRoot    *string `json:"config_root,omitempty"`
	StateRoot     *string `json:"state_root,omitempty"`
	BackupRoot    *string `json:"backup_root,omitempty"`
	CacheRoot     *string `json:"cache_root,omitempty"`
	LogRoot       *string `json:"log_root,omitempty"`
}

func Default(home string) (Config, error) {
	return defaultConfig(home, os.LookupEnv)
}

func defaultConfig(home string, lookup platform.LookupEnv) (Config, error) {
	cfg := Config{
		SchemaVersion: SchemaVersion,
		Network: NetworkConfig{
			BindAddr: DefaultBindAddr,
		},
		Limits: LimitsConfig{
			HTTP: HTTPLimits{
				MaxConcurrentRequests: 64,
				MaxRequestHeaderBytes: 32768,
				MaxJSONBodyBytes:      1048576,
				ReadTimeoutSeconds:    30,
				WriteTimeoutSeconds:   30,
				IdleTimeoutSeconds:    30,
				SSEKeepaliveSeconds:   15,
			},
			Jobs: JobLimits{
				MaxConcurrentJobs:    2,
				MaxAttachmentsPerJob: 10,
			},
			Uploads: UploadLimits{
				MaxSingleUploadBytes:      26214400,
				UnclaimedRetentionSeconds: 86400,
			},
			Source: SourceLimits{
				MaxTextFileBytes: 1048576,
				MaxSearchMatches: 200,
			},
			Events: EventLimits{
				MaxJournalBytes: 20971520,
				MaxStdoutBytes:  5242880,
				MaxStderrBytes:  5242880,
			},
			Artifacts: ArtifactLimits{
				MaxTotalBytesPerJob: 52428800,
			},
		},
		Worktrees: WorktreesConfig{
			PostCreateTimeoutSeconds: 60,
		},
		Pagination: PaginationConfig{
			DefaultPageSize: 50,
			MaxPageSize:     100,
		},
		Validation: ValidationConfig{
			Auth: AuthValidation{MinimumTokenBits: 256},
			GeneratedUI: GeneratedUIValidation{
				MaxDepth:             8,
				MaxNodes:             100,
				MaxTextBytesPerField: 8192,
				MaxTotalJSONBytes:    65536,
			},
			Git: GitValidation{
				CommitMessageMinBytes: 1,
				CommitMessageMaxBytes: 4096,
			},
			Project: ProjectValidation{
				SlugPattern:           "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$",
				ForbiddenPathSegments: []string{".git", "..", ".", "node_modules", "dist", "build", "vendor", "Pods", "DerivedData", ".build", ".gradle", ".ssh", ".aws", ".env", ".npmrc", ".pypirc", ".netrc"},
				ForbiddenPathPrefixes: []string{".env."},
			},
			Source: SourceValidation{
				AllowUTF8EditsOnly:    true,
				RequireOriginalSHA256: true,
			},
		},
	}
	if strings.TrimSpace(home) == "" {
		return cfg, nil
	}
	roots, err := platform.ResolveDefaultRoots(home)
	if err != nil {
		return Config{}, err
	}
	cfg.Roots = RootsConfig{
		WorkspaceRoot: roots.Workspace,
		ConfigRoot:    roots.Config,
		StateRoot:     roots.State,
		BackupRoot:    roots.Backups,
		CacheRoot:     roots.Cache,
		LogRoot:       roots.Log,
	}
	cfg.Avenor = defaultAvenorConfig(home, lookup)
	return cfg, nil
}

// defaultAvenorConfig mirrors Avenor's own defaults: local supervisor sockets
// under ~/.avenor, no hub, and workflows under $XDG_STATE_HOME when it is an
// absolute path, else ~/.avenor/workflows.
func defaultAvenorConfig(home string, lookup platform.LookupEnv) AvenorConfig {
	cfg := AvenorConfig{
		SocketsDir:   filepath.Join(home, ".avenor", "sockets"),
		WorkflowRoot: filepath.Join(home, ".avenor", "workflows"),
	}
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if state := strings.TrimSpace(lookupValue(lookup, "XDG_STATE_HOME")); filepath.IsAbs(state) {
		cfg.WorkflowRoot = filepath.Join(state, "avenor", "workflows")
	}
	return cfg
}

func lookupValue(lookup platform.LookupEnv, key string) string {
	value, _ := lookup(key)
	return value
}

func Load(path, home string, lookup platform.LookupEnv) (Config, error) {
	return load(path, home, lookup, false)
}

// LoadLocal loads config for the local desktop daemon, defaulting roots to the
// ~/.derby-v2 layout unless the config file or DERBY_*_ROOT env vars set them.
func LoadLocal(path, home string, lookup platform.LookupEnv) (Config, error) {
	return load(path, home, lookup, true)
}

// LocalConfigPath returns the first existing local desktop config file:
// $XDG_CONFIG_HOME/derby/config.json, else local-service.json in the same
// directory. An empty string means neither exists.
func LocalConfigPath(home string, lookup platform.LookupEnv) string {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	var dir string
	if xdg, ok := lookup("XDG_CONFIG_HOME"); ok && filepath.IsAbs(strings.TrimSpace(xdg)) {
		dir = filepath.Join(filepath.Clean(strings.TrimSpace(xdg)), "derby")
	} else if cleaned := filepath.Clean(strings.TrimSpace(home)); filepath.IsAbs(cleaned) {
		dir = filepath.Join(cleaned, ".config", "derby")
	} else {
		return ""
	}
	for _, name := range []string{"config.json", "local-service.json"} {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

func load(path, home string, lookup platform.LookupEnv, local bool) (Config, error) {
	cfg, err := defaultConfig(home, lookup)
	if err != nil {
		return Config{}, err
	}
	if strings.TrimSpace(home) != "" {
		var roots platform.Roots
		if local {
			roots, err = platform.ResolveLocalRoots(home, lookup)
		} else {
			roots, err = platform.ResolveRoots(home, lookup)
		}
		if err != nil {
			return Config{}, err
		}
		cfg.Roots = RootsConfig{
			WorkspaceRoot: roots.Workspace,
			ConfigRoot:    roots.Config,
			StateRoot:     roots.State,
			BackupRoot:    roots.Backups,
			CacheRoot:     roots.Cache,
			LogRoot:       roots.Log,
		}
	}
	if path != "" {
		content, err := os.ReadFile(path)
		if err != nil {
			return Config{}, err
		}
		decoded, err := decodeFileConfig(content)
		if err != nil {
			return Config{}, err
		}
		cfg = mergeFileConfig(cfg, decoded)
	}
	if err := ApplyEnv(&cfg, lookup); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func ApplyEnv(cfg *Config, lookup platform.LookupEnv) error {
	if cfg == nil {
		return fmt.Errorf("config is required")
	}
	if lookup == nil {
		lookup = os.LookupEnv
	}
	applyStringEnv(lookup, "DERBY_BIND_ADDR", &cfg.Network.BindAddr)
	applyStringEnv(lookup, "DERBY_TAILNET_HOSTNAME", &cfg.Network.TailnetHostname)
	applyStringEnv(lookup, "DERBY_WORKSPACE_ROOT", &cfg.Roots.WorkspaceRoot)
	applyStringEnv(lookup, "DERBY_CONFIG_ROOT", &cfg.Roots.ConfigRoot)
	applyStringEnv(lookup, "DERBY_STATE_ROOT", &cfg.Roots.StateRoot)
	applyStringEnv(lookup, "DERBY_BACKUP_ROOT", &cfg.Roots.BackupRoot)
	applyStringEnv(lookup, "DERBY_CACHE_ROOT", &cfg.Roots.CacheRoot)
	applyStringEnv(lookup, "DERBY_LOG_ROOT", &cfg.Roots.LogRoot)

	for _, item := range []struct {
		key string
		dst *int
	}{
		{"DERBY_LIMIT_CONCURRENT_HTTP_REQUESTS", &cfg.Limits.HTTP.MaxConcurrentRequests},
		{"DERBY_LIMIT_REQUEST_HEADER_BYTES", &cfg.Limits.HTTP.MaxRequestHeaderBytes},
		{"DERBY_LIMIT_JSON_BODY_BYTES", &cfg.Limits.HTTP.MaxJSONBodyBytes},
		{"DERBY_TIMEOUT_READ_SECONDS", &cfg.Limits.HTTP.ReadTimeoutSeconds},
		{"DERBY_TIMEOUT_WRITE_SECONDS", &cfg.Limits.HTTP.WriteTimeoutSeconds},
		{"DERBY_TIMEOUT_IDLE_SECONDS", &cfg.Limits.HTTP.IdleTimeoutSeconds},
		{"DERBY_SSE_KEEPALIVE_SECONDS", &cfg.Limits.HTTP.SSEKeepaliveSeconds},
		{"DERBY_LIMIT_CONCURRENT_JOBS", &cfg.Limits.Jobs.MaxConcurrentJobs},
		{"DERBY_LIMIT_ATTACHMENTS_PER_JOB", &cfg.Limits.Jobs.MaxAttachmentsPerJob},
		{"DERBY_LIMIT_SINGLE_UPLOAD_BYTES", &cfg.Limits.Uploads.MaxSingleUploadBytes},
		{"DERBY_LIMIT_UNCLAIMED_UPLOAD_RETENTION_SECONDS", &cfg.Limits.Uploads.UnclaimedRetentionSeconds},
		{"DERBY_LIMIT_TEXT_FILE_BYTES", &cfg.Limits.Source.MaxTextFileBytes},
		{"DERBY_LIMIT_SOURCE_SEARCH_MATCHES", &cfg.Limits.Source.MaxSearchMatches},
		{"DERBY_LIMIT_EVENT_JOURNAL_BYTES", &cfg.Limits.Events.MaxJournalBytes},
		{"DERBY_LIMIT_STDOUT_BYTES", &cfg.Limits.Events.MaxStdoutBytes},
		{"DERBY_LIMIT_STDERR_BYTES", &cfg.Limits.Events.MaxStderrBytes},
		{"DERBY_LIMIT_ARTIFACT_BYTES_PER_JOB", &cfg.Limits.Artifacts.MaxTotalBytesPerJob},
		{"DERBY_PAGINATION_DEFAULT_PAGE_SIZE", &cfg.Pagination.DefaultPageSize},
		{"DERBY_PAGINATION_MAX_PAGE_SIZE", &cfg.Pagination.MaxPageSize},
		{"DERBY_UI_MAX_DEPTH", &cfg.Validation.GeneratedUI.MaxDepth},
		{"DERBY_UI_MAX_NODES", &cfg.Validation.GeneratedUI.MaxNodes},
		{"DERBY_UI_MAX_TEXT_BYTES", &cfg.Validation.GeneratedUI.MaxTextBytesPerField},
		{"DERBY_UI_MAX_TOTAL_JSON_BYTES", &cfg.Validation.GeneratedUI.MaxTotalJSONBytes},
		{"DERBY_AUTH_MINIMUM_TOKEN_BITS", &cfg.Validation.Auth.MinimumTokenBits},
		{"DERBY_GIT_COMMIT_MESSAGE_MIN_BYTES", &cfg.Validation.Git.CommitMessageMinBytes},
		{"DERBY_GIT_COMMIT_MESSAGE_MAX_BYTES", &cfg.Validation.Git.CommitMessageMaxBytes},
	} {
		if err := applyIntEnv(lookup, item.key, item.dst); err != nil {
			return err
		}
	}
	return nil
}

func (c Config) Validate() error {
	if err := domain.ValidateSchemaVersion("schema_version", c.SchemaVersion, SchemaVersion); err != nil {
		return err
	}
	if c.Service != nil {
		if err := c.Service.Validate(); err != nil {
			return err
		}
	}
	if err := c.Avenor.Validate(); err != nil {
		return err
	}
	if err := validateBindAddr(c.Network.BindAddr); err != nil {
		return err
	}
	if c.Network.TailnetHostname != "" && !validTailnetHostname(c.Network.TailnetHostname) {
		return domain.ValidationError{Field: "network.tailnet_hostname", Code: "invalid_value", Message: c.Network.TailnetHostname}
	}
	for field, value := range map[string]string{
		"worktrees.base_dir":         c.Worktrees.BaseDir,
		"worktrees.post_create_hook": c.Worktrees.PostCreateHook,
		"roots.workspace_root":       c.Roots.WorkspaceRoot,
		"roots.config_root":          c.Roots.ConfigRoot,
		"roots.state_root":           c.Roots.StateRoot,
		"roots.backup_root":          c.Roots.BackupRoot,
		"roots.cache_root":           c.Roots.CacheRoot,
		"roots.log_root":             c.Roots.LogRoot,
	} {
		if value == "" {
			continue
		}
		if err := domain.ValidateAbsolutePath(field, value); err != nil {
			return err
		}
	}
	if err := validateRange("worktrees.post_create_timeout_seconds", c.Worktrees.PostCreateTimeoutSeconds, 5, 600); err != nil {
		return err
	}
	for _, check := range []struct {
		field string
		value int
		min   int
		max   int
	}{
		{"limits.http.max_concurrent_requests", c.Limits.HTTP.MaxConcurrentRequests, 1, 1024},
		{"limits.http.max_request_header_bytes", c.Limits.HTTP.MaxRequestHeaderBytes, 1024, 1048576},
		{"limits.http.max_json_body_bytes", c.Limits.HTTP.MaxJSONBodyBytes, 1024, 16777216},
		{"limits.http.read_timeout_seconds", c.Limits.HTTP.ReadTimeoutSeconds, 1, 300},
		{"limits.http.write_timeout_seconds", c.Limits.HTTP.WriteTimeoutSeconds, 1, 300},
		{"limits.http.idle_timeout_seconds", c.Limits.HTTP.IdleTimeoutSeconds, 1, 300},
		{"limits.http.sse_keepalive_seconds", c.Limits.HTTP.SSEKeepaliveSeconds, 5, 60},
		{"limits.jobs.max_concurrent_jobs", c.Limits.Jobs.MaxConcurrentJobs, 1, 64},
		{"limits.jobs.max_attachments_per_job", c.Limits.Jobs.MaxAttachmentsPerJob, 0, 100},
		{"limits.uploads.max_single_upload_bytes", c.Limits.Uploads.MaxSingleUploadBytes, 1024, 1073741824},
		{"limits.uploads.unclaimed_retention_seconds", c.Limits.Uploads.UnclaimedRetentionSeconds, 60, 604800},
		{"limits.source.max_text_file_bytes", c.Limits.Source.MaxTextFileBytes, 1024, 16777216},
		{"limits.source.max_search_matches", c.Limits.Source.MaxSearchMatches, 1, 5000},
		{"limits.events.max_journal_bytes", c.Limits.Events.MaxJournalBytes, 5242880, 268435456},
		{"limits.events.max_stdout_bytes", c.Limits.Events.MaxStdoutBytes, 1024, 268435456},
		{"limits.events.max_stderr_bytes", c.Limits.Events.MaxStderrBytes, 1024, 268435456},
		{"limits.artifacts.max_total_bytes_per_job", c.Limits.Artifacts.MaxTotalBytesPerJob, 1024, 1073741824},
		{"pagination.default_page_size", c.Pagination.DefaultPageSize, 1, 100},
		{"pagination.max_page_size", c.Pagination.MaxPageSize, 1, 500},
		{"validation.auth.minimum_token_bits", c.Validation.Auth.MinimumTokenBits, 256, 4096},
		{"validation.generated_ui.max_depth", c.Validation.GeneratedUI.MaxDepth, 1, 32},
		{"validation.generated_ui.max_nodes", c.Validation.GeneratedUI.MaxNodes, 1, 1000},
		{"validation.generated_ui.max_text_bytes_per_field", c.Validation.GeneratedUI.MaxTextBytesPerField, 1, 65536},
		{"validation.generated_ui.max_total_json_bytes", c.Validation.GeneratedUI.MaxTotalJSONBytes, 1024, 1048576},
		{"validation.git.commit_message_min_bytes", c.Validation.Git.CommitMessageMinBytes, 1, 4096},
		{"validation.git.commit_message_max_bytes", c.Validation.Git.CommitMessageMaxBytes, 1, 4096},
	} {
		if err := validateRange(check.field, check.value, check.min, check.max); err != nil {
			return err
		}
	}
	if c.Pagination.DefaultPageSize > c.Pagination.MaxPageSize {
		return domain.ValidationError{Field: "pagination.default_page_size", Code: "invalid_value", Message: "must be <= pagination.max_page_size"}
	}
	if c.Validation.Git.CommitMessageMinBytes > c.Validation.Git.CommitMessageMaxBytes {
		return domain.ValidationError{Field: "validation.git.commit_message_min_bytes", Code: "invalid_value", Message: "must be <= validation.git.commit_message_max_bytes"}
	}
	if c.Validation.Project.SlugPattern != "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$" {
		return domain.ValidationError{Field: "validation.project.slug_pattern", Code: "invalid_value", Message: c.Validation.Project.SlugPattern}
	}
	if len(c.Validation.Project.ForbiddenPathSegments) < 16 {
		return domain.ValidationError{Field: "validation.project.forbidden_path_segments", Code: "invalid_value", Message: "must contain at least 16 items"}
	}
	if len(c.Validation.Project.ForbiddenPathPrefixes) < 1 {
		return domain.ValidationError{Field: "validation.project.forbidden_path_prefixes", Code: "invalid_value", Message: "must contain at least 1 item"}
	}
	if !c.Validation.Source.AllowUTF8EditsOnly {
		return domain.ValidationError{Field: "validation.source.allow_utf8_edits_only", Code: "invalid_value", Message: "must be true"}
	}
	if !c.Validation.Source.RequireOriginalSHA256 {
		return domain.ValidationError{Field: "validation.source.require_original_sha256", Code: "invalid_value", Message: "must be true"}
	}
	return nil
}

func decodeFileConfig(content []byte) (fileConfig, error) {
	var cfg fileConfig
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return fileConfig{}, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return fileConfig{}, fmt.Errorf("config file must contain a single JSON value")
		}
		return fileConfig{}, err
	}
	if cfg.SchemaVersion == nil {
		return fileConfig{}, fmt.Errorf("config file must include schema_version")
	}
	return cfg, nil
}

func mergeFileConfig(base Config, overlay fileConfig) Config {
	if overlay.SchemaVersion != nil {
		base.SchemaVersion = *overlay.SchemaVersion
	}
	if overlay.Network != nil {
		if overlay.Network.BindAddr != nil {
			base.Network.BindAddr = *overlay.Network.BindAddr
		}
		if overlay.Network.TailnetHostname != nil {
			base.Network.TailnetHostname = *overlay.Network.TailnetHostname
		}
	}
	if overlay.Roots != nil {
		if overlay.Roots.WorkspaceRoot != nil {
			base.Roots.WorkspaceRoot = *overlay.Roots.WorkspaceRoot
		}
		if overlay.Roots.ConfigRoot != nil {
			base.Roots.ConfigRoot = *overlay.Roots.ConfigRoot
		}
		if overlay.Roots.StateRoot != nil {
			base.Roots.StateRoot = *overlay.Roots.StateRoot
		}
		if overlay.Roots.BackupRoot != nil {
			base.Roots.BackupRoot = *overlay.Roots.BackupRoot
		}
		if overlay.Roots.CacheRoot != nil {
			base.Roots.CacheRoot = *overlay.Roots.CacheRoot
		}
		if overlay.Roots.LogRoot != nil {
			base.Roots.LogRoot = *overlay.Roots.LogRoot
		}
	}
	if overlay.Sessions != nil {
		base.Sessions = *overlay.Sessions
	}
	if overlay.Service != nil {
		base.Service = overlay.Service
	}
	if overlay.Worktrees != nil {
		if overlay.Worktrees.BaseDir != nil {
			base.Worktrees.BaseDir = *overlay.Worktrees.BaseDir
		}
		if overlay.Worktrees.PostCreateHook != nil {
			base.Worktrees.PostCreateHook = *overlay.Worktrees.PostCreateHook
		}
		if overlay.Worktrees.PostCreateTimeoutSeconds != nil {
			base.Worktrees.PostCreateTimeoutSeconds = *overlay.Worktrees.PostCreateTimeoutSeconds
		}
	}
	if overlay.Avenor != nil {
		if overlay.Avenor.SocketsDir != nil {
			base.Avenor.SocketsDir = *overlay.Avenor.SocketsDir
		}
		if overlay.Avenor.BrokerURL != nil {
			base.Avenor.BrokerURL = *overlay.Avenor.BrokerURL
		}
		if overlay.Avenor.ObserverTokenFile != nil {
			base.Avenor.ObserverTokenFile = *overlay.Avenor.ObserverTokenFile
		}
		if overlay.Avenor.OperatorTokenFile != nil {
			base.Avenor.OperatorTokenFile = *overlay.Avenor.OperatorTokenFile
		}
		if overlay.Avenor.WorkflowRoot != nil {
			base.Avenor.WorkflowRoot = *overlay.Avenor.WorkflowRoot
		}
		if overlay.Avenor.LaunchWrapperPolicy != nil {
			base.Avenor.LaunchWrapperPolicy = *overlay.Avenor.LaunchWrapperPolicy
		}
		if overlay.Avenor.SupervisorEnv != nil {
			base.Avenor.SupervisorEnv = make(map[string]string, len(overlay.Avenor.SupervisorEnv))
			for name, value := range overlay.Avenor.SupervisorEnv {
				base.Avenor.SupervisorEnv[name] = value
			}
		}
	}
	if overlay.Limits != nil {
		base.Limits = *overlay.Limits
	}
	if overlay.Pagination != nil {
		base.Pagination = *overlay.Pagination
	}
	if overlay.Validation != nil {
		base.Validation = *overlay.Validation
	}
	return base
}

func applyStringEnv(lookup platform.LookupEnv, key string, dst *string) {
	if value, ok := lookup(key); ok && strings.TrimSpace(value) != "" {
		*dst = strings.TrimSpace(value)
	}
}

func applyIntEnv(lookup platform.LookupEnv, key string, dst *int) error {
	value, ok := lookup(key)
	if !ok || strings.TrimSpace(value) == "" {
		return nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	*dst = parsed
	return nil
}

func validateBindAddr(value string) error {
	if strings.TrimSpace(value) == "" {
		return domain.ValidationError{Field: "network.bind_addr", Code: "invalid_value", Message: "bind_addr is required"}
	}
	addrPort, err := netip.ParseAddrPort(value)
	if err != nil {
		return domain.ValidationError{Field: "network.bind_addr", Code: "invalid_value", Message: value}
	}
	if !addrPort.Addr().Is4() || addrPort.Addr().String() != "127.0.0.1" || addrPort.Port() != 47821 {
		return domain.ValidationError{Field: "network.bind_addr", Code: "invalid_value", Message: fmt.Sprintf("bind_addr must remain %s", DefaultBindAddr)}
	}
	return nil
}

func validTailnetHostname(value string) bool {
	if len(value) == 0 || len(value) > 253 {
		return false
	}
	parts := strings.Split(value, ".")
	if len(parts) < 2 {
		return false
	}
	for index, part := range parts {
		if !tailnetLabelPattern.MatchString(part) {
			return false
		}
		if index == len(parts)-1 {
			if len(part) < 2 || len(part) > 63 {
				return false
			}
			for _, ch := range part {
				if ch < 'a' || ch > 'z' {
					return false
				}
			}
		}
	}
	return true
}

func validateRange(field string, value, min, max int) error {
	if value < min || value > max {
		return domain.ValidationError{Field: field, Code: "invalid_value", Message: fmt.Sprintf("must be within [%d,%d]", min, max)}
	}
	return nil
}
