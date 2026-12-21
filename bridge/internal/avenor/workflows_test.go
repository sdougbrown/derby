package avenor

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeWorkflowFixture materializes one instance directory under root.
func writeWorkflowFixture(t *testing.T, root, id, snapshot string, events ...string) string {
	t.Helper()
	dir := filepath.Join(root, "instances", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir instance: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workflow.json"), []byte(snapshot), 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	if len(events) > 0 {
		body := strings.Join(events, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(dir, "events.ndjson"), []byte(body), 0o600); err != nil {
			t.Fatalf("write events: %v", err)
		}
	}
	return dir
}

func workflowSnapshotJSON(t *testing.T, instance map[string]any) string {
	t.Helper()
	snapshot := map[string]any{"schema_version": 1, "instance": instance}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	return string(data)
}

func TestWorkflowsListAndPathSafety(t *testing.T) {
	root := t.TempDir()
	writeWorkflowFixture(t, root, "wf-old", workflowSnapshotJSON(t, map[string]any{
		"workflow_id":      "wf-old",
		"instance_id":      "wf-old",
		"template_id":      "nightly",
		"template_version": "3",
		"revision":         4,
		"created_at":       "2026-12-01T10:00:00Z",
		"updated_at":       "2026-12-01T11:00:00Z",
		"status":           "active",
		"activations": []map[string]any{
			{"node_id": "start", "status": "satisfied"},
			{"node_id": "review", "status": "running"},
		},
		"attempts": []map[string]any{
			{"attempt_id": "a1", "status": "failed", "identity": map[string]any{"node_id": "review"}},
			{"attempt_id": "a2", "status": "running", "identity": map[string]any{"node_id": "review"}},
			{"attempt_id": "a3", "status": "succeeded", "identity": map[string]any{"node_id": "start"}},
		},
		"gates": []map[string]any{
			{"gate_instance_id": "g1", "gate_id": "approve", "activation_id": "act-1", "status": "pending"},
		},
		"params": map[string]any{"prompt": "secret prompt"},
	}))
	writeWorkflowFixture(t, root, "wf-new", workflowSnapshotJSON(t, map[string]any{
		"workflow_id":      "wf-new",
		"template_id":      "nightly",
		"template_version": "3",
		"created_at":       "2026-12-02T09:00:00Z",
		"updated_at":       "2026-12-02T12:00:00Z",
		"status":           "completed",
		"activations": []map[string]any{
			{"node_id": "start", "status": "satisfied"},
		},
	}))

	outside := t.TempDir()
	writeWorkflowFixture(t, outside, "escaped", workflowSnapshotJSON(t, map[string]any{
		"workflow_id": "escaped",
		"status":      "active",
	}))
	linked := filepath.Join(root, "instances", "linked")
	if err := os.Symlink(filepath.Join(outside, "instances", "escaped"), linked); err != nil {
		t.Fatalf("symlink instance: %v", err)
	}

	workflows := Workflows{Root: root}
	list, err := workflows.List(0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if !list.Available {
		t.Fatal("List reported an unavailable root")
	}
	if len(list.Workflows) != 2 {
		t.Fatalf("List returned %d workflows, want 2 (symlink skipped): %+v", len(list.Workflows), list.Workflows)
	}
	if list.Workflows[0].WorkflowID != "wf-new" || list.Workflows[1].WorkflowID != "wf-old" {
		t.Fatalf("List order = %s, %s; want newest first", list.Workflows[0].WorkflowID, list.Workflows[1].WorkflowID)
	}
	old := list.Workflows[1]
	if old.TemplateID != "nightly" || old.TemplateVersion != "3" || old.State != "active" {
		t.Fatalf("summary = %+v", old)
	}
	if got := old.NodeCounts["running"]; got != 1 {
		t.Fatalf("node_counts[running] = %d, want 1 (%+v)", got, old.NodeCounts)
	}
	if got := old.NodeCounts["satisfied"]; got != 1 {
		t.Fatalf("node_counts[satisfied] = %d, want 1 (%+v)", got, old.NodeCounts)
	}

	detail, err := workflows.Inspect("wf-old")
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if detail.State != "active" || detail.TemplateVersion != "3" || detail.Revision != 4 {
		t.Fatalf("detail = %+v", detail)
	}
	if len(detail.Nodes) != 2 {
		t.Fatalf("nodes = %+v, want 2", detail.Nodes)
	}
	var review WorkflowNode
	for _, node := range detail.Nodes {
		if node.NodeID == "review" {
			review = node
		}
	}
	if review.State != "running" || review.AttemptCount != 2 || review.LatestAttemptState != "running" {
		t.Fatalf("review node = %+v", review)
	}
	if len(detail.Gates) != 1 || detail.Gates[0].GateID != "approve" || detail.Gates[0].State != "pending" {
		t.Fatalf("gates = %+v", detail.Gates)
	}
	encoded, err := json.Marshal(detail)
	if err != nil {
		t.Fatalf("marshal detail: %v", err)
	}
	if strings.Contains(string(encoded), "secret prompt") {
		t.Fatalf("detail leaked instance params: %s", encoded)
	}

	for _, bad := range []string{"../x", "..", ".", "a/b", "", strings.Repeat("x", 129), "x\x00y"} {
		if _, err := workflows.Inspect(bad); !errors.Is(err, ErrInvalidWorkflowID) {
			t.Fatalf("Inspect(%q) error = %v, want ErrInvalidWorkflowID", bad, err)
		}
	}
	if _, err := workflows.Inspect("linked"); !errors.Is(err, ErrUnsafeWorkflowPath) {
		t.Fatalf("Inspect(symlink) error = %v, want ErrUnsafeWorkflowPath", err)
	}
	if _, err := workflows.Inspect("missing"); !errors.Is(err, ErrWorkflowNotFound) {
		t.Fatalf("Inspect(missing) error = %v, want ErrWorkflowNotFound", err)
	}
	if _, err := workflows.Events("../x", 0, 10); !errors.Is(err, ErrInvalidWorkflowID) {
		t.Fatalf("Events(../x) error = %v, want ErrInvalidWorkflowID", err)
	}
	if _, err := workflows.Events("linked", 0, 10); !errors.Is(err, ErrUnsafeWorkflowPath) {
		t.Fatalf("Events(symlink) error = %v, want ErrUnsafeWorkflowPath", err)
	}

	missing, err := (Workflows{Root: filepath.Join(root, "absent")}).List(0)
	if err != nil {
		t.Fatalf("List(missing root): %v", err)
	}
	if missing.Available || len(missing.Workflows) != 0 {
		t.Fatalf("missing root = %+v, want unavailable and empty", missing)
	}
}

func TestWorkflowEventsAfterSeqAndPreviews(t *testing.T) {
	root := t.TempDir()
	longReason := strings.Repeat("r", 3<<10)
	writeWorkflowFixture(t, root, "wf-1", workflowSnapshotJSON(t, map[string]any{
		"workflow_id": "wf-1",
		"status":      "active",
	}),
		`{"id":"e1","kind":"workflow.event.instantiated","sequence":1,"at":"2026-12-01T10:00:00Z","identity":{"node_id":"start","attempt_id":"a1"},"outputs":[{"value":"secret output"}]}`,
		`{"id":"e2","kind":"workflow.event.attempt_terminated","sequence":2,"at":"2026-12-01T10:01:00Z","attempt_id":"a1","attempt_status":"succeeded","outcome":"pass","reason":"`+longReason+`","error_text":"boom"}`,
		`{"id":"e3","kind":"workflow.event.transition","sequence":3,"identity":{"node_id":"review"},"transition":{"outcome":"pass","target_node_id":"done"}}`,
		`not json`,
	)

	workflows := Workflows{Root: root}
	page, err := workflows.Events("wf-1", 0, 2)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if page.LatestSeq != 3 {
		t.Fatalf("latest_seq = %d, want 3", page.LatestSeq)
	}
	if !page.HasMore {
		t.Fatal("has_more = false, want true")
	}
	if len(page.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(page.Events))
	}
	if page.Events[0].NodeID != "start" || page.Events[0].AttemptID != "a1" {
		t.Fatalf("event identity = %+v", page.Events[0])
	}
	if got := len(page.Events[1].Detail); got > maxWorkflowPreview {
		t.Fatalf("detail = %d bytes, want <= %d", got, maxWorkflowPreview)
	}
	if !strings.Contains(page.Events[1].Detail, "attempt=succeeded") || !strings.Contains(page.Events[1].Detail, "error=boom") {
		t.Fatalf("detail = %q", page.Events[1].Detail)
	}
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatalf("marshal page: %v", err)
	}
	if strings.Contains(string(encoded), "secret output") {
		t.Fatalf("events leaked outputs: %s", encoded)
	}

	page, err = workflows.Events("wf-1", 2, 10)
	if err != nil {
		t.Fatalf("Events after 2: %v", err)
	}
	if len(page.Events) != 1 || page.Events[0].Sequence != 3 {
		t.Fatalf("events after 2 = %+v", page.Events)
	}
	if page.Events[0].Detail != "transition=pass to done" {
		t.Fatalf("transition detail = %q", page.Events[0].Detail)
	}
	if page.HasMore {
		t.Fatal("has_more = true, want false")
	}

	page, err = workflows.Events("wf-1", 99, 10)
	if err != nil {
		t.Fatalf("Events after 99: %v", err)
	}
	if len(page.Events) != 0 || page.LatestSeq != 3 {
		t.Fatalf("events after 99 = %+v, want empty page with latest_seq 3", page)
	}
}

func TestDefaultWorkflowRoot(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	if got := DefaultWorkflowRoot(); got != filepath.Join("/state", "avenor", "workflows") {
		t.Fatalf("DefaultWorkflowRoot with absolute XDG = %q", got)
	}
	t.Setenv("XDG_STATE_HOME", "relative/state")
	t.Setenv("HOME", "/home/tester")
	if got := DefaultWorkflowRoot(); got != filepath.Join("/home/tester", ".avenor", "workflows") {
		t.Fatalf("DefaultWorkflowRoot with relative XDG = %q", got)
	}
}
