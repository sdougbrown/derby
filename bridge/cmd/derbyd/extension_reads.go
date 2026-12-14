package main

import (
	"context"
	"encoding/json"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/poo/wire/protocol"
)

type readMethod func(context.Context, *api.CatalogService, json.RawMessage) (any, *protocol.Error)

type projectParams struct {
	ProjectID *string `json:"project_id"`
}

type pageParams struct {
	PageSize  *int64 `json:"page_size"`
	PageToken string `json:"page_token"`
}

func (p pageParams) page(s *api.CatalogService) api.PageQuery {
	return s.PublishedPage(p.PageSize, p.PageToken)
}

func readWithParams[P any](run func(context.Context, *api.CatalogService, P) (any, *protocol.Error)) readMethod {
	return func(ctx context.Context, catalog *api.CatalogService, raw json.RawMessage) (any, *protocol.Error) {
		var p P
		if len(raw) == 0 {
			return missingReadParam("params")
		}
		if err := protocol.DecodeParams(raw, &p); err != nil {
			return nil, paramsError(err)
		}
		return run(ctx, catalog, p)
	}
}

func missingReadParam(name string) (any, *protocol.Error) {
	return nil, protocol.Errorf(protocol.CodeInvalidParams, protocol.DataInvalidParams, "%s is required", name)
}

func readReply(data any, err *api.APIError) (any, *protocol.Error) {
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeServerError, err.Code, "%s", err.Message)
	}
	return data, nil
}

func projectRead[R any](read func(*api.CatalogService, context.Context, string) (R, *api.APIError)) readMethod {
	return readWithParams(func(ctx context.Context, catalog *api.CatalogService, p projectParams) (any, *protocol.Error) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		return readReply(read(catalog, ctx, *p.ProjectID))
	})
}

func projectPage[R any](read func(*api.CatalogService, context.Context, string, api.PageQuery) (R, *api.APIError)) readMethod {
	return readWithParams(func(ctx context.Context, catalog *api.CatalogService, p struct {
		ProjectID *string `json:"project_id"`
		PageSize  *int64  `json:"page_size"`
		PageToken string  `json:"page_token"`
	}) (any, *protocol.Error) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		return readReply(read(catalog, ctx, *p.ProjectID, catalog.PublishedPage(p.PageSize, p.PageToken)))
	})
}

var projectReads = map[string]readMethod{
	"derby/projects.list": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p pageParams) (any, *protocol.Error) {
		return readReply(catalog.ListProjects(ctx, p.page(catalog)))
	}),
	"derby/projects.get":         projectRead((*api.CatalogService).Project),
	"derby/projects.status":      projectRead((*api.CatalogService).ProjectStatus),
	"derby/projects.list_ledger": projectPage((*api.CatalogService).ListProjectLedger),
	"derby/projects.get_ledger": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p struct {
		ProjectID *string `json:"project_id"`
		Date      *string `json:"date"`
	}) (any, *protocol.Error) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		if p.Date == nil {
			return missingReadParam("date")
		}
		return readReply(catalog.ProjectLedger(ctx, *p.ProjectID, *p.Date))
	}),
	"derby/projects.list_tasks":       projectPage((*api.CatalogService).ListProjectTasks),
	"derby/projects.list_automations": projectPage((*api.CatalogService).ListProjectAutomations),
}
