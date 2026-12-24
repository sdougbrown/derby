package avenor

import (
	"context"
	"errors"
	"os"
	"sort"
	"strconv"
)

const (
	maxRunDepth = 4
	maxRunTotal = 200
)

// RunUsage is the allowlisted token usage of one run.
type RunUsage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
}

// Run is one allowlisted supervisor runtime row, with nested children.
type Run struct {
	RuntimeID         string    `json:"runtime_id"`
	Label             string    `json:"label"`
	Agent             string    `json:"agent"`
	Backend           string    `json:"backend"`
	Model             string    `json:"model"`
	Status            string    `json:"status"`
	Phase             string    `json:"phase"`
	PhaseLabel        string    `json:"phase_label"`
	PendingPermission bool      `json:"pending_permission"`
	ParentID          string    `json:"parent_id"`
	Dir               string    `json:"dir"`
	SessionID         string    `json:"session_id"`
	StartedAt         int64     `json:"started_at"`
	LatestSeq         int64     `json:"latest_seq"`
	ExitCode          *int      `json:"exit_code,omitempty"`
	Usage             *RunUsage `json:"usage,omitempty"`
	CurrentTool       string    `json:"current_tool,omitempty"`
	Children          []Run     `json:"children"`
}

// RunsResult is the derby/avenor.runs result.
type RunsResult struct {
	SessionID  string `json:"session_id"`
	Supervisor string `json:"supervisor"`
	Error      string `json:"error,omitempty"`
	Runs       []Run  `json:"runs"`
	Truncated  bool   `json:"truncated"`
}

type runNode struct {
	run              Run
	sessionID        string
	backend          string
	effectiveBackend string
	parentID         string
	children         []*runNode
}

type runWalkState struct {
	ctx        context.Context
	socketsDir string
	decorate   func(*Run)
	visited    map[string]bool
	count      int
	truncated  bool
}

// Runs reads the supervisor for sessionID and returns its allowlisted run
// tree, following poo child conversation supervisors and parent_id links.
func Runs(ctx context.Context, socketsDir, sessionID string) RunsResult {
	return RunsWithDecorator(ctx, socketsDir, sessionID, nil)
}

// RunsWithDecorator is Runs with a hook applied to every run row, so a live
// Watcher can fill derived fields such as CurrentTool.
func RunsWithDecorator(ctx context.Context, socketsDir, sessionID string, decorate func(*Run)) RunsResult {
	result := RunsResult{SessionID: sessionID, Runs: []Run{}}
	rootSock := SupervisorSocket(socketsDir, "poo", sessionID)
	rows, control, err := listSupervisor(ctx, rootSock)
	if err != nil {
		if errors.Is(err, ErrNoSupervisor) {
			result.Supervisor = "none"
			return result
		}
		result.Supervisor = "error"
		result.Error = err.Error()
		return result
	}
	defer control.Close()

	result.Supervisor = "available"
	state := &runWalkState{
		ctx:        ctx,
		socketsDir: socketsDir,
		decorate:   decorate,
		visited:    map[string]bool{rootSock: true},
	}
	top := state.buildLevel(rows, 1)
	result.Runs = state.convertNodes(top)
	result.Truncated = state.truncated
	return result
}

func listSupervisor(ctx context.Context, socketPath string) ([]map[string]any, *Control, error) {
	control, err := Dial(ctx, socketPath)
	if err != nil {
		return nil, nil, err
	}
	rows, err := control.List(ctx)
	if err != nil {
		_ = control.Close()
		return nil, nil, err
	}
	return rows, control, nil
}

func (s *runWalkState) buildLevel(rows []map[string]any, depth int) []*runNode {
	sorted := append([]map[string]any{}, rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		si, sj := int64Field(sorted[i], "started_at"), int64Field(sorted[j], "started_at")
		if si != sj {
			return si < sj
		}
		return stringField(sorted[i], "runtime_id") < stringField(sorted[j], "runtime_id")
	})

	if remaining := maxRunTotal - s.count; len(sorted) > remaining {
		s.truncated = true
		sorted = sorted[:remaining]
	}

	nodes := make([]*runNode, 0, len(sorted))
	byID := make(map[string]*runNode, len(sorted))
	for _, row := range sorted {
		node := nodeFromRow(row)
		if _, duplicate := byID[node.run.RuntimeID]; duplicate {
			continue
		}
		s.count++
		nodes = append(nodes, node)
		byID[node.run.RuntimeID] = node
	}

	parentOf := make(map[string]*runNode, len(nodes))
	top := make([]*runNode, 0, len(nodes))
	for _, node := range nodes {
		parent := byID[node.parentID]
		if parent != nil && parent != node && !wouldCycle(node, parent, parentOf) {
			parentOf[node.run.RuntimeID] = parent
			parent.children = append(parent.children, node)
			continue
		}
		top = append(top, node)
	}

	for _, node := range nodes {
		s.attachChildSupervisor(node, depth)
	}
	return top
}

