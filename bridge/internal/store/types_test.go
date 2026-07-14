package store

import (
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	"github.com/sdougbrown/derby/bridge/internal/testutil"
)

type compatibilityFixture struct {
	SchemaVersion string              `json:"schema_version"`
	Cases         []compatibilityCase `json:"cases"`
}

type compatibilityCase struct {
	Name                         string                    `json:"name"`
	SelectedBackendKind          runconfig.BackendKind     `json:"selected_backend_kind"`
	SelectedBackendAvailability  runconfig.Availability    `json:"selected_backend_availability"`
	RequiredCapabilityRevision   int                       `json:"required_capability_revision"`
	ActualCapabilityRevision     int                       `json:"actual_capability_revision"`
	WorkflowKind                 runconfig.WorkflowKind    `json:"workflow_kind"`
	AgentProfile                 *string                   `json:"agent_profile"`
	Model                        *string                   `json:"model"`
	ProjectID                    *string                   `json:"project_id"`
	InstanceProjectID            *string                   `json:"instance_project_id"`
	SupportsAgentProfiles        bool                      `json:"supports_agent_profiles"`
	SafeInSessionModelSwitch     bool                      `json:"safe_in_session_model_switch"`
	SafeInSessionReasoningSwitch bool                      `json:"safe_in_session_reasoning_switch"`
	AvailableProfiles            []string                  `json:"available_profiles"`
	AvailableModels              []string                  `json:"available_models"`
	SupportedWorkflows           []runconfig.WorkflowKind  `json:"supported_workflows"`
	RequestedChange              runconfig.RequestedChange `json:"requested_change"`
	FallbackPolicy               runconfig.FallbackPolicy  `json:"fallback_policy"`
	Expected                     compatibilityExpectation  `json:"expected"`
}

type compatibilityExpectation struct {
	Kind           string                           `json:"kind"`
	Code           runconfig.CompatibilityErrorCode `json:"code"`
	FallbackPolicy runconfig.FallbackPolicy         `json:"fallback_policy"`
}

func TestStoreFixturesValidate(t *testing.T) {
	if got := testutil.LoadJSON[VersionStore](t, "contracts/fixtures/stores/v1/version.valid.json"); got.Validate() != nil {
		t.Fatalf("version fixture invalid: %v", got.Validate())
	}
	if got := testutil.LoadJSON[BackendCatalog](t, "contracts/fixtures/stores/v1/backends.valid.json"); got.Validate() != nil {
		t.Fatalf("backend fixture invalid: %v", got.Validate())
	}
	if got := testutil.LoadJSON[RunPresetCatalog](t, "contracts/fixtures/stores/v1/run-presets.valid.json"); got.Validate() != nil {
		t.Fatalf("preset fixture invalid: %v", got.Validate())
	}
	if got := testutil.LoadJSON[ConversationCatalog](t, "contracts/fixtures/stores/v1/conversations.valid.json"); got.Validate() != nil {
		t.Fatalf("conversation fixture invalid: %v", got.Validate())
	}
	if got := testutil.LoadJSON[WorkCatalog](t, "contracts/fixtures/stores/v1/work.valid.json"); got.Validate() != nil {
		t.Fatalf("work fixture invalid: %v", got.Validate())
	}
	if got := testutil.LoadJSON[ProjectCatalog](t, "contracts/fixtures/stores/v1/projects.valid.json"); got.Validate() != nil {
		t.Fatalf("projects fixture invalid: %v", got.Validate())
	}
	if got := testutil.LoadJSON[TaskCatalog](t, "contracts/fixtures/stores/v1/tasks.valid.json"); got.Validate() != nil {
		t.Fatalf("tasks fixture invalid: %v", got.Validate())
	}
	if got := testutil.LoadJSON[AutomationCatalog](t, "contracts/fixtures/stores/v1/automations.valid.json"); got.Validate() != nil {
		t.Fatalf("automations fixture invalid: %v", got.Validate())
	}
	if got := testutil.LoadJSON[ApprovalCatalog](t, "contracts/fixtures/stores/v1/approvals.valid.json"); got.Validate() != nil {
		t.Fatalf("approval fixture invalid: %v", got.Validate())
	}
}

