package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/approvals"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const ProjectStatusInputSchema = "derby.project-status-input.v1"
const LedgerAppendInputSchema = "derby.ledger-append-input.v1"
const TaskInputSchema = "derby.task-input.v1"

type ProjectStatusInput struct {
	SchemaVersion string   `json:"schema_version"`
	State         string   `json:"state"`
	Priority      string   `json:"priority"`
	Focus         *string  `json:"focus,omitempty"`
	NextActions   []string `json:"next_actions,omitempty"`
	Risks         []string `json:"risks,omitempty"`
	Blockers      []string `json:"blockers,omitempty"`
	UpdatedAt     string   `json:"updated_at"`
}

type LedgerAppendInput struct {
	SchemaVersion string   `json:"schema_version"`
	OccurredAt    string   `json:"occurred_at"`
	Objective     string   `json:"objective"`
	Changes       []string `json:"changes,omitempty"`
	Decisions     []string `json:"decisions,omitempty"`
	Verification  []string `json:"verification,omitempty"`
	Commits       []string `json:"commits,omitempty"`
	Artifacts     []string `json:"artifacts,omitempty"`
	Blockers      []string `json:"blockers,omitempty"`
	NextAction    string   `json:"next_action,omitempty"`
}

type TaskInput struct {
	SchemaVersion string                `json:"schema_version"`
	TaskID        string                `json:"task_id"`
	ProjectID     string                `json:"project_id"`
	Title         string                `json:"title"`
	State         projects.TaskState    `json:"state"`
	Priority      projects.TaskPriority `json:"priority"`
	CreatedAt     string                `json:"created_at"`
	UpdatedAt     string                `json:"updated_at"`
}

func ProjectStatusTemplate() ProjectStatusInput {
	return ProjectStatusInput{SchemaVersion: ProjectStatusInputSchema, State: "active", Priority: "medium", NextActions: []string{}, Risks: []string{}, Blockers: []string{}, UpdatedAt: "2026-07-12T22:00:00Z"}
}
func LedgerAppendTemplate() LedgerAppendInput {
	return LedgerAppendInput{SchemaVersion: LedgerAppendInputSchema, OccurredAt: "2026-07-12T22:00:00Z", Objective: "Describe the objective", Changes: []string{}, Decisions: []string{}, Verification: []string{}, Commits: []string{}, Artifacts: []string{}, Blockers: []string{}}
}
func TaskTemplate() TaskInput {
	return TaskInput{SchemaVersion: TaskInputSchema, TaskID: "task_20260712aa01bb01", ProjectID: "demo-app", Title: "Describe the task", State: projects.TaskStateOpen, Priority: projects.TaskPriorityMedium, CreatedAt: "2026-07-12T22:00:00Z", UpdatedAt: "2026-07-12T22:00:00Z"}
}

