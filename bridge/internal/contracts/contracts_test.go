package contracts_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/domain"
)

var repoRoot = filepath.Clean(filepath.Join("..", "..", ".."))

func TestContractJSONFilesParseAndValidate(t *testing.T) {
	tests := []struct {
		glob  string
		valid bool
		kind  string
	}{
		{"contracts/fixtures/api/valid/*.json", true, "api"},
		{"contracts/fixtures/api/invalid/*.json", false, "api"},
		{"contracts/fixtures/events/valid/*.json", true, "event"},
		{"contracts/fixtures/events/invalid/*.json", false, "event"},
		{"contracts/fixtures/ui-blocks/valid/*.json", true, "ui"},
		{"contracts/fixtures/ui-blocks/invalid/*.json", false, "ui"},
		{"contracts/fixtures/config/valid/*.json", true, "config"},
		{"contracts/fixtures/config/invalid/*.json", false, "config"},
	}

	for _, tc := range tests {
		paths, err := filepath.Glob(filepath.Join(repoRoot, tc.glob))
		if err != nil {
			t.Fatalf("glob %s: %v", tc.glob, err)
		}
		if len(paths) == 0 {
			t.Fatalf("no fixtures matched %s", tc.glob)
		}
		for _, path := range paths {
			path := path
			t.Run(filepath.Base(path), func(t *testing.T) {
				content, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("read: %v", err)
				}
				var v any
				dec := json.NewDecoder(bytes.NewReader(content))
				dec.DisallowUnknownFields()
				if err := dec.Decode(&v); err != nil {
					t.Fatalf("parse json: %v", err)
				}
				var validateErr error
				switch tc.kind {
				case "api":
					validateErr = validateAPIFixture(v)
				case "event":
					validateErr = validateEvent(v)
				case "ui":
					validateErr = validateUIDocument(v)
				case "config":
					validateErr = validateConfig(v)
				default:
					t.Fatalf("unknown kind %s", tc.kind)
				}
				if tc.valid && validateErr != nil {
					t.Fatalf("expected valid, got %v", validateErr)
				}
				if !tc.valid && validateErr == nil {
					t.Fatalf("expected invalid fixture to fail validation")
				}
			})
		}
	}
}

func TestContractSchemaJSONParses(t *testing.T) {
	for _, rel := range []string{
		"contracts/events.schema.json",
		"contracts/ui-blocks.schema.json",
		"contracts/config.schema.json",
	} {
		path := filepath.Join(repoRoot, rel)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
	}
}

func TestOpenAPISanity(t *testing.T) {
	path := filepath.Join(repoRoot, "contracts/openapi.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read openapi: %v", err)
	}
	text := string(data)
	for _, forbidden := range []string{"TODO", "TBD", "placeholder"} {
		if strings.Contains(strings.ToUpper(text), strings.ToUpper(forbidden)) {
			t.Fatalf("openapi contains forbidden token %q", forbidden)
		}
	}
	for _, want := range []string{
		"/health:",
		"/api/v1/system:",
		"/api/v1/runtime-capabilities:",
		"/api/v1/conversations:",
		"/api/v1/jobs/{jobId}/events:",
		"/api/v1/uploads:",
		"/api/v1/projects/{projectId}/git/status:",
		"/api/v1/approvals/{approvalId}/execute:",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("openapi missing required path %s", want)
		}
	}
	ops := map[string]string{}
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "operationId:") {
			continue
		}
		id := strings.TrimSpace(strings.TrimPrefix(trimmed, "operationId:"))
		if id == "" {
			t.Fatalf("empty operationId on line %d", i+1)
		}
		if prev, ok := ops[id]; ok {
			t.Fatalf("duplicate operationId %s on line %d (previous %s)", id, i+1, prev)
		}
		ops[id] = fmt.Sprintf("line %d", i+1)
	}
	if len(ops) < 30 {
		t.Fatalf("expected a large frozen surface, found only %d operationIds", len(ops))
	}
}

