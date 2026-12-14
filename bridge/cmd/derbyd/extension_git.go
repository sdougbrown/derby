package main

import (
	"context"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/poo/wire/protocol"
)

var gitReads = map[string]readMethod{
	"derby/git.status":   projectRead((*api.CatalogService).GitStatus),
	"derby/git.branches": projectRead((*api.CatalogService).GitBranches),
	"derby/git.log":      projectPage((*api.CatalogService).GitLog),
	"derby/git.diff": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p struct {
		ProjectID *string `json:"project_id"`
		Scope     *string `json:"scope"`
		Path      *string `json:"path"`
	}) (any, *protocol.Error) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		if p.Scope == nil {
			return missingReadParam("scope")
		}
		return readReply(catalog.GitDiff(ctx, *p.ProjectID, *p.Scope, p.Path))
	}),
}
