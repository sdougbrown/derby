package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/protocol"
)

const (
	avenorStatusMethod         = "derby/avenor.status"
	avenorRunsMethod           = "derby/avenor.runs"
	avenorRunEventsMethod      = "derby/avenor.run_events"
	avenorRunResultMethod      = "derby/avenor.run_result"
	avenorConversationsMethod  = "derby/avenor.conversations"
	avenorGroupsMethod         = "derby/avenor.groups"
	avenorGroupReadMethod      = "derby/avenor.group_read"
	avenorGroupPostMethod      = "derby/avenor.group_post"
	avenorGroupUpdateMethod    = "derby/avenor.group_update"
	avenorGroupCloseMethod     = "derby/avenor.group_close"
	avenorWorkflowsMethod      = "derby/avenor.workflows"
	avenorWorkflowInspect      = "derby/avenor.workflow_inspect"
	avenorWorkflowEventsMethod = "derby/avenor.workflow_events"
	avenorChangedMethod        = "derby/avenor.changed"
)

// The Avenor reads and writes add two data codes to Derby's addendum. The
// hub's version conflict is a refusal the client branches on, and a feature
// that is switched off or unreachable is not a server failure.
const (
	avenorCodeUnavailable     = "unavailable"
	avenorCodeVersionConflict = "version_conflict"
)

// Reasons carried in the message of an unavailable refusal, so a client can
// tell a missing setting from a broken one without parsing prose.
const (
	avenorReasonHubNotConfigured       = "hub-not-configured"
	avenorReasonHubUnreachable         = "hub-unreachable"
	avenorReasonOperatorNotConfigured  = "operator-not-configured"
	avenorReasonSocketsUnreadable      = "sockets-unreadable"
	avenorReasonWorkflowRootUnreadable = "workflow-root-unreadable"
	avenorReasonSupervisorFailed       = "supervisor-error"
)

// avenorReadTimeout bounds one dispatch: the hub allows itself five seconds
// per request, and the local reads are socket round trips.
const avenorReadTimeout = 10 * time.Second

// avenorSurface holds the Avenor read model a dispatch reaches: one sockets
// directory, an optional hub, a workflow root and the shared watcher.
type avenorSurface struct {
	socketsDir string
	hub        *avenor.Hub
	workflows  avenor.Workflows
	watcher    *avenor.Watcher
	operator   bool

	mu      sync.Mutex
	watches map[avenorWatchKey]*avenorWatch
}

type avenorMethod func(context.Context, *avenorSurface, json.RawMessage, wire.Notifier) (any, *protocol.Error)

var avenorReads = map[string]avenorMethod{
	avenorStatusMethod:         dispatchAvenorStatus,
	avenorRunsMethod:           dispatchAvenorRuns,
	avenorRunEventsMethod:      dispatchAvenorRunEvents,
	avenorRunResultMethod:      dispatchAvenorRunResult,
	avenorConversationsMethod:  dispatchAvenorConversations,
	avenorGroupsMethod:         dispatchAvenorGroups,
	avenorGroupReadMethod:      dispatchAvenorGroupRead,
	avenorWorkflowsMethod:      dispatchAvenorWorkflows,
	avenorWorkflowInspect:      dispatchAvenorWorkflowInspect,
	avenorWorkflowEventsMethod: dispatchAvenorWorkflowEvents,
}

var avenorWrites = map[string]avenorMethod{
	avenorGroupPostMethod:   dispatchAvenorGroupPost,
	avenorGroupUpdateMethod: dispatchAvenorGroupUpdate,
	avenorGroupCloseMethod:  dispatchAvenorGroupClose,
}

// newAvenorSurface builds the surface from resolved configuration. A broker
// URL makes the hub; local sockets and workflows are always readable.
func newAvenorSurface(cfg config.AvenorConfig) *avenorSurface {
	surface := &avenorSurface{
		socketsDir: cfg.SocketsDir,
		workflows:  avenor.Workflows{Root: cfg.WorkflowRoot},
		watcher:    avenor.NewWatcher(cfg.SocketsDir),
		operator:   cfg.OperatorConfigured(),
		watches:    map[avenorWatchKey]*avenorWatch{},
	}
	if cfg.HubConfigured() {
		surface.hub = &avenor.Hub{
			URL:           cfg.BrokerURL,
			ObserverToken: tokenReader(cfg.ObserverTokenFile),
			OperatorToken: tokenReader(cfg.OperatorTokenFile),
			Label:         "derby",
		}
	}
	return surface
}

