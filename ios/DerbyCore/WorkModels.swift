import Foundation

private let workEntryDatePattern = "^\\d{4}-\\d{2}-\\d{2}$"
private let workSourceEditTextPattern = "^[^\u{0000}]+$"

private func decodeWorkObject(from decoder: Decoder, required: Set<String>, optional: Set<String> = []) throws -> [String: DerbyJSONValue] {
    let value = try DerbyJSONValue(from: decoder)
    guard DerbyWireValidation.noForbiddenReasoning(value), let fields = value.object else {
        throw DerbyTransportError.malformedResponse
    }
    let keys = Set(fields.keys)
    guard required.isSubset(of: keys) else {
        throw DerbyTransportError.malformedResponse
    }
    return fields
}

private func decodeWorkRequiredField<T: Decodable>(_ fields: [String: DerbyJSONValue], _ key: String, as type: T.Type = T.self) throws -> T {
    guard let value = fields[key], value != .null else { throw DerbyTransportError.malformedResponse }
    return try JSONDecoder().decode(T.self, from: value.encoded())
}

private func decodeWorkOptionalField<T: Decodable>(_ fields: [String: DerbyJSONValue], _ key: String, as type: T.Type = T.self) throws -> T? {
    guard let value = fields[key] else { return nil }
    guard value != .null else { throw DerbyTransportError.malformedResponse }
    return try JSONDecoder().decode(T.self, from: value.encoded())
}

private func decodeWorkRequiredStringArray(_ fields: [String: DerbyJSONValue], _ key: String, minItems: Int? = nil, maxItems: Int? = nil) throws -> [String] {
    let values = try decodeWorkRequiredField(fields, key, as: [String].self)
    if let minItems, values.count < minItems { throw DerbyTransportError.malformedResponse }
    if let maxItems, values.count > maxItems { throw DerbyTransportError.malformedResponse }
    return values
}

private func decodeWorkOptionalStringArray(_ fields: [String: DerbyJSONValue], _ key: String, maxItems: Int? = nil) throws -> [String]? {
    let values = try decodeWorkOptionalField(fields, key, as: [String].self)
    if let values,
       let maxItems, values.count > maxItems {
        throw DerbyTransportError.malformedResponse
    }
    return values
}

private func validatePath(_ value: String) throws {
    do {
        try Validators.validateRelativePath(field: "path", value: value)
    } catch {
        throw DerbyTransportError.malformedResponse
    }
}

private func validateTimestamp(_ value: String) throws {
    do {
        try Validators.validateTimestamp(field: "timestamp", value: value)
    } catch {
        throw DerbyTransportError.malformedResponse
    }
}

private func validateWorkSourceText(_ value: String) throws {
    guard value.utf8.count <= 1_048_576 else { throw DerbyTransportError.invalidRequest }
    guard !value.contains("\u{0000}") else { throw DerbyTransportError.invalidRequest }
}

public enum DerbySourceEntryKind: String, Codable, Equatable, Sendable {
    case file
    case directory
}

public enum DerbySourceSearchMode: String, Codable, Equatable, Sendable {
    case literal
    case regex
}

public enum DerbyGitDiffScope: String, Codable, Equatable, Sendable {
    case working
    case staged
}

public enum DerbyTaskState: String, Codable, Equatable, Sendable {
    case open
    case inProgress = "in_progress"
    case blocked
    case done
}

public enum DerbyTaskPriority: String, Codable, Equatable, Sendable {
    case low
    case medium
    case high
}

public enum DerbyApprovalRequestSource: String, Codable, Equatable, Sendable {
    case owner
    case job
    case generatedUI = "generated_ui"
}

public enum DerbyApprovalOperationKind: String, Codable, Equatable, Sendable {
    case sourceEdit = "source_edit"
    case gitStage = "git_stage"
    case gitUnstage = "git_unstage"
    case gitCommit = "git_commit"
}

public enum DerbyApprovalState: String, Codable, Equatable, Sendable {
    case requested
    case approved
    case rejected
    case executed
    case expired
    case invalidated
}

public enum DerbyApprovalInvalidationReason: String, Codable, Equatable, Sendable {
    case credentialGenerationMismatch = "credential_generation_mismatch"
    case activationEpochMismatch = "activation_epoch_mismatch"
}

public enum DerbyApprovalContext: Codable, Equatable, Sendable {
    case owner
    case job(jobID: String, messageID: String?)
    case generatedUI(jobID: String, messageID: String)

