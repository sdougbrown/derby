import Foundation

enum ValidationError: Error, Equatable, CustomStringConvertible {
    case issue(field: String, code: String, message: String)

    var description: String {
        switch self {
        case let .issue(field, code, message):
            return "\(field): \(code) (\(message))"
        }
    }

    var code: String {
        switch self {
        case let .issue(_, code, _):
            return code
        }
    }
}

protocol Validatable {
    func validate() throws
}

enum Validators {
    private static let idValuePattern = "^[a-z0-9]{16,32}$"
    private static let timestampPattern = "^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}Z$"
    private static let loopbackURLPattern = "^http://127\\.0\\.0\\.1:\\d{2,5}$"
    private static let hex40Pattern = "^[0-9a-f]{40}$"
    private static let hex64Pattern = "^[0-9a-f]{64}$"
    private static let reasoningPattern = "^[a-z][a-z0-9-]*$"
    private static let filenamePattern = "^[A-Za-z0-9._-]+$"
    private static let mediaTypePattern = "^[a-z0-9.+-]+/[a-z0-9.+-]+$"
    private static let noncePattern = "^nonce_[A-Za-z0-9._:-]{16,128}$"
    private static let projectIDPattern = "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$"
    private static let absolutePathPattern = "^(?:/|[A-Za-z]:[\\\\/]).+"
    private static let isoFormatter: ISO8601DateFormatter = {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime]
        formatter.timeZone = TimeZone(secondsFromGMT: 0)
        return formatter
    }()

    static func validateSchemaVersion(field: String, actual: String, expected: String) throws {
        guard actual == expected else {
            throw ValidationError.issue(field: field, code: "unsupported_schema_version", message: "got \(actual) want \(expected)")
        }
    }

    static func validatePrefixedID(field: String, value: String, prefix: String) throws {
        let expectedPrefix = "\(prefix)_"
        guard value.hasPrefix(expectedPrefix) else {
            throw ValidationError.issue(field: field, code: "invalid_identifier", message: value)
        }
        guard value.dropFirst(expectedPrefix.count).range(of: idValuePattern, options: .regularExpression) != nil else {
            throw ValidationError.issue(field: field, code: "invalid_identifier", message: value)
        }
    }

    static func validateTimestamp(field: String, value: String) throws {
        guard value.range(of: timestampPattern, options: .regularExpression) != nil,
              isoFormatter.date(from: value) != nil else {
            throw ValidationError.issue(field: field, code: "invalid_timestamp", message: value)
        }
    }

    static func validateOptionalTimestamp(field: String, value: String?) throws {
        guard let value else { return }
        try validateTimestamp(field: field, value: value)
    }

    static func validatePositiveInt(field: String, value: Int) throws {
        guard value > 0 else {
            throw ValidationError.issue(field: field, code: "invalid_value", message: "must be positive")
        }
    }

    static func validateNonNegativeInt64(field: String, value: Int64) throws {
        guard value >= 0 else {
            throw ValidationError.issue(field: field, code: "invalid_value", message: "must be non-negative")
        }
    }

    static func validateHex40(field: String, value: String?) throws {
        guard let value else { return }
        guard value.range(of: hex40Pattern, options: .regularExpression) != nil else {
            throw ValidationError.issue(field: field, code: "invalid_hash", message: value)
        }
    }

    static func validateHex64(field: String, value: String?) throws {
        guard let value else { return }
        guard value.range(of: hex64Pattern, options: .regularExpression) != nil else {
            throw ValidationError.issue(field: field, code: "invalid_hash", message: value)
        }
    }

    static func validateReasoningLevel(field: String, value: String?) throws {
        guard let value else { return }
        guard ["minimal", "standard", "deep"].contains(value) else {
            throw ValidationError.issue(field: field, code: "invalid_enum", message: value)
        }
    }

    static func validateProjectID(field: String, value: String) throws {
        guard value.range(of: projectIDPattern, options: .regularExpression) != nil else {
            throw ValidationError.issue(field: field, code: "invalid_identifier", message: value)
        }
    }

    static func validateLoopbackURL(field: String, value: String) throws {
        guard value.range(of: loopbackURLPattern, options: .regularExpression) != nil else {
            throw ValidationError.issue(field: field, code: "invalid_value", message: value)
        }
    }

    static func validateAbsolutePath(field: String, value: String) throws {
        guard value.range(of: absolutePathPattern, options: .regularExpression) != nil,
              !value.contains("\0") else {
            throw ValidationError.issue(field: field, code: "invalid_value", message: value)
        }
        let normalized = value.replacingOccurrences(of: "\\", with: "/")
        var remainder = normalized
        if remainder.hasPrefix("/") {
            remainder.removeFirst()
        } else if remainder.count >= 3, remainder[remainder.index(remainder.startIndex, offsetBy: 1)] == ":" {
            remainder = String(remainder.dropFirst(3))
        }
        let segments = remainder.components(separatedBy: "/")
        guard !normalized.hasSuffix("/"), !segments.contains(where: { $0.isEmpty || $0 == "." || $0 == ".." }) else {
            throw ValidationError.issue(field: field, code: "invalid_value", message: "path must be lexically canonical")
        }
    }

    static func validateRelativePath(field: String, value: String) throws {
        guard !value.isEmpty,
              value.utf8.count <= 4096,
              !value.hasPrefix("/"),
              !value.contains("\\"),
              !value.contains("\0") else {
            throw ValidationError.issue(field: field, code: "path_not_allowed", message: value)
        }
        let forbidden: Set<String> = [
            ".", "..", ".git", "node_modules", "dist", "build", "vendor", "Pods", "DerivedData",
            ".build", ".gradle", ".ssh", ".aws", ".env", ".npmrc", ".pypirc", ".netrc",
        ]
        for segment in value.components(separatedBy: "/") {
            guard !segment.isEmpty, !forbidden.contains(segment), !segment.hasPrefix(".env.") else {
                throw ValidationError.issue(field: field, code: "path_not_allowed", message: value)
            }
        }
    }

    static func validateNonce(field: String, value: String) throws {
        guard value.range(of: noncePattern, options: .regularExpression) != nil else {
            throw ValidationError.issue(field: field, code: "invalid_identifier", message: value)
        }
    }

    static func validateFilename(field: String, value: String) throws {
        guard value.range(of: filenamePattern, options: .regularExpression) != nil else {
            throw ValidationError.issue(field: field, code: "invalid_value", message: value)
        }
    }

    static func validateMediaType(field: String, value: String) throws {
        guard value.range(of: mediaTypePattern, options: .regularExpression) != nil else {
            throw ValidationError.issue(field: field, code: "invalid_value", message: value)
        }
    }

    static func validatePermissionMode(field: String, value: String) throws {
        guard ["read_only", "approval_required"].contains(value) else {
            throw ValidationError.issue(field: field, code: "invalid_enum", message: value)
        }
    }

    static func validateOperation(field: String, value: String) throws {
        let normalized = value.replacingOccurrences(of: ".", with: "-")
        guard normalized.range(of: reasoningPattern, options: .regularExpression) != nil else {
            throw ValidationError.issue(field: field, code: "invalid_value", message: value)
        }
    }
}

struct StoreHeader: Decodable, Equatable {
    let schemaVersion: String
    let deploymentID: String
    let activationEpoch: Int
    let updatedAt: String

    enum CodingKeys: String, CodingKey {
        case schemaVersion = "schema_version"
        case deploymentID = "deployment_id"
        case activationEpoch = "activation_epoch"
        case updatedAt = "updated_at"
    }

    func validate(expectedSchema: String) throws {
        try Validators.validateSchemaVersion(field: "schema_version", actual: schemaVersion, expected: expectedSchema)
        try Validators.validatePrefixedID(field: "deployment_id", value: deploymentID, prefix: "dep")
        try Validators.validatePositiveInt(field: "activation_epoch", value: activationEpoch)
        try Validators.validateTimestamp(field: "updated_at", value: updatedAt)
    }
}
