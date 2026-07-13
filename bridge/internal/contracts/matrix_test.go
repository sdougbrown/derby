package contracts_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/internal/contractmatrix"
)

type matrixRow struct {
	ID        string `json:"id"`
	Category  string `json:"category"`
	Key       string `json:"key"`
	Fixture   string `json:"fixture"`
	Test      string `json:"test"`
	SwiftTest string `json:"swift_test"`
}

var stage2OperationIDs = map[string]bool{
	"getHealth": true, "getSystem": true, "listRuntimeCapabilities": true,
	"listBackendInstances": true, "getBackendInstance": true,
	"listRunPresets": true, "getRunPreset": true,
	"listConversations": true, "createConversation": true, "getConversation": true,
	"listConversationMessages": true, "listConversationJobs": true, "createConversationJob": true,
	"listJobs": true, "getJob": true, "cancelJob": true, "retryJob": true,
}

var requiredStage2BehaviorKeys = []string{
	"config.strict-json-and-loopback-only",
	"auth.constant-time-bearer-and-minimum-strength",
	"http.request-id-and-stable-envelopes",
	"http.structured-logs-redact-authorization",
	"http.body-framing-timeouts-and-concurrency",
	"http.graceful-shutdown-retains-lock-until-drained",
	"store.exclusive-state-root-lock",
	"store.atomic-json-rmw-and-private-modes",
	"store.catalog-wal-roll-forward-and-idempotency-replay",
	"store.ndjson-partial-tail-recovery-midfile-refusal",
	"store.startup-schema-validation-before-serving",
	"store.permission-dry-run-snapshot-and-idempotent-apply",
	"store.drain-lock-order-manifest-and-hash-verification",
	"store.quiesced-verified-nondestructive-restore",
	"presets.local-owner-exclusive-cli",
}

var requiredThreatKeys = []string{
	"auth.bearer_required_on_api",
	"network.loopback_only_bind",
	"network.tailnet_https_proxy_boundary",
	"filesystem.registered_project_roots_only",
	"filesystem.no_symlink_escape",
	"filesystem.block_dotgit_credentials_and_build_dirs",
	"git.no_shell_alias_hooks_or_helpers",
	"approval.separate_approve_and_execute",
	"uploads.exact_length_private_and_single_claim",
	"reasoning.hidden_chain_of_thought_forbidden",
	"generated_ui.inert_action_requests_only",
}

func TestTestMatrixCompleteness(t *testing.T) {
	rows, raw := loadMatrixRows(t)
	for _, forbidden := range []string{"TODO", "TBD", "placeholder"} {
		if strings.Contains(strings.ToUpper(raw), strings.ToUpper(forbidden)) {
			t.Fatalf("matrix contains forbidden token %q", forbidden)
		}
	}
	seenIDs := map[string]bool{}
	seenCategoryKeys := map[string]bool{}
	for _, row := range rows {
		if row.ID == "" || row.Category == "" || row.Key == "" || row.Fixture == "" || row.Test == "" {
			t.Fatalf("matrix row has blank field: %+v", row)
		}
		if seenIDs[row.ID] {
			t.Fatalf("duplicate matrix id %s", row.ID)
		}
		seenIDs[row.ID] = true
		categoryKey := row.Category + "|" + row.Key
		if seenCategoryKeys[categoryKey] {
			t.Fatalf("duplicate matrix category/key %s", categoryKey)
		}
		seenCategoryKeys[categoryKey] = true
		paths := []string{row.Fixture, row.Test}
		if row.SwiftTest != "" {
			paths = append(paths, row.SwiftTest)
		}
		for _, rel := range paths {
			if _, err := os.Stat(filepath.Join(repoRoot, rel)); err != nil {
				t.Fatalf("matrix path %s missing for row %s: %v", rel, row.ID, err)
			}
		}
		if requiresSwiftEvidence(row.Category) && row.SwiftTest == "" {
			t.Fatalf("matrix row %s must identify Swift evidence", row.ID)
		}
	}

	assertCategoryKeys(t, rows, "api", expectedAPIKeys(t))
	assertCategoryFixture(t, rows, "api", contractmatrix.APITupleFixturePath)
	assertCategoryKeys(t, rows, "stage2_api", expectedStage2APIKeys(t))
	assertCategoryFixture(t, rows, "stage2_api", contractmatrix.APITupleFixturePath)
	assertCategoryKeys(t, rows, "stage2_behavior", requiredStage2BehaviorKeys)
	assertCategoryKeys(t, rows, "state", expectedStateKeys(t))
	assertCategoryKeys(t, rows, "config", expectedConfigKeys(t))
	assertCategoryKeys(t, rows, "idempotency", expectedIdempotencyKeys(t))
	assertCategoryFixture(t, rows, "idempotency", contractmatrix.IdempotencyFixturePath)
	assertCategoryKeys(t, rows, "event", expectedFixtureKeys(t, "contracts/fixtures/events/valid/*.json", "contracts/fixtures/events/invalid/*.json"))
	assertCategoryKeys(t, rows, "ui", expectedFixtureKeys(t, "contracts/fixtures/ui-blocks/valid/*.json", "contracts/fixtures/ui-blocks/invalid/*.json"))
	assertCategoryKeys(t, rows, "config_fixture", expectedFixtureKeys(t, "contracts/fixtures/config/valid/*.json", "contracts/fixtures/config/invalid/*.json"))
	assertCategoryKeys(t, rows, "store", expectedFixtureKeys(t, "contracts/fixtures/stores/v1/*.json"))
	assertRequiredCategoryKeys(t, rows, "threat", requiredThreatKeys)
}

