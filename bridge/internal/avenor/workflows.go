package avenor

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	defaultWorkflowLimit = 100
	maxWorkflowEvents    = 200
	maxWorkflowPreview   = 2 << 10
	maxWorkflowSnapshot  = 64 << 20
	maxWorkflowEventLine = 4 << 20
)

var (
	// ErrInvalidWorkflowID reports an instance id that is not a plain
	// filesystem-safe name.
	ErrInvalidWorkflowID = errors.New("invalid workflow id")
	// ErrUnsafeWorkflowPath reports a workflow path that resolves through a
	// symlink, so reading it could leave the workflow root.
	ErrUnsafeWorkflowPath = errors.New("unsafe workflow path")
	// ErrWorkflowNotFound reports an id with no instance directory under the
	// workflow root.
	ErrWorkflowNotFound = errors.New("workflow not found")
)

// workflowIDPattern accepts one path element only: no separators, no dots as a
// whole element, so an id can never address a parent directory.
var workflowIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// Workflows reads the Avenor workflow state root on disk. Avenor writes one
// directory per instance holding an authoritative snapshot and event log, so
// no supervisor or hub connection is involved.
type Workflows struct {
	Root string
}

// DefaultWorkflowRoot returns the workflow state root Avenor uses for this
// user: an absolute $XDG_STATE_HOME wins, otherwise $HOME/.avenor.
func DefaultWorkflowRoot() string {
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "avenor", "workflows")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".avenor", "workflows")
}

// WorkflowSummary is one allowlisted instance row of the workflow list.
type WorkflowSummary struct {
	WorkflowID      string         `json:"workflow_id"`
	TemplateID      string         `json:"template_id"`
	TemplateVersion string         `json:"template_version"`
	State           string         `json:"state"`
	CreatedAt       time.Time      `json:"created_at,omitzero"`
	UpdatedAt       time.Time      `json:"updated_at,omitzero"`
	NodeCounts      map[string]int `json:"node_counts"`
}

// WorkflowList is the derby/avenor.workflows result. Available is false when
// the configured root holds no instances directory.
type WorkflowList struct {
	Root      string            `json:"root"`
	Available bool              `json:"available"`
	Workflows []WorkflowSummary `json:"workflows"`
	Truncated bool              `json:"truncated,omitempty"`
}

// WorkflowNode is one node of an inspected instance, reduced to its latest
// visit state and attempt tally.
type WorkflowNode struct {
	NodeID             string `json:"node_id"`
	State              string `json:"state,omitempty"`
	AttemptCount       int    `json:"attempt_count"`
	LatestAttemptState string `json:"latest_attempt_state,omitempty"`
}

// WorkflowGate is one gate instance of an inspected workflow.
type WorkflowGate struct {
	GateID       string `json:"gate_id"`
	ActivationID string `json:"activation_id,omitempty"`
	State        string `json:"state"`
	Outcome      string `json:"outcome,omitempty"`
}

// WorkflowDetail is the allowlisted snapshot of one instance: identity,
// state, timestamps, node states and gate states. Prompts, outputs and
// evidence are dropped entirely.
type WorkflowDetail struct {
	WorkflowID      string         `json:"workflow_id"`
	InstanceID      string         `json:"instance_id,omitempty"`
	TemplateID      string         `json:"template_id"`
	TemplateVersion string         `json:"template_version"`
	Revision        int64          `json:"revision"`
	State           string         `json:"state"`
	TerminalOutcome string         `json:"terminal_outcome,omitempty"`
	CreatedAt       time.Time      `json:"created_at,omitzero"`
	UpdatedAt       time.Time      `json:"updated_at,omitzero"`
	Nodes           []WorkflowNode `json:"nodes"`
	Gates           []WorkflowGate `json:"gates"`
}

// WorkflowEvent is one allowlisted line of an instance's event log.
type WorkflowEvent struct {
	Sequence  int64     `json:"sequence"`
	Kind      string    `json:"kind"`
	At        time.Time `json:"at,omitzero"`
	NodeID    string    `json:"node_id,omitempty"`
	AttemptID string    `json:"attempt_id,omitempty"`
	Detail    string    `json:"detail,omitempty"`
}

// WorkflowEventsPage is the derby/avenor.workflow_events result.
type WorkflowEventsPage struct {
	WorkflowID string          `json:"workflow_id"`
	Events     []WorkflowEvent `json:"events"`
	LatestSeq  int64           `json:"latest_seq"`
	HasMore    bool            `json:"has_more"`
}

