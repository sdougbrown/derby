package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/room"
)

const (
	roomListMethod             = "derby/room.list"
	roomCreateMethod           = "derby/room.create"
	roomGetMethod              = "derby/room.get"
	roomAddHeadMethod          = "derby/room.add_head"
	roomRemoveHeadMethod       = "derby/room.remove_head"
	roomSendMethod             = "derby/room.send"
	roomAbortMethod            = "derby/room.abort"
	roomAnswerPermissionMethod = "derby/room.answer_permission"
	roomDeleteMethod           = "derby/room.delete"

	roomReadTimeout  = 10 * time.Second
	roomWriteTimeout = 2 * time.Minute
)

type roomSurface struct {
	manager *room.Manager
	gate    *sessionGate
}

func newRoomSurface(manager *room.Manager, gate *sessionGate) *roomSurface {
	return &roomSurface{manager: manager, gate: gate}
}

func (s *roomSurface) unwatch(notify notifier) {
	if s == nil || s.manager == nil || notify == nil {
		return
	}
	s.manager.Unwatch(notify)
}

type roomMethod func(context.Context, *roomSurface, json.RawMessage, notifier) (any, *rpcError)

var roomReads = map[string]roomMethod{
	roomListMethod: dispatchRoomList,
	roomGetMethod:  dispatchRoomGet,
}

var roomWrites = map[string]roomMethod{
	roomCreateMethod:           dispatchRoomCreate,
	roomAddHeadMethod:          dispatchRoomAddHead,
	roomRemoveHeadMethod:       dispatchRoomRemoveHead,
	roomSendMethod:             dispatchRoomSend,
	roomAbortMethod:            dispatchRoomAbort,
	roomAnswerPermissionMethod: dispatchRoomAnswerPermission,
	roomDeleteMethod:           dispatchRoomDelete,
}

func roomRPCError(err *room.EngineError) *rpcError {
	if err == nil {
		return nil
	}
	return rpcErrorf(err.Code, err.DataCode, "%s", err.Message)
}

func roomTarget(notify notifier) room.Target {
	if notify == nil {
		return nil
	}
	return notify
}

func dispatchRoomList(_ context.Context, surface *roomSurface, raw json.RawMessage, _ notifier) (any, *rpcError) {
	var params struct{}
	if err := decodeParams(raw, &params); err != nil {
		return nil, paramsError(err)
	}
	if surface == nil || surface.manager == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "rooms are unavailable")
	}
	rooms := surface.manager.List()
	if rooms == nil {
		rooms = []room.Summary{}
	}
	return struct {
		Rooms []room.Summary `json:"rooms"`
	}{Rooms: rooms}, nil
}

type roomCreateParams struct {
	Name           string          `json:"name"`
	WorkingDir     *string         `json:"working_dir"`
	Heads          []room.HeadSpec `json:"heads"`
	MaxDepth       *int            `json:"max_depth"`
	MaxAuto        *int            `json:"max_auto"`
	ParallelFanout bool            `json:"parallel_fanout"`
}

func dispatchRoomCreate(ctx context.Context, surface *roomSurface, raw json.RawMessage, _ notifier) (any, *rpcError) {
	var params roomCreateParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, paramsError(err)
	}
	if surface == nil || surface.manager == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "rooms are unavailable")
	}
	if params.WorkingDir == nil || *params.WorkingDir == "" {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "working_dir is required")
	}
	if surface.gate == nil {
		return nil, rpcErrorf(codeServerError, "service_unavailable", "session gate is unavailable")
	}
	maxDepth := 0
	if params.MaxDepth != nil {
		if *params.MaxDepth <= 0 {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "max_depth must be positive")
		}
		maxDepth = *params.MaxDepth
	}
	maxAuto := 0
	if params.MaxAuto != nil {
		if *params.MaxAuto <= 0 {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "max_auto must be positive")
		}
		maxAuto = *params.MaxAuto
	}
	surface.gate.publication.Lock()
	projectID, dir, workspace, resolveErr := surface.gate.resolveWorkingDir(*params.WorkingDir)
	var releaseClaim func()
	if resolveErr == nil {
		releaseClaim = surface.gate.claimDir(dir)
	}
	surface.gate.publication.Unlock()
	if resolveErr != nil {
		return nil, resolveErr
	}
	defer releaseClaim()
	detail, createErr := surface.manager.Create(ctx, room.CreateRequest{
		Name:           params.Name,
		ProjectID:      projectID,
		WorkingDir:     dir,
		Heads:          params.Heads,
		MaxDepth:       maxDepth,
		MaxAuto:        maxAuto,
		ParallelFanout: params.ParallelFanout,
	})
	if createErr != nil {
		cleanupWorkspace(workspace)
		return nil, roomRPCError(createErr)
	}
	return struct {
		Room room.Detail `json:"room"`
	}{Room: detail}, nil
}

type roomGetParams struct {
	RoomID   string `json:"room_id"`
	AfterSeq int64  `json:"after_seq"`
	Limit    int    `json:"limit"`
	Watch    bool   `json:"watch"`
}

