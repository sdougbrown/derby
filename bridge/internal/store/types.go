package store

import (
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/projects"
)

const (
	VersionSchema     = "derby.version.v1"
	ProjectsSchema    = "derby.projects.v1"
	TasksSchema       = "derby.tasks.v1"
	AutomationsSchema = "derby.automations.v1"
)

type VersionStore struct {
	SchemaVersion             string `json:"schema_version"`
	DeploymentID              string `json:"deployment_id"`
	ActivationEpoch           int    `json:"activation_epoch"`
	ActivatedAt               string `json:"activated_at"`
	OwnerCredentialGeneration int    `json:"owner_credential_generation"`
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
