package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/harness"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const (
	bindingsMethod = "derby/conversations.bindings"
	deleteMethod   = "derby/conversations.delete"
)

const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
	codeServerError    = -32000
	codeNotInitialized = -32002
	dataParseError     = "parse_error"
	dataInvalidRequest = "invalid_request"
	dataMethodNotFound = "method_not_found"
	dataInvalidParams  = "invalid_params"
	dataNotInitialized = "not_initialized"
	dataUnknownField   = "unknown_field"
)

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return e.Message }

type rpcErrorData struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

func rpcErrorf(code int, dataCode, format string, args ...any) *rpcError {
	message := fmt.Sprintf(format, args...)
	data, _ := json.Marshal(rpcErrorData{Code: dataCode, Detail: message})
	return &rpcError{Code: code, Message: message, Data: data}
}

type notifier interface {
	Notify(method string, params any) error
}

type rpcParamsError struct {
	Code    string
	Message string
	Field   string
}

func (e *rpcParamsError) Error() string { return e.Message }

func decodeParams(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return nil
	}
	if isJSONNull(raw) {
		return &rpcParamsError{Code: dataInvalidParams, Message: "the params are null"}
	}
	if err := checkParams(raw, reflect.TypeOf(v), ""); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &rpcParamsError{Code: dataInvalidParams, Message: err.Error()}
	}
	return nil
}

