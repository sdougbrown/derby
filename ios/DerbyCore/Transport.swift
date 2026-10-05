import Darwin
import Foundation
import Network
import Security

public enum DerbyAPIErrorCode: String, Codable, Equatable, Sendable, CaseIterable {
    case invalidRequest = "invalid_request"
    case invalidPagination = "invalid_pagination"
    case invalidIdempotencyKey = "invalid_idempotency_key"
    case unauthenticated
    case notFound = "not_found"
    case stateConflict = "state_conflict"
    case staleContent = "stale_content"
    case staleHead = "stale_head"
    case conversationLocked = "conversation_locked"
    case idempotencyKeyConflict = "idempotency_key_conflict"
    case uploadExpired = "upload_expired"
    case approvalExpired = "approval_expired"
    case requestTooLarge = "request_too_large"
    case unsupportedMediaType = "unsupported_media_type"
    case rangeNotSatisfiable = "range_not_satisfiable"
    case uploadLengthMismatch = "upload_length_mismatch"
    case contentTooLarge = "content_too_large"
    case invalidSearchPattern = "invalid_search_pattern"
    case pathNotAllowed = "path_not_allowed"
    case capabilityUnavailable = "capability_unavailable"
    case incompatibleSelection = "incompatible_selection"
    case approvalStale = "approval_stale"
    case approvalConsumed = "approval_consumed"
    case backendUnavailable = "backend_unavailable"
    case serviceUnavailable = "service_unavailable"
    case internalError = "internal_error"
}

public enum DerbyTransportError: Error, Equatable, Sendable, CustomStringConvertible, CustomDebugStringConvertible {
    case invalidEndpoint, missingToken, invalidToken
    case keychainFailure(String), invalidRequest
    case unauthenticated(requestID: String)
    case api(status: Int, code: DerbyAPIErrorCode, requestID: String, details: DerbyJSONValue?)
    case malformedResponse, invalidContentType, malformedEvent, malformedSSE
    case responseTooLarge, streamTooLarge, staleStream, network, cancelled
    public var debugDescription: String { description }

    public var description: String {
        switch self {
        case .invalidEndpoint: return "invalid endpoint"
        case .missingToken: return "owner token is not enrolled"
        case .invalidToken: return "owner token is invalid"
        case .keychainFailure: return "keychain failure"
        case .invalidRequest: return "invalid request"
        case .unauthenticated: return "unauthenticated"
        case let .api(_, code, _, _): return code.rawValue
        case .malformedResponse: return "malformed response"
        case .invalidContentType: return "invalid response content type"
        case .malformedEvent: return "malformed event"
        case .malformedSSE: return "malformed event stream"
        case .responseTooLarge: return "response exceeds limit"
        case .streamTooLarge: return "event buffer exceeds limit"
        case .staleStream: return "stale event stream"
        case .network: return "network request failed"
        case .cancelled: return "request cancelled"
        }
    }
}

public enum DerbyRedaction {
    public static func redact(_ value: String) -> String {
        var result = value.replacingOccurrences(of: "\u{0000}", with: "[REDACTED]")
        let patterns: [(String, String)] = [
            ("(?i)(authorization\\s*[:=]\\s*)\\\"?bearer\\s+[A-Za-z0-9._~+/-]+\\\"?", "$1[REDACTED]"),
            ("(?i)(authorization\\s*[:=]\\s*)[A-Za-z0-9._~+/-]+", "$1[REDACTED]"),
            ("(?i)(token|password|secret)\\s*[:=]\\s*\"?[A-Za-z0-9._~+/-]+\"?", "$1=[REDACTED]"),
        ]
        for pattern in patterns {
            result = result.replacingOccurrences(of: pattern.0, with: pattern.1, options: .regularExpression)
        }
        return result
    }
}

public struct DerbyEndpoint: Equatable, Sendable {
    public let url: URL
    public let allowsFixtureLoopback: Bool

    public init(url: URL, allowingFixtureLoopback: Bool = false) throws {
        guard let c = URLComponents(url: url, resolvingAgainstBaseURL: false), c.scheme != nil, c.host != nil, c.user == nil, c.password == nil, c.query == nil, c.fragment == nil, c.path.isEmpty || c.path == "/" else { throw DerbyTransportError.invalidEndpoint }
        let scheme = c.scheme!.lowercased()
        let host = c.host!.lowercased().trimmingCharacters(in: CharacterSet(charactersIn: "[]"))
        guard scheme == "https" || (allowingFixtureLoopback && scheme == "http" && ["127.0.0.1", "::1"].contains(host)) else { throw DerbyTransportError.invalidEndpoint }
        if let port = c.port, !(1 ... 65535).contains(port) { throw DerbyTransportError.invalidEndpoint }
        self.url = url
        self.allowsFixtureLoopback = allowingFixtureLoopback
    }

    public func appending(path: String) throws -> URL {
        guard path.hasPrefix("/"), !path.hasPrefix("//"),
              !path.contains("?"), !path.contains("#"),
              path.unicodeScalars.allSatisfy({ $0.value >= 0x20 && $0.value != 0x7f }) else { throw DerbyTransportError.invalidRequest }
        let segments = path.dropFirst().split(separator: "/", omittingEmptySubsequences: false)
        guard !segments.isEmpty, segments.allSatisfy({ !$0.isEmpty && $0 != "." && $0 != ".." }) else { throw DerbyTransportError.invalidRequest }
        return url.appendingPathComponent(String(path.dropFirst()), isDirectory: false)
    }
}

public protocol DerbyTokenStore: AnyObject {
    var isProductionPersistent: Bool { get }
    func read() throws -> String?
    func write(_ token: String) throws
    func delete() throws
}

internal enum DerbyTokenValidation {
    static func isValid(_ token: String) -> Bool {
        token.utf8.count >= 43 && token.utf8.count <= 4096 && token.range(of: "^[A-Za-z0-9._~+/-]+$", options: .regularExpression) != nil
    }
}

internal final class InMemoryDerbyTokenStore: DerbyTokenStore {
    public let isProductionPersistent = false
    private let lock = NSLock()
    private var token: String?

    init(token: String? = nil) { self.token = token }
    func read() throws -> String? { lock.lock(); defer { lock.unlock() }; return token }
    func write(_ token: String) throws { guard DerbyTokenValidation.isValid(token) else { throw DerbyTransportError.invalidToken }; lock.lock(); defer { lock.unlock() }; self.token = token }
    func delete() throws { lock.lock(); defer { lock.unlock() }; token = nil }
}

public final class KeychainDerbyTokenStore: DerbyTokenStore {
    public let isProductionPersistent = true
    public static let defaultService = "com.sdougbrown.derby.owner-token"
    public static let defaultAccount = "owner"
    private let service: String
    private let account: String

    public init(service: String = KeychainDerbyTokenStore.defaultService, account: String = KeychainDerbyTokenStore.defaultAccount) {
        self.service = service
        self.account = account
    }

    public func read() throws -> String? {
        var q = baseQuery()
        q[kSecReturnData as String] = true
        q[kSecMatchLimit as String] = kSecMatchLimitOne
        var result: CFTypeRef?
        let status = SecItemCopyMatching(q as CFDictionary, &result)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = result as? Data, let token = String(data: data, encoding: .utf8) else { throw DerbyTransportError.keychainFailure("keychain") }
        guard DerbyTokenValidation.isValid(token) else { throw DerbyTransportError.invalidToken }
        return token
    }

