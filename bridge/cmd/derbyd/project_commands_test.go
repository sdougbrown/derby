package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestProjectLedgerAndTaskCLICommands(t *testing.T) {
	cfg := presetCLIConfig(t)
	workspace := filepath.Join(t.TempDir(), "Code")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg.Roots.WorkspaceRoot = workspace
	source := filepath.Join(workspace, "demo")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(source, "keep")
	if err := os.WriteFile(marker, []byte("yes"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCommand := func(name string, fn func(*bytes.Buffer, *bytes.Buffer) int) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := fn(&stdout, &stderr); code != 0 {
			t.Fatalf("%s code=%d stdout=%s stderr=%s", name, code, stdout.String(), stderr.String())
		}
	}
	runCommand("add", func(out, errOut *bytes.Buffer) int {
		return runProjects(cfg, "test", []string{"add", "--name", "Demo", "demo-app", source}, out, errOut)
	})
	runCommand("list", func(out, errOut *bytes.Buffer) int { return runProjects(cfg, "test", []string{"list"}, out, errOut) })
	statusPath := filepath.Join(t.TempDir(), "status.json")
	writeJSONFile(t, statusPath, map[string]any{"schema_version": "derby.project-status-input.v1", "state": "working", "priority": "high", "focus": "CLI flow", "next_actions": []string{}, "risks": []string{}, "blockers": []string{}, "updated_at": "2026-07-12T23:00:00Z"})
	runCommand("status", func(out, errOut *bytes.Buffer) int {
		return runLedger(cfg, "test", []string{"status", "--file", statusPath, "demo-app"}, out, errOut)
	})
	entryPath := filepath.Join(t.TempDir(), "entry.json")
	writeJSONFile(t, entryPath, map[string]any{"schema_version": "derby.ledger-append-input.v1", "occurred_at": "2026-07-12T23:01:00Z", "objective": "Exercise CLI"})
	runCommand("append", func(out, errOut *bytes.Buffer) int {
		return runLedger(cfg, "test", []string{"append", "--file", entryPath, "demo-app"}, out, errOut)
	})
	projectLedger, err := ledger.New(cfg.Roots.StateRoot, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	status, err := projectLedger.Status()
	if err != nil {
		t.Fatal(err)
	}
	staleFocus := "complete status write with stale metadata"
	status.Focus = &staleFocus
	status.UpdatedAt = "2026-07-12T23:01:30Z"
	statusBytes, err := ledger.RenderStatus(status)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteFileAtomic(filepath.Join(projectLedger.Path(), ledger.StatusFilename), statusBytes); err != nil {
		t.Fatal(err)
	}
	runCommand("reindex", func(out, errOut *bytes.Buffer) int {
		return runLedger(cfg, "test", []string{"reindex", "demo-app"}, out, errOut)
	})
	taskPath := filepath.Join(t.TempDir(), "task.json")
	writeJSONFile(t, taskPath, map[string]any{"schema_version": "derby.task-input.v1", "task_id": "task_20260712aa01bb01", "project_id": "demo-app", "title": "CLI task", "state": "open", "priority": "high", "created_at": "2026-07-12T23:02:00Z", "updated_at": "2026-07-12T23:02:00Z"})
	runCommand("task put", func(out, errOut *bytes.Buffer) int {
		return runTasks(cfg, "test", []string{"put", "--file", taskPath}, out, errOut)
	})
	var taskListOut, taskListErr bytes.Buffer
	if code := runTasks(cfg, "test", []string{"list"}, &taskListOut, &taskListErr); code != 0 || !strings.Contains(taskListOut.String(), "CLI task") {
		t.Fatalf("task list code=%d out=%s err=%s", code, taskListOut.String(), taskListErr.String())
	}
	runCommand("task remove", func(out, errOut *bytes.Buffer) int {
		return runTasks(cfg, "test", []string{"remove", "task_20260712aa01bb01"}, out, errOut)
	})
	runCommand("project remove", func(out, errOut *bytes.Buffer) int {
		return runProjects(cfg, "test", []string{"remove", "demo-app"}, out, errOut)
	})
	if data, err := os.ReadFile(marker); err != nil || string(data) != "yes" {
		t.Fatalf("source changed data=%q err=%v", data, err)
	}
}

func TestStage6CLITemplatesDoNotRequireState(t *testing.T) {
	cfg := presetCLIConfig(t)
	cfg.Roots.StateRoot = filepath.Join(t.TempDir(), "missing")
	for _, tc := range []struct {
		name   string
		call   func(*bytes.Buffer, *bytes.Buffer) int
		schema string
	}{
		{name: "status", call: func(out, errOut *bytes.Buffer) int {
			return runLedger(cfg, "test", []string{"status", "--template"}, out, errOut)
		}, schema: "derby.project-status-input.v1"},
		{name: "append", call: func(out, errOut *bytes.Buffer) int {
			return runLedger(cfg, "test", []string{"append", "--template"}, out, errOut)
		}, schema: "derby.ledger-append-input.v1"},
		{name: "task", call: func(out, errOut *bytes.Buffer) int {
			return runTasks(cfg, "test", []string{"put", "--template"}, out, errOut)
		}, schema: "derby.task-input.v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := tc.call(&out, &errOut); code != 0 {
				t.Fatalf("code=%d err=%s", code, errOut.String())
			}
			var value map[string]any
			if err := json.Unmarshal(out.Bytes(), &value); err != nil {
				t.Fatal(err)
			}
			if value["schema_version"] != tc.schema {
				t.Fatalf("out=%s", out.String())
			}
		})
	}
	if _, err := os.Stat(cfg.Roots.StateRoot); !os.IsNotExist(err) {
		t.Fatalf("templates mutated state: %v", err)
	}
}

func TestProjectCLIHonorsExclusiveStateLock(t *testing.T) {
	cfg := presetCLIConfig(t)
	lock, err := store.AcquireStateRootLock(cfg.Roots.StateRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	var out, errOut bytes.Buffer
	if code := runProjects(cfg, "test", []string{"list"}, &out, &errOut); code == 0 || !strings.Contains(errOut.String(), "state root lock") {
		t.Fatalf("code=%d err=%s", code, errOut.String())
	}
}
