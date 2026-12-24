package main

import (
	"context"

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