    public func write(_ token: String) throws {
        guard DerbyTokenValidation.isValid(token) else { throw DerbyTransportError.invalidToken }
        var q = baseQuery()
        q[kSecValueData as String] = Data(token.utf8)
        q[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        let add = SecItemAdd(q as CFDictionary, nil)
        if add == errSecSuccess { return }
        guard add == errSecDuplicateItem else { throw DerbyTransportError.keychainFailure("keychain") }
        let attributes: [String: Any] = [
            kSecValueData as String: Data(token.utf8),
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        let update = SecItemUpdate(baseQuery() as CFDictionary, attributes as CFDictionary)
        guard update == errSecSuccess else { throw DerbyTransportError.keychainFailure("keychain") }
    }

    public func delete() throws {
        let status = SecItemDelete(baseQuery() as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else { throw DerbyTransportError.keychainFailure("keychain") }
    }

    private func baseQuery() -> [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
        ]
    }
}

public indirect enum DerbyJSONValue: Codable, Equatable, Sendable {
    case object([String: DerbyJSONValue]), array([DerbyJSONValue]), string(String), number(Double), bool(Bool), null
    public init(from decoder: Decoder) throws {
        if let c = try? decoder.container(keyedBy: Key.self) { var o: [String: DerbyJSONValue] = [:]; for k in c.allKeys { o[k.stringValue] = try c.decode(DerbyJSONValue.self, forKey: k) }; self = .object(o); return }
        if var c = try? decoder.unkeyedContainer() { var a: [DerbyJSONValue] = []; while !c.isAtEnd { a.append(try c.decode(DerbyJSONValue.self)) }; self = .array(a); return }
        let c = try decoder.singleValueContainer()
        if c.decodeNil() { self = .null } else if let v = try? c.decode(Bool.self) { self = .bool(v) } else if let v = try? c.decode(Double.self) { self = .number(v) } else if let v = try? c.decode(String.self) { self = .string(v) } else { throw DerbyTransportError.malformedResponse }
    }
    public func encode(to encoder: Encoder) throws {
        switch self {
        case let .object(o): var c = encoder.container(keyedBy: Key.self); for (k, v) in o { try c.encode(v, forKey: Key(stringValue: k)) }
        case let .array(a): var c = encoder.unkeyedContainer(); for v in a { try c.encode(v) }
        case let .string(v): var c = encoder.singleValueContainer(); try c.encode(v)
        case let .number(v): var c = encoder.singleValueContainer(); try c.encode(v)
        case let .bool(v): var c = encoder.singleValueContainer(); try c.encode(v)
        case .null: var c = encoder.singleValueContainer(); try c.encodeNil()
        }
    }
    public var object: [String: DerbyJSONValue]? { if case let .object(v) = self { return v }; return nil }
    public var array: [DerbyJSONValue]? { if case let .array(v) = self { return v }; return nil }
    public var string: String? { if case let .string(v) = self { return v }; return nil }
    public var bool: Bool? { if case let .bool(v) = self { return v }; return nil }
    public var number: Double? { if case let .number(v) = self { return v }; return nil }
    public var int64: Int64? { guard case let .number(v) = self, v.isFinite, v.rounded() == v else { return nil }; return Int64(exactly: v) }
    public subscript(key: String) -> DerbyJSONValue? { object?[key] }
    public func encoded() throws -> Data { try JSONEncoder().encode(self) }

    public func redacted() -> DerbyJSONValue {
        switch self {
        case let .object(values):
            var result: [String: DerbyJSONValue] = [:]
            for (key, value) in values {
                let normalized = key.lowercased().replacingOccurrences(of: "-", with: "_")
                if ["authorization", "token", "password", "secret", "owner_token", "credential", "api_key"].contains(normalized) || normalized.hasSuffix("_token") || normalized.hasSuffix("_secret") {
                    result[key] = .string("[REDACTED]")
                } else {
                    result[key] = value.redacted()
                }
            }
            return .object(result)
        case let .array(values): return .array(values.map { $0.redacted() })
        case let .string(value): return .string(DerbyRedaction.redact(value))
        default: return self
        }
    }
    private struct Key: CodingKey { let stringValue: String; init(stringValue: String) { self.stringValue = stringValue }; let intValue: Int? = nil; init?(intValue: Int) { return nil } }
}

public struct DerbyEventCursor: Equatable, Sendable, CustomStringConvertible {
    public let streamID: String; public let eventID: Int64
    public init(streamID: String, eventID: Int64) throws {
        guard streamID.range(of: "^str_[a-z0-9]{16,32}$", options: .regularExpression) != nil, eventID > 0 else { throw DerbyTransportError.malformedEvent }
        self.streamID = streamID; self.eventID = eventID
    }
    public init(_ value: String) throws {
        let p = value.split(separator: ":", omittingEmptySubsequences: false)
        guard p.count == 2, let n = Int64(p[1]) else { throw DerbyTransportError.malformedSSE }
        try self.init(streamID: String(p[0]), eventID: n)
    }
    public var description: String { "\(streamID):\(eventID)" }
}

public struct DerbyEvent: Codable, Equatable, Sendable {
    public let schemaVersion: String; public let streamID: String; public let eventID: Int64; public let jobID: String; public let type: String; public let occurredAt: String; public let payload: DerbyJSONValue
    enum CodingKeys: String, CodingKey { case schemaVersion = "schema_version"; case streamID = "stream_id"; case eventID = "event_id"; case jobID = "job_id"; case type; case occurredAt = "occurred_at"; case payload }
    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        guard Set(c.allKeys.map { $0.stringValue }) == Set(["schema_version", "stream_id", "event_id", "job_id", "type", "occurred_at", "payload"]) else { throw DerbyTransportError.malformedEvent }
        schemaVersion = try c.decode(String.self, forKey: .schemaVersion); streamID = try c.decode(String.self, forKey: .streamID); eventID = try c.decode(Int64.self, forKey: .eventID); jobID = try c.decode(String.self, forKey: .jobID); type = try c.decode(String.self, forKey: .type); occurredAt = try c.decode(String.self, forKey: .occurredAt); payload = try c.decode(DerbyJSONValue.self, forKey: .payload); try validate()
    }
    public init(streamID: String, eventID: Int64, jobID: String, type: String, occurredAt: String, payload: DerbyJSONValue) throws { schemaVersion = "derby.event.v1"; self.streamID = streamID; self.eventID = eventID; self.jobID = jobID; self.type = type; self.occurredAt = occurredAt; self.payload = payload; try validate() }

    public func encoded() throws -> Data { try JSONEncoder().encode(self) }

    public func validate() throws {
        guard schemaVersion == "derby.event.v1",
              Self.matches(streamID, "^str_[a-z0-9]{16,32}$"),
              eventID > 0,
              Self.matches(jobID, "^job_[a-z0-9]{16,32}$"),
              Self.types.contains(type),
              Self.isTimestamp(occurredAt),
              let fields = payload.object,
              !Self.forbidden(payload, depth: 0) else {
            throw DerbyTransportError.malformedEvent
        }

        switch type {
        case "job.snapshot":
            try Self.keys(fields, required: ["job", "conversation_id"], allowed: ["job", "conversation_id"])
            guard let job = fields["job"],
                  let conversationID = fields["conversation_id"]?.string,
                  Self.matches(conversationID, "^conv_[a-z0-9]{16,32}$") else { throw DerbyTransportError.malformedEvent }
            let snapshot: AuthoritativeJobSnapshot
            do { snapshot = try AuthoritativeJobSnapshot(job: job) } catch { throw DerbyTransportError.malformedEvent }
            let eventJobKeys: Set<String> = ["id", "conversation_id", "state", "created_at", "updated_at", "resolved_run_config", "started_at", "ended_at", "failure_code", "retry_of", "answer_text", "reasoning_summary_text", "prompt", "attachments", "active_tool"]
            guard let jobFields = job.object, Set(jobFields.keys).isSubset(of: eventJobKeys),
                  snapshot.jobID == jobID, snapshot.conversationID == conversationID else { throw DerbyTransportError.malformedEvent }
        case "job.state":
            try Self.keys(fields, required: ["state"], allowed: ["state", "previous_state", "reason_code", "message"])
            try Self.enumString(fields["state"], Self.jobStates)
            try Self.optionalEnumString(fields["previous_state"], Self.jobStates)
            try Self.optionalString(fields["reason_code"], min: 1, max: 128)
            try Self.optionalString(fields["message"], max: 8192)
        case "answer.start":
            try Self.keys(fields, required: ["message_id"], allowed: ["message_id", "mime_type"])
            try Self.messageID(fields["message_id"])
            if let mime = fields["mime_type"] { try Self.enumString(mime, ["text/markdown"]) }
        case "answer.delta", "reasoning_summary.delta":
            try Self.keys(fields, required: ["message_id", "delta"], allowed: ["message_id", "delta"])
            try Self.messageID(fields["message_id"])
            try Self.string(fields["delta"], max: 32_768)
        case "answer.end":
            try Self.keys(fields, required: ["message_id", "text_sha256", "finish_reason"], allowed: ["message_id", "text_sha256", "finish_reason"])
            try Self.messageID(fields["message_id"])
            try Self.patternString(fields["text_sha256"], "^[a-f0-9]{64}$")
            try Self.enumString(fields["finish_reason"], ["end_turn", "cancelled", "failed", "timeout", "recovered"])
        case "reasoning_summary.start":
            try Self.keys(fields, required: ["message_id"], allowed: ["message_id", "summary_kind"])
            try Self.messageID(fields["message_id"])
            if let kind = fields["summary_kind"] { try Self.enumString(kind, ["provider"]) }
        case "reasoning_summary.end":
            try Self.keys(fields, required: ["message_id", "text_sha256"], allowed: ["message_id", "text_sha256"])
            try Self.messageID(fields["message_id"])
            try Self.patternString(fields["text_sha256"], "^[a-f0-9]{64}$")
        case "tool.start":
            try Self.keys(fields, required: ["tool_call_id", "tool_name", "summary"], allowed: ["tool_call_id", "tool_name", "summary"])
            try Self.toolCallID(fields["tool_call_id"])
            try Self.string(fields["tool_name"], min: 1, max: 128)
            try Self.string(fields["summary"], min: 1, max: 8192)
        case "tool.update":
            try Self.keys(fields, required: ["tool_call_id", "status"], allowed: ["tool_call_id", "status", "summary"])
            try Self.toolCallID(fields["tool_call_id"])
            try Self.enumString(fields["status"], ["running", "waiting_for_approval", "streaming_output"])
            try Self.optionalString(fields["summary"], max: 8192)
        case "tool.end":
            try Self.keys(fields, required: ["tool_call_id", "outcome"], allowed: ["tool_call_id", "outcome", "summary"])
            try Self.toolCallID(fields["tool_call_id"])
            try Self.enumString(fields["outcome"], ["succeeded", "failed", "cancelled"])
            try Self.optionalString(fields["summary"], max: 8192)
        case "approval.requested":
            try Self.validateApproval(fields, resolved: false)
        case "approval.resolved":
            try Self.validateApproval(fields, resolved: true)
        case "artifact.created":
            try Self.keys(fields, required: ["artifact_id", "name", "media_type", "size_bytes"], allowed: ["artifact_id", "name", "media_type", "size_bytes", "sha256"])
            try Self.patternString(fields["artifact_id"], "^art_[a-z0-9]{16,32}$")
            try Self.string(fields["name"], min: 1, max: 255)
            try Self.patternString(fields["media_type"], "^[A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+$")
            guard let size = fields["size_bytes"]?.int64, (0 ... 52_428_800).contains(size) else { throw DerbyTransportError.malformedEvent }
            if let hash = fields["sha256"] { try Self.patternString(hash, "^[a-f0-9]{64}$") }
        case "ui_block.created":
            try Self.keys(fields, required: ["message_id", "ui"], allowed: ["message_id", "ui"])
            try Self.messageID(fields["message_id"])
            guard let ui = fields["ui"], let uiFields = ui.object,
                  Set(uiFields.keys) == ["schema_version", "root"],
                  uiFields["schema_version"]?.string == "derby.ui-blocks.v1",
                  uiFields["root"]?.object != nil,
                  let encodedUI = try? ui.encoded(), encodedUI.count <= 65_536 else { throw DerbyTransportError.malformedEvent }
            var nodeCount = 0
            guard let root = uiFields["root"], Self.validUINode(root, depth: 1, nodeCount: &nodeCount),
                  Self.withinContainerLimits(ui, depth: 0) else { throw DerbyTransportError.malformedEvent }
        default:
            throw DerbyTransportError.malformedEvent
        }
    }

    public var cursor: DerbyEventCursor { try! DerbyEventCursor(streamID: streamID, eventID: eventID) }
    public var isSnapshot: Bool { type == "job.snapshot" }
    public var isTerminalSnapshot: Bool { isSnapshot && Self.terminalStates.contains(payload["job"]?["state"]?.string ?? "") }

    private static let types: Set<String> = ["job.snapshot", "job.state", "answer.start", "answer.delta", "answer.end", "reasoning_summary.start", "reasoning_summary.delta", "reasoning_summary.end", "tool.start", "tool.update", "tool.end", "approval.requested", "approval.resolved", "artifact.created", "ui_block.created"]
    private static let jobStates: Set<String> = ["queued", "working", "cancelling", "completed", "failed", "cancelled", "recovered"]
    private static let terminalStates: Set<String> = ["completed", "failed", "cancelled", "recovered"]

    private static func keys(_ values: [String: DerbyJSONValue], required: Set<String>, allowed: Set<String>) throws {
        guard required.isSubset(of: Set(values.keys)), Set(values.keys).isSubset(of: allowed) else { throw DerbyTransportError.malformedEvent }
    }
    private static func matches(_ value: String, _ pattern: String) -> Bool { value.range(of: pattern, options: .regularExpression) != nil }
    private static func string(_ value: DerbyJSONValue?, min: Int = 0, max: Int) throws {
        guard let value = value?.string, value.count >= min, value.count <= max else { throw DerbyTransportError.malformedEvent }
    }
    private static func optionalString(_ value: DerbyJSONValue?, min: Int = 0, max: Int) throws { if value != nil { try string(value, min: min, max: max) } }
    private static func patternString(_ value: DerbyJSONValue?, _ pattern: String) throws {
        guard let value = value?.string, matches(value, pattern) else { throw DerbyTransportError.malformedEvent }
    }
    private static func enumString(_ value: DerbyJSONValue?, _ allowed: Set<String>) throws {
        guard let value = value?.string, allowed.contains(value) else { throw DerbyTransportError.malformedEvent }
    }
    private static func optionalEnumString(_ value: DerbyJSONValue?, _ allowed: Set<String>) throws { if value != nil { try enumString(value, allowed) } }
    private static func messageID(_ value: DerbyJSONValue?) throws { try patternString(value, "^msg_[a-z0-9]{16,32}$") }
    private static func toolCallID(_ value: DerbyJSONValue?) throws { try patternString(value, "^tool_[A-Za-z0-9._:-]{3,128}$") }
    private static func isTimestamp(_ value: String) -> Bool {
        let standard = ISO8601DateFormatter()
        if standard.date(from: value) != nil { return true }
        standard.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return standard.date(from: value) != nil
    }
    private static func validateApproval(_ fields: [String: DerbyJSONValue], resolved: Bool) throws {
        var required: Set<String> = ["approval_id", "operation_kind", "project_id", "state", "expires_at"]
        var allowed: Set<String> = required.union(["summary"])
        if resolved { required.insert("resolved_at"); allowed.formUnion(["resolved_at", "result_message"]) }
        try keys(fields, required: required, allowed: allowed)
        try patternString(fields["approval_id"], "^apr_[a-z0-9]{16,32}$")
        try enumString(fields["operation_kind"], ["source_edit", "git_stage", "git_unstage", "git_commit"])
        try patternString(fields["project_id"], "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$")
        try enumString(fields["state"], ["requested", "approved", "rejected", "executed", "expired", "invalidated"])
        guard let expiresAt = fields["expires_at"]?.string, isTimestamp(expiresAt) else { throw DerbyTransportError.malformedEvent }
        try optionalString(fields["summary"], min: 1, max: 8192)
        if resolved {
            guard let resolvedAt = fields["resolved_at"]?.string, isTimestamp(resolvedAt) else { throw DerbyTransportError.malformedEvent }
            try optionalString(fields["result_message"], max: 8192)
        }
    }
    private static func forbidden(_ value: DerbyJSONValue, depth: Int) -> Bool {
        if depth > 32 { return true }
        switch value {
        case let .object(values):
            return values.contains { key, value in
                let normalized = key.lowercased().replacingOccurrences(of: "-", with: "_")
                return ["thinking", "chain_of_thought", "hidden_reasoning", "private_reasoning", "private_thinking", "raw_thinking", "raw_provider_reasoning"].contains(normalized) || forbidden(value, depth: depth + 1)
            }
        case let .array(values): return values.contains { forbidden($0, depth: depth + 1) }
        default: return false
        }
    }
    private static func withinContainerLimits(_ value: DerbyJSONValue, depth: Int) -> Bool {
        if depth > 32 { return false }
        switch value {
        case let .object(values): return values.values.allSatisfy { withinContainerLimits($0, depth: depth + 1) }
        case let .array(values): return values.allSatisfy { withinContainerLimits($0, depth: depth + 1) }
        case let .string(value): return value.utf8.count <= 8192
        default: return true
        }
    }
    private static func validUINode(_ value: DerbyJSONValue, depth: Int, nodeCount: inout Int) -> Bool {
        guard depth <= 8, let fields = value.object, let kind = fields["kind"]?.string,
              ["text", "heading", "key_value", "progress", "choices", "action_request", "image_ref", "audio_ref", "video_ref", "vertical_stack", "horizontal_stack", "toggle_display", "gauge", "divider", "spacer"].contains(kind) else { return false }
        nodeCount += 1
        guard nodeCount <= 100 else { return false }
        for key in ["text", "label", "title", "description", "confirm_label", "alt_text", "caption"] {
            if let text = fields[key]?.string, text.utf8.count > 8192 { return false }
        }
        switch kind {
        case "text":
            return uiShape(fields, required: ["kind", "text"], allowed: ["kind", "text", "tone"]) && fields["text"]?.string?.isEmpty == false && optionalEnum(fields["tone"], ["default", "success", "warning", "danger", "muted"])
        case "heading":
            return uiShape(fields, required: ["kind", "level", "text"], allowed: ["kind", "level", "text"]) && fields["text"]?.string?.isEmpty == false && (1 ... 6).contains(fields["level"]?.int64 ?? 0)
        case "key_value":
            guard uiShape(fields, required: ["kind", "entries"], allowed: ["kind", "entries"]),
                  let entries = fields["entries"]?.array, (1 ... 50).contains(entries.count) else { return false }
            return entries.allSatisfy { entry in
                guard let values = entry.object,
                      uiShape(values, required: ["key", "value"], allowed: ["key", "value", "emphasis"]),
                      let key = values["key"]?.string, !key.isEmpty,
                      let value = values["value"]?.string,
                      optionalEnum(values["emphasis"], ["normal", "strong", "muted"]) else { return false }
                return key.utf8.count <= 8192 && value.utf8.count <= 8192
            }
        case "progress":
            guard uiShape(fields, required: ["kind", "value"], allowed: ["kind", "label", "value", "detail"]), let number = fields["value"]?.number else { return false }
            return number.isFinite && (0 ... 1).contains(number)
        case "choices":
            guard uiShape(fields, required: ["kind", "options"], allowed: ["kind", "label", "options"]),
                  let options = fields["options"]?.array, (1 ... 20).contains(options.count) else { return false }
            return options.allSatisfy { option in
                guard let values = option.object,
                      uiShape(values, required: ["id", "label"], allowed: ["id", "label", "description", "selected"]),
                      let id = values["id"]?.string, let label = values["label"]?.string,
                      values["selected"] == nil || values["selected"]?.bool != nil else { return false }
                return id.range(of: "^[A-Za-z0-9._:-]{1,128}$", options: .regularExpression) != nil && !label.isEmpty && label.utf8.count <= 8192
            }
        case "action_request":
            return uiShape(fields, required: ["kind", "title", "request"], allowed: ["kind", "title", "description", "confirm_label", "request"]) && fields["title"]?.string?.isEmpty == false && validApprovalPreview(fields["request"])
        case "image_ref", "audio_ref", "video_ref":
            guard uiShape(fields, required: ["kind", "media_id", "alt_text"], allowed: ["kind", "media_id", "alt_text", "caption"]),
                  let mediaID = fields["media_id"]?.string, let altText = fields["alt_text"]?.string else { return false }
            return mediaID.range(of: "^(?:med|art)_[a-z0-9]{16,32}$", options: .regularExpression) != nil && !altText.isEmpty
        case "vertical_stack", "horizontal_stack":
            guard uiShape(fields, required: ["kind", "children"], allowed: ["kind", "gap", "children"]),
                  optionalEnum(fields["gap"], ["none", "xs", "sm", "md", "lg"]),
                  let children = fields["children"]?.array,
                  !children.isEmpty,
                  children.count <= (kind == "vertical_stack" ? 50 : 10) else { return false }
            return children.allSatisfy { validUINode($0, depth: depth + 1, nodeCount: &nodeCount) }
        case "toggle_display":
            guard uiShape(fields, required: ["kind", "label", "child"], allowed: ["kind", "label", "default_open", "child"]),
                  fields["label"]?.string?.isEmpty == false,
                  fields["default_open"] == nil || fields["default_open"]?.bool != nil,
                  let child = fields["child"] else { return false }
            return validUINode(child, depth: depth + 1, nodeCount: &nodeCount)
        case "gauge":
            guard uiShape(fields, required: ["kind", "value", "min", "max"], allowed: ["kind", "label", "value", "min", "max", "format"]),
                  optionalEnum(fields["format"], ["number", "percent"]),
                  let value = fields["value"]?.number, let minimum = fields["min"]?.number, let maximum = fields["max"]?.number else { return false }
            return value.isFinite && minimum.isFinite && maximum.isFinite
        case "divider":
            return uiShape(fields, required: ["kind"], allowed: ["kind"])
        case "spacer":
            return uiShape(fields, required: ["kind"], allowed: ["kind", "size"]) && optionalEnum(fields["size"], ["xs", "sm", "md", "lg"])
        default:
            return false
        }
    }
    private static func uiShape(_ fields: [String: DerbyJSONValue], required: Set<String>, allowed: Set<String>) -> Bool {
        required.isSubset(of: Set(fields.keys)) && Set(fields.keys).isSubset(of: allowed)
    }
    private static func optionalEnum(_ value: DerbyJSONValue?, _ allowed: Set<String>) -> Bool {
        value == nil || value?.string.map(allowed.contains) == true
    }
    private static func validApprovalPreview(_ value: DerbyJSONValue?) -> Bool {
        guard let fields = value?.object, let operation = fields["operation_kind"]?.string,
              let projectID = fields["project_id"]?.string,
              projectID.range(of: "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$", options: .regularExpression) != nil,
              validApprovalContext(fields["context"]) else { return false }
        switch operation {
        case "source_edit":
            guard Set(fields.keys) == ["operation_kind", "project_id", "path", "original_sha256", "new_text", "context"],
                  let path = fields["path"]?.string,
                  fields["original_sha256"]?.string?.range(of: "^[a-f0-9]{64}$", options: .regularExpression) != nil,
                  let text = fields["new_text"]?.string, text.utf8.count <= 8192 else { return false }
            return (try? Validators.validateRelativePath(field: "path", value: path)) != nil
        case "git_stage", "git_unstage":
            guard Set(fields.keys) == ["operation_kind", "project_id", "paths", "expected_head_sha", "context"],
                  let paths = fields["paths"]?.array, (1 ... 100).contains(paths.count),
                  fields["expected_head_sha"]?.string?.range(of: "^[a-f0-9]{40}$", options: .regularExpression) != nil else { return false }
            let strings = paths.compactMap(\.string)
            return strings.count == paths.count && Set(strings).count == strings.count && strings.allSatisfy { (try? Validators.validateRelativePath(field: "paths", value: $0)) != nil }
        case "git_commit":
            guard Set(fields.keys) == ["operation_kind", "project_id", "expected_head_sha", "message", "context"],
                  fields["expected_head_sha"]?.string?.range(of: "^[a-f0-9]{40}$", options: .regularExpression) != nil,
                  let message = fields["message"]?.string else { return false }
            return !message.isEmpty && message.utf8.count <= 4096 && !message.contains("\u{0000}")
        default:
            return false
        }
    }
    private static func validApprovalContext(_ value: DerbyJSONValue?) -> Bool {
        guard let fields = value?.object, let source = fields["request_source"]?.string,
              fields["job_id"]?.string?.range(of: "^job_[a-z0-9]{16,32}$", options: .regularExpression) != nil else { return false }
        if source == "job" {
            guard Set(fields.keys).isSubset(of: ["request_source", "job_id", "message_id"]) else { return false }
            return fields["message_id"] == nil || fields["message_id"]?.string?.range(of: "^msg_[a-z0-9]{16,32}$", options: .regularExpression) != nil
        }
        return source == "generated_ui" && Set(fields.keys) == ["request_source", "job_id", "message_id"] && fields["message_id"]?.string?.range(of: "^msg_[a-z0-9]{16,32}$", options: .regularExpression) != nil
    }
}

public struct AuthoritativeJobSnapshot: Equatable, Sendable {
    public let jobID: String; public let conversationID: String; public let state: String; public let updatedAt: String; public let payload: DerbyJSONValue
    public var isTerminal: Bool { ["completed", "failed", "cancelled", "recovered"].contains(state) }