func (s *CatalogService) RegisterProject(projectID, rootPath, name string) (projects.ProjectRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := domain.ValidateProjectID("project_id", projectID); err != nil {
		return projects.ProjectRecord{}, err
	}
	if projectID != strings.ToLower(projectID) {
		return projects.ProjectRecord{}, fmt.Errorf("project slug must be lowercase")
	}
	if name == "" {
		name = projectID
	}
	if strings.TrimSpace(name) == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 128 {
		return projects.ProjectRecord{}, fmt.Errorf("project name must contain 1 to 128 characters")
	}
	canonical, err := ledger.CanonicalRoot(rootPath)
	if err != nil {
		return projects.ProjectRecord{}, err
	}
	if workspace := strings.TrimSpace(s.config.Roots.WorkspaceRoot); workspace != "" {
		canonicalWorkspace, workspaceErr := ledger.CanonicalRoot(workspace)
		if workspaceErr != nil {
			return projects.ProjectRecord{}, fmt.Errorf("canonicalize workspace root: %w", workspaceErr)
		}
		if !pathWithin(canonicalWorkspace, canonical) {
			return projects.ProjectRecord{}, fmt.Errorf("project root is outside workspace root")
		}
	}
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return projects.ProjectRecord{}, err
	}
	for _, existing := range snapshot.Projects.Projects {
		if strings.EqualFold(existing.ProjectID, projectID) {
			return projects.ProjectRecord{}, fmt.Errorf("project slug already registered")
		}
		if existing.RootPath == canonical {
			return projects.ProjectRecord{}, fmt.Errorf("project root already registered")
		}
	}
	now := s.nowRFC3339()
	record := projects.ProjectRecord{ProjectID: projectID, Name: name, RootPath: canonical, RootHash: ledger.RootHash(canonical), CreatedAt: now, UpdatedAt: now}
	if err := record.Validate(); err != nil {
		return projects.ProjectRecord{}, err
	}
	projectLedger, _ := ledger.New(s.config.Roots.StateRoot, projectID, ledger.Options{Now: s.now})
	initialized := false
	if _, err := os.Lstat(projectLedger.Path()); os.IsNotExist(err) {
		if err := ledger.ValidateAll(s.config.Roots.StateRoot, snapshot.Projects, snapshot.Tasks, snapshot.Automations); err != nil {
			return projects.ProjectRecord{}, err
		}
		if err := projectLedger.Initialize(ledger.Status{ProjectID: projectID, State: "active", Priority: "medium", SourcePath: canonical, NextActions: []string{}, Risks: []string{}, Blockers: []string{}, UpdatedAt: now}, record.RootHash); err != nil {
			return projects.ProjectRecord{}, err
		}
		initialized = true
	} else if err != nil {
		return projects.ProjectRecord{}, err
	} else {
		if err := projectLedger.EnsureRegistrationAudit(record.RootPath, record.RootHash); err != nil {
			return projects.ProjectRecord{}, fmt.Errorf("existing project ledger does not match registration: %w", err)
		}
		status, statusErr := projectLedger.Status()
		if statusErr != nil || status.ProjectID != record.ProjectID || status.SourcePath != record.RootPath || ledger.RootHash(status.SourcePath) != record.RootHash {
			return projects.ProjectRecord{}, fmt.Errorf("existing project ledger does not match registration")
		}
		anticipated := snapshot.Projects
		anticipated.Projects = append(append([]projects.ProjectRecord(nil), anticipated.Projects...), record)
		if err := ledger.ValidateAll(s.config.Roots.StateRoot, anticipated, snapshot.Tasks, snapshot.Automations); err != nil {
			return projects.ProjectRecord{}, err
		}
	}
	snapshot.Projects.Projects = append(snapshot.Projects.Projects, record)
	snapshot.Projects.UpdatedAt = now
	for index := range snapshot.Backends.Instances {
		if snapshot.Backends.Instances[index].ProjectID == projectID {
			snapshot.Backends.Instances[index].ProjectRootHash = record.RootHash
		}
	}
	snapshot.Backends.UpdatedAt = now
	if err := s.writeProjectTransaction(snapshot.Backends, transactionTarget{path: s.paths.Projects, value: snapshot.Projects}); err != nil {
		var cleanupErr error
		if initialized {
			_, cleanupErr = projectLedger.RemoveAssociation(record.RootPath)
		}
		return projects.ProjectRecord{}, errors.Join(err, cleanupErr)
	}
	return record, nil
}

func (s *CatalogService) ValidateProjectState() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return err
	}
	return validateProjectSnapshot(s.config.Roots.StateRoot, snapshot)
}

func validateProjectSnapshot(stateRoot string, snapshot stateSnapshot) error {
	if err := ledger.ValidateAll(stateRoot, snapshot.Projects, snapshot.Tasks, snapshot.Automations); err != nil {
		return err
	}
	if len(snapshot.Projects.Projects) == 0 {
		return nil
	}
	registered := make(map[string]projects.ProjectRecord, len(snapshot.Projects.Projects))
	for _, project := range snapshot.Projects.Projects {
		registered[project.ProjectID] = project
	}
	for _, instance := range snapshot.Backends.Instances {
		if project, ok := registered[instance.ProjectID]; ok && instance.ProjectRootHash != project.RootHash {
			return fmt.Errorf("backend instance %s has invalid project binding", instance.BackendInstanceID)
		}
	}
	return nil
}

