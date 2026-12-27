package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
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
	reads               *readState
	bindings            *store.Bindings
	requests            *admissions
	catalog             *api.CatalogService
	avenor              *avenorSurface
	engine              *harness.Manager
	room                *roomSurface
	catalogSurface      *harnessCatalogSurface
	node                *nodeSurface
	sessionDir          func(context.Context, string) string
	sessionExists       func(context.Context, string) (bool, error)
	harnessAvailable    func() bool
	liveSessionsInDir   func(context.Context, string) (int, error)
	lockSessionCreation func() func()
}

var catalogReads = []map[string]readMethod{projectReads, sourceReads, gitReads}

type catalogWriteMethod func(context.Context, derbyExtension, json.RawMessage) (any, *rpcError)

var catalogWrites = map[string]catalogWriteMethod{
	"derby/projects.register": func(ctx context.Context, d derbyExtension, raw json.RawMessage) (any, *rpcError) {
		return dispatchProjectRegister(ctx, d.catalog, raw)
	},
	"derby/source.patch": func(ctx context.Context, d derbyExtension, raw json.RawMessage) (any, *rpcError) {
		return dispatchSourcePatch(ctx, d.catalog, raw)
	},
	"derby/git.create_worktree": dispatchGitCreateWorktree,
	"derby/git.remove_worktree": dispatchGitRemoveWorktree,
}

func (d derbyExtension) Methods() []string {
	methods := []string{bindingsMethod, deleteMethod}
	if d.reads != nil {
		methods = append(methods, markReadMethod)
	}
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
	if d.reads != nil {
		capabilities["derby.readState"] = map[string]int{"version": 1}
	}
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
	CompletionID string `json:"completion_id,omitempty"`
	Unread       *bool  `json:"unread,omitempty"`
	SessionID    string `json:"session_id"`
	ProjectID    string `json:"project_id,omitempty"`
	Harness      string `json:"harness,omitempty"`
	Placement    string `json:"placement,omitempty"`
	RoomID       string `json:"room_id,omitempty"`
	WorktreeID   string `json:"worktree_id,omitempty"`
	WorktreeName string `json:"worktree_name,omitempty"`
	WorktreeGone bool   `json:"worktree_gone,omitempty"`
}

func canonicalizeWorktreeIndex(loaded []api.ProjectWorktrees) []api.ProjectWorktrees {
	canonical := make([]api.ProjectWorktrees, len(loaded))
	for i := range loaded {
		items := make([]derbygit.Worktree, len(loaded[i].Items))
		copy(items, loaded[i].Items)
		for j := range items {
			items[j].Path = derbygit.CanonicalWorktreePath(items[j].Path)
		}
		canonical[i] = api.ProjectWorktrees{
			ProjectID: loaded[i].ProjectID,
			RootPath:  derbygit.CanonicalWorktreePath(loaded[i].RootPath),
			Items:     items,
		}
	}
	return canonical
}

func matchWorktreeCheckout(projects []api.ProjectWorktrees, canonicalDir string) (string, *derbygit.Worktree, bool) {
	for i := range projects {
		project := &projects[i]
		if project.RootPath == canonicalDir {
			return project.ProjectID, nil, true
		}
	}
	for i := range projects {
		project := &projects[i]
		for j := range project.Items {
			worktree := &project.Items[j]
			if worktree.IsMain || worktree.Path != canonicalDir {
				continue
			}
			return project.ProjectID, worktree, true
		}
	}
	return "", nil, false
}

func projectWorktree(projects []api.ProjectWorktrees, projectID, canonicalDir string) (string, *derbygit.Worktree) {
	for i := range projects {
		project := &projects[i]
		if project.ProjectID != projectID {
			continue
		}
		for j := range project.Items {
			worktree := &project.Items[j]
			if worktree.IsMain || worktree.Path != canonicalDir {
				continue
			}
			return project.RootPath, worktree
		}
		return project.RootPath, nil
	}
	return "", nil
}

func worktreeDirGone(worktree *derbygit.Worktree, dir string) bool {
	if worktree != nil && worktree.Prunable {
		return true
	}
	_, err := os.Stat(dir)
	return err != nil && os.IsNotExist(err)
}

func truncateWorktreeLabel(label string) string {
	runes := []rune(label)
	if len(runes) > 128 {
		return string(runes[:128])
	}
	return label
}

func worktreeLabel(worktree derbygit.Worktree) string {
	label := worktree.Branch
	if label == "" {
		label = worktree.Name
	}
	return truncateWorktreeLabel(label)
}

func (d derbyExtension) Dispatch(method string, raw json.RawMessage, notify notifier) (any, *rpcError) {
	switch method {
	case markReadMethod:
		return d.reads.mark(raw)
	case bindingsMethod:
		var p struct {
			IncludeReadState bool     `json:"include_read_state"`
			SessionIDs       []string `json:"session_ids"`
		}
		if err := decodeParams(raw, &p); err != nil {
			return nil, paramsError(err)
		}
		if p.SessionIDs == nil || len(p.SessionIDs) > 500 {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "session_ids must be an array of at most 500 IDs")
		}
		lookup := d.bindings.View()
		if p.IncludeReadState {
			d.reads.watch(notify, true)
		}
		lookupCtx, cancelLookup := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelLookup()
		var index []api.ProjectWorktrees
		indexLoaded := false
		worktrees := func() []api.ProjectWorktrees {
			if indexLoaded {
				return index
			}
			indexLoaded = true
			if d.catalog == nil {
				return nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			loaded, apiErr := d.catalog.RegisteredWorktrees(ctx)
			if apiErr != nil {
				return nil
			}
			index = canonicalizeWorktreeIndex(loaded)
			return index
		}
		rows := make([]bindingView, 0, len(p.SessionIDs))
		for _, id := range p.SessionIDs {
			if id == "" {
				return nil, rpcErrorf(codeServerError, "invalid_request", "session IDs must not be empty")
			}
			row, bound := lookup(id)
			if bound && row.Deleted {
				continue
			}
			dir := ""
			if bound && row.Dir != "" {
				dir, _ = validateObservedSessionDir(row.Dir)
			} else if d.sessionDir != nil {
				dir = d.sessionDir(lookupCtx, id)
			}
			if !bound && dir == "" {
				continue
			}
			view := bindingView{SessionID: id}
			if p.IncludeReadState && d.reads != nil {
				d.reads.fill(&view)
			}
			if bound {
				view.ProjectID = row.ProjectID
				view.Harness = row.Harness
				view.Placement = row.Placement
				view.RoomID = row.RoomID
			}
			if dir != "" {
				if view.ProjectID == "" {
					if projectID, worktree, ok := matchWorktreeCheckout(worktrees(), dir); ok {
						view.ProjectID = projectID
						if worktree != nil {
							view.WorktreeID = worktree.ID
							view.WorktreeName = worktreeLabel(*worktree)
							view.WorktreeGone = worktreeDirGone(worktree, dir)
						}
					}
				} else {
					root, worktree := projectWorktree(worktrees(), view.ProjectID, dir)
					if worktree != nil {
						view.WorktreeID = worktree.ID
						view.WorktreeName = worktreeLabel(*worktree)
						view.WorktreeGone = worktreeDirGone(worktree, dir)
					} else if bound && root != "" && root != dir {
						if _, err := os.Stat(dir); err != nil && os.IsNotExist(err) {
							view.WorktreeGone = true
							view.WorktreeName = truncateWorktreeLabel(filepath.Base(dir))
						}
					}
				}
			}
			if !bound && view.ProjectID == "" {
				continue
			}
			rows = append(rows, view)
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
				return write(context.Background(), d, raw)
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
