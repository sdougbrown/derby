package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/node"
)

func TestNodeInfoMethodAndCapability(t *testing.T) {
	fixture := startPooServerFixture(t)
	options := node.Options{
		PooHandshake: pooHandshake(fixture.socket, nil, "test-version"),
		LookPath: func(bin string) (string, error) {
			switch bin {
			case "avenor", "agy", "claude":
				return "/usr/bin/" + bin, nil
			default:
				return "", errors.New("not found")
			}
		},
		RunVersion: func(_ context.Context, bin string, _ ...string) (string, error) {
			switch bin {
			case "avenor":
				return "v0.59.0", nil
			case "agy":
				return "1.6.1", nil
			case "claude":
				return "2.1.0", nil
			default:
				return "", errors.New("no version")
			}
		},
		PolicyPath:     filepath.Join(t.TempDir(), "missing-policy.json"),
		PolicyExplicit: false,
		Hostname:       "rocky",
		OS:             "linux",
		Arch:           "amd64",
		Version:        "test-version",
		Refresh:        true,
	}
	ext := derbyExtension{node: newNodeSurface(options)}
	p := newProxy(unixUpstream{path: fixture.socket}, ext, "test-version")
	ws, _ := startTestProxy(t, p)

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"init","method":"poo/initialize","params":{"client":{"name":"derby-proxy-test","version":"1"},"protocol_versions":[1]}}`)
	initReply := decodeTestFrame(t, readWSFrame(t, ws))
	if initReply.Error != nil || string(initReply.ID) != `"init"` {
		t.Fatalf("initialize reply = %+v", initReply)
	}
	var initialized struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if err := json.Unmarshal(initReply.Result, &initialized); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	if got, want := string(initialized.Capabilities["derby.node"]), `{"version":1}`; got != want {
		t.Fatalf("capabilities.derby.node = %s, want %s", got, want)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"info","method":"derby/node.info","params":{}}`)
	infoReply := decodeTestFrame(t, readWSFrame(t, ws))
	if infoReply.Error != nil || string(infoReply.ID) != `"info"` {
		t.Fatalf("node info reply = %+v", infoReply)
	}
	var info node.Info
	if err := json.Unmarshal(infoReply.Result, &info); err != nil {
		t.Fatalf("decode node info result %s: %v", infoReply.Result, err)
	}
	if info.Node.Hostname != "rocky" || info.Node.OS != "linux" || info.Node.Arch != "amd64" || info.Node.DerbydVersion != "test-version" {
		t.Fatalf("node = %+v", info.Node)
	}
	byID := map[string]node.HarnessInfo{}
	for _, harness := range info.Harnesses {
		byID[harness.ID] = harness
	}
	if poo := byID["poo"]; !poo.Detected || !poo.Supported || poo.Version != pooFixtureVersion || poo.Via != "poo-server" {
		t.Fatalf("poo harness = %+v (harnesses %+v)", poo, info.Harnesses)
	}
	if agy := byID["agy"]; !agy.Detected || !agy.Supported || agy.Version != "1.6.1" || agy.Via != "avenor" {
		t.Fatalf("agy harness = %+v", agy)
	}
	if claude := byID["claude"]; !claude.Detected || claude.Supported || claude.Reason != "not yet supported" {
		t.Fatalf("claude harness = %+v", claude)
	}
	if !info.Avenor.Detected || info.Avenor.Version != "v0.59.0" {
		t.Fatalf("avenor = %+v", info.Avenor)
	}
	if info.Paddock.Detected || info.PlacementsError != "" || len(info.Placements) != 0 {
		t.Fatalf("paddock/placements = %+v error=%q", info.Paddock, info.PlacementsError)
	}

	writeWSFrame(t, ws, `{"jsonrpc":"2.0","id":"bad","method":"derby/node.info","params":{"refresh":"yes"}}`)
	badReply := decodeTestFrame(t, readWSFrame(t, ws))
	if badReply.Error == nil || rpcDataCode(badReply.Error.Data) != "invalid_params" {
		t.Fatalf("invalid refresh refusal = %+v", badReply.Error)
	}
}
