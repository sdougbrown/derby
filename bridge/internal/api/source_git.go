package api

import (
	"context"
	"errors"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/source"
)

type sourceEntryView struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	SizeBytes  *int64 `json:"size_bytes,omitempty"`
	ModifiedAt string `json:"modified_at,omitempty"`
}

type sourceFileView struct {
	Path        string `json:"path"`
	MediaType   string `json:"media_type"`
	SizeBytes   int64  `json:"size_bytes"`
	SHA256      string `json:"sha256"`
	PreviewText string `json:"preview_text"`
	Truncated   bool   `json:"truncated"`
	LineCount   int    `json:"line_count,omitempty"`
}

type SearchSourceRequest struct {
	Mode     string  `json:"mode"`
	Query    string  `json:"query"`
	Path     *string `json:"path,omitempty"`
	FileGlob *string `json:"file_glob,omitempty"`
}
type searchMatchView struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Text   string `json:"text"`
}
type searchResultView struct {
	Matches  []searchMatchView `json:"matches"`
	TimedOut bool              `json:"timed_out"`
	LimitHit bool              `json:"limit_hit"`
}

type gitPathStatusView struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}
type gitHeadView struct {
	Branch    string `json:"branch"`
	CommitSHA string `json:"commit_sha"`
	Dirty     bool   `json:"dirty"`
}
type gitStatusView struct {
	Head      gitHeadView         `json:"head"`
	Staged    []gitPathStatusView `json:"staged"`
	Unstaged  []gitPathStatusView `json:"unstaged"`
	Untracked []string            `json:"untracked"`
}
type gitDiffView struct {
	Scope     string `json:"scope"`
	Path      string `json:"path,omitempty"`
	HeadSHA   string `json:"head_sha"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}
type gitBranchView struct {
	Name          string `json:"name"`
	IsHead        bool   `json:"is_head"`
	LastCommitSHA string `json:"last_commit_sha"`
}
type gitBranchListView struct {
	Current string          `json:"current"`
	Items   []gitBranchView `json:"items"`
}
type gitLogEntryView struct {
	CommitSHA   string `json:"commit_sha"`
	AuthorName  string `json:"author_name,omitempty"`
	CommittedAt string `json:"committed_at"`
	Subject     string `json:"subject"`
}

func (s *CatalogService) handleListSourceEntries(w http.ResponseWriter, r *http.Request) {
	data, err := s.ListSource(r.Context(), r.PathValue("projectId"), r.URL.Query().Get("path"), s.httpPage(r))
	writeRead(w, r, data, err)
}

func (s *CatalogService) ListSource(ctx context.Context, id, relative string, page PageQuery) (listView[sourceEntryView], *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return listView[sourceEntryView]{}, apiErr
	}
	_, browser, apiErr := s.openProjectBrowser(snapshot, id)
	if apiErr != nil {
		return listView[sourceEntryView]{}, apiErr
	}
	defer browser.Close()
	pageSize, start, apiErr := page.parse()
	if apiErr != nil {
		return listView[sourceEntryView]{}, apiErr
	}
	entries, err := browser.List(relative)
	if err != nil {
		return listView[sourceEntryView]{}, mapSourceError(err)
	}
	items := make([]sourceEntryView, 0, len(entries))
	for _, entry := range entries {
		var size *int64
		if entry.Kind == "file" {
			value := entry.SizeBytes
			size = &value
		}
		items = append(items, sourceEntryView{Path: entry.Path, Name: entry.Name, Kind: entry.Kind, SizeBytes: size, ModifiedAt: entry.ModifiedAt})
	}
	items, next := slicePage(items, start, pageSize)
	return listView[sourceEntryView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}}, nil
}

func (s *CatalogService) handleGetSourceFile(w http.ResponseWriter, r *http.Request) {
	data, err := s.ReadSource(r.Context(), r.PathValue("projectId"), r.URL.Query().Get("path"))
	writeRead(w, r, data, err)
}

func (s *CatalogService) ReadSource(ctx context.Context, id, relative string) (sourceFileView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return sourceFileView{}, apiErr
	}
	if relative == "" {
		return sourceFileView{}, sourceInvalidRequest("path is required")
	}
	_, browser, apiErr := s.openProjectBrowser(snapshot, id)
	if apiErr != nil {
		return sourceFileView{}, apiErr
	}
	defer browser.Close()
	limit := int64(s.config.Limits.Source.MaxTextFileBytes)
	if limit > source.MaxWireTextBytes {
		limit = source.MaxWireTextBytes
	}
	file, err := browser.ReadText(relative, limit)
	if err != nil {
		return sourceFileView{}, mapSourceError(err)
	}
	return sourceFileView{Path: file.Path, MediaType: "text/plain; charset=utf-8", SizeBytes: file.SizeBytes, SHA256: file.SHA256, PreviewText: file.Text, Truncated: false, LineCount: file.LineCount}, nil
}

func (s *CatalogService) handleSearchSource(w http.ResponseWriter, r *http.Request) {
	snapshot, apiErr := s.readSnapshot(r.Context())
	if apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	var request SearchSourceRequest
	if apiErr := decodeCatalogJSONBody(w, r, int64(s.config.Limits.HTTP.MaxJSONBodyBytes), &request, "invalid_request"); apiErr != nil {
		WriteError(w, r, apiErr)
		return
	}
	data, err := s.searchSource(r.Context(), snapshot, r.PathValue("projectId"), request)
	writeRead(w, r, data, err)
}

func (s *CatalogService) CheckSearchBudget(size int) *APIError {
	if size > s.config.Limits.HTTP.MaxJSONBodyBytes {
		return &APIError{Status: http.StatusRequestEntityTooLarge, Code: "request_too_large", Message: "search request exceeds the configured JSON budget"}
	}
	return nil
}

func (s *CatalogService) SearchSource(ctx context.Context, id string, request SearchSourceRequest) (searchResultView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return searchResultView{}, apiErr
	}
	return s.searchSource(ctx, snapshot, id, request)
}

func (s *CatalogService) searchSource(ctx context.Context, snapshot stateSnapshot, id string, request SearchSourceRequest) (searchResultView, *APIError) {
	if (request.Mode != "literal" && request.Mode != "regex") || request.Query == "" || utf8.RuneCountInString(request.Query) > 4096 || !utf8.ValidString(request.Query) {
		return searchResultView{}, sourceInvalidRequest("invalid search request")
	}
	start, glob := "", ""
	if request.Path != nil {
		start = *request.Path
		if start == "" {
			return searchResultView{}, sourceInvalidRequest("path must not be empty")
		}
	}
	if request.FileGlob != nil {
		glob = *request.FileGlob
		if utf8.RuneCountInString(glob) > 256 {
			return searchResultView{}, sourceInvalidRequest("file_glob is too long")
		}
		if _, err := path.Match(glob, "probe"); err != nil {
			return searchResultView{}, &APIError{Status: http.StatusUnprocessableEntity, Code: "invalid_search_pattern", Message: "file glob is invalid"}
		}
	}
	_, browser, apiErr := s.openProjectBrowser(snapshot, id)
	if apiErr != nil {
		return searchResultView{}, apiErr
	}
	defer browser.Close()
	if _, err := browser.ValidatePath(start, true); err != nil {
		return searchResultView{}, mapSourceError(err)
	}
	var expression *regexp.Regexp
	if request.Mode == "regex" {
		compiled, err := regexp.Compile(request.Query)
		if err != nil {
			return searchResultView{}, &APIError{Status: http.StatusUnprocessableEntity, Code: "invalid_search_pattern", Message: "search pattern is invalid"}
		}
		expression = compiled
	}
	maxMatches := s.config.Limits.Source.MaxSearchMatches
	if maxMatches > 200 {
		maxMatches = 200
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	matches := make([]searchMatchView, 0, maxMatches)
	limitHit, err := browser.WalkText(ctx, start, glob, func(file source.TextFile) bool {
		return collectSearchMatches(ctx, file, request.Query, expression, maxMatches, &matches)
	})
	if err != nil {
		return searchResultView{}, mapSourceError(err)
	}
	timedOut := ctx.Err() != nil
	return searchResultView{Matches: matches, TimedOut: timedOut, LimitHit: limitHit && !timedOut}, nil
}

func collectSearchMatches(ctx context.Context, file source.TextFile, query string, expression *regexp.Regexp, max int, matches *[]searchMatchView) bool {
	lines := strings.Split(file.Text, "\n")
	for lineIndex, line := range lines {
		if ctx.Err() != nil {
			return false
		}
		if lineIndex == len(lines)-1 && line == "" {
			continue
		}
		remaining := max - len(*matches)
		if expression != nil {
			for _, pair := range expression.FindAllStringIndex(line, remaining) {
				text := truncateCharacters(line, 8192)
				column := utf8.RuneCountInString(line[:pair[0]]) + 1
				*matches = append(*matches, searchMatchView{Path: file.Path, Line: lineIndex + 1, Column: column, Text: text})
				if len(*matches) >= max {
					return false
				}
			}
		} else {
			offset := 0
			for len(*matches) < max {
				found := strings.Index(line[offset:], query)
				if found < 0 {
					break
				}
				start := offset + found
				text := truncateCharacters(line, 8192)
				column := utf8.RuneCountInString(line[:start]) + 1
				*matches = append(*matches, searchMatchView{Path: file.Path, Line: lineIndex + 1, Column: column, Text: text})
				if len(*matches) >= max {
					return false
				}
				offset = start + len(query)
				if offset > len(line) {
					break
				}
			}
		}
	}
	return true
}

func (s *CatalogService) handleGetGitStatus(w http.ResponseWriter, r *http.Request) {
	data, err := s.GitStatus(r.Context(), r.PathValue("projectId"))
	writeRead(w, r, data, err)
}

func (s *CatalogService) GitStatus(ctx context.Context, id string) (gitStatusView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return gitStatusView{}, apiErr
	}
	project, runner, apiErr := s.projectGitRunner(snapshot, id)
	if apiErr != nil {
		return gitStatusView{}, apiErr
	}
	status, err := runner.Status(ctx, project.RootPath)
	if err != nil {
		return gitStatusView{}, mapGitError(err, true)
	}
	staged := make([]gitPathStatusView, 0, len(status.Staged))
	for _, item := range status.Staged {
		staged = append(staged, gitPathStatusView(item))
	}
	unstaged := make([]gitPathStatusView, 0, len(status.Unstaged))
	for _, item := range status.Unstaged {
		unstaged = append(unstaged, gitPathStatusView(item))
	}
	return gitStatusView{Head: gitHeadView{Branch: status.Head.Branch, CommitSHA: status.Head.CommitSHA, Dirty: status.Head.Dirty}, Staged: staged, Unstaged: unstaged, Untracked: append([]string{}, status.Untracked...)}, nil
}

func (s *CatalogService) handleGetGitDiff(w http.ResponseWriter, r *http.Request) {
	var path *string
	if r.URL.Query().Has("path") {
		value := r.URL.Query().Get("path")
		path = &value
	}
	data, err := s.GitDiff(r.Context(), r.PathValue("projectId"), r.URL.Query().Get("scope"), path)
	writeRead(w, r, data, err)
}

func (s *CatalogService) GitDiff(ctx context.Context, id string, scope string, path *string) (gitDiffView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return gitDiffView{}, apiErr
	}
	if scope != "working" && scope != "staged" {
		return gitDiffView{}, sourceInvalidRequest("scope must be working or staged")
	}
	relative := ""
	if path != nil {
		relative = *path
		if relative == "" {
			return gitDiffView{}, sourceInvalidRequest("path must not be empty")
		}
	}
	project, runner, apiErr := s.projectGitRunner(snapshot, id)
	if apiErr != nil {
		return gitDiffView{}, apiErr
	}
	diff, err := runner.Diff(ctx, project.RootPath, scope, relative)
	if err != nil {
		return gitDiffView{}, mapGitError(err, true)
	}
	return gitDiffView{Scope: diff.Scope, Path: diff.Path, HeadSHA: diff.HeadSHA, Text: diff.Text, Truncated: diff.Truncated}, nil
}

func (s *CatalogService) handleListGitBranches(w http.ResponseWriter, r *http.Request) {
	data, err := s.GitBranches(r.Context(), r.PathValue("projectId"))
	writeRead(w, r, data, err)
}

func (s *CatalogService) GitBranches(ctx context.Context, id string) (gitBranchListView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return gitBranchListView{}, apiErr
	}
	project, runner, apiErr := s.projectGitRunner(snapshot, id)
	if apiErr != nil {
		return gitBranchListView{}, apiErr
	}
	branches, err := runner.Branches(ctx, project.RootPath)
	if err != nil {
		return gitBranchListView{}, mapGitError(err, false)
	}
	items := make([]gitBranchView, 0, len(branches.Items))
	for _, item := range branches.Items {
		items = append(items, gitBranchView{Name: item.Name, IsHead: item.IsHead, LastCommitSHA: item.LastCommitSHA})
	}
	return gitBranchListView{Current: branches.Current, Items: items}, nil
}

func (s *CatalogService) handleListGitLog(w http.ResponseWriter, r *http.Request) {
	data, err := s.GitLog(r.Context(), r.PathValue("projectId"), s.httpPage(r))
	writeRead(w, r, data, err)
}

func (s *CatalogService) GitLog(ctx context.Context, id string, page PageQuery) (listView[gitLogEntryView], *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return listView[gitLogEntryView]{}, apiErr
	}
	pageSize, start, apiErr := page.parse()
	if apiErr != nil {
		return listView[gitLogEntryView]{}, apiErr
	}
	project, runner, apiErr := s.projectGitRunner(snapshot, id)
	if apiErr != nil {
		return listView[gitLogEntryView]{}, apiErr
	}
	entries, _, err := runner.Log(ctx, project.RootPath, start, pageSize+1)
	if err != nil {
		return listView[gitLogEntryView]{}, mapGitError(err, false)
	}
	next := ""
	if len(entries) > pageSize {
		entries = entries[:pageSize]
		next = strconv.Itoa(start + pageSize)
	}
	items := make([]gitLogEntryView, 0, len(entries))
	for _, entry := range entries {
		items = append(items, gitLogEntryView{CommitSHA: entry.CommitSHA, AuthorName: entry.AuthorName, CommittedAt: entry.CommittedAt, Subject: entry.Subject})
	}
	return listView[gitLogEntryView]{Items: items, Page: pageMetaView{PageSize: pageSize, NextPageToken: next}}, nil
}

func (s *CatalogService) openProjectBrowser(snapshot stateSnapshot, id string) (projects.ProjectRecord, *source.Browser, *APIError) {
	project, ok := projectByID(snapshot.Projects.Projects, id)
	if !ok {
		return projects.ProjectRecord{}, nil, notFoundError("project not found")
	}
	if !registeredRoot(project) {
		return projects.ProjectRecord{}, nil, &APIError{Status: http.StatusUnprocessableEntity, Code: "path_not_allowed", Message: "project root identity is unavailable"}
	}
	browser, err := source.Open(project.RootPath, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes, s.config.Limits.Source.MaxTextFileBytes)
	if err != nil {
		return projects.ProjectRecord{}, nil, mapSourceError(err)
	}
	return project, browser, nil
}
func (s *CatalogService) projectGitRunner(snapshot stateSnapshot, id string) (projects.ProjectRecord, *derbygit.Runner, *APIError) {
	project, ok := projectByID(snapshot.Projects.Projects, id)
	if !ok {
		return projects.ProjectRecord{}, nil, notFoundError("project not found")
	}
	if !registeredRoot(project) {
		return projects.ProjectRecord{}, nil, notFoundError("Git data not found")
	}
	runner, err := derbygit.NewReadRunner(s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes)
	if err != nil {
		return projects.ProjectRecord{}, nil, notFoundError("Git data not found")
	}
	return project, runner, nil
}
func mapSourceError(err error) *APIError {
	switch {
	case errors.Is(err, source.ErrNotFound):
		return notFoundError("source path not found")
	case errors.Is(err, source.ErrContentTooLarge):
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "content_too_large", Message: "source file exceeds the configured text limit"}
	case errors.Is(err, source.ErrPathNotAllowed), errors.Is(err, source.ErrNotText), errors.Is(err, source.ErrChanged):
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "path_not_allowed", Message: "source path is not allowed"}
	default:
		return serviceUnavailableError(err)
	}
}
func mapGitError(err error, capability bool) *APIError {
	if errors.Is(err, derbygit.ErrPathNotAllowed) {
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "path_not_allowed", Message: "Git path is not allowed"}
	}
	if capability {
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "Git data is unavailable"}
	}
	return notFoundError("Git data not found")
}
func sourceInvalidRequest(message string) *APIError {
	return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: message}
}
func truncateCharacters(value string, max int) string {
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max])
}