func validateAPIFixture(v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("api fixture must be object")
	}
	if err := requireExactKeys(m, "fixture_schema_version", "operation_id", "request", "response", "request_body"); err != nil {
		return err
	}
	if getString(m, "fixture_schema_version") != "derby.http-fixture.v1" {
		return fmt.Errorf("unexpected fixture schema version")
	}
	op := getString(m, "operation_id")
	if op == "" {
		return fmt.Errorf("missing operation_id")
	}
	request, ok := getMap(m, "request")
	if !ok {
		return fmt.Errorf("request must be object")
	}
	if err := requireExactKeys(request, "method", "path", "headers"); err != nil {
		return fmt.Errorf("request: %w", err)
	}
	if getString(request, "method") == "" || getString(request, "path") == "" {
		return fmt.Errorf("request method/path required")
	}
	requestHeaders, ok := getMap(request, "headers")
	if !ok {
		return fmt.Errorf("request headers must be object")
	}
	if op != "getHealth" && !strings.HasPrefix(getString(requestHeaders, "Authorization"), "Bearer ") {
		return fmt.Errorf("authenticated operation missing bearer authorization")
	}
	response, ok := getMap(m, "response")
	if !ok {
		return fmt.Errorf("response must be object")
	}
	if err := requireExactKeys(response, "status", "headers", "body"); err != nil {
		return fmt.Errorf("response: %w", err)
	}
	if getNumber(response, "status") < 100 {
		return fmt.Errorf("invalid response status")
	}
	headers, ok := getMap(response, "headers")
	if !ok {
		return fmt.Errorf("response headers must be object")
	}
	if getString(headers, "X-Request-ID") == "" {
		return fmt.Errorf("missing X-Request-ID header")
	}
	body, ok := getMap(response, "body")
	if !ok {
		return fmt.Errorf("response body must be object")
	}
	if _, hasData := body["data"]; hasData {
		if len(body) != 1 {
			return fmt.Errorf("success envelope must only contain data")
		}
	} else if errObj, hasError := getMap(body, "error"); hasError {
		if len(body) != 1 {
			return fmt.Errorf("error envelope must only contain error")
		}
		if getString(errObj, "code") == "" || getString(errObj, "message") == "" || getString(errObj, "request_id") == "" {
			return fmt.Errorf("error envelope missing code/message/request_id")
		}
		if getString(errObj, "request_id") != getString(headers, "X-Request-ID") {
			return fmt.Errorf("error request_id/header mismatch")
		}
		return nil
	} else {
		return fmt.Errorf("response body must contain data or error")
	}

	if replayed, ok := headers["Idempotency-Replayed"]; ok {
		if _, ok := replayed.(bool); !ok {
			return fmt.Errorf("Idempotency-Replayed must be boolean")
		}
	}

	data := body["data"]
	switch op {
	case "getHealth":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("health data must be object")
		}
		if getString(obj, "service") != "derby" || getString(obj, "version") == "" {
			return fmt.Errorf("invalid health payload")
		}
		if _, ok := obj["store_ready"].(bool); !ok {
			return fmt.Errorf("health store_ready missing")
		}
	case "listRuntimeCapabilities":
		items, err := pageItemsObject(data, false)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := validateRuntimeCapability(item); err != nil {
				return err
			}
		}
	case "listRunPresets":
		items, err := pageItemsObject(data, true)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := validateRunPreset(item); err != nil {
				return err
			}
		}
	case "createConversation", "getConversation":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("conversation data must be object")
		}
		if err := validateConversation(obj); err != nil {
			return err
		}
	case "createConversationJob", "getJob":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("job data must be object")
		}
		if err := validateJob(obj); err != nil {
			return err
		}
	case "listConversations":
		items, err := pageItemsObject(data, true)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := validateConversation(item); err != nil {
				return err
			}
		}
	case "reserveUpload", "getUpload":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("upload data must be object")
		}
		if err := validateUpload(obj); err != nil {
			return err
		}
	case "getProject":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("project data must be object")
		}
		if err := validateProject(obj); err != nil {
			return err
		}
	case "listProjectSourceEntries":
		items, err := pageItemsObject(data, true)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := validateSourceEntry(item); err != nil {
				return err
			}
		}
	case "getProjectSourceFile":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("source file data must be object")
		}
		if err := validateSourceFile(obj); err != nil {
			return err
		}
	case "patchProjectSourceFile":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("source edit result must be object")
		}
		if getString(obj, "path") == "" || getString(obj, "sha256") == "" {
			return fmt.Errorf("invalid source edit result")
		}
	case "searchProjectSource":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("search result must be object")
		}
		matches, ok := obj["matches"].([]any)
		if !ok || len(matches) == 0 {
			return fmt.Errorf("search matches missing")
		}
		if len(matches) > 200 {
			return fmt.Errorf("search matches exceed limit")
		}
	case "getProjectGitStatus":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("git status must be object")
		}
		if _, ok := getMap(obj, "head"); !ok {
			return fmt.Errorf("git head missing")
		}
	case "getProjectGitDiff":
		obj, ok := data.(map[string]any)
		if !ok || getString(obj, "scope") == "" || getString(obj, "head_sha") == "" {
			return fmt.Errorf("invalid git diff")
		}
	case "listProjectGitLog":
		items, err := pageItemsObject(data, true)
		if err != nil {
			return err
		}
		for _, item := range items {
			if getString(item, "commit_sha") == "" || getString(item, "subject") == "" {
				return fmt.Errorf("invalid git log entry")
			}
		}
	case "createApprovalRequest", "getApproval", "approveApproval":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("approval must be object")
		}
		if err := validateApproval(obj); err != nil {
			return err
		}
	case "executeApproval":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("approval execution result must be object")
		}
		approval, ok := getMap(obj, "approval")
		if !ok {
			return fmt.Errorf("approval execution missing approval")
		}
		if err := validateApproval(approval); err != nil {
			return err
		}
	case "createConversationFork":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("fork result must be object")
		}
		conv, ok := getMap(obj, "conversation")
		if !ok {
			return fmt.Errorf("fork conversation missing")
		}
		if err := validateConversation(conv); err != nil {
			return err
		}
		ctx, ok := getMap(obj, "context")
		if !ok || getString(ctx, "context_sha256") == "" {
			return fmt.Errorf("fork context invalid")
		}
	case "previewConversationPromotion":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("promotion preview must be object")
		}
		if getString(obj, "context_sha256") == "" || getString(obj, "objective") == "" {
			return fmt.Errorf("promotion preview missing fields")
		}
	case "createConversationPromotion":
		obj, ok := data.(map[string]any)
		if !ok {
			return fmt.Errorf("promotion result must be object")
		}
		conv, ok := getMap(obj, "conversation")
		if !ok {
			return fmt.Errorf("promotion conversation missing")
		}
		if err := validateConversation(conv); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unhandled operation_id %s", op)
	}
	return nil
}