func loadMatrixRows(t *testing.T) ([]matrixRow, string) {
	t.Helper()
	path := filepath.Join(repoRoot, "docs/test-matrix.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read matrix: %v", err)
	}
	raw := string(data)
	re := regexp.MustCompile("(?s)```json\\n(.*)\\n```")
	matches := re.FindStringSubmatch(raw)
	if matches == nil {
		t.Fatalf("docs/test-matrix.md must contain one json code fence")
	}
	var rows []matrixRow
	if err := json.Unmarshal([]byte(matches[1]), &rows); err != nil {
		t.Fatalf("decode matrix rows: %v", err)
	}
	return rows, raw
}

func assertCategoryKeys(t *testing.T, rows []matrixRow, category string, expected []string) {
	t.Helper()
	actual := categoryKeys(rows, category)
	sort.Strings(actual)
	sort.Strings(expected)
	if !reflect.DeepEqual(actual, expected) {
		missing := difference(expected, actual)
		extra := difference(actual, expected)
		t.Fatalf("matrix category %s mismatch\nmissing: %v\nextra: %v", category, missing, extra)
	}
}

func assertRequiredCategoryKeys(t *testing.T, rows []matrixRow, category string, required []string) {
	t.Helper()
	actualSet := map[string]bool{}
	for _, key := range categoryKeys(rows, category) {
		actualSet[key] = true
	}
	for _, key := range required {
		if !actualSet[key] {
			t.Fatalf("matrix category %s missing required key %s", category, key)
		}
	}
}

func assertCategoryFixture(t *testing.T, rows []matrixRow, category, fixture string) {
	t.Helper()
	for _, row := range rows {
		if row.Category == category && row.Fixture != fixture {
			t.Fatalf("matrix category %s row %s must use fixture %s, got %s", category, row.ID, fixture, row.Fixture)
		}
	}
}

func requiresSwiftEvidence(category string) bool {
	switch category {
	case "api", "state", "config", "idempotency", "event", "ui", "config_fixture", "store":
		return true
	default:
		return false
	}
}

func expectedFixtureKeys(t *testing.T, patterns ...string) []string {
	t.Helper()
	var keys []string
	for _, pattern := range patterns {
		paths, err := filepath.Glob(filepath.Join(repoRoot, pattern))
		if err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		for _, path := range paths {
			relative, err := filepath.Rel(filepath.Join(repoRoot, "contracts/fixtures"), path)
			if err != nil {
				t.Fatalf("relative fixture path: %v", err)
			}
			keys = append(keys, filepath.ToSlash(relative))
		}
	}
	return keys
}

func categoryKeys(rows []matrixRow, category string) []string {
	keys := []string{}
	for _, row := range rows {
		if row.Category == category {
			keys = append(keys, row.Key)
		}
	}
	return keys
}

func expectedAPIKeys(t *testing.T) []string {
	t.Helper()
	spec := loadSpec(t)
	fixture := loadAPITupleFixture(t)
	wantFixture := contractmatrix.BuildAPITupleFixture(spec)
	if !reflect.DeepEqual(fixture, wantFixture) {
		t.Fatalf("api tuple fixture mismatch\nwant: %+v\ngot: %+v", wantFixture, fixture)
	}
	keys := make([]string, 0, len(fixture.Rows))
	for _, tuple := range fixture.Rows {
		keys = append(keys, fmt.Sprintf("%s|%d|%s", tuple.OperationID, tuple.Status, tuple.Outcome))
	}
	return keys
}

func expectedStage2APIKeys(t *testing.T) []string {
	t.Helper()
	fixture := loadAPITupleFixture(t)
	keys := make([]string, 0)
	for _, tuple := range fixture.Rows {
		if stage2OperationIDs[tuple.OperationID] {
			keys = append(keys, fmt.Sprintf("%s|%d|%s", tuple.OperationID, tuple.Status, tuple.Outcome))
		}
	}
	return keys
}

