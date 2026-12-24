package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
)

var worktreeNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

type CreateWorktreeRequest struct {
	Name    string
	Branch  string
	BaseRef string
	RunHook *bool
}

type removeWorktreeView struct {
	Removed       bool `json:"removed"`
	BranchDeleted bool `json:"branch_deleted"`
}

func validateWorktreeName(name string) *APIError {
	if !worktreeNamePattern.MatchString(name) || strings.Contains(name, "..") {
		return sourceInvalidRequest("name must be a worktree slug without path separators or ..")
	}
	return nil
}

func validateWorktreeRef(field, value string, required bool) *APIError {
	if value == "" {
		if required {
			return sourceInvalidRequest(field + " is required")
		}
		return nil
	}
	if !utf8.ValidString(value) || strings.ContainsAny(value, "\x00\r\n") || utf8.RuneCountInString(value) > 200 {
		return sourceInvalidRequest(field + " is invalid")
	}
	return nil
}

func (s *CatalogService) worktreeRunner() (*derbygit.Runner, *APIError) {
	runner, err := derbygit.NewRunner(s.config.Roots.StateRoot, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes)
	if err != nil {
		return nil, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: gitFailureMessage(err), Err: err}
	}
	return runner, nil
}

// CreateWorktree creates <base_dir>/<project_id>-<name> and optionally runs the
// configured post-create hook, rolling the creation back when the hook fails.
func (s *CatalogService) CreateWorktree(ctx context.Context, projectID string, req CreateWorktreeRequest) (gitWorktreeView, *APIError) {
	if projectID == "" {
		return gitWorktreeView{}, sourceInvalidRequest("project_id is required")
	}
	if apiErr := validateWorktreeName(req.Name); apiErr != nil {
		return gitWorktreeView{}, apiErr
	}
	branch := req.Branch
	if branch == "" {
		branch = req.Name
	}
	if apiErr := validateWorktreeRef("branch", branch, true); apiErr != nil {
		return gitWorktreeView{}, apiErr
	}
	if apiErr := validateWorktreeRef("base_ref", req.BaseRef, false); apiErr != nil {
		return gitWorktreeView{}, apiErr
	}
	runHook := true
	if req.RunHook != nil {
		runHook = *req.RunHook
	}
	baseDir := strings.TrimSpace(s.config.Worktrees.BaseDir)
	if baseDir == "" {
		workspace := strings.TrimSpace(s.config.Roots.WorkspaceRoot)
		if workspace == "" {
			return gitWorktreeView{}, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "no worktree base directory is configured"}
		}
		baseDir = filepath.Join(workspace, "_wt")
	}
	if !filepath.IsAbs(baseDir) {
		return gitWorktreeView{}, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: "worktree base directory must be absolute"}
	}
	baseDir = filepath.Clean(baseDir)
	target := filepath.Join(baseDir, projectID+"-"+req.Name)
	if filepath.Dir(target) != baseDir || !pathWithin(baseDir, target) || target == baseDir {
		return gitWorktreeView{}, sourceInvalidRequest("worktree target escapes base_dir")
	}
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return gitWorktreeView{}, apiErr
	}
	_, root, _, apiErr := s.resolveProjectRoot(ctx, snapshot, projectID, "")
	if apiErr != nil {
		return gitWorktreeView{}, apiErr
	}
	runner, apiErr := s.worktreeRunner()
	if apiErr != nil {
		return gitWorktreeView{}, apiErr
	}
	hook := strings.TrimSpace(s.config.Worktrees.PostCreateHook)
	hookEnabled := runHook && hook != ""
	createdBranch := false
	if hookEnabled {
		existed, err := runner.BranchExists(ctx, root, branch)
		if err != nil {
			return gitWorktreeView{}, mapWorktreeCreateError(err)
		}
		createdBranch = !existed
	}
	worktree, err := runner.CreateWorktree(ctx, root, target, branch, req.BaseRef)
	if err != nil {
		return gitWorktreeView{}, mapWorktreeCreateError(err)
	}
	if hookEnabled {
		timeout := s.config.Worktrees.PostCreateTimeoutSeconds
		if err := runPostCreateHook(ctx, hook, timeout, root, worktree.Path); err != nil {
			message := sanitizeHookText(err.Error())
			if message == "" {
				message = "hook failed"
			}
			if _, rbErr := runner.RemoveWorktree(ctx, root, worktree, true, createdBranch); rbErr != nil {
				message += " (rollback failed: " + sanitizeHookText(rbErr.Error()) + ")"
				err = errors.Join(err, rbErr)
			}
			s.InvalidateWorktrees()
			return gitWorktreeView{}, &APIError{
				Status:  http.StatusServiceUnavailable,
				Code:    "service_unavailable",
				Message: "post-create hook failed: " + message,
				Err:     errors.Join(derbygit.ErrWorktreeHookFailed, err),
			}
		}
	}
	s.InvalidateWorktrees()
	return mapGitWorktree(worktree), nil
}