func TestStoreFixturesRefuseUnsupportedSchemasAndEnums(t *testing.T) {
	if got := testutil.LoadJSON[VersionStore](t, "contracts/fixtures/stores/v1/version.refuse-unsupported-schema.json"); errorCode(got.Validate()) != "unsupported_schema_version" {
		t.Fatalf("expected unsupported schema error, got %v", got.Validate())
	}
	if got := testutil.LoadJSON[ConversationCatalog](t, "contracts/fixtures/stores/v1/conversations.refuse-unknown-lock-state.json"); errorCode(got.Validate()) != "invalid_enum" {
		t.Fatalf("expected invalid enum error, got %v", got.Validate())
	}
	if got := testutil.LoadJSON[ConversationCatalog](t, "contracts/fixtures/stores/v1/conversations.refuse-lock-selection-mismatch.json"); errorCode(got.Validate()) != "invalid_value" {
		t.Fatalf("expected lock selection mismatch error, got %v", got.Validate())
	}
	if got := testutil.LoadJSON[WorkCatalog](t, "contracts/fixtures/stores/v1/work.refuse-invalid-fallback-policy.json"); errorCode(got.Validate()) != "invalid_enum" {
		t.Fatalf("expected invalid enum error, got %v", got.Validate())
	}
	if got := testutil.LoadJSON[WorkCatalog](t, "contracts/fixtures/stores/v1/work.refuse-ownerless-claim.json"); errorCode(got.Validate()) != "invalid_value" {
		t.Fatalf("expected ownerless claim error, got %v", got.Validate())
	}
	if got := testutil.LoadJSON[WorkCatalog](t, "contracts/fixtures/stores/v1/work.refuse-oversized-upload.json"); errorCode(got.Validate()) != "invalid_value" {
		t.Fatalf("expected oversized upload error, got %v", got.Validate())
	}
	if got := testutil.LoadJSON[ProjectCatalog](t, "contracts/fixtures/stores/v1/projects.refuse-relative-root.json"); errorCode(got.Validate()) != "invalid_value" {
		t.Fatalf("expected invalid_value error, got %v", got.Validate())
	}
	if got := testutil.LoadJSON[ProjectCatalog](t, "contracts/fixtures/stores/v1/projects.refuse-noncanonical-root.json"); errorCode(got.Validate()) != "invalid_value" {
		t.Fatalf("expected noncanonical root error, got %v", got.Validate())
	}
	if got := testutil.LoadJSON[TaskCatalog](t, "contracts/fixtures/stores/v1/tasks.refuse-invalid-state.json"); errorCode(got.Validate()) != "invalid_enum" {
		t.Fatalf("expected invalid enum error, got %v", got.Validate())
	}
	if got := testutil.LoadJSON[AutomationCatalog](t, "contracts/fixtures/stores/v1/automations.refuse-invalid-mode.json"); errorCode(got.Validate()) != "invalid_enum" {
		t.Fatalf("expected invalid enum error, got %v", got.Validate())
	}
}

func TestCompatibilityFixtures(t *testing.T) {
	fixture := testutil.LoadJSON[compatibilityFixture](t, "contracts/fixtures/stores/v1/compatibility-cases.json")
	if fixture.SchemaVersion != "derby.compatibility-fixture.v1" {
		t.Fatalf("unexpected compatibility fixture version: %s", fixture.SchemaVersion)
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			err := runconfig.ValidateCompatibility(runconfig.CompatibilityInput{
				SelectedBackendKind:          tc.SelectedBackendKind,
				SelectedBackendAvailability:  tc.SelectedBackendAvailability,
				RequiredCapabilityRevision:   tc.RequiredCapabilityRevision,
				ActualCapabilityRevision:     tc.ActualCapabilityRevision,
				WorkflowKind:                 tc.WorkflowKind,
				AgentProfile:                 tc.AgentProfile,
				Model:                        tc.Model,
				ProjectID:                    tc.ProjectID,
				InstanceProjectID:            tc.InstanceProjectID,
				SupportsAgentProfiles:        tc.SupportsAgentProfiles,
				SafeInSessionModelSwitch:     tc.SafeInSessionModelSwitch,
				SafeInSessionReasoningSwitch: tc.SafeInSessionReasoningSwitch,
				AvailableProfiles:            tc.AvailableProfiles,
				AvailableModels:              tc.AvailableModels,
				SupportedWorkflows:           tc.SupportedWorkflows,
				RequestedChange:              tc.RequestedChange,
				FallbackPolicy:               tc.FallbackPolicy,
			})
			if tc.Expected.Kind == "valid" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			compatErr, ok := err.(runconfig.CompatibilityError)
			if !ok {
				t.Fatalf("unexpected error type: %T (%v)", err, err)
			}
			if compatErr.Code != tc.Expected.Code {
				t.Fatalf("code = %s, want %s", compatErr.Code, tc.Expected.Code)
			}
			if compatErr.FallbackPolicy != tc.Expected.FallbackPolicy {
				t.Fatalf("fallback policy = %s, want %s", compatErr.FallbackPolicy, tc.Expected.FallbackPolicy)
			}
		})
	}
}

func errorCode(err error) string {
	if err == nil {
		return ""
	}
	if validationErr, ok := err.(domain.ValidationError); ok {
		return validationErr.Code
	}
	return err.Error()
}
