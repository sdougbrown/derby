package main

import (
	"context"
	"encoding/json"

	"github.com/sdougbrown/derby/bridge/internal/api"
)

type gitWorktreeParams struct {
	ProjectID  *string `json:"project_id"`
	WorktreeID *string `json:"worktree_id"`
}

func worktreeID(value *string) string {
	if value == nil || *value == "main" {
		return ""
	}
	return *value
}

var gitReads = map[string]readMethod{
	"derby/git.status": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p gitWorktreeParams) (any, *rpcError) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		return readReply(catalog.GitStatus(ctx, *p.ProjectID, worktreeID(p.WorktreeID)))
	}),
	"derby/git.branches": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p gitWorktreeParams) (any, *rpcError) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		return readReply(catalog.GitBranches(ctx, *p.ProjectID, worktreeID(p.WorktreeID)))
	}),
	"derby/git.log": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p struct {
		ProjectID  *string `json:"project_id"`
		WorktreeID *string `json:"worktree_id"`
		PageSize   *int64  `json:"page_size"`
		PageToken  string  `json:"page_token"`
	}) (any, *rpcError) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		return readReply(catalog.GitLog(ctx, *p.ProjectID, worktreeID(p.WorktreeID), catalog.PublishedPage(p.PageSize, p.PageToken)))
	}),
	"derby/git.diff": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p struct {
		ProjectID  *string `json:"project_id"`
		WorktreeID *string `json:"worktree_id"`
		Scope      *string `json:"scope"`
		Path       *string `json:"path"`
	}) (any, *rpcError) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		if p.Scope == nil {
			return missingReadParam("scope")
		}
		return readReply(catalog.GitDiff(ctx, *p.ProjectID, worktreeID(p.WorktreeID), *p.Scope, p.Path))
	}),
	"derby/git.worktrees": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p struct {
		ProjectID *string `json:"project_id"`
	}) (any, *rpcError) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		return readReply(catalog.GitWorktrees(ctx, *p.ProjectID))
	}),
}

type gitCreateWorktreeParams struct {
	ProjectID *string `json:"project_id"`
	Name      *string `json:"name"`
	Branch    *string `json:"branch"`
	BaseRef   *string `json:"base_ref"`
	RunHook   *bool   `json:"run_hook"`
}

func dispatchGitCreateWorktree(ctx context.Context, d derbyExtension, raw json.RawMessage) (any, *rpcError) {
	var p gitCreateWorktreeParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, paramsError(err)
	}
	if p.ProjectID == nil || p.Name == nil {
		return missingReadParam("project_id and name")
	}
	req := api.CreateWorktreeRequest{Name: *p.Name, RunHook: p.RunHook}
	if p.Branch != nil {
		if *p.Branch == "" {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "branch must not be empty")
		}
		req.Branch = *p.Branch
	}
	if p.BaseRef != nil {
		if *p.BaseRef == "" {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "base_ref must not be empty")
		}
		req.BaseRef = *p.BaseRef
	}
	worktree, apiErr := d.catalog.CreateWorktree(ctx, *p.ProjectID, req)
	if apiErr != nil {
		return readReply(nil, apiErr)
	}
	return map[string]any{"worktree": worktree}, nil
}

type gitRemoveWorktreeParams struct {
	ProjectID    *string `json:"project_id"`
	WorktreeID   *string `json:"worktree_id"`
	Force        *bool   `json:"force"`
	DeleteBranch *bool   `json:"delete_branch"`
}

func dispatchGitRemoveWorktree(ctx context.Context, d derbyExtension, raw json.RawMessage) (any, *rpcError) {
	var p gitRemoveWorktreeParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, paramsError(err)
	}
	if p.ProjectID == nil || p.WorktreeID == nil {
		return missingReadParam("project_id and worktree_id")
	}
	force := p.Force != nil && *p.Force
	deleteBranch := p.DeleteBranch != nil && *p.DeleteBranch
	if d.lockSessionCreation != nil {
		unlock := d.lockSessionCreation()
		defer unlock()
	}
	result, apiErr := d.catalog.RemoveWorktree(ctx, *p.ProjectID, *p.WorktreeID, force, deleteBranch, d.liveSessionsInDir)
	if apiErr != nil {
		return readReply(nil, apiErr)
	}
	return result, nil
}
