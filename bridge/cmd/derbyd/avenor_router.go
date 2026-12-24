package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/harness"
)

const routerCallTimeout = 30 * time.Second

type avenorRouter struct {
	engine   *harness.Manager
	gate     *sessionGate
	bindings gateBindings
	requests *admissions
}

func engineRPCError(err *harness.EngineError) *rpcError {
	if err == nil {
		return nil
	}
	return rpcErrorf(err.Code, err.DataCode, "%s", err.Message)
}

func (r *avenorRouter) Dispatch(method string, raw json.RawMessage, notify notifier) (any, *rpcError) {
	target, _ := notify.(harness.Target)
	if method == "derby/harness.create" {
		return r.create(raw, target)
	}
	if r.engine == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "avenor session engine is unavailable")
	}
	switch method {
	case "session/load", "session/attach":
		var p struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &p)
		if r.gate != nil && p.SessionID != "" && r.gate.hiddenSession(p.SessionID) {
			return nil, rpcErrorf(codeServerError, "not_found", "session not found")
		}
	}
	result, rerr := r.engine.Dispatch(method, raw, target)
	if rerr != nil {
		return nil, engineRPCError(rerr)
	}
	return result, nil
}

// Caps answers derby/session.caps for an av- session id.
func (r *avenorRouter) Caps(sessionID string) (any, *rpcError) {
	if r.engine == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "avenor session engine is unavailable")
	}
	caps, rerr := r.engine.Caps(sessionID)
	if rerr != nil {
		return nil, engineRPCError(rerr)
	}
	return caps, nil
}

type harnessCreateParams struct {
	Harness    *string `json:"harness"`
	WorkingDir *string `json:"working_dir"`
	Model      string  `json:"model"`
	Thinking   string  `json:"thinking"`
	Placement  *string `json:"placement"`
}

func (r *avenorRouter) create(raw json.RawMessage, target harness.Target) (any, *rpcError) {
	if r.requests != nil {
		done, ok := r.requests.begin()
		if !ok {
			return nil, rpcErrorf(codeServerError, "service_unavailable", "%s", errDraining)
		}
		defer done()
	}
	var p harnessCreateParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, paramsError(err)
	}
	if p.Harness == nil || *p.Harness == "" {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "harness is required")
	}
	placement := ""
	if p.Placement != nil {
		placement = *p.Placement
		if placement == "" {
			return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "placement must not be empty")
		}
	}
	if *p.Harness == harness.HarnessPoo && placement != "" {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "placement for poo sessions is not supported yet")
	}
	if !harness.IsAvenorHarness(*p.Harness) {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "harness must be %q, %q, or %q",
			harness.HarnessAgy, harness.HarnessClaude, harness.HarnessCodex)
	}
	if p.WorkingDir == nil || *p.WorkingDir == "" {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "working_dir is required")
	}
	if r.engine == nil {
		return nil, rpcErrorf(codeServerError, "unavailable", "avenor session engine is unavailable")
	}
	if r.gate == nil {
		return nil, rpcErrorf(codeServerError, "service_unavailable", "session gate is unavailable")
	}
	if target == nil {
		return nil, rpcErrorf(codeServerError, "service_unavailable", "connection cannot carry session events")
	}
	ctx, cancel := context.WithTimeout(context.Background(), routerCallTimeout)
	defer cancel()
	r.gate.publication.Lock()
	defer r.gate.publication.Unlock()
	projectID, dir, workspace, resolveErr := r.gate.resolveWorkingDir(*p.WorkingDir)
	if resolveErr != nil {
		return nil, resolveErr
	}
	info, createErr := r.engine.Create(ctx, harness.CreateRequest{
		Harness:    *p.Harness,
		WorkingDir: dir,
		ProjectID:  projectID,
		Model:      p.Model,
		Thinking:   p.Thinking,
		Placement:  placement,
	}, target)
	if createErr != nil {
		cleanupWorkspace(workspace)
		return nil, engineRPCError(createErr)
	}
	var publishErr error
	if withHarnessPlacement, ok := r.bindings.(interface {
		PublishWithHarnessPlacement(id, projectID, dir, harness, placement string) error
	}); ok {
		publishErr = withHarnessPlacement.PublishWithHarnessPlacement(info.SessionID, projectID, dir, *p.Harness, placement)
	} else if withHarness, ok := r.bindings.(interface {
		PublishWithHarness(id, projectID, dir, harness string) error
	}); ok {
		publishErr = withHarness.PublishWithHarness(info.SessionID, projectID, dir, *p.Harness)
	} else {
		publishErr = r.bindings.Publish(info.SessionID, projectID, dir)
	}
	if publishErr != nil {
		closeParams, _ := json.Marshal(map[string]string{"session_id": info.SessionID})
		_, _ = r.engine.Dispatch("session/close", closeParams, nil)
		if hideErr := r.bindings.Hide(info.SessionID); hideErr != nil {
			r.gate.markHidden(info.SessionID)
		} else {
			r.gate.clearHidden(info.SessionID)
		}
		cleanupWorkspace(workspace)
		return nil, rpcErrorf(codeServerError, "service_unavailable", "publish session binding: %v", publishErr)
	}
	return info, nil
}
