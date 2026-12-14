package api

import (
	"context"
	"net/http"
	"os"
	"sort"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projects"
)

type projectView struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	SourcePathDisplay string `json:"source_path_display"`
	StatusSummary     string `json:"status_summary,omitempty"`
	GitHeadSHA        string `json:"git_head_sha,omitempty"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

type projectStatusView struct {
	ProjectID         string   `json:"project_id"`
	State             string   `json:"state"`
	Priority          string   `json:"priority"`
	SourcePathDisplay string   `json:"source_path_display"`
	Focus             *string  `json:"focus,omitempty"`
	NextActions       []string `json:"next_actions,omitempty"`
	Risks             []string `json:"risks,omitempty"`
	Blockers          []string `json:"blockers,omitempty"`
	UpdatedAt         string   `json:"updated_at"`
}

type ledgerEntryRefView struct {
	Date      string `json:"date"`
	UpdatedAt string `json:"updated_at"`
	Objective string `json:"objective,omitempty"`
}

type ledgerEntryView struct {
	ProjectID string `json:"project_id"`
	Date      string `json:"date"`
	Markdown  string `json:"markdown"`
	UpdatedAt string `json:"updated_at"`
}

type projectTaskView struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Priority  string `json:"priority,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type automationView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Mode   string `json:"mode"`
	Status string `json:"status,omitempty"`
}

func (s *CatalogService) handleListProjects(w http.ResponseWriter, r *http.Request) {
	data, err := s.ListProjects(r.Context(), s.httpPage(r))
	writeRead(w, r, data, err)
}

func (s *CatalogService) ListProjects(ctx context.Context, page PageQuery) (listView[projectView], *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return listView[projectView]{}, apiErr
	}
	pageSize, start, apiErr := page.parse()
	if apiErr != nil {
		return listView[projectView]{}, apiErr
	}
	items := make([]projectView, 0, len(snapshot.Projects.Projects))
	for _, project := range snapshot.Projects.Projects {
		items = append(items, mapProject(project))
	}
	items, next := slicePage(items, start, pageSize)
	return listView[projectView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}}, nil
}

func (s *CatalogService) handleGetProject(w http.ResponseWriter, r *http.Request) {
	data, err := s.Project(r.Context(), r.PathValue("projectId"))
	writeRead(w, r, data, err)
}

func (s *CatalogService) Project(ctx context.Context, id string) (projectView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return projectView{}, apiErr
	}
	project, ok := projectByID(snapshot.Projects.Projects, id)
	if !ok {
		return projectView{}, notFoundError("project not found")
	}
	view := mapProject(project)
	projectLedger, err := ledger.New(s.config.Roots.StateRoot, project.ProjectID)
	if err != nil {
		return projectView{}, serviceUnavailableError(err)
	}
	status, err := projectLedger.Status()
	if err != nil {
		return projectView{}, serviceUnavailableError(err)
	}
	if status.Focus != nil {
		view.StatusSummary = *status.Focus
	}
	if !registeredRoot(project) {
		return projectView{}, serviceUnavailableError(ledger.ErrUnsafe)
	}
	gitState, err := snapshotGitState(ctx, project.RootPath, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes)
	if err != nil {
		return projectView{}, serviceUnavailableError(err)
	}
	view.GitHeadSHA = gitState.HeadSHA
	return view, nil
}

func (s *CatalogService) handleGetProjectStatus(w http.ResponseWriter, r *http.Request) {
	data, err := s.ProjectStatus(r.Context(), r.PathValue("projectId"))
	writeRead(w, r, struct {
		projectStatusView
		HideDisplay string `json:"source_path_display,omitempty"`
		SourcePath  string `json:"source_path"`
	}{projectStatusView: data, SourcePath: data.SourcePathDisplay}, err)
}

func (s *CatalogService) ProjectStatus(ctx context.Context, id string) (projectStatusView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return projectStatusView{}, apiErr
	}
	project, ok := projectByID(snapshot.Projects.Projects, id)
	if !ok {
		return projectStatusView{}, notFoundError("project not found")
	}
	projectLedger, err := ledger.New(s.config.Roots.StateRoot, project.ProjectID)
	if err != nil {
		return projectStatusView{}, serviceUnavailableError(err)
	}
	status, err := projectLedger.Status()
	if err != nil {
		return projectStatusView{}, serviceUnavailableError(err)
	}
	return mapProjectStatus(status), nil
}

func (s *CatalogService) handleListProjectLedgerEntries(w http.ResponseWriter, r *http.Request) {
	data, err := s.ListProjectLedger(r.Context(), r.PathValue("projectId"), s.httpPage(r))
	writeRead(w, r, data, err)
}

func (s *CatalogService) ListProjectLedger(ctx context.Context, id string, page PageQuery) (listView[ledgerEntryRefView], *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return listView[ledgerEntryRefView]{}, apiErr
	}
	project, ok := projectByID(snapshot.Projects.Projects, id)
	if !ok {
		return listView[ledgerEntryRefView]{}, notFoundError("project not found")
	}
	pageSize, start, apiErr := page.parse()
	if apiErr != nil {
		return listView[ledgerEntryRefView]{}, apiErr
	}
	projectLedger, err := ledger.New(s.config.Roots.StateRoot, project.ProjectID)
	if err != nil {
		return listView[ledgerEntryRefView]{}, serviceUnavailableError(err)
	}
	refs, err := projectLedger.List()
	if err != nil {
		return listView[ledgerEntryRefView]{}, serviceUnavailableError(err)
	}
	items := make([]ledgerEntryRefView, 0, len(refs))
	for _, ref := range refs {
		items = append(items, ledgerEntryRefView{Date: ref.Date, UpdatedAt: ref.UpdatedAt, Objective: ref.Objective})
	}
	items, next := slicePage(items, start, pageSize)
	return listView[ledgerEntryRefView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}}, nil
}

