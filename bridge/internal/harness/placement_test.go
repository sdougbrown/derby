package harness

import (
	"context"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/placement"
)

func placedPolicy(sha string, placementIDs ...string) placement.Policy {
	policy := placement.Policy{
		Path:   "/etc/derby/launch-wrapper-policy.json",
		SHA256: sha,
		Loaded: true,
	}
	for _, id := range placementIDs {
		argv := []string{"/usr/bin/paddock", "run", "--profile", id, "--"}
		policy.Placements = append(policy.Placements, placement.Placement{
			ID:          id,
			Description: "Placement " + id,
			Argv:        argv,
			Paddock:     true,
			ArgvHash:    placement.ArgvHash(argv),
		})
	}
	return policy
}

func (e *engineEnv) setPlacedPolicy(policy placement.Policy) {
	e.policy.set(policy, policy.Binding(), true)
}

func (e *engineEnv) createPlaced(placementID string) (string, *EngineError) {
	e.t.Helper()
	info, rerr := e.mgr.Create(context.Background(), CreateRequest{
		Harness:    HarnessAgy,
		WorkingDir: e.workDir,
		ProjectID:  "proj",
		Model:      "test-model",
		Placement:  placementID,
	}, e.client)
	if rerr != nil {
		return "", rerr
	}
	return info.SessionID, nil
}

func TestPlacementRefusedOnUnverifiedGeneration(t *testing.T) {
	e := newEngineEnv(t, nil)
	p := placedPolicy("sha", "sandbox")
	e.setPlacedPolicy(p)
	id, err := e.createPlaced("sandbox")
	if err != nil {
		t.Fatal(err)
	}
	e.policy.set(p, p.Binding(), false)
	if _, err := e.createPlaced("sandbox"); err == nil || err.DataCode != DataPlacementUnavailable {
		t.Errorf("unverified create: %v", err)
	}
	if _, err := e.prompt(e.client, id, "attempt", "hello"); err == nil || err.DataCode != DataPlacementUnavailable || len(e.spawnRequests()) != 0 {
		t.Fatalf("unverified spawn: %v", err)
	}
}

func TestPlacedCreateUsesSpawnMCP(t *testing.T) {
	env := newEngineEnv(t, nil)
	env.setPlacedPolicy(placedPolicy("sha-1", "sandbox"))

	id, rerr := env.createPlaced("sandbox")
	if rerr != nil {
		t.Fatalf("Create: %v", rerr)
	}
	actor := env.mgr.sessions[id]
	if actor.meta.Placement != "sandbox" {
		t.Fatalf("meta placement = %q, want sandbox", actor.meta.Placement)
	}
	wantHash := placement.ArgvHash([]string{"/usr/bin/paddock", "run", "--profile", "sandbox", "--"})
	if actor.meta.PlacementArgvHash != wantHash {
		t.Fatalf("meta placement argv hash = %q, want %q", actor.meta.PlacementArgvHash, wantHash)
	}

	if _, rerr := env.prompt(env.client, id, "sub-1", "hello"); rerr != nil {
		t.Fatalf("prompt: %v", rerr)
	}
	spawns := env.spawnRequests()
	if len(spawns) != 1 {
		t.Fatalf("spawns = %d, want 1", len(spawns))
	}
	if spawns[0].Method != "spawn_mcp" {
		t.Fatalf("spawn method = %q, want spawn_mcp", spawns[0].Method)
	}
	if spawns[0].Params["placement"] != "sandbox" {
		t.Fatalf("spawn placement = %v, want sandbox", spawns[0].Params["placement"])
	}
	if spawns[0].Params["backend"] != HarnessAgy {
		t.Fatalf("spawn backend = %v, want agy", spawns[0].Params["backend"])
	}
}

func TestPlacedRespawnReusesPlacement(t *testing.T) {
	env := newEngineEnv(t, nil)
	env.setPlacedPolicy(placedPolicy("sha-1", "sandbox"))

	id, rerr := env.createPlaced("sandbox")
	if rerr != nil {
		t.Fatalf("Create: %v", rerr)
	}
	if _, rerr := env.prompt(env.client, id, "sub-1", "hello"); rerr != nil {
		t.Fatalf("first prompt: %v", rerr)
	}
	spawns := env.spawnRequests()
	if len(spawns) != 1 {
		t.Fatalf("spawns = %d, want 1", len(spawns))
	}
	rt := env.runtimeID(spawns[0])
	env.push(eventEnd(rt, 1))
	env.client.waitEvent(t, "run.settled")
	env.fs.SetStatus(rt, map[string]any{"runtime_id": rt, "status": "ended"})

	if _, rerr := env.prompt(env.client, id, "sub-2", "again"); rerr != nil {
		t.Fatalf("respawn prompt: %v", rerr)
	}
	spawns = env.spawnRequests()
	if len(spawns) != 2 {
		t.Fatalf("spawns = %d, want 2", len(spawns))
	}
	for i, spawn := range spawns {
		if spawn.Method != "spawn_mcp" {
			t.Fatalf("spawn %d method = %q, want spawn_mcp", i, spawn.Method)
		}
		if spawn.Params["placement"] != "sandbox" {
			t.Fatalf("spawn %d placement = %v, want sandbox", i, spawn.Params["placement"])
		}
	}
}

