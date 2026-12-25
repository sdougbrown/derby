package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
)

const (
	pooStartupTimeout    = 5 * time.Second
	pooLookupTimeout     = 5 * time.Second
	pooSessionListLimit  = 500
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

type pooInitializeResult struct {
	ProtocolVersion int `json:"protocol_version"`
	Build           struct {
		Name       string `json:"name"`
		Version    string `json:"version"`
		PooVersion string `json:"poo_version"`
	} `json:"build"`
}

func (r pooInitializeResult) version() string {
	if r.Build.PooVersion != "" {
		return r.Build.PooVersion
	}
	return r.Build.Version
}

func pooServerInfo(ctx context.Context, socket, version string) (pooInitializeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, pooStartupTimeout)
	defer cancel()
	conn, err := (unixUpstream{path: socket}).Dial(ctx)
	if err != nil {
		return pooInitializeResult{}, err
	}
	defer conn.Close()
	raw, rerr, err := pooCall(ctx, conn, "poo/initialize", pooInitializeParams{
		ProtocolVersions: []int{1},
		Client:           pooClientInfo{Name: "derbyd", Version: version},
	})
	if err != nil {
		return pooInitializeResult{}, err
	}
	if rerr != nil {
		return pooInitializeResult{}, rerr
	}
	var result pooInitializeResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return pooInitializeResult{}, err
	}
	if result.ProtocolVersion != 1 {
		return pooInitializeResult{}, fmt.Errorf("unsupported poo protocol version %d", result.ProtocolVersion)
	}
	return result, nil
}

func pooReachable(ctx context.Context, socket, version string) error {
	_, err := pooServerInfo(ctx, socket, version)
	return err
}

func pooConnect(ctx context.Context, socket, version string) (upstreamConn, error) {
	conn, err := (unixUpstream{path: socket}).Dial(ctx)
	if err != nil {
		return nil, err
	}
	if err := pooInitialize(ctx, conn, version); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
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

type pooListedSession struct {
	SessionID  string `json:"session_id"`
	WorkingDir string `json:"working_dir"`
	Live       *bool  `json:"live,omitempty"`
}

func pooWalkSessions(ctx context.Context, socket, version string, liveOnly bool, visit func(pooListedSession) bool) error {
	ctx, cancel := context.WithTimeout(ctx, pooLookupTimeout)
	defer cancel()
	conn, err := pooConnect(ctx, socket, version)
	if err != nil {
		return err
	}
	defer conn.Close()
	before := ""
	for {
		params := struct {
			Limit    int    `json:"limit"`
			Before   string `json:"before,omitempty"`
			LiveOnly bool   `json:"live_only,omitempty"`
		}{Limit: pooSessionListLimit, Before: before, LiveOnly: liveOnly}
		raw, rerr, err := pooCall(ctx, conn, "session/list", params)
		if err != nil {
			return err
		}
		if rerr != nil {
			return rerr
		}
		var page struct {
			Sessions []pooListedSession `json:"sessions"`
			HasMore  bool               `json:"has_more"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return err
		}
		for _, row := range page.Sessions {
			if !visit(row) {
				return nil
			}
		}
		if !page.HasMore || len(page.Sessions) == 0 {
			return nil
		}
		last := page.Sessions[len(page.Sessions)-1].SessionID
		if last == "" || last == before {
			return nil
		}
		before = last
	}
}

func pooFindSession(socket, version string) func(context.Context, string) (pooListedSession, bool, error) {
	return func(ctx context.Context, sessionID string) (pooListedSession, bool, error) {
		var match pooListedSession
		found := false
		err := pooWalkSessions(ctx, socket, version, false, func(row pooListedSession) bool {
			if row.SessionID == sessionID {
				match = row
				found = true
				return false
			}
			return true
		})
		return match, found, err
	}
}

func pooListSessionDirs(socket, version string) func(context.Context) (map[string]string, error) {
	return func(ctx context.Context) (map[string]string, error) {
		dirs := map[string]string{}
		err := pooWalkSessions(ctx, socket, version, false, func(row pooListedSession) bool {
			if row.SessionID != "" && row.WorkingDir != "" && !strings.HasPrefix(row.SessionID, "av-") {
				dirs[row.SessionID] = row.WorkingDir
			}
			return true
		})
		if err != nil {
			return nil, err
		}
		return dirs, nil
	}
}

func pooSessionDirectoryLookup(socket, version string) func(context.Context, string) (string, error) {
	find := pooFindSession(socket, version)
	return func(ctx context.Context, sessionID string) (string, error) {
		row, ok, err := find(ctx, sessionID)
		if err != nil {
			return "", err
		}
		if !ok || row.WorkingDir == "" {
			return "", os.ErrNotExist
		}
		return row.WorkingDir, nil
	}
}

func pooSessionExistsLookup(socket, version string) func(context.Context, string) (bool, error) {
	find := pooFindSession(socket, version)
	return func(ctx context.Context, sessionID string) (bool, error) {
		_, ok, err := find(ctx, sessionID)
		return ok, err
	}
}

func pooSubmissionLookup(socket, version string) func(context.Context, string, string) (api.SubmissionResult, error) {
	return func(ctx context.Context, sessionID, submissionID string) (api.SubmissionResult, error) {
		unknown := api.SubmissionResult{Status: "unknown"}
		ctx, cancel := context.WithTimeout(ctx, pooLookupTimeout)
		defer cancel()
		conn, err := pooConnect(ctx, socket, version)
		if err != nil {
			return unknown, nil
		}
		defer conn.Close()
		raw, rerr, err := pooCall(ctx, conn, "session/submission", struct {
			SessionID    string `json:"session_id"`
			SubmissionID string `json:"submission_id"`
		}{SessionID: sessionID, SubmissionID: submissionID})
		if err != nil || rerr != nil {
			return unknown, nil
		}
		var result api.SubmissionResult
		if err := json.Unmarshal(raw, &result); err != nil {
			return unknown, nil
		}
		return result, nil
	}
}
