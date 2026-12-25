package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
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

type gitWorktreeView struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	PathDisplay    string `json:"path_display"`
	Branch         string `json:"branch,omitempty"`
	HeadSHA        string `json:"head_sha"`
	IsMain         bool   `json:"is_main"`
	Dirty          bool   `json:"dirty"`
	ModifiedCount  int    `json:"modified_count"`
	UntrackedCount int    `json:"untracked_count"`
	Merged         bool   `json:"merged"`
	Prunable       bool   `json:"prunable"`
}

type gitWorktreeListView struct {
	Items []gitWorktreeView `json:"items"`
}

type ProjectWorktrees struct {
	ProjectID string
	RootPath  string
	Items     []derbygit.Worktree
}

func (s *CatalogService) ListSource(ctx context.Context, id, worktreeID, relative string, page PageQuery) (listView[sourceEntryView], *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return listView[sourceEntryView]{}, apiErr
	}
	browser, apiErr := s.openProjectBrowser(ctx, snapshot, id, worktreeID)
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

func (s *CatalogService) ReadSource(ctx context.Context, id, worktreeID, relative string) (sourceFileView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return sourceFileView{}, apiErr
	}
	if relative == "" {
		return sourceFileView{}, sourceInvalidRequest("path is required")
	}
	browser, apiErr := s.openProjectBrowser(ctx, snapshot, id, worktreeID)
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

func (s *CatalogService) CheckRequestBudget(size int) *APIError {
	if size > s.config.Limits.HTTP.MaxJSONBodyBytes {
		return &APIError{Status: http.StatusRequestEntityTooLarge, Code: "request_too_large", Message: "request exceeds the configured JSON budget"}
	}
	return nil
}

func (s *CatalogService) SearchSource(ctx context.Context, id, worktreeID string, request SearchSourceRequest) (searchResultView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return searchResultView{}, apiErr
	}
	return s.searchSource(ctx, snapshot, id, worktreeID, request)
}

func (s *CatalogService) searchSource(ctx context.Context, snapshot stateSnapshot, id, worktreeID string, request SearchSourceRequest) (searchResultView, *APIError) {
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
	browser, apiErr := s.openProjectBrowser(ctx, snapshot, id, worktreeID)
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

func (s *CatalogService) GitStatus(ctx context.Context, id, worktreeID string) (gitStatusView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return gitStatusView{}, apiErr
	}
	_, root, runner, apiErr := s.resolveGitRoot(ctx, snapshot, id, worktreeID)
	if apiErr != nil {
		return gitStatusView{}, apiErr
	}
	status, err := runner.Status(ctx, root)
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

func (s *CatalogService) GitDiff(ctx context.Context, id, worktreeID, scope string, path *string) (gitDiffView, *APIError) {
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
	_, root, runner, apiErr := s.resolveGitRoot(ctx, snapshot, id, worktreeID)
	if apiErr != nil {
		return gitDiffView{}, apiErr
	}
	diff, err := runner.Diff(ctx, root, scope, relative)
	if err != nil {
		return gitDiffView{}, mapGitError(err, true)
	}
	return gitDiffView{Scope: diff.Scope, Path: diff.Path, HeadSHA: diff.HeadSHA, Text: diff.Text, Truncated: diff.Truncated}, nil
}

func (s *CatalogService) GitBranches(ctx context.Context, id, worktreeID string) (gitBranchListView, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return gitBranchListView{}, apiErr
	}
	_, root, runner, apiErr := s.resolveGitRoot(ctx, snapshot, id, worktreeID)
	if apiErr != nil {
		return gitBranchListView{}, apiErr
	}
	branches, err := runner.Branches(ctx, root)
	if err != nil {
		return gitBranchListView{}, mapGitError(err, false)
	}
	items := make([]gitBranchView, 0, len(branches.Items))
	for _, item := range branches.Items {
		items = append(items, gitBranchView{Name: item.Name, IsHead: item.IsHead, LastCommitSHA: item.LastCommitSHA})
	}
	return gitBranchListView{Current: branches.Current, Items: items}, nil
}

func (s *CatalogService) GitLog(ctx context.Context, id, worktreeID string, page PageQuery) (listView[gitLogEntryView], *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return listView[gitLogEntryView]{}, apiErr
	}
	pageSize, start, apiErr := page.parse()
	if apiErr != nil {
		return listView[gitLogEntryView]{}, apiErr
	}
	_, root, runner, apiErr := s.resolveGitRoot(ctx, snapshot, id, worktreeID)
	if apiErr != nil {
		return listView[gitLogEntryView]{}, apiErr
	}
	entries, _, err := runner.Log(ctx, root, start, pageSize+1)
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

func (s *CatalogService) openProjectBrowser(ctx context.Context, snapshot stateSnapshot, id, worktreeID string) (*source.Browser, *APIError) {
	browser, _, apiErr := s.openProjectBrowserWithRoot(ctx, snapshot, id, worktreeID)
	return browser, apiErr
}

