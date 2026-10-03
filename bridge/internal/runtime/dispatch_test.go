package runtime

import (
	"context"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

func TestRoutedRuntimeRoutesByResolvedBackendKind(t *testing.T) {
	pi := NewFakeRuntime()
	direct := NewFakeRuntime()
	routed := NewRoutedRuntime(map[runconfig.BackendKind]AgentRuntime{
		runconfig.BackendPi:     pi,
		runconfig.BackendDirect: direct,
	})
	config := directTestConfig(runconfig.WorkflowChat)
	if err := routed.ValidateConfig(config); err != nil {
		t.Fatal(err)
	}
	request := directLaunchRequest("job_20260712aa01bb07")
	if _, err := routed.Launch(context.Background(), request, func(ProcessOwnership) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(pi.Attempts()) != 0 {
		t.Fatal("pi runtime received a direct request")
	}
	if len(direct.Attempts()) != 1 {
		t.Fatal("direct runtime did not receive the request")
	}
}

func TestRoutedRuntimeRefusesUnregisteredBackend(t *testing.T) {
	routed := NewRoutedRuntime(map[runconfig.BackendKind]AgentRuntime{runconfig.BackendPi: NewFakeRuntime()})
	if err := routed.ValidateConfig(directTestConfig(runconfig.WorkflowChat)); err == nil {
		t.Fatal("expected unregistered backend refusal")
	}
	_, err := routed.Launch(context.Background(), directLaunchRequest("job_20260712aa01bb08"), nil)
	if err == nil {
		t.Fatal("expected unregistered backend launch refusal")
	}
}

func TestRoutedRuntimeRoutesReconcileByOwnershipBackend(t *testing.T) {
	pi := NewFakeRuntime()
	direct := NewFakeRuntime()
	routed := NewRoutedRuntime(map[runconfig.BackendKind]AgentRuntime{
		runconfig.BackendPi:     pi,
		runconfig.BackendDirect: direct,
	})
	ownership := ProcessOwnership{
		SchemaVersion:    OwnershipSchemaVersion,
		JobID:            "job_20260712aa01bb09",
		ConversationID:   "conv_20260712aa01bbcc",
		BackendKind:      runconfig.BackendPi,
		RunNonce:         "nonce_00000000000000000000000000000001",
		PID:              1001,
		PGID:             1001,
		Executable:       "/test/bin/avenor",
		ExecutableSHA256: "0000000000000000000000000000000000000000000000000000000000000001",
		CommandSHA256:    "0000000000000000000000000000000000000000000000000000000000000002",
		StartedAt:        "2026-07-12T22:00:40Z",
		ControlSocket:    "/tmp/00000000000000000000000000000001.sock",
		SupervisorRunID:  "0000000000000001",
		HandshakeAt:      "2026-07-12T22:00:40Z",
	}
	if _, err := routed.Reconcile(context.Background(), ownership); err != nil {
		t.Fatal(err)
	}
	if len(direct.Launches()) != 0 {
		t.Fatal("direct runtime received a pi reconcile")
	}
}

func TestRoutedRuntimeShutsDownAllBackends(t *testing.T) {
	pi := NewFakeRuntime()
	direct := NewFakeRuntime()
	routed := NewRoutedRuntime(map[runconfig.BackendKind]AgentRuntime{
		runconfig.BackendPi:     pi,
		runconfig.BackendDirect: direct,
	})
	if err := routed.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}