    enum CodingKeys: String, CodingKey {
        case requestSource = "request_source"
        case jobID = "job_id"
        case messageID = "message_id"
    }


    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["request_source"], optional: ["job_id", "message_id"])
        let source = try decodeWorkRequiredField(fields, "request_source", as: String.self)
        switch source {
        case DerbyApprovalRequestSource.owner.rawValue:
            guard fields["job_id"] == nil, fields["message_id"] == nil else {
                throw DerbyTransportError.malformedResponse
            }
            self = .owner
        case DerbyApprovalRequestSource.job.rawValue:
            let jobID = try decodeWorkRequiredField(fields, "job_id", as: String.self)
            let messageID = try decodeWorkOptionalField(fields, "message_id", as: String.self)
            try validateApprovalJobID(jobID)
            if let messageID {
                try validateMessageID(messageID)
            }
            self = .job(jobID: jobID, messageID: messageID)
        case DerbyApprovalRequestSource.generatedUI.rawValue:
            let jobID = try decodeWorkRequiredField(fields, "job_id", as: String.self)
            let messageID = try decodeWorkRequiredField(fields, "message_id", as: String.self)
            try validateApprovalJobID(jobID)
            try validateMessageID(messageID)
            self = .generatedUI(jobID: jobID, messageID: messageID)
        default:
            throw DerbyTransportError.malformedResponse
        }
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        switch self {
        case .owner:
            try container.encode(DerbyApprovalRequestSource.owner.rawValue, forKey: .requestSource)
        case let .job(jobID, messageID):
            try container.encode(DerbyApprovalRequestSource.job.rawValue, forKey: .requestSource)
            try container.encode(jobID, forKey: .jobID)
            if let messageID {
                try container.encode(messageID, forKey: .messageID)
            }
        case let .generatedUI(jobID, messageID):
            try container.encode(DerbyApprovalRequestSource.generatedUI.rawValue, forKey: .requestSource)
            try container.encode(jobID, forKey: .jobID)
            try container.encode(messageID, forKey: .messageID)
        }
    }

    public var requestSource: DerbyApprovalRequestSource {
        switch self {
        case .owner:
            return .owner
        case .job:
            return .job
        case .generatedUI:
            return .generatedUI
        }
    }

    public func validate() throws {
        switch self {
        case .owner:
            return
        case let .job(jobID, messageID):
            try validateApprovalJobID(jobID)
            if let messageID {
                try validateMessageID(messageID)
            }
        case let .generatedUI(jobID, messageID):
            try validateApprovalJobID(jobID)
            try validateMessageID(messageID)
        }
    }
}

private func validateApprovalJobID(_ value: String) throws {
    guard DerbyWireValidation.matches(value, "^job_[a-z0-9]{16,32}$") else {
        throw DerbyTransportError.malformedResponse
    }
}

private func validateMessageID(_ value: String) throws {
    guard DerbyWireValidation.matches(value, "^msg_[a-z0-9]{16,32}$") else {
        throw DerbyTransportError.malformedResponse
    }
}

private func validateNonce(_ value: String) throws {
    guard DerbyWireValidation.matches(value, "^nonce_[A-Za-z0-9._:-]{16,128}$") else {
        throw DerbyTransportError.malformedResponse
    }
}

private func validateSHA40(_ value: String) throws {
    guard DerbyWireValidation.matches(value, "^[a-f0-9]{40}$") else {
        throw DerbyTransportError.malformedResponse
    }
}

private func validateSHA64(_ value: String) throws {
    guard DerbyWireValidation.matches(value, "^[a-f0-9]{64}$") else {
        throw DerbyTransportError.malformedResponse
    }
}

public struct DerbyProjectView: Codable, Equatable, Sendable {
    public let id: String
    public let name: String
    public let sourcePathDisplay: String
    public let statusSummary: String?
    public let gitHeadSHA: String?
    public let createdAt: String
    public let updatedAt: String

    enum CodingKeys: String, CodingKey {
        case id
        case name
        case sourcePathDisplay = "source_path_display"
        case statusSummary = "status_summary"
        case gitHeadSHA = "git_head_sha"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    public init(id: String, name: String, sourcePathDisplay: String, statusSummary: String? = nil, gitHeadSHA: String? = nil, createdAt: String, updatedAt: String) {
        self.id = id
        self.name = name
        self.sourcePathDisplay = sourcePathDisplay
        self.statusSummary = statusSummary
        self.gitHeadSHA = gitHeadSHA
        self.createdAt = createdAt
        self.updatedAt = updatedAt
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["id", "name", "source_path_display", "created_at", "updated_at"], optional: ["status_summary", "git_head_sha"])
        id = try decodeWorkRequiredField(fields, "id")
        name = try decodeWorkRequiredField(fields, "name")
        sourcePathDisplay = try decodeWorkRequiredField(fields, "source_path_display")
        statusSummary = try decodeWorkOptionalField(fields, "status_summary")
        gitHeadSHA = try decodeWorkOptionalField(fields, "git_head_sha")
        createdAt = try decodeWorkRequiredField(fields, "created_at")
        updatedAt = try decodeWorkRequiredField(fields, "updated_at")

        guard DerbyWireValidation.matches(id, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$") else { throw DerbyTransportError.malformedResponse }
        guard DerbyWireValidation.bounded(name, min: 1, max: 128) else { throw DerbyTransportError.malformedResponse }
        guard DerbyWireValidation.bounded(sourcePathDisplay, min: 1, max: 4096) else { throw DerbyTransportError.malformedResponse }
        if let statusSummary {
            guard statusSummary.count <= 8192 else { throw DerbyTransportError.malformedResponse }
        }
        if let gitHeadSHA {
            try validateSHA40(gitHeadSHA)
        }
        try validateTimestamp(createdAt)
        try validateTimestamp(updatedAt)
    }
}

public struct DerbyProjectStatusView: Codable, Equatable, Sendable {
    public let projectID: String
    public let state: String
    public let priority: String
    public let sourcePath: String
    public let focus: String?
    public let nextActions: [String]?
    public let risks: [String]?
    public let blockers: [String]?
    public let updatedAt: String

    enum CodingKeys: String, CodingKey {
        case projectID = "project_id"
        case state
        case priority
        case sourcePath = "source_path"
        case focus
        case nextActions = "next_actions"
        case risks
        case blockers
        case updatedAt = "updated_at"
    }