func validateEvent(v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("event must be object")
	}
	for _, key := range []string{"schema_version", "stream_id", "event_id", "job_id", "type", "occurred_at", "payload"} {
		if _, ok := m[key]; !ok {
			return fmt.Errorf("missing %s", key)
		}
	}
	if getString(m, "schema_version") != "derby.event.v1" {
		return fmt.Errorf("unexpected schema_version")
	}
	if getString(m, "stream_id") == "" || getString(m, "job_id") == "" || getString(m, "occurred_at") == "" {
		return fmt.Errorf("missing event identity")
	}
	payload, ok := getMap(m, "payload")
	if !ok {
		return fmt.Errorf("payload must be object")
	}
	if hasForbiddenReasoningKeys(payload) {
		return fmt.Errorf("payload contains forbidden reasoning fields")
	}
	switch getString(m, "type") {
	case "job.snapshot":
		job, ok := getMap(payload, "job")
		if !ok {
			return fmt.Errorf("job snapshot missing job")
		}
		return validateJob(job)
	case "job.state":
		if getString(payload, "state") == "" {
			return fmt.Errorf("job.state missing state")
		}
	case "answer.start", "answer.delta", "answer.end", "reasoning_summary.start", "reasoning_summary.delta", "reasoning_summary.end":
		if getString(payload, "message_id") == "" {
			return fmt.Errorf("message event missing message_id")
		}
	case "tool.start", "tool.update", "tool.end":
		if getString(payload, "tool_call_id") == "" {
			return fmt.Errorf("tool event missing tool_call_id")
		}
	case "approval.requested", "approval.resolved":
		if getString(payload, "approval_id") == "" || getString(payload, "state") == "" {
			return fmt.Errorf("approval event missing fields")
		}
	case "artifact.created":
		if getString(payload, "artifact_id") == "" || getString(payload, "name") == "" {
			return fmt.Errorf("artifact event missing fields")
		}
	case "ui_block.created":
		if getString(payload, "message_id") == "" {
			return fmt.Errorf("ui block event missing message_id")
		}
		ui, ok := getMap(payload, "ui")
		if !ok {
			return fmt.Errorf("ui block event missing ui")
		}
		return validateUIDocument(ui)
	default:
		return fmt.Errorf("unsupported event type %s", getString(m, "type"))
	}
	return nil
}