func expectedIdempotencyKeys(t *testing.T) []string {
	t.Helper()
	spec := loadSpec(t)
	fixture := loadIdempotencyFixture(t)
	wantFixture, err := contractmatrix.BuildIdempotencyFixture(spec)
	if err != nil {
		t.Fatalf("build idempotency fixture: %v", err)
	}
	if !reflect.DeepEqual(fixture, wantFixture) {
		t.Fatalf("idempotency fixture mismatch\nwant: %+v\ngot: %+v", wantFixture, fixture)
	}
	keys := make([]string, 0, len(fixture.Rows))
	for _, c := range fixture.Rows {
		keys = append(keys, fmt.Sprintf("%s|%s|%d|%s|replayed=%t", c.OperationID, c.Case, c.Status, c.Outcome, c.IdempotencyReplayed))
	}
	return keys
}

func loadSpec(t *testing.T) *contractmatrix.Spec {
	t.Helper()
	spec, err := contractmatrix.LoadSpec(filepath.Join(repoRoot, "contracts/openapi.yaml"))
	if err != nil {
		t.Fatalf("load openapi spec: %v", err)
	}
	return spec
}

func loadAPITupleFixture(t *testing.T) contractmatrix.APITupleFixture {
	t.Helper()
	path := filepath.Join(repoRoot, contractmatrix.APITupleFixturePath)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read api tuple fixture: %v", err)
	}
	var fixture contractmatrix.APITupleFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("decode api tuple fixture: %v", err)
	}
	if fixture.SchemaVersion != contractmatrix.APITupleSchemaVersion {
		t.Fatalf("unexpected api tuple schema version %q", fixture.SchemaVersion)
	}
	return fixture
}

func loadIdempotencyFixture(t *testing.T) contractmatrix.IdempotencyFixture {
	t.Helper()
	path := filepath.Join(repoRoot, contractmatrix.IdempotencyFixturePath)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read idempotency fixture: %v", err)
	}
	var fixture contractmatrix.IdempotencyFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("decode idempotency fixture: %v", err)
	}
	if fixture.SchemaVersion != contractmatrix.IdempotencySchemaVersion {
		t.Fatalf("unexpected idempotency schema version %q", fixture.SchemaVersion)
	}
	return fixture
}

func expectedStateKeys(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(repoRoot, "contracts/fixtures/state-machines/v1/*.json"))
	if err != nil {
		t.Fatalf("glob state fixtures: %v", err)
	}
	var keys []string
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		var machine string
		if err := json.Unmarshal(raw["machine"], &machine); err != nil {
			t.Fatalf("decode machine %s: %v", path, err)
		}
		for key, payload := range raw {
			if !strings.HasSuffix(key, "_rows") {
				continue
			}
			var rows []struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(payload, &rows); err != nil {
				t.Fatalf("decode %s %s: %v", path, key, err)
			}
			for _, row := range rows {
				keys = append(keys, fmt.Sprintf("%s|%s|%s", machine, key, row.Name))
			}
		}
	}
	sort.Strings(keys)
	return keys
}

func expectedConfigKeys(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, "contracts/config.schema.json"))
	if err != nil {
		t.Fatalf("read config schema: %v", err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("decode config schema: %v", err)
	}
	props := schema["properties"].(map[string]any)
	var keys []string
	for _, root := range []string{"limits", "pagination", "validation"} {
		walkConfigKeys(root, props[root].(map[string]any), &keys)
	}
	sort.Strings(keys)
	return keys
}

func walkConfigKeys(path string, node map[string]any, keys *[]string) {
	if value, ok := node["default"]; ok {
		*keys = append(*keys, fmt.Sprintf("%s=%s", path, canonicalValue(value)))
	}
	if value, ok := node["const"]; ok {
		*keys = append(*keys, fmt.Sprintf("%s=%s", path, canonicalValue(value)))
	}
	childProps, ok := node["properties"].(map[string]any)
	if !ok {
		return
	}
	childKeys := make([]string, 0, len(childProps))
	for key := range childProps {
		childKeys = append(childKeys, key)
	}
	sort.Strings(childKeys)
	for _, key := range childKeys {
		child, ok := childProps[key].(map[string]any)
		if !ok {
			continue
		}
		walkConfigKeys(path+"."+key, child, keys)
	}
}

func canonicalValue(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func difference(left, right []string) []string {
	rightSet := map[string]bool{}
	for _, item := range right {
		rightSet[item] = true
	}
	out := []string{}
	for _, item := range left {
		if !rightSet[item] {
			out = append(out, item)
		}
	}
	return out
}
