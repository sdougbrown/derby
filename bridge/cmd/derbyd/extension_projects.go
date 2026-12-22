package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/domain"
)

func dispatchProjectRegister(_ context.Context, catalog *api.CatalogService, raw json.RawMessage) (any, *rpcError) {
	var p struct {
		ProjectID *string `json:"project_id"`
		RootPath  *string `json:"root_path"`
		Name      *string `json:"name"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, paramsError(err)
	}
	if p.ProjectID == nil || p.RootPath == nil {
		return missingReadParam("project_id and root_path")
	}
	name := ""
	if p.Name != nil {
		name = *p.Name
	}
	record, err := catalog.RegisterProject(*p.ProjectID, *p.RootPath, name)
	if err != nil {
		var validation domain.ValidationError
		switch {
		case errors.As(err, &validation):
			return nil, rpcErrorf(codeServerError, "invalid_request", "%s", validation.Message)
		case strings.Contains(err.Error(), "already registered"):
			return nil, rpcErrorf(codeServerError, "conflict", "%s", err)
		default:
			return nil, rpcErrorf(codeServerError, "service_unavailable", "%s", err)
		}
	}
	return map[string]any{
		"id":                  record.ProjectID,
		"name":                record.Name,
		"source_path_display": record.RootPath,
		"created_at":          record.CreatedAt,
		"updated_at":          record.UpdatedAt,
	}, nil
}
