import Foundation

public struct DerbyGeneratedUI: Sendable, Equatable {
    public let schemaVersion: String
    public let root: DerbyGeneratedUINode
    public let raw: DerbyJSONValue

    public init(value: DerbyJSONValue) throws {
        guard DerbyWireValidation.noForbiddenReasoning(value) else {
            throw DerbyTransportError.malformedResponse
        }
        guard let serialized = try? value.encoded(), serialized.count <= Self.maxSerializedBytes else {
            throw DerbyTransportError.malformedResponse
        }
        guard let fields = value.object,
              Set(fields.keys) == ["schema_version", "root"],
              let schemaVersion = fields["schema_version"]?.string else {
            throw DerbyTransportError.malformedResponse
        }
        do {
            try Validators.validateSchemaVersion(field: "schema_version", actual: schemaVersion, expected: Self.schemaVersion)
        } catch {
            throw DerbyTransportError.malformedResponse
        }
        guard let rootValue = fields["root"] else { throw DerbyTransportError.malformedResponse }

        var nodeCount = 0
        let rootNode = try Self.parseNode(rootValue, depth: 1, nodeCount: &nodeCount)

        self.schemaVersion = schemaVersion
        self.root = rootNode
        self.raw = value
    }

    public static func validate(_ value: DerbyJSONValue) throws {
        _ = try Self(value: value)
    }

    public var containsActionRequest: Bool {
        Self.containsActionRequest(in: root)
    }

    public func actionContextsAreBound(toJobID jobID: String, messageID: String) -> Bool {
        Self.actionContextsAreBound(in: root, jobID: jobID, messageID: messageID)
    }

    public static func == (lhs: Self, rhs: Self) -> Bool {
        lhs.raw == rhs.raw
    }

    private static let schemaVersion = "derby.ui-blocks.v1"
    private static let maxSerializedBytes = 65_536
    private static let maxDepth = 8
    private static let maxNodes = 100
    private static let maxTextBytes = 8_192

