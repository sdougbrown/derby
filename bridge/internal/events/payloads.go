package events

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/approvals"
	"github.com/sdougbrown/derby/bridge/internal/domain"
)

var (
	toolCallIDPattern = regexp.MustCompile(`^tool_[A-Za-z0-9._:-]{3,128}$`)
	choiceIDPattern   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	mediaIDPattern    = regexp.MustCompile(`^(?:med|art)_[a-z0-9]{16,32}$`)
)

type ReasoningStartPayload struct {
	MessageID   string `json:"message_id"`
	SummaryKind string `json:"summary_kind,omitempty"`
}

type ReasoningDeltaPayload struct {
	MessageID string `json:"message_id"`
	Delta     string `json:"delta"`
}

type ReasoningEndPayload struct {
	MessageID  string `json:"message_id"`
	TextSHA256 string `json:"text_sha256"`
}

type ToolStartPayload struct {
	ToolCallID string `json:"tool_call_id"`
	ToolName   string `json:"tool_name"`
	Summary    string `json:"summary"`
}

type ToolUpdatePayload struct {
	ToolCallID string `json:"tool_call_id"`
	Status     string `json:"status"`
	Summary    string `json:"summary,omitempty"`
}

type ToolEndPayload struct {
	ToolCallID string `json:"tool_call_id"`
	Outcome    string `json:"outcome"`
	Summary    string `json:"summary,omitempty"`
}

type ApprovalRequestedPayload struct {
	ApprovalID    string                  `json:"approval_id"`
	OperationKind approvals.OperationKind `json:"operation_kind"`
	ProjectID     string                  `json:"project_id"`
	State         approvals.State         `json:"state"`
	Summary       string                  `json:"summary,omitempty"`
	ExpiresAt     string                  `json:"expires_at"`
}

type ApprovalResolvedPayload struct {
	ApprovalID    string                  `json:"approval_id"`
	OperationKind approvals.OperationKind `json:"operation_kind"`
	ProjectID     string                  `json:"project_id"`
	State         approvals.State         `json:"state"`
	Summary       string                  `json:"summary,omitempty"`
	ExpiresAt     string                  `json:"expires_at"`
	ResolvedAt    string                  `json:"resolved_at"`
	ResultMessage string                  `json:"result_message,omitempty"`
}

