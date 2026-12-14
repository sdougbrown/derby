package store

import (
	"errors"

	"github.com/sdougbrown/derby/bridge/internal/approvals"
	"github.com/sdougbrown/derby/bridge/internal/conversations"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

const (
	VersionSchema       = "derby.version.v1"
	BackendsSchema      = "derby.backends.v1"
	RunPresetsSchema    = "derby.run-presets.v1"
	ConversationsSchema = "derby.conversations.v1"
	WorkSchema          = "derby.work.v1"
	ProjectsSchema      = "derby.projects.v1"
	TasksSchema         = "derby.tasks.v1"
	AutomationsSchema   = "derby.automations.v1"
	ApprovalsSchema     = "derby.approvals.v1"
)

type VersionStore struct {
	SchemaVersion             string `json:"schema_version"`
	DeploymentID              string `json:"deployment_id"`
	ActivationEpoch           int    `json:"activation_epoch"`
	ActivatedAt               string `json:"activated_at"`
	OwnerCredentialGeneration int    `json:"owner_credential_generation"`
}

func (s VersionStore) Validate() error {
	return s.validate(VersionSchema)
}

func (s VersionStore) validate(schema string) error {
	return domain.FirstError(
		domain.ValidateSchemaVersion("schema_version", s.SchemaVersion, schema),
		domain.ValidatePrefixedID("deployment_id", s.DeploymentID, "dep"),
		domain.ValidateEpoch("activation_epoch", s.ActivationEpoch),
		domain.ValidateTimestamp("activated_at", s.ActivatedAt),
		domain.ValidatePositiveInt("owner_credential_generation", s.OwnerCredentialGeneration),
	)
}

type BackendCatalog struct {
	domain.StoreHeader
	CapabilityRevision int                                   `json:"capability_revision"`
	Backends           []runconfig.BackendAvailabilityRecord `json:"backends"`
	Instances          []runconfig.BackendInstanceRecord     `json:"instances"`
}

func (c BackendCatalog) Validate() error {
	if err := c.StoreHeader.Validate(BackendsSchema); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("capability_revision", c.CapabilityRevision); err != nil {
		return err
	}
	for _, backend := range c.Backends {
		if err := backend.Validate(); err != nil {
			return err
		}
	}
	for _, instance := range c.Instances {
		if err := instance.Validate(); err != nil {
			return err
		}
	}
	return nil
}

type RunPresetCatalog struct {
	domain.StoreHeader
	Presets []runconfig.RunPresetRecord `json:"presets"`
}

func (c RunPresetCatalog) Validate() error {
	if err := c.StoreHeader.Validate(RunPresetsSchema); err != nil {
		return err
	}
	for _, preset := range c.Presets {
		if err := preset.Validate(); err != nil {
			return err
		}
	}
	return nil
}

type ConversationCatalog struct {
	domain.StoreHeader
	Conversations []conversations.Record `json:"conversations"`
}

func (c ConversationCatalog) Validate() error {
	if err := c.StoreHeader.Validate(ConversationsSchema); err != nil {
		return err
	}
	for _, conversation := range c.Conversations {
		if err := conversation.Validate(); err != nil {
			return err
		}
	}
	return nil
}

type WorkCatalog struct {
	domain.StoreHeader
	Jobs    []jobs.Record    `json:"jobs"`
	Uploads []uploads.Record `json:"uploads"`
}

func (c WorkCatalog) Validate() error {
	if err := c.StoreHeader.Validate(WorkSchema); err != nil {
		return err
	}
	for _, job := range c.Jobs {
		if err := job.Validate(); err != nil {
			return err
		}
	}
	for _, upload := range c.Uploads {
		if upload.Retention != nil {
			return errors.New("upload retention is only available on v2 roots")
		}
		if err := upload.Validate(); err != nil {
			return err
		}
	}
	return nil
}

type ProjectCatalog struct {
	domain.StoreHeader
	Projects []projects.ProjectRecord `json:"projects"`
}

func (c ProjectCatalog) Validate() error {
	if err := c.StoreHeader.Validate(ProjectsSchema); err != nil {
		return err
	}
	for _, project := range c.Projects {
		if err := project.Validate(); err != nil {
			return err
		}
	}
	return nil
}

type TaskCatalog struct {
	domain.StoreHeader
	Tasks []projects.TaskRecord `json:"tasks"`
}

func (c TaskCatalog) Validate() error {
	if err := c.StoreHeader.Validate(TasksSchema); err != nil {
		return err
	}
	for _, task := range c.Tasks {
		if err := task.Validate(); err != nil {
			return err
		}
	}
	return nil
}

type AutomationCatalog struct {
	domain.StoreHeader
	Automations []projects.AutomationRecord `json:"automations"`
}

func (c AutomationCatalog) Validate() error {
	if err := c.StoreHeader.Validate(AutomationsSchema); err != nil {
		return err
	}
	for _, automation := range c.Automations {
		if err := automation.Validate(); err != nil {
			return err
		}
	}
	return nil
}

type ApprovalCatalog struct {
	domain.StoreHeader
	OwnerCredentialGeneration int                `json:"owner_credential_generation"`
	Approvals                 []approvals.Record `json:"approvals"`
}

func (c ApprovalCatalog) Validate() error {
	if err := c.StoreHeader.Validate(ApprovalsSchema); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("owner_credential_generation", c.OwnerCredentialGeneration); err != nil {
		return err
	}
	for _, approval := range c.Approvals {
		if err := approval.Validate(); err != nil {
			return err
		}
	}
	return nil
}