type workflowInstanceWire struct {
	WorkflowID      string    `json:"workflow_id"`
	InstanceID      string    `json:"instance_id"`
	TemplateID      string    `json:"template_id"`
	TemplateVersion string    `json:"template_version"`
	Revision        int64     `json:"revision"`
	Status          string    `json:"status"`
	TerminalOutcome string    `json:"terminal_outcome"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`

	Activations []struct {
		NodeID string `json:"node_id"`
		Status string `json:"status"`
	} `json:"activations"`
	Attempts []struct {
		Status   string `json:"status"`
		Identity struct {
			NodeID string `json:"node_id"`
		} `json:"identity"`
	} `json:"attempts"`
	Gates []struct {
		ID           string `json:"gate_instance_id"`
		GateID       string `json:"gate_id"`
		ActivationID string `json:"activation_id"`
		Status       string `json:"status"`
		Outcome      string `json:"outcome"`
	} `json:"gates"`
}

type workflowSnapshotWire struct {
	Instance workflowInstanceWire `json:"instance"`
}

type workflowEventWire struct {
	Kind      string    `json:"kind"`
	Sequence  int64     `json:"sequence"`
	At        time.Time `json:"at,omitzero"`
	AttemptID string    `json:"attempt_id"`
	Identity  struct {
		NodeID    string `json:"node_id"`
		AttemptID string `json:"attempt_id"`
	} `json:"identity"`
	Reason        string `json:"reason"`
	Outcome       string `json:"outcome"`
	AttemptStatus string `json:"attempt_status"`
	MarkerKind    string `json:"marker_kind"`
	MarkerLabel   string `json:"marker_label"`
	StopReason    string `json:"stop_reason"`
	ErrorText     string `json:"error_text"`
	Transition    *struct {
		Outcome      string `json:"outcome"`
		TargetNodeID string `json:"target_node_id"`
	} `json:"transition"`
	Gate *struct {
		Status  string `json:"status"`
		Outcome string `json:"outcome"`
	} `json:"gate"`
}

// List reads <root>/instances/*/workflow.json, newest updated_at first. A
// missing root is reported as unavailable rather than as an error, and an
// instance that is a symlink or holds an unreadable snapshot is skipped.
func (w Workflows) List(limit int) (WorkflowList, error) {
	root := w.root()
	out := WorkflowList{Root: root, Workflows: []WorkflowSummary{}}
	if root == "" {
		return out, nil
	}
	instancesDir := filepath.Join(root, "instances")
	if ok, err := isRealDir(instancesDir); err != nil {
		return out, err
	} else if !ok {
		return out, nil
	}
	out.Available = true
	entries, err := os.ReadDir(instancesDir)
	if err != nil {
		return out, err
	}
	summaries := make([]WorkflowSummary, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		dir, err := w.instanceDir(entry.Name())
		if err != nil {
			continue
		}
		instance, err := readWorkflowInstance(dir)
		if err != nil {
			continue
		}
		summaries = append(summaries, summarizeInstance(entry.Name(), instance))
	}
	sort.Slice(summaries, func(i, j int) bool {
		if !summaries[i].UpdatedAt.Equal(summaries[j].UpdatedAt) {
			return summaries[i].UpdatedAt.After(summaries[j].UpdatedAt)
		}
		return summaries[i].WorkflowID < summaries[j].WorkflowID
	})
	limit = clampLimit(limit, defaultWorkflowLimit)
	if len(summaries) > limit {
		summaries = summaries[:limit]
		out.Truncated = true
	}
	out.Workflows = summaries
	return out, nil
}

// Available reports whether the root holds a real instances directory. It
// reads one directory entry, so status can answer without walking snapshots.
func (w Workflows) Available() bool {
	root := w.root()
	if root == "" {
		return false
	}
	ok, err := isRealDir(filepath.Join(root, "instances"))
	return err == nil && ok
}

// Inspect returns the allowlisted snapshot of one instance.
func (w Workflows) Inspect(id string) (WorkflowDetail, error) {
	dir, err := w.instanceDir(id)
	if err != nil {
		return WorkflowDetail{}, err
	}
	instance, err := readWorkflowInstance(dir)
	if err != nil {
		return WorkflowDetail{}, err
	}
	return detailFromInstance(id, instance), nil
}

