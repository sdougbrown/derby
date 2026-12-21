package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/protocol"
)

const (
	bindingsMethod = "derby/conversations.bindings"
	deleteMethod   = "derby/conversations.delete"
)

type derbyExtension struct {
	bindings *store.Bindings
	requests *admissions
	catalog  *api.CatalogService
	avenor   *avenorSurface
}

var catalogReads = []map[string]readMethod{projectReads, sourceReads, gitReads}
var catalogWrites = map[string]readMethod{
	"derby/projects.register": dispatchProjectRegister,
	"derby/source.patch":      dispatchSourcePatch,
}

func (d derbyExtension) Methods() []string {
	methods := []string{bindingsMethod, deleteMethod}
	if d.catalog != nil {
		for method := range catalogWrites {
			methods = append(methods, method)
		}
		for _, area := range catalogReads {
			for method := range area {
				methods = append(methods, method)
			}
		}
	}
	if d.avenor != nil {
		for method := range avenorWrites {
			methods = append(methods, method)
		}
		for method := range avenorReads {
			methods = append(methods, method)
		}
	}
	if d.catalog != nil || d.avenor != nil {
		slices.Sort(methods)
	}
	return methods
}

func (d derbyExtension) Capabilities() map[string]any {
	capabilities := map[string]any{"derby": map[string]int{"version": 1}}
	if d.avenor != nil {
		capabilities["derby.avenor"] = map[string]any{
			"version":   1,
			"hub":       d.avenor.hub != nil,
			"operator":  d.avenor.operator,
			"workflows": d.avenor.workflows.Root != "",
		}
	}
	return capabilities
}

type bindingView struct {
	SessionID string `json:"session_id"`
	ProjectID string `json:"project_id,omitempty"`
}

func (d derbyExtension) Dispatch(method string, raw json.RawMessage, notify wire.Notifier) (any, *protocol.Error) {
	switch method {
	case bindingsMethod:
		var p struct {
			SessionIDs []string `json:"session_ids"`
		}
		if err := protocol.DecodeParams(raw, &p); err != nil {
			return nil, paramsError(err)
		}
		if p.SessionIDs == nil || len(p.SessionIDs) > 500 {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, protocol.DataInvalidParams, "session_ids must be an array of at most 500 IDs")
		}
		lookup := d.bindings.View()
		rows := make([]bindingView, 0, len(p.SessionIDs))
		for _, id := range p.SessionIDs {
			if id == "" {
				return nil, protocol.Errorf(protocol.CodeServerError, "invalid_request", "session IDs must not be empty")
			}
			if row, ok := lookup(id); ok && !row.Deleted {
				rows = append(rows, bindingView{SessionID: id, ProjectID: row.ProjectID})
			}
		}
		return struct {
			Bindings []bindingView `json:"bindings"`
		}{rows}, nil
	case deleteMethod:
		var p struct {
			SessionID *string `json:"session_id"`
		}
		if err := protocol.DecodeParams(raw, &p); err != nil {
			return nil, paramsError(err)
		}
		if p.SessionID == nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, protocol.DataInvalidParams, "session_id is required")
		}
		done, ok := d.requests.begin()
		if !ok {
			return nil, protocol.Errorf(protocol.CodeServerError, "service_unavailable", "%s", errDraining)
		}
		defer done()
		known, err := d.bindings.Delete(*p.SessionID)
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeServerError, "service_unavailable", "persist tombstone: %v", err)
		}
		if !known {
			return nil, protocol.Errorf(protocol.CodeServerError, "not_found", "session not found")
		}
		return struct{}{}, nil
	default:
		if d.catalog != nil {
			if write := catalogWrites[method]; write != nil {
				done, ok := d.requests.begin()
				if !ok {
					return nil, protocol.Errorf(protocol.CodeServerError, "service_unavailable", "%s", errDraining)
				}
				defer done()
				return write(context.Background(), d.catalog, raw)
			}
			for _, area := range catalogReads {
				if read := area[method]; read != nil {
					// Poo's extension dispatch provides no context tied to socket disconnect.
					ctx, cancel := context.WithTimeout(context.Background(), d.catalog.ReadDeadline())
					defer cancel()
					return read(ctx, d.catalog, raw)
				}
			}
		}
		if d.avenor != nil {
			// Poo's extension dispatch provides no context tied to socket disconnect,
			// so every live read is bounded by its own deadline.
			ctx, cancel := context.WithTimeout(context.Background(), avenorReadTimeout)
			defer cancel()
			if write := avenorWrites[method]; write != nil {
				done, ok := d.requests.begin()
				if !ok {
					return nil, protocol.Errorf(protocol.CodeServerError, "service_unavailable", "%s", errDraining)
				}
				defer done()
				return write(ctx, d.avenor, raw, notify)
			}
			if read := avenorReads[method]; read != nil {
				return read(ctx, d.avenor, raw, notify)
			}
		}
		return nil, protocol.Errorf(protocol.CodeMethodNotFound, protocol.DataMethodNotFound, "no method %q", method)
	}
}

func paramsError(err error) *protocol.Error {
	var typed *protocol.ParamsError
	if errors.As(err, &typed) {
		return protocol.Errorf(protocol.CodeInvalidParams, typed.Code, "%s", typed.Message)
	}
	return protocol.Errorf(protocol.CodeInvalidParams, protocol.DataInvalidParams, "%s", err)
}