func (s *CatalogService) RegisteredProjects() ([]projects.ProjectRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return nil, err
	}
	result := append([]projects.ProjectRecord(nil), snapshot.Projects.Projects...)
	sort.Slice(result, func(i, j int) bool { return result[i].ProjectID < result[j].ProjectID })
	return result, nil
}

func (s *CatalogService) RemoveRegisteredProject(projectID string) (projects.ProjectRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := domain.ValidateProjectID("project_id", projectID); err != nil {
		return projects.ProjectRecord{}, err
	}
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return projects.ProjectRecord{}, err
	}
	project, found := projectByID(snapshot.Projects.Projects, projectID)
	if !found {
		projectLedger, ledgerErr := ledger.New(s.config.Roots.StateRoot, projectID, ledger.Options{Now: s.now})
		if ledgerErr != nil {
			return projects.ProjectRecord{}, ledgerErr
		}
		status, statusErr := projectLedger.Status()
		if statusErr != nil {
			return projects.ProjectRecord{}, fmt.Errorf("project not found")
		}
		project = projects.ProjectRecord{ProjectID: projectID, Name: projectID, RootPath: status.SourcePath, RootHash: ledger.RootHash(status.SourcePath), CreatedAt: status.UpdatedAt, UpdatedAt: status.UpdatedAt}
		anticipated := snapshot.Projects
		anticipated.Projects = append(append([]projects.ProjectRecord(nil), anticipated.Projects...), project)
		if validateErr := ledger.ValidateAll(s.config.Roots.StateRoot, anticipated, snapshot.Tasks, snapshot.Automations); validateErr != nil {
			return projects.ProjectRecord{}, validateErr
		}
		_, removeErr := projectLedger.RemoveAssociation(status.SourcePath)
		return project, removeErr
	}
	if err := ledger.ValidateAll(s.config.Roots.StateRoot, snapshot.Projects, snapshot.Tasks, snapshot.Automations); err != nil {
		return projects.ProjectRecord{}, err
	}
	for _, approval := range snapshot.Approvals.Approvals {
		if approval.ProjectID == projectID && (approval.State == approvals.StateRequested || approval.State == approvals.StateApproved) {
			return projects.ProjectRecord{}, fmt.Errorf("project has active approval %s", approval.ApprovalID)
		}
	}
	for _, job := range snapshot.Work.Jobs {
		if job.ResolvedRunConfig.ProjectID != nil && *job.ResolvedRunConfig.ProjectID == projectID && !job.State.Terminal() {
			return projects.ProjectRecord{}, fmt.Errorf("project has active job %s", job.JobID)
		}
	}
	oldProjects, oldTasks, oldAutomations, oldBackends := snapshot.Projects, snapshot.Tasks, snapshot.Automations, snapshot.Backends
	idx := projectIndex(snapshot.Projects.Projects, projectID)
	projectsNext := make([]projects.ProjectRecord, 0, len(snapshot.Projects.Projects)-1)
	projectsNext = append(projectsNext, snapshot.Projects.Projects[:idx]...)
	projectsNext = append(projectsNext, snapshot.Projects.Projects[idx+1:]...)
	tasksNext := make([]projects.TaskRecord, 0, len(snapshot.Tasks.Tasks))
	for _, task := range snapshot.Tasks.Tasks {
		if task.ProjectID != projectID {
			tasksNext = append(tasksNext, task)
		}
	}
	snapshot.Tasks.Tasks = tasksNext
	automationsNext := make([]projects.AutomationRecord, 0, len(snapshot.Automations.Automations))
	for _, automation := range snapshot.Automations.Automations {
		if automation.ProjectID != projectID {
			automationsNext = append(automationsNext, automation)
		}
	}
	snapshot.Automations.Automations = automationsNext
	instancesNext := make([]runconfig.BackendInstanceRecord, 0, len(snapshot.Backends.Instances))
	for _, instance := range snapshot.Backends.Instances {
		if instance.ProjectID != projectID {
			instancesNext = append(instancesNext, instance)
		}
	}
	snapshot.Backends.Instances = instancesNext
	now := s.nowRFC3339()
	snapshot.Projects.Projects = projectsNext
	snapshot.Projects.UpdatedAt = now
	snapshot.Tasks.UpdatedAt = now
	snapshot.Automations.UpdatedAt = now
	snapshot.Backends.UpdatedAt = now
	if err := s.writeProjectTransaction(snapshot.Backends, transactionTarget{path: s.paths.Projects, value: snapshot.Projects}, transactionTarget{path: s.paths.Tasks, value: snapshot.Tasks}, transactionTarget{path: s.paths.Automations, value: snapshot.Automations}); err != nil {
		return projects.ProjectRecord{}, err
	}
	projectLedger, _ := ledger.New(s.config.Roots.StateRoot, projectID, ledger.Options{Now: s.now})
	tombstone, removeErr := projectLedger.RemoveAssociation(project.RootPath)
	if removeErr != nil {
		var restoreErr error
		if tombstone != "" {
			restoreErr = os.Rename(tombstone, projectLedger.Path())
			if restoreErr == nil {
				restoreErr = errors.Join(platform.SyncDir(filepath.Dir(tombstone)), platform.SyncDir(filepath.Dir(projectLedger.Path())))
			}
			if restoreErr != nil {
				return projects.ProjectRecord{}, errors.Join(removeErr, restoreErr)
			}
		}
		rollbackErr := s.writeProjectTransaction(oldBackends, transactionTarget{path: s.paths.Projects, value: oldProjects}, transactionTarget{path: s.paths.Tasks, value: oldTasks}, transactionTarget{path: s.paths.Automations, value: oldAutomations})
		return projects.ProjectRecord{}, errors.Join(removeErr, rollbackErr)
	}
	return project, nil
}