    private static func parseNode(_ value: DerbyJSONValue, depth: Int, nodeCount: inout Int) throws -> DerbyGeneratedUINode {
        guard depth <= maxDepth else { throw DerbyTransportError.malformedResponse }
        guard let fields = value.object else {
            throw DerbyTransportError.malformedResponse
        }
        nodeCount += 1
        guard nodeCount <= maxNodes else {
            throw DerbyTransportError.malformedResponse
        }

        guard let kindValue = fields["kind"]?.string,
              let kind = DerbyGeneratedUINodeKind(rawValue: kindValue) else {
            throw DerbyTransportError.malformedResponse
        }

        switch kind {
        case .text:
            try Self.verifyKeys(fields, required: ["kind", "text"], allowed: ["kind", "text", "tone"])
            let text = try Self.requiredString(fields["text"], field: "text", minCharacters: 1, maxBytes: maxTextBytes)
            let tone = try Self.optionalEnum(fields["tone"], allowed: Self.textToneValues, into: DerbyGeneratedUINodeTone.self, field: "tone")
            return DerbyGeneratedUINode(
                kind: .text,
                raw: value,
                text: text,
                tone: tone
            )
        case .heading:
            try Self.verifyKeys(fields, required: ["kind", "level", "text"], allowed: ["kind", "level", "text"])
            let text = try Self.requiredString(fields["text"], field: "text", minCharacters: 1, maxBytes: maxTextBytes)
            let levelValue = try Self.requiredNumber(fields["level"], field: "level")
            guard let level = Int(exactly: levelValue), (1 ... 6).contains(level) else {
                throw DerbyTransportError.malformedResponse
            }
            return DerbyGeneratedUINode(
                kind: .heading,
                raw: value,
                text: text,
                level: level
            )
        case .keyValue:
            try Self.verifyKeys(fields, required: ["kind", "entries"], allowed: ["kind", "entries"])
            let entries = try Self.parseKeyValueEntries(Self.requiredArray(fields["entries"], field: "entries", minItems: 1, maxItems: 50), field: "entries")
            return DerbyGeneratedUINode(kind: .keyValue, raw: value, keyValueEntries: entries)
        case .progress:
            try Self.verifyKeys(fields, required: ["kind", "value"], allowed: ["kind", "label", "value", "detail"])
            let progressValue = try Self.requiredNumber(fields["value"], field: "value")
            guard progressValue.isFinite, (0.0 ... 1.0).contains(progressValue) else {
                throw DerbyTransportError.malformedResponse
            }
            let label = try Self.optionalString(fields["label"], field: "label", maxBytes: maxTextBytes)
            let detail = try Self.optionalString(fields["detail"], field: "detail", maxBytes: maxTextBytes)
            return DerbyGeneratedUINode(
                kind: .progress,
                raw: value,
                value: progressValue,
                label: label,
                detail: detail
            )
        case .choices:
            try Self.verifyKeys(fields, required: ["kind", "options"], allowed: ["kind", "label", "options"])
            let label = try Self.optionalString(fields["label"], field: "label", maxBytes: maxTextBytes)
            let options = try Self.parseChoiceOptions(
                Self.requiredArray(fields["options"], field: "options", minItems: 1, maxItems: 20),
                field: "options"
            )
            return DerbyGeneratedUINode(
                kind: .choices,
                raw: value,
                label: label,
                options: options
            )
        case .actionRequest:
            try Self.verifyKeys(fields, required: ["kind", "title", "request"], allowed: ["kind", "title", "description", "confirm_label", "request"])
            let title = try Self.requiredString(fields["title"], field: "title", minCharacters: 1, maxBytes: maxTextBytes)
            let description = try Self.optionalString(fields["description"], field: "description", maxBytes: maxTextBytes)
            let confirmLabel = try Self.optionalString(fields["confirm_label"], field: "confirm_label", maxBytes: maxTextBytes)
            let request = try Self.parseActionRequest(fields["request"], field: "request")
            return DerbyGeneratedUINode(
                kind: .actionRequest,
                raw: value,
                title: title,
                description: description,
                confirmLabel: confirmLabel,
                request: request
            )
        case .imageRef, .audioRef, .videoRef:
            try Self.verifyKeys(
                fields,
                required: ["kind", "media_id", "alt_text"],
                allowed: ["kind", "media_id", "alt_text", "caption"]
            )
            let mediaID = try Self.requiredString(fields["media_id"], field: "media_id", minCharacters: 1, maxBytes: 64)
            guard mediaID.range(of: "^(?:med|art)_[a-z0-9]{16,32}$", options: .regularExpression) != nil else {
                throw DerbyTransportError.malformedResponse
            }
            let altText = try Self.requiredString(fields["alt_text"], field: "alt_text", minCharacters: 1, maxBytes: maxTextBytes)
            let caption = try Self.optionalString(fields["caption"], field: "caption", maxBytes: maxTextBytes)
            return DerbyGeneratedUINode(
                kind: kind,
                raw: value,
                mediaID: mediaID,
                altText: altText,
                caption: caption
            )
        case .verticalStack, .horizontalStack:
            try Self.verifyKeys(fields, required: ["kind", "children"], allowed: ["kind", "gap", "children"])
            let childrenMaximum = kind == .verticalStack ? 50 : 10
            let childValues = try Self.requiredArray(fields["children"], field: "children", minItems: 1, maxItems: childrenMaximum)
            let gap = try Self.optionalEnum(fields["gap"], allowed: Self.gapValues, into: DerbyGeneratedUINodeGap.self, field: "gap")
            let children = try childValues.map { try Self.parseNode($0, depth: depth + 1, nodeCount: &nodeCount) }
            return DerbyGeneratedUINode(
                kind: kind,
                raw: value,
                children: children,
                gap: gap
            )
        case .toggleDisplay:
            try Self.verifyKeys(fields, required: ["kind", "label", "child"], allowed: ["kind", "label", "default_open", "child"])
            let label = try Self.requiredString(fields["label"], field: "label", minCharacters: 1, maxBytes: maxTextBytes)
            guard fields["default_open"]?.bool != nil || fields["default_open"] == nil else {
                throw DerbyTransportError.malformedResponse
            }
            let defaultOpen = fields["default_open"]?.bool
            let child = try Self.parseNode(fields["child"] ?? .null, depth: depth + 1, nodeCount: &nodeCount)
            return DerbyGeneratedUINode(
                kind: .toggleDisplay,
                raw: value,
                label: label,
                child: child,
                defaultOpen: defaultOpen
            )
        case .gauge:
            try Self.verifyKeys(fields, required: ["kind", "value", "min", "max"], allowed: ["kind", "label", "value", "min", "max", "format"])
            let gaugeValue = try Self.requiredNumber(fields["value"], field: "value")
            let min = try Self.requiredNumber(fields["min"], field: "min")
            let max = try Self.requiredNumber(fields["max"], field: "max")
            guard gaugeValue.isFinite, min.isFinite, max.isFinite, min <= max, (min ... max).contains(gaugeValue) else {
                throw DerbyTransportError.malformedResponse
            }
            let label = try Self.optionalString(fields["label"], field: "label", maxBytes: maxTextBytes)
            let format = try Self.optionalEnum(fields["format"], allowed: Self.gaugeFormatValues, into: DerbyGeneratedUIGaugeFormat.self, field: "format")
            return DerbyGeneratedUINode(
                kind: .gauge,
                raw: value,
                value: gaugeValue,
                minimum: min,
                maximum: max,
                label: label,
                gaugeFormat: format
            )
        case .divider:
            try Self.verifyKeys(fields, required: ["kind"], allowed: ["kind"])
            return DerbyGeneratedUINode(kind: .divider, raw: value)
        case .spacer:
            try Self.verifyKeys(fields, required: ["kind"], allowed: ["kind", "size"])
            let size = try Self.optionalEnum(fields["size"], allowed: Self.spacerValues, into: DerbyGeneratedUISpacerSize.self, field: "size")
            return DerbyGeneratedUINode(kind: .spacer, raw: value, spacerSize: size)
        }
    }