func checkParams(raw json.RawMessage, shape reflect.Type, path string) *rpcParamsError {
	if isJSONNull(raw) {
		name := path
		if name == "" {
			name = "params"
		}
		return &rpcParamsError{Code: dataInvalidParams, Message: fmt.Sprintf("the field %q is null", name)}
	}
	for shape != nil && shape.Kind() == reflect.Pointer {
		shape = shape.Elem()
	}
	if shape == nil {
		return nil
	}
	switch shape.Kind() {
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil
		}
		known := jsonFields(shape)
		for name, value := range fields {
			field, ok := known[name]
			if !ok {
				return &rpcParamsError{
					Code:    dataUnknownField,
					Message: fmt.Sprintf("json: unknown field %q", name),
					Field:   name,
				}
			}
			if err := checkParams(value, field, joinPath(path, name)); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil
		}
		for i, item := range items {
			if err := checkParams(item, shape.Elem(), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case reflect.Map:
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil
		}
		for name, value := range entries {
			if err := checkParams(value, shape.Elem(), joinPath(path, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func jsonFields(shape reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type, shape.NumField())
	for i := 0; i < shape.NumField(); i++ {
		field := shape.Field(i)
		tag := field.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name == "" {
			name = field.Name
		}
		fields[name] = field.Type
	}
	return fields
}

func joinPath(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func isJSONNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

type derbyExtension struct {
	bindings         *store.Bindings
	requests         *admissions
	catalog          *api.CatalogService
	avenor           *avenorSurface
	engine           *harness.Manager
	room             *roomSurface
	catalogSurface   *harnessCatalogSurface
	node             *nodeSurface
	sessionExists    func(context.Context, string) (bool, error)
	harnessAvailable func() bool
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
	if d.node != nil {
		methods = append(methods, nodeInfoMethod)
	}
	if d.catalogSurface != nil || d.engine != nil {
		methods = append(methods, harnessModelsMethod, harnessUsageMethod)
	}
	if d.room != nil {
		for method := range roomReads {
			methods = append(methods, method)
		}
		for method := range roomWrites {
			methods = append(methods, method)
		}
	}
	if d.catalog != nil || d.avenor != nil || d.node != nil || d.catalogSurface != nil || d.engine != nil || d.room != nil {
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
	if d.node != nil {
		capabilities["derby.node"] = map[string]any{"version": 1}
	}
	if d.engine != nil {
		if harnesses := d.availableHarnesses(); len(harnesses) > 0 {
			capabilities["derby.harness"] = map[string]any{
				"version":   1,
				"harnesses": harnesses,
				"models":    true,
				"usage":     slices.Contains(harnesses, harness.HarnessAgy),
			}
		}
	}
	if d.room != nil {
		capabilities["derby.room"] = map[string]any{"version": 1}
	}
	return capabilities
}

type bindingView struct {
	SessionID string `json:"session_id"`
	ProjectID string `json:"project_id,omitempty"`
	Harness   string `json:"harness,omitempty"`
	Placement string `json:"placement,omitempty"`
	RoomID    string `json:"room_id,omitempty"`
}

func (d derbyExtension) Dispatch(method string, raw json.RawMessage, notify notifier) (any, *rpcError) {
	switch method {
	case bindingsMethod:
		var p struct {
			SessionIDs []string `json:"session_ids"`
		}
		if err := decodeParams(raw, &p); err != nil {
			return nil, paramsError(err)
		}
		if p.SessionIDs == nil || len(p.SessionIDs) > 500 {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "session_ids must be an array of at most 500 IDs")
		}
		lookup := d.bindings.View()
		rows := make([]bindingView, 0, len(p.SessionIDs))
		for _, id := range p.SessionIDs {
			if id == "" {
				return nil, rpcErrorf(codeServerError, "invalid_request", "session IDs must not be empty")
			}
			if row, ok := lookup(id); ok && !row.Deleted {
				rows = append(rows, bindingView{SessionID: id, ProjectID: row.ProjectID, Harness: row.Harness, Placement: row.Placement, RoomID: row.RoomID})
			}
		}
		return struct {
			Bindings []bindingView `json:"bindings"`
		}{rows}, nil
	case deleteMethod:
		var p struct {
			SessionID *string `json:"session_id"`
		}
		if err := decodeParams(raw, &p); err != nil {
			return nil, paramsError(err)
		}
		if p.SessionID == nil {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "session_id is required")
		}
		done, ok := d.requests.begin()
		if !ok {
			return nil, rpcErrorf(codeServerError, "service_unavailable", "%s", errDraining)
		}
		defer done()
		known, err := d.bindings.Delete(*p.SessionID)
		if err != nil {
			return nil, rpcErrorf(codeServerError, "service_unavailable", "persist tombstone: %v", err)
		}
		if !known {
			exists := false
			if d.sessionExists != nil {
				exists, err = d.sessionExists(context.Background(), *p.SessionID)
				if err != nil {
					return nil, rpcErrorf(codeServerError, "service_unavailable", "verify session: %v", err)
				}
			}
			if !exists {
				return nil, rpcErrorf(codeServerError, "not_found", "session not found")
			}
			if err := d.bindings.Hide(*p.SessionID); err != nil {
				return nil, rpcErrorf(codeServerError, "service_unavailable", "persist tombstone: %v", err)
			}
		}
		return struct{}{}, nil
	case harnessModelsMethod:
		ctx, cancel := context.WithTimeout(context.Background(), harnessCatalogCallTimeout)
		defer cancel()
		return dispatchHarnessModels(ctx, d.catalogSurface, raw)
	case harnessUsageMethod:
		ctx, cancel := context.WithTimeout(context.Background(), harnessCatalogCallTimeout)
		defer cancel()
		return dispatchHarnessUsage(ctx, d.catalogSurface, raw)
	default:
		if d.room != nil {
			if read := roomReads[method]; read != nil {
				ctx, cancel := context.WithTimeout(context.Background(), roomReadTimeout)
				defer cancel()
				return read(ctx, d.room, raw, notify)
			}
			if write := roomWrites[method]; write != nil {
				done, ok := d.requests.begin()
				if !ok {
					return nil, rpcErrorf(codeServerError, "service_unavailable", "%s", errDraining)
				}
				defer done()
				ctx, cancel := context.WithTimeout(context.Background(), roomWriteTimeout)
				defer cancel()
				return write(ctx, d.room, raw, notify)
			}
		}
		if d.catalog != nil {
			if write := catalogWrites[method]; write != nil {
				done, ok := d.requests.begin()
				if !ok {
					return nil, rpcErrorf(codeServerError, "service_unavailable", "%s", errDraining)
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
					return nil, rpcErrorf(codeServerError, "service_unavailable", "%s", errDraining)
				}
				defer done()
				return write(ctx, d.avenor, raw, notify)
			}
			if read := avenorReads[method]; read != nil {
				return read(ctx, d.avenor, raw, notify)
			}
		}
		if d.node != nil && method == nodeInfoMethod {
			ctx, cancel := context.WithTimeout(context.Background(), nodeReadTimeout)
			defer cancel()
			return dispatchNodeInfo(ctx, d.node, raw)
		}
		return nil, rpcErrorf(codeMethodNotFound, dataMethodNotFound, "no method %q", method)
	}
}

func paramsError(err error) *rpcError {
	var typed *rpcParamsError
	if errors.As(err, &typed) {
		return rpcErrorf(codeInvalidParams, typed.Code, "%s", typed.Message)
	}
	return rpcErrorf(codeInvalidParams, dataInvalidParams, "%s", err)
}
