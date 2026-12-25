package main

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/sdougbrown/derby/bridge/internal/api"
)

type sourceSearchParams struct {
	ProjectID  *string `json:"project_id"`
	WorktreeID *string `json:"worktree_id"`
	Mode       *string `json:"mode"`
	Query      *string `json:"query"`
	Path       *string `json:"path"`
	FileGlob   *string `json:"file_glob"`
}

var sourceReads = map[string]readMethod{
	"derby/source.list": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p struct {
		ProjectID  *string `json:"project_id"`
		WorktreeID *string `json:"worktree_id"`
		Path       string  `json:"path"`
		PageSize   *int64  `json:"page_size"`
		PageToken  string  `json:"page_token"`
	}) (any, *rpcError) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		return readReply(catalog.ListSource(ctx, *p.ProjectID, worktreeID(p.WorktreeID), p.Path, catalog.PublishedPage(p.PageSize, p.PageToken)))
	}),
	"derby/source.read": readWithParams(func(ctx context.Context, catalog *api.CatalogService, p struct {
		ProjectID  *string `json:"project_id"`
		WorktreeID *string `json:"worktree_id"`
		Path       *string `json:"path"`
	}) (any, *rpcError) {
		if p.ProjectID == nil {
			return missingReadParam("project_id")
		}
		if p.Path == nil {
			return missingReadParam("path")
		}
		return readReply(catalog.ReadSource(ctx, *p.ProjectID, worktreeID(p.WorktreeID), *p.Path))
	}),
	"derby/source.search": dispatchSourceSearch,
}

func dispatchSourceSearch(ctx context.Context, catalog *api.CatalogService, raw json.RawMessage) (any, *rpcError) {
	var p sourceSearchParams
	if err := decodeParams(raw, &p); err != nil {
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
	if err := catalog.CheckRequestBudget(compact.Len()); err != nil {
		return readReply(nil, err)
	}
	return readReply(catalog.SearchSource(ctx, *p.ProjectID, worktreeID(p.WorktreeID), api.SearchSourceRequest{
		Mode: *p.Mode, Query: *p.Query, Path: p.Path, FileGlob: p.FileGlob,
	}))
}

func dispatchSourcePatch(ctx context.Context, catalog *api.CatalogService, raw json.RawMessage) (any, *rpcError) {
	var p struct {
		ProjectID      *string `json:"project_id"`
		WorktreeID     *string `json:"worktree_id"`
		Path           *string `json:"path"`
		OriginalSHA256 *string `json:"original_sha256"`
		NewText        *string `json:"new_text"`
		Key            *string `json:"idempotency_key"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, paramsError(err)
	}
	if p.ProjectID == nil || p.Path == nil || p.OriginalSHA256 == nil || p.NewText == nil || p.Key == nil {
		return missingReadParam("project_id, path, original_sha256, new_text and idempotency_key")
	}
	if err := checkWriteBudget(catalog, raw); err != nil {
		return readReply(nil, err)
	}
	return mutationResult(catalog.PatchSource(ctx, *p.ProjectID, *p.Key, api.PatchSourceFileRequest{Path: *p.Path, OriginalSHA256: *p.OriginalSHA256, NewText: *p.NewText, WorktreeID: worktreeID(p.WorktreeID)}))
}

func checkWriteBudget(catalog *api.CatalogService, raw json.RawMessage) *api.APIError {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields) // Already structurally decoded.
	size := 2                        // Object braces.
	first := true
	for key, value := range fields {
		if key == "idempotency_key" {
			continue
		}
		var compact bytes.Buffer
		_ = json.Compact(&compact, value)
		if !first {
			size++
		}
		first = false
		size += len(key) + 3 + compact.Len() // Quotes and colon; keys are fixed ASCII.
	}
	return catalog.CheckRequestBudget(size)
}

func mutationResult(reply api.MutationReply, err *api.APIError) (any, *rpcError) {
	if err != nil {
		return readReply(nil, err)
	}
	data, replayed := reply.Data()
	var result map[string]json.RawMessage
	if err := json.Unmarshal(data, &result); err != nil || result == nil {
		return nil, rpcErrorf(codeInternalError, "internal_error", "invalid stored mutation result")
	}
	result["idempotency_replayed"], _ = json.Marshal(replayed)
	return result, nil
}
