package main

import (
	"encoding/json"
	"errors"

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
}

func (derbyExtension) Methods() []string { return []string{bindingsMethod, deleteMethod} }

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