    public init(projectID: String, state: String, priority: String, sourcePath: String, focus: String? = nil, nextActions: [String]? = nil, risks: [String]? = nil, blockers: [String]? = nil, updatedAt: String) {
        self.projectID = projectID
        self.state = state
        self.priority = priority
        self.sourcePath = sourcePath
        self.focus = focus
        self.nextActions = nextActions
        self.risks = risks
        self.blockers = blockers
        self.updatedAt = updatedAt
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["project_id", "state", "priority", "source_path", "updated_at"], optional: ["focus", "next_actions", "risks", "blockers"])
        projectID = try decodeWorkRequiredField(fields, "project_id")
        state = try decodeWorkRequiredField(fields, "state")
        priority = try decodeWorkRequiredField(fields, "priority")
        sourcePath = try decodeWorkRequiredField(fields, "source_path")
        focus = try decodeWorkOptionalField(fields, "focus")
        nextActions = try decodeWorkOptionalStringArray(fields, "next_actions")
        risks = try decodeWorkOptionalStringArray(fields, "risks")
        blockers = try decodeWorkOptionalStringArray(fields, "blockers")
        updatedAt = try decodeWorkRequiredField(fields, "updated_at")

        guard DerbyWireValidation.matches(projectID, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$") else { throw DerbyTransportError.malformedResponse }
        guard DerbyWireValidation.bounded(state, min: 1, max: 128) else { throw DerbyTransportError.malformedResponse }
        guard DerbyWireValidation.bounded(priority, min: 1, max: 64) else { throw DerbyTransportError.malformedResponse }
        guard DerbyWireValidation.bounded(sourcePath, min: 1, max: 4096) else { throw DerbyTransportError.malformedResponse }
        if let focus {
            guard focus.count <= 8192 else { throw DerbyTransportError.malformedResponse }
        }
        for items in [nextActions, risks, blockers] {
            if let values = items {
                for value in values {
                    guard value.count <= 8192 else { throw DerbyTransportError.malformedResponse }
                }
            }
        }
        try validateTimestamp(updatedAt)
    }
}

public struct DerbyLedgerEntryRefView: Codable, Equatable, Sendable {
    public let date: String
    public let updatedAt: String
    public let objective: String?

    enum CodingKeys: String, CodingKey {
        case date
        case updatedAt = "updated_at"
        case objective
    }

    public init(date: String, updatedAt: String, objective: String? = nil) {
        self.date = date
        self.updatedAt = updatedAt
        self.objective = objective
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["date", "updated_at"], optional: ["objective"])
        date = try decodeWorkRequiredField(fields, "date")
        updatedAt = try decodeWorkRequiredField(fields, "updated_at")
        objective = try decodeWorkOptionalField(fields, "objective")

        guard date.range(of: workEntryDatePattern, options: .regularExpression) != nil else { throw DerbyTransportError.malformedResponse }
        if let objective { guard objective.count <= 8192 else { throw DerbyTransportError.malformedResponse } }
        try validateTimestamp(updatedAt)
    }
}

public struct DerbyLedgerEntryView: Codable, Equatable, Sendable {
    public let projectID: String
    public let date: String
    public let markdown: String
    public let updatedAt: String

    enum CodingKeys: String, CodingKey {
        case projectID = "project_id"
        case date
        case markdown
        case updatedAt = "updated_at"
    }

    public init(projectID: String, date: String, markdown: String, updatedAt: String) {
        self.projectID = projectID
        self.date = date
        self.markdown = markdown
        self.updatedAt = updatedAt
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["project_id", "date", "markdown", "updated_at"])
        projectID = try decodeWorkRequiredField(fields, "project_id")
        date = try decodeWorkRequiredField(fields, "date")
        markdown = try decodeWorkRequiredField(fields, "markdown")
        updatedAt = try decodeWorkRequiredField(fields, "updated_at")

        guard DerbyWireValidation.matches(projectID, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$") else { throw DerbyTransportError.malformedResponse }
        guard date.range(of: workEntryDatePattern, options: .regularExpression) != nil else { throw DerbyTransportError.malformedResponse }
        try validateTimestamp(updatedAt)
    }
}

public struct DerbyTaskView: Codable, Equatable, Sendable {
    public let id: String
    public let title: String
    public let state: DerbyTaskState
    public let priority: DerbyTaskPriority?
    public let createdAt: String
    public let updatedAt: String

    enum CodingKeys: String, CodingKey {
        case id
        case title
        case state
        case priority
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    public init(id: String, title: String, state: DerbyTaskState, priority: DerbyTaskPriority? = nil, createdAt: String, updatedAt: String) {
        self.id = id
        self.title = title
        self.state = state
        self.priority = priority
        self.createdAt = createdAt
        self.updatedAt = updatedAt
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["id", "title", "state", "created_at", "updated_at"], optional: ["priority"])
        id = try decodeWorkRequiredField(fields, "id")
        title = try decodeWorkRequiredField(fields, "title")
        state = try decodeWorkRequiredField(fields, "state", as: DerbyTaskState.self)
        priority = try decodeWorkOptionalField(fields, "priority", as: DerbyTaskPriority.self)
        createdAt = try decodeWorkRequiredField(fields, "created_at")
        updatedAt = try decodeWorkRequiredField(fields, "updated_at")

        guard DerbyWireValidation.matches(id, "^task_[a-z0-9]{16,32}$") else { throw DerbyTransportError.malformedResponse }
        guard DerbyWireValidation.bounded(title, min: 1, max: 256) else { throw DerbyTransportError.malformedResponse }
        try validateTimestamp(createdAt)
        try validateTimestamp(updatedAt)
    }
}

public struct DerbySourceEntryView: Codable, Equatable, Sendable {
    public let path: String
    public let name: String
    public let kind: DerbySourceEntryKind
    public let sizeBytes: Int64?
    public let modifiedAt: String?

    enum CodingKeys: String, CodingKey {
        case path
        case name
        case kind
        case sizeBytes = "size_bytes"
        case modifiedAt = "modified_at"
    }

