package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sdougbrown/derby/internal/contractmatrix"
)

type row struct {
	ID        string `json:"id"`
	Category  string `json:"category"`
	Key       string `json:"key"`
	Fixture   string `json:"fixture"`
	Test      string `json:"test"`
	SwiftTest string `json:"swift_test,omitempty"`
}

type namedCase struct {
	Name string `json:"name"`
}

type rawStateFixture map[string]json.RawMessage

const (
	swiftContractTests = "ios/DerbyCoreTests/DerbyCoreTests.swift"
	swiftStateTests    = "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
	swiftStoreTests    = "ios/DerbyCoreTests/StoreFixtureTests.swift"
)

var stateTests = map[string]string{
	"approval":     "bridge/internal/approvals/types_test.go",
	"conversation": "bridge/internal/conversations/types_test.go",
	"job":          "bridge/internal/jobs/types_test.go",
	"upload":       "bridge/internal/uploads/types_test.go",
}

var threatRows = []row{
	{ID: "threat-auth-bearer-required", Category: "threat", Key: "auth.bearer_required_on_api", Fixture: contractmatrix.APITupleFixturePath, Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-network-loopback-only", Category: "threat", Key: "network.loopback_only_bind", Fixture: "contracts/config.schema.json", Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-network-tailnet-boundary", Category: "threat", Key: "network.tailnet_https_proxy_boundary", Fixture: "docs/decisions/0001-deployment-baseline.md", Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-filesystem-registered-roots", Category: "threat", Key: "filesystem.registered_project_roots_only", Fixture: contractmatrix.APITupleFixturePath, Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-filesystem-no-symlink-escape", Category: "threat", Key: "filesystem.no_symlink_escape", Fixture: "contracts/config.schema.json", Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-filesystem-blocked-sensitive-paths", Category: "threat", Key: "filesystem.block_dotgit_credentials_and_build_dirs", Fixture: "contracts/config.schema.json", Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-git-sanitized-runner", Category: "threat", Key: "git.no_shell_alias_hooks_or_helpers", Fixture: contractmatrix.APITupleFixturePath, Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-approval-separate-execute", Category: "threat", Key: "approval.separate_approve_and_execute", Fixture: "contracts/fixtures/state-machines/v1/approval.json", Test: "bridge/internal/approvals/types_test.go"},
	{ID: "threat-uploads-exact-private-bounded", Category: "threat", Key: "uploads.exact_length_private_and_single_claim", Fixture: contractmatrix.APITupleFixturePath, Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-reasoning-hidden-forbidden", Category: "threat", Key: "reasoning.hidden_chain_of_thought_forbidden", Fixture: "contracts/events.schema.json", Test: "bridge/internal/contracts/contracts_test.go"},
	{ID: "threat-ui-inert-only", Category: "threat", Key: "generated_ui.inert_action_requests_only", Fixture: "contracts/ui-blocks.schema.json", Test: "bridge/internal/contracts/contracts_test.go"},
}

func main() {
	spec, err := contractmatrix.LoadSpec("contracts/openapi.yaml")
	if err != nil {
		panic(err)
	}
	if err := writeFixture(contractmatrix.APITupleFixturePath, contractmatrix.BuildAPITupleFixture(spec)); err != nil {
		panic(err)
	}
	idempotencyFixture, err := contractmatrix.BuildIdempotencyFixture(spec)
	if err != nil {
		panic(err)
	}
	if err := writeFixture(contractmatrix.IdempotencyFixturePath, idempotencyFixture); err != nil {
		panic(err)
	}

	rows := make([]row, 0)
	rows = append(rows, apiRows(spec)...)
	rows = append(rows, stateRows()...)
	rows = append(rows, configRows()...)
	rows = append(rows, idempotencyRows(idempotencyFixture)...)
	rows = append(rows, fixtureRows("event", []string{"contracts/fixtures/events/valid/*.json", "contracts/fixtures/events/invalid/*.json"}, "bridge/internal/contracts/contracts_test.go", swiftContractTests)...)
	rows = append(rows, fixtureRows("ui", []string{"contracts/fixtures/ui-blocks/valid/*.json", "contracts/fixtures/ui-blocks/invalid/*.json"}, "bridge/internal/contracts/contracts_test.go", swiftContractTests)...)
	rows = append(rows, fixtureRows("config_fixture", []string{"contracts/fixtures/config/valid/*.json", "contracts/fixtures/config/invalid/*.json"}, "bridge/internal/contracts/contracts_test.go", swiftContractTests)...)
	rows = append(rows, fixtureRows("store", []string{"contracts/fixtures/stores/v1/*.json"}, "bridge/internal/store/types_test.go", swiftStoreTests)...)
	rows = append(rows, threatRows...)
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })

	payload, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		panic(err)
	}
	fmt.Println("# Derby Stage 1 Test Matrix")
	fmt.Println()
	fmt.Println("Stage 1 freezes Derby's wire semantics, shared state transitions, limits, and security boundaries before bridge and iOS implementation diverge into parallel lanes. Any incompatible contract change requires a synchronization checkpoint, regenerated fixtures and matrix rows, and green Go and Swift contract suites before either lane resumes.")
	fmt.Println()
	fmt.Println("Each object below is one traceability row. `key` is the frozen operation/status/error tuple, fixture case, configured default, idempotency outcome, or threat boundary; `fixture`, `test`, and optional `swift_test` identify its executable evidence.")
	fmt.Println()
	fmt.Println("```json")
	fmt.Println(string(payload))
	fmt.Println("```")
}

