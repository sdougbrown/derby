import Foundation
import XCTest
@testable import DerbyCore

final class DerbyCoreTests: XCTestCase {
    func testDisplayTextIncludesStage() {
        XCTAssertEqual(DerbyStatus(stage: "Stage 0").displayText, "Derby Stage 0 scaffold")
    }

    func testHTTPFixturesParseAndValidate() throws {
        let valid = try FixtureLoader.jsonPaths(under: "api/valid")
        for path in valid {
            XCTAssertNoThrow(try validateAPIFixture(try FixtureLoader.jsonObject(path)), path)
        }

        let invalid = try FixtureLoader.jsonPaths(under: "api/invalid")
        for path in invalid {
            XCTAssertThrowsError(try validateAPIFixture(try FixtureLoader.jsonObject(path)), path)
        }
    }

    func testEventFixturesParseAndValidate() throws {
        let valid = try FixtureLoader.jsonPaths(under: "events/valid")
        for path in valid {
            XCTAssertNoThrow(try validateEventFixture(try FixtureLoader.jsonObject(path)), path)
        }

        let invalid = try FixtureLoader.jsonPaths(under: "events/invalid")
        for path in invalid {
            XCTAssertThrowsError(try validateEventFixture(try FixtureLoader.jsonObject(path)), path)
        }
    }

    func testUIAndConfigFixturesParseAndValidate() throws {
        for path in try FixtureLoader.jsonPaths(under: "ui-blocks/valid") {
            XCTAssertNoThrow(try validateUIDocument(try FixtureLoader.jsonObject(path), enforceRuntimeLimits: true), path)
        }
        for path in try FixtureLoader.jsonPaths(under: "ui-blocks/invalid") {
            let value = try FixtureLoader.jsonObject(path)
            if path.hasSuffix("depth-nine.json") {
                XCTAssertNoThrow(try validateUIDocument(value, enforceRuntimeLimits: false), path)
                XCTAssertThrowsError(try validateUIDocument(value, enforceRuntimeLimits: true), path)
            } else {
                XCTAssertThrowsError(try validateUIDocument(value, enforceRuntimeLimits: true), path)
            }
        }
        for path in try FixtureLoader.jsonPaths(under: "config/valid") {
            XCTAssertNoThrow(try validateConfigFixture(try FixtureLoader.jsonObject(path)), path)
        }
        for path in try FixtureLoader.jsonPaths(under: "config/invalid") {
            XCTAssertThrowsError(try validateConfigFixture(try FixtureLoader.jsonObject(path)), path)
        }
    }
}

private func validateAPIFixture(_ value: Any) throws {
    let root = try expectObject(value, context: "fixture")
    try requireExactKeys(root, allowed: ["fixture_schema_version", "operation_id", "request", "response", "request_body"])
    guard string(root, "fixture_schema_version") == "derby.http-fixture.v1" else {
        throw ValidationError.issue(field: "fixture_schema_version", code: "invalid_value", message: "unexpected version")
    }
    guard !string(root, "operation_id").isEmpty else {
        throw ValidationError.issue(field: "operation_id", code: "invalid_value", message: "required")
    }

    let request = try expectObject(root["request"], context: "request")
    try requireExactKeys(request, allowed: ["method", "path", "headers"])
    guard !string(request, "method").isEmpty, !string(request, "path").isEmpty else {
        throw ValidationError.issue(field: "request", code: "invalid_value", message: "method and path required")
    }
    let requestHeaders = try expectObject(request["headers"], context: "request.headers")
    if string(root, "operation_id") != "getHealth" {
        guard string(requestHeaders, "Authorization").hasPrefix("Bearer ") else {
            throw ValidationError.issue(field: "request.headers.Authorization", code: "invalid_value", message: "bearer authorization required")
        }
    }

    let response = try expectObject(root["response"], context: "response")
    try requireExactKeys(response, allowed: ["status", "headers", "body"])
    guard int(response, "status") >= 100 else {
        throw ValidationError.issue(field: "response.status", code: "invalid_value", message: "status")
    }
    let headers = try expectObject(response["headers"], context: "response.headers")
    guard !string(headers, "X-Request-ID").isEmpty else {
        throw ValidationError.issue(field: "response.headers.X-Request-ID", code: "invalid_value", message: "required")
    }
    let body = try expectObject(response["body"], context: "response.body")
    if let data = body["data"] {
        guard body.count == 1 else {
            throw ValidationError.issue(field: "response.body", code: "invalid_value", message: "success envelope must only contain data")
        }
        _ = data
    } else if let errorBody = body["error"] {
        guard body.count == 1 else {
            throw ValidationError.issue(field: "response.body", code: "invalid_value", message: "error envelope must only contain error")
        }
        let error = try expectObject(errorBody, context: "response.body.error")
        guard !string(error, "code").isEmpty,
              !string(error, "message").isEmpty,
              string(error, "request_id") == string(headers, "X-Request-ID") else {
            throw ValidationError.issue(field: "response.body.error", code: "invalid_value", message: "invalid error envelope")
        }
    } else {
        throw ValidationError.issue(field: "response.body", code: "invalid_value", message: "missing data or error")
    }
}