    public init(path: String, name: String, kind: DerbySourceEntryKind, sizeBytes: Int64? = nil, modifiedAt: String? = nil) {
        self.path = path
        self.name = name
        self.kind = kind
        self.sizeBytes = sizeBytes
        self.modifiedAt = modifiedAt
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["path", "name", "kind"], optional: ["size_bytes", "modified_at"])
        path = try decodeWorkRequiredField(fields, "path")
        name = try decodeWorkRequiredField(fields, "name")
        kind = try decodeWorkRequiredField(fields, "kind", as: DerbySourceEntryKind.self)
        sizeBytes = try decodeWorkOptionalField(fields, "size_bytes", as: Int64.self)
        modifiedAt = try decodeWorkOptionalField(fields, "modified_at")

        try validatePath(path)
        guard DerbyWireValidation.bounded(name, min: 1, max: 255) else { throw DerbyTransportError.malformedResponse }
        if let sizeBytes {
            guard sizeBytes >= 0 else { throw DerbyTransportError.malformedResponse }
        }
        if let modifiedAt {
            try validateTimestamp(modifiedAt)
        }
    }
}

public struct DerbySourceFileView: Codable, Equatable, Sendable {
    public let path: String
    public let mediaType: String
    public let sizeBytes: Int64
    public let sha256: String
    public let previewText: String
    public let truncated: Bool
    public let lineCount: Int64?

    enum CodingKeys: String, CodingKey {
        case path
        case mediaType = "media_type"
        case sizeBytes = "size_bytes"
        case sha256
        case previewText = "preview_text"
        case truncated
        case lineCount = "line_count"
    }

    public init(path: String, mediaType: String, sizeBytes: Int64, sha256: String, previewText: String, truncated: Bool, lineCount: Int64? = nil) {
        self.path = path
        self.mediaType = mediaType
        self.sizeBytes = sizeBytes
        self.sha256 = sha256
        self.previewText = previewText
        self.truncated = truncated
        self.lineCount = lineCount
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(
            from: decoder,
            required: ["path", "media_type", "size_bytes", "sha256", "preview_text", "truncated"],
            optional: ["line_count"]
        )
        path = try decodeWorkRequiredField(fields, "path")
        mediaType = try decodeWorkRequiredField(fields, "media_type")
        sizeBytes = try decodeWorkRequiredField(fields, "size_bytes", as: Int64.self)
        sha256 = try decodeWorkRequiredField(fields, "sha256")
        previewText = try decodeWorkRequiredField(fields, "preview_text")
        truncated = try decodeWorkRequiredField(fields, "truncated")
        lineCount = try decodeWorkOptionalField(fields, "line_count", as: Int64.self)

        try validatePath(path)
        guard mediaType == "text/plain; charset=utf-8" else { throw DerbyTransportError.malformedResponse }
        guard sizeBytes >= 0, sizeBytes <= 1_048_576 else { throw DerbyTransportError.malformedResponse }
        try validateSHA64(sha256)
        guard previewText.utf8.count <= 1_048_576 else { throw DerbyTransportError.malformedResponse }
        if let lineCount {
            guard lineCount >= 0 else { throw DerbyTransportError.malformedResponse }
        }
    }
}

public struct DerbySourceEditResultView: Codable, Equatable, Sendable {
    public let path: String
    public let sha256: String
    public let sizeBytes: Int64
    public let updatedAt: String
    public let auditRecordID: String?

    enum CodingKeys: String, CodingKey {
        case path
        case sha256
        case sizeBytes = "size_bytes"
        case updatedAt = "updated_at"
        case auditRecordID = "audit_record_id"
    }

    public init(path: String, sha256: String, sizeBytes: Int64, updatedAt: String, auditRecordID: String? = nil) {
        self.path = path
        self.sha256 = sha256
        self.sizeBytes = sizeBytes
        self.updatedAt = updatedAt
        self.auditRecordID = auditRecordID
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["path", "sha256", "size_bytes", "updated_at"], optional: ["audit_record_id"])
        path = try decodeWorkRequiredField(fields, "path")
        sha256 = try decodeWorkRequiredField(fields, "sha256")
        sizeBytes = try decodeWorkRequiredField(fields, "size_bytes", as: Int64.self)
        updatedAt = try decodeWorkRequiredField(fields, "updated_at")
        auditRecordID = try decodeWorkOptionalField(fields, "audit_record_id")

        try validatePath(path)
        try validateSHA64(sha256)
        guard sizeBytes >= 0 else { throw DerbyTransportError.malformedResponse }
        try validateTimestamp(updatedAt)
        if let auditRecordID {
            guard DerbyWireValidation.matches(auditRecordID, "^audit_[a-z0-9]{16,32}$") else { throw DerbyTransportError.malformedResponse }
        }
    }
}

public struct DerbyPatchSourceFileRequestBody: Encodable, Equatable, Sendable {
    public let path: String
    public let originalSHA256: String
    public let newText: String

    enum CodingKeys: String, CodingKey {
        case path
        case originalSHA256 = "original_sha256"
        case newText = "new_text"
    }

    public init(path: String, originalSHA256: String, newText: String) {
        self.path = path
        self.originalSHA256 = originalSHA256
        self.newText = newText
    }

    public func validate() throws {
        try validatePath(path)
        try validateSHA64(originalSHA256)
        guard !newText.contains("\u{0000}") else { throw DerbyTransportError.invalidRequest }
        guard newText.utf8.count <= 1_048_576 else { throw DerbyTransportError.invalidRequest }
    }
}