    public init(job: DerbyJSONValue) throws {
        let required: Set<String> = ["id", "conversation_id", "state", "created_at", "updated_at", "resolved_run_config"]
        let allowed = required.union(["started_at", "ended_at", "retry_of", "failure_code", "prompt", "attachments", "answer_text", "reasoning_summary_text", "approval_ids", "artifact_ids", "active_tool"])
        guard let values = job.object,
              required.isSubset(of: Set(values.keys)),
              Set(values.keys).isSubset(of: allowed),
              let id = values["id"]?.string,
              let conversation = values["conversation_id"]?.string,
              let state = values["state"]?.string,
              let createdAt = values["created_at"]?.string,
              let updatedAt = values["updated_at"]?.string,
              id.range(of: "^job_[a-z0-9]{16,32}$", options: .regularExpression) != nil,
              conversation.range(of: "^conv_[a-z0-9]{16,32}$", options: .regularExpression) != nil,
              ["queued", "working", "cancelling", "completed", "failed", "cancelled", "recovered"].contains(state),
              Self.isTimestamp(createdAt), Self.isTimestamp(updatedAt),
              let runConfigValue = values["resolved_run_config"], runConfigValue.object != nil,
              Self.validRunConfig(runConfigValue) else { throw DerbyTransportError.malformedResponse }
        for key in ["started_at", "ended_at"] {
            if let value = values[key]?.string, !Self.isTimestamp(value) { throw DerbyTransportError.malformedResponse }
            if values[key] != nil, values[key]?.string == nil { throw DerbyTransportError.malformedResponse }
        }
        if let retry = values["retry_of"]?.string, retry.range(of: "^job_[a-z0-9]{16,32}$", options: .regularExpression) == nil { throw DerbyTransportError.malformedResponse }
        if values["retry_of"] != nil, values["retry_of"]?.string == nil { throw DerbyTransportError.malformedResponse }
        try Self.optionalString(values["failure_code"], max: 128)
        try Self.optionalString(values["prompt"], max: 1_048_576)
        try Self.optionalString(values["answer_text"], max: 1_048_576)
        try Self.optionalString(values["reasoning_summary_text"], max: 262_144)
        try Self.optionalString(values["active_tool"], max: 256)
        guard Self.validIDArray(values["approval_ids"], pattern: "^apr_[a-z0-9]{16,32}$"),
              Self.validIDArray(values["artifact_ids"], pattern: "^art_[a-z0-9]{16,32}$"),
              Self.validAttachments(values["attachments"]) else { throw DerbyTransportError.malformedResponse }
        jobID = id; conversationID = conversation; self.state = state; self.updatedAt = updatedAt; payload = job
    }