func (s *CatalogService) writeProjectTransaction(backends store.BackendCatalog, targets ...transactionTarget) error {
	if !s.v2 {
		targets = append(targets, transactionTarget{path: s.paths.Backends, value: backends})
	}
	return s.writeCatalogTransaction(targets...)
}

func projectIndex(records []projects.ProjectRecord, id string) int {
	for i, record := range records {
		if record.ProjectID == id {
			return i
		}
	}
	return -1
}
func pathWithin(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))
}

func (s *CatalogService) SetProjectStatus(projectID string, input ProjectStatusInput) (ledger.Status, error) {
	if input.SchemaVersion != ProjectStatusInputSchema {
		return ledger.Status{}, fmt.Errorf("unsupported status input schema")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return ledger.Status{}, err
	}
	project, ok := projectByID(snapshot.Projects.Projects, projectID)
	if !ok {
		return ledger.Status{}, fmt.Errorf("project not found")
	}
	status := ledger.Status{ProjectID: projectID, State: input.State, Priority: input.Priority, SourcePath: project.RootPath, Focus: input.Focus, NextActions: input.NextActions, Risks: input.Risks, Blockers: input.Blockers, UpdatedAt: input.UpdatedAt}
	projectLedger, _ := ledger.New(s.config.Roots.StateRoot, projectID, ledger.Options{Now: s.now})
	return status, projectLedger.UpdateStatus(status)
}

func (s *CatalogService) AppendProjectLedger(projectID string, input LedgerAppendInput) (ledger.Entry, error) {
	if input.SchemaVersion != LedgerAppendInputSchema {
		return ledger.Entry{}, fmt.Errorf("unsupported ledger input schema")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return ledger.Entry{}, err
	}
	if _, ok := projectByID(snapshot.Projects.Projects, projectID); !ok {
		return ledger.Entry{}, fmt.Errorf("project not found")
	}
	entry := ledger.Entry{ProjectID: projectID, OccurredAt: input.OccurredAt, Objective: input.Objective, Changes: input.Changes, Decisions: input.Decisions, Verification: input.Verification, Commits: input.Commits, Artifacts: input.Artifacts, Blockers: input.Blockers, NextAction: input.NextAction}
	projectLedger, _ := ledger.New(s.config.Roots.StateRoot, projectID, ledger.Options{Now: s.now})
	return entry, projectLedger.Append(entry)
}

func (s *CatalogService) ReindexProjectLedger(projectID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return err
	}
	if _, ok := projectByID(snapshot.Projects.Projects, projectID); !ok {
		return fmt.Errorf("project not found")
	}
	projectLedger, _ := ledger.New(s.config.Roots.StateRoot, projectID, ledger.Options{Now: s.now})
	if err := projectLedger.Reindex(); err != nil {
		return err
	}
	return ledger.ValidateAll(s.config.Roots.StateRoot, snapshot.Projects, snapshot.Tasks, snapshot.Automations)
}