func hasForbiddenReasoningKeys(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			lower := strings.ToLower(k)
			switch lower {
			case "chain_of_thought", "cot", "hidden_reasoning", "reasoning", "encrypted_content", "thinking":
				return true
			}
			if hasForbiddenReasoningKeys(child) {
				return true
			}
		}
	case []any:
		for _, child := range x {
			if hasForbiddenReasoningKeys(child) {
				return true
			}
		}
	}
	return false
}

func validateUIDocument(v any) error {
	serialized, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("serialize ui document: %w", err)
	}
	if len(serialized) > 65536 {
		return fmt.Errorf("ui exceeds serialized byte limit")
	}
	if err := validateGeneratedUIStrings(v); err != nil {
		return err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("ui doc must be object")
	}
	if getString(m, "schema_version") != "derby.ui-blocks.v1" {
		return fmt.Errorf("unexpected ui schema version")
	}
	root, ok := getMap(m, "root")
	if !ok {
		return fmt.Errorf("ui root missing")
	}
	count := 0
	return validateUINode(root, 1, &count)
}

func validateGeneratedUIStrings(v any) error {
	switch value := v.(type) {
	case string:
		if len([]byte(value)) > 8192 {
			return fmt.Errorf("generated UI string exceeds byte limit")
		}
	case map[string]any:
		for _, child := range value {
			if err := validateGeneratedUIStrings(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range value {
			if err := validateGeneratedUIStrings(child); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateUINode(node map[string]any, depth int, count *int) error {
	*count = *count + 1
	if depth > 8 {
		return fmt.Errorf("ui exceeds max depth")
	}
	if *count > 100 {
		return fmt.Errorf("ui exceeds max nodes")
	}
	if _, ok := node["url"]; ok {
		return fmt.Errorf("ui must not contain url fields")
	}
	kind := getString(node, "kind")
	if kind == "" {
		return fmt.Errorf("ui node missing kind")
	}
	checkText := func(keys ...string) error {
		for _, key := range keys {
			if s := getString(node, key); len([]byte(s)) > 8192 {
				return fmt.Errorf("text field %s exceeds byte limit", key)
			}
		}
		return nil
	}
	if err := checkText("text", "label", "title", "description", "confirm_label", "alt_text", "caption"); err != nil {
		return err
	}
	switch kind {
	case "text":
		if getString(node, "text") == "" {
			return fmt.Errorf("text node missing text")
		}
	case "heading":
		if getString(node, "text") == "" {
			return fmt.Errorf("heading missing text")
		}
	case "key_value":
		entries, ok := node["entries"].([]any)
		if !ok || len(entries) == 0 {
			return fmt.Errorf("key_value entries missing")
		}
	case "progress", "gauge", "divider", "spacer", "choices", "image_ref", "audio_ref", "video_ref":
		// shape-specific lightweight checks below
	case "action_request":
		if getString(node, "title") == "" {
			return fmt.Errorf("action_request missing title")
		}
		request, ok := getMap(node, "request")
		if !ok {
			return fmt.Errorf("action_request missing request")
		}
		if err := validateApprovalInput(request); err != nil {
			return err
		}
	case "vertical_stack", "horizontal_stack":
		children, ok := node["children"].([]any)
		if !ok || len(children) == 0 {
			return fmt.Errorf("stack missing children")
		}
		for _, child := range children {
			m, ok := child.(map[string]any)
			if !ok {
				return fmt.Errorf("stack child must be object")
			}
			if err := validateUINode(m, depth+1, count); err != nil {
				return err
			}
		}
	case "toggle_display":
		child, ok := getMap(node, "child")
		if !ok {
			return fmt.Errorf("toggle missing child")
		}
		return validateUINode(child, depth+1, count)
	default:
		return fmt.Errorf("unknown ui kind %s", kind)
	}
	return nil
}

func validateConfig(v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("config must be object")
	}
	if getString(m, "schema_version") != "derby.config.v1" {
		return fmt.Errorf("unexpected config schema version")
	}
	limits, ok := getMap(m, "limits")
	if !ok {
		return fmt.Errorf("limits missing")
	}
	pagination, ok := getMap(m, "pagination")
	if !ok {
		return fmt.Errorf("pagination missing")
	}
	validation, ok := getMap(m, "validation")
	if !ok {
		return fmt.Errorf("validation missing")
	}
	defaultPage := getNumber(pagination, "default_page_size")
	maxPage := getNumber(pagination, "max_page_size")
	if defaultPage < 1 || defaultPage > 100 || maxPage < 1 || maxPage > 500 || defaultPage > maxPage {
		return fmt.Errorf("invalid pagination bounds")
	}
	auth, ok := getMap(validation, "auth")
	if !ok || getNumber(auth, "minimum_token_bits") < 256 {
		return fmt.Errorf("minimum token bits must be >= 256")
	}
	ui, ok := getMap(validation, "generated_ui")
	if !ok {
		return fmt.Errorf("generated_ui missing")
	}
	if getNumber(ui, "max_depth") < 1 || getNumber(ui, "max_nodes") < 1 || getNumber(ui, "max_text_bytes_per_field") < 1 || getNumber(ui, "max_total_json_bytes") < 1024 {
		return fmt.Errorf("invalid generated_ui limits")
	}
	http, ok := getMap(limits, "http")
	if !ok || getNumber(http, "max_concurrent_requests") < 1 || getNumber(http, "max_request_header_bytes") != 32768 {
		return fmt.Errorf("http limits invalid")
	}
	events, ok := getMap(limits, "events")
	if !ok || getNumber(events, "max_journal_bytes") < 5*1024*1024 || getNumber(events, "max_journal_bytes") > 256*1024*1024 {
		return fmt.Errorf("event journal limit invalid")
	}
	jobs, ok := getMap(limits, "jobs")
	if !ok || getNumber(jobs, "max_attachments_per_job") > 10 {
		return fmt.Errorf("jobs limits invalid")
	}
	return nil
}

func pageItemsObject(v any, requirePage bool) ([]map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("page data must be object")
	}
	itemsRaw, ok := m["items"].([]any)
	if !ok {
		return nil, fmt.Errorf("page items missing")
	}
	if requirePage {
		page, ok := getMap(m, "page")
		if !ok {
			return nil, fmt.Errorf("page metadata missing")
		}
		pageSize := getNumber(page, "page_size")
		if pageSize < 1 || pageSize > 100 {
			return nil, fmt.Errorf("page_size out of bounds")
		}
	}
	items := make([]map[string]any, 0, len(itemsRaw))
	for _, item := range itemsRaw {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("page item must be object")
		}
		items = append(items, m)
	}
	return items, nil
}

func validateRuntimeCapability(m map[string]any) error {
	if getString(m, "backend_kind") == "" {
		return fmt.Errorf("runtime capability missing backend_kind")
	}
	supports, ok := getMap(m, "supports")
	if !ok {
		return fmt.Errorf("runtime capability missing supports")
	}
	for _, key := range []string{"agent_profile_selection", "model_override", "reasoning_override", "in_session_model_switch", "in_session_reasoning_switch", "session_resume", "permission_relay", "attachments"} {
		if _, ok := supports[key].(bool); !ok {
			return fmt.Errorf("supports.%s missing bool", key)
		}
	}
	return nil
}

func validateRunPreset(m map[string]any) error {
	if getString(m, "id") == "" || getString(m, "workflow_kind") == "" || getString(m, "backend_kind") == "" {
		return fmt.Errorf("run preset missing identity")
	}
	modelChoices, ok := m["model_choices"].([]any)
	if !ok || len(modelChoices) == 0 {
		return fmt.Errorf("run preset model choices missing")
	}
	return nil
}

func validateConversation(m map[string]any) error {
	if getString(m, "id") == "" || getString(m, "created_at") == "" || getString(m, "updated_at") == "" {
		return fmt.Errorf("conversation missing identity")
	}
	selection, ok := getMap(m, "selection")
	if !ok || getString(selection, "preset_id") == "" {
		return fmt.Errorf("conversation selection invalid")
	}
	lock, ok := getMap(m, "lock")
	if !ok || getString(lock, "status") == "" {
		return fmt.Errorf("conversation lock invalid")
	}
	return nil
}

func validateJob(m map[string]any) error {
	if getString(m, "id") == "" || getString(m, "conversation_id") == "" || getString(m, "state") == "" {
		return fmt.Errorf("job missing identity")
	}
	rrc, ok := getMap(m, "resolved_run_config")
	if !ok {
		return fmt.Errorf("job missing resolved_run_config")
	}
	if getString(rrc, "backend_kind") == "" || getString(rrc, "workflow_kind") == "" {
		return fmt.Errorf("resolved_run_config invalid")
	}
	return nil
}

func validateUpload(m map[string]any) error {
	if getString(m, "id") == "" || getString(m, "filename") == "" || getString(m, "media_type") == "" || getString(m, "state") == "" {
		return fmt.Errorf("upload missing fields")
	}
	if getNumber(m, "size_bytes") <= 0 {
		return fmt.Errorf("upload size invalid")
	}
	return nil
}

func validateProject(m map[string]any) error {
	if getString(m, "id") == "" || getString(m, "name") == "" || getString(m, "source_path_display") == "" {
		return fmt.Errorf("project missing fields")
	}
	return nil
}

func validateSourceEntry(m map[string]any) error {
	if getString(m, "path") == "" || getString(m, "name") == "" || getString(m, "kind") == "" {
		return fmt.Errorf("source entry missing fields")
	}
	return nil
}

func validateSourceFile(m map[string]any) error {
	if getString(m, "path") == "" || getString(m, "sha256") == "" || getString(m, "preview_text") == "" {
		return fmt.Errorf("source file missing fields")
	}
	return nil
}

func validateApproval(m map[string]any) error {
	if getString(m, "id") == "" || getString(m, "state") == "" || getString(m, "operation_kind") == "" || getString(m, "execute_nonce") == "" {
		return fmt.Errorf("approval missing fields")
	}
	if getString(m, "project_id") == "" || getString(m, "created_at") == "" || getString(m, "expires_at") == "" {
		return fmt.Errorf("approval missing project/timestamps")
	}
	return nil
}

func validateApprovalInput(m map[string]any) error {
	kind := getString(m, "operation_kind")
	if kind == "" || getString(m, "project_id") == "" {
		return fmt.Errorf("approval input missing kind/project")
	}
	switch kind {
	case "source_edit":
		if err := requireExactKeys(m, "operation_kind", "project_id", "path", "original_sha256", "new_text", "context"); err != nil {
			return err
		}
		if err := domain.ValidateRelativePath("path", getString(m, "path")); err != nil || getString(m, "original_sha256") == "" {
			return fmt.Errorf("source_edit approval input invalid")
		}
		if _, ok := m["new_text"].(string); !ok {
			return fmt.Errorf("source_edit new_text must be a string")
		}
	case "git_stage", "git_unstage":
		if err := requireExactKeys(m, "operation_kind", "project_id", "paths", "expected_head_sha", "context"); err != nil {
			return err
		}
		paths, ok := m["paths"].([]any)
		if !ok || len(paths) == 0 || getString(m, "expected_head_sha") == "" {
			return fmt.Errorf("git path approval input invalid")
		}
		for _, raw := range paths {
			path, ok := raw.(string)
			if !ok || domain.ValidateRelativePath("paths", path) != nil {
				return fmt.Errorf("git path approval input invalid")
			}
		}
	case "git_commit":
		if err := requireExactKeys(m, "operation_kind", "project_id", "expected_head_sha", "message", "context"); err != nil {
			return err
		}
		if getString(m, "expected_head_sha") == "" || getString(m, "message") == "" {
			return fmt.Errorf("git commit approval input invalid")
		}
	default:
		return fmt.Errorf("unknown approval input kind %s", kind)
	}
	ctx, ok := getMap(m, "context")
	if !ok {
		return fmt.Errorf("approval input missing context")
	}
	source := getString(ctx, "request_source")
	switch source {
	case "job":
		if err := requireExactKeys(ctx, "request_source", "job_id", "message_id"); err != nil || getString(ctx, "job_id") == "" {
			return fmt.Errorf("job approval context invalid")
		}
	case "generated_ui":
		if err := requireExactKeys(ctx, "request_source", "job_id", "message_id"); err != nil || getString(ctx, "job_id") == "" || getString(ctx, "message_id") == "" {
			return fmt.Errorf("generated UI approval context invalid")
		}
	default:
		return fmt.Errorf("approval input request source invalid")
	}
	return nil
}

func requireExactKeys(m map[string]any, allowed ...string) error {
	allowedSet := map[string]struct{}{}
	for _, key := range allowed {
		allowedSet[key] = struct{}{}
	}
	for key := range m {
		if _, ok := allowedSet[key]; !ok {
			return fmt.Errorf("unexpected key %s", key)
		}
	}
	return nil
}

func getMap(m map[string]any, key string) (map[string]any, bool) {
	v, ok := m[key]
	if !ok {
		return nil, false
	}
	mv, ok := v.(map[string]any)
	return mv, ok
}

func getString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

func getNumber(m map[string]any, key string) int {
	v, ok := m[key]
	if !ok {
		return 0
	}
	f, ok := v.(float64)
	if !ok {
		return 0
	}
	return int(f)
}