    private static func optionalString(_ value: DerbyJSONValue?, max: Int) throws {
        if let value, value.string == nil || value.string!.count > max { throw DerbyTransportError.malformedResponse }
    }
    private static func validIDArray(_ value: DerbyJSONValue?, pattern: String) -> Bool {
        guard let value else { return true }
        guard let values = value.array else { return false }
        return values.allSatisfy { item in item.string?.range(of: pattern, options: .regularExpression) != nil }
    }
    private static func validAttachments(_ value: DerbyJSONValue?) -> Bool {
        guard let value else { return true }
        guard let attachments = value.array, attachments.count <= 10 else { return false }
        var uploadIDs: Set<String> = []
        for attachment in attachments {
            guard let fields = attachment.object,
                  Set(fields.keys) == ["upload_id", "filename", "media_type", "size_bytes"],
                  let uploadID = fields["upload_id"]?.string,
                  uploadID.range(of: "^upl_[a-z0-9]{16,32}$", options: .regularExpression) != nil,
                  uploadIDs.insert(uploadID).inserted,
                  let filename = fields["filename"]?.string, !filename.isEmpty, filename.count <= 255,
                  let mediaType = fields["media_type"]?.string,
                  mediaType.range(of: "^[A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+$", options: .regularExpression) != nil,
                  let size = fields["size_bytes"]?.int64, (0 ... 26_214_400).contains(size) else { return false }
        }
        return true
    }
    private static func validRunConfig(_ value: DerbyJSONValue) -> Bool {
        let required: Set<String> = ["preset_id", "backend_kind", "workflow_kind", "timeout_seconds", "permission_mode", "capability_snapshot", "config_revision", "fallback_policy"]
        let allowed = required.union(["backend_instance_id", "agent_profile", "model", "reasoning_level", "project_id", "project_root_hash"])
        let capabilityKeys: Set<String> = ["revision", "checked_at", "session_resume", "attachments", "supports_agent_profiles", "safe_in_session_model_switch", "safe_in_session_reasoning_switch", "permission_relay", "supported_workflows"]
        guard let fields = value.object,
              required.isSubset(of: Set(fields.keys)), Set(fields.keys).isSubset(of: allowed),
              let capabilities = fields["capability_snapshot"]?.object,
              Set(capabilities.keys) == capabilityKeys,
              fields["model"] == nil || (fields["model"]?.string?.isEmpty == false && fields["model"]!.string!.count <= 256),
              let data = try? value.encoded(),
              let config = try? JSONDecoder().decode(ResolvedRunConfig.self, from: data),
              (try? config.validate()) != nil else { return false }
        return true
    }
    private static func isTimestamp(_ value: String) -> Bool {
        let formatter = ISO8601DateFormatter()
        if formatter.date(from: value) != nil { return true }
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.date(from: value) != nil
    }
}

public struct SSEParser: Sendable {
    private var line = Data()
    private var eventID: String?
    private var data = Data()
    private let maxEventBytes: Int
    private let maxLineBytes: Int

    public init(maxEventBytes: Int = 4 * 1024 * 1024, maxBufferedBytes: Int = 20 * 1024 * 1024) {
        self.maxEventBytes = max(1, min(maxEventBytes, maxBufferedBytes))
        self.maxLineBytes = min(64 * 1024, max(1, maxBufferedBytes))
    }

    public mutating func append(_ byte: UInt8) throws -> DerbyEvent? {
        guard byte != 0 else { throw DerbyTransportError.malformedSSE }
        if byte == 10 {
            var completedLine = line
            if completedLine.last == 13 { completedLine.removeLast() }
            line.removeAll(keepingCapacity: true)
            return try consume(completedLine)
        }
        line.append(byte)
        guard line.count <= maxLineBytes else { throw DerbyTransportError.streamTooLarge }
        return nil
    }

    public mutating func finish() throws -> DerbyEvent? {
        if !line.isEmpty {
            var completedLine = line
            if completedLine.last == 13 { completedLine.removeLast() }
            line.removeAll(keepingCapacity: true)
            if let event = try consume(completedLine) { return event }
        }
        return try dispatch()
    }

    private mutating func consume(_ bytes: Data) throws -> DerbyEvent? {
        if bytes.isEmpty { return try dispatch() }
        guard bytes.first != 58 else { return nil }
        guard let valueLine = String(data: bytes, encoding: .utf8) else { throw DerbyTransportError.malformedSSE }
        let parts = valueLine.split(separator: ":", maxSplits: 1, omittingEmptySubsequences: false)
        let field = String(parts[0])
        let value = parts.count == 2 ? (parts[1].hasPrefix(" ") ? String(parts[1].dropFirst()) : String(parts[1])) : ""
        switch field {
        case "id":
            guard !value.isEmpty, value.utf8.count <= 256 else { throw DerbyTransportError.malformedSSE }
            eventID = value
        case "data":
            let extra = value.utf8.count + (data.isEmpty ? 0 : 1)
            guard extra <= maxEventBytes, data.count <= maxEventBytes - extra else { throw DerbyTransportError.streamTooLarge }
            if !data.isEmpty { data.append(10) }
            data.append(contentsOf: value.utf8)
        case "event", "retry":
            break
        default:
            break
        }
        return nil
    }

    private mutating func dispatch() throws -> DerbyEvent? {
        guard let id = eventID, !data.isEmpty else {
            eventID = nil
            data.removeAll(keepingCapacity: true)
            return nil
        }
        defer {
            eventID = nil
            data.removeAll(keepingCapacity: true)
        }
        let cursor = try DerbyEventCursor(id)
        let event: DerbyEvent
        do {
            event = try JSONDecoder().decode(DerbyEvent.self, from: data)
        } catch let error as DerbyTransportError {
            throw error
        } catch {
            throw DerbyTransportError.malformedEvent
        }
        guard event.cursor == cursor else { throw DerbyTransportError.malformedSSE }
        return event
    }
}

private final class DerbyNoRedirectDelegate: NSObject, URLSessionTaskDelegate, @unchecked Sendable {
    static let shared = DerbyNoRedirectDelegate()

    func urlSession(
        _ session: URLSession,
        task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest,
        completionHandler: @escaping (URLRequest?) -> Void
    ) {
        completionHandler(nil)
    }
}

public struct DerbyMediaDownloadResult: Equatable, Sendable {
    public let statusCode: Int
    public let headers: [String: String]
    public let byteCount: Int64

    public init(statusCode: Int, headers: [String: String], byteCount: Int64) {
        self.statusCode = statusCode
        self.headers = headers
        self.byteCount = byteCount
    }
}

public protocol DerbyMediaTransport {
    func getMedia(mediaID: String, range: String?, to fileURL: URL) async throws -> DerbyMediaDownloadResult
    func getArtifact(artifactID: String, range: String?, to fileURL: URL) async throws -> DerbyMediaDownloadResult
}

public struct DerbyAPIClient {
    public let endpoint: DerbyEndpoint
    public let tokenStore: DerbyTokenStore
    private let session: URLSession
    private let maxResponseBytes: Int
    private let maxSSEBytes: Int
    private let maxUploadBytes: Int64
    private let maxMediaReadBytes: Int64

    public init(endpoint: DerbyEndpoint, tokenStore: DerbyTokenStore = KeychainDerbyTokenStore(), session: URLSession? = nil, maxResponseBytes: Int = 4 * 1024 * 1024, maxSSEBytes: Int = 20 * 1024 * 1024, maxUploadBytes: Int64 = 25 * 1_048_576, maxMediaReadBytes: Int64 = 50 * 1_048_576) throws {
        guard maxResponseBytes > 0, maxResponseBytes <= 4 * 1024 * 1024,
              maxSSEBytes > 0, maxSSEBytes <= 256 * 1024 * 1024,
              maxUploadBytes > 0, maxUploadBytes <= 25 * 1_048_576,
              maxMediaReadBytes > 0, maxMediaReadBytes <= 50 * 1_048_576 else { throw DerbyTransportError.invalidRequest }
        self.endpoint = endpoint
        self.tokenStore = tokenStore
        if let session {
            self.session = session
        } else {
            let configuration = URLSessionConfiguration.ephemeral
            configuration.urlCache = nil
            configuration.httpCookieStorage = nil
            configuration.httpShouldSetCookies = false
            configuration.requestCachePolicy = .reloadIgnoringLocalCacheData
            self.session = URLSession(configuration: configuration)
        }
        self.maxResponseBytes = maxResponseBytes
        self.maxSSEBytes = maxSSEBytes
        self.maxUploadBytes = maxUploadBytes
        self.maxMediaReadBytes = maxMediaReadBytes
    }

    public func health() async throws -> DerbyJSONValue {
        try await request(path: "/health", authenticated: false)
    }

