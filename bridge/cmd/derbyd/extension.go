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
		slices.Sort(methods)
	}
	return methods
}

func (derbyExtension) Capabilities() map[string]any {
	return map[string]any{"derby": map[string]int{"version": 1}}
}

type bindingView struct {
	SessionID string `json:"session_id"`
	ProjectID string `json:"project_id,omitempty"`
}

func (d derbyExtension) Dispatch(method string, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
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
