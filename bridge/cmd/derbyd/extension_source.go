package main

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/poo/wire/protocol"
)

type sourceSearchParams struct {
	ProjectID *string `json:"project_id"`
	Mode      *string `json:"mode"`
	Query     *string `json:"query"`
	Path      *string `json:"path"`
	FileGlob  *string `json:"file_glob"`
}

var sourceReads = map[string]readMethod{
	"derby/source.list": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p struct {
		ProjectID *string `json:"project_id"`
		Path      string  `json:"path"`
		PageSize  *int64  `json:"page_size"`
		PageToken string  `json:"page_token"`
	}) (any, *protocol.Error) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		return readReply(catalog.ListSource(ctx, *p.ProjectID, p.Path, catalog.PublishedPage(p.PageSize, p.PageToken)))
	}),
	"derby/source.read": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p struct {
		ProjectID *string `json:"project_id"`
		Path      *string `json:"path"`
	}) (any, *protocol.Error) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		if p.Path == nil {
			return missingReadParam("path")
		}
		return readReply(catalog.ReadSource(ctx, *p.ProjectID, *p.Path))
	}),
	"derby/source.search": dispatchSourceSearch,
}

func dispatchSourceSearch(ctx context.Context, catalog *api.CatalogService, raw json.RawMessage) (any, *protocol.Error) {
	var p sourceSearchParams
	if err := protocol.DecodeParams(raw, &p); err != nil {
		return nil, paramsError(err)
	}
	if p.ProjectID == nil {
		return missingReadParam("project_id")
	}
	if p.Mode == nil {
		return missingReadParam("mode")
	}
	if p.Query == nil {
		return missingReadParam("query")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, paramsError(err)
	}
	if err := catalog.CheckSearchBudget(compact.Len()); err != nil {
		return readReply(nil, err)
	}
	return readReply(catalog.SearchSource(ctx, *p.ProjectID, api.SearchSourceRequest{
		Mode: *p.Mode, Query: *p.Query, Path: p.Path, FileGlob: p.FileGlob,
	}))
}
