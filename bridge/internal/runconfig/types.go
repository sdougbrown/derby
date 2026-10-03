package runconfig

import (
	"fmt"
	"slices"

	"github.com/sdougbrown/derby/bridge/internal/domain"
)

type WorkflowKind string

const (
	WorkflowChat    WorkflowKind = "chat"
	WorkflowExplore WorkflowKind = "explore"
	WorkflowExecute WorkflowKind = "execute"
)

func (w WorkflowKind) Validate(field string) error {
	switch w {
	case WorkflowChat, WorkflowExplore, WorkflowExecute:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(w)}
	}
}

type BackendKind string

const (
	BackendPi           BackendKind = "pi"
	BackendOpenCodeHTTP BackendKind = "opencode-http"
	BackendDirect       BackendKind = "direct"
)

func (b BackendKind) Validate(field string) error {
	switch b {
	case BackendPi, BackendOpenCodeHTTP, BackendDirect:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(b)}
	}
}

type Availability string

const (
	AvailabilityAvailable   Availability = "available"
	AvailabilityUnavailable Availability = "unavailable"
)

func (a Availability) Validate(field string) error {
	switch a {
	case AvailabilityAvailable, AvailabilityUnavailable:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(a)}
	}
}

type RefreshState string

const RefreshStateFresh RefreshState = "fresh"

func (r RefreshState) Validate(field string) error {
	if r == RefreshStateFresh {
		return nil
	}
	return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(r)}
}

type SwitchPolicy string

const (
	SwitchPolicyAllowed      SwitchPolicy = "allowed"
	SwitchPolicyRequiresFork SwitchPolicy = "requires-fork"
)

func (p SwitchPolicy) Validate(field string) error {
	switch p {
	case SwitchPolicyAllowed, SwitchPolicyRequiresFork:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(p)}
	}
}

type FallbackPolicy string

const FallbackPolicyForbidden FallbackPolicy = "forbidden"

func (p FallbackPolicy) Validate(field string) error {
	if p == FallbackPolicyForbidden {
		return nil
	}
	return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(p)}
}

type ProfileStatus string

const ProfileStatusAvailable ProfileStatus = "available"

func (s ProfileStatus) Validate(field string) error {
	if s == ProfileStatusAvailable {
		return nil
	}
	return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(s)}
}

type ModelValidationState string

const (
	ModelValidationImplicitDefault ModelValidationState = "implicit-default"
	ModelValidationValidated       ModelValidationState = "validated"
)

func (s ModelValidationState) Validate(field string) error {
	switch s {
	case ModelValidationImplicitDefault, ModelValidationValidated:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(s)}
	}
}

type AgentProfileChoice struct {
	ProfileID string        `json:"profile_id"`
	Label     string        `json:"label"`
	Status    ProfileStatus `json:"status"`
}

func (c AgentProfileChoice) Validate() error {
	return domain.FirstError(
		domain.ValidatePrefixedID("profile_id", c.ProfileID, "profile"),
		c.Status.Validate("status"),
	)
}

type ModelChoice struct {
	ModelID         string               `json:"model_id"`
	Label           string               `json:"label"`
	ValidationState ModelValidationState `json:"validation_state"`
}

func (c ModelChoice) Validate() error {
	if c.ModelID == "" {
		return domain.ValidationError{Field: "model_id", Code: "invalid_value", Message: "required"}
	}
	return c.ValidationState.Validate("validation_state")
}

type CapabilityDescriptor struct {
	SessionResume                bool                 `json:"session_resume"`
	Attachments                  bool                 `json:"attachments"`
	SupportsAgentProfiles        bool                 `json:"supports_agent_profiles"`
	SafeInSessionModelSwitch     bool                 `json:"safe_in_session_model_switch"`
	SafeInSessionReasoningSwitch bool                 `json:"safe_in_session_reasoning_switch"`
	PermissionRelay              bool                 `json:"permission_relay"`
	SupportedWorkflows           []WorkflowKind       `json:"supported_workflows"`
	AvailableAgentProfiles       []AgentProfileChoice `json:"available_agent_profiles"`
	ModelChoices                 []ModelChoice        `json:"model_choices"`
}

func (d CapabilityDescriptor) Validate() error {
	for i, workflow := range d.SupportedWorkflows {
		if err := workflow.Validate(fmt.Sprintf("supported_workflows[%d]", i)); err != nil {
			return err
		}
	}
	for _, profile := range d.AvailableAgentProfiles {
		if err := profile.Validate(); err != nil {
			return err
		}
	}
	for _, model := range d.ModelChoices {
		if err := model.Validate(); err != nil {
			return err
		}
	}
	if !d.SupportsAgentProfiles && len(d.AvailableAgentProfiles) != 0 {
		return domain.ValidationError{Field: "available_agent_profiles", Code: "invalid_value", Message: "profiles advertised while supports_agent_profiles=false"}
	}
	return nil
}

