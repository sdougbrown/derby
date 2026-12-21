package avenor

import (
	"context"
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"os"
	"path/filepath"
	"testing"
)

func TestSupervisorsCountsSocketsAndToleratesMissingDir(t *testing.T) {
	dir := shortSocketsDir(t)
	if count, err := Supervisors(dir); err != nil || count != 0 {
		t.Fatalf("empty dir: %d, %v", count, err)
	}
	avenortest.NewAt(t, SupervisorSocket(dir, "poo", "counted"))
	if err := os.WriteFile(filepath.Join(dir, "unrelated.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if count, err := Supervisors(dir); err != nil || count != 1 {
		t.Fatalf("one supervisor: %d, %v", count, err)
	}
	if count, err := Supervisors(filepath.Join(dir, "missing")); err != nil || count != 0 {
		t.Fatalf("missing dir: %d, %v", count, err)
	}
	if count, err := Supervisors(""); err != nil || count != 0 {
		t.Fatalf("empty path: %d, %v", count, err)
	}
}

func TestLocalConversationsBuildsRowsFromSupervisors(t *testing.T) {
	dir := shortSocketsDir(t)
	supervisor := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "local-session"))
	supervisor.SetRows(
		map[string]any{"runtime_id": "rt_old", "session_id": "local-session", "label": "old", "started_at": 10},
		map[string]any{"runtime_id": "rt_new", "session_id": "local-session", "label": "new",
			"backend": "poo", "model": "horse", "dir": "/work", "status": "running", "started_at": 20},
	)
	// A stale socket with no listener must be skipped, not fail the list.
	if err := os.WriteFile(filepath.Join(dir, supervisorSocketPrefix+"dead.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rows, err := LocalConversations(context.Background(), dir)
	if err != nil {
		t.Fatalf("local conversations: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	row := rows[0]
	if row.ConversationID != "local-session" || row.Label != "new" || row.Model != "horse" ||
		row.Dir != "/work" || row.Status != "running" || row.ActivityAt != 20 {
		t.Fatalf("row = %+v", row)
	}
	empty, err := LocalConversations(context.Background(), filepath.Join(dir, "missing"))
	if err != nil || len(empty) != 0 {
		t.Fatalf("missing dir rows = %+v, %v", empty, err)
	}
}