public struct DerbySearchSourceRequestBody: Encodable, Equatable, Sendable {
    public let mode: DerbySourceSearchMode
    public let query: String
    public let path: String?
    public let fileGlob: String?

    enum CodingKeys: String, CodingKey {
        case mode
        case query
        case path
        case fileGlob = "file_glob"
    }

    public init(mode: DerbySourceSearchMode, query: String, path: String? = nil, fileGlob: String? = nil) {
        self.mode = mode
        self.query = query
        self.path = path
        self.fileGlob = fileGlob
    }

    public func validate() throws {
        guard DerbyWireValidation.bounded(query, min: 1, max: 4_096) else { throw DerbyTransportError.invalidRequest }
        if let path {
            try validatePath(path)
        }
        if let fileGlob {
            guard fileGlob.count <= 256 else { throw DerbyTransportError.invalidRequest }
        }
    }
}

public struct DerbySearchMatchView: Codable, Equatable, Sendable {
    public let path: String
    public let line: Int64
    public let column: Int64
    public let text: String

    enum CodingKeys: String, CodingKey {
        case path
        case line
        case column
        case text
    }

    public init(path: String, line: Int64, column: Int64, text: String) {
        self.path = path
        self.line = line
        self.column = column
        self.text = text
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["path", "line", "column", "text"])
        path = try decodeWorkRequiredField(fields, "path")
        line = try decodeWorkRequiredField(fields, "line", as: Int64.self)
        column = try decodeWorkRequiredField(fields, "column", as: Int64.self)
        text = try decodeWorkRequiredField(fields, "text")

        try validatePath(path)
        guard line >= 1 else { throw DerbyTransportError.malformedResponse }
        guard column >= 1 else { throw DerbyTransportError.malformedResponse }
        guard text.utf8.count <= 8_192 else { throw DerbyTransportError.malformedResponse }
    }
}

public struct DerbySearchResultView: Codable, Equatable, Sendable {
    public let matches: [DerbySearchMatchView]
    public let timedOut: Bool
    public let limitHit: Bool

    enum CodingKeys: String, CodingKey {
        case matches
        case timedOut = "timed_out"
        case limitHit = "limit_hit"
    }

    public init(matches: [DerbySearchMatchView], timedOut: Bool, limitHit: Bool) {
        self.matches = matches
        self.timedOut = timedOut
        self.limitHit = limitHit
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["matches", "timed_out", "limit_hit"])
        matches = try decodeWorkRequiredField(fields, "matches", as: [DerbySearchMatchView].self)
        timedOut = try decodeWorkRequiredField(fields, "timed_out")
        limitHit = try decodeWorkRequiredField(fields, "limit_hit")

        guard matches.count <= 200 else { throw DerbyTransportError.malformedResponse }
    }
}

public struct DerbyGitPathStatusView: Codable, Equatable, Sendable {
    public let path: String
    public let status: String

    public init(path: String, status: String) {
        self.path = path
        self.status = status
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["path", "status"])
        path = try decodeWorkRequiredField(fields, "path")
        status = try decodeWorkRequiredField(fields, "status")

        try validatePath(path)
        guard DerbyWireValidation.bounded(status, min: 1, max: 8) else { throw DerbyTransportError.malformedResponse }
    }
}

public struct DerbyGitStatusHeadView: Codable, Equatable, Sendable {
    public let branch: String
    public let commitSHA: String
    public let dirty: Bool

    enum CodingKeys: String, CodingKey {
        case branch
        case commitSHA = "commit_sha"
        case dirty
    }

    public init(branch: String, commitSHA: String, dirty: Bool) {
        self.branch = branch
        self.commitSHA = commitSHA
        self.dirty = dirty
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["branch", "commit_sha", "dirty"])
        branch = try decodeWorkRequiredField(fields, "branch")
        commitSHA = try decodeWorkRequiredField(fields, "commit_sha")
        dirty = try decodeWorkRequiredField(fields, "dirty")

        guard DerbyWireValidation.bounded(branch, min: 1, max: 255) else { throw DerbyTransportError.malformedResponse }
        try validateSHA40(commitSHA)
    }
}

public struct DerbyGitStatusView: Codable, Equatable, Sendable {
    public let head: DerbyGitStatusHeadView
    public let staged: [DerbyGitPathStatusView]
    public let unstaged: [DerbyGitPathStatusView]
    public let untracked: [String]

    enum CodingKeys: String, CodingKey {
        case head
        case staged
        case unstaged
        case untracked
    }

    public init(head: DerbyGitStatusHeadView, staged: [DerbyGitPathStatusView], unstaged: [DerbyGitPathStatusView], untracked: [String]) {
        self.head = head
        self.staged = staged
        self.unstaged = unstaged
        self.untracked = untracked
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["head", "staged", "unstaged", "untracked"])
        head = try decodeWorkRequiredField(fields, "head")
        staged = try decodeWorkRequiredField(fields, "staged", as: [DerbyGitPathStatusView].self)
        unstaged = try decodeWorkRequiredField(fields, "unstaged", as: [DerbyGitPathStatusView].self)
        untracked = try decodeWorkRequiredField(fields, "untracked", as: [String].self)

        for path in untracked {
            try validatePath(path)
        }
    }
}

public struct DerbyGitDiffView: Codable, Equatable, Sendable {
    public let scope: DerbyGitDiffScope
    public let path: String?
    public let headSHA: String
    public let text: String
    public let truncated: Bool

    enum CodingKeys: String, CodingKey {
        case scope
        case path
        case headSHA = "head_sha"
        case text
        case truncated
    }