    private static func parseActionRequest(_ value: DerbyJSONValue?, field: String) throws -> DerbyGeneratedUIActionRequest {
        let fields = try requiredObject(value, field: field)
        guard let operationValue = fields["operation_kind"]?.string,
              let operationKind = DerbyApprovalOperationKind(rawValue: operationValue) else {
            throw DerbyTransportError.malformedResponse
        }

        guard Set(fields.keys).count >= 1 else { throw DerbyTransportError.malformedResponse }
        do {
            try Validators.validateProjectID(field: "project_id", value: try Self.requiredString(fields["project_id"], field: "project_id"))
        } catch {
            throw DerbyTransportError.malformedResponse
        }
        let projectID = try Self.requiredString(fields["project_id"], field: "project_id")
        let context = try Self.parseApprovalContext(fields["context"], field: "context")

        switch operationKind {
        case .sourceEdit:
            try Self.verifyKeys(
                fields,
                required: ["operation_kind", "project_id", "path", "original_sha256", "new_text", "context"],
                allowed: ["operation_kind", "project_id", "path", "original_sha256", "new_text", "context"]
            )
            let path = try Self.requiredString(fields["path"], field: "path", maxBytes: 4_096)
            do {
                try Validators.validateRelativePath(field: "path", value: path)
            } catch {
                throw DerbyTransportError.malformedResponse
            }
            let originalSHA256 = try Self.requiredString(fields["original_sha256"], field: "original_sha256", maxBytes: 64)
            do {
                try Validators.validateHex64(field: "original_sha256", value: originalSHA256)
            } catch {
                throw DerbyTransportError.malformedResponse
            }
            let newText = try Self.requiredString(fields["new_text"], field: "new_text", maxBytes: maxTextBytes)
            guard !newText.contains("\u{0000}") else {
                throw DerbyTransportError.malformedResponse
            }
            return DerbyGeneratedUIActionRequest(
                operationKind: operationKind,
                projectID: projectID,
                context: context,
                path: path,
                originalSHA256: originalSHA256,
                newText: newText,
                raw: .object(fields)
            )
        case .gitStage, .gitUnstage:
            try Self.verifyKeys(
                fields,
                required: ["operation_kind", "project_id", "paths", "expected_head_sha", "context"],
                allowed: ["operation_kind", "project_id", "paths", "expected_head_sha", "context"]
            )
            let paths = try Self.parsePaths(Self.requiredArray(fields["paths"], field: "paths", minItems: 1, maxItems: 100))
            let expectedHeadSHA = try Self.requiredString(fields["expected_head_sha"], field: "expected_head_sha", maxBytes: 40)
            do {
                try Validators.validateHex40(field: "expected_head_sha", value: expectedHeadSHA)
            } catch {
                throw DerbyTransportError.malformedResponse
            }
            return DerbyGeneratedUIActionRequest(
                operationKind: operationKind,
                projectID: projectID,
                context: context,
                paths: paths,
                expectedHeadSHA: expectedHeadSHA,
                raw: .object(fields)
            )
        case .gitCommit:
            try Self.verifyKeys(
                fields,
                required: ["operation_kind", "project_id", "expected_head_sha", "message", "context"],
                allowed: ["operation_kind", "project_id", "expected_head_sha", "message", "context"]
            )
            let expectedHeadSHA = try Self.requiredString(fields["expected_head_sha"], field: "expected_head_sha", maxBytes: 40)
            do {
                try Validators.validateHex40(field: "expected_head_sha", value: expectedHeadSHA)
            } catch {
                throw DerbyTransportError.malformedResponse
            }
            let message = try Self.requiredString(fields["message"], field: "message", minCharacters: 1, maxBytes: 4_096)
            if message.contains("\u{0000}") {
                throw DerbyTransportError.malformedResponse
            }
            return DerbyGeneratedUIActionRequest(
                operationKind: operationKind,
                projectID: projectID,
                context: context,
                paths: nil,
                expectedHeadSHA: expectedHeadSHA,
                message: message,
                raw: .object(fields)
            )
        }
    }