    public func getJob(jobID: String) async throws -> AuthoritativeJobSnapshot {
        guard jobID.range(of: "^job_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try AuthoritativeJobSnapshot(job: try await request(path: "/api/v1/jobs/\(jobID)", authenticated: true))
    }

    public func streamJobEvents(jobID: String, lastEventID: String? = nil) -> AsyncThrowingStream<DerbyEvent, Error> {
        AsyncThrowingStream { continuation in
            let task = Task {
                do {
                    guard jobID.range(of: "^job_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
                        throw DerbyTransportError.invalidRequest
                    }
                    let request = try makeRequest(path: "/api/v1/jobs/\(jobID)/events", authenticated: true, accept: "text/event-stream", lastEventID: lastEventID)
                    let (bytes, response) = try await session.bytes(for: request, delegate: DerbyNoRedirectDelegate.shared)
                    guard let http = response as? HTTPURLResponse, http.url == request.url else { throw DerbyTransportError.network }
                    let requestID = requestID(http)
                    guard http.statusCode == 200 else {
                        guard hasContentType(http, expected: "application/json") else { throw DerbyTransportError.invalidContentType }
                        let body = try await readBounded(bytes, limit: maxResponseBytes)
                        throw decodeAPIError(status: http.statusCode, headerRequestID: requestID, body: body)
                    }
                    guard requestID != nil else { throw DerbyTransportError.malformedResponse }
                    guard hasContentType(http, expected: "text/event-stream") else { throw DerbyTransportError.invalidContentType }
                    var parser = SSEParser(maxEventBytes: min(maxResponseBytes, maxSSEBytes), maxBufferedBytes: maxSSEBytes)
                    for try await byte in bytes {
                        if Task.isCancelled { throw DerbyTransportError.cancelled }
                        if let event = try parser.append(byte) {
                            continuation.yield(event)
                            if event.isTerminalSnapshot {
                                continuation.finish()
                                return
                            }
                        }
                    }
                    if let event = try parser.finish() { continuation.yield(event) }
                    continuation.finish()
                } catch {
                    if Task.isCancelled {
                        continuation.finish(throwing: DerbyTransportError.cancelled)
                    } else if let e = error as? DerbyTransportError {
                        continuation.finish(throwing: e)
                    } else {
                        continuation.finish(throwing: DerbyTransportError.network)
                    }
                }
            }
            continuation.onTermination = { _ in task.cancel() }
        }
    }

    internal func request(path: String, authenticated: Bool, queryItems: [URLQueryItem] = []) async throws -> DerbyJSONValue {
        let request = try makeRequest(path: path, authenticated: authenticated, accept: "application/json", queryItems: queryItems, lastEventID: nil)
        do {
            let (bytes, response) = try await session.bytes(for: request, delegate: DerbyNoRedirectDelegate.shared)
            guard let http = response as? HTTPURLResponse, http.url == request.url else {
                throw DerbyTransportError.network
            }
            let requestID = requestID(http)
            guard hasContentType(http, expected: "application/json") else {
                throw DerbyTransportError.invalidContentType
            }
            let body = try await readBounded(bytes, limit: maxResponseBytes)
            guard http.statusCode == 200 else {
                throw decodeAPIError(status: http.statusCode, headerRequestID: requestID, body: body)
            }
            guard requestID != nil else {
                throw DerbyTransportError.malformedResponse
            }
            let root = try JSONDecoder().decode(DerbyJSONValue.self, from: body)
            guard let object = root.object, object.count == 1, let data = object["data"] else {
                throw DerbyTransportError.malformedResponse
            }
            return data
        } catch let e as DerbyTransportError {
            throw e
        } catch is DecodingError {
            throw DerbyTransportError.malformedResponse
        } catch is CancellationError {
            throw DerbyTransportError.cancelled
        } catch {
            throw DerbyTransportError.network
        }
    }

    internal func makeRequest(path: String, authenticated: Bool, accept: String, queryItems: [URLQueryItem] = [], lastEventID: String?) throws -> URLRequest {
        try makeRequest(path: path, method: "GET", authenticated: authenticated, accept: accept, queryItems: queryItems, lastEventID: lastEventID, extraHeaders: [:])
    }

    internal func makeRequest(
        path: String,
        method: String,
        authenticated: Bool,
        accept: String,
        queryItems: [URLQueryItem] = [],
        lastEventID: String? = nil,
        extraHeaders: [String: String]
    ) throws -> URLRequest {
        var url = try endpoint.appending(path: path)
        if !queryItems.isEmpty {
            guard var components = URLComponents(url: url, resolvingAgainstBaseURL: false) else { throw DerbyTransportError.invalidRequest }
            components.queryItems = queryItems
            guard let queryURL = components.url else { throw DerbyTransportError.invalidRequest }
            url = queryURL
        }
        var r = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 45)
        r.httpMethod = method
        r.setValue(accept, forHTTPHeaderField: "Accept")
        r.setValue("no-store", forHTTPHeaderField: "Cache-Control")

        if authenticated {
            guard let token = try tokenStore.read() else {
                throw DerbyTransportError.missingToken
            }
            guard DerbyTokenValidation.isValid(token) else {
                throw DerbyTransportError.invalidToken
            }
            r.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
            if let lastEventID {
                guard (try? DerbyEventCursor(lastEventID)) != nil else { throw DerbyTransportError.malformedSSE }
                r.setValue(lastEventID, forHTTPHeaderField: "Last-Event-ID")
            }
        } else if lastEventID != nil {
            throw DerbyTransportError.invalidRequest
        }

        for (key, value) in extraHeaders {
            r.setValue(value, forHTTPHeaderField: key)
        }

        return r
    }

    private func requestID(_ response: HTTPURLResponse) -> String? {
        guard let id = response.value(forHTTPHeaderField: "X-Request-ID"),
              id.utf8.count <= 128, !id.isEmpty,
              id.unicodeScalars.allSatisfy({ $0.value >= 0x21 && $0.value <= 0x7e }) else {
            return nil
        }
        return id
    }

    private func hasContentType(_ response: HTTPURLResponse, expected: String) -> Bool {
        guard let value = response.value(forHTTPHeaderField: "Content-Type") else { return false }
        return value.split(separator: ";", maxSplits: 1).first?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == expected
    }

    private func isValidMIMEType(_ value: String) -> Bool {
        guard let mime = normalizedMIMEType(from: value) else {
            return false
        }
        return mime.range(of: "^[A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+$", options: .regularExpression) != nil
    }

    private func normalizedMIMEType(from value: String) -> String? {
        guard let mime = value.split(separator: ";", maxSplits: 1).first?.trimmingCharacters(in: .whitespacesAndNewlines), !mime.isEmpty else {
            return nil
        }
        return mime.lowercased()
    }

    private func isInlineDisposition(_ value: String?) -> Bool {
        guard let value else { return true }
        guard let disposition = value.split(separator: ";", maxSplits: 1).first?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() else {
            return false
        }
        return disposition == "inline"
    }

    private func decodeAPIError(status: Int, headerRequestID: String?, body: Data) -> DerbyTransportError {
        guard let headerRequestID,
              let root = try? JSONDecoder().decode(DerbyJSONValue.self, from: body),
              DerbyWireValidation.noForbiddenReasoning(root),
              let object = try? JSONSerialization.jsonObject(with: body) as? [String: Any],
              let errorObject = object["error"] as? [String: Any],
              let requestID = errorObject["request_id"] as? String, !requestID.isEmpty, requestID.utf8.count <= 128, requestID == headerRequestID,
              let codeValue = errorObject["code"] as? String, let code = DerbyAPIErrorCode(rawValue: codeValue),
              let message = errorObject["message"] as? String, !message.isEmpty, message.utf8.count <= 8192 else {
            return .malformedResponse
        }
        guard Self.matchesFrozenStatus(status, code: code) else { return .malformedResponse }
        var details: DerbyJSONValue?
        if let rawDetails = errorObject["details"] {
            guard JSONSerialization.isValidJSONObject(rawDetails), let encoded = try? JSONSerialization.data(withJSONObject: rawDetails), let decoded = try? JSONDecoder().decode(DerbyJSONValue.self, from: encoded), decoded.object != nil else { return .malformedResponse }
            details = decoded.redacted()
        }
        if status == 401, code == .unauthenticated {
            return .unauthenticated(requestID: requestID)
        }
        return .api(status: status, code: code, requestID: requestID, details: details)
    }

    private static func matchesFrozenStatus(_ status: Int, code: DerbyAPIErrorCode) -> Bool {
        switch status {
        case 400: return [.invalidRequest, .invalidPagination, .invalidIdempotencyKey].contains(code)
        case 401: return code == .unauthenticated
        case 404: return code == .notFound
        case 409: return [.stateConflict, .staleContent, .staleHead, .conversationLocked, .idempotencyKeyConflict].contains(code)
        case 410: return [.uploadExpired, .approvalExpired].contains(code)
        case 413: return code == .requestTooLarge
        case 415: return code == .unsupportedMediaType
        case 416: return code == .rangeNotSatisfiable
        case 422: return [.uploadLengthMismatch, .contentTooLarge, .invalidSearchPattern, .pathNotAllowed, .capabilityUnavailable, .incompatibleSelection, .approvalStale, .approvalConsumed].contains(code)
        case 500: return code == .internalError
        case 503: return [.backendUnavailable, .serviceUnavailable].contains(code)
        default: return false
        }
    }

    private func readBounded(_ bytes: URLSession.AsyncBytes, limit: Int) async throws -> Data {
        var data = Data()
        data.reserveCapacity(min(limit, 65_536))
        do {
            for try await byte in bytes {
                if data.count >= limit { throw DerbyTransportError.responseTooLarge }
                data.append(byte)
            }
        } catch let e as DerbyTransportError {
            throw e
        } catch is CancellationError {
            throw DerbyTransportError.cancelled
        } catch {
            throw DerbyTransportError.network
        }
        return data
    }

    // MARK: - Stage 10 Typed API Calls

    public func listRuntimeCapabilities() async throws -> DerbyItemsView<DerbyRuntimeCapabilityView> {
        try await requestDecoded(path: "/api/v1/runtime-capabilities", authenticated: true)
    }

    public func listRunPresets(pageSize: Int? = nil, pageToken: String? = nil) async throws -> DerbyListView<DerbyRunPresetView> {
        try await requestDecoded(path: "/api/v1/run-presets", authenticated: true, queryItems: try buildQueryItems(pageSize: pageSize, pageToken: pageToken))
    }

    public func listConversations(pageSize: Int? = nil, pageToken: String? = nil) async throws -> DerbyListView<DerbyConversationView> {
        try await requestDecoded(path: "/api/v1/conversations", authenticated: true, queryItems: try buildQueryItems(pageSize: pageSize, pageToken: pageToken))
    }

    public func createConversation(title: String? = nil, selection: DerbyConversationSelectionView, idempotencyKey: String? = nil) async throws -> DerbyConversationView {
        guard valid(selection: selection), title.map({ !$0.isEmpty && $0.count <= 256 }) ?? true else { throw DerbyTransportError.invalidRequest }
        return try await postDecoded(path: "/api/v1/conversations", body: DerbyCreateConversationRequestBody(title: title, selection: selection), headers: try requestHeaders(idempotencyKey: idempotencyKey), expectedStatuses: [201])
    }