    public init(scope: DerbyGitDiffScope, path: String? = nil, headSHA: String, text: String, truncated: Bool) {
        self.scope = scope
        self.path = path
        self.headSHA = headSHA
        self.text = text
        self.truncated = truncated
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["scope", "head_sha", "text", "truncated"], optional: ["path"])
        scope = try decodeWorkRequiredField(fields, "scope")
        path = try decodeWorkOptionalField(fields, "path")
        headSHA = try decodeWorkRequiredField(fields, "head_sha")
        text = try decodeWorkRequiredField(fields, "text")
        truncated = try decodeWorkRequiredField(fields, "truncated")

        if let path {
            try validatePath(path)
        }
        try validateSHA40(headSHA)
        guard text.utf8.count <= 1_048_576 else { throw DerbyTransportError.malformedResponse }
    }
}

public struct DerbyGitBranchView: Codable, Equatable, Sendable {
    public let name: String
    public let isHead: Bool
    public let lastCommitSHA: String

    enum CodingKeys: String, CodingKey {
        case name
        case isHead = "is_head"
        case lastCommitSHA = "last_commit_sha"
    }

    public init(name: String, isHead: Bool, lastCommitSHA: String) {
        self.name = name
        self.isHead = isHead
        self.lastCommitSHA = lastCommitSHA
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["name", "is_head", "last_commit_sha"])
        name = try decodeWorkRequiredField(fields, "name")
        isHead = try decodeWorkRequiredField(fields, "is_head")
        lastCommitSHA = try decodeWorkRequiredField(fields, "last_commit_sha")

        guard DerbyWireValidation.bounded(name, min: 1, max: 255) else { throw DerbyTransportError.malformedResponse }
        try validateSHA40(lastCommitSHA)
    }
}

public struct DerbyGitBranchListView: Codable, Equatable, Sendable {
    public let current: String
    public let items: [DerbyGitBranchView]

    enum CodingKeys: String, CodingKey {
        case current
        case items
    }

    public init(current: String, items: [DerbyGitBranchView]) {
        self.current = current
        self.items = items
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["current", "items"])
        current = try decodeWorkRequiredField(fields, "current")
        items = try decodeWorkRequiredField(fields, "items", as: [DerbyGitBranchView].self)

        guard DerbyWireValidation.bounded(current, min: 1, max: 255) else { throw DerbyTransportError.malformedResponse }
    }
}

public struct DerbyGitLogEntryView: Codable, Equatable, Sendable {
    public let commitSHA: String
    public let authorName: String?
    public let committedAt: String
    public let subject: String

    enum CodingKeys: String, CodingKey {
        case commitSHA = "commit_sha"
        case authorName = "author_name"
        case committedAt = "committed_at"
        case subject
    }

    public init(commitSHA: String, authorName: String? = nil, committedAt: String, subject: String) {
        self.commitSHA = commitSHA
        self.authorName = authorName
        self.committedAt = committedAt
        self.subject = subject
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(from: decoder, required: ["commit_sha", "committed_at", "subject"], optional: ["author_name"])
        commitSHA = try decodeWorkRequiredField(fields, "commit_sha")
        authorName = try decodeWorkOptionalField(fields, "author_name")
        committedAt = try decodeWorkRequiredField(fields, "committed_at")
        subject = try decodeWorkRequiredField(fields, "subject")

        try validateSHA40(commitSHA)
        if let authorName {
            guard authorName.count <= 256 else { throw DerbyTransportError.malformedResponse }
        }
        guard DerbyWireValidation.bounded(subject, min: 1, max: 4_096) else { throw DerbyTransportError.malformedResponse }
        try validateTimestamp(committedAt)
    }
}

public enum DerbyApprovalRequestInput: Encodable, Equatable, Sendable {
    case sourceEdit(projectID: String, path: String, originalSHA256: String, newText: String, context: DerbyApprovalContext)
    case gitStage(projectID: String, paths: [String], expectedHeadSHA: String, context: DerbyApprovalContext)
    case gitUnstage(projectID: String, paths: [String], expectedHeadSHA: String, context: DerbyApprovalContext)
    case gitCommit(projectID: String, expectedHeadSHA: String, message: String, context: DerbyApprovalContext)

    private struct DynamicKey: CodingKey {
        let stringValue: String
        let intValue: Int? = nil
        init(_ value: String) { self.stringValue = value }
        init?(stringValue: String) { self.stringValue = stringValue }
        init?(intValue: Int) { nil }
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: DynamicKey.self)