func (d CapabilityDescriptor) SupportsWorkflow(workflow WorkflowKind) bool {
	return slices.Contains(d.SupportedWorkflows, workflow)
}

func (d CapabilityDescriptor) HasProfile(profile string) bool {
	if profile == "" {
		return true
	}
	for _, choice := range d.AvailableAgentProfiles {
		if choice.ProfileID == profile {
			return true
		}
	}
	return false
}

func (d CapabilityDescriptor) HasModel(model string) bool {
	if model == "" {
		return true
	}
	for _, choice := range d.ModelChoices {
		if choice.ModelID == model {
			return true
		}
	}
	return false
}

type BackendAvailabilityRecord struct {
	BackendKind  BackendKind          `json:"backend_kind"`
	Availability Availability         `json:"availability"`
	RefreshState RefreshState         `json:"refresh_state"`
	CheckedAt    string               `json:"checked_at"`
	Capabilities CapabilityDescriptor `json:"capabilities"`
}

func (r BackendAvailabilityRecord) Validate() error {
	return domain.FirstError(
		r.BackendKind.Validate("backend_kind"),
		r.Availability.Validate("availability"),
		r.RefreshState.Validate("refresh_state"),
		domain.ValidateTimestamp("checked_at", r.CheckedAt),
		r.Capabilities.Validate(),
	)
}

type BackendInstanceRecord struct {
	BackendInstanceID string       `json:"backend_instance_id"`
	BackendKind       BackendKind  `json:"backend_kind"`
	ProjectID         string       `json:"project_id"`
	ProjectRootHash   string       `json:"project_root_hash"`
	ServerURL         string       `json:"server_url"`
	LastVerifiedAt    string       `json:"last_verified_at"`
	Availability      Availability `json:"availability"`
}

func (r BackendInstanceRecord) Validate() error {
	return domain.FirstError(
		domain.ValidatePrefixedID("backend_instance_id", r.BackendInstanceID, "bki"),
		r.BackendKind.Validate("backend_kind"),
		domain.ValidateProjectID("project_id", r.ProjectID),
		domain.ValidateHex64("project_root_hash", r.ProjectRootHash),
		domain.ValidateLoopbackURL("server_url", r.ServerURL),
		domain.ValidateTimestamp("last_verified_at", r.LastVerifiedAt),
		r.Availability.Validate("availability"),
	)
}

type CapabilitySnapshot struct {
	Revision                     int            `json:"revision"`
	CheckedAt                    string         `json:"checked_at"`
	SessionResume                bool           `json:"session_resume"`
	Attachments                  bool           `json:"attachments"`
	SupportsAgentProfiles        bool           `json:"supports_agent_profiles"`
	SafeInSessionModelSwitch     bool           `json:"safe_in_session_model_switch"`
	SafeInSessionReasoningSwitch bool           `json:"safe_in_session_reasoning_switch"`
	PermissionRelay              bool           `json:"permission_relay"`
	SupportedWorkflows           []WorkflowKind `json:"supported_workflows"`
}

func (s CapabilitySnapshot) Validate() error {
	if err := domain.ValidatePositiveInt("revision", s.Revision); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("checked_at", s.CheckedAt); err != nil {
		return err
	}
	for i, workflow := range s.SupportedWorkflows {
		if err := workflow.Validate(fmt.Sprintf("supported_workflows[%d]", i)); err != nil {
			return err
		}
	}
	return nil
}

type ResolvedRunConfig struct {
	PresetID           string             `json:"preset_id"`
	BackendKind        BackendKind        `json:"backend_kind"`
	BackendInstanceID  *string            `json:"backend_instance_id"`
	AgentProfile       *string            `json:"agent_profile"`
	Model              *string            `json:"model"`
	WorkflowKind       WorkflowKind       `json:"workflow_kind"`
	ReasoningLevel     *string            `json:"reasoning_level"`
	TimeoutSeconds     int                `json:"timeout_seconds"`
	PermissionMode     string             `json:"permission_mode"`
	ProjectID          *string            `json:"project_id"`
	ProjectRootHash    *string            `json:"project_root_hash"`
	CapabilitySnapshot CapabilitySnapshot `json:"capability_snapshot"`
	ConfigRevision     int                `json:"config_revision"`
	FallbackPolicy     FallbackPolicy     `json:"fallback_policy"`
}