private func validateEventFixture(_ value: Any) throws {
    let root = try expectObject(value, context: "event")
    for key in ["schema_version", "stream_id", "event_id", "job_id", "type", "occurred_at", "payload"] {
        guard root[key] != nil else {
            throw ValidationError.issue(field: key, code: "invalid_value", message: "required")
        }
    }
    guard string(root, "schema_version") == "derby.event.v1" else {
        throw ValidationError.issue(field: "schema_version", code: "invalid_value", message: "unexpected version")
    }
    let payload = try expectObject(root["payload"], context: "payload")
    if hasForbiddenReasoningKeys(payload) {
        throw ValidationError.issue(field: "payload", code: "invalid_value", message: "forbidden reasoning keys")
    }
    switch string(root, "type") {
    case "job.snapshot":
        let job = try expectObject(payload["job"], context: "payload.job")
        guard !string(job, "id").isEmpty, !string(job, "conversation_id").isEmpty else {
            throw ValidationError.issue(field: "payload.job", code: "invalid_value", message: "missing identity")
        }
    case "job.state":
        guard !string(payload, "state").isEmpty else {
            throw ValidationError.issue(field: "payload.state", code: "invalid_value", message: "required")
        }
    case "answer.start", "answer.delta", "answer.end", "reasoning_summary.start", "reasoning_summary.delta", "reasoning_summary.end":
        guard !string(payload, "message_id").isEmpty else {
            throw ValidationError.issue(field: "payload.message_id", code: "invalid_value", message: "required")
        }
    case "tool.start", "tool.update", "tool.end":
        guard !string(payload, "tool_call_id").isEmpty else {
            throw ValidationError.issue(field: "payload.tool_call_id", code: "invalid_value", message: "required")
        }
    case "approval.requested", "approval.resolved":
        guard !string(payload, "approval_id").isEmpty, !string(payload, "state").isEmpty else {
            throw ValidationError.issue(field: "payload", code: "invalid_value", message: "approval fields required")
        }
    case "artifact.created":
        guard !string(payload, "artifact_id").isEmpty, !string(payload, "name").isEmpty else {
            throw ValidationError.issue(field: "payload", code: "invalid_value", message: "artifact fields required")
        }
    case "ui_block.created":
        guard !string(payload, "message_id").isEmpty else {
            throw ValidationError.issue(field: "payload.message_id", code: "invalid_value", message: "required")
        }
        try validateUIDocument(payload["ui"] as Any, enforceRuntimeLimits: true)
    default:
        throw ValidationError.issue(field: "type", code: "invalid_value", message: string(root, "type"))
    }
}

private func validateUIDocument(_ value: Any, enforceRuntimeLimits: Bool) throws {
    if enforceRuntimeLimits {
        let serialized = try JSONSerialization.data(withJSONObject: value)
        guard serialized.count <= 65_536 else {
            throw ValidationError.issue(field: "ui", code: "invalid_value", message: "serialized size")
        }
        try validateGeneratedUIStrings(value)
    }
    let root = try expectObject(value, context: "ui")
    guard string(root, "schema_version") == "derby.ui-blocks.v1" else {
        throw ValidationError.issue(field: "schema_version", code: "invalid_value", message: "unexpected version")
    }
    var count = 0
    try validateUINode(root["root"], depth: 1, count: &count, enforceRuntimeLimits: enforceRuntimeLimits)
}