// Events reads events.ndjson lines with sequence > afterSeq, oldest first. A
// missing event log is an empty page, not an error.
func (w Workflows) Events(id string, afterSeq int64, limit int) (WorkflowEventsPage, error) {
	dir, err := w.instanceDir(id)
	if err != nil {
		return WorkflowEventsPage{}, err
	}
	page := WorkflowEventsPage{WorkflowID: id, Events: []WorkflowEvent{}}
	path := filepath.Join(dir, "events.ndjson")
	if ok, statErr := isRealFile(path); statErr != nil || !ok {
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return page, statErr
		}
		return page, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return page, fmt.Errorf("open workflow events: %w", err)
	}
	defer file.Close()
	limit = clampLimit(limit, maxWorkflowEvents)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), maxWorkflowEventLine)
	matched := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var raw workflowEventWire
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		if raw.Sequence > page.LatestSeq {
			page.LatestSeq = raw.Sequence
		}
		if raw.Sequence <= afterSeq {
			continue
		}
		matched++
		if len(page.Events) >= limit {
			continue
		}
		page.Events = append(page.Events, workflowEventFromWire(raw))
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return page, fmt.Errorf("read workflow events: %w", err)
	}
	page.HasMore = matched > limit
	return page, nil
}

func (w Workflows) root() string {
	if w.Root != "" {
		return w.Root
	}
	return DefaultWorkflowRoot()
}

// instanceDir validates id and returns its instance directory, refusing an id
// that is not one plain element and a directory that is a symlink.
func (w Workflows) instanceDir(id string) (string, error) {
	if !workflowIDPattern.MatchString(id) || id == "." || id == ".." {
		return "", fmt.Errorf("%w: %q", ErrInvalidWorkflowID, id)
	}
	root := w.root()
	if root == "" {
		return "", fmt.Errorf("%w: %q", ErrWorkflowNotFound, id)
	}
	dir := filepath.Join(root, "instances", id)
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%w: %q", ErrWorkflowNotFound, id)
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: %q is a symlink", ErrUnsafeWorkflowPath, id)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: %q is not a directory", ErrUnsafeWorkflowPath, id)
	}
	return dir, nil
}

// isRealDir reports whether path is a directory reached without a symlink.
func isRealDir(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, nil
	}
	return true, nil
}

// isRealFile reports whether path is a regular file reached without a symlink.
func isRealFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

// readWorkflowInstance decodes one instance's snapshot without rejecting
// unknown fields, so a newer Avenor snapshot still yields the allowlisted
// subset.
func readWorkflowInstance(dir string) (workflowInstanceWire, error) {
	path := filepath.Join(dir, "workflow.json")
	if ok, err := isRealFile(path); err != nil {
		return workflowInstanceWire{}, err
	} else if !ok {
		return workflowInstanceWire{}, fmt.Errorf("%w: %s is not a regular file", ErrUnsafeWorkflowPath, path)
	}
	file, err := os.Open(path)
	if err != nil {
		return workflowInstanceWire{}, fmt.Errorf("open workflow snapshot: %w", err)
	}
	defer file.Close()
	var snapshot workflowSnapshotWire
	decoder := json.NewDecoder(io.LimitReader(file, maxWorkflowSnapshot))
	if err := decoder.Decode(&snapshot); err != nil {
		return workflowInstanceWire{}, fmt.Errorf("decode workflow snapshot: %w", err)
	}
	return snapshot.Instance, nil
}

// nodeRollup reduces the instance's activations and attempts to one state and
// one attempt tally per node. The last activation and last attempt in the log
// are the latest visit, which is how Avenor appends them.
func nodeRollup(instance workflowInstanceWire) []WorkflowNode {
	order := make([]string, 0, len(instance.Activations)+len(instance.Attempts))
	nodes := make(map[string]*WorkflowNode, len(instance.Activations)+len(instance.Attempts))
	lookup := func(id string) *WorkflowNode {
		node, ok := nodes[id]
		if !ok {
			node = &WorkflowNode{NodeID: id}
			nodes[id] = node
			order = append(order, id)
		}
		return node
	}
	for _, activation := range instance.Activations {
		if activation.NodeID == "" {
			continue
		}
		lookup(activation.NodeID).State = activation.Status
	}
	for _, attempt := range instance.Attempts {
		if attempt.Identity.NodeID == "" {
			continue
		}
		node := lookup(attempt.Identity.NodeID)
		node.AttemptCount++
		node.LatestAttemptState = attempt.Status
	}
	rows := make([]WorkflowNode, 0, len(order))
	for _, id := range order {
		rows = append(rows, *nodes[id])
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].NodeID < rows[j].NodeID })
	return rows
}