        switch self {
        case let .sourceEdit(projectID, path, originalSHA256, newText, context):
            try container.encode(DerbyApprovalOperationKind.sourceEdit.rawValue, forKey: DynamicKey("operation_kind"))
            try container.encode(projectID, forKey: DynamicKey("project_id"))
            try container.encode(path, forKey: DynamicKey("path"))
            try container.encode(originalSHA256, forKey: DynamicKey("original_sha256"))
            try container.encode(newText, forKey: DynamicKey("new_text"))
            try container.encode(context, forKey: DynamicKey("context"))
        case let .gitStage(projectID, paths, expectedHeadSHA, context):
            try container.encode(DerbyApprovalOperationKind.gitStage.rawValue, forKey: DynamicKey("operation_kind"))
            try container.encode(projectID, forKey: DynamicKey("project_id"))
            try container.encode(paths, forKey: DynamicKey("paths"))
            try container.encode(expectedHeadSHA, forKey: DynamicKey("expected_head_sha"))
            try container.encode(context, forKey: DynamicKey("context"))
        case let .gitUnstage(projectID, paths, expectedHeadSHA, context):
            try container.encode(DerbyApprovalOperationKind.gitUnstage.rawValue, forKey: DynamicKey("operation_kind"))
            try container.encode(projectID, forKey: DynamicKey("project_id"))
            try container.encode(paths, forKey: DynamicKey("paths"))
            try container.encode(expectedHeadSHA, forKey: DynamicKey("expected_head_sha"))
            try container.encode(context, forKey: DynamicKey("context"))
        case let .gitCommit(projectID, expectedHeadSHA, message, context):
            try container.encode(DerbyApprovalOperationKind.gitCommit.rawValue, forKey: DynamicKey("operation_kind"))
            try container.encode(projectID, forKey: DynamicKey("project_id"))
            try container.encode(expectedHeadSHA, forKey: DynamicKey("expected_head_sha"))
            try container.encode(message, forKey: DynamicKey("message"))
            try container.encode(context, forKey: DynamicKey("context"))
        }
    }

    public func validate() throws {
        switch self {
        case let .sourceEdit(projectID, path, originalSHA256, newText, context):
            guard DerbyWireValidation.matches(projectID, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$") else { throw DerbyTransportError.invalidRequest }
            try validatePath(path)
            try validateSHA64(originalSHA256)
            try validateWorkSourceText(newText)
            try context.validate()
        case let .gitStage(projectID, paths, expectedHeadSHA, context):
            guard DerbyWireValidation.matches(projectID, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$") else { throw DerbyTransportError.invalidRequest }
            guard paths.count >= 1 && paths.count <= 100 else { throw DerbyTransportError.invalidRequest }
            guard Set(paths).count == paths.count else { throw DerbyTransportError.invalidRequest }
            for path in paths { try validatePath(path) }
            try validateSHA40(expectedHeadSHA)
            try context.validate()
        case let .gitUnstage(projectID, paths, expectedHeadSHA, context):
            guard DerbyWireValidation.matches(projectID, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$") else { throw DerbyTransportError.invalidRequest }
            guard paths.count >= 1 && paths.count <= 100 else { throw DerbyTransportError.invalidRequest }
            guard Set(paths).count == paths.count else { throw DerbyTransportError.invalidRequest }
            for path in paths { try validatePath(path) }
            try validateSHA40(expectedHeadSHA)
            try context.validate()
        case let .gitCommit(projectID, expectedHeadSHA, message, context):
            guard DerbyWireValidation.matches(projectID, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$") else { throw DerbyTransportError.invalidRequest }
            try validateSHA40(expectedHeadSHA)
            guard DerbyWireValidation.matches(message, workSourceEditTextPattern), DerbyWireValidation.bounded(message, min: 1, max: 4096) else {
                throw DerbyTransportError.invalidRequest
            }
            try context.validate()
        }
    }
}

public struct DerbyExecuteApprovalRequestBody: Encodable, Equatable, Sendable {
    public let executeNonce: String

    enum CodingKeys: String, CodingKey {
        case executeNonce = "execute_nonce"
    }

    public init(executeNonce: String) {
        self.executeNonce = executeNonce
    }

    public func validate() throws {
        try validateNonce(executeNonce)
    }
}

public struct DerbyApprovalView: Codable, Equatable, Sendable {
    public let id: String
    public let state: DerbyApprovalState
    public let operationKind: DerbyApprovalOperationKind
    public let projectID: String
    public let createdAt: String
    public let expiresAt: String
    public let approvedAt: String?
    public let rejectedAt: String?
    public let executedAt: String?
    public let invalidationReason: DerbyApprovalInvalidationReason?
    public let ownerCredentialGeneration: Int
    public let activationEpoch: Int
    public let executeNonce: String
    public let expectedHeadSHA: String?
    public let expectedContentSHA256: String?
    public let summary: String?
    public let context: DerbyApprovalContext?

    enum CodingKeys: String, CodingKey {
        case id
        case state
        case operationKind = "operation_kind"
        case projectID = "project_id"
        case createdAt = "created_at"
        case expiresAt = "expires_at"
        case approvedAt = "approved_at"
        case rejectedAt = "rejected_at"
        case executedAt = "executed_at"
        case invalidationReason = "invalidation_reason"
        case ownerCredentialGeneration = "owner_credential_generation"
        case activationEpoch = "activation_epoch"
        case executeNonce = "execute_nonce"
        case expectedHeadSHA = "expected_head_sha"
        case expectedContentSHA256 = "expected_content_sha256"
        case summary
        case context
    }

    public init(
        id: String,
        state: DerbyApprovalState,
        operationKind: DerbyApprovalOperationKind,
        projectID: String,
        createdAt: String,
        expiresAt: String,
        approvedAt: String? = nil,
        rejectedAt: String? = nil,
        executedAt: String? = nil,
        invalidationReason: DerbyApprovalInvalidationReason? = nil,
        ownerCredentialGeneration: Int,
        activationEpoch: Int,
        executeNonce: String,
        expectedHeadSHA: String? = nil,
        expectedContentSHA256: String? = nil,
        summary: String? = nil,
        context: DerbyApprovalContext? = nil
    ) {
        self.id = id
        self.state = state
        self.operationKind = operationKind
        self.projectID = projectID
        self.createdAt = createdAt
        self.expiresAt = expiresAt
        self.approvedAt = approvedAt
        self.rejectedAt = rejectedAt
        self.executedAt = executedAt
        self.invalidationReason = invalidationReason
        self.ownerCredentialGeneration = ownerCredentialGeneration
        self.activationEpoch = activationEpoch
        self.executeNonce = executeNonce
        self.expectedHeadSHA = expectedHeadSHA
        self.expectedContentSHA256 = expectedContentSHA256
        self.summary = summary
        self.context = context
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(
            from: decoder,
            required: ["id", "state", "operation_kind", "project_id", "created_at", "expires_at", "execute_nonce", "owner_credential_generation", "activation_epoch"],
            optional: [
                "approved_at", "rejected_at", "executed_at", "invalidation_reason",
                "expected_head_sha", "expected_content_sha256", "summary", "context"
            ]
        )

        id = try decodeWorkRequiredField(fields, "id")
        state = try decodeWorkRequiredField(fields, "state", as: DerbyApprovalState.self)
        operationKind = try decodeWorkRequiredField(fields, "operation_kind", as: DerbyApprovalOperationKind.self)
        projectID = try decodeWorkRequiredField(fields, "project_id")
        createdAt = try decodeWorkRequiredField(fields, "created_at")
        expiresAt = try decodeWorkRequiredField(fields, "expires_at")
        approvedAt = try decodeWorkOptionalField(fields, "approved_at")
        rejectedAt = try decodeWorkOptionalField(fields, "rejected_at")
        executedAt = try decodeWorkOptionalField(fields, "executed_at")
        invalidationReason = try decodeWorkOptionalField(fields, "invalidation_reason", as: DerbyApprovalInvalidationReason.self)
        ownerCredentialGeneration = try decodeWorkRequiredField(fields, "owner_credential_generation", as: Int.self)
        activationEpoch = try decodeWorkRequiredField(fields, "activation_epoch", as: Int.self)
        executeNonce = try decodeWorkRequiredField(fields, "execute_nonce")
        expectedHeadSHA = try decodeWorkOptionalField(fields, "expected_head_sha")
        expectedContentSHA256 = try decodeWorkOptionalField(fields, "expected_content_sha256")
        summary = try decodeWorkOptionalField(fields, "summary")
        context = try decodeWorkOptionalField(fields, "context")

        guard DerbyWireValidation.matches(id, "^apr_[a-z0-9]{16,32}$") else { throw DerbyTransportError.malformedResponse }
        guard DerbyWireValidation.matches(projectID, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$") else { throw DerbyTransportError.malformedResponse }
        try validateNonce(executeNonce)
        guard ownerCredentialGeneration >= 1, activationEpoch >= 1 else { throw DerbyTransportError.malformedResponse }
        try validateTimestamp(createdAt)
        try validateTimestamp(expiresAt)
        if let approvedAt { try validateTimestamp(approvedAt) }
        if let rejectedAt { try validateTimestamp(rejectedAt) }
        if let executedAt { try validateTimestamp(executedAt) }
        if let expectedHeadSHA { try validateSHA40(expectedHeadSHA) }
        if let expectedContentSHA256 { try validateSHA64(expectedContentSHA256) }
        if let summary {
            guard DerbyWireValidation.bounded(summary, min: 1, max: 8_192) else { throw DerbyTransportError.malformedResponse }
        }
    }
}

public struct DerbyApprovalExecutionResultView: Codable, Equatable, Sendable {
    public let approval: DerbyApprovalView
    public let sourceEditResult: DerbySourceEditResultView?
    public let gitCommitSHA: String?
    public let stagedPaths: [String]?
    public let unstagedPaths: [String]?

    enum CodingKeys: String, CodingKey {
        case approval
        case sourceEditResult = "source_edit_result"
        case gitCommitSHA = "git_commit_sha"
        case stagedPaths = "staged_paths"
        case unstagedPaths = "unstaged_paths"
    }

    public init(approval: DerbyApprovalView, sourceEditResult: DerbySourceEditResultView? = nil, gitCommitSHA: String? = nil, stagedPaths: [String]? = nil, unstagedPaths: [String]? = nil) {
        self.approval = approval
        self.sourceEditResult = sourceEditResult
        self.gitCommitSHA = gitCommitSHA
        self.stagedPaths = stagedPaths
        self.unstagedPaths = unstagedPaths
    }

    public init(from decoder: Decoder) throws {
        let fields = try decodeWorkObject(
            from: decoder,
            required: ["approval"],
            optional: ["source_edit_result", "git_commit_sha", "staged_paths", "unstaged_paths"]
        )

        approval = try decodeWorkRequiredField(fields, "approval")
        sourceEditResult = try decodeWorkOptionalField(fields, "source_edit_result")
        gitCommitSHA = try decodeWorkOptionalField(fields, "git_commit_sha")
        stagedPaths = try decodeWorkOptionalStringArray(fields, "staged_paths")
        unstagedPaths = try decodeWorkOptionalStringArray(fields, "unstaged_paths")

        if let gitCommitSHA {
            try validateSHA40(gitCommitSHA)
        }
        if let paths = stagedPaths {
            for path in paths {
                try validatePath(path)
            }
        }
        if let paths = unstagedPaths {
            for path in paths {
                try validatePath(path)
            }
        }
        guard hasOperationSpecificResult else { throw DerbyTransportError.malformedResponse }
    }

    public var hasOperationSpecificResult: Bool {
        switch approval.operationKind {
        case .sourceEdit:
            return sourceEditResult != nil && gitCommitSHA == nil && stagedPaths == nil && unstagedPaths == nil
        case .gitStage:
            return sourceEditResult == nil && gitCommitSHA == nil && stagedPaths != nil && unstagedPaths == nil
        case .gitUnstage:
            return sourceEditResult == nil && gitCommitSHA == nil && stagedPaths == nil && unstagedPaths != nil
        case .gitCommit:
            return sourceEditResult == nil && gitCommitSHA != nil && stagedPaths == nil && unstagedPaths == nil
        }
    }
}