    public func renameConversation(conversationID: String, title: String) async throws -> DerbyConversationView {
        guard conversationID.range(of: "^conv_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try await patchDecoded(path: "/api/v1/conversations/\(conversationID)", body: DerbyRenameConversationRequestBody(title: title), expectedStatuses: [200])
    }

    public func deleteConversation(conversationID: String) async throws {
        guard conversationID.range(of: "^conv_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        try await deleteNoContent(path: "/api/v1/conversations/\(conversationID)", expectedStatuses: [204])
    }

    public func getConversation(conversationID: String) async throws -> DerbyConversationView {
        guard conversationID.range(of: "^conv_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try await requestDecoded(path: "/api/v1/conversations/\(conversationID)", authenticated: true)
    }

    public func listConversationMessages(conversationID: String, pageSize: Int? = nil, pageToken: String? = nil) async throws -> DerbyListView<DerbyMessageView> {
        guard conversationID.range(of: "^conv_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try await requestDecoded(path: "/api/v1/conversations/\(conversationID)/messages", authenticated: true, queryItems: try buildQueryItems(pageSize: pageSize, pageToken: pageToken))
    }

    public func listJobs(pageSize: Int? = nil, pageToken: String? = nil) async throws -> DerbyListView<DerbyJobView> {
        try await requestDecoded(path: "/api/v1/jobs", authenticated: true, queryItems: try buildQueryItems(pageSize: pageSize, pageToken: pageToken))
    }

    public func listConversationJobs(conversationID: String, pageSize: Int? = nil, pageToken: String? = nil) async throws -> DerbyListView<DerbyJobView> {
        guard conversationID.range(of: "^conv_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try await requestDecoded(path: "/api/v1/conversations/\(conversationID)/jobs", authenticated: true, queryItems: try buildQueryItems(pageSize: pageSize, pageToken: pageToken))
    }

    public func reserveUpload(filename: String, mediaType: String, sizeBytes: Int64, idempotencyKey: String) async throws -> DerbyUploadView {
        guard DerbyWireValidation.bounded(filename, min: 1, max: 255),
              DerbyWireValidation.matches(mediaType, "^[A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+$"),
              (1 ... maxUploadBytes).contains(sizeBytes) else {
            throw DerbyTransportError.invalidRequest
        }
        return try await postDecoded(
            path: "/api/v1/uploads",
            body: DerbyCreateUploadRequestBody(filename: filename, mediaType: mediaType, sizeBytes: sizeBytes),
            headers: try requestHeaders(idempotencyKey: idempotencyKey),
            expectedStatuses: [201]
        )
    }

    public func getUpload(uploadID: String) async throws -> DerbyUploadView {
        guard uploadID.range(of: "^upl_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try await requestDecoded(path: "/api/v1/uploads/\(uploadID)", authenticated: true)
    }

    public func putUploadContent(uploadID: String, fileURL: URL, expectedSizeBytes: Int64) async throws -> DerbyUploadView {
        guard uploadID.range(of: "^upl_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        let fileSize = try localFileSize(fileURL)
        guard fileSize == expectedSizeBytes,
              fileSize <= maxUploadBytes else {
            throw DerbyTransportError.invalidRequest
        }
        var request = try makeRequest(path: "/api/v1/uploads/\(uploadID)", method: "PUT", authenticated: true, accept: "application/json", extraHeaders: ["Content-Type": "application/octet-stream"])
        guard let bodyStream = InputStream(url: fileURL) else { throw DerbyTransportError.invalidRequest }
        request.httpBodyStream = bodyStream
        request.setValue(String(fileSize), forHTTPHeaderField: "Content-Length")
        do {
            let (bytes, response) = try await session.bytes(for: request, delegate: DerbyNoRedirectDelegate.shared)
            guard let http = response as? HTTPURLResponse, http.url == request.url else { throw DerbyTransportError.network }
            let requestID = requestID(http)
            guard hasContentType(http, expected: "application/json") else { throw DerbyTransportError.invalidContentType }
            let body = try await readBounded(bytes, limit: maxResponseBytes)
            guard http.statusCode == 201 else {
                throw decodeAPIError(status: http.statusCode, headerRequestID: requestID, body: body)
            }
            guard requestID != nil else { throw DerbyTransportError.malformedResponse }
            return try decodeStrictSuccess(body, as: DerbyUploadView.self)
        } catch let e as DerbyTransportError {
            throw e
        } catch is CancellationError {
            throw DerbyTransportError.cancelled
        } catch {
            throw DerbyTransportError.network
        }
    }

    public func getMedia(mediaID: String, range: String? = nil, to fileURL: URL) async throws -> DerbyMediaDownloadResult {
        guard mediaID.range(of: "^med_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try await downloadInlineContent(path: "/api/v1/media/\(mediaID)", range: range, to: fileURL)
    }

    public func getArtifact(artifactID: String, range: String? = nil, to fileURL: URL) async throws -> DerbyMediaDownloadResult {
        guard artifactID.range(of: "^art_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try await downloadInlineContent(path: "/api/v1/artifacts/\(artifactID)", range: range, to: fileURL)
    }

    public func createConversationJob(
        conversationID: String,
        prompt: String? = nil,
        attachments: [String] = [],
        overrides: DerbyCreateJobOverridesBody? = nil,
        idempotencyKey: String? = nil
    ) async throws -> DerbyJobView {
        guard conversationID.range(of: "^conv_[a-z0-9]{16,32}$", options: .regularExpression) != nil,
              (prompt.map { !$0.isEmpty && $0.utf8.count <= 1_048_576 } ?? false) || !attachments.isEmpty,
              attachments.count <= 10, Set(attachments).count == attachments.count,
              attachments.allSatisfy({ $0.range(of: "^upl_[a-z0-9]{16,32}$", options: .regularExpression) != nil }),
              overrides.map(valid(overrides:)) ?? true else {
            throw DerbyTransportError.invalidRequest
        }
        return try await postDecoded(
            path: "/api/v1/conversations/\(conversationID)/jobs",
            body: DerbyCreateJobRequestBody(prompt: prompt, attachments: attachments, overrides: overrides),
            headers: try requestHeaders(idempotencyKey: idempotencyKey),
            expectedStatuses: [202]
        )
    }

    public func cancelJob(jobID: String, idempotencyKey: String? = nil) async throws -> DerbyJobView {
        guard jobID.range(of: "^job_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try await postDecoded(path: "/api/v1/jobs/\(jobID)/cancel", body: Optional<DerbyJSONValue>.none, headers: try requestHeaders(idempotencyKey: idempotencyKey), expectedStatuses: [200, 202])
    }

    public func retryJob(jobID: String, idempotencyKey: String? = nil) async throws -> DerbyJobView {
        guard jobID.range(of: "^job_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try await postDecoded(path: "/api/v1/jobs/\(jobID)/retry", body: Optional<DerbyJSONValue>.none, headers: try requestHeaders(idempotencyKey: idempotencyKey), expectedStatuses: [202])
    }

    public func createConversationFork(conversationID: String, request: DerbyCreateForkRequestBody, idempotencyKey: String? = nil) async throws -> DerbyForkResultView {
        let context = request.context
        guard conversationID.range(of: "^conv_[a-z0-9]{16,32}$", options: .regularExpression) != nil,
              valid(selection: request.selection), ["last_messages", "selected_messages", "summary"].contains(context.mode),
              (0 ... 100).contains(context.messageCount), context.messageIDs.count <= 100,
              Set(context.messageIDs).count == context.messageIDs.count,
              context.messageIDs.allSatisfy({ $0.range(of: "^msg_[a-z0-9]{16,32}$", options: .regularExpression) != nil }),
              context.contextSHA256.range(of: "^[a-f0-9]{64}$", options: .regularExpression) != nil,
              (context.excerptMarkdown?.utf8.count ?? 0) <= 65_536 else {
            throw DerbyTransportError.invalidRequest
        }
        return try await postDecoded(path: "/api/v1/conversations/\(conversationID)/forks", body: request, headers: try requestHeaders(idempotencyKey: idempotencyKey), expectedStatuses: [201])
    }

    public func previewConversationPromotion(
        conversationID: String,
        objective: String,
        selection: DerbyConversationSelectionView,
        messageIDs: [String]? = nil
    ) async throws -> DerbyPromotionPreviewView {
        guard conversationID.range(of: "^conv_[a-z0-9]{16,32}$", options: .regularExpression) != nil,
              !objective.isEmpty, objective.count <= 8_192, valid(selection: selection),
              messageIDs.map({ Set($0).count == $0.count && $0.allSatisfy { $0.range(of: "^msg_[a-z0-9]{16,32}$", options: .regularExpression) != nil } }) ?? true else {
            throw DerbyTransportError.invalidRequest
        }
        return try await postDecoded(
            path: "/api/v1/conversations/\(conversationID)/promotions/preview",
            body: DerbyPromotionPreviewRequestBody(selection: selection, objective: objective, messageIDs: messageIDs),
            headers: [:],
            expectedStatuses: [200]
        )
    }

    public func createConversationPromotion(
        conversationID: String,
        objective: String,
        selection: DerbyConversationSelectionView,
        contextSHA256: String,
        idempotencyKey: String? = nil
    ) async throws -> DerbyPromotionResultView {
        guard conversationID.range(of: "^conv_[a-z0-9]{16,32}$", options: .regularExpression) != nil,
              !objective.isEmpty, objective.count <= 8_192, valid(selection: selection),
              contextSHA256.range(of: "^[a-f0-9]{64}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return try await postDecoded(
            path: "/api/v1/conversations/\(conversationID)/promotions",
            body: DerbyCreatePromotionRequestBody(selection: selection, objective: objective, contextSHA256: contextSHA256),
            headers: try requestHeaders(idempotencyKey: idempotencyKey),
            expectedStatuses: [201]
        )
    }

    internal func requestDecoded<T: Decodable & Sendable>(path: String, authenticated: Bool, queryItems: [URLQueryItem] = []) async throws -> T {
        let request = try makeRequest(path: path, authenticated: authenticated, accept: "application/json", queryItems: queryItems, lastEventID: nil)
        do {
            let (bytes, response) = try await session.bytes(for: request, delegate: DerbyNoRedirectDelegate.shared)
            guard let http = response as? HTTPURLResponse, http.url == request.url else {
                throw DerbyTransportError.network
            }
            let requestID = requestID(http)
            guard hasContentType(http, expected: "application/json") else {
                throw DerbyTransportError.invalidContentType
            }
            let body = try await readBounded(bytes, limit: maxResponseBytes)
            guard http.statusCode == 200 else {
                throw decodeAPIError(status: http.statusCode, headerRequestID: requestID, body: body)
            }
            guard requestID != nil else {
                throw DerbyTransportError.malformedResponse
            }
            return try decodeStrictSuccess(body, as: T.self)
        } catch let e as DerbyTransportError {
            throw e
        } catch is DecodingError {
            throw DerbyTransportError.malformedResponse
        } catch is CancellationError {
            throw DerbyTransportError.cancelled
        } catch {
            throw DerbyTransportError.network
        }
    }

    internal func patchDecoded<RequestBody: Encodable, ResponseBody: Decodable & Sendable>(path: String, body: RequestBody, expectedStatuses: Set<Int>) async throws -> ResponseBody {
        var request = try makePostRequest(path: path, body: body, headers: try requestHeaders(idempotencyKey: nil))
        request.httpMethod = "PATCH"
        do {
            let (bytes, response) = try await session.bytes(for: request, delegate: DerbyNoRedirectDelegate.shared)
            guard let http = response as? HTTPURLResponse, http.url == request.url else { throw DerbyTransportError.network }
            let requestID = requestID(http)
            guard hasContentType(http, expected: "application/json") else { throw DerbyTransportError.invalidContentType }
            let responseBody = try await readBounded(bytes, limit: maxResponseBytes)
            guard expectedStatuses.contains(http.statusCode) else {
                if (200 ... 299).contains(http.statusCode) { throw DerbyTransportError.malformedResponse }
                throw decodeAPIError(status: http.statusCode, headerRequestID: requestID, body: responseBody)
            }
            guard requestID != nil else { throw DerbyTransportError.malformedResponse }
            return try decodeStrictSuccess(responseBody, as: ResponseBody.self)
        } catch let error as DerbyTransportError {
            throw error
        } catch {
            throw DerbyTransportError.network
        }
    }

    internal func deleteNoContent(path: String, expectedStatuses: Set<Int>) async throws {
        var request = try makeRequest(path: path, authenticated: true, accept: "application/json", queryItems: [], lastEventID: nil)
        request.httpMethod = "DELETE"
        do {
            let (bytes, response) = try await session.bytes(for: request, delegate: DerbyNoRedirectDelegate.shared)
            guard let http = response as? HTTPURLResponse, http.url == request.url else { throw DerbyTransportError.network }
            let requestID = requestID(http)
            guard expectedStatuses.contains(http.statusCode) else {
                let responseBody = try await readBounded(bytes, limit: maxResponseBytes)
                if (200 ... 299).contains(http.statusCode) { throw DerbyTransportError.malformedResponse }
                throw decodeAPIError(status: http.statusCode, headerRequestID: requestID, body: responseBody)
            }
        } catch let error as DerbyTransportError {
            throw error
        } catch {
            throw DerbyTransportError.network
        }
    }

    internal func postDecoded<RequestBody: Encodable, ResponseBody: Decodable & Sendable>(path: String, body: RequestBody?, headers: [String: String], expectedStatuses: Set<Int>) async throws -> ResponseBody {
        let request = try makePostRequest(path: path, body: body, headers: headers)
        do {
            let (bytes, response) = try await session.bytes(for: request, delegate: DerbyNoRedirectDelegate.shared)
            guard let http = response as? HTTPURLResponse, http.url == request.url else { throw DerbyTransportError.network }
            let requestID = requestID(http)
            guard hasContentType(http, expected: "application/json") else { throw DerbyTransportError.invalidContentType }
            let responseBody = try await readBounded(bytes, limit: maxResponseBytes)
            guard expectedStatuses.contains(http.statusCode) else {
                if (200 ... 299).contains(http.statusCode) { throw DerbyTransportError.malformedResponse }
                throw decodeAPIError(status: http.statusCode, headerRequestID: requestID, body: responseBody)
            }
            guard requestID != nil else { throw DerbyTransportError.malformedResponse }
            return try decodeStrictSuccess(responseBody, as: ResponseBody.self)
        } catch let e as DerbyTransportError {
            throw e
        } catch is DecodingError {
            throw DerbyTransportError.malformedResponse
        } catch is CancellationError {
            throw DerbyTransportError.cancelled
        } catch {
            throw DerbyTransportError.network
        }
    }

    internal func patchDecoded<RequestBody: Encodable, ResponseBody: Decodable & Sendable>(path: String, body: RequestBody?, headers: [String: String], expectedStatuses: Set<Int>) async throws -> ResponseBody {
        var request = try makeRequest(path: path, method: "PATCH", authenticated: true, accept: "application/json", extraHeaders: headers)
        if let body {
            let encoded = try JSONEncoder().encode(body)
            guard encoded.count <= 1_048_576 else { throw DerbyTransportError.invalidRequest }
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = encoded
        }
        do {
            let (bytes, response) = try await session.bytes(for: request, delegate: DerbyNoRedirectDelegate.shared)
            guard let http = response as? HTTPURLResponse, http.url == request.url else { throw DerbyTransportError.network }
            let requestID = requestID(http)
            guard hasContentType(http, expected: "application/json") else { throw DerbyTransportError.invalidContentType }
            let responseBody = try await readBounded(bytes, limit: maxResponseBytes)
            guard expectedStatuses.contains(http.statusCode) else {
                if (200 ... 299).contains(http.statusCode) { throw DerbyTransportError.malformedResponse }
                throw decodeAPIError(status: http.statusCode, headerRequestID: requestID, body: responseBody)
            }
            guard requestID != nil else { throw DerbyTransportError.malformedResponse }
            return try decodeStrictSuccess(responseBody, as: ResponseBody.self)
        } catch let e as DerbyTransportError {
            throw e
        } catch is DecodingError {
            throw DerbyTransportError.malformedResponse
        } catch is CancellationError {
            throw DerbyTransportError.cancelled
        } catch {
            throw DerbyTransportError.network
        }
    }

    internal func makePostRequest<RequestBody: Encodable>(path: String, body: RequestBody?, headers: [String: String]) throws -> URLRequest {
        var r = URLRequest(url: try endpoint.appending(path: path), cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 45)
        r.httpMethod = "POST"
        r.setValue("application/json", forHTTPHeaderField: "Accept")
        r.setValue("no-store", forHTTPHeaderField: "Cache-Control")
        guard let token = try tokenStore.read() else { throw DerbyTransportError.missingToken }
        guard DerbyTokenValidation.isValid(token) else { throw DerbyTransportError.invalidToken }
        r.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        for (key, value) in headers { r.setValue(value, forHTTPHeaderField: key) }
        if let body {
            let encoded = try JSONEncoder().encode(body)
            guard encoded.count <= 1_048_576 else { throw DerbyTransportError.invalidRequest }
            r.setValue("application/json", forHTTPHeaderField: "Content-Type")
            r.httpBody = encoded
        }
        return r
    }

    private func downloadInlineContent(path: String, range: String?, to fileURL: URL) async throws -> DerbyMediaDownloadResult {
        if let range {
            try validateRangeHeader(range)
        }

        let directory = fileURL.deletingLastPathComponent()
        if !FileManager.default.fileExists(atPath: directory.path) {
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        }

        let request = try makeRequest(
            path: path,
            method: "GET",
            authenticated: true,
            accept: "application/octet-stream",
            extraHeaders: range.map { ["Range": $0] } ?? [:]
        )

        do {
            let (bytes, response) = try await session.bytes(for: request, delegate: DerbyNoRedirectDelegate.shared)
            guard let http = response as? HTTPURLResponse, http.url == request.url else { throw DerbyTransportError.network }
            guard let requestIDHeader = requestID(http) else { throw DerbyTransportError.malformedResponse }

            let contentLength: Int64?
            if let rawContentLength = http.value(forHTTPHeaderField: "Content-Length") {
                guard let parsedContentLength = Int64(rawContentLength), parsedContentLength >= 0 else {
                    throw DerbyTransportError.malformedResponse
                }
                guard parsedContentLength <= maxMediaReadBytes else { throw DerbyTransportError.responseTooLarge }
                contentLength = parsedContentLength
            } else {
                contentLength = nil
            }
            var contentRangeLength: Int64?

            switch http.statusCode {
            case 200, 206:
                guard let contentType = http.value(forHTTPHeaderField: "Content-Type"),
                      isValidMIMEType(contentType) else {
                    throw DerbyTransportError.invalidContentType
                }
                guard http.value(forHTTPHeaderField: "Accept-Ranges")?.lowercased() == "bytes" else {
                    throw DerbyTransportError.malformedResponse
                }
                guard let etag = http.value(forHTTPHeaderField: "ETag"),
                      etag.range(of: "^\"[a-f0-9]{64}\"$", options: .regularExpression) != nil else {
                    throw DerbyTransportError.malformedResponse
                }
                guard isInlineDisposition(http.value(forHTTPHeaderField: "Content-Disposition")) else {
                    throw DerbyTransportError.invalidContentType
                }
                switch http.statusCode {
                case 200:
                    if range != nil { throw DerbyTransportError.malformedResponse }
                    if http.value(forHTTPHeaderField: "Content-Range") != nil {
                        throw DerbyTransportError.malformedResponse
                    }
                case 206:
                    guard let contentRange = http.value(forHTTPHeaderField: "Content-Range"),
                          let parsedRangeLength = parsedContentRangeLength(contentRange, requestedRange: range) else {
                        throw DerbyTransportError.malformedResponse
                    }
                    guard range != nil else { throw DerbyTransportError.malformedResponse }
                    contentRangeLength = parsedRangeLength
                default:
                    break
                }
            default:
                guard hasContentType(http, expected: "application/json") else { throw DerbyTransportError.invalidContentType }
                let body = try await readBounded(bytes, limit: maxResponseBytes)
                throw decodeAPIError(status: http.statusCode, headerRequestID: requestIDHeader, body: body)
            }

            if let contentLength, let contentRangeLength, contentLength != contentRangeLength {
                throw DerbyTransportError.malformedResponse
            }
            let headers = responseHeaders(http)
            let expectedByteCount = contentRangeLength ?? contentLength
            let written = try await streamToFile(
                bytes: bytes,
                destination: fileURL,
                maxBytes: maxMediaReadBytes,
                expectedByteCount: expectedByteCount
            )
            return DerbyMediaDownloadResult(statusCode: http.statusCode, headers: headers, byteCount: written)
        } catch let e as DerbyTransportError {
            throw e
        } catch is CancellationError {
            throw DerbyTransportError.cancelled
        } catch {
            throw DerbyTransportError.network
        }
    }

    private func streamToFile(bytes: URLSession.AsyncBytes, destination: URL, maxBytes: Int64, expectedByteCount: Int64?) async throws -> Int64 {
        let fileManager = FileManager.default
        let directory = destination.deletingLastPathComponent()
        try fileManager.createDirectory(at: directory, withIntermediateDirectories: true)
        if fileManager.fileExists(atPath: destination.path) {
            let values = try destination.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey])
            guard values.isRegularFile == true, values.isSymbolicLink != true else {
                throw DerbyTransportError.invalidRequest
            }
        }
        let temporary = directory.appendingPathComponent(".\(UUID().uuidString).download", isDirectory: false)
        guard fileManager.createFile(atPath: temporary.path, contents: nil, attributes: [.posixPermissions: 0o600]) else {
            throw DerbyTransportError.invalidRequest
        }

        do {
            let handle = try FileHandle(forWritingTo: temporary)
            var buffer = Data()
            buffer.reserveCapacity(32_768)
            var count: Int64 = 0
            do {
                for try await byte in bytes {
                    buffer.append(byte)
                    if buffer.count < 32_768 { continue }
                    guard count <= maxBytes - Int64(buffer.count) else { throw DerbyTransportError.responseTooLarge }
                    try handle.write(contentsOf: buffer)
                    count += Int64(buffer.count)
                    buffer.removeAll(keepingCapacity: true)
                }
                if !buffer.isEmpty {
                    guard count <= maxBytes - Int64(buffer.count) else { throw DerbyTransportError.responseTooLarge }
                    try handle.write(contentsOf: buffer)
                    count += Int64(buffer.count)
                }
                try handle.synchronize()
                try handle.close()
            } catch {
                try? handle.close()
                throw error
            }

            try fileManager.setAttributes([.posixPermissions: 0o600], ofItemAtPath: temporary.path)
            let temporaryValues = try temporary.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey, .fileSizeKey])
            let temporaryAttributes = try fileManager.attributesOfItem(atPath: temporary.path)
            guard expectedByteCount.map({ $0 == count }) ?? true,
                  temporaryValues.isRegularFile == true,
                  temporaryValues.isSymbolicLink != true,
                  Int64(temporaryValues.fileSize ?? -1) == count,
                  let temporaryPermissions = temporaryAttributes[.posixPermissions] as? NSNumber,
                  Int(truncating: temporaryPermissions) & 0o777 == 0o600,
                  let temporaryOwner = temporaryAttributes[.ownerAccountID] as? NSNumber,
                  temporaryOwner.uint32Value == getuid() else {
                throw DerbyTransportError.malformedResponse
            }
            if fileManager.fileExists(atPath: destination.path) {
                _ = try fileManager.replaceItem(at: destination, withItemAt: temporary, backupItemName: nil, options: [], resultingItemURL: nil)
            } else {
                try fileManager.moveItem(at: temporary, to: destination)
            }
            try fileManager.setAttributes([.posixPermissions: 0o600], ofItemAtPath: destination.path)
            let values = try destination.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey, .fileSizeKey])
            let attributes = try fileManager.attributesOfItem(atPath: destination.path)
            guard values.isRegularFile == true,
                  values.isSymbolicLink != true,
                  Int64(values.fileSize ?? -1) == count,
                  let permissions = attributes[.posixPermissions] as? NSNumber,
                  Int(truncating: permissions) & 0o777 == 0o600,
                  let owner = attributes[.ownerAccountID] as? NSNumber,
                  owner.uint32Value == getuid() else {
                try? fileManager.removeItem(at: destination)
                throw DerbyTransportError.invalidRequest
            }
            return count
        } catch let error as DerbyTransportError {
            try? fileManager.removeItem(at: temporary)
            throw error
        } catch is CancellationError {
            try? fileManager.removeItem(at: temporary)
            throw DerbyTransportError.cancelled
        } catch {
            try? fileManager.removeItem(at: temporary)
            throw DerbyTransportError.network
        }
    }

    private func responseHeaders(_ response: HTTPURLResponse) -> [String: String] {
        var output: [String: String] = [:]
        for (key, value) in response.allHeaderFields {
            if let keyString = key as? String, let valueString = value as? String {
                output[keyString.lowercased()] = valueString
            }
        }
        return output
    }

    private func localFileSize(_ fileURL: URL) throws -> Int64 {
        guard fileURL.isFileURL else { throw DerbyTransportError.invalidRequest }
        var info = stat()
        let status = fileURL.standardizedFileURL.path.withCString { Darwin.lstat($0, &info) }
        guard status == 0,
              info.st_mode & S_IFMT == S_IFREG,
              info.st_uid == getuid(),
              info.st_mode & 0o777 == 0o600,
              info.st_size > 0 else {
            throw DerbyTransportError.invalidRequest
        }
        return Int64(info.st_size)
    }

    private func parsedContentRangeLength(_ value: String, requestedRange: String?) -> Int64? {
        guard value.range(of: "^bytes [0-9]+-[0-9]+/[0-9]+$", options: .regularExpression) != nil,
              let requestedRange else { return nil }
        let components = value.dropFirst(6).split(whereSeparator: { $0 == "-" || $0 == "/" })
        guard components.count == 3,
              let start = Int64(components[0]),
              let end = Int64(components[1]),
              let total = Int64(components[2]),
              start >= 0, end >= start, total > end else { return nil }

        let requestParts = requestedRange.dropFirst(6).split(separator: "-", omittingEmptySubsequences: false)
        guard requestParts.count == 2 else { return nil }
        if requestParts[0].isEmpty {
            guard let suffixLength = Int64(requestParts[1]), suffixLength > 0,
                  end == total - 1,
                  end - start + 1 == min(suffixLength, total) else { return nil }
        } else {
            guard let requestedStart = Int64(requestParts[0]), requestedStart == start else { return nil }
            if requestParts[1].isEmpty {
                guard end == total - 1 else { return nil }
            } else {
                guard let requestedEnd = Int64(requestParts[1]),
                      end == min(requestedEnd, total - 1) else { return nil }
            }
        }
        return end - start + 1
    }

    private func validateRangeHeader(_ value: String) throws {
        guard value.count <= 128 else { throw DerbyTransportError.invalidRequest }
        guard value.hasPrefix("bytes=") else { throw DerbyTransportError.invalidRequest }
        let spec = String(value.dropFirst(6))
        guard !spec.isEmpty,
              spec == spec.trimmingCharacters(in: .whitespacesAndNewlines) else { throw DerbyTransportError.invalidRequest }
        guard !spec.contains(",") else { throw DerbyTransportError.invalidRequest }
        let parts = spec.split(separator: "-", omittingEmptySubsequences: false)
        guard parts.count == 2, !(parts[0].isEmpty && parts[1].isEmpty) else { throw DerbyTransportError.invalidRequest }
        if parts[0].isEmpty {
            guard let suffix = Int64(parts[1]), suffix > 0 else { throw DerbyTransportError.invalidRequest }
        } else {
            guard let start = Int64(parts[0]), start >= 0 else { throw DerbyTransportError.invalidRequest }
            if !parts[1].isEmpty {
                guard let end = Int64(parts[1]), end >= start else { throw DerbyTransportError.invalidRequest }
            }
        }
    }

    internal func requestHeaders(idempotencyKey: String?) throws -> [String: String] {
        guard let idempotencyKey,
              idempotencyKey.range(of: "^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
        return ["Idempotency-Key": idempotencyKey]
    }

    internal func buildQueryItems(pageSize: Int? = nil, pageToken: String? = nil) throws -> [URLQueryItem] {
        var items: [URLQueryItem] = []
        if let pageSize {
            guard (1 ... 100).contains(pageSize) else { throw DerbyTransportError.invalidRequest }
            items.append(URLQueryItem(name: "page_size", value: String(pageSize)))
        }
        if let pageToken {
            guard !pageToken.isEmpty, pageToken.utf8.count <= 512 else { throw DerbyTransportError.invalidRequest }
            items.append(URLQueryItem(name: "page_token", value: pageToken))
        }
        return items
    }

    private func valid(selection: DerbyConversationSelectionView) -> Bool {
        guard selection.presetID.range(of: "^preset_[a-z0-9]{16,32}$", options: .regularExpression) != nil,
              selection.projectID.map({ $0.range(of: "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$", options: .regularExpression) != nil }) ?? true,
              selection.agentProfile.map({ $0.range(of: "^profile_[a-z0-9]{16,32}$", options: .regularExpression) != nil }) ?? true,
              selection.model.map({ !$0.isEmpty && $0.count <= 256 }) ?? true,
              selection.reasoningLevel.map({ ["minimal", "standard", "deep"].contains($0) }) ?? true else { return false }
        return true
    }

    private func valid(overrides: DerbyCreateJobOverridesBody) -> Bool {
        (overrides.model.map { !$0.isEmpty && $0.count <= 256 } ?? true)
            && (overrides.reasoningLevel.map { ["minimal", "standard", "deep"].contains($0) } ?? true)
            && (overrides.model != nil || overrides.reasoningLevel != nil)
    }

    private func decodeStrictSuccess<T: Decodable>(_ body: Data, as type: T.Type) throws -> T {
        let root = try JSONDecoder().decode(DerbyJSONValue.self, from: body)
        guard let object = root.object, let data = object["data"],
              DerbyWireValidation.noForbiddenReasoning(root) else {
            throw DerbyTransportError.malformedResponse
        }
        return try JSONDecoder().decode(T.self, from: data.encoded())
    }
}

public final class DerbyTokenEnrollment {
    private let store: DerbyTokenStore

    public init(store: DerbyTokenStore = KeychainDerbyTokenStore()) {
        self.store = store
    }

    public func enroll(endpoint: DerbyEndpoint, token: String, session: URLSession? = nil) async throws {
        guard DerbyTokenValidation.isValid(token) else {
            throw DerbyTransportError.invalidToken
        }
        let healthClient = try DerbyAPIClient(endpoint: endpoint, tokenStore: store, session: session)
        _ = try await healthClient.health()
        try store.write(token)
        do {
            // The unauthenticated health check cannot detect a rejected token;
            // make one authenticated call so enrollment fails here instead of
            // stranding the app with an invalid keychain entry.
            _ = try await healthClient.listConversations(pageSize: 1)
        } catch let error as DerbyTransportError {
            if isUnauthenticated(error) {
                try? store.delete()
            }
            throw error
        }
    }

    private func isUnauthenticated(_ error: DerbyTransportError) -> Bool {
        switch error {
        case .unauthenticated: return true
        case .api(_, let code, _, _) where code == .unauthenticated: return true
        default: return false
        }
    }

    public func remove() throws {
        try store.delete()
    }
}

public protocol DerbyJobTransport {
    func fetchJobSnapshot(jobID: String) async throws -> AuthoritativeJobSnapshot
    func streamJobEvents(jobID: String, lastEventID: String?) -> AsyncThrowingStream<DerbyEvent, Error>
}
extension DerbyAPIClient: DerbyJobTransport { public func fetchJobSnapshot(jobID: String) async throws -> AuthoritativeJobSnapshot { try await getJob(jobID: jobID) } }
extension DerbyAPIClient: DerbyMediaTransport {}

public enum DerbyReconciliationUpdate: Equatable, Sendable {
    case snapshot(AuthoritativeJobSnapshot)
    case event(DerbyEvent)
    case streamLost(DerbyTransportError)
    case reachability(Bool)
}
public protocol DerbyBackoffSleeper: AnyObject { func sleep(seconds: TimeInterval) async throws }
public final class LiveDerbyBackoffSleeper: DerbyBackoffSleeper {
    public init() {}
    public func sleep(seconds: TimeInterval) async throws {
        guard seconds.isFinite, seconds >= 0 else { throw DerbyTransportError.invalidRequest }
        try await Task.sleep(nanoseconds: UInt64(min(seconds, 86_400) * 1_000_000_000))
    }
}
public struct DerbyBackoffPolicy: Equatable, Sendable {
    public let initial: TimeInterval; public let maximum: TimeInterval
    public init(initial: TimeInterval = 1, maximum: TimeInterval = 30) {
        let safeInitial = initial.isFinite && initial > 0 ? initial : 1
        let safeMaximum = maximum.isFinite && maximum >= safeInitial ? maximum : max(safeInitial, 30)
        self.initial = safeInitial
        self.maximum = safeMaximum
    }
    public func delay(forAttempt attempt: Int) -> TimeInterval { guard attempt > 0 else { return 0 }; return min(maximum, initial * pow(2, Double(min(attempt - 1, 30)))) }
}

public actor DerbyJobReconciler {
    private let transport: DerbyJobTransport
    private let sleeper: DerbyBackoffSleeper
    private let backoff: DerbyBackoffPolicy
    private let jobID: String

    private var task: Task<Void, Never>?
    private var reachable = true
    private var terminal = false
    private var cursor: DerbyEventCursor?
    private var lastSnapshot: AuthoritativeJobSnapshot?
    private var updateHandler: ((DerbyReconciliationUpdate) -> Void)?

    public init(
        jobID: String,
        transport: DerbyJobTransport,
        sleeper: DerbyBackoffSleeper = LiveDerbyBackoffSleeper(),
        backoff: DerbyBackoffPolicy = DerbyBackoffPolicy(),
        updateHandler: ((DerbyReconciliationUpdate) -> Void)? = nil
    ) {
        self.jobID = jobID
        self.transport = transport
        self.sleeper = sleeper
        self.backoff = backoff
        self.updateHandler = updateHandler
    }

    public func start() {
        launch()
    }

    public func stop() {
        task?.cancel()
        task = nil
    }

    public func setReachability(_ value: Bool) {
        guard reachable != value else { return }
        reachable = value
        emit(.reachability(value))
        if value {
            if !terminal { launch() }
        } else {
            task?.cancel()
        }
    }

    public func foreground() {
        guard !terminal else { return }
        task?.cancel()
        cursor = nil
        launch()
    }

    public func currentCursor() -> DerbyEventCursor? { cursor }

    private func launch() {
        task?.cancel()
        task = Task { [weak self] in
            guard let self else { return }
            await self.runLoop()
        }
    }

    private func runLoop() async {
        var attempt = 0
        while !Task.isCancelled && reachable && !terminal {
            do {
                let snapshot = try await transport.fetchJobSnapshot(jobID: jobID)
                guard !Task.isCancelled, reachable else { return }
                try apply(snapshot: snapshot)
                guard !terminal else { return }

                let stream = transport.streamJobEvents(jobID: jobID, lastEventID: cursor?.description)
                for try await event in stream {
                    guard !Task.isCancelled, reachable else { return }
                    try apply(event: event)
                    if !event.isSnapshot { attempt = 0 }
                    if terminal { return }
                }
                throw DerbyTransportError.network
            } catch is CancellationError {
                return
            } catch let error as DerbyTransportError where error == .cancelled {
                return
            } catch {
                guard reachable, !Task.isCancelled else { return }
                let safe = (error as? DerbyTransportError) ?? .network
                if safe == .staleStream { cursor = nil }
                emit(.streamLost(safe))
                attempt += 1
                do {
                    try await sleeper.sleep(seconds: backoff.delay(forAttempt: attempt))
                } catch {
                    return
                }
            }
        }
    }

    private func apply(snapshot: AuthoritativeJobSnapshot) throws {
        guard snapshot.jobID == jobID else {
            throw DerbyTransportError.malformedResponse
        }
        terminal = snapshot.isTerminal
        if lastSnapshot != snapshot {
            lastSnapshot = snapshot
            emit(.snapshot(snapshot))
        }
    }

    private func apply(event: DerbyEvent) throws {
        guard event.jobID == jobID else { throw DerbyTransportError.malformedEvent }
        if let cursor {
            if event.streamID == cursor.streamID {
                guard event.eventID > cursor.eventID else { return }
            } else if !event.isSnapshot {
                throw DerbyTransportError.staleStream
            }
        } else if !event.isSnapshot {
            throw DerbyTransportError.staleStream
        }

        if event.isSnapshot {
            guard let job = event.payload["job"] else { throw DerbyTransportError.malformedEvent }
            let snapshot: AuthoritativeJobSnapshot
            do { snapshot = try AuthoritativeJobSnapshot(job: job) } catch { throw DerbyTransportError.malformedEvent }
            try apply(snapshot: snapshot)
        }
        cursor = event.cursor
        emit(.event(event))
    }

    private func emit(_ update: DerbyReconciliationUpdate) {
        updateHandler?(update)
    }
}

public final class DerbyReachabilityMonitor {
    private let monitor: NWPathMonitor; private let queue = DispatchQueue(label: "com.sdougbrown.derby.reachability")
    public var onChange: ((Bool) -> Void)?
    public init(requiredInterfaceType: NWInterface.InterfaceType? = nil) { monitor = requiredInterfaceType.map { NWPathMonitor(requiredInterfaceType: $0) } ?? NWPathMonitor() }
    public func start() { monitor.pathUpdateHandler = { [weak self] path in self?.onChange?(path.status == .satisfied) }; monitor.start(queue: queue) }
    public func stop() { monitor.cancel() }
}

public final class DerbyForegroundReconciler {
    private let reconciler: DerbyJobReconciler
    public init(reconciler: DerbyJobReconciler) { self.reconciler = reconciler }
    public func applicationDidBecomeActive() { Task { await reconciler.foreground() } }
}