func (c ResolvedRunConfig) Validate() error {
	if err := domain.ValidatePrefixedID("preset_id", c.PresetID, "preset"); err != nil {
		return err
	}
	if err := c.BackendKind.Validate("backend_kind"); err != nil {
		return err
	}
	if c.BackendInstanceID != nil {
		if err := domain.ValidatePrefixedID("backend_instance_id", *c.BackendInstanceID, "bki"); err != nil {
			return err
		}
	}
	if c.AgentProfile != nil {
		if err := domain.ValidatePrefixedID("agent_profile", *c.AgentProfile, "profile"); err != nil {
			return err
		}
	}
	if err := c.WorkflowKind.Validate("workflow_kind"); err != nil {
		return err
	}
	if err := domain.ValidateReasoningLevel("reasoning_level", c.ReasoningLevel); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("timeout_seconds", c.TimeoutSeconds); err != nil {
		return err
	}
	if c.TimeoutSeconds > 3600 {
		return domain.ValidationError{Field: "timeout_seconds", Code: "invalid_value", Message: "must not exceed 3600"}
	}
	if err := domain.ValidatePermissionMode("permission_mode", c.PermissionMode); err != nil {
		return err
	}
	if c.ProjectID != nil {
		if err := domain.ValidateProjectID("project_id", *c.ProjectID); err != nil {
			return err
		}
	}
	if err := domain.ValidateOptionalHex64("project_root_hash", c.ProjectRootHash); err != nil {
		return err
	}
	if err := c.CapabilitySnapshot.Validate(); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("config_revision", c.ConfigRevision); err != nil {
		return err
	}
	if err := c.FallbackPolicy.Validate("fallback_policy"); err != nil {
		return err
	}
	if c.WorkflowKind == WorkflowExecute && c.ProjectID == nil {
		return domain.ValidationError{Field: "project_id", Code: "invalid_value", Message: "execute workflows require a project"}
	}
	return nil
}

type RunPresetRecord struct {
	PresetID        string         `json:"preset_id"`
	Name            string         `json:"name"`
	ConfigRevision  int            `json:"config_revision"`
	WorkflowKind    WorkflowKind   `json:"workflow_kind"`
	BackendKind     BackendKind    `json:"backend_kind"`
	AgentProfile    *string        `json:"agent_profile"`
	Model           *string        `json:"model"`
	ReasoningLevel  *string        `json:"reasoning_level"`
	TimeoutSeconds  int            `json:"timeout_seconds"`
	PermissionMode  string         `json:"permission_mode"`
	ProjectRequired bool           `json:"project_required"`
	FallbackPolicy  FallbackPolicy `json:"fallback_policy"`
}

func (r RunPresetRecord) Validate() error {
	if err := domain.ValidatePrefixedID("preset_id", r.PresetID, "preset"); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("config_revision", r.ConfigRevision); err != nil {
		return err
	}
	if err := r.WorkflowKind.Validate("workflow_kind"); err != nil {
		return err
	}
	if err := r.BackendKind.Validate("backend_kind"); err != nil {
		return err
	}
	if r.AgentProfile != nil {
		if err := domain.ValidatePrefixedID("agent_profile", *r.AgentProfile, "profile"); err != nil {
			return err
		}
	}
	if err := domain.ValidateReasoningLevel("reasoning_level", r.ReasoningLevel); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("timeout_seconds", r.TimeoutSeconds); err != nil {
		return err
	}
	if r.TimeoutSeconds > 3600 {
		return domain.ValidationError{Field: "timeout_seconds", Code: "invalid_value", Message: "must not exceed 3600"}
	}
	if err := domain.ValidatePermissionMode("permission_mode", r.PermissionMode); err != nil {
		return err
	}
	if err := r.FallbackPolicy.Validate("fallback_policy"); err != nil {
		return err
	}
	if r.WorkflowKind == WorkflowExecute && !r.ProjectRequired {
		return domain.ValidationError{Field: "project_required", Code: "invalid_value", Message: "execute preset must require a project"}
	}
	return nil
}

type CompatibilityErrorCode string