func (s *CatalogService) openProjectBrowserWithRoot(ctx context.Context, snapshot stateSnapshot, id, worktreeID string) (*source.Browser, string, *APIError) {
	_, root, apiErr := s.resolveProjectRoot(ctx, snapshot, id, worktreeID)
	if apiErr != nil {
		return nil, "", apiErr
	}
	browser, err := source.Open(root, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes, s.config.Limits.Source.MaxTextFileBytes)
	if err != nil {
		return nil, "", mapSourceError(err)
	}
	return browser, root, nil
}

func (s *CatalogService) resolveProjectRoot(ctx context.Context, snapshot stateSnapshot, id, worktreeID string) (projects.ProjectRecord, string, *APIError) {
	project, ok := projectByID(snapshot.Projects.Projects, id)
	if !ok {
		return projects.ProjectRecord{}, "", notFoundError("project not found")
	}
	if !registeredRoot(project) {
		return projects.ProjectRecord{}, "", notFoundError("project root is unavailable")
	}
	if worktreeID == "" || worktreeID == "main" {
		return project, project.RootPath, nil
	}
	runner, apiErr := s.gitReadRunner()
	if apiErr != nil {
		return projects.ProjectRecord{}, "", apiErr
	}
	root, apiErr := s.resolveWorktreePath(ctx, snapshot, runner, project, worktreeID)
	if apiErr != nil {
		return projects.ProjectRecord{}, "", apiErr
	}
	return project, root, nil
}

// CachedWorktreePath returns a linked worktree's path from the short-lived
// worktree index when warm and still present on disk, without scanning other
// projects or invoking git. Callers fall back to live resolution on a miss.
func (s *CatalogService) CachedWorktreePath(projectID, worktreeID string) (string, bool) {
	now := s.now()
	s.worktreeCacheMu.Lock()
	defer s.worktreeCacheMu.Unlock()
	if s.worktreeCacheAt.IsZero() || now.Sub(s.worktreeCacheAt) >= worktreeIndexTTL {
		return "", false
	}
	for _, entry := range s.worktreeCache {
		if entry.ProjectID != projectID {
			continue
		}
		for _, item := range entry.Items {
			if item.ID != worktreeID || item.Prunable {
				continue
			}
			if info, err := os.Stat(item.Path); err == nil && info.IsDir() {
				return item.Path, true
			}
			return "", false
		}
		return "", false
	}
	return "", false
}

func (s *CatalogService) resolveGitRoot(ctx context.Context, snapshot stateSnapshot, id, worktreeID string) (projects.ProjectRecord, string, *derbygit.Runner, *APIError) {
	project, ok := projectByID(snapshot.Projects.Projects, id)
	if !ok {
		return projects.ProjectRecord{}, "", nil, notFoundError("project not found")
	}
	if !registeredRoot(project) {
		return projects.ProjectRecord{}, "", nil, notFoundError("project root is unavailable")
	}
	runner, apiErr := s.gitReadRunner()
	if apiErr != nil {
		return projects.ProjectRecord{}, "", nil, apiErr
	}
	if worktreeID == "" || worktreeID == "main" {
		return project, project.RootPath, runner, nil
	}
	root, apiErr := s.resolveWorktreePath(ctx, snapshot, runner, project, worktreeID)
	if apiErr != nil {
		return projects.ProjectRecord{}, "", nil, apiErr
	}
	return project, root, runner, nil
}

func (s *CatalogService) resolveWorktreePath(ctx context.Context, snapshot stateSnapshot, runner *derbygit.Runner, project projects.ProjectRecord, worktreeID string) (string, *APIError) {
	if indexed, apiErr := s.registeredWorktreesFromSnapshot(ctx, snapshot); apiErr == nil {
		for _, entry := range indexed {
			if entry.ProjectID != project.ProjectID {
				continue
			}
			for _, item := range entry.Items {
				if item.ID != worktreeID || item.Prunable {
					continue
				}
				if info, err := os.Stat(item.Path); err == nil && info.IsDir() {
					return item.Path, nil
				}
				break
			}
			break
		}
	}
	worktree, err := runner.ResolveWorktree(ctx, project.RootPath, worktreeID)
	if err != nil {
		if errors.Is(err, derbygit.ErrWorktreeNotFound) {
			return "", notFoundError("worktree not found")
		}
		return "", mapGitError(err, false)
	}
	return worktree.Path, nil
}

func (s *CatalogService) gitReadRunner() (*derbygit.Runner, *APIError) {
	runner, err := derbygit.NewReadRunner(s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes)
	if err != nil {
		return nil, notFoundError("Git data not found")
	}
	return runner, nil
}

func (s *CatalogService) GitWorktrees(ctx context.Context, id string) (gitWorktreeListView, *APIError) {
	if id == "" {
		return gitWorktreeListView{}, sourceInvalidRequest("project_id is required")
	}
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return gitWorktreeListView{}, apiErr
	}
	_, root, runner, apiErr := s.resolveGitRoot(ctx, snapshot, id, "")
	if apiErr != nil {
		return gitWorktreeListView{}, apiErr
	}
	worktrees, err := runner.Worktrees(ctx, root)
	if err != nil {
		return gitWorktreeListView{}, mapGitError(err, true)
	}
	items := make([]gitWorktreeView, 0, len(worktrees))
	for _, worktree := range worktrees {
		items = append(items, mapGitWorktree(worktree))
	}
	return gitWorktreeListView{Items: items}, nil
}