    private static func parseApprovalContext(_ value: DerbyJSONValue?, field: String) throws -> DerbyGeneratedUIApprovalContext {
        let fields = try requiredObject(value, field: field)

        let sourceString = try requiredString(fields["request_source"], field: "request_source")
        guard let requestSource = DerbyApprovalRequestSource(rawValue: sourceString) else {
            throw DerbyTransportError.malformedResponse
        }
        switch requestSource {
        case .owner:
            throw DerbyTransportError.malformedResponse
        case .job:
            try Self.verifyKeys(fields, required: ["request_source", "job_id"], allowed: ["request_source", "job_id", "message_id"])
            let jobID = try Self.requiredString(fields["job_id"], field: "job_id")
            do {
                try Validators.validatePrefixedID(field: "job_id", value: jobID, prefix: "job")
            } catch {
                throw DerbyTransportError.malformedResponse
            }
            let messageID = try Self.optionalString(fields["message_id"], field: "message_id", maxBytes: 128)
            if let messageID {
                do {
                    try Validators.validatePrefixedID(field: "message_id", value: messageID, prefix: "msg")
                } catch {
                    throw DerbyTransportError.malformedResponse
                }
            }
            return DerbyGeneratedUIApprovalContext(requestSource: requestSource, jobID: jobID, messageID: messageID, raw: .object(fields))
        case .generatedUI:
            try Self.verifyKeys(fields, required: ["request_source", "job_id", "message_id"], allowed: ["request_source", "job_id", "message_id"])
            let jobID = try Self.requiredString(fields["job_id"], field: "job_id")
            let messageID = try Self.requiredString(fields["message_id"], field: "message_id")
            do {
                try Validators.validatePrefixedID(field: "job_id", value: jobID, prefix: "job")
                try Validators.validatePrefixedID(field: "message_id", value: messageID, prefix: "msg")
            } catch {
                throw DerbyTransportError.malformedResponse
            }
            return DerbyGeneratedUIApprovalContext(requestSource: requestSource, jobID: jobID, messageID: messageID, raw: .object(fields))
        }
    }

    private static func parseKeyValueEntries(_ values: [DerbyJSONValue], field: String) throws -> [DerbyGeneratedUIKeyValueEntry] {
        guard !values.isEmpty else { throw DerbyTransportError.malformedResponse }
        return try values.map { value in
            let fields = try requiredObject(value, field: field)
            try Self.verifyKeys(fields, required: ["key", "value"], allowed: ["key", "value", "emphasis"])
            let key = try Self.requiredString(fields["key"], field: "key", minCharacters: 1, maxBytes: maxTextBytes)
            let value = try Self.requiredString(fields["value"], field: "value", maxBytes: maxTextBytes)
            let emphasis = try Self.optionalEnum(fields["emphasis"], allowed: Self.emphasisValues, into: DerbyGeneratedUIKeyValueEmphasis.self, field: "emphasis")
            return DerbyGeneratedUIKeyValueEntry(key: key, value: value, emphasis: emphasis, raw: .object(fields))
        }
    }