type ArtifactCreatedPayload struct {
	ArtifactID string `json:"artifact_id"`
	Name       string `json:"name"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
	SHA256     string `json:"sha256,omitempty"`
}

type UIBlockCreatedPayload struct {
	MessageID string          `json:"message_id"`
	UI        json.RawMessage `json:"ui"`
}

func validateFrozenPayload(eventType EventType, payload json.RawMessage) error {
	switch eventType {
	case EventTypeJobSnapshot:
		if len(payload) > maxSnapshotPayloadBytes {
			return payloadValidationError(eventType, fmt.Errorf("snapshot exceeds %d-byte payload limit", maxSnapshotPayloadBytes))
		}
		if err := validateSnapshotShape(payload); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value JobSnapshotPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeJobState:
		object, err := strictObject(payload,
			[]string{"state", "previous_state", "reason_code", "message"},
			[]string{"state"})
		if err != nil {
			return payloadValidationError(eventType, err)
		}
		if err := nonEmptyStringIfPresent(object, "reason_code", 128); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value JobStatePayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeAnswerStart:
		if _, err := strictObject(payload, []string{"message_id", "mime_type"}, []string{"message_id"}); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value AnswerStartPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeAnswerDelta:
		if _, err := strictObject(payload, []string{"message_id", "delta"}, []string{"message_id", "delta"}); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value AnswerDeltaPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeAnswerEnd:
		if _, err := strictObject(payload, []string{"message_id", "text_sha256", "finish_reason"}, []string{"message_id", "text_sha256", "finish_reason"}); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value AnswerEndPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeReasoningStart:
		if _, err := strictObject(payload, []string{"message_id", "summary_kind"}, []string{"message_id"}); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value ReasoningStartPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeReasoningDelta:
		if _, err := strictObject(payload, []string{"message_id", "delta"}, []string{"message_id", "delta"}); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value ReasoningDeltaPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeReasoningEnd:
		if _, err := strictObject(payload, []string{"message_id", "text_sha256"}, []string{"message_id", "text_sha256"}); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value ReasoningEndPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeToolStart:
		if _, err := strictObject(payload, []string{"tool_call_id", "tool_name", "summary"}, []string{"tool_call_id", "tool_name", "summary"}); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value ToolStartPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeToolUpdate:
		if _, err := strictObject(payload, []string{"tool_call_id", "status", "summary"}, []string{"tool_call_id", "status"}); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value ToolUpdatePayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeToolEnd:
		if _, err := strictObject(payload, []string{"tool_call_id", "outcome", "summary"}, []string{"tool_call_id", "outcome"}); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value ToolEndPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeApprovalRequested:
		object, err := strictObject(payload,
			[]string{"approval_id", "operation_kind", "project_id", "state", "summary", "expires_at"},
			[]string{"approval_id", "operation_kind", "project_id", "state", "expires_at"})
		if err != nil {
			return payloadValidationError(eventType, err)
		}
		if err := nonEmptyStringIfPresent(object, "summary", 8192); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value ApprovalRequestedPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeApprovalResolved:
		object, err := strictObject(payload,
			[]string{"approval_id", "operation_kind", "project_id", "state", "summary", "expires_at", "resolved_at", "result_message"},
			[]string{"approval_id", "operation_kind", "project_id", "state", "expires_at", "resolved_at"})
		if err != nil {
			return payloadValidationError(eventType, err)
		}
		if err := nonEmptyStringIfPresent(object, "summary", 8192); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value ApprovalResolvedPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeArtifactCreated:
		if _, err := strictObject(payload,
			[]string{"artifact_id", "name", "media_type", "size_bytes", "sha256"},
			[]string{"artifact_id", "name", "media_type", "size_bytes"}); err != nil {
			return payloadValidationError(eventType, err)
		}
		var value ArtifactCreatedPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		return value.Validate()
	case EventTypeUICreated:
		object, err := strictObject(payload, []string{"message_id", "ui"}, []string{"message_id", "ui"})
		if err != nil {
			return payloadValidationError(eventType, err)
		}
		var value UIBlockCreatedPayload
		if err := decodeStrictJSON(payload, &value); err != nil {
			return payloadValidationError(eventType, err)
		}
		if err := domain.ValidatePrefixedID("message_id", value.MessageID, "msg"); err != nil {
			return err
		}
		if err := validateUIDocument(object["ui"]); err != nil {
			return payloadValidationError(eventType, err)
		}
		return nil
	default:
		return domain.ValidationError{Field: "type", Code: "invalid_enum", Message: string(eventType)}
	}
}

func (p ReasoningStartPayload) Validate() error {
	if err := domain.ValidatePrefixedID("message_id", p.MessageID, "msg"); err != nil {
		return err
	}
	if p.SummaryKind != "" && p.SummaryKind != "provider" {
		return domain.ValidationError{Field: "summary_kind", Code: "invalid_enum", Message: p.SummaryKind}
	}
	return nil
}

func (p ReasoningDeltaPayload) Validate() error {
	if err := domain.ValidatePrefixedID("message_id", p.MessageID, "msg"); err != nil {
		return err
	}
	return validateUTF8Characters("delta", p.Delta, 32768, false)
}

func (p ReasoningEndPayload) Validate() error {
	if err := domain.ValidatePrefixedID("message_id", p.MessageID, "msg"); err != nil {
		return err
	}
	return domain.ValidateHex64("text_sha256", p.TextSHA256)
}

func (p ToolStartPayload) Validate() error {
	if err := validateToolCallID(p.ToolCallID); err != nil {
		return err
	}
	if err := validateUTF8Characters("tool_name", p.ToolName, 128, true); err != nil {
		return err
	}
	return validateUTF8Characters("summary", p.Summary, 8192, true)
}

func (p ToolUpdatePayload) Validate() error {
	if err := validateToolCallID(p.ToolCallID); err != nil {
		return err
	}
	switch p.Status {
	case "running", "waiting_for_approval", "streaming_output":
	default:
		return domain.ValidationError{Field: "status", Code: "invalid_enum", Message: p.Status}
	}
	return validateUTF8Characters("summary", p.Summary, 8192, false)
}

func (p ToolEndPayload) Validate() error {
	if err := validateToolCallID(p.ToolCallID); err != nil {
		return err
	}
	switch p.Outcome {
	case "succeeded", "failed", "cancelled":
	default:
		return domain.ValidationError{Field: "outcome", Code: "invalid_enum", Message: p.Outcome}
	}
	return validateUTF8Characters("summary", p.Summary, 8192, false)
}

func (p ApprovalRequestedPayload) Validate() error {
	return validateApprovalSummary(p.ApprovalID, p.OperationKind, p.ProjectID, p.State, p.Summary, p.ExpiresAt)
}

func (p ApprovalResolvedPayload) Validate() error {
	if err := validateApprovalSummary(p.ApprovalID, p.OperationKind, p.ProjectID, p.State, p.Summary, p.ExpiresAt); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("resolved_at", p.ResolvedAt); err != nil {
		return err
	}
	return validateUTF8Characters("result_message", p.ResultMessage, 8192, false)
}

func (p ArtifactCreatedPayload) Validate() error {
	if err := domain.ValidatePrefixedID("artifact_id", p.ArtifactID, "art"); err != nil {
		return err
	}
	if err := validateUTF8Characters("name", p.Name, 255, true); err != nil {
		return err
	}
	if err := domain.ValidateMediaType("media_type", p.MediaType); err != nil {
		return err
	}
	if p.SizeBytes < 0 || p.SizeBytes > 50<<20 {
		return domain.ValidationError{Field: "size_bytes", Code: "invalid_value", Message: "artifact size exceeds limit"}
	}
	if p.SHA256 != "" {
		return domain.ValidateHex64("sha256", p.SHA256)
	}
	return nil
}

func validateApprovalSummary(approvalID string, operation approvals.OperationKind, projectID string, state approvals.State, summary, expiresAt string) error {
	if err := domain.ValidatePrefixedID("approval_id", approvalID, "apr"); err != nil {
		return err
	}
	if err := operation.Validate("operation_kind"); err != nil {
		return err
	}
	if err := domain.ValidateProjectID("project_id", projectID); err != nil {
		return err
	}
	if err := state.Validate("state"); err != nil {
		return err
	}
	if err := validateUTF8Characters("summary", summary, 8192, false); err != nil {
		return err
	}
	return domain.ValidateTimestamp("expires_at", expiresAt)
}

func validateToolCallID(value string) error {
	if !toolCallIDPattern.MatchString(value) {
		return domain.ValidationError{Field: "tool_call_id", Code: "invalid_identifier", Message: value}
	}
	return nil
}

func validateSnapshotShape(payload json.RawMessage) error {
	object, err := strictObject(payload, []string{"conversation_id", "job"}, []string{"conversation_id", "job"})
	if err != nil {
		return err
	}
	job, err := strictObject(object["job"],
		[]string{"id", "conversation_id", "state", "created_at", "updated_at", "started_at", "ended_at", "failure_code", "retry_of", "resolved_run_config", "answer_text", "reasoning_summary_text", "prompt", "attachments", "active_tool"},
		[]string{"id", "conversation_id", "state", "created_at", "updated_at", "resolved_run_config"})
	if err != nil {
		return fmt.Errorf("job: %w", err)
	}
	if err := nonEmptyStringIfPresent(job, "failure_code", 128); err != nil {
		return err
	}
	for _, key := range []string{"started_at", "ended_at"} {
		if raw, ok := job[key]; ok {
			var timestamp string
			if err := decodeStrictJSON(raw, &timestamp); err != nil {
				return err
			}
			if err := domain.ValidateTimestamp(key, timestamp); err != nil {
				return err
			}
		}
	}
	if err := rejectNullIfPresent(job, "retry_of"); err != nil {
		return err
	}
	resolved, err := strictObject(job["resolved_run_config"],
		[]string{"preset_id", "backend_kind", "backend_instance_id", "agent_profile", "model", "workflow_kind", "reasoning_level", "timeout_seconds", "permission_mode", "project_id", "project_root_hash", "capability_snapshot", "config_revision", "fallback_policy"},
		[]string{"preset_id", "backend_kind", "workflow_kind", "timeout_seconds", "permission_mode", "capability_snapshot", "config_revision", "fallback_policy"})
	if err != nil {
		return fmt.Errorf("resolved_run_config: %w", err)
	}
	for _, key := range []string{"backend_instance_id", "agent_profile", "model", "reasoning_level", "project_id", "project_root_hash"} {
		if err := rejectNullIfPresent(resolved, key); err != nil {
			return fmt.Errorf("resolved_run_config: %w", err)
		}
	}
	if raw, ok := resolved["model"]; ok {
		if err := validateRawText(raw, "model", 256, true); err != nil {
			return err
		}
	}
	capabilities, err := strictObject(resolved["capability_snapshot"],
		[]string{"revision", "checked_at", "session_resume", "attachments", "supports_agent_profiles", "safe_in_session_model_switch", "safe_in_session_reasoning_switch", "permission_relay", "supported_workflows"},
		[]string{"revision", "checked_at", "session_resume", "attachments", "supports_agent_profiles", "safe_in_session_model_switch", "safe_in_session_reasoning_switch", "permission_relay", "supported_workflows"})
	if err != nil {
		return fmt.Errorf("capability_snapshot: %w", err)
	}
	var workflows []string
	if err := decodeStrictJSON(capabilities["supported_workflows"], &workflows); err != nil || len(workflows) == 0 {
		return fmt.Errorf("capability_snapshot.supported_workflows must not be empty")
	}
	if raw, ok := job["attachments"]; ok {
		var attachments []json.RawMessage
		if err := decodeStrictJSON(raw, &attachments); err != nil {
			return fmt.Errorf("attachments: %w", err)
		}
		seen := make(map[string]struct{}, len(attachments))
		for i, attachment := range attachments {
			fields, err := strictObject(attachment, []string{"upload_id", "filename", "media_type", "size_bytes"}, []string{"upload_id", "filename", "media_type", "size_bytes"})
			if err != nil {
				return fmt.Errorf("attachments[%d]: %w", i, err)
			}
			var uploadID string
			if err := decodeStrictJSON(fields["upload_id"], &uploadID); err != nil {
				return fmt.Errorf("attachments[%d].upload_id: %w", i, err)
			}
			if _, duplicate := seen[uploadID]; duplicate {
				return fmt.Errorf("attachments[%d]: duplicate upload", i)
			}
			seen[uploadID] = struct{}{}
		}
	}
	return nil
}

func validateUIDocument(raw json.RawMessage) error {
	if len(raw) > 65536 {
		return fmt.Errorf("ui exceeds serialized byte limit")
	}
	object, err := strictObject(raw, []string{"schema_version", "root"}, []string{"schema_version", "root"})
	if err != nil {
		return err
	}
	var schemaVersion string
	if err := decodeStrictJSON(object["schema_version"], &schemaVersion); err != nil || schemaVersion != "derby.ui-blocks.v1" {
		return fmt.Errorf("unexpected ui schema version")
	}
	count := 0
	return validateUINode(object["root"], 1, &count)
}

func validateUINode(raw json.RawMessage, depth int, count *int) error {
	*count++
	if depth > 8 {
		return fmt.Errorf("ui exceeds max depth")
	}
	if *count > 100 {
		return fmt.Errorf("ui exceeds max nodes")
	}
	var kindProbe struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(raw, &kindProbe); err != nil {
		return err
	}
	if kindProbe.Kind == "" {
		return fmt.Errorf("ui node missing kind")
	}
	switch kindProbe.Kind {
	case "text":
		object, err := strictObject(raw, []string{"kind", "text", "tone"}, []string{"kind", "text"})
		if err != nil {
			return err
		}
		if err := validateRawText(object["text"], "text", 8192, true); err != nil {
			return err
		}
		return validateOptionalEnum(object, "tone", "default", "success", "warning", "danger", "muted")
	case "heading":
		object, err := strictObject(raw, []string{"kind", "level", "text"}, []string{"kind", "level", "text"})
		if err != nil {
			return err
		}
		var level int
		if err := decodeStrictJSON(object["level"], &level); err != nil || level < 1 || level > 6 {
			return fmt.Errorf("heading level is invalid")
		}
		return validateRawText(object["text"], "text", 8192, true)
	case "key_value":
		object, err := strictObject(raw, []string{"kind", "entries"}, []string{"kind", "entries"})
		if err != nil {
			return err
		}
		var entries []json.RawMessage
		if err := decodeStrictJSON(object["entries"], &entries); err != nil || len(entries) < 1 || len(entries) > 50 {
			return fmt.Errorf("key_value entries are invalid")
		}
		for _, entry := range entries {
			fields, err := strictObject(entry, []string{"key", "value", "emphasis"}, []string{"key", "value"})
			if err != nil {
				return err
			}
			if err := validateRawText(fields["key"], "key", 8192, true); err != nil {
				return err
			}
			if err := validateRawText(fields["value"], "value", 8192, false); err != nil {
				return err
			}
			if err := validateOptionalEnum(fields, "emphasis", "normal", "strong", "muted"); err != nil {
				return err
			}
		}
		return nil
	case "progress":
		object, err := strictObject(raw, []string{"kind", "label", "value", "detail"}, []string{"kind", "value"})
		if err != nil {
			return err
		}
		if err := validateOptionalRawText(object, "label", 8192, false); err != nil {
			return err
		}
		if err := validateOptionalRawText(object, "detail", 8192, false); err != nil {
			return err
		}
		value, err := rawNumber(object["value"])
		if err != nil || value < 0 || value > 1 {
			return fmt.Errorf("progress value is invalid")
		}
		return nil
	case "choices":
		object, err := strictObject(raw, []string{"kind", "label", "options"}, []string{"kind", "options"})
		if err != nil {
			return err
		}
		if err := validateOptionalRawText(object, "label", 8192, false); err != nil {
			return err
		}
		var options []json.RawMessage
		if err := decodeStrictJSON(object["options"], &options); err != nil || len(options) < 1 || len(options) > 20 {
			return fmt.Errorf("choice options are invalid")
		}
		seen := make(map[string]struct{}, len(options))
		for _, option := range options {
			fields, err := strictObject(option, []string{"id", "label", "description", "selected"}, []string{"id", "label"})
			if err != nil {
				return err
			}
			var id string
			if err := decodeStrictJSON(fields["id"], &id); err != nil || !choiceIDPattern.MatchString(id) {
				return fmt.Errorf("choice id is invalid")
			}
			if _, duplicate := seen[id]; duplicate {
				return fmt.Errorf("choice id is duplicated")
			}
			seen[id] = struct{}{}
			if err := validateRawText(fields["label"], "label", 8192, true); err != nil {
				return err
			}
			if err := validateOptionalRawText(fields, "description", 8192, false); err != nil {
				return err
			}
			if selected, ok := fields["selected"]; ok {
				var value bool
				if err := decodeStrictJSON(selected, &value); err != nil {
					return err
				}
			}
		}
		return nil
	case "action_request":
		object, err := strictObject(raw, []string{"kind", "title", "description", "confirm_label", "request"}, []string{"kind", "title", "request"})
		if err != nil {
			return err
		}
		if err := validateRawText(object["title"], "title", 8192, true); err != nil {
			return err
		}
		if err := validateOptionalRawText(object, "description", 8192, false); err != nil {
			return err
		}
		if err := validateOptionalRawText(object, "confirm_label", 8192, false); err != nil {
			return err
		}
		return validateApprovalPreview(object["request"])
	case "image_ref", "audio_ref", "video_ref":
		object, err := strictObject(raw, []string{"kind", "media_id", "alt_text", "caption"}, []string{"kind", "media_id", "alt_text"})
		if err != nil {
			return err
		}
		var mediaID string
		if err := decodeStrictJSON(object["media_id"], &mediaID); err != nil || !mediaIDPattern.MatchString(mediaID) {
			return fmt.Errorf("media id is invalid")
		}
		if err := validateRawText(object["alt_text"], "alt_text", 8192, true); err != nil {
			return err
		}
		return validateOptionalRawText(object, "caption", 8192, false)
	case "vertical_stack", "horizontal_stack":
		object, err := strictObject(raw, []string{"kind", "gap", "children"}, []string{"kind", "children"})
		if err != nil {
			return err
		}
		if err := validateOptionalEnum(object, "gap", "none", "xs", "sm", "md", "lg"); err != nil {
			return err
		}
		var children []json.RawMessage
		maxChildren := 50
		if kindProbe.Kind == "horizontal_stack" {
			maxChildren = 10
		}
		if err := decodeStrictJSON(object["children"], &children); err != nil || len(children) < 1 || len(children) > maxChildren {
			return fmt.Errorf("stack children are invalid")
		}
		for _, child := range children {
			if err := validateUINode(child, depth+1, count); err != nil {
				return err
			}
		}
		return nil
	case "toggle_display":
		object, err := strictObject(raw, []string{"kind", "label", "default_open", "child"}, []string{"kind", "label", "child"})
		if err != nil {
			return err
		}
		if err := validateRawText(object["label"], "label", 8192, true); err != nil {
			return err
		}
		if value, ok := object["default_open"]; ok {
			var open bool
			if err := decodeStrictJSON(value, &open); err != nil {
				return err
			}
		}
		return validateUINode(object["child"], depth+1, count)
	case "gauge":
		object, err := strictObject(raw, []string{"kind", "label", "value", "min", "max", "format"}, []string{"kind", "value", "min", "max"})
		if err != nil {
			return err
		}
		if err := validateOptionalRawText(object, "label", 8192, false); err != nil {
			return err
		}
		value, valueErr := rawNumber(object["value"])
		minimum, minErr := rawNumber(object["min"])
		maximum, maxErr := rawNumber(object["max"])
		if valueErr != nil || minErr != nil || maxErr != nil || maximum <= minimum || value < minimum || value > maximum {
			return fmt.Errorf("gauge bounds are invalid")
		}
		return validateOptionalEnum(object, "format", "number", "percent")
	case "divider":
		_, err := strictObject(raw, []string{"kind"}, []string{"kind"})
		return err
	case "spacer":
		object, err := strictObject(raw, []string{"kind", "size"}, []string{"kind"})
		if err != nil {
			return err
		}
		return validateOptionalEnum(object, "size", "xs", "sm", "md", "lg")
	default:
		return fmt.Errorf("unknown ui kind %q", kindProbe.Kind)
	}
}

func validateApprovalPreview(raw json.RawMessage) error {
	var probe struct {
		OperationKind approvals.OperationKind `json:"operation_kind"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return err
	}
	switch probe.OperationKind {
	case approvals.OperationSourceEdit:
		object, err := strictObject(raw, []string{"operation_kind", "project_id", "path", "original_sha256", "new_text", "context"}, []string{"operation_kind", "project_id", "path", "original_sha256", "new_text", "context"})
		if err != nil {
			return err
		}
		if err := validateRawProjectID(object["project_id"]); err != nil {
			return err
		}
		var path, hash string
		if err := decodeStrictJSON(object["path"], &path); err != nil {
			return err
		}
		if err := domain.ValidateRelativePath("path", path); err != nil {
			return err
		}
		if err := decodeStrictJSON(object["original_sha256"], &hash); err != nil {
			return err
		}
		if err := domain.ValidateHex64("original_sha256", hash); err != nil {
			return err
		}
		if err := validateRawText(object["new_text"], "new_text", 8192, false); err != nil {
			return err
		}
		return validateApprovalContext(object["context"])
	case approvals.OperationGitStage, approvals.OperationGitUnstage:
		object, err := strictObject(raw, []string{"operation_kind", "project_id", "paths", "expected_head_sha", "context"}, []string{"operation_kind", "project_id", "paths", "expected_head_sha", "context"})
		if err != nil {
			return err
		}
		if err := validateRawProjectID(object["project_id"]); err != nil {
			return err
		}
		var paths []string
		if err := decodeStrictJSON(object["paths"], &paths); err != nil || len(paths) < 1 || len(paths) > 100 {
			return fmt.Errorf("approval paths are invalid")
		}
		seen := make(map[string]struct{}, len(paths))
		for _, path := range paths {
			if err := domain.ValidateRelativePath("path", path); err != nil {
				return err
			}
			if _, duplicate := seen[path]; duplicate {
				return fmt.Errorf("approval path is duplicated")
			}
			seen[path] = struct{}{}
		}
		var head string
		if err := decodeStrictJSON(object["expected_head_sha"], &head); err != nil {
			return err
		}
		if err := domain.ValidateHex40("expected_head_sha", head); err != nil {
			return err
		}
		return validateApprovalContext(object["context"])
	case approvals.OperationGitCommit:
		object, err := strictObject(raw, []string{"operation_kind", "project_id", "expected_head_sha", "message", "context"}, []string{"operation_kind", "project_id", "expected_head_sha", "message", "context"})
		if err != nil {
			return err
		}
		if err := validateRawProjectID(object["project_id"]); err != nil {
			return err
		}
		var head string
		if err := decodeStrictJSON(object["expected_head_sha"], &head); err != nil {
			return err
		}
		if err := domain.ValidateHex40("expected_head_sha", head); err != nil {
			return err
		}
		var message string
		if err := decodeStrictJSON(object["message"], &message); err != nil {
			return err
		}
		if err := validateUTF8Characters("message", message, 4096, true); err != nil || strings.ContainsRune(message, '\x00') {
			return fmt.Errorf("commit message is invalid")
		}
		return validateApprovalContext(object["context"])
	default:
		return fmt.Errorf("approval operation is invalid")
	}
}

