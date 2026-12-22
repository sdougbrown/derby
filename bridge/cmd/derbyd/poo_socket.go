package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
)

const (
	pooStartupTimeout    = 5 * time.Second
	pooLookupTimeout     = 5 * time.Second
	pooInternalRequestID = "derbyd-internal"
)

type pooClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type pooInitializeParams struct {
	ProtocolVersions []int         `json:"protocol_versions"`
	Client           pooClientInfo `json:"client"`
}

func pooReachable(ctx context.Context, socket, version string) error {
	ctx, cancel := context.WithTimeout(ctx, pooStartupTimeout)
	defer cancel()
	conn, err := (unixUpstream{path: socket}).Dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return pooInitialize(ctx, conn, version)
}

func pooInitialize(ctx context.Context, conn upstreamConn, version string) error {
	_, rerr, err := pooCall(ctx, conn, "poo/initialize", pooInitializeParams{
		ProtocolVersions: []int{1},
		Client:           pooClientInfo{Name: "derbyd", Version: version},
	})
	if err != nil {
		return err
	}
	if rerr != nil {
		return rerr
	}
	return nil
}

func pooCall(ctx context.Context, conn upstreamConn, method string, params any) (json.RawMessage, *rpcError, error) {
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, nil, err
	}
	idRaw, err := json.Marshal(pooInternalRequestID)
	if err != nil {
		return nil, nil, err
	}
	line, err := encodeRPCRequest(idRaw, method, encoded)
	if err != nil {
		return nil, nil, err
	}
	if err := conn.WriteLine(ctx, line); err != nil {
		return nil, nil, err
	}
	for {
		reply, err := conn.ReadLine(ctx)
		if err != nil {
			return nil, nil, err
		}
		var env rpcEnvelope
		if json.Unmarshal(reply, &env) != nil {
			continue
		}
		if env.Method != "" || len(env.ID) == 0 {
			continue
		}
		var id string
		if json.Unmarshal(env.ID, &id) != nil || id != pooInternalRequestID {
			continue
		}
		if len(env.Error) > 0 && !isJSONNull(env.Error) {
			var rerr rpcError
			if err := json.Unmarshal(env.Error, &rerr); err != nil {
				return nil, nil, err
			}
			return nil, &rerr, nil
		}
		if len(env.Result) == 0 {
			return json.RawMessage("null"), nil, nil
		}
		return env.Result, nil, nil
	}
}

func pooSubmissionLookup(socket, version string) func(context.Context, string, string) (api.SubmissionResult, error) {
	return func(ctx context.Context, sessionID, submissionID string) (api.SubmissionResult, error) {
		ctx, cancel := context.WithTimeout(ctx, pooLookupTimeout)
		defer cancel()
		conn, err := (unixUpstream{path: socket}).Dial(ctx)
		if err != nil {
			return api.SubmissionResult{}, err
		}
		defer conn.Close()
		if err := pooInitialize(ctx, conn, version); err != nil {
			return api.SubmissionResult{}, err
		}
		raw, rerr, err := pooCall(ctx, conn, "session/submission", struct {
			SessionID    string `json:"session_id"`
			SubmissionID string `json:"submission_id"`
		}{SessionID: sessionID, SubmissionID: submissionID})
		if err != nil {
			return api.SubmissionResult{}, err
		}
		if rerr != nil {
			var data rpcErrorData
			_ = json.Unmarshal(rerr.Data, &data)
			if api.IsSubmissionRefusal(data.Code) {
				return api.SubmissionResult{Status: "refused", ErrorCode: data.Code}, nil
			}
			return api.SubmissionResult{}, rerr
		}
		var result api.SubmissionResult
		if err := json.Unmarshal(raw, &result); err != nil {
			return api.SubmissionResult{}, err
		}
		return result, nil
	}
}
