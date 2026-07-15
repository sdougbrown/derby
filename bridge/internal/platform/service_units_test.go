package platform

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderLaunchAgent(t *testing.T) {
	t.Parallel()

	rendered, err := RenderLaunchAgent(LaunchAgentConfig{
		Label:            "com.sdougbrown.derby.bridge",
		Program:          "/tmp/derby-fixture/install/derbyd",
		Arguments:        []string{"--home", "/tmp/derby-fixture/home", "--config", "/tmp/derby-fixture/install/config.json", "serve"},
		WorkingDirectory: filepath.Join(string(filepath.Separator), "tmp", "derby-fixture", "home"),
		Environment: map[string]string{
			"DERBY_AVENOR_BINARY":   "/usr/local/bin/avenor",
			"DERBY_OPENCODE_BINARY": "/usr/local/bin/opencode",
			"PATH":                  "/usr/local/bin:/usr/bin:/bin",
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
		ExecStartArgs:    []string{"/tmp/derby-fixture/install/derbyd", "--home", "/tmp/derby-fixture/home", "--config", "/tmp/derby-fixture/install/config.json", "serve"},
		WorkingDirectory: filepath.Join(string(filepath.Separator), "tmp", "derby-fixture", "home"),
		Environment: map[string]string{
			"DERBY_AVENOR_BINARY":   "/usr/local/bin/avenor",
			"DERBY_OPENCODE_BINARY": "/usr/local/bin/opencode",
			"PATH":                  "/usr/local/bin:/usr/bin:/bin",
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

func TestRenderSystemdUserUnitRejectsOwnerTokenEnvironmentKey(t *testing.T) {
	t.Parallel()

	_, err := RenderSystemdUserUnit(SystemdUnitConfig{
		Description:      "Derby bridge",
		ExecStart:        "/usr/local/bin/derbyd serve",
		WorkingDirectory: "/tmp/derby",
		Environment:      map[string]string{"DERBY_OWNER_TOKEN": "secret"},
	})
	if err == nil {
		t.Fatal("expected DERBY_OWNER_TOKEN environment key to be rejected")
	}
}

func TestRenderLaunchAgentRejectsControlCharacters(t *testing.T) {
	t.Parallel()

	_, err := RenderLaunchAgent(LaunchAgentConfig{
		Label:            "com.sdougbrown.derby.bridge",
		Program:          "/tmp/derbyd",
		Arguments:        []string{"serve\nbootout"},
		WorkingDirectory: "/tmp/derby",
	})
	if err == nil {
		t.Fatal("expected a control character in ProgramArguments to be rejected")
	}
}

func TestRenderLaunchAgentRejectsOwnerTokenEnvironmentKey(t *testing.T) {
	t.Parallel()

	_, err := RenderLaunchAgent(LaunchAgentConfig{
		Label:            "com.sdougbrown.derby.bridge",
		Program:          "/tmp/derbyd",
		WorkingDirectory: "/tmp/derby",
		Environment:      map[string]string{"DERBY_OWNER_TOKEN": "secret"},
	})
	if err == nil {
		t.Fatal("expected DERBY_OWNER_TOKEN environment key to be rejected")
	}
}

func TestRenderSystemdUserUnitRejectsControlCharactersInExecStartArgs(t *testing.T) {
	t.Parallel()

	_, err := RenderSystemdUserUnit(SystemdUnitConfig{
		Description:      "Derby bridge",
		ExecStartArgs:    []string{"/usr/local/bin/derbyd", "serve\x07"},
		WorkingDirectory: "/tmp/derby",
	})
	if err == nil {
		t.Fatal("expected a control character in ExecStartArgs to be rejected")
	}
}

func TestRenderSystemdUserUnitEscapesSpecifiersAndSpaces(t *testing.T) {
	t.Parallel()

	rendered, err := RenderSystemdUserUnit(SystemdUnitConfig{
		Description:      "Derby 100% bridge",
		ExecStartArgs:    []string{"/tmp/Derby 100%/derbyd", "serve"},
		WorkingDirectory: "/tmp/Derby 100%",
		Environment:      map[string]string{"DERBY_AVENOR_BINARY": "/tmp/Avenor 100%/avenor"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{`Description="Derby 100%% bridge"`, `WorkingDirectory="/tmp/Derby 100%%"`, `ExecStart="/tmp/Derby 100%%/derbyd" "serve"`, `Environment="DERBY_AVENOR_BINARY=/tmp/Avenor 100%%/avenor"`} {
		if !strings.Contains(rendered, expected) {
			t.Fatalf("rendered unit missing %q:\n%s", expected, rendered)
		}
	}
}

func TestRenderSystemdUserUnitRejectsControlCharactersInEnvironmentValues(t *testing.T) {
	t.Parallel()

	_, err := RenderSystemdUserUnit(SystemdUnitConfig{
		Description:      "Derby bridge",
		ExecStart:        "/usr/local/bin/derbyd serve",
		WorkingDirectory: "/tmp/derby",
		Environment:      map[string]string{"DERBY_OWNER_TOKEN": "line1\nline2"},
	})
	if err == nil {
		t.Fatal("expected a control character in an environment value to be rejected")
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