func wouldCycle(node, parent *runNode, parentOf map[string]*runNode) bool {
	seen := map[*runNode]bool{node: true}
	for cur := parent; cur != nil; cur = parentOf[cur.run.RuntimeID] {
		if seen[cur] {
			return true
		}
		seen[cur] = true
	}
	return false
}

func (s *runWalkState) attachChildSupervisor(node *runNode, depth int) {
	if node.sessionID == "" {
		return
	}
	if node.backend != "poo" && node.effectiveBackend != "poo" {
		return
	}
	socketPath := SupervisorSocket(s.socketsDir, "poo", node.sessionID)
	if s.visited[socketPath] {
		return
	}
	if _, err := os.Stat(socketPath); err != nil {
		return
	}
	if depth >= maxRunDepth {
		s.truncated = true
		return
	}
	if s.count >= maxRunTotal {
		s.truncated = true
		return
	}
	s.visited[socketPath] = true
	rows, control, err := listSupervisor(s.ctx, socketPath)
	if err != nil {
		return
	}
	defer control.Close()
	node.children = append(node.children, s.buildLevel(rows, depth+1)...)
}

func nodeFromRow(row map[string]any) *runNode {
	backend := stringField(row, "backend")
	effectiveBackend := stringField(row, "effective_backend")
	runBackend := backend
	if runBackend == "" {
		runBackend = effectiveBackend
	}
	agent := stringField(row, "agent")
	if agent == "" {
		agent = stringField(row, "effective_agent")
	}
	model := stringField(row, "model")
	if model == "" {
		model = stringField(row, "effective_model")
	}
	sessionID := stringField(row, "session_id")
	run := Run{
		RuntimeID:         stringField(row, "runtime_id"),
		Label:             stringField(row, "label"),
		Agent:             agent,
		Backend:           runBackend,
		Model:             model,
		Status:            stringField(row, "status"),
		Phase:             stringField(row, "phase"),
		PhaseLabel:        stringField(row, "phase_label"),
		PendingPermission: boolField(row, "pending_permission"),
		ParentID:          stringField(row, "parent_id"),
		Dir:               stringField(row, "dir"),
		SessionID:         sessionID,
		StartedAt:         int64Field(row, "started_at"),
		LatestSeq:         int64Field(row, "latest_seq"),
		Children:          []Run{},
	}
	if code, ok := optionalInt(row, "exit_code"); ok {
		codeInt := int(code)
		run.ExitCode = &codeInt
	}
	if usage, ok := row["usage"].(map[string]any); ok {
		run.Usage = &RunUsage{
			InputTokens:  int64Field(usage, "input_tokens"),
			OutputTokens: int64Field(usage, "output_tokens"),
			TotalTokens:  int64Field(usage, "total_tokens"),
		}
	}
	return &runNode{
		run:              run,
		sessionID:        sessionID,
		backend:          backend,
		effectiveBackend: effectiveBackend,
		parentID:         run.ParentID,
	}
}

func (s *runWalkState) convertNodes(nodes []*runNode) []Run {
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].run.StartedAt != nodes[j].run.StartedAt {
			return nodes[i].run.StartedAt < nodes[j].run.StartedAt
		}
		return nodes[i].run.RuntimeID < nodes[j].run.RuntimeID
	})
	out := make([]Run, 0, len(nodes))
	for _, node := range nodes {
		run := node.run
		run.Children = s.convertNodes(node.children)
		if s.decorate != nil {
			s.decorate(&run)
		}
		out = append(out, run)
	}
	return out
}

func stringField(m map[string]any, key string) string {
	value, _ := m[key].(string)
	return value
}

func boolField(m map[string]any, key string) bool {
	value, _ := m[key].(bool)
	return value
}

func int64Field(m map[string]any, key string) int64 {
	value, _ := optionalInt(m, key)
	return value
}

func optionalInt(m map[string]any, key string) (int64, bool) {
	value, present := m[key]
	if !present || value == nil {
		return 0, false
	}
	switch n := value.(type) {
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	case string:
		parsed, err := strconv.ParseInt(n, 10, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}
