package avenor

import (
	"context"
	"encoding/json"
	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"strings"
	"testing"
)

func runRow(runtimeID string, fields ...any) map[string]any {
	row := map[string]any{"runtime_id": runtimeID}
	for i := 0; i+1 < len(fields); i += 2 {
		key, _ := fields[i].(string)
		row[key] = fields[i+1]
	}
	return row
}

func childIDs(runs []Run) []string {
	ids := make([]string, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.RuntimeID)
	}
	return ids
}

func TestRunsNestsChildSupervisor(t *testing.T) {
	ctx := context.Background()

	t.Run("nested", func(t *testing.T) {
		dir := shortSocketsDir(t)
		root := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "parent-session"))
		child := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "child-session"))
		root.SetRows(
			runRow("rt_parent", "backend", "poo", "session_id", "child-session", "started_at", float64(100)),
			runRow("rt_same", "parent_id", "rt_parent", "started_at", float64(50)),
			runRow("rt_other", "started_at", float64(200)),
			runRow("rt_orphan", "parent_id", "missing", "started_at", float64(150)),
		)
		child.SetRows(
			runRow("rt_grandchild", "started_at", float64(10)),
		)

		res := Runs(ctx, dir, "parent-session")
		if res.Supervisor != "available" || res.Truncated {
			t.Fatalf("Runs = %+v, want available and not truncated", res)
		}
		if got, want := strings.Join(childIDs(res.Runs), ","), "rt_parent,rt_orphan,rt_other"; got != want {
			t.Fatalf("top-level runs = %s, want %s", got, want)
		}
		parent := res.Runs[0]
		if got, want := strings.Join(childIDs(parent.Children), ","), "rt_grandchild,rt_same"; got != want {
			t.Fatalf("parent children = %s, want %s", got, want)
		}
	})

	t.Run("depth cap", func(t *testing.T) {
		dir := shortSocketsDir(t)
		for level := 0; level < 5; level++ {
			fs := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "depth-session-"+string(rune('0'+level))))
			if level == 4 {
				fs.SetRows(runRow("rt_level4"))
				continue
			}
			fs.SetRows(runRow("rt_level"+string(rune('0'+level)),
				"backend", "poo",
				"session_id", "depth-session-"+string(rune('0'+level+1)),
				"started_at", float64(level),
			))
		}

		res := Runs(ctx, dir, "depth-session-0")
		if res.Supervisor != "available" || !res.Truncated {
			t.Fatalf("Runs = %+v, want available and truncated", res)
		}
		if len(res.Runs) != 1 || res.Runs[0].RuntimeID != "rt_level0" {
			t.Fatalf("root runs = %+v", res.Runs)
		}
		node := res.Runs[0]
		for level := 1; level <= 3; level++ {
			if len(node.Children) != 1 {
				t.Fatalf("level %d children = %+v", level, node.Children)
			}
			node = node.Children[0]
		}
		if node.RuntimeID != "rt_level3" {
			t.Fatalf("leaf = %q, want rt_level3", node.RuntimeID)
		}
		if len(node.Children) != 0 {
			t.Fatalf("depth > 4 attached: %+v", node.Children)
		}
	})

	t.Run("total cap", func(t *testing.T) {
		dir := shortSocketsDir(t)
		root := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "many-session"))
		rows := make([]map[string]any, 0, 250)
		for i := 0; i < 250; i++ {
			rows = append(rows, runRow("rt_"+threeDigits(i), "started_at", float64(i)))
		}
		root.SetRows(rows...)

		res := Runs(ctx, dir, "many-session")
		if res.Supervisor != "available" || !res.Truncated {
			t.Fatalf("Runs = available:%s truncated:%v", res.Supervisor, res.Truncated)
		}
		if len(res.Runs) != maxRunTotal {
			t.Fatalf("len(runs) = %d, want %d", len(res.Runs), maxRunTotal)
		}
		if res.Runs[0].RuntimeID != "rt_000" || res.Runs[maxRunTotal-1].RuntimeID != "rt_199" {
			t.Fatalf("cap boundaries = %q..%q", res.Runs[0].RuntimeID, res.Runs[maxRunTotal-1].RuntimeID)
		}
	})
}