// RemoveWorktree resolves a linked worktree, always checks live sessions, then
// removes it (pruning prunable entries) and optionally deletes its branch.
func (s *CatalogService) RemoveWorktree(ctx context.Context, projectID, worktreeID string, force, deleteBranch bool, checkBusy func(context.Context, string) (int, error)) (removeWorktreeView, *APIError) {
	if projectID == "" || worktreeID == "" {
		return removeWorktreeView{}, sourceInvalidRequest("project_id and worktree_id are required")
	}
	if worktreeID == "main" {
		return removeWorktreeView{}, sourceInvalidRequest("the main worktree cannot be removed")
	}
	snapshot, apiErr := s.readSnapshot(ctx)
	if apiErr != nil {
		return removeWorktreeView{}, apiErr
	}
	_, root, _, apiErr := s.resolveProjectRoot(ctx, snapshot, projectID, "")
	if apiErr != nil {
		return removeWorktreeView{}, apiErr
	}
	runner, apiErr := s.worktreeRunner()
	if apiErr != nil {
		return removeWorktreeView{}, apiErr
	}
	items, err := runner.ListWorktrees(ctx, root)
	if err != nil {
		return removeWorktreeView{}, mapGitError(err, true)
	}
	var worktree *derbygit.Worktree
	for i := range items {
		if items[i].ID == worktreeID {
			worktree = &items[i]
			break
		}
	}
	if worktree == nil {
		return removeWorktreeView{}, notFoundError("worktree not found")
	}
	if worktree.IsMain {
		return removeWorktreeView{}, sourceInvalidRequest("the main worktree cannot be removed")
	}
	if checkBusy != nil {
		count, err := checkBusy(ctx, worktree.Path)
		if err != nil {
			return removeWorktreeView{}, &APIError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", Message: "could not check live sessions", Err: err}
		}
		if count > 0 {
			return removeWorktreeView{}, &APIError{Status: http.StatusConflict, Code: "worktree_busy", Message: fmt.Sprintf("worktree has %d live session(s); stop them first", count)}
		}
	}
	branchDeleted, err := runner.RemoveWorktree(ctx, root, *worktree, force, deleteBranch)
	if err != nil {
		var dirty *derbygit.WorktreeDirtyError
		if errors.As(err, &dirty) {
			return removeWorktreeView{}, &APIError{Status: http.StatusConflict, Code: "worktree_dirty", Message: fmt.Sprintf("worktree has %d modified and %d untracked item(s)", dirty.Modified, dirty.Untracked)}
		}
		switch {
		case errors.Is(err, derbygit.ErrWorktreeNotFound):
			return removeWorktreeView{}, notFoundError("worktree not found")
		case errors.Is(err, derbygit.ErrWorktreeConflict):
			return removeWorktreeView{}, sourceInvalidRequest("the main worktree cannot be removed")
		case errors.Is(err, derbygit.ErrRepositoryUnavailable):
			return removeWorktreeView{}, &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: gitFailureMessage(err)}
		default:
			return removeWorktreeView{}, gitServiceUnavailableError(err)
		}
	}
	s.InvalidateWorktrees()
	return removeWorktreeView{Removed: true, BranchDeleted: branchDeleted}, nil
}

func mapWorktreeCreateError(err error) *APIError {
	switch {
	case errors.Is(err, derbygit.ErrInvalidBranch), errors.Is(err, derbygit.ErrInvalidRef):
		return sourceInvalidRequest("invalid branch or base_ref")
	case errors.Is(err, derbygit.ErrWorktreeConflict):
		return &APIError{Status: http.StatusConflict, Code: "conflict", Message: "worktree or branch already exists"}
	case errors.Is(err, derbygit.ErrPathNotAllowed):
		return sourceInvalidRequest("worktree path is invalid")
	case errors.Is(err, derbygit.ErrRepositoryUnavailable):
		return &APIError{Status: http.StatusUnprocessableEntity, Code: "capability_unavailable", Message: gitFailureMessage(err)}
	default:
		return gitServiceUnavailableError(err)
	}
}