private func validateUINode(_ value: Any?, depth: Int, count: inout Int, enforceRuntimeLimits: Bool) throws {
    let node = try expectObject(value, context: "ui.node")
    if enforceRuntimeLimits {
        count += 1
        guard depth <= 8 else {
            throw ValidationError.issue(field: "ui.depth", code: "invalid_value", message: "depth")
        }
        guard count <= 100 else {
            throw ValidationError.issue(field: "ui.count", code: "invalid_value", message: "nodes")
        }
    }
    if node["url"] != nil {
        throw ValidationError.issue(field: "ui.url", code: "invalid_value", message: "url fields forbidden")
    }
    let kind = string(node, "kind")
    guard !kind.isEmpty else {
        throw ValidationError.issue(field: "ui.kind", code: "invalid_value", message: "required")
    }
    for key in ["text", "label", "title", "description", "confirm_label", "alt_text", "caption"] {
        if let text = node[key] as? String, text.utf8.count > 8192 {
            throw ValidationError.issue(field: key, code: "invalid_value", message: "too long")
        }
    }
    switch kind {
    case "text", "heading":
        guard !string(node, "text").isEmpty else {
            throw ValidationError.issue(field: "text", code: "invalid_value", message: "required")
        }
    case "key_value":
        guard let entries = node["entries"] as? [Any], !entries.isEmpty else {
            throw ValidationError.issue(field: "entries", code: "invalid_value", message: "required")
        }
    case "action_request":
        guard !string(node, "title").isEmpty else {
            throw ValidationError.issue(field: "title", code: "invalid_value", message: "required")
        }
        try validateApprovalInput(try expectObject(node["request"], context: "request"))
    case "vertical_stack", "horizontal_stack":
        guard let children = node["children"] as? [Any], !children.isEmpty else {
            throw ValidationError.issue(field: "children", code: "invalid_value", message: "required")
        }
        for child in children {
            try validateUINode(child, depth: depth + 1, count: &count, enforceRuntimeLimits: enforceRuntimeLimits)
        }
    case "toggle_display":
        try validateUINode(node["child"], depth: depth + 1, count: &count, enforceRuntimeLimits: enforceRuntimeLimits)
    case "progress", "gauge", "divider", "spacer", "choices", "image_ref", "audio_ref", "video_ref":
        break
    default:
        throw ValidationError.issue(field: "kind", code: "invalid_value", message: kind)
    }
}

private func validateConfigFixture(_ value: Any) throws {
    let root = try expectObject(value, context: "config")
    guard string(root, "schema_version") == "derby.config.v1" else {
        throw ValidationError.issue(field: "schema_version", code: "invalid_value", message: "unexpected version")
    }
    let limits = try expectObject(root["limits"], context: "limits")
    let pagination = try expectObject(root["pagination"], context: "pagination")
    let validation = try expectObject(root["validation"], context: "validation")

    let defaultPage = int(pagination, "default_page_size")
    let maxPage = int(pagination, "max_page_size")
    guard defaultPage >= 1, maxPage >= 1, defaultPage <= 100, maxPage <= 500, defaultPage <= maxPage else {
        throw ValidationError.issue(field: "pagination", code: "invalid_value", message: "bounds")
    }

    let auth = try expectObject(validation["auth"], context: "validation.auth")
    guard int(auth, "minimum_token_bits") >= 256 else {
        throw ValidationError.issue(field: "minimum_token_bits", code: "invalid_value", message: "too small")
    }
    let generatedUI = try expectObject(validation["generated_ui"], context: "validation.generated_ui")
    guard int(generatedUI, "max_depth") >= 1,
          int(generatedUI, "max_nodes") >= 1,
          int(generatedUI, "max_text_bytes_per_field") >= 1,
          int(generatedUI, "max_total_json_bytes") >= 1024 else {
        throw ValidationError.issue(field: "generated_ui", code: "invalid_value", message: "bounds")
    }
    let events = try expectObject(limits["events"], context: "limits.events")
    guard int(events, "max_journal_bytes") >= 5242880, int(events, "max_stdout_bytes") >= 1024, int(events, "max_stderr_bytes") >= 1024 else {
        throw ValidationError.issue(field: "limits.events", code: "invalid_value", message: "bounds")
    }
    let http = try expectObject(limits["http"], context: "limits.http")
    guard int(http, "max_request_header_bytes") == 32768 else {
        throw ValidationError.issue(field: "max_request_header_bytes", code: "invalid_value", message: "unexpected default")
    }
}