func validateApprovalContext(raw json.RawMessage) error {
	var probe struct {
		RequestSource approvals.RequestSource `json:"request_source"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return err
	}
	required := []string{"request_source", "job_id"}
	if probe.RequestSource == approvals.RequestSourceGeneratedUI {
		required = append(required, "message_id")
	} else if probe.RequestSource != approvals.RequestSourceJob {
		return fmt.Errorf("approval request source is invalid")
	}
	object, err := strictObject(raw, []string{"request_source", "job_id", "message_id"}, required)
	if err != nil {
		return err
	}
	var jobID string
	if err := decodeStrictJSON(object["job_id"], &jobID); err != nil {
		return err
	}
	if err := domain.ValidatePrefixedID("job_id", jobID, "job"); err != nil {
		return err
	}
	if message, ok := object["message_id"]; ok {
		var messageID string
		if err := decodeStrictJSON(message, &messageID); err != nil {
			return err
		}
		if err := domain.ValidatePrefixedID("message_id", messageID, "msg"); err != nil {
			return err
		}
	}
	return nil
}

func strictObject(raw json.RawMessage, allowed, required []string) (map[string]json.RawMessage, error) {
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("must be valid UTF-8")
	}
	var object map[string]json.RawMessage
	if err := decodeStrictJSON(raw, &object); err != nil || object == nil {
		if err == nil {
			err = fmt.Errorf("must be a JSON object")
		}
		return nil, err
	}
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		allowedSet[key] = struct{}{}
	}
	for key := range object {
		if _, ok := allowedSet[key]; !ok {
			return nil, fmt.Errorf("unknown field %q", key)
		}
	}
	for _, key := range required {
		if _, ok := object[key]; !ok {
			return nil, fmt.Errorf("missing field %q", key)
		}
	}
	return object, nil
}

func decodeStrictJSON(data []byte, dst any) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("JSON is not valid UTF-8")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return fmt.Errorf("JSON contains multiple values")
		}
		return err
	}
	return nil
}

func rejectNullIfPresent(object map[string]json.RawMessage, key string) error {
	raw, ok := object[key]
	if ok && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("field %q must not be null", key)
	}
	return nil
}

func nonEmptyStringIfPresent(object map[string]json.RawMessage, key string, max int) error {
	raw, ok := object[key]
	if !ok {
		return nil
	}
	return validateRawText(raw, key, max, true)
}

func validateOptionalRawText(object map[string]json.RawMessage, key string, max int, nonEmpty bool) error {
	raw, ok := object[key]
	if !ok {
		return nil
	}
	return validateRawText(raw, key, max, nonEmpty)
}

func validateRawText(raw json.RawMessage, field string, max int, nonEmpty bool) error {
	var value string
	if err := decodeStrictJSON(raw, &value); err != nil {
		return err
	}
	return validateUTF8Bytes(field, value, max, nonEmpty)
}

func validateUTF8Characters(field, value string, max int, nonEmpty bool) error {
	if !utf8.ValidString(value) || (nonEmpty && value == "") || utf8.RuneCountInString(value) > max {
		return domain.ValidationError{Field: field, Code: "invalid_value", Message: "text exceeds frozen limit"}
	}
	return nil
}

func validateUTF8Bytes(field, value string, max int, nonEmpty bool) error {
	if !utf8.ValidString(value) || (nonEmpty && value == "") || len([]byte(value)) > max {
		return domain.ValidationError{Field: field, Code: "invalid_value", Message: "text exceeds frozen byte limit"}
	}
	return nil
}

func validateOptionalEnum(object map[string]json.RawMessage, key string, allowed ...string) error {
	raw, ok := object[key]
	if !ok {
		return nil
	}
	var value string
	if err := decodeStrictJSON(raw, &value); err != nil {
		return err
	}
	for _, candidate := range allowed {
		if value == candidate {
			return nil
		}
	}
	return fmt.Errorf("%s has invalid value", key)
}

func rawNumber(raw json.RawMessage) (float64, error) {
	var value float64
	if err := decodeStrictJSON(raw, &value); err != nil {
		return 0, err
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("number must be finite")
	}
	return value, nil
}

func validateRawProjectID(raw json.RawMessage) error {
	var projectID string
	if err := decodeStrictJSON(raw, &projectID); err != nil {
		return err
	}
	return domain.ValidateProjectID("project_id", projectID)
}

func payloadValidationError(eventType EventType, err error) error {
	return domain.ValidationError{Field: "payload", Code: "invalid_json", Message: fmt.Sprintf("invalid %s payload: %v", eventType, err)}
}