const (
	CompatibilityBackendUnavailable         CompatibilityErrorCode = "backend_unavailable"
	CompatibilityCapabilitiesStale          CompatibilityErrorCode = "capabilities_stale"
	CompatibilityProjectInstanceMismatch    CompatibilityErrorCode = "project_instance_mismatch"
	CompatibilityProfileUnavailable         CompatibilityErrorCode = "profile_unavailable"
	CompatibilityModelUnsupported           CompatibilityErrorCode = "model_unsupported"
	CompatibilityModelSwitchUnsupported     CompatibilityErrorCode = "model_switch_unsupported"
	CompatibilityReasoningSwitchUnsupported CompatibilityErrorCode = "reasoning_switch_unsupported"
	CompatibilityWorkflowUnsupported        CompatibilityErrorCode = "workflow_unsupported"
)

type CompatibilityError struct {
	Code           CompatibilityErrorCode
	FallbackPolicy FallbackPolicy
}

func (e CompatibilityError) Error() string {
	return fmt.Sprintf("%s (%s)", e.Code, e.FallbackPolicy)
}

type RequestedChange string

const (
	RequestedChangeNone      RequestedChange = "none"
	RequestedChangeModel     RequestedChange = "model"
	RequestedChangeReasoning RequestedChange = "reasoning"
)

func (c RequestedChange) Validate(field string) error {
	switch c {
	case RequestedChangeNone, RequestedChangeModel, RequestedChangeReasoning:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(c)}
	}
}

type CompatibilityInput struct {
	SelectedBackendKind          BackendKind
	SelectedBackendAvailability  Availability
	RequiredCapabilityRevision   int
	ActualCapabilityRevision     int
	WorkflowKind                 WorkflowKind
	AgentProfile                 *string
	Model                        *string
	ProjectID                    *string
	InstanceProjectID            *string
	SupportsAgentProfiles        bool
	SafeInSessionModelSwitch     bool
	SafeInSessionReasoningSwitch bool
	AvailableProfiles            []string
	AvailableModels              []string
	SupportedWorkflows           []WorkflowKind
	RequestedChange              RequestedChange
	FallbackPolicy               FallbackPolicy
}

func ValidateCompatibility(input CompatibilityInput) error {
	if err := input.SelectedBackendKind.Validate("selected_backend_kind"); err != nil {
		return err
	}
	if err := input.SelectedBackendAvailability.Validate("selected_backend_availability"); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("required_capability_revision", input.RequiredCapabilityRevision); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("actual_capability_revision", input.ActualCapabilityRevision); err != nil {
		return err
	}
	if err := input.WorkflowKind.Validate("workflow_kind"); err != nil {
		return err
	}
	if err := input.RequestedChange.Validate("requested_change"); err != nil {
		return err
	}
	if err := input.FallbackPolicy.Validate("fallback_policy"); err != nil {
		return err
	}
	for i, workflow := range input.SupportedWorkflows {
		if err := workflow.Validate(fmt.Sprintf("supported_workflows[%d]", i)); err != nil {
			return err
		}
	}
	if input.SelectedBackendAvailability != AvailabilityAvailable {
		return CompatibilityError{Code: CompatibilityBackendUnavailable, FallbackPolicy: input.FallbackPolicy}
	}
	if input.RequiredCapabilityRevision != input.ActualCapabilityRevision {
		return CompatibilityError{Code: CompatibilityCapabilitiesStale, FallbackPolicy: input.FallbackPolicy}
	}
	if !slices.Contains(input.SupportedWorkflows, input.WorkflowKind) {
		return CompatibilityError{Code: CompatibilityWorkflowUnsupported, FallbackPolicy: input.FallbackPolicy}
	}
	if input.ProjectID != nil && input.InstanceProjectID != nil && *input.ProjectID != *input.InstanceProjectID {
		return CompatibilityError{Code: CompatibilityProjectInstanceMismatch, FallbackPolicy: input.FallbackPolicy}
	}
	if input.AgentProfile != nil {
		if !input.SupportsAgentProfiles || !slices.Contains(input.AvailableProfiles, *input.AgentProfile) {
			return CompatibilityError{Code: CompatibilityProfileUnavailable, FallbackPolicy: input.FallbackPolicy}
		}
	}
	if input.Model != nil && !slices.Contains(input.AvailableModels, *input.Model) {
		return CompatibilityError{Code: CompatibilityModelUnsupported, FallbackPolicy: input.FallbackPolicy}
	}
	if input.RequestedChange == RequestedChangeModel && !input.SafeInSessionModelSwitch {
		return CompatibilityError{Code: CompatibilityModelSwitchUnsupported, FallbackPolicy: input.FallbackPolicy}
	}
	if input.RequestedChange == RequestedChangeReasoning && !input.SafeInSessionReasoningSwitch {
		return CompatibilityError{Code: CompatibilityReasoningSwitchUnsupported, FallbackPolicy: input.FallbackPolicy}
	}
	return nil
}