    private static func parseChoiceOptions(_ values: [DerbyJSONValue], field: String) throws -> [DerbyGeneratedUIChoiceOption] {
        return try values.map { value in
            let fields = try requiredObject(value, field: field)
            try Self.verifyKeys(fields, required: ["id", "label"], allowed: ["id", "label", "description", "selected"])
            let id = try Self.requiredString(fields["id"], field: "id", minCharacters: 1, maxBytes: 128)
            guard id.range(of: "^[A-Za-z0-9._:-]{1,128}$", options: .regularExpression) != nil else {
                throw DerbyTransportError.malformedResponse
            }
            let label = try Self.requiredString(fields["label"], field: "label", minCharacters: 1, maxBytes: maxTextBytes)
            let description = try Self.optionalString(fields["description"], field: "description", maxBytes: maxTextBytes)
            guard fields["selected"]?.bool != nil || fields["selected"] == nil else { throw DerbyTransportError.malformedResponse }
            let selected = fields["selected"]?.bool
            return DerbyGeneratedUIChoiceOption(
                id: id,
                label: label,
                description: description,
                selected: selected,
                raw: .object(fields)
            )
        }
    }

    private static func parsePaths(_ values: [DerbyJSONValue]) throws -> [String] {
        var seen = Set<String>()
        let paths = try values.map { item in
            let path = try Self.requiredString(item, field: "paths", maxBytes: 4_096)
            do {
                try Validators.validateRelativePath(field: "paths", value: path)
            } catch {
                throw DerbyTransportError.malformedResponse
            }
            return path
        }
        for path in paths where !seen.insert(path).inserted {
            throw DerbyTransportError.malformedResponse
        }
        return paths
    }

    private static func containsActionRequest(in node: DerbyGeneratedUINode) -> Bool {
        node.request != nil
            || node.child.map(containsActionRequest(in:)) == true
            || node.children.contains(where: containsActionRequest(in:))
    }

    private static func actionContextsAreBound(in node: DerbyGeneratedUINode, jobID: String, messageID: String) -> Bool {
        if let request = node.request {
            guard request.context.jobID == jobID else { return false }
            switch request.context.requestSource {
            case .owner:
                return false
            case .job:
                if let requestMessageID = request.context.messageID, requestMessageID != messageID { return false }
            case .generatedUI:
                guard request.context.messageID == messageID else { return false }
            }
        }
        if let child = node.child,
           !actionContextsAreBound(in: child, jobID: jobID, messageID: messageID) {
            return false
        }
        return node.children.allSatisfy { actionContextsAreBound(in: $0, jobID: jobID, messageID: messageID) }
    }

    private static func verifyKeys(_ fields: [String: DerbyJSONValue], required: Set<String>, allowed: Set<String>) throws {
        guard required.isSubset(of: Set(fields.keys)), Set(fields.keys).isSubset(of: allowed) else {
            throw DerbyTransportError.malformedResponse
        }
    }

    private static func requiredObject(_ value: DerbyJSONValue?, field _: String) throws -> [String: DerbyJSONValue] {
        guard let value,
              let fields = value.object else {
            throw DerbyTransportError.malformedResponse
        }
        return fields
    }

    private static func requiredArray(_ value: DerbyJSONValue?, field _: String, minItems: Int? = nil, maxItems: Int? = nil) throws -> [DerbyJSONValue] {
        guard let values = value?.array else {
            throw DerbyTransportError.malformedResponse
        }
        if let minItems, values.count < minItems { throw DerbyTransportError.malformedResponse }
        if let maxItems, values.count > maxItems { throw DerbyTransportError.malformedResponse }
        return values
    }

    private static func requiredString(_ value: DerbyJSONValue?, field: String, minCharacters: Int = 0, maxBytes: Int = Int.max) throws -> String {
        guard let text = value?.string,
              text.count >= minCharacters,
              text.utf8.count <= maxBytes else {
            throw DerbyTransportError.malformedResponse
        }
        return text
    }

    private static func optionalString(_ value: DerbyJSONValue?, field: String, maxBytes: Int) throws -> String? {
        guard let value else { return nil }
        guard let text = value.string,
              text.utf8.count <= maxBytes else {
            throw DerbyTransportError.malformedResponse
        }
        _ = field
        return text
    }

    private static func requiredNumber(_ value: DerbyJSONValue?, field: String) throws -> Double {
        guard let value,
              let number = value.number,
              number.isFinite else {
            throw DerbyTransportError.malformedResponse
        }
        _ = field
        return number
    }

    private static func optionalEnum<T: RawRepresentable>(_ value: DerbyJSONValue?, allowed: Set<String>, into _: T.Type, field: String) throws -> T?
        where T.RawValue == String {
            guard let value else { return nil }
            guard let text = value.string, let parsed = T(rawValue: text), allowed.contains(text) else {
                throw DerbyTransportError.malformedResponse
            }
            _ = field
            return parsed
        }