func mapGitWorktree(worktree derbygit.Worktree) gitWorktreeView {
	return gitWorktreeView{
		ID:             worktree.ID,
		Name:           worktree.Name,
		PathDisplay:    displayPath(worktree.Path),
		Branch:         worktree.Branch,
		HeadSHA:        worktree.HeadSHA,
		IsMain:         worktree.IsMain,
		Dirty:          worktree.Dirty,
		ModifiedCount:  worktree.ModifiedCount,
		UntrackedCount: worktree.UntrackedCount,
		Merged:         worktree.Merged,
		Prunable:       worktree.Prunable,
	}
}

const worktreeIndexTTL = 5 * time.Second

func cloneProjectWorktrees(in []ProjectWorktrees) []ProjectWorktrees {
	out := make([]ProjectWorktrees, len(in))
	for i := range in {
		out[i] = ProjectWorktrees{
			ProjectID: in[i].ProjectID,
			RootPath:  in[i].RootPath,
			Items:     append([]derbygit.Worktree(nil), in[i].Items...),
		}
	}
	return out
}

// InvalidateWorktrees drops the short-lived worktree index cache so the next
// bindings enrichment observes newly registered projects or worktree changes.
func (s *CatalogService) InvalidateWorktrees() {
	s.worktreeCacheMu.Lock()
	s.worktreeCacheAt = time.Time{}
	s.worktreeCacheSig = ""
	s.worktreeCache = nil
	s.worktreeCacheMu.Unlock()
}

func worktreeCacheSignature(records []projects.ProjectRecord) string {
	var b strings.Builder
	for _, project := range records {
		b.WriteString(project.ProjectID)
		b.WriteByte('=')
		b.WriteString(project.RootPath)
		if info, err := os.Stat(filepath.Join(project.RootPath, ".git", "worktrees")); err == nil {
			b.WriteByte('@')
			b.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
		}
		b.WriteByte(';')
	}
	return b.String()
}

func (s *CatalogService) RegisteredWorktrees(ctx context.Context) ([]ProjectWorktrees, *APIError) {
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return nil, apiErr
	}
	return s.registeredWorktreesFromSnapshot(ctx, snapshot)
}

func (s *CatalogService) registeredWorktreesFromSnapshot(ctx context.Context, snapshot stateSnapshot) ([]ProjectWorktrees, *APIError) {
	sig := worktreeCacheSignature(snapshot.Projects.Projects)
	now := s.now()
	s.worktreeCacheMu.Lock()
	if !s.worktreeCacheAt.IsZero() && s.worktreeCacheSig == sig && now.Sub(s.worktreeCacheAt) < worktreeIndexTTL {
		cached := cloneProjectWorktrees(s.worktreeCache)
		s.worktreeCacheMu.Unlock()
		return cached, nil
	}
	s.worktreeCacheMu.Unlock()

	runner, err := derbygit.NewReadRunner(s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes)
	if err != nil {
		return nil, notFoundError("Git data not found")
	}
	projects := make([]ProjectWorktrees, 0, len(snapshot.Projects.Projects))
	for _, project := range snapshot.Projects.Projects {
		if !registeredRoot(project) {
			continue
		}
		entry := ProjectWorktrees{ProjectID: project.ProjectID, RootPath: project.RootPath}
		if items, err := runner.ListWorktrees(ctx, project.RootPath); err == nil {
			entry.Items = items
		}
		projects = append(projects, entry)
	}
	s.worktreeCacheMu.Lock()
	s.worktreeCacheAt = s.now()
	s.worktreeCacheSig = sig
	s.worktreeCache = cloneProjectWorktrees(projects)
	s.worktreeCacheMu.Unlock()
	return projects, nil
}

func displayPath(value string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return value
	}
	home = filepath.Clean(home)
	clean := filepath.Clean(value)
	if clean == home {
		return "~"
	}
	if strings.HasPrefix(clean, home+string(filepath.Separator)) {
		return "~/" + filepath.ToSlash(strings.TrimPrefix(clean, home+string(filepath.Separator)))
	}
	return value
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
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: gitFailureMessage(err)}
	}
	return notFoundError("Git data not found")
}

func gitFailureMessage(err error) string {
	switch {
	case errors.Is(err, derbygit.ErrRepositoryUnavailable):
		return "This folder isn't a readable Git repository."
	case errors.Is(err, derbygit.ErrOutputLimit):
		return "This repository has too much Git output to display."
	case errors.Is(err, derbygit.ErrCommand):
		return "Git couldn't read this repository."
	default:
		return "Git data is unavailable."
	}
}

func gitServiceUnavailableError(err error) *APIError {
	return &APIError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", Message: gitFailureMessage(err), Err: err}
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