func dispatchRoomGet(_ context.Context, surface *roomSurface, raw json.RawMessage, notify notifier) (any, *rpcError) {
	var params roomGetParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, paramsError(err)
	}
	if surface == nil || surface.manager == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "rooms are unavailable")
	}
	var watcher room.Target
	if params.Watch {
		watcher = roomTarget(notify)
	}
	page, getErr := surface.manager.Get(params.RoomID, params.AfterSeq, params.Limit, watcher)
	if getErr != nil {
		return nil, roomRPCError(getErr)
	}
	return page, nil
}

type roomAddHeadParams struct {
	RoomID string         `json:"room_id"`
	Head   *room.HeadSpec `json:"head"`
}

func dispatchRoomAddHead(ctx context.Context, surface *roomSurface, raw json.RawMessage, _ notifier) (any, *rpcError) {
	var params roomAddHeadParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, paramsError(err)
	}
	if surface == nil || surface.manager == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "rooms are unavailable")
	}
	if params.Head == nil {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "head is required")
	}
	detail, head, addErr := surface.manager.AddHead(ctx, params.RoomID, *params.Head)
	if addErr != nil {
		return nil, roomRPCError(addErr)
	}
	return struct {
		Room room.Detail `json:"room"`
		Head room.Head   `json:"head"`
	}{Room: detail, Head: head}, nil
}

type roomRemoveHeadParams struct {
	RoomID string `json:"room_id"`
	Head   string `json:"head"`
}

func dispatchRoomRemoveHead(ctx context.Context, surface *roomSurface, raw json.RawMessage, _ notifier) (any, *rpcError) {
	var params roomRemoveHeadParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, paramsError(err)
	}
	if surface == nil || surface.manager == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "rooms are unavailable")
	}
	detail, removeErr := surface.manager.RemoveHead(ctx, params.RoomID, params.Head)
	if removeErr != nil {
		return nil, roomRPCError(removeErr)
	}
	return struct {
		Room room.Detail `json:"room"`
	}{Room: detail}, nil
}

type roomSendParams struct {
	RoomID  string   `json:"room_id"`
	Text    string   `json:"text"`
	Targets []string `json:"targets"`
}

func dispatchRoomSend(ctx context.Context, surface *roomSurface, raw json.RawMessage, _ notifier) (any, *rpcError) {
	var params roomSendParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, paramsError(err)
	}
	if surface == nil || surface.manager == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "rooms are unavailable")
	}
	event, sendErr := surface.manager.Send(ctx, params.RoomID, params.Text, params.Targets)
	if sendErr != nil {
		return nil, roomRPCError(sendErr)
	}
	return struct {
		Event      room.Event          `json:"event"`
		Deliveries []room.SendDelivery `json:"deliveries,omitempty"`
	}{Event: event, Deliveries: event.Deliveries}, nil
}

type roomAbortParams struct {
	RoomID string  `json:"room_id"`
	Head   *string `json:"head"`
}

func dispatchRoomAbort(ctx context.Context, surface *roomSurface, raw json.RawMessage, _ notifier) (any, *rpcError) {
	var params roomAbortParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, paramsError(err)
	}
	if surface == nil || surface.manager == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "rooms are unavailable")
	}
	head := ""
	if params.Head != nil {
		if *params.Head == "" {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "invalid head name %q", "")
		}
		head = *params.Head
	}
	aborted, abortErr := surface.manager.Abort(ctx, params.RoomID, head)
	if abortErr != nil {
		return nil, roomRPCError(abortErr)
	}
	return struct {
		Aborted bool `json:"aborted"`
	}{Aborted: aborted}, nil
}

type roomAnswerPermissionParams struct {
	RoomID   string `json:"room_id"`
	Head     string `json:"head"`
	AskID    string `json:"ask_id"`
	Decision string `json:"decision"`
}

func dispatchRoomAnswerPermission(ctx context.Context, surface *roomSurface, raw json.RawMessage, _ notifier) (any, *rpcError) {
	var params roomAnswerPermissionParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, paramsError(err)
	}
	if surface == nil || surface.manager == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "rooms are unavailable")
	}
	resolved, answerErr := surface.manager.AnswerPermission(ctx, params.RoomID, params.Head, params.AskID, params.Decision)
	if answerErr != nil {
		return nil, roomRPCError(answerErr)
	}
	return struct {
		Resolved bool `json:"resolved"`
	}{Resolved: resolved}, nil
}

type roomDeleteParams struct {
	RoomID string `json:"room_id"`
}

func dispatchRoomDelete(_ context.Context, surface *roomSurface, raw json.RawMessage, _ notifier) (any, *rpcError) {
	var params roomDeleteParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, paramsError(err)
	}
	if surface == nil || surface.manager == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "rooms are unavailable")
	}
	if deleteErr := surface.manager.Delete(params.RoomID); deleteErr != nil {
		return nil, roomRPCError(deleteErr)
	}
	return struct{}{}, nil
}
