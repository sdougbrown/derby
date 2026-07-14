package projects

import (
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/domain"
)

type TaskState string

const (
	TaskStateOpen       TaskState = "open"
	TaskStateInProgress TaskState = "in_progress"
	TaskStateBlocked    TaskState = "blocked"
	TaskStateDone       TaskState = "done"
)

func (s TaskState) Validate(field string) error {
	switch s {
	case TaskStateOpen, TaskStateInProgress, TaskStateBlocked, TaskStateDone:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(s)}
	}
}

type TaskPriority string

const (
	TaskPriorityLow    TaskPriority = "low"
	TaskPriorityMedium TaskPriority = "medium"
	TaskPriorityHigh   TaskPriority = "high"
)

func (p TaskPriority) Validate(field string) error {
	switch p {
	case TaskPriorityLow, TaskPriorityMedium, TaskPriorityHigh:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(p)}
	}
}

type AutomationMode string

const (
	AutomationModeEnabled  AutomationMode = "enabled"
	AutomationModeDisabled AutomationMode = "disabled"
	AutomationModePaused   AutomationMode = "paused"
)

func (m AutomationMode) Validate(field string) error {
	switch m {
	case AutomationModeEnabled, AutomationModeDisabled, AutomationModePaused:
		return nil
	default:
		return domain.ValidationError{Field: field, Code: "invalid_enum", Message: string(m)}
	}
}

type ProjectRecord struct {
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	RootPath  string `json:"root_path"`
	RootHash  string `json:"root_hash"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func (r ProjectRecord) Validate() error {
	if err := domain.ValidateProjectID("project_id", r.ProjectID); err != nil {
		return err
	}
	if !utf8.ValidString(r.Name) || utf8.RuneCountInString(r.Name) < 1 || utf8.RuneCountInString(r.Name) > 128 {
		return domain.ValidationError{Field: "name", Code: "invalid_value", Message: "must contain 1 to 128 characters"}
	}
	if err := domain.ValidateAbsolutePath("root_path", r.RootPath); err != nil {
		return err
	}
	if err := domain.ValidateHex64("root_hash", r.RootHash); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("created_at", r.CreatedAt); err != nil {
		return err
	}
	return domain.ValidateTimestamp("updated_at", r.UpdatedAt)
}

type TaskRecord struct {
	TaskID    string       `json:"task_id"`
	ProjectID string       `json:"project_id"`
	Title     string       `json:"title"`
	State     TaskState    `json:"state"`
	Priority  TaskPriority `json:"priority"`
	CreatedAt string       `json:"created_at"`
	UpdatedAt string       `json:"updated_at"`
}

func (r TaskRecord) Validate() error {
	if err := domain.ValidatePrefixedID("task_id", r.TaskID, "task"); err != nil {
		return err
	}
	if err := domain.ValidateProjectID("project_id", r.ProjectID); err != nil {
		return err
	}
	if !utf8.ValidString(r.Title) || utf8.RuneCountInString(r.Title) < 1 || utf8.RuneCountInString(r.Title) > 256 {
		return domain.ValidationError{Field: "title", Code: "invalid_value", Message: "must contain 1 to 256 characters"}
	}
	if err := r.State.Validate("state"); err != nil {
		return err
	}
	if err := r.Priority.Validate("priority"); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("created_at", r.CreatedAt); err != nil {
		return err
	}
	return domain.ValidateTimestamp("updated_at", r.UpdatedAt)
}

type AutomationRecord struct {
	AutomationID string         `json:"automation_id"`
	ProjectID    string         `json:"project_id"`
	Name         string         `json:"name"`
	Mode         AutomationMode `json:"mode"`
	CreatedAt    string         `json:"created_at"`
	UpdatedAt    string         `json:"updated_at"`
}

func (r AutomationRecord) Validate() error {
	if err := domain.ValidatePrefixedID("automation_id", r.AutomationID, "auto"); err != nil {
		return err
	}
	if err := domain.ValidateProjectID("project_id", r.ProjectID); err != nil {
		return err
	}
	if !utf8.ValidString(r.Name) || utf8.RuneCountInString(r.Name) < 1 || utf8.RuneCountInString(r.Name) > 128 {
		return domain.ValidationError{Field: "name", Code: "invalid_value", Message: "must contain 1 to 128 characters"}
	}
	if err := r.Mode.Validate("mode"); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("created_at", r.CreatedAt); err != nil {
		return err
	}
	return domain.ValidateTimestamp("updated_at", r.UpdatedAt)
}