func writeFixture(path string, fixture any) error {
	payload, err := contractmatrix.MarshalFixture(fixture)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, payload, 0o644)
}

func apiRows(spec *contractmatrix.Spec) []row {
	fixture := contractmatrix.BuildAPITupleFixture(spec)
	rows := make([]row, 0, len(fixture.Rows))
	for _, tuple := range fixture.Rows {
		rows = append(rows, row{
			ID:        fmt.Sprintf("api-%s-%d-%s", slug(tuple.OperationID), tuple.Status, slug(tuple.Outcome)),
			Category:  "api",
			Key:       fmt.Sprintf("%s|%d|%s", tuple.OperationID, tuple.Status, tuple.Outcome),
			Fixture:   contractmatrix.APITupleFixturePath,
			Test:      "bridge/internal/contracts/matrix_test.go",
			SwiftTest: swiftStoreTests,
		})
	}
	return rows
}

func idempotencyRows(fixture contractmatrix.IdempotencyFixture) []row {
	rows := make([]row, 0, len(fixture.Rows))
	for _, c := range fixture.Rows {
		rows = append(rows, row{
			ID:        fmt.Sprintf("idem-%s-%s", slug(c.OperationID), slug(c.Case)),
			Category:  "idempotency",
			Key:       fmt.Sprintf("%s|%s|%d|%s|replayed=%t", c.OperationID, c.Case, c.Status, c.Outcome, c.IdempotencyReplayed),
			Fixture:   contractmatrix.IdempotencyFixturePath,
			Test:      "bridge/internal/contracts/matrix_test.go",
			SwiftTest: swiftStoreTests,
		})
	}
	return rows
}

func fixtureRows(category string, patterns []string, goTest, swiftTest string) []row {
	var paths []string
	for _, pattern := range patterns {
		matched, err := filepath.Glob(pattern)
		if err != nil {
			panic(err)
		}
		paths = append(paths, matched...)
	}
	sort.Strings(paths)
	rows := make([]row, 0, len(paths))
	for _, path := range paths {
		relative := strings.TrimPrefix(filepath.ToSlash(path), "contracts/fixtures/")
		rows = append(rows, row{
			ID:        fmt.Sprintf("%s-%s", slug(category), slug(relative)),
			Category:  category,
			Key:       relative,
			Fixture:   filepath.ToSlash(path),
			Test:      goTest,
			SwiftTest: swiftTest,
		})
	}
	return rows
}

func stateRows() []row {
	paths, err := filepath.Glob("contracts/fixtures/state-machines/v1/*.json")
	if err != nil {
		panic(err)
	}
	var rows []row
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			panic(err)
		}
		var raw rawStateFixture
		if err := json.Unmarshal(data, &raw); err != nil {
			panic(err)
		}
		var machine string
		if err := json.Unmarshal(raw["machine"], &machine); err != nil {
			panic(err)
		}
		for key, value := range raw {
			if !strings.HasSuffix(key, "_rows") {
				continue
			}
			var cases []namedCase
			if err := json.Unmarshal(value, &cases); err != nil {
				panic(err)
			}
			for _, c := range cases {
				rows = append(rows, row{
					ID:        fmt.Sprintf("state-%s-%s-%s", slug(machine), slug(key), slug(c.Name)),
					Category:  "state",
					Key:       fmt.Sprintf("%s|%s|%s", machine, key, c.Name),
					Fixture:   filepath.ToSlash(path),
					Test:      stateTests[machine],
					SwiftTest: swiftStateTests,
				})
			}
		}
	}
	return rows
}

func configRows() []row {
	data, err := os.ReadFile("contracts/config.schema.json")
	if err != nil {
		panic(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		panic(err)
	}
	props := schema["properties"].(map[string]any)
	roots := []string{"limits", "pagination", "validation"}
	var rows []row
	for _, root := range roots {
		walkConfig(root, props[root].(map[string]any), &rows)
	}
	return rows
}

func walkConfig(path string, node map[string]any, rows *[]row) {
	if value, ok := node["default"]; ok {
		*rows = append(*rows, row{ID: fmt.Sprintf("config-%s", slug(path)), Category: "config", Key: fmt.Sprintf("%s=%s", path, canonical(value)), Fixture: "contracts/config.schema.json", Test: "bridge/internal/contracts/matrix_test.go", SwiftTest: swiftContractTests})
	}
	if value, ok := node["const"]; ok {
		*rows = append(*rows, row{ID: fmt.Sprintf("config-%s", slug(path)), Category: "config", Key: fmt.Sprintf("%s=%s", path, canonical(value)), Fixture: "contracts/config.schema.json", Test: "bridge/internal/contracts/matrix_test.go", SwiftTest: swiftContractTests})
	}
	childProps, ok := node["properties"].(map[string]any)
	if !ok {
		return
	}
	keys := make([]string, 0, len(childProps))
	for key := range childProps {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		child, ok := childProps[key].(map[string]any)
		if !ok {
			continue
		}
		walkConfig(path+"."+key, child, rows)
	}
}

func canonical(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func slug(value string) string {
	value = strings.ToLower(value)
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(strings.ReplaceAll(strings.ReplaceAll(b.String(), "--", "-"), "--", "-"), "-")
}
