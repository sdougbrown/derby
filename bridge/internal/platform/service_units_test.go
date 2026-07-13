package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRenderLaunchAgent(t *testing.T) {
	t.Parallel()

	rendered, err := RenderLaunchAgent(LaunchAgentConfig{
		Label:            "com.sdougbrown.derby.bridge",
		Program:          "/usr/local/bin/derbyd",
		Arguments:        []string{"serve"},
		WorkingDirectory: filepath.Join(string(filepath.Separator), "tmp", "derby-fixture", "repo"),
		Environment: map[string]string{
			"DERBY_LOG_ROOT":   filepath.Join(string(filepath.Separator), "tmp", "derby-fixture", "log"),
			"DERBY_STATE_ROOT": filepath.Join(string(filepath.Separator), "tmp", "derby-fixture", "state"),
		},
		StdoutPath: filepath.Join(string(filepath.Separator), "tmp", "derby-fixture", "log", "derby.stdout.log"),
		StderrPath: filepath.Join(string(filepath.Separator), "tmp", "derby-fixture", "log", "derby.stderr.log"),
	})
	if err != nil {
		t.Fatalf("RenderLaunchAgent returned error: %v", err)
	}

	expectedLaunchAgent := readFixture(t, filepath.Join("..", "..", "..", "contracts", "fixtures", "platform", "launchd", "derby-agent.plist"))
	if rendered != expectedLaunchAgent {
		t.Fatalf("launch agent fixture mismatch\nexpected:\n%s\nactual:\n%s", expectedLaunchAgent, rendered)
	}
}

func TestRenderSystemdUserUnit(t *testing.T) {
	t.Parallel()

	rendered, err := RenderSystemdUserUnit(SystemdUnitConfig{
		Description:      "Derby bridge",
		ExecStart:        "/usr/local/bin/derbyd serve",
		WorkingDirectory: filepath.Join(string(filepath.Separator), "tmp", "derby-fixture", "repo"),
		Environment: map[string]string{
			"DERBY_LOG_ROOT":   filepath.Join(string(filepath.Separator), "tmp", "derby-fixture", "log"),
			"DERBY_STATE_ROOT": filepath.Join(string(filepath.Separator), "tmp", "derby-fixture", "state"),
		},
		Restart:        "on-failure",
		RestartSec:     "5s",
		KillMode:       "mixed",
		TimeoutStopSec: "20s",
		WantedBy:       "default.target",
	})
	if err != nil {
		t.Fatalf("RenderSystemdUserUnit returned error: %v", err)
	}

	expectedSystemdUnit := readFixture(t, filepath.Join("..", "..", "..", "contracts", "fixtures", "platform", "systemd", "derby.service"))
	if rendered != expectedSystemdUnit {
		t.Fatalf("systemd fixture mismatch\nexpected:\n%s\nactual:\n%s", expectedSystemdUnit, rendered)
	}
}

func TestRenderSystemdUserUnitRejectsDirectiveInjection(t *testing.T) {
	t.Parallel()

	_, err := RenderSystemdUserUnit(SystemdUnitConfig{
		Description:      "Derby bridge",
		ExecStart:        "/usr/local/bin/derbyd serve\nExecStart=/bin/sh",
		WorkingDirectory: "/tmp/derby",
	})
	if err == nil {
		t.Fatal("expected a newline in ExecStart to be rejected")
	}
}

func TestRenderSystemdUserUnitRejectsInvalidEnvironmentKey(t *testing.T) {
	t.Parallel()

	_, err := RenderSystemdUserUnit(SystemdUnitConfig{
		Description:      "Derby bridge",
		ExecStart:        "/usr/local/bin/derbyd serve",
		WorkingDirectory: "/tmp/derby",
		Environment:      map[string]string{"BAD KEY": "value"},
	})
	if err == nil {
		t.Fatal("expected an invalid environment key to be rejected")
	}
}

func readFixture(t *testing.T, rel string) string {
	t.Helper()

	data, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("ReadFile(%q) returned error: %v", rel, err)
	}
	return string(data)
}
