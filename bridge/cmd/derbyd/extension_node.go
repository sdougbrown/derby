package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/node"
)

const (
	nodeInfoMethod              = "derby/node.info"
	nodeReadTimeout             = 5 * time.Second
	envMCPLaunchWrapperPolicy   = "AVENOR_MCP_LAUNCH_WRAPPER_POLICY"
	launchWrapperPolicyFileName = "launch-wrapper-policy.json"
)

type nodeSurface struct {
	prober  *node.Prober
	options node.Options
}

func newNodeSurface(options node.Options, roomErr error) *nodeSurface {
	if roomErr != nil {
		options.RoomError = roomErr.Error()
	}
	return &nodeSurface{prober: node.NewProber(), options: options}
}

func dispatchNodeInfo(ctx context.Context, surface *nodeSurface, raw json.RawMessage) (any, *rpcError) {
	var params struct {
		Refresh bool `json:"refresh"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, paramsError(err)
	}
	options := surface.options
	options.Refresh = params.Refresh
	return surface.prober.Probe(ctx, options), nil
}

func nodeOptions(cfg config.Config, version string) node.Options {
	policyPath, explicit := nodePolicyPath(cfg.Avenor)
	return nodeOptionsWithPolicy(cfg, version, policyPath, explicit, nil)
}

func nodeOptionsWithPolicy(cfg config.Config, version, policyPath string, policyExplicit bool, recorded func() (node.PolicyRecord, bool)) node.Options {
	configuredSocket := ""
	if cfg.Service != nil {
		configuredSocket = cfg.Service.PooSocket
	}
	socket, socketErr := config.DefaultPooSocket(os.LookupEnv, configuredSocket)
	return node.Options{
		PooHandshake:   pooHandshake(socket, socketErr, version),
		PolicyPath:     policyPath,
		PolicyExplicit: policyExplicit,
		RecordedPolicy: recorded,
		Version:        version,
	}
}

func nodePolicyPath(avenor config.AvenorConfig) (string, bool) {
	if explicit := strings.TrimSpace(avenor.LaunchWrapperPolicy); explicit != "" {
		return explicit, true
	}
	if envPath := strings.TrimSpace(os.Getenv(envMCPLaunchWrapperPolicy)); envPath != "" {
		return envPath, true
	}
	if dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); filepath.IsAbs(dir) {
		return filepath.Join(dir, "avenor", launchWrapperPolicyFileName), false
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	return filepath.Join(home, ".config", "avenor", launchWrapperPolicyFileName), false
}

func pooHandshake(socket string, socketErr error, version string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		if socketErr != nil {
			return "", socketErr
		}
		if socket == "" {
			return "", errors.New("poo socket is not configured")
		}
		conn, err := (unixUpstream{path: socket}).Dial(ctx)
		if err != nil {
			return "", err
		}
		defer conn.Close()
		params, err := json.Marshal(map[string]any{
			"protocol_versions": []int{1},
			"client": map[string]any{
				"name":    "derbyd",
				"version": version,
			},
		})
		if err != nil {
			return "", err
		}
		request, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "poo/initialize",
			"params":  json.RawMessage(params),
		})
		if err != nil {
			return "", err
		}
		if err := conn.WriteLine(ctx, request); err != nil {
			return "", err
		}
		for {
			line, err := conn.ReadLine(ctx)
			if err != nil {
				return "", err
			}
			var envelope struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(line, &envelope) != nil {
				continue
			}
			if envelope.Method != "" || len(envelope.ID) == 0 || string(envelope.ID) != "1" {
				continue
			}
			if envelope.Error != nil {
				return "", fmt.Errorf("poo/initialize: %s", envelope.Error.Message)
			}
			var result struct {
				Build struct {
					PooVersion string `json:"poo_version"`
					Version    string `json:"version"`
				} `json:"build"`
			}
			if err := json.Unmarshal(envelope.Result, &result); err != nil {
				return "", err
			}
			if result.Build.PooVersion != "" {
				return result.Build.PooVersion, nil
			}
			if result.Build.Version != "" {
				return result.Build.Version, nil
			}
			return "", errors.New("poo/initialize result has no version")
		}
	}
}