func threeDigits(n int) string {
	return string([]byte{byte('0' + n/100), byte('0' + (n/10)%10), byte('0' + n%10)})
}

func TestRunsFallsBackToEffectiveIdentity(t *testing.T) {
	ctx := context.Background()
	dir := shortSocketsDir(t)
	root := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "roster-session"))
	root.SetRows(
		runRow(
			"rt_1",
			"label", "roster-horse",
			"effective_agent", "horse",
			"effective_backend", "poo",
			"effective_model", "ollama-cloud/deepseek-v4.1-flash:1214",
			"status", "running",
			"phase", "working",
		),
	)

	res := Runs(ctx, dir, "roster-session")
	if res.Supervisor != "available" || len(res.Runs) != 1 {
		t.Fatalf("Runs = %+v", res)
	}
	got := res.Runs[0]
	if got.Agent != "horse" || got.Backend != "poo" || got.Model != "ollama-cloud/deepseek-v4.1-flash:1214" {
		t.Fatalf("effective identity fallback = agent:%q backend:%q model:%q", got.Agent, got.Backend, got.Model)
	}
}

func TestRunsMissingSupervisorIsNone(t *testing.T) {
	res := Runs(context.Background(), shortSocketsDir(t), "missing-session")
	if res.Supervisor != "none" || res.Error != "" || res.Truncated {
		t.Fatalf("Runs = %+v, want supervisor none", res)
	}
	if res.Runs == nil || len(res.Runs) != 0 {
		t.Fatalf("Runs = %#v, want empty non-nil slice", res.Runs)
	}
	data, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"runs":[]`) {
		t.Fatalf("JSON = %s, want empty runs array", data)
	}
}

func TestRunsAllowlist(t *testing.T) {
	dir := shortSocketsDir(t)
	root := avenortest.NewAt(t, SupervisorSocket(dir, "poo", "allow-session"))
	root.SetRows(map[string]any{
		"runtime_id":         "rt_1",
		"label":              "build",
		"agent":              "coder",
		"backend":            "poo",
		"effective_backend":  "poo",
		"model":              "provider/model",
		"status":             "running",
		"phase":              "working",
		"phase_label":        "testing",
		"pending_permission": true,
		"parent_id":          "",
		"dir":                "/repo",
		"session_id":         "ses-other",
		"started_at":         float64(5),
		"latest_seq":         float64(9),
		"exit_code":          float64(0),
		"usage": map[string]any{
			"input_tokens":  float64(1),
			"output_tokens": float64(2),
			"total_tokens":  float64(3),
			"secret_usage":  "SECRET_USAGE",
		},
		"final_output":  "SECRET_FINAL",
		"event_path":    "/secret/events.ndjson",
		"on_event":      "/secret/on-event",
		"sentinel_file": "/secret/sentinel.env",
		"pid":           float64(4242),
		"token":         "SECRET_TOKEN",
		"permission":    map[string]any{"raw": "SECRET_PERMISSION"},
		"rawInput":      "SECRET_INPUT",
		"children":      []any{"SECRET_CHILD"},
	})

	res := Runs(context.Background(), dir, "allow-session")
	if res.Supervisor != "available" || len(res.Runs) != 1 {
		t.Fatalf("Runs = %+v", res)
	}
	data, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, forbidden := range []string{
		"SECRET_FINAL", "SECRET_TOKEN", "SECRET_PERMISSION", "SECRET_INPUT",
		"SECRET_USAGE", "SECRET_CHILD",
		"final_output", "event_path", "on_event", "sentinel_file", `"pid"`,
		`"token"`, `"permission"`, "rawInput", "effective_backend",
	} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("result JSON leaked %q: %s", forbidden, text)
		}
	}
	for _, allowed := range []string{
		`"runtime_id":"rt_1"`, `"exit_code":0`, `"total_tokens":3`, `"pending_permission":true`,
	} {
		if !strings.Contains(text, allowed) {
			t.Fatalf("result JSON missing %q: %s", allowed, text)
		}
	}
}