func (s *CatalogService) handleGetProjectLedgerEntry(w http.ResponseWriter, r *http.Request) {
	data, err := s.ProjectLedger(r.Context(), r.PathValue("projectId"), r.PathValue("entryDate"))
	writeRead(w, r, data, err)
}

func (s *CatalogService) ProjectLedger(ctx context.Context, id, date string) (ledgerEntryView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return ledgerEntryView{}, apiErr
	}
	project, ok := projectByID(snapshot.Projects.Projects, id)
	if !ok {
		return ledgerEntryView{}, notFoundError("project not found")
	}
	if _, err := timeDate(date); err != nil {
		return ledgerEntryView{}, notFoundError("ledger entry not found")
	}
	projectLedger, err := ledger.New(s.config.Roots.StateRoot, project.ProjectID)
	if err != nil {
		return ledgerEntryView{}, serviceUnavailableError(err)
	}
	entries, markdown, err := projectLedger.Day(date)
	if os.IsNotExist(err) {
		return ledgerEntryView{}, notFoundError("ledger entry not found")
	}
	if err != nil {
		return ledgerEntryView{}, serviceUnavailableError(err)
	}
	return ledgerEntryView{ProjectID: project.ProjectID, Date: date, Markdown: markdown, UpdatedAt: entries[len(entries)-1].OccurredAt}, nil
}

func (s *CatalogService) handleListProjectTasks(w http.ResponseWriter, r *http.Request) {
	data, err := s.ListProjectTasks(r.Context(), r.PathValue("projectId"), s.httpPage(r))
	writeRead(w, r, data, err)
}

func (s *CatalogService) ListProjectTasks(ctx context.Context, id string, page PageQuery) (listView[projectTaskView], *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return listView[projectTaskView]{}, apiErr
	}
	project, ok := projectByID(snapshot.Projects.Projects, id)
	if !ok {
		return listView[projectTaskView]{}, notFoundError("project not found")
	}
	pageSize, start, apiErr := page.parse()
	if apiErr != nil {
		return listView[projectTaskView]{}, apiErr
	}
	records := make([]projects.TaskRecord, 0)
	for _, task := range snapshot.Tasks.Tasks {
		if task.ProjectID == project.ProjectID {
			records = append(records, task)
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].TaskID < records[j].TaskID })
	items := make([]projectTaskView, 0, len(records))
	for _, task := range records {
		items = append(items, projectTaskView{ID: task.TaskID, Title: task.Title, State: string(task.State), Priority: string(task.Priority), CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt})
	}
	items, next := slicePage(items, start, pageSize)
	return listView[projectTaskView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}}, nil
}

func (s *CatalogService) handleListProjectAutomations(w http.ResponseWriter, r *http.Request) {
	data, err := s.ListProjectAutomations(r.Context(), r.PathValue("projectId"), s.httpPage(r))
	writeRead(w, r, data, err)
}

func (s *CatalogService) ListProjectAutomations(ctx context.Context, id string, page PageQuery) (listView[automationView], *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return listView[automationView]{}, apiErr
	}
	project, ok := projectByID(snapshot.Projects.Projects, id)
	if !ok {
		return listView[automationView]{}, notFoundError("project not found")
	}
	pageSize, start, apiErr := page.parse()
	if apiErr != nil {
		return listView[automationView]{}, apiErr
	}
	records := make([]projects.AutomationRecord, 0)
	for _, automation := range snapshot.Automations.Automations {
		if automation.ProjectID == project.ProjectID {
			records = append(records, automation)
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].AutomationID < records[j].AutomationID })
	items := make([]automationView, 0, len(records))
	for _, automation := range records {
		items = append(items, automationView{ID: automation.AutomationID, Name: automation.Name, Mode: "display_only", Status: string(automation.Mode)})
	}
	items, next := slicePage(items, start, pageSize)
	return listView[automationView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}}, nil
}

func projectByID(records []projects.ProjectRecord, id string) (projects.ProjectRecord, bool) {
	if err := domain.ValidateProjectID("project_id", id); err != nil {
		return projects.ProjectRecord{}, false
	}
	for _, record := range records {
		if record.ProjectID == id {
			return record, true
		}
	}
	return projects.ProjectRecord{}, false
}

func registeredRoot(project projects.ProjectRecord) bool {
	canonical, err := ledger.CanonicalRoot(project.RootPath)
	return err == nil && canonical == project.RootPath && ledger.RootHash(canonical) == project.RootHash
}

func mapProject(project projects.ProjectRecord) projectView {
	return projectView{ID: project.ProjectID, Name: project.Name, SourcePathDisplay: project.RootPath, CreatedAt: project.CreatedAt, UpdatedAt: project.UpdatedAt}
}
func mapProjectStatus(status ledger.Status) projectStatusView {
	return projectStatusView{ProjectID: status.ProjectID, State: status.State, Priority: status.Priority, SourcePathDisplay: status.SourcePath, Focus: status.Focus, NextActions: status.NextActions, Risks: status.Risks, Blockers: status.Blockers, UpdatedAt: status.UpdatedAt}
}
func timeDate(value string) (time.Time, error) { return time.Parse("2006-01-02", value) }