    private static let textToneValues: Set<String> = ["default", "success", "warning", "danger", "muted"]
    private static let gapValues: Set<String> = ["none", "xs", "sm", "md", "lg"]
    private static let gaugeFormatValues: Set<String> = ["number", "percent"]
    private static let spacerValues: Set<String> = ["xs", "sm", "md", "lg"]
    private static let emphasisValues: Set<String> = ["normal", "strong", "muted"]
}

public enum DerbyGeneratedUINodeKind: String, Equatable, Sendable {
    case text
    case heading
    case keyValue = "key_value"
    case progress
    case choices
    case actionRequest = "action_request"
    case imageRef = "image_ref"
    case audioRef = "audio_ref"
    case videoRef = "video_ref"
    case verticalStack = "vertical_stack"
    case horizontalStack = "horizontal_stack"
    case toggleDisplay = "toggle_display"
    case gauge
    case divider
    case spacer
}

public enum DerbyGeneratedUINodeTone: String, Equatable, Sendable {
    case `default`
    case success
    case warning
    case danger
    case muted
}

public enum DerbyGeneratedUINodeGap: String, Equatable, Sendable {
    case none
    case xs
    case sm
    case md
    case lg
}

public enum DerbyGeneratedUISpacerSize: String, Equatable, Sendable {
    case xs
    case sm
    case md
    case lg
}

public enum DerbyGeneratedUIGaugeFormat: String, Equatable, Sendable {
    case number
    case percent
}

public enum DerbyGeneratedUIKeyValueEmphasis: String, Equatable, Sendable {
    case normal
    case strong
    case muted
}

public final class DerbyGeneratedUINode: Sendable {
    public let kind: DerbyGeneratedUINodeKind
    public let raw: DerbyJSONValue
    public let text: String?
    public let level: Int?
    public let tone: DerbyGeneratedUINodeTone?
    public let keyValueEntries: [DerbyGeneratedUIKeyValueEntry]
    public let value: Double?
    public let minimum: Double?
    public let maximum: Double?
    public let label: String?
    public let detail: String?
    public let options: [DerbyGeneratedUIChoiceOption]
    public let title: String?
    public let description: String?
    public let confirmLabel: String?
    public let request: DerbyGeneratedUIActionRequest?
    public let mediaID: String?
    public let altText: String?
    public let caption: String?
    public let children: [DerbyGeneratedUINode]
    public let child: DerbyGeneratedUINode?
    public let gap: DerbyGeneratedUINodeGap?
    public let defaultOpen: Bool?
    public let gaugeFormat: DerbyGeneratedUIGaugeFormat?
    public let spacerSize: DerbyGeneratedUISpacerSize?

    public var object: [String: DerbyJSONValue] {
        raw.object ?? [:]
    }

    public init(
        kind: DerbyGeneratedUINodeKind,
        raw: DerbyJSONValue,
        text: String? = nil,
        level: Int? = nil,
        tone: DerbyGeneratedUINodeTone? = nil,
        keyValueEntries: [DerbyGeneratedUIKeyValueEntry] = [],
        value: Double? = nil,
        minimum: Double? = nil,
        maximum: Double? = nil,
        label: String? = nil,
        detail: String? = nil,
        options: [DerbyGeneratedUIChoiceOption] = [],
        title: String? = nil,
        description: String? = nil,
        confirmLabel: String? = nil,
        request: DerbyGeneratedUIActionRequest? = nil,
        mediaID: String? = nil,
        altText: String? = nil,
        caption: String? = nil,
        children: [DerbyGeneratedUINode] = [],
        child: DerbyGeneratedUINode? = nil,
        gap: DerbyGeneratedUINodeGap? = nil,
        defaultOpen: Bool? = nil,
        gaugeFormat: DerbyGeneratedUIGaugeFormat? = nil,
        spacerSize: DerbyGeneratedUISpacerSize? = nil
    ) {
        self.kind = kind
        self.raw = raw
        self.text = text
        self.level = level
        self.tone = tone
        self.keyValueEntries = keyValueEntries
        self.value = value
        self.minimum = minimum
        self.maximum = maximum
        self.label = label
        self.detail = detail
        self.options = options
        self.title = title
        self.description = description
        self.confirmLabel = confirmLabel
        self.request = request
        self.mediaID = mediaID
        self.altText = altText
        self.caption = caption
        self.children = children
        self.child = child
        self.gap = gap
        self.defaultOpen = defaultOpen
        self.gaugeFormat = gaugeFormat
        self.spacerSize = spacerSize
    }
}