func summarizeInstance(id string, instance workflowInstanceWire) WorkflowSummary {
	summary := WorkflowSummary{
		WorkflowID:      id,
		TemplateID:      instance.TemplateID,
		TemplateVersion: instance.TemplateVersion,
		State:           instance.Status,
		CreatedAt:       instance.CreatedAt,
		UpdatedAt:       instance.UpdatedAt,
		NodeCounts:      map[string]int{},
	}
	for _, node := range nodeRollup(instance) {
		if node.State == "" {
			continue
		}
		summary.NodeCounts[node.State]++
	}
	return summary
}

func detailFromInstance(id string, instance workflowInstanceWire) WorkflowDetail {
	detail := WorkflowDetail{
		WorkflowID:      id,
		InstanceID:      instance.InstanceID,
		TemplateID:      instance.TemplateID,
		TemplateVersion: instance.TemplateVersion,
		Revision:        instance.Revision,
		State:           instance.Status,
		TerminalOutcome: instance.TerminalOutcome,
		CreatedAt:       instance.CreatedAt,
		UpdatedAt:       instance.UpdatedAt,
		Nodes:           nodeRollup(instance),
		Gates:           []WorkflowGate{},
	}
	for _, gate := range instance.Gates {
		detail.Gates = append(detail.Gates, WorkflowGate{
			GateID:       gate.GateID,
			ActivationID: gate.ActivationID,
			State:        gate.Status,
			Outcome:      gate.Outcome,
		})
	}
	sort.Slice(detail.Gates, func(i, j int) bool {
		if detail.Gates[i].GateID != detail.Gates[j].GateID {
			return detail.Gates[i].GateID < detail.Gates[j].GateID
		}
		return detail.Gates[i].ActivationID < detail.Gates[j].ActivationID
	})
	return detail
}

func workflowEventFromWire(raw workflowEventWire) WorkflowEvent {
	attemptID := raw.AttemptID
	if attemptID == "" {
		attemptID = raw.Identity.AttemptID
	}
	event := WorkflowEvent{
		Sequence:  raw.Sequence,
		Kind:      raw.Kind,
		At:        raw.At,
		NodeID:    raw.Identity.NodeID,
		AttemptID: attemptID,
		Detail:    clampText(workflowEventDetail(raw), maxWorkflowPreview),
	}
	return event
}

// workflowEventDetail composes a bounded human-readable line from the event
// fields that carry no prompt, output or path.
func workflowEventDetail(raw workflowEventWire) string {
	parts := make([]string, 0, 6)
	add := func(label, value string) {
		if value == "" {
			return
		}
		// Cap each field on its own so one long reason cannot push the later
		// fields out of the joined preview.
		value = clampText(value, maxWorkflowPreview/4)
		if label == "" {
			parts = append(parts, value)
			return
		}
		parts = append(parts, label+"="+value)
	}
	add("outcome", raw.Outcome)
	add("attempt", raw.AttemptStatus)
	add("marker", raw.MarkerKind)
	add("label", raw.MarkerLabel)
	add("stop", raw.StopReason)
	add("transition", transitionText(raw.Transition))
	add("gate", gateText(raw.Gate))
	add("reason", raw.Reason)
	add("error", raw.ErrorText)
	return strings.Join(parts, "; ")
}

func transitionText(transition *struct {
	Outcome      string `json:"outcome"`
	TargetNodeID string `json:"target_node_id"`
}) string {
	if transition == nil {
		return ""
	}
	if transition.TargetNodeID == "" {
		return transition.Outcome
	}
	if transition.Outcome == "" {
		return "to " + transition.TargetNodeID
	}
	return transition.Outcome + " to " + transition.TargetNodeID
}

func gateText(gate *struct {
	Status  string `json:"status"`
	Outcome string `json:"outcome"`
}) string {
	if gate == nil {
		return ""
	}
	if gate.Outcome == "" {
		return gate.Status
	}
	if gate.Status == "" {
		return gate.Outcome
	}
	return gate.Status + "/" + gate.Outcome
}

func clampLimit(limit, max int) int {
	if limit <= 0 || limit > max {
		return max
	}
	return limit
}