// tokenReader resolves a credential when a request needs it. The file is
// validated as an owner-only regular file at startup and never read there, so
// a rotated token is picked up without a restart.
func tokenReader(path string) func() (string, error) {
	return func() (string, error) {
		if path == "" {
			return "", nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		token := strings.TrimSpace(string(data))
		clear(data)
		return token, nil
	}
}

func avenorDecode[P any](raw json.RawMessage) (P, *protocol.Error) {
	var p P
	if len(raw) == 0 || string(raw) == "null" {
		return p, nil
	}
	if err := protocol.DecodeParams(raw, &p); err != nil {
		return p, paramsError(err)
	}
	return p, nil
}

func avenorUnavailable(reason string, err error) *protocol.Error {
	if err != nil {
		return protocol.Errorf(protocol.CodeServerError, avenorCodeUnavailable, "%s: %v", reason, err)
	}
	return protocol.Errorf(protocol.CodeServerError, avenorCodeUnavailable, "%s", reason)
}

func avenorNotFound(message string) *protocol.Error {
	return protocol.Errorf(protocol.CodeServerError, "not_found", "%s", message)
}

func avenorInvalidParams(message string) *protocol.Error {
	return protocol.Errorf(protocol.CodeInvalidParams, protocol.DataInvalidParams, "%s", message)
}

// avenorHubError maps a hub refusal. A missing group is not_found, a summary
// version conflict keeps its data, and everything else means the hub could not
// answer.
func avenorHubError(err error) *protocol.Error {
	var hubErr *avenor.HubError
	if errors.As(err, &hubErr) {
		if hubErr.Status == 404 {
			return avenorNotFound(avenorText(hubErr.Error(), 512))
		}
		if hubErr.Conflict != nil {
			return avenorConflictError(hubErr.Conflict)
		}
	}
	return avenorUnavailable(avenorReasonHubUnreachable, err)
}

// avenorConflictError carries the current summary in the refusal. Poo's error
// data holds a code and a detail string only, so the detail is the conflict
// object's JSON, which is the one place a client can read it from.
func avenorConflictError(conflict *avenor.Conflict) *protocol.Error {
	message := "summary version conflict"
	payload, err := json.Marshal(conflict)
	if err != nil {
		return protocol.Errorf(protocol.CodeServerError, avenorCodeVersionConflict, "%s", message)
	}
	return &protocol.Error{
		Code:    protocol.CodeServerError,
		Message: message,
		Data: &protocol.ErrorData{
			Code:   avenorCodeVersionConflict,
			Detail: string(payload),
		},
	}
}

// avenorText bounds a hub or supervisor message before it reaches a response.
func avenorText(value string, max int) string {
	if len(value) <= max {
		return value
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

func avenorRunError(err error) *protocol.Error {
	switch {
	case errors.Is(err, avenor.ErrNotFound):
		return avenorNotFound("runtime not found")
	case errors.Is(err, avenor.ErrNoSupervisor):
		return avenorNotFound("no Avenor supervisor for that session")
	}
	var rpcErr *avenor.RPCError
	if errors.As(err, &rpcErr) {
		return avenorNotFound(avenorText(rpcErr.Error(), 512))
	}
	return avenorUnavailable(avenorReasonSupervisorFailed, err)
}

func dispatchAvenorStatus(ctx context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	if _, perr := avenorDecode[struct{}](raw); perr != nil {
		return nil, perr
	}
	var result avenorStatusView
	result.Local.SocketsDir = surface.socketsDir
	supervisors, err := avenor.Supervisors(surface.socketsDir)
	if err != nil {
		return nil, avenorUnavailable(avenorReasonSocketsUnreadable, err)
	}
	result.Local.Supervisors = supervisors
	result.Hub.Configured = surface.hub != nil
	if surface.hub != nil {
		if _, err := surface.hub.Groups(ctx, avenor.GroupListParams{Limit: 1}); err != nil {
			result.Hub.Error = avenorText(err.Error(), 512)
		} else {
			result.Hub.Reachable = true
		}
	}
	result.Operator.Configured = surface.operator
	result.Workflows.Root = surface.workflows.Root
	result.Workflows.Available = surface.workflows.Available()
	return result, nil
}

type avenorStatusView struct {
	Local struct {
		SocketsDir  string `json:"sockets_dir"`
		Supervisors int    `json:"supervisors"`
	} `json:"local"`
	Hub struct {
		Configured bool   `json:"configured"`
		Reachable  bool   `json:"reachable"`
		Error      string `json:"error,omitempty"`
	} `json:"hub"`
	Operator struct {
		Configured bool `json:"configured"`
	} `json:"operator"`
	Workflows struct {
		Root      string `json:"root"`
		Available bool   `json:"available"`
	} `json:"workflows"`
}

func dispatchAvenorRuns(ctx context.Context, surface *avenorSurface, raw json.RawMessage, notify wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[struct {
		SessionID *string `json:"session_id"`
		Watch     bool    `json:"watch"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if params.SessionID == nil || strings.TrimSpace(*params.SessionID) == "" {
		return nil, avenorInvalidParams("session_id is required")
	}
	sessionID := *params.SessionID
	if _, err := avenor.Supervisors(surface.socketsDir); err != nil {
		return nil, avenorUnavailable(avenorReasonSocketsUnreadable, err)
	}
	if params.Watch {
		surface.watch(sessionID, notify)
	}
	return avenor.RunsWithDecorator(ctx, surface.socketsDir, sessionID, func(run *avenor.Run) {
		owner := run.SessionID
		if owner == "" {
			owner = sessionID
		}
		if tool := surface.watcher.CurrentTool(owner, run.RuntimeID); tool != "" {
			run.CurrentTool = tool
		}
	}), nil
}

func dispatchAvenorRunEvents(ctx context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[struct {
		SessionID *string `json:"session_id"`
		RuntimeID *string `json:"runtime_id"`
		AfterSeq  int64   `json:"after_seq"`
		Limit     *int    `json:"limit"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if params.SessionID == nil || *params.SessionID == "" {
		return nil, avenorInvalidParams("session_id is required")
	}
	if params.RuntimeID == nil || *params.RuntimeID == "" {
		return nil, avenorInvalidParams("runtime_id is required")
	}
	limit := 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	page, err := avenor.RunEvents(ctx, surface.socketsDir, *params.SessionID, *params.RuntimeID, params.AfterSeq, limit)
	if err != nil {
		return nil, avenorRunError(err)
	}
	return page, nil
}

func dispatchAvenorRunResult(ctx context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[struct {
		SessionID *string `json:"session_id"`
		RuntimeID *string `json:"runtime_id"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if params.SessionID == nil || *params.SessionID == "" {
		return nil, avenorInvalidParams("session_id is required")
	}
	if params.RuntimeID == nil || *params.RuntimeID == "" {
		return nil, avenorInvalidParams("runtime_id is required")
	}
	out, err := avenor.RunResult(ctx, surface.socketsDir, *params.SessionID, *params.RuntimeID)
	if err != nil {
		return nil, avenorRunError(err)
	}
	return out, nil
}

type avenorConversationsView struct {
	Source        string                `json:"source"`
	HubError      string                `json:"hub_error,omitempty"`
	Conversations []avenor.Conversation `json:"conversations"`
}

func dispatchAvenorConversations(ctx context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	if _, perr := avenorDecode[struct{}](raw); perr != nil {
		return nil, perr
	}
	hubError := ""
	if surface.hub != nil {
		rows, err := surface.hub.Conversations(ctx)
		if err == nil {
			return avenorConversationsView{Source: "hub", Conversations: rows}, nil
		}
		hubError = avenorText(err.Error(), 512)
	}
	local, err := avenor.LocalConversations(ctx, surface.socketsDir)
	if err != nil {
		return nil, avenorUnavailable(avenorReasonSocketsUnreadable, err)
	}
	return avenorConversationsView{Source: "local", HubError: hubError, Conversations: local}, nil
}

type avenorGroupListParams struct {
	Scope         string `json:"scope"`
	IncludeClosed bool   `json:"include_closed"`
	Cursor        string `json:"cursor"`
	Limit         *int   `json:"limit"`
}

func (p avenorGroupListParams) hub() avenor.GroupListParams {
	limit := 0
	if p.Limit != nil {
		limit = *p.Limit
	}
	return avenor.GroupListParams{Scope: p.Scope, IncludeClosed: p.IncludeClosed, Cursor: p.Cursor, Limit: limit}
}

func dispatchAvenorGroups(ctx context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[avenorGroupListParams](raw)
	if perr != nil {
		return nil, perr
	}
	if surface.hub == nil {
		return nil, avenorUnavailable(avenorReasonHubNotConfigured, nil)
	}
	list, err := surface.hub.Groups(ctx, params.hub())
	if err != nil {
		return nil, avenorHubError(err)
	}
	return list, nil
}

func dispatchAvenorGroupRead(ctx context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[struct {
		Group    *string `json:"group"`
		Scope    string  `json:"scope"`
		AfterSeq int64   `json:"after_seq"`
		Limit    *int    `json:"limit"`
		Tail     bool    `json:"tail"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if params.Group == nil || strings.TrimSpace(*params.Group) == "" {
		return nil, avenorInvalidParams("group is required")
	}
	if surface.hub == nil {
		return nil, avenorUnavailable(avenorReasonHubNotConfigured, nil)
	}
	limit := 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	read, err := surface.hub.GroupRead(ctx, *params.Group, avenor.GroupReadParams{AfterSeq: params.AfterSeq, Limit: limit, Tail: params.Tail})
	if err != nil {
		return nil, avenorHubError(err)
	}
	return read, nil
}

func dispatchAvenorGroupPost(ctx context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[struct {
		Group         *string  `json:"group"`
		Message       *string  `json:"message"`
		Notify        []string `json:"notify"`
		NotifyMembers bool     `json:"notify_members"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if params.Group == nil || strings.TrimSpace(*params.Group) == "" {
		return nil, avenorInvalidParams("group is required")
	}
	if params.Message == nil || strings.TrimSpace(*params.Message) == "" {
		return nil, avenorInvalidParams("message is required")
	}
	if perr := surface.requireHub(); perr != nil {
		return nil, perr
	}
	if !surface.operator {
		return nil, avenorUnavailable(avenorReasonOperatorNotConfigured, nil)
	}
	result, err := surface.hub.GroupPost(ctx, *params.Group, *params.Message, params.Notify, params.NotifyMembers)
	if err != nil {
		if errors.Is(err, avenor.ErrOperatorNotConfigured) {
			return nil, avenorUnavailable(avenorReasonOperatorNotConfigured, nil)
		}
		return nil, avenorHubError(err)
	}
	return result, nil
}

func dispatchAvenorGroupUpdate(ctx context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[struct {
		Group           *string `json:"group"`
		Summary         *string `json:"summary"`
		ExpectedVersion *uint64 `json:"expected_version"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if params.Group == nil || strings.TrimSpace(*params.Group) == "" {
		return nil, avenorInvalidParams("group is required")
	}
	if params.Summary == nil {
		return nil, avenorInvalidParams("summary is required")
	}
	if params.ExpectedVersion == nil {
		return nil, avenorInvalidParams("expected_version is required")
	}
	if perr := surface.requireHub(); perr != nil {
		return nil, perr
	}
	if !surface.operator {
		return nil, avenorUnavailable(avenorReasonOperatorNotConfigured, nil)
	}
	read, err := surface.hub.GroupUpdate(ctx, *params.Group, *params.Summary, *params.ExpectedVersion)
	if err != nil {
		if errors.Is(err, avenor.ErrOperatorNotConfigured) {
			return nil, avenorUnavailable(avenorReasonOperatorNotConfigured, nil)
		}
		return nil, avenorHubError(err)
	}
	return read, nil
}

func dispatchAvenorGroupClose(ctx context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[struct {
		Group  *string `json:"group"`
		Reason string  `json:"reason"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if params.Group == nil || strings.TrimSpace(*params.Group) == "" {
		return nil, avenorInvalidParams("group is required")
	}
	if perr := surface.requireHub(); perr != nil {
		return nil, perr
	}
	if !surface.operator {
		return nil, avenorUnavailable(avenorReasonOperatorNotConfigured, nil)
	}
	read, err := surface.hub.GroupClose(ctx, *params.Group, params.Reason)
	if err != nil {
		if errors.Is(err, avenor.ErrOperatorNotConfigured) {
			return nil, avenorUnavailable(avenorReasonOperatorNotConfigured, nil)
		}
		return nil, avenorHubError(err)
	}
	return read, nil
}

func (s *avenorSurface) requireHub() *protocol.Error {
	if s.hub == nil {
		return avenorUnavailable(avenorReasonHubNotConfigured, nil)
	}
	return nil
}

func dispatchAvenorWorkflows(_ context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[struct {
		Limit *int `json:"limit"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	limit := 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	list, err := surface.workflows.List(limit)
	if err != nil {
		return nil, avenorUnavailable(avenorReasonWorkflowRootUnreadable, err)
	}
	return list, nil
}

func dispatchAvenorWorkflowInspect(_ context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[struct {
		WorkflowID *string `json:"workflow_id"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if params.WorkflowID == nil || *params.WorkflowID == "" {
		return nil, avenorInvalidParams("workflow_id is required")
	}
	detail, err := surface.workflows.Inspect(*params.WorkflowID)
	if err != nil {
		return nil, avenorWorkflowError(err)
	}
	return detail, nil
}

func dispatchAvenorWorkflowEvents(ctx context.Context, surface *avenorSurface, raw json.RawMessage, _ wire.Notifier) (any, *protocol.Error) {
	params, perr := avenorDecode[struct {
		WorkflowID *string `json:"workflow_id"`
		AfterSeq   int64   `json:"after_seq"`
		Limit      *int    `json:"limit"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if params.WorkflowID == nil || *params.WorkflowID == "" {
		return nil, avenorInvalidParams("workflow_id is required")
	}
	limit := 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	page, err := surface.workflows.Events(*params.WorkflowID, params.AfterSeq, limit)
	if err != nil {
		return nil, avenorWorkflowError(err)
	}
	return page, nil
}

func avenorWorkflowError(err error) *protocol.Error {
	switch {
	case errors.Is(err, avenor.ErrWorkflowNotFound):
		return avenorNotFound("workflow not found")
	case errors.Is(err, avenor.ErrInvalidWorkflowID), errors.Is(err, avenor.ErrUnsafeWorkflowPath):
		return avenorInvalidParams(err.Error())
	}
	return avenorUnavailable(avenorReasonWorkflowRootUnreadable, err)
}

// avenorWatchKey names one connection's watch on one session. The notifier is
// the connection's own value, so a repeat runs call on the same connection and
// session finds the registration already there instead of stacking a second.
type avenorWatchKey struct {
	notifier  wire.Notifier
	sessionID string
}

type avenorWatch struct {
	surface   *avenorSurface
	notifier  wire.Notifier
	sessionID string
	live      atomic.Bool
	cancel    func()
}

// avenorWatchKeyFor refuses a notifier that cannot be compared, because such a
// value cannot name a registration and nothing can be deduplicated.
func avenorWatchKeyFor(notifier wire.Notifier, sessionID string) (avenorWatchKey, bool) {
	if notifier == nil {
		return avenorWatchKey{}, false
	}
	value := reflect.ValueOf(notifier)
	if !value.IsValid() || !value.Type().Comparable() {
		return avenorWatchKey{}, false
	}
	return avenorWatchKey{notifier: notifier, sessionID: sessionID}, true
}

func (s *avenorSurface) watch(sessionID string, notifier wire.Notifier) {
	key, ok := avenorWatchKeyFor(notifier, sessionID)
	if !ok || s.watcher == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watches == nil {
		s.watches = map[avenorWatchKey]*avenorWatch{}
	}
	if _, exists := s.watches[key]; exists {
		return
	}
	entry := &avenorWatch{surface: s, notifier: notifier, sessionID: sessionID}
	entry.live.Store(true)
	entry.cancel = s.watcher.Watch(sessionID, entry.fire)
	s.watches[key] = entry
}

func (w *avenorWatch) fire() {
	if !w.live.Load() {
		return
	}
	if err := w.notifier.Notify(avenorChangedMethod, avenorChangedParams{SessionID: w.sessionID}); err != nil {
		w.drop()
	}
}

// drop retires the registration the first time a notify fails: the connection
// that asked for the hints is gone, and the watcher's subscription should not
// outlive it.
func (w *avenorWatch) drop() {
	if !w.live.CompareAndSwap(true, false) {
		return
	}
	w.surface.mu.Lock()
	key, ok := avenorWatchKeyFor(w.notifier, w.sessionID)
	if ok && w.surface.watches[key] == w {
		delete(w.surface.watches, key)
	}
	w.surface.mu.Unlock()
	if w.cancel != nil {
		w.cancel()
	}
}

type avenorChangedParams struct {
	SessionID string `json:"session_id"`
}