private func validateGeneratedUIStrings(_ value: Any) throws {
    if let string = value as? String {
        guard string.utf8.count <= 8192 else {
            throw ValidationError.issue(field: "ui", code: "invalid_value", message: "string byte limit")
        }
    } else if let object = value as? [String: Any] {
        for child in object.values {
            try validateGeneratedUIStrings(child)
        }
    } else if let array = value as? [Any] {
        for child in array {
            try validateGeneratedUIStrings(child)
        }
    }
}

private func validateApprovalInput(_ input: [String: Any]) throws {
    guard !string(input, "project_id").isEmpty else {
        throw ValidationError.issue(field: "project_id", code: "invalid_value", message: "required")
    }
    switch string(input, "operation_kind") {
    case "source_edit":
        try requireExactKeys(input, allowed: ["operation_kind", "project_id", "path", "original_sha256", "new_text", "context"])
        try Validators.validateRelativePath(field: "path", value: string(input, "path"))
        guard !string(input, "original_sha256").isEmpty, input["new_text"] is String else {
            throw ValidationError.issue(field: "source_edit", code: "invalid_value", message: "missing content fields")
        }
    case "git_stage", "git_unstage":
        try requireExactKeys(input, allowed: ["operation_kind", "project_id", "paths", "expected_head_sha", "context"])
        guard let paths = input["paths"] as? [String], !paths.isEmpty, !string(input, "expected_head_sha").isEmpty else {
            throw ValidationError.issue(field: "paths", code: "invalid_value", message: "required")
        }
        try paths.forEach { try Validators.validateRelativePath(field: "paths", value: $0) }
    case "git_commit":
        try requireExactKeys(input, allowed: ["operation_kind", "project_id", "expected_head_sha", "message", "context"])
        guard !string(input, "expected_head_sha").isEmpty, !string(input, "message").isEmpty else {
            throw ValidationError.issue(field: "git_commit", code: "invalid_value", message: "missing commit fields")
        }
    default:
        throw ValidationError.issue(field: "operation_kind", code: "invalid_value", message: string(input, "operation_kind"))
    }
    let context = try expectObject(input["context"], context: "context")
    switch string(context, "request_source") {
    case "job":
        try requireExactKeys(context, allowed: ["request_source", "job_id", "message_id"])
        guard !string(context, "job_id").isEmpty else {
            throw ValidationError.issue(field: "job_id", code: "invalid_value", message: "required")
        }
    case "generated_ui":
        try requireExactKeys(context, allowed: ["request_source", "job_id", "message_id"])
        guard !string(context, "job_id").isEmpty, !string(context, "message_id").isEmpty else {
            throw ValidationError.issue(field: "context", code: "invalid_value", message: "job and message required")
        }
    default:
        throw ValidationError.issue(field: "request_source", code: "invalid_value", message: string(context, "request_source"))
    }
}

private func hasForbiddenReasoningKeys(_ value: Any) -> Bool {
    if let object = value as? [String: Any] {
        for (key, child) in object {
            let lower = key.lowercased()
            if ["chain_of_thought", "cot", "hidden_reasoning", "reasoning", "encrypted_content", "thinking"].contains(lower) {
                return true
            }
            if hasForbiddenReasoningKeys(child) {
                return true
            }
        }
    } else if let array = value as? [Any] {
        for child in array where hasForbiddenReasoningKeys(child) {
            return true
        }
    }
    return false
}

private func requireExactKeys(_ object: [String: Any], allowed: Set<String>) throws {
    for key in object.keys where !allowed.contains(key) {
        throw ValidationError.issue(field: key, code: "invalid_value", message: "unexpected key")
    }
}

private func expectObject(_ value: Any?, context: String) throws -> [String: Any] {
    guard let object = value as? [String: Any] else {
        throw ValidationError.issue(field: context, code: "invalid_value", message: "object required")
    }
    return object
}

private func string(_ object: [String: Any], _ key: String) -> String {
    object[key] as? String ?? ""
}

private func int(_ object: [String: Any], _ key: String) -> Int {
    if let int = object[key] as? Int {
        return int
    }
    if let number = object[key] as? NSNumber {
        return number.intValue
    }
    return 0
}