func (s *CatalogService) PutTask(input TaskInput) (projects.TaskRecord, error) {
	if input.SchemaVersion != TaskInputSchema {
		return projects.TaskRecord{}, fmt.Errorf("unsupported task input schema")
	}
	record := projects.TaskRecord{TaskID: input.TaskID, ProjectID: input.ProjectID, Title: input.Title, State: input.State, Priority: input.Priority, CreatedAt: input.CreatedAt, UpdatedAt: input.UpdatedAt}
	if err := record.Validate(); err != nil {
		return record, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return record, err
	}
	if _, ok := projectByID(snapshot.Projects.Projects, record.ProjectID); !ok {
		return record, fmt.Errorf("project not found")
	}
	found := false
	for i, existing := range snapshot.Tasks.Tasks {
		if existing.TaskID == record.TaskID {
			if existing.ProjectID != record.ProjectID {
				return record, fmt.Errorf("task project is immutable")
			}
			record.CreatedAt = existing.CreatedAt
			snapshot.Tasks.Tasks[i] = record
			found = true
			break
		}
	}
	if !found {
		snapshot.Tasks.Tasks = append(snapshot.Tasks.Tasks, record)
	}
	snapshot.Tasks.UpdatedAt = s.nowRFC3339()
	return record, s.writeCatalogTransaction(transactionTarget{path: s.paths.Tasks, value: snapshot.Tasks})
}

func (s *CatalogService) RemoveTask(taskID string) (projects.TaskRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return projects.TaskRecord{}, err
	}
	for i, task := range snapshot.Tasks.Tasks {
		if task.TaskID == taskID {
			snapshot.Tasks.Tasks = append(snapshot.Tasks.Tasks[:i], snapshot.Tasks.Tasks[i+1:]...)
			snapshot.Tasks.UpdatedAt = s.nowRFC3339()
			return task, s.writeCatalogTransaction(transactionTarget{path: s.paths.Tasks, value: snapshot.Tasks})
		}
	}
	return projects.TaskRecord{}, fmt.Errorf("task not found")
}
func (s *CatalogService) Tasks() ([]projects.TaskRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return nil, err
	}
	result := append([]projects.TaskRecord(nil), snapshot.Tasks.Tasks...)
	sort.Slice(result, func(i, j int) bool { return result[i].TaskID < result[j].TaskID })
	return result, nil
}

func LoadProjectStatusInput(path string) (ProjectStatusInput, error) {
	return loadBoundedAdminJSON[ProjectStatusInput](path)
}
func LoadLedgerAppendInput(path string) (LedgerAppendInput, error) {
	return loadBoundedAdminJSON[LedgerAppendInput](path)
}
func LoadTaskInput(path string) (TaskInput, error) { return loadBoundedAdminJSON[TaskInput](path) }
func loadBoundedAdminJSON[T any](path string) (T, error) {
	var zero T
	before, err := os.Lstat(path)
	if err != nil {
		return zero, err
	}
	if before.Mode()&os.ModeSymlink != 0 || !before.Mode().IsRegular() || before.Size() > 1<<20 {
		return zero, fmt.Errorf("input file is unsafe")
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return zero, err
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil {
		return zero, err
	}
	if !os.SameFile(before, after) || !after.Mode().IsRegular() || after.Size() > 1<<20 {
		return zero, fmt.Errorf("input file identity changed")
	}
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return zero, err
	}
	if len(data) > 1<<20 {
		return zero, fmt.Errorf("input file is too large")
	}
	dec := jsonNewDecoder(data)
	if err := dec(&zero); err != nil {
		return zero, err
	}
	return zero, nil
}

func jsonNewDecoder(data []byte) func(any) error {
	return func(dst any) error {
		decoder := json.NewDecoder(strings.NewReader(string(data)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(dst); err != nil {
			return err
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			return fmt.Errorf("input must contain one JSON value")
		}
		return nil
	}
}
