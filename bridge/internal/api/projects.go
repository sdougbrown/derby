package api

import (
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
	ProjectID   string   `json:"project_id"`
	State       string   `json:"state"`
	Priority    string   `json:"priority"`
	SourcePath  string   `json:"source_path"`
	Focus       *string  `json:"focus,omitempty"`
	NextActions []string `json:"next_actions,omitempty"`
	Risks       []string `json:"risks,omitempty"`
	Blockers    []string `json:"blockers,omitempty"`
	UpdatedAt   string   `json:"updated_at"`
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
	items := make([]projectView, 0, len(snapshot.Projects.Projects))
	for _, project := range snapshot.Projects.Projects {
		items = append(items, mapProject(project))
	}
	items, next := slicePage(items, start, pageSize)
	WriteData(w, r, http.StatusOK, listView[projectView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}

func (s *CatalogService) handleGetProject(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	project, ok := projectByID(snapshot.Projects.Projects, r.PathValue("projectId"))
	if !ok {
		WriteError(w, r, notFoundError("project not found"))
		return
	}
	view := mapProject(project)
	projectLedger, err := ledger.New(s.config.Roots.StateRoot, project.ProjectID)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	status, err := projectLedger.Status()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	if status.Focus != nil {
		view.StatusSummary = *status.Focus
	}
	gitState, err := snapshotGitState(project.RootPath, s.config.Roots.StateRoot, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	view.GitHeadSHA = gitState.HeadSHA
	WriteData(w, r, http.StatusOK, view)
}

func (s *CatalogService) handleGetProjectStatus(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	project, ok := projectByID(snapshot.Projects.Projects, r.PathValue("projectId"))
	if !ok {
		WriteError(w, r, notFoundError("project not found"))
		return
	}
	projectLedger, err := ledger.New(s.config.Roots.StateRoot, project.ProjectID)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	status, err := projectLedger.Status()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	WriteData(w, r, http.StatusOK, mapProjectStatus(status))
}

func (s *CatalogService) handleListProjectLedgerEntries(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	project, ok := projectByID(snapshot.Projects.Projects, r.PathValue("projectId"))
	if !ok {
		WriteError(w, r, notFoundError("project not found"))
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	projectLedger, err := ledger.New(s.config.Roots.StateRoot, project.ProjectID)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	refs, err := projectLedger.List()
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	items := make([]ledgerEntryRefView, 0, len(refs))
	for _, ref := range refs {
		items = append(items, ledgerEntryRefView{Date: ref.Date, UpdatedAt: ref.UpdatedAt, Objective: ref.Objective})
	}
	items, next := slicePage(items, start, pageSize)
	WriteData(w, r, http.StatusOK, listView[ledgerEntryRefView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}

func (s *CatalogService) handleGetProjectLedgerEntry(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	project, ok := projectByID(snapshot.Projects.Projects, r.PathValue("projectId"))
	if !ok {
		WriteError(w, r, notFoundError("project not found"))
		return
	}
	if _, err := timeDate(r.PathValue("entryDate")); err != nil {
		WriteError(w, r, notFoundError("ledger entry not found"))
		return
	}
	projectLedger, err := ledger.New(s.config.Roots.StateRoot, project.ProjectID)
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	entries, markdown, err := projectLedger.Day(r.PathValue("entryDate"))
	if os.IsNotExist(err) {
		WriteError(w, r, notFoundError("ledger entry not found"))
		return
	}
	if err != nil {
		WriteError(w, r, serviceUnavailableError(err))
		return
	}
	WriteData(w, r, http.StatusOK, ledgerEntryView{ProjectID: project.ProjectID, Date: r.PathValue("entryDate"), Markdown: markdown, UpdatedAt: entries[len(entries)-1].OccurredAt})
}

func (s *CatalogService) handleListProjectTasks(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	project, ok := projectByID(snapshot.Projects.Projects, r.PathValue("projectId"))
	if !ok {
		WriteError(w, r, notFoundError("project not found"))
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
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
	WriteData(w, r, http.StatusOK, listView[projectTaskView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
}

func (s *CatalogService) handleListProjectAutomations(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.requireSnapshot(w, r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	project, ok := projectByID(snapshot.Projects.Projects, r.PathValue("projectId"))
	if !ok {
		WriteError(w, r, notFoundError("project not found"))
		return
	}
	pageSize, start, apiErr := s.parsePagination(r)
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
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
	WriteData(w, r, http.StatusOK, listView[automationView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}})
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

func mapProject(project projects.ProjectRecord) projectView {
	return projectView{ID: project.ProjectID, Name: project.Name, SourcePathDisplay: project.RootPath, CreatedAt: project.CreatedAt, UpdatedAt: project.UpdatedAt}
}
func mapProjectStatus(status ledger.Status) projectStatusView {
	return projectStatusView{ProjectID: status.ProjectID, State: status.State, Priority: status.Priority, SourcePath: status.SourcePath, Focus: status.Focus, NextActions: status.NextActions, Risks: status.Risks, Blockers: status.Blockers, UpdatedAt: status.UpdatedAt}
}
func timeDate(value string) (time.Time, error) { return time.Parse("2006-01-02", value) }