func TestUnknownPlacementRejected(t *testing.T) {
	env := newEngineEnv(t, nil)
	env.setPlacedPolicy(placedPolicy("sha-1", "sandbox"))

	_, rerr := env.createPlaced("missing-placement")
	if rerr == nil {
		t.Fatal("Create accepted an unknown placement")
	}
	if rerr.Code != EngineCodeInvalidParams || rerr.DataCode != DataInvalidParams {
		t.Fatalf("unknown placement error = %+v, want invalid_params", rerr)
	}
	if !strings.Contains(rerr.Message, "missing-placement") {
		t.Fatalf("unknown placement message = %q, want it to name the id", rerr.Message)
	}
}

func TestPooPlacementRejected(t *testing.T) {
	env := newEngineEnv(t, nil)
	env.setPlacedPolicy(placedPolicy("sha-1", "sandbox"))

	_, rerr := env.mgr.Create(context.Background(), CreateRequest{
		Harness:    HarnessPoo,
		WorkingDir: env.workDir,
		ProjectID:  "proj",
		Placement:  "sandbox",
	}, env.client)
	if rerr == nil {
		t.Fatal("Create accepted a placed poo session")
	}
	if rerr.Code != EngineCodeInvalidParams || rerr.DataCode != DataInvalidParams {
		t.Fatalf("poo placement error = %+v, want invalid_params", rerr)
	}
	if rerr.Message != "placement for poo sessions is not supported yet" {
		t.Fatalf("poo placement message = %q", rerr.Message)
	}
}

func TestStalePolicyRefusesPlacedCreate(t *testing.T) {
	env := newEngineEnv(t, nil)
	current := placedPolicy("sha-2", "sandbox")
	old := placedPolicy("sha-1", "sandbox")
	env.policy.set(current, old.Binding(), true)

	_, rerr := env.createPlaced("sandbox")
	if rerr == nil {
		t.Fatal("Create accepted a placement while the policy was stale")
	}
	if rerr.DataCode != DataPlacementStale {
		t.Fatalf("stale placement error code = %q, want %q", rerr.DataCode, DataPlacementStale)
	}
	if len(env.mgr.sessions) != 0 {
		t.Fatalf("stale create left %d sessions", len(env.mgr.sessions))
	}
}

func TestRemovedPlacementRefusesRespawn(t *testing.T) {
	env := newEngineEnv(t, nil)
	env.setPlacedPolicy(placedPolicy("sha-1", "sandbox"))

	id, rerr := env.createPlaced("sandbox")
	if rerr != nil {
		t.Fatalf("Create: %v", rerr)
	}
	if _, rerr := env.prompt(env.client, id, "sub-1", "hello"); rerr != nil {
		t.Fatalf("first prompt: %v", rerr)
	}
	spawns := env.spawnRequests()
	if len(spawns) != 1 {
		t.Fatalf("spawns = %d, want 1", len(spawns))
	}
	rt := env.runtimeID(spawns[0])
	env.push(eventEnd(rt, 1))
	env.client.waitEvent(t, "run.settled")
	env.fs.SetStatus(rt, map[string]any{"runtime_id": rt, "status": "ended"})

	replacement := placedPolicy("sha-2")
	env.policy.set(replacement, replacement.Binding(), true)
	_, rerr = env.prompt(env.client, id, "sub-2", "again")
	if rerr == nil {
		t.Fatal("respawn accepted a removed placement")
	}
	if rerr.DataCode != DataPlacementUnavailable {
		t.Fatalf("removed placement error code = %q, want %q", rerr.DataCode, DataPlacementUnavailable)
	}
	if len(env.spawnRequests()) != 1 {
		t.Fatalf("removed placement still spawned: %d spawns", len(env.spawnRequests()))
	}
}