public struct DerbyGeneratedUIKeyValueEntry: Equatable, Sendable {
    public let key: String
    public let value: String
    public let emphasis: DerbyGeneratedUIKeyValueEmphasis?
    public let raw: DerbyJSONValue

    public init(key: String, value: String, emphasis: DerbyGeneratedUIKeyValueEmphasis?, raw: DerbyJSONValue) {
        self.key = key
        self.value = value
        self.emphasis = emphasis
        self.raw = raw
    }
}

public struct DerbyGeneratedUIChoiceOption: Equatable, Sendable {
    public let id: String
    public let label: String
    public let description: String?
    public let selected: Bool?
    public let raw: DerbyJSONValue

    public init(id: String, label: String, description: String?, selected: Bool?, raw: DerbyJSONValue) {
        self.id = id
        self.label = label
        self.description = description
        self.selected = selected
        self.raw = raw
    }
}

public struct DerbyGeneratedUIApprovalContext: Equatable, Sendable {
    public let requestSource: DerbyApprovalRequestSource
    public let jobID: String
    public let messageID: String?
    public let raw: DerbyJSONValue

    public init(requestSource: DerbyApprovalRequestSource, jobID: String, messageID: String?, raw: DerbyJSONValue) {
        self.requestSource = requestSource
        self.jobID = jobID
        self.messageID = messageID
        self.raw = raw
    }
}

public struct DerbyGeneratedUIActionRequest: Equatable, Sendable {
    public let operationKind: DerbyApprovalOperationKind
    public let projectID: String
    public let context: DerbyGeneratedUIApprovalContext
    public let path: String?
    public let originalSHA256: String?
    public let newText: String?
    public let paths: [String]?
    public let expectedHeadSHA: String?
    public let message: String?
    public let raw: DerbyJSONValue

    public init(
        operationKind: DerbyApprovalOperationKind,
        projectID: String,
        context: DerbyGeneratedUIApprovalContext,
        path: String? = nil,
        originalSHA256: String? = nil,
        newText: String? = nil,
        paths: [String]? = nil,
        expectedHeadSHA: String? = nil,
        message: String? = nil,
        raw: DerbyJSONValue
    ) {
        self.operationKind = operationKind
        self.projectID = projectID
        self.context = context
        self.path = path
        self.originalSHA256 = originalSHA256
        self.newText = newText
        self.paths = paths
        self.expectedHeadSHA = expectedHeadSHA
        self.message = message
        self.raw = raw
    }

    public func asApprovalRequestInput() throws -> DerbyApprovalRequestInput {
        let typedContext: DerbyApprovalContext
        switch context.requestSource {
        case .owner:
            throw DerbyTransportError.malformedResponse
        case .job:
            typedContext = .job(jobID: context.jobID, messageID: context.messageID)
        case .generatedUI:
            guard let messageID = context.messageID else { throw DerbyTransportError.malformedResponse }
            typedContext = .generatedUI(jobID: context.jobID, messageID: messageID)
        }

        let request: DerbyApprovalRequestInput
        switch operationKind {
        case .sourceEdit:
            guard let path,
                  let originalSHA256,
                  let newText else {
                throw DerbyTransportError.malformedResponse
            }
            request = .sourceEdit(projectID: projectID, path: path, originalSHA256: originalSHA256, newText: newText, context: typedContext)
        case .gitStage:
            guard let paths, let expectedHeadSHA else { throw DerbyTransportError.malformedResponse }
            request = .gitStage(projectID: projectID, paths: paths, expectedHeadSHA: expectedHeadSHA, context: typedContext)
        case .gitUnstage:
            guard let paths, let expectedHeadSHA else { throw DerbyTransportError.malformedResponse }
            request = .gitUnstage(projectID: projectID, paths: paths, expectedHeadSHA: expectedHeadSHA, context: typedContext)
        case .gitCommit:
            guard let expectedHeadSHA, let message else { throw DerbyTransportError.malformedResponse }
            request = .gitCommit(projectID: projectID, expectedHeadSHA: expectedHeadSHA, message: message, context: typedContext)
        }

        try request.validate()
        return request
    }
}
