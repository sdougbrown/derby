import CryptoKit
import Darwin
import Foundation

private func derbyLstat(_ url: URL) -> stat? {
    var info = stat()
    let result = url.path.withCString { Darwin.lstat($0, &info) }
    return result == 0 ? info : nil
}

private func derbyIsRegular(_ info: stat) -> Bool {
    info.st_mode & S_IFMT == S_IFREG
}

private func derbyIsDirectory(_ info: stat) -> Bool {
    info.st_mode & S_IFMT == S_IFDIR
}

private func derbyHasIdentity(_ lhs: stat, _ rhs: stat) -> Bool {
    lhs.st_dev == rhs.st_dev && lhs.st_ino == rhs.st_ino
}

private func derbySyncDirectory(_ url: URL) throws {
    let descriptor = url.path.withCString { Darwin.open($0, O_RDONLY) }
    guard descriptor >= 0 else { throw DerbyAttachmentTransferStoreError.malformedState }
    defer { Darwin.close(descriptor) }
    guard Darwin.fsync(descriptor) == 0 else { throw DerbyAttachmentTransferStoreError.malformedState }
}

private func derbyNormalizedUploadFilename(_ raw: String) -> String {
    guard !raw.isEmpty else { return "upload" }
    let normalized = raw.unicodeScalars.map { scalar -> Character in
        switch scalar.value {
        case 48...57, 65...90, 97...122:
            return Character(String(scalar))
        case 46, 45, 95:
            return Character(String(scalar))
        default:
            return "_"
        }
    }
    let trimmed = String(normalized).trimmingCharacters(in: CharacterSet(charactersIn: "."))
    return trimmed.isEmpty ? "upload" : trimmed
}

public enum DerbyAttachmentTransferConstants {
    public static let maxUploadBytes: Int64 = 25 * 1_048_576
    public static let maxRetryAttempts: Int = 5
    public static let maxBackoffSequence: [TimeInterval] = [1, 2, 4, 8, 16]
    public static let stateFileName = "derby-attachment-transfers.json"
}

public enum DerbyAttachmentSourceKind: Equatable, Sendable {
    case document
    case photo
    case camera
    case scanner
}

extension DerbyAttachmentSourceKind: Codable {
    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        switch try container.decode(String.self) {
        case "document", "file", "clipboard", "unknown":
            self = .document
        case "photo":
            self = .photo
        case "camera":
            self = .camera
        case "scanner":
            self = .scanner
        default:
            throw DerbyAttachmentTransferStoreError.malformedState
        }
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .document:
            try container.encode("document")
        case .photo:
            try container.encode("photo")
        case .camera:
            try container.encode("camera")
        case .scanner:
            try container.encode("scanner")
        }
    }
}

public struct DerbyAttachmentSource: Codable, Equatable, Sendable {
    public let localID: String
    public let kind: DerbyAttachmentSourceKind
    public let sourceFileURL: URL
    public let filename: String
    public let mediaType: String
    public let byteCount: Int64
    public let draftConversationID: String?

    public init(
        localID: String = UUID().uuidString.replacingOccurrences(of: "-", with: "").lowercased(),
        kind: DerbyAttachmentSourceKind,
        sourceFileURL: URL,
        filename: String,
        mediaType: String,
        byteCount: Int64,
        draftConversationID: String? = nil
    ) {
        self.localID = localID
        self.kind = kind
        self.sourceFileURL = sourceFileURL
        self.filename = filename
        self.mediaType = mediaType
        self.byteCount = byteCount
        self.draftConversationID = draftConversationID
    }
}

public struct DerbyPreparedAttachment: Codable, Equatable, Sendable {
    public let localID: String
    public let kind: DerbyAttachmentSourceKind
    public let stagedFileURL: URL
    public let filename: String
    public let mediaType: String
    public let byteCount: Int64
    public let draftConversationID: String?

    public init(
        localID: String,
        kind: DerbyAttachmentSourceKind,
        stagedFileURL: URL,
        filename: String,
        mediaType: String,
        byteCount: Int64,
        draftConversationID: String? = nil
    ) {
        self.localID = localID
        self.kind = kind
        self.stagedFileURL = stagedFileURL
        self.filename = filename
        self.mediaType = mediaType
        self.byteCount = byteCount
        self.draftConversationID = draftConversationID
    }
}

public enum DerbyAttachmentTransferState: String, Codable, Equatable, Sendable {
    case staged
    case reserving
    case reserved
    case uploading
    case claimable
    case retry_waiting
    case expired
    case failed
    case capability_unavailable
    case submitted
}

public struct DerbyAttachmentTransferRecord: Codable, Equatable, Sendable {
    public let localID: String
    public var attachment: DerbyPreparedAttachment
    public var state: DerbyAttachmentTransferState
    public var uploadID: String?
    public var serverUploadState: String?
    public var attemptCount: Int
    public var nextRetryAt: Date?
    public var uploadTaskIdentifier: Int?
    public var reserveIdempotencyKey: String?
    public var terminalFailure: String?
    public let createdAt: Date
    public var updatedAt: Date

    public init(
        localID: String,
        attachment: DerbyPreparedAttachment,
        state: DerbyAttachmentTransferState,
        uploadID: String? = nil,
        serverUploadState: String? = nil,
        attemptCount: Int = 0,
        nextRetryAt: Date? = nil,
        uploadTaskIdentifier: Int? = nil,
        reserveIdempotencyKey: String? = nil,
        terminalFailure: String? = nil,
        createdAt: Date,
        updatedAt: Date
    ) {
        self.localID = localID
        self.attachment = attachment
        self.state = state
        self.uploadID = uploadID
        self.serverUploadState = serverUploadState
        self.attemptCount = attemptCount
        self.nextRetryAt = nextRetryAt
        self.uploadTaskIdentifier = uploadTaskIdentifier
        self.reserveIdempotencyKey = reserveIdempotencyKey
        self.terminalFailure = terminalFailure
        self.createdAt = createdAt
        self.updatedAt = updatedAt
    }

    public var isTerminal: Bool {
        switch state {
        case .claimable, .staged, .reserving, .reserved, .uploading, .retry_waiting:
            return false
        case .expired, .failed, .capability_unavailable, .submitted:
            return true
        }
    }

    public var canAutoProcess: Bool {
        !isTerminal
    }

    fileprivate func reassigningDraft(to conversationID: String?, updatedAt: Date) -> Self {
        var copy = self
        copy.attachment = DerbyPreparedAttachment(
            localID: attachment.localID,
            kind: attachment.kind,
            stagedFileURL: attachment.stagedFileURL,
            filename: attachment.filename,
            mediaType: attachment.mediaType,
            byteCount: attachment.byteCount,
            draftConversationID: conversationID
        )
        copy.updatedAt = updatedAt
        return copy
    }
}

public enum DerbyAttachmentTransferStoreError: Error, Equatable {
    case malformedState
}

public protocol DerbyAttachmentStateStorage {
    func loadTransfers() throws -> [DerbyAttachmentTransferRecord]
    func saveTransfers(_ transfers: [DerbyAttachmentTransferRecord]) throws
}

public final class DerbyAttachmentTransferFileStore: DerbyAttachmentStateStorage {
    private static let schemaVersion = "derby.attachment.transfers.v1"
    private static let maxStateFileBytes = 1_048_576

    private let directoryURL: URL
    private let fileURL: URL
    private let fileManager: FileManager

    public init(directoryURL: URL, fileManager: FileManager = .default) throws {
        self.directoryURL = directoryURL.standardizedFileURL
        self.fileURL = self.directoryURL.appendingPathComponent(DerbyAttachmentTransferConstants.stateFileName, isDirectory: false)
        self.fileManager = fileManager
        try ensureDirectorySecurity()
    }

    public func loadTransfers() throws -> [DerbyAttachmentTransferRecord] {
        try ensureDirectorySecurity()
        guard fileManager.fileExists(atPath: fileURL.path) else { return [] }
        guard let initialInfo = derbyLstat(fileURL), derbyIsRegular(initialInfo),
              initialInfo.st_uid == getuid(), initialInfo.st_mode & 0o777 == 0o600,
              initialInfo.st_size >= 0, initialInfo.st_size <= Int64(Self.maxStateFileBytes) else {
            throw DerbyAttachmentTransferStoreError.malformedState
        }

        let handle = try FileHandle(forReadingFrom: fileURL)
        defer { try? handle.close() }
        var openedInfo = stat()
        guard Darwin.fstat(handle.fileDescriptor, &openedInfo) == 0,
              derbyIsRegular(openedInfo), derbyHasIdentity(initialInfo, openedInfo),
              openedInfo.st_uid == getuid(), openedInfo.st_mode & 0o777 == 0o600,
              openedInfo.st_size == initialInfo.st_size else {
            throw DerbyAttachmentTransferStoreError.malformedState
        }
        let data = try handle.read(upToCount: Self.maxStateFileBytes + 1) ?? Data()
        var finalOpenedInfo = stat()
        guard data.count <= Self.maxStateFileBytes,
              Darwin.fstat(handle.fileDescriptor, &finalOpenedInfo) == 0,
              derbyHasIdentity(openedInfo, finalOpenedInfo), finalOpenedInfo.st_size == openedInfo.st_size,
              let finalPathInfo = derbyLstat(fileURL), derbyHasIdentity(openedInfo, finalPathInfo) else {
            throw DerbyAttachmentTransferStoreError.malformedState
        }
        let envelope = try Self.decoder.decode(TransferEnvelope.self, from: data)
        guard envelope.schemaVersion == Self.schemaVersion else { throw DerbyAttachmentTransferStoreError.malformedState }
        try validateTransfers(envelope.transfers)
        return envelope.transfers.sorted { lhs, rhs in
            if lhs.createdAt == rhs.createdAt { return lhs.localID < rhs.localID }
            return lhs.createdAt < rhs.createdAt
        }
    }

    public func saveTransfers(_ transfers: [DerbyAttachmentTransferRecord]) throws {
        try ensureDirectorySecurity()
        try validateTransfers(transfers)

        let envelope = TransferEnvelope(
            schemaVersion: Self.schemaVersion,
            transfers: transfers.sorted { lhs, rhs in
                if lhs.createdAt == rhs.createdAt { return lhs.localID < rhs.localID }
                return lhs.createdAt < rhs.createdAt
            }
        )
        let data = try Self.encoder.encode(envelope)
        guard data.count <= Self.maxStateFileBytes else { throw DerbyAttachmentTransferStoreError.malformedState }

        let temporaryURL = directoryURL.appendingPathComponent(".\(UUID().uuidString).tmp", isDirectory: false)
        do {
            guard fileManager.createFile(atPath: temporaryURL.path, contents: nil, attributes: [.posixPermissions: 0o600]) else {
                throw DerbyAttachmentTransferStoreError.malformedState
            }
            let handle = try FileHandle(forWritingTo: temporaryURL)
            defer { try? handle.close() }
            try handle.write(contentsOf: data)
            try handle.synchronize()
            try fileManager.setAttributes([.posixPermissions: 0o600], ofItemAtPath: temporaryURL.path)

            if fileManager.fileExists(atPath: fileURL.path) {
                _ = try fileManager.replaceItem(at: fileURL, withItemAt: temporaryURL, backupItemName: nil, options: [], resultingItemURL: nil)
            } else {
                try fileManager.moveItem(at: temporaryURL, to: fileURL)
            }
            try fileManager.setAttributes([.posixPermissions: 0o600], ofItemAtPath: fileURL.path)
            try ensureRegularFile(at: fileURL)
            try derbySyncDirectory(directoryURL)
        } catch {
            if fileManager.fileExists(atPath: temporaryURL.path) {
                try? fileManager.removeItem(at: temporaryURL)
            }
            throw error
        }
    }

    private func ensureDirectorySecurity() throws {
        guard directoryURL.isFileURL else { throw DerbyAttachmentTransferStoreError.malformedState }
        if !fileManager.fileExists(atPath: directoryURL.path) {
            try fileManager.createDirectory(at: directoryURL, withIntermediateDirectories: true)
        }
        guard let initial = derbyLstat(directoryURL), derbyIsDirectory(initial), initial.st_uid == getuid() else {
            throw DerbyAttachmentTransferStoreError.malformedState
        }
        try fileManager.setAttributes([.posixPermissions: 0o700], ofItemAtPath: directoryURL.path)
        guard let secured = derbyLstat(directoryURL), derbyIsDirectory(secured),
              secured.st_uid == getuid(), secured.st_mode & 0o777 == 0o700 else {
            throw DerbyAttachmentTransferStoreError.malformedState
        }
    }

    private func ensureRegularFile(at url: URL) throws {
        guard let info = derbyLstat(url), derbyIsRegular(info),
              info.st_uid == getuid(), info.st_mode & 0o777 == 0o600 else {
            throw DerbyAttachmentTransferStoreError.malformedState
        }
    }

    private func validateTransfers(_ transfers: [DerbyAttachmentTransferRecord]) throws {
        var localIDs = Set<String>()
        var uploadIDs = Set<String>()
        for record in transfers {
            guard localIDs.insert(record.localID).inserted,
                  record.uploadID.map({ uploadIDs.insert($0).inserted }) ?? true else {
                throw DerbyAttachmentTransferStoreError.malformedState
            }
            try validate(record)
        }
    }

    private func validate(_ record: DerbyAttachmentTransferRecord) throws {
        guard DerbyWireValidation.matches(record.localID, "^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$"),
              record.attachment.localID == record.localID,
              record.attachment.stagedFileURL.isFileURL,
              DerbyWireValidation.bounded(record.attachment.filename, min: 1, max: 255),
              DerbyWireValidation.matches(record.attachment.mediaType, "^[A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+$"),
              record.attachment.byteCount > 0,
              record.attachment.byteCount <= DerbyAttachmentTransferConstants.maxUploadBytes,
              record.attachment.draftConversationID.map({ DerbyWireValidation.matches($0, "^(?:conv|local)_[A-Za-z0-9][A-Za-z0-9._-]{0,127}$") }) ?? true,
              record.attemptCount >= 0,
              record.attemptCount <= DerbyAttachmentTransferConstants.maxRetryAttempts,
              record.uploadTaskIdentifier == nil || record.uploadTaskIdentifier! >= 0 else {
            throw DerbyAttachmentTransferStoreError.malformedState
        }

        if let idempotencyKey = record.reserveIdempotencyKey,
           !DerbyWireValidation.matches(idempotencyKey, "^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$") {
            throw DerbyAttachmentTransferStoreError.malformedState
        }

        if let uploadID = record.uploadID,
           !DerbyWireValidation.matches(uploadID, "^upl_[a-z0-9]{16,32}$") {
            throw DerbyAttachmentTransferStoreError.malformedState
        }

        if let state = record.serverUploadState,
           !Self.validServerStates.contains(state) {
            throw DerbyAttachmentTransferStoreError.malformedState
        }
        if let failure = record.terminalFailure,
           !Self.validTerminalFailures.contains(failure) {
            throw DerbyAttachmentTransferStoreError.malformedState
        }

        switch record.state {
        case .staged:
            guard record.uploadID == nil,
                  record.nextRetryAt == nil,
                  record.uploadTaskIdentifier == nil,
                  record.terminalFailure == nil else { throw DerbyAttachmentTransferStoreError.malformedState }
        case .reserving:
            guard record.uploadID == nil,
                  record.uploadTaskIdentifier == nil,
                  record.terminalFailure == nil else { throw DerbyAttachmentTransferStoreError.malformedState }
        case .reserved:
            guard record.uploadID != nil,
                  record.uploadTaskIdentifier == nil,
                  record.terminalFailure == nil else { throw DerbyAttachmentTransferStoreError.malformedState }
        case .uploading:
            guard record.uploadID != nil,
                  record.nextRetryAt == nil,
                  record.terminalFailure == nil else { throw DerbyAttachmentTransferStoreError.malformedState }
        case .claimable:
            guard record.uploadID != nil,
                  record.nextRetryAt == nil,
                  record.uploadTaskIdentifier == nil,
                  record.terminalFailure == nil else { throw DerbyAttachmentTransferStoreError.malformedState }
        case .retry_waiting:
            guard record.nextRetryAt != nil,
                  record.terminalFailure == nil else { throw DerbyAttachmentTransferStoreError.malformedState }
        case .expired:
            guard record.nextRetryAt == nil,
                  record.uploadTaskIdentifier == nil else { throw DerbyAttachmentTransferStoreError.malformedState }
        case .failed:
            guard record.nextRetryAt == nil,
                  record.uploadTaskIdentifier == nil,
                  !(record.terminalFailure?.isEmpty ?? true) else { throw DerbyAttachmentTransferStoreError.malformedState }
        case .capability_unavailable:
            guard record.nextRetryAt == nil,
                  record.uploadTaskIdentifier == nil,
                  record.terminalFailure == "capability_unavailable" else { throw DerbyAttachmentTransferStoreError.malformedState }
        case .submitted:
            guard record.uploadID != nil,
                  record.nextRetryAt == nil,
                  record.uploadTaskIdentifier == nil,
                  record.terminalFailure == nil else { throw DerbyAttachmentTransferStoreError.malformedState }
        }
    }

    private static let validServerStates: Set<String> = [
        "reserved", "writing", "claimable", "claimed", "consumed", "write_failed", "expired", "swept",
    ]

    private static let validTerminalFailures: Set<String> = [
        "capability_unavailable", "invalid_persisted_state", "invalid_server_state",
        "retry_limit_exceeded", "staged_file_unavailable", "state_persistence_failed", "upload_expired",
    ]

    private static let encoder: JSONEncoder = {
        let encoder = JSONEncoder()
        encoder.dateEncodingStrategy = .iso8601
        encoder.outputFormatting = [.sortedKeys]
        return encoder
    }()

    private static let decoder: JSONDecoder = {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .iso8601
        return decoder
    }()

    private struct TransferEnvelope: Codable {
        let schemaVersion: String
        let transfers: [DerbyAttachmentTransferRecord]

        enum CodingKeys: String, CodingKey {
            case schemaVersion = "schema_version"
            case transfers
        }
    }
}

public struct DerbyAttachmentRetryPolicy: Equatable, Sendable {
    public let maxAttempts: Int

    public init(maxAttempts: Int = DerbyAttachmentTransferConstants.maxRetryAttempts) {
        self.maxAttempts = min(max(1, maxAttempts), DerbyAttachmentTransferConstants.maxRetryAttempts)
    }

    public func delay(for attempt: Int) -> TimeInterval {
        guard attempt > 0 else { return 0 }
        if attempt <= DerbyAttachmentTransferConstants.maxBackoffSequence.count {
            return DerbyAttachmentTransferConstants.maxBackoffSequence[attempt - 1]
        }
        return DerbyAttachmentTransferConstants.maxBackoffSequence.last ?? 16
    }

    public var isBounded: Bool {
        maxAttempts == DerbyAttachmentTransferConstants.maxRetryAttempts
    }
}

public enum DerbyAttachmentPrepareError: Error, Equatable {
    case sourceUnavailable
    case sourceTooLarge
    case unsupportedFile
    case invalidSource
    case notRegularFile
    case symbolicLink
}

public func DerbyAttachmentStager(
    stage source: DerbyAttachmentSource,
    to directory: URL,
    maxBytes: Int64 = DerbyAttachmentTransferConstants.maxUploadBytes,
    fileManager: FileManager = .default
) throws -> DerbyPreparedAttachment {
    let normalizedFilename = derbyNormalizedUploadFilename(source.filename)
    let normalizedMediaType = source.mediaType.lowercased()
    guard source.sourceFileURL.isFileURL,
          DerbyWireValidation.matches(source.localID, "^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$"),
          DerbyWireValidation.bounded(source.filename, min: 1, max: 255),
          DerbyWireValidation.bounded(normalizedFilename, min: 1, max: 255),
          DerbyWireValidation.matches(normalizedMediaType, "^[A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+$"),
          source.byteCount > 0,
          source.byteCount <= maxBytes,
          source.byteCount <= DerbyAttachmentTransferConstants.maxUploadBytes else {
        throw source.byteCount > maxBytes || source.byteCount > DerbyAttachmentTransferConstants.maxUploadBytes
            ? DerbyAttachmentPrepareError.sourceTooLarge
            : DerbyAttachmentPrepareError.invalidSource
    }

    let sourceURL = source.sourceFileURL.standardizedFileURL
    let sourceValues: URLResourceValues
    do {
        sourceValues = try sourceURL.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey, .fileSizeKey])
    } catch {
        throw DerbyAttachmentPrepareError.sourceUnavailable
    }

    guard sourceValues.isSymbolicLink != true else { throw DerbyAttachmentPrepareError.symbolicLink }
    guard sourceValues.isRegularFile == true else { throw DerbyAttachmentPrepareError.notRegularFile }
    let sourceSize = Int64(sourceValues.fileSize ?? -1)
    guard sourceSize == source.byteCount else { throw DerbyAttachmentPrepareError.invalidSource }

    try fileManager.createDirectory(at: directory, withIntermediateDirectories: true)
    guard let directoryInfo = derbyLstat(directory), derbyIsDirectory(directoryInfo), directoryInfo.st_uid == getuid() else {
        throw DerbyAttachmentPrepareError.sourceUnavailable
    }
    try fileManager.setAttributes([.posixPermissions: 0o700], ofItemAtPath: directory.path)

    let finalURL = directory.appendingPathComponent(source.localID, isDirectory: false)
    let temporaryURL = directory.appendingPathComponent(".\(source.localID).\(UUID().uuidString).tmp", isDirectory: false)
    guard derbyLstat(temporaryURL) == nil, derbyLstat(finalURL) == nil else {
        throw DerbyAttachmentPrepareError.sourceUnavailable
    }
    guard fileManager.createFile(atPath: temporaryURL.path, contents: nil, attributes: [.posixPermissions: 0o600]) else {
        throw DerbyAttachmentPrepareError.sourceUnavailable
    }

    do {
        guard let initialSourceInfo = derbyLstat(sourceURL), derbyIsRegular(initialSourceInfo) else {
            throw DerbyAttachmentPrepareError.notRegularFile
        }
        let input = try FileHandle(forReadingFrom: sourceURL)
        let output = try FileHandle(forWritingTo: temporaryURL)
        defer {
            try? input.close()
            try? output.close()
        }
        var openedSourceInfo = stat()
        guard Darwin.fstat(input.fileDescriptor, &openedSourceInfo) == 0,
              derbyIsRegular(openedSourceInfo),
              derbyHasIdentity(initialSourceInfo, openedSourceInfo),
              openedSourceInfo.st_size == source.byteCount else {
            throw DerbyAttachmentPrepareError.invalidSource
        }

        var copiedBytes: Int64 = 0
        while true {
            guard let chunk = try input.read(upToCount: 64 * 1024), !chunk.isEmpty else { break }
            copiedBytes += Int64(chunk.count)
            if copiedBytes > maxBytes || copiedBytes > DerbyAttachmentTransferConstants.maxUploadBytes {
                throw DerbyAttachmentPrepareError.sourceTooLarge
            }
            if copiedBytes > source.byteCount {
                throw DerbyAttachmentPrepareError.invalidSource
            }
            try output.write(contentsOf: chunk)
        }
        try output.synchronize()

        guard copiedBytes == source.byteCount else { throw DerbyAttachmentPrepareError.invalidSource }

        var finalOpenedSourceInfo = stat()
        guard Darwin.fstat(input.fileDescriptor, &finalOpenedSourceInfo) == 0,
              derbyHasIdentity(openedSourceInfo, finalOpenedSourceInfo),
              finalOpenedSourceInfo.st_size == source.byteCount,
              let finalPathSourceInfo = derbyLstat(sourceURL),
              derbyHasIdentity(openedSourceInfo, finalPathSourceInfo) else {
            throw DerbyAttachmentPrepareError.invalidSource
        }

        guard let stagedInfo = derbyLstat(temporaryURL), derbyIsRegular(stagedInfo),
              stagedInfo.st_uid == getuid(), stagedInfo.st_size == source.byteCount else {
            throw DerbyAttachmentPrepareError.sourceUnavailable
        }

        try fileManager.moveItem(at: temporaryURL, to: finalURL)
        try fileManager.setAttributes([.posixPermissions: 0o600], ofItemAtPath: finalURL.path)
        guard let finalInfo = derbyLstat(finalURL), derbyIsRegular(finalInfo),
              finalInfo.st_uid == getuid(), finalInfo.st_mode & 0o777 == 0o600,
              finalInfo.st_size == source.byteCount else {
            throw DerbyAttachmentPrepareError.sourceUnavailable
        }
        try derbySyncDirectory(directory)
    } catch let error as DerbyAttachmentPrepareError {
        try? fileManager.removeItem(at: temporaryURL)
        throw error
    } catch {
        try? fileManager.removeItem(at: temporaryURL)
        throw DerbyAttachmentPrepareError.sourceUnavailable
    }

    return DerbyPreparedAttachment(
        localID: source.localID,
        kind: source.kind,
        stagedFileURL: finalURL,
        filename: normalizedFilename,
        mediaType: normalizedMediaType,
        byteCount: source.byteCount,
        draftConversationID: source.draftConversationID
    )
}

public protocol DerbyAttachmentTransport {
    func reserveUpload(filename: String, mediaType: String, sizeBytes: Int64, idempotencyKey: String) async throws -> DerbyUploadView
    func getUpload(uploadID: String) async throws -> DerbyUploadView
    func putUploadContent(uploadID: String, fileURL: URL, expectedSizeBytes: Int64) async throws -> DerbyUploadView
}

public protocol DerbyAttachmentManaging: AnyObject {
    func enqueue(source: DerbyAttachmentSource) async throws -> DerbyAttachmentTransferRecord
    func list() async -> [DerbyAttachmentTransferRecord]
    func cancel(localID: String) async throws
    func retry(localID: String) async throws
    func markSubmitted(localIDs: [String]) async throws
    func reassignDraft(from sourceConversationID: String?, to destinationConversationID: String?) async throws
    func resume() async throws
}

public struct DerbyBackgroundUploadTaskSnapshot: Equatable, Sendable {
    public let uploadID: String
    public let taskIdentifier: Int

    public init(uploadID: String, taskIdentifier: Int) {
        self.uploadID = uploadID
        self.taskIdentifier = taskIdentifier
    }
}

public enum DerbyAttachmentBackgroundEvent: Sendable {
    case taskStarted(uploadID: String, taskIdentifier: Int)
    case taskFinished(uploadID: String, taskIdentifier: Int, result: Result<DerbyUploadView, DerbyTransportError>)
}

public protocol DerbyAttachmentBackgroundTransport: DerbyAttachmentTransport, AnyObject {
    var backgroundEventHandler: (@Sendable (DerbyAttachmentBackgroundEvent) -> Void)? { get set }
    func recoverBackgroundUploadTasks() async -> [DerbyBackgroundUploadTaskSnapshot]
    func cancelBackgroundUpload(uploadID: String) async
}

private final class DerbyUploadNoRedirectDelegate: NSObject, URLSessionTaskDelegate {
    static let shared = DerbyUploadNoRedirectDelegate()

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

public final class DerbyBackgroundUploadNetworkTransport: NSObject, DerbyAttachmentBackgroundTransport, URLSessionDataDelegate, URLSessionTaskDelegate, @unchecked Sendable {
    public static let didFinishBackgroundEventsNotification = Notification.Name("com.sdougbrown.derby.attachments.did-finish-background-events")

    private final class TaskResponseState: @unchecked Sendable {
        let uploadID: String
        var responseData = Data()
        var responseTooLarge = false
        var continuation: CheckedContinuation<DerbyUploadView, Error>?

        init(uploadID: String, continuation: CheckedContinuation<DerbyUploadView, Error>? = nil) {
            self.uploadID = uploadID
            self.continuation = continuation
        }
    }

    private struct CompletedTaskResponse: Sendable {
        let uploadID: String
        let result: Result<DerbyUploadView, DerbyTransportError>
    }

    private static let maxCompletedTaskResponses = 32

    private let endpoint: DerbyEndpoint
    private let tokenStore: DerbyTokenStore
    private let maxResponseBytes: Int
    private let backgroundSessionIdentifier: String
    private let stateLock = NSLock()
    private var taskStates: [Int: TaskResponseState] = [:]
    private var completedTaskResponses: [Int: CompletedTaskResponse] = [:]
    private var _backgroundEventHandler: (@Sendable (DerbyAttachmentBackgroundEvent) -> Void)?
    private var _backgroundEventsDidFinishHandler: (@Sendable () -> Void)?

    private lazy var reserveSession: URLSession = {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.urlCache = nil
        configuration.httpCookieStorage = nil
        configuration.httpShouldSetCookies = false
        configuration.requestCachePolicy = .reloadIgnoringLocalCacheData
        configuration.httpCookieAcceptPolicy = .never
        configuration.waitsForConnectivity = true
        return URLSession(configuration: configuration)
    }()

    private lazy var uploadSession: URLSession = {
        let configuration = URLSessionConfiguration.background(withIdentifier: backgroundSessionIdentifier)
        configuration.urlCache = nil
        configuration.httpCookieStorage = nil
        configuration.httpShouldSetCookies = false
        configuration.requestCachePolicy = .reloadIgnoringLocalCacheData
        configuration.httpCookieAcceptPolicy = .never
        configuration.sessionSendsLaunchEvents = true
        configuration.isDiscretionary = false
        configuration.waitsForConnectivity = true
        return URLSession(configuration: configuration, delegate: self, delegateQueue: nil)
    }()

    public var backgroundEventHandler: (@Sendable (DerbyAttachmentBackgroundEvent) -> Void)? {
        get { stateLock.withLock { _backgroundEventHandler } }
        set { stateLock.withLock { _backgroundEventHandler = newValue } }
    }

    public var backgroundEventsDidFinishHandler: (@Sendable () -> Void)? {
        get { stateLock.withLock { _backgroundEventsDidFinishHandler } }
        set { stateLock.withLock { _backgroundEventsDidFinishHandler = newValue } }
    }

    public init(
        endpoint: DerbyEndpoint,
        tokenStore: DerbyTokenStore,
        backgroundSessionIdentifier: String? = nil,
        maxResponseBytes: Int = 64 * 1024
    ) {
        self.endpoint = endpoint
        self.tokenStore = tokenStore
        self.maxResponseBytes = max(1, min(maxResponseBytes, 4 * 1024 * 1024))
        self.backgroundSessionIdentifier = backgroundSessionIdentifier ?? Self.defaultBackgroundIdentifier(for: endpoint)
        super.init()
        _ = uploadSession
        _ = reserveSession
    }

    public func reserveUpload(filename: String, mediaType: String, sizeBytes: Int64, idempotencyKey: String) async throws -> DerbyUploadView {
        guard DerbyWireValidation.bounded(filename, min: 1, max: 255),
              DerbyWireValidation.matches(mediaType, "^[A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+$"),
              sizeBytes > 0,
              sizeBytes <= DerbyAttachmentTransferConstants.maxUploadBytes,
              Self.isValidIdempotencyKey(idempotencyKey) else {
            throw DerbyTransportError.invalidRequest
        }

        let body = try JSONEncoder().encode(ReserveRequestBody(filename: filename, mediaType: mediaType, sizeBytes: sizeBytes))
        let request = try makeRequest(
            path: "/api/v1/uploads",
            method: "POST",
            accept: "application/json",
            contentType: "application/json",
            body: body,
            idempotencyKey: idempotencyKey
        )
        return try await performReserveRequest(request: request, expectedStatus: 201)
    }

    public func getUpload(uploadID: String) async throws -> DerbyUploadView {
        guard DerbyWireValidation.matches(uploadID, "^upl_[a-z0-9]{16,32}$") else {
            throw DerbyTransportError.invalidRequest
        }
        let request = try makeRequest(
            path: "/api/v1/uploads/\(uploadID)",
            method: "GET",
            accept: "application/json"
        )
        return try await performReserveRequest(request: request, expectedStatus: 200)
    }

    public func putUploadContent(uploadID: String, fileURL: URL, expectedSizeBytes: Int64) async throws -> DerbyUploadView {
        guard DerbyWireValidation.matches(uploadID, "^upl_[a-z0-9]{16,32}$"),
              expectedSizeBytes > 0,
              expectedSizeBytes <= DerbyAttachmentTransferConstants.maxUploadBytes else {
            throw DerbyTransportError.invalidRequest
        }
        try validateUploadFile(url: fileURL, expectedSizeBytes: expectedSizeBytes)

        let request = try makeRequest(
            path: "/api/v1/uploads/\(uploadID)",
            method: "PUT",
            accept: "application/json",
            contentType: "application/octet-stream"
        )
        let (task, isNewTask) = await existingOrNewUploadTask(request: request, fileURL: fileURL, uploadID: uploadID)

        return try await withCheckedThrowingContinuation { continuation in
            let registration = stateLock.withLock { () -> (event: DerbyAttachmentBackgroundEvent?, accepted: Bool, completed: Result<DerbyUploadView, DerbyTransportError>?) in
                if let completed = completedTaskResponses.removeValue(forKey: task.taskIdentifier) {
                    guard completed.uploadID == uploadID else {
                        return (nil, false, nil)
                    }
                    return (nil, true, completed.result)
                }
                let state = taskStates[task.taskIdentifier] ?? TaskResponseState(uploadID: uploadID)
                guard state.uploadID == uploadID, state.continuation == nil else {
                    return (nil, false, nil)
                }
                state.continuation = continuation
                taskStates[task.taskIdentifier] = state
                return (.taskStarted(uploadID: uploadID, taskIdentifier: task.taskIdentifier), true, nil)
            }
            guard registration.accepted else {
                continuation.resume(throwing: DerbyTransportError.network)
                return
            }
            if let completed = registration.completed {
                switch completed {
                case let .success(upload): continuation.resume(returning: upload)
                case let .failure(error): continuation.resume(throwing: error)
                }
                return
            }
            if let event = registration.event { emit(event) }
            if isNewTask || task.state == .suspended {
                task.resume()
            }
        }
    }

    public func recoverBackgroundUploadTasks() async -> [DerbyBackgroundUploadTaskSnapshot] {
        await allUploadTasks()
            .filter { $0.state != .completed }
            .compactMap { task in
                guard let uploadID = task.taskDescription, !uploadID.isEmpty else { return nil }
                return DerbyBackgroundUploadTaskSnapshot(uploadID: uploadID, taskIdentifier: task.taskIdentifier)
            }
            .sorted { lhs, rhs in
                if lhs.uploadID == rhs.uploadID { return lhs.taskIdentifier < rhs.taskIdentifier }
                return lhs.uploadID < rhs.uploadID
            }
    }

    public func cancelBackgroundUpload(uploadID: String) async {
        let tasks = await allUploadTasks()
        for task in tasks where task.taskDescription == uploadID {
            task.cancel()
        }
    }

    public func destroy() {
        reserveSession.invalidateAndCancel()
        uploadSession.invalidateAndCancel()
    }

    private static func defaultBackgroundIdentifier(for endpoint: DerbyEndpoint) -> String {
        let digest = SHA256.hash(data: Data(endpoint.url.absoluteString.utf8))
        let endpointID = digest.prefix(12).map { String(format: "%02x", $0) }.joined()
        return "com.sdougbrown.derby.attachments.\(endpointID)"
    }

    private static func isValidIdempotencyKey(_ value: String) -> Bool {
        DerbyWireValidation.matches(value, "^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$")
    }

    private func validateUploadFile(url: URL, expectedSizeBytes: Int64) throws {
        let standardized = url.standardizedFileURL
        guard let info = derbyLstat(standardized),
              derbyIsRegular(info),
              info.st_uid == getuid(),
              info.st_mode & 0o777 == 0o600,
              info.st_size == expectedSizeBytes else {
            throw DerbyTransportError.invalidRequest
        }
    }

    private func makeRequest(
        path: String,
        method: String,
        accept: String,
        contentType: String? = nil,
        body: Data? = nil,
        idempotencyKey: String? = nil
    ) throws -> URLRequest {
        guard let token = try tokenStore.read() else { throw DerbyTransportError.missingToken }
        guard DerbyTokenValidation.isValid(token) else { throw DerbyTransportError.invalidToken }

        var request = URLRequest(url: try endpoint.appending(path: path), cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 60)
        request.httpMethod = method
        request.setValue(accept, forHTTPHeaderField: "Accept")
        request.setValue("no-store", forHTTPHeaderField: "Cache-Control")
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        if let contentType {
            request.setValue(contentType, forHTTPHeaderField: "Content-Type")
        }
        if let idempotencyKey {
            request.setValue(idempotencyKey, forHTTPHeaderField: "Idempotency-Key")
        }
        request.httpBody = body
        return request
    }

    private func performReserveRequest(request: URLRequest, expectedStatus: Int) async throws -> DerbyUploadView {
        do {
            let (bytes, response) = try await reserveSession.bytes(for: request, delegate: DerbyUploadNoRedirectDelegate.shared)
            guard let http = response as? HTTPURLResponse else { throw DerbyTransportError.network }
            guard http.url == request.url else { throw DerbyTransportError.network }
            guard requestID(from: http) != nil else { throw DerbyTransportError.malformedResponse }
            guard hasContentType(http, expected: "application/json") else { throw DerbyTransportError.invalidContentType }
            let body = try await readBounded(bytes, limit: maxResponseBytes)
            guard http.statusCode == expectedStatus else {
                throw decodeAPIError(status: http.statusCode, response: http, body: body)
            }
            return try decodeUploadPayload(from: body)
        } catch let error as DerbyTransportError {
            throw error
        } catch is CancellationError {
            throw DerbyTransportError.cancelled
        } catch {
            throw Self.mapTransportError(error)
        }
    }

    private func readBounded(_ bytes: URLSession.AsyncBytes, limit: Int) async throws -> Data {
        var body = Data()
        body.reserveCapacity(min(limit, 64 * 1024))
        for try await byte in bytes {
            guard body.count < limit else { throw DerbyTransportError.responseTooLarge }
            body.append(byte)
        }
        return body
    }

    private func existingOrNewUploadTask(request: URLRequest, fileURL: URL, uploadID: String) async -> (URLSessionUploadTask, Bool) {
        if let task = await existingUploadTask(uploadID: uploadID) {
            return (task, false)
        }
        let task = uploadSession.uploadTask(with: request, fromFile: fileURL)
        task.taskDescription = uploadID
        return (task, true)
    }

    private func existingUploadTask(uploadID: String) async -> URLSessionUploadTask? {
        await allUploadTasks().first { task in
            task.taskDescription == uploadID && task.state != .completed
        }
    }

    private func allUploadTasks() async -> [URLSessionUploadTask] {
        await withCheckedContinuation { continuation in
            uploadSession.getAllTasks { tasks in
                continuation.resume(returning: tasks.compactMap { $0 as? URLSessionUploadTask })
            }
        }
    }

    private func requestID(from response: HTTPURLResponse) -> String? {
        guard let requestID = response.value(forHTTPHeaderField: "X-Request-ID"),
              !requestID.isEmpty,
              requestID.utf8.count <= 128,
              requestID.unicodeScalars.allSatisfy({ (0x21 ... 0x7E).contains($0.value) }) else {
            return nil
        }
        return requestID
    }

    private func hasContentType(_ response: HTTPURLResponse, expected: String) -> Bool {
        guard let value = response.value(forHTTPHeaderField: "Content-Type") else { return false }
        return value
            .split(separator: ";", maxSplits: 1)
            .first?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() == expected
    }

    private func decodeUploadPayload(from body: Data) throws -> DerbyUploadView {
        let root = try JSONDecoder().decode(DerbyJSONValue.self, from: body)
        guard DerbyWireValidation.noForbiddenReasoning(root),
              let payload = root.object?["data"] else {
            throw DerbyTransportError.malformedResponse
        }
        return try JSONDecoder().decode(DerbyUploadView.self, from: payload.encoded())
    }

    private func decodeAPIError(status: Int, response: HTTPURLResponse, body: Data) -> DerbyTransportError {
        Self.decodeAPIError(status: status, requestID: requestID(from: response), body: body)
    }

    private static func decodeAPIError(status: Int, requestID: String?, body: Data) -> DerbyTransportError {
        guard let requestID,
              let object = try? JSONSerialization.jsonObject(with: body) as? [String: Any],
              let errorObject = object["error"] as? [String: Any],
              let requestIDBody = errorObject["request_id"] as? String,
              requestIDBody == requestID,
              let codeRaw = errorObject["code"] as? String,
              let code = DerbyAPIErrorCode(rawValue: codeRaw),
              let message = errorObject["message"] as? String,
              !message.isEmpty,
              message.utf8.count <= 8_192,
              Self.matchesFrozen(status: status, code: code) else {
            return .malformedResponse
        }

        var details: DerbyJSONValue?
        if let rawDetails = errorObject["details"],
           JSONSerialization.isValidJSONObject(rawDetails),
           let detailsData = try? JSONSerialization.data(withJSONObject: rawDetails),
           let decoded = try? JSONDecoder().decode(DerbyJSONValue.self, from: detailsData) {
            details = decoded.redacted()
        }

        if status == 401, code == .unauthenticated {
            return .unauthenticated(requestID: requestID)
        }
        return .api(status: status, code: code, requestID: requestID, details: details)
    }

    private static func matchesFrozen(status: Int, code: DerbyAPIErrorCode) -> Bool {
        switch status {
        case 400: return [.invalidRequest, .invalidPagination, .invalidIdempotencyKey].contains(code)
        case 401: return code == .unauthenticated
        case 404: return code == .notFound
        case 409: return [.stateConflict, .staleContent, .staleHead, .conversationLocked, .idempotencyKeyConflict].contains(code)
        case 410: return [.uploadExpired, .approvalExpired].contains(code)
        case 413: return code == .requestTooLarge
        case 415: return code == .unsupportedMediaType
        case 416: return code == .rangeNotSatisfiable
        case 422:
            return [.uploadLengthMismatch, .contentTooLarge, .invalidSearchPattern, .pathNotAllowed, .capabilityUnavailable, .incompatibleSelection, .approvalStale, .approvalConsumed].contains(code)
        case 500: return code == .internalError
        case 503: return [.backendUnavailable, .serviceUnavailable].contains(code)
        default: return false
        }
    }

    private static func mapTransportError(_ error: Error) -> DerbyTransportError {
        if let transportError = error as? DerbyTransportError { return transportError }
        if let urlError = error as? URLError, urlError.code == .cancelled { return .cancelled }
        let nsError = error as NSError
        if nsError.domain == NSURLErrorDomain, nsError.code == NSURLErrorCancelled { return .cancelled }
        return .network
    }

    private func emit(_ event: DerbyAttachmentBackgroundEvent) {
        let handler = stateLock.withLock { _backgroundEventHandler }
        handler?(event)
    }

    public func urlSession(
        _ session: URLSession,
        dataTask: URLSessionDataTask,
        didReceive response: URLResponse,
        completionHandler: @escaping (URLSession.ResponseDisposition) -> Void
    ) {
        if let uploadID = dataTask.taskDescription, !uploadID.isEmpty {
            stateLock.withLock {
                if taskStates[dataTask.taskIdentifier] == nil {
                    taskStates[dataTask.taskIdentifier] = TaskResponseState(uploadID: uploadID)
                }
            }
        }
        completionHandler(.allow)
    }

    public func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        stateLock.withLock {
            let uploadID = dataTask.taskDescription ?? ""
            let state = taskStates[dataTask.taskIdentifier] ?? TaskResponseState(uploadID: uploadID)
            if state.responseData.count + data.count > maxResponseBytes {
                state.responseTooLarge = true
                taskStates[dataTask.taskIdentifier] = state
                dataTask.cancel()
                return
            }
            state.responseData.append(data)
            taskStates[dataTask.taskIdentifier] = state
        }
    }

    public func urlSession(
        _ session: URLSession,
        task: URLSessionTask,
        didCompleteWithError error: (any Error)?
    ) {
        let completion: (CheckedContinuation<DerbyUploadView, Error>?, Result<DerbyUploadView, DerbyTransportError>)? = stateLock.withLock {
            let uploadID = task.taskDescription ?? ""
            let state = taskStates.removeValue(forKey: task.taskIdentifier) ?? TaskResponseState(uploadID: uploadID)
            let result: Result<DerbyUploadView, DerbyTransportError>
            if state.responseTooLarge {
                result = .failure(.responseTooLarge)
            } else if let error {
                result = .failure(Self.mapTransportError(error))
            } else if let http = task.response as? HTTPURLResponse {
                result = Self.decodeUploadCompletionResult(
                    http: http,
                    body: state.responseData,
                    maxResponseBytes: maxResponseBytes,
                    requestID: requestID(from: http),
                    hasContentType: hasContentType
                )
            } else {
                result = .failure(.network)
            }
            if state.continuation == nil, !uploadID.isEmpty {
                completedTaskResponses[task.taskIdentifier] = CompletedTaskResponse(uploadID: uploadID, result: result)
                while completedTaskResponses.count > Self.maxCompletedTaskResponses,
                      let oldestTaskIdentifier = completedTaskResponses.keys.min() {
                    completedTaskResponses.removeValue(forKey: oldestTaskIdentifier)
                }
            }
            return (state.continuation, result)
        }

        guard let completion else { return }
        if let continuation = completion.0 {
            switch completion.1 {
            case let .success(upload): continuation.resume(returning: upload)
            case let .failure(error): continuation.resume(throwing: error)
            }
        } else if let uploadID = task.taskDescription, !uploadID.isEmpty {
            emit(.taskFinished(uploadID: uploadID, taskIdentifier: task.taskIdentifier, result: completion.1))
        }
    }

    public func urlSession(
        _ session: URLSession,
        task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest,
        completionHandler: @escaping (URLRequest?) -> Void
    ) {
        completionHandler(nil)
    }

    public func urlSessionDidFinishEvents(forBackgroundURLSession session: URLSession) {
        let handler = stateLock.withLock { _backgroundEventsDidFinishHandler }
        handler?()
        NotificationCenter.default.post(
            name: Self.didFinishBackgroundEventsNotification,
            object: backgroundSessionIdentifier
        )
    }

    private static func decodeUploadCompletionResult(
        http: HTTPURLResponse,
        body: Data,
        maxResponseBytes: Int,
        requestID: String?,
        hasContentType: (HTTPURLResponse, String) -> Bool
    ) -> Result<DerbyUploadView, DerbyTransportError> {
        guard requestID != nil else { return .failure(.malformedResponse) }
        guard hasContentType(http, "application/json") else { return .failure(.invalidContentType) }
        guard body.count <= maxResponseBytes else { return .failure(.responseTooLarge) }
        if http.statusCode != 201 {
            return .failure(Self.decodeAPIError(status: http.statusCode, requestID: requestID, body: body))
        }
        do {
            let root = try JSONDecoder().decode(DerbyJSONValue.self, from: body)
            guard DerbyWireValidation.noForbiddenReasoning(root),
                  let payload = root.object?["data"] else {
                return .failure(.malformedResponse)
            }
            let upload = try JSONDecoder().decode(DerbyUploadView.self, from: payload.encoded())
            return .success(upload)
        } catch let error as DerbyTransportError {
            return .failure(error)
        } catch {
            return .failure(.malformedResponse)
        }
    }

    private struct ReserveRequestBody: Encodable, Sendable {
        let filename: String
        let mediaType: String
        let sizeBytes: Int64

        enum CodingKeys: String, CodingKey {
            case filename
            case mediaType = "media_type"
            case sizeBytes = "size_bytes"
        }
    }
}

public actor DerbyBackgroundUploadCoordinator: DerbyAttachmentManaging {
    private let storage: DerbyAttachmentStateStorage
    private let transport: DerbyAttachmentTransport
    private let stateDirectory: URL
    private let fileManager: FileManager
    private let retryPolicy: DerbyAttachmentRetryPolicy
    private let maxUploadBytes: Int64
    private let now: @Sendable () -> Date
    private let supportsBackgroundRecovery: Bool
    private let automaticallySchedulesRetries: Bool

    private var recordsByID: [String: DerbyAttachmentTransferRecord] = [:]
    private var retryTask: Task<Void, Never>?
    private var isResuming = false

    public init(
        stateDirectory: URL,
        transport: DerbyAttachmentTransport,
        storage: DerbyAttachmentStateStorage? = nil,
        retryPolicy: DerbyAttachmentRetryPolicy = DerbyAttachmentRetryPolicy(),
        maxUploadBytes: Int64 = DerbyAttachmentTransferConstants.maxUploadBytes,
        automaticallySchedulesRetries: Bool = true,
        now: @escaping @Sendable () -> Date = { Date() }
    ) throws {
        guard maxUploadBytes > 0 else { throw DerbyTransportError.invalidRequest }
        let normalizedStateDirectory = stateDirectory.standardizedFileURL
        let boundedMaxUploadBytes = min(maxUploadBytes, DerbyAttachmentTransferConstants.maxUploadBytes)
        let backgroundRecoverySupported = transport is any DerbyAttachmentBackgroundTransport
        let coordinatorFileManager = FileManager()
        let resolvedStorage = try (storage ?? DerbyAttachmentTransferFileStore(directoryURL: normalizedStateDirectory, fileManager: coordinatorFileManager))

        var loaded = try resolvedStorage.loadTransfers()
        loaded = loaded.map {
            Self.normalizeForLoad(
                $0,
                stateDirectory: normalizedStateDirectory,
                maxUploadBytes: boundedMaxUploadBytes,
                retryPolicy: retryPolicy,
                supportsBackgroundRecovery: backgroundRecoverySupported,
                now: now()
            )
        }
        let initialRecords = Dictionary(uniqueKeysWithValues: loaded.map { ($0.localID, $0) })
        try resolvedStorage.saveTransfers(Array(initialRecords.values))

        self.storage = resolvedStorage
        self.transport = transport
        self.stateDirectory = normalizedStateDirectory
        self.fileManager = coordinatorFileManager
        self.retryPolicy = retryPolicy
        self.maxUploadBytes = boundedMaxUploadBytes
        self.now = now
        self.supportsBackgroundRecovery = backgroundRecoverySupported
        self.automaticallySchedulesRetries = automaticallySchedulesRetries
        self.recordsByID = initialRecords
        if let backgroundTransport = transport as? (any DerbyAttachmentBackgroundTransport) {
            backgroundTransport.backgroundEventHandler = { [weak self] event in
                guard let self else { return }
                Task {
                    await self.handleBackgroundEvent(event)
                }
            }
        }
    }

    public init(
        endpoint: DerbyEndpoint,
        tokenStore: DerbyTokenStore,
        stateDirectory: URL,
        storage: DerbyAttachmentStateStorage? = nil,
        retryPolicy: DerbyAttachmentRetryPolicy = DerbyAttachmentRetryPolicy(),
        maxUploadBytes: Int64 = DerbyAttachmentTransferConstants.maxUploadBytes,
        automaticallySchedulesRetries: Bool = true,
        now: @escaping @Sendable () -> Date = { Date() }
    ) throws {
        try self.init(
            stateDirectory: stateDirectory,
            transport: DerbyBackgroundUploadNetworkTransport(endpoint: endpoint, tokenStore: tokenStore),
            storage: storage,
            retryPolicy: retryPolicy,
            maxUploadBytes: maxUploadBytes,
            automaticallySchedulesRetries: automaticallySchedulesRetries,
            now: now
        )
    }

    public func enqueue(_ source: DerbyAttachmentSource) async throws -> DerbyAttachmentTransferRecord {
        try await enqueue(source: source)
    }

    public func enqueue(source: DerbyAttachmentSource) async throws -> DerbyAttachmentTransferRecord {
        let activeDraftCount = recordsByID.values.filter {
            $0.attachment.draftConversationID == source.draftConversationID && $0.state != .submitted
        }.count
        guard source.byteCount > 0,
              source.byteCount <= maxUploadBytes,
              source.draftConversationID.map({ DerbyWireValidation.matches($0, "^(?:conv|local)_[A-Za-z0-9][A-Za-z0-9._-]{0,127}$") }) ?? true,
              activeDraftCount < 10,
              recordsByID[source.localID] == nil else {
            throw DerbyTransportError.invalidRequest
        }
        let stagedDirectory = stateDirectory.appendingPathComponent("staged", isDirectory: true)
        let prepared = try DerbyAttachmentStager(stage: source, to: stagedDirectory, maxBytes: maxUploadBytes, fileManager: fileManager)
        let timestamp = now()
        let record = DerbyAttachmentTransferRecord(
            localID: prepared.localID,
            attachment: prepared,
            state: .staged,
            reserveIdempotencyKey: nextReserveIdempotencyKey(),
            createdAt: timestamp,
            updatedAt: timestamp
        )
        recordsByID[record.localID] = record
        do {
            try persist()
            return record
        } catch {
            recordsByID.removeValue(forKey: record.localID)
            try? fileManager.removeItem(at: prepared.stagedFileURL)
            throw error
        }
    }

    public func list() async -> [DerbyAttachmentTransferRecord] {
        recordsByID.values.sorted { lhs, rhs in
            if lhs.createdAt == rhs.createdAt { return lhs.localID < rhs.localID }
            return lhs.createdAt < rhs.createdAt
        }
    }

    public func cancel(localID: String) async throws {
        guard let record = recordsByID[localID] else { return }
        if let uploadID = record.uploadID,
           let backgroundTransport = transport as? (any DerbyAttachmentBackgroundTransport) {
            await backgroundTransport.cancelBackgroundUpload(uploadID: uploadID)
        }
        recordsByID.removeValue(forKey: localID)
        do {
            try persist()
            try? fileManager.removeItem(at: record.attachment.stagedFileURL)
        } catch {
            recordsByID[localID] = record
            throw error
        }
    }

    public func retry(localID: String) async throws {
        guard var record = recordsByID[localID] else { return }
        let original = record
        if let uploadID = record.uploadID,
           let backgroundTransport = transport as? (any DerbyAttachmentBackgroundTransport) {
            await backgroundTransport.cancelBackgroundUpload(uploadID: uploadID)
        }
        record.state = .staged
        record.uploadID = nil
        record.serverUploadState = nil
        record.attemptCount = 0
        record.nextRetryAt = nil
        record.uploadTaskIdentifier = nil
        record.reserveIdempotencyKey = nil
        record.terminalFailure = nil
        record.updatedAt = now()
        recordsByID[localID] = record
        do {
            try persist()
        } catch {
            recordsByID[localID] = original
            throw error
        }
    }

    public func markSubmitted(localIDs: [String]) async throws {
        let uniqueIDs = Array(Set(localIDs)).sorted()
        guard !uniqueIDs.isEmpty,
              uniqueIDs.count == localIDs.count else { throw DerbyTransportError.invalidRequest }
        let records = try uniqueIDs.map { localID -> DerbyAttachmentTransferRecord in
            guard let record = recordsByID[localID], record.state == .claimable else {
                throw DerbyTransportError.invalidRequest
            }
            return record
        }
        for localID in uniqueIDs { recordsByID.removeValue(forKey: localID) }
        do {
            try persist()
            for record in records { try? fileManager.removeItem(at: record.attachment.stagedFileURL) }
        } catch {
            for record in records { recordsByID[record.localID] = record }
            throw error
        }
    }

    public func reassignDraft(from sourceConversationID: String?, to destinationConversationID: String?) async throws {
        let movingCount = recordsByID.values.filter {
            $0.attachment.draftConversationID == sourceConversationID && $0.state != .submitted
        }.count
        let destinationCount = recordsByID.values.filter {
            $0.attachment.draftConversationID == destinationConversationID &&
                $0.attachment.draftConversationID != sourceConversationID &&
                $0.state != .submitted
        }.count
        guard movingCount + destinationCount <= 10 else { throw DerbyTransportError.invalidRequest }
        let originalRecords = recordsByID
        var changed = false
        for localID in recordsByID.keys.sorted() {
            guard var record = recordsByID[localID],
                  record.attachment.draftConversationID == sourceConversationID,
                  record.state != .submitted else { continue }
            record = record.reassigningDraft(to: destinationConversationID, updatedAt: now())
            recordsByID[localID] = record
            changed = true
        }
        if changed {
            do {
                try persist()
            } catch {
                recordsByID = originalRecords
                throw error
            }
        }
    }

    public func resume() async throws {
        guard !isResuming else { return }
        isResuming = true
        retryTask?.cancel()
        retryTask = nil
        defer {
            isResuming = false
            scheduleNextRetryIfNeeded()
        }
        try await reconcileRecoveredBackgroundTasks()
        let localIDs = recordsByID.keys.sorted()
        for localID in localIDs {
            try await process(localID: localID)
        }
        try cleanupSubmittedRecords()
    }

    private func reconcileRecoveredBackgroundTasks() async throws {
        guard let backgroundTransport = transport as? (any DerbyAttachmentBackgroundTransport) else {
            var changed = false
            for localID in recordsByID.keys.sorted() {
                guard var record = recordsByID[localID], record.state == .uploading else { continue }
                record.state = .retry_waiting
                record.nextRetryAt = now()
                record.uploadTaskIdentifier = nil
                record.updatedAt = now()
                recordsByID[localID] = record
                changed = true
            }
            if changed { try persist() }
            return
        }

        let recovered = await backgroundTransport.recoverBackgroundUploadTasks()
        let recoveredByUploadID = Dictionary(grouping: recovered, by: \.uploadID)
        var activeByUploadID: [String: Int] = [:]
        for uploadID in recoveredByUploadID.keys.sorted() {
            guard let snapshots = recoveredByUploadID[uploadID], snapshots.count == 1,
                  let record = recordsByID.values.first(where: { $0.uploadID == uploadID }),
                  !record.isTerminal else {
                await backgroundTransport.cancelBackgroundUpload(uploadID: uploadID)
                continue
            }
            activeByUploadID[uploadID] = snapshots[0].taskIdentifier
        }
        var changed = false
        for localID in recordsByID.keys.sorted() {
            guard var record = recordsByID[localID] else { continue }
            guard !record.isTerminal else { continue }
            if !isSafeStagedFile(record.attachment, expectedSize: record.attachment.byteCount) {
                markFailedStagedFile(&record)
                recordsByID[localID] = record
                changed = true
                continue
            }
            guard let uploadID = record.uploadID else {
                if record.state == .uploading {
                    record.state = .retry_waiting
                    record.nextRetryAt = now()
                    record.uploadTaskIdentifier = nil
                    record.updatedAt = now()
                    recordsByID[localID] = record
                    changed = true
                }
                continue
            }
            if let taskIdentifier = activeByUploadID[uploadID] {
                if record.state != .uploading || record.uploadTaskIdentifier != taskIdentifier || record.nextRetryAt != nil {
                    record.state = .uploading
                    record.uploadTaskIdentifier = taskIdentifier
                    record.nextRetryAt = nil
                    record.updatedAt = now()
                    recordsByID[localID] = record
                    changed = true
                }
            } else if record.state == .uploading {
                record.state = .retry_waiting
                record.nextRetryAt = now()
                record.uploadTaskIdentifier = nil
                record.updatedAt = now()
                recordsByID[localID] = record
                changed = true
            }
        }
        if changed { try persist() }
    }

    private func process(localID: String) async throws {
        guard var record = recordsByID[localID], record.canAutoProcess else { return }
        if !isSafeStagedFile(record.attachment, expectedSize: record.attachment.byteCount) {
            markFailedStagedFile(&record)
            recordsByID[localID] = record
            try persist()
            return
        }

        switch record.state {
        case .staged, .reserving:
            try await reserve(&record)
        case .reserved:
            try await upload(&record)
        case .uploading:
            return
        case .retry_waiting:
            if let retryAt = record.nextRetryAt, retryAt > now() { return }
            if record.uploadID == nil {
                try await reserve(&record)
            } else {
                try await upload(&record)
            }
        case .claimable:
            _ = try? await reconcileUploadStatus(&record)
        case .expired, .failed, .capability_unavailable, .submitted:
            return
        }
    }

    private func reserve(_ record: inout DerbyAttachmentTransferRecord) async throws {
        record.state = .reserving
        record.nextRetryAt = nil
        record.uploadTaskIdentifier = nil
        record.reserveIdempotencyKey = record.reserveIdempotencyKey ?? nextReserveIdempotencyKey()
        record.terminalFailure = nil
        record.updatedAt = now()
        recordsByID[record.localID] = record
        try persist()

        do {
            let requestIdempotencyKey = record.reserveIdempotencyKey ?? nextReserveIdempotencyKey()
            let reservedUpload = try await transport.reserveUpload(
                filename: record.attachment.filename,
                mediaType: record.attachment.mediaType,
                sizeBytes: record.attachment.byteCount,
                idempotencyKey: requestIdempotencyKey
            )
            guard var current = recordsByID[record.localID],
                  current.state == .reserving,
                  current.reserveIdempotencyKey == requestIdempotencyKey else { return }
            guard !recordsByID.values.contains(where: { $0.localID != current.localID && $0.uploadID == reservedUpload.id }),
                  matchesAttachment(reservedUpload, record: current) else {
                throw DerbyTransportError.malformedResponse
            }
            current.uploadID = reservedUpload.id
            current.serverUploadState = reservedUpload.state
            current.uploadTaskIdentifier = nil
            current.nextRetryAt = nil
            current.terminalFailure = nil
            applyReserveResponse(reservedUpload, to: &current)
            current.updatedAt = now()
            recordsByID[current.localID] = current
            try persist()
            if current.state == .reserved {
                try await upload(&current)
            }
        } catch {
            guard var current = recordsByID[record.localID] else { return }
            applyFailure(error, to: &current)
            current.updatedAt = now()
            recordsByID[current.localID] = current
            try persist()
        }
    }

    private func upload(_ record: inout DerbyAttachmentTransferRecord) async throws {
        guard let uploadID = record.uploadID else {
            record.state = .failed
            record.terminalFailure = "invalid_persisted_state"
            record.nextRetryAt = nil
            record.uploadTaskIdentifier = nil
            record.updatedAt = now()
            recordsByID[record.localID] = record
            try persist()
            return
        }
        guard isSafeStagedFile(record.attachment, expectedSize: record.attachment.byteCount) else {
            markFailedStagedFile(&record)
            recordsByID[record.localID] = record
            try persist()
            return
        }
        do {
            guard try await reconcileUploadStatus(&record) else { return }
        } catch {
            guard var current = recordsByID[record.localID] else { return }
            applyFailure(error, to: &current)
            current.updatedAt = now()
            recordsByID[current.localID] = current
            try persist()
            return
        }

        record.state = .uploading
        record.nextRetryAt = nil
        record.terminalFailure = nil
        record.updatedAt = now()
        recordsByID[record.localID] = record
        try persist()

        do {
            let upload = try await transport.putUploadContent(
                uploadID: uploadID,
                fileURL: record.attachment.stagedFileURL,
                expectedSizeBytes: record.attachment.byteCount
            )
            guard var current = recordsByID[record.localID], current.uploadID == uploadID else { return }
            guard upload.id == uploadID, matchesAttachment(upload, record: current) else {
                throw DerbyTransportError.malformedResponse
            }
            current.serverUploadState = upload.state
            current.uploadTaskIdentifier = nil
            current.nextRetryAt = nil
            current.terminalFailure = nil
            applyUploadResponse(upload, to: &current)
            current.updatedAt = now()
            recordsByID[current.localID] = current
            try persist()
        } catch {
            guard var current = recordsByID[record.localID] else { return }
            current.uploadTaskIdentifier = nil
            applyFailure(error, to: &current)
            current.updatedAt = now()
            recordsByID[current.localID] = current
            try persist()
        }
    }

    private func reconcileUploadStatus(_ record: inout DerbyAttachmentTransferRecord) async throws -> Bool {
        guard let uploadID = record.uploadID else { return false }
        do {
            let upload = try await transport.getUpload(uploadID: uploadID)
            guard let current = recordsByID[record.localID], current.uploadID == uploadID else { return false }
            record = current
            guard upload.id == uploadID, matchesAttachment(upload, record: record) else {
                throw DerbyTransportError.malformedResponse
            }
            record.serverUploadState = upload.state
            record.uploadTaskIdentifier = nil
            record.updatedAt = now()
            switch upload.state {
            case "reserved":
                record.state = .reserved
                record.nextRetryAt = nil
                record.terminalFailure = nil
                recordsByID[record.localID] = record
                try persist()
                return true
            case "writing":
                scheduleRetryOrFail(&record)
            case "claimable":
                record.state = .claimable
                record.nextRetryAt = nil
                record.terminalFailure = nil
            case "claimed", "consumed":
                record.state = .submitted
                record.nextRetryAt = nil
                record.terminalFailure = nil
            case "write_failed":
                record.uploadID = nil
                record.reserveIdempotencyKey = nil
                scheduleRetryOrFail(&record)
            case "expired", "swept":
                record.state = .expired
                record.nextRetryAt = nil
                record.terminalFailure = "upload_expired"
            default:
                record.state = .failed
                record.nextRetryAt = nil
                record.terminalFailure = "invalid_server_state"
            }
            recordsByID[record.localID] = record
            try persist()
            return false
        } catch let error as DerbyTransportError {
            guard let current = recordsByID[record.localID], current.uploadID == uploadID else { return false }
            record = current
            if case let .api(status, code, _, _) = error,
               status == 410 || (status == 404 && code == .notFound) {
                record.state = .expired
                record.nextRetryAt = nil
                record.uploadTaskIdentifier = nil
                record.terminalFailure = "upload_expired"
                record.updatedAt = now()
                recordsByID[record.localID] = record
                try persist()
                return false
            }
            throw error
        }
    }

    private func matchesAttachment(_ upload: DerbyUploadView, record: DerbyAttachmentTransferRecord) -> Bool {
        upload.filename == record.attachment.filename &&
            upload.mediaType == record.attachment.mediaType &&
            upload.sizeBytes == record.attachment.byteCount
    }

    private func applyReserveResponse(_ upload: DerbyUploadView, to record: inout DerbyAttachmentTransferRecord) {
        switch upload.state {
        case "reserved":
            record.state = .reserved
        case "writing":
            scheduleRetryOrFail(&record)
        case "claimable":
            record.state = .claimable
        case "expired", "swept":
            record.state = .expired
            record.terminalFailure = "upload_expired"
        default:
            record.state = .failed
            record.nextRetryAt = nil
            record.uploadTaskIdentifier = nil
            record.terminalFailure = "invalid_server_state"
        }
    }

    private func applyUploadResponse(_ upload: DerbyUploadView, to record: inout DerbyAttachmentTransferRecord) {
        switch upload.state {
        case "claimable":
            record.state = .claimable
        case "expired", "swept":
            record.state = .expired
            record.terminalFailure = "upload_expired"
        case "write_failed":
            record.uploadID = nil
            record.reserveIdempotencyKey = nil
            scheduleRetryOrFail(&record)
        default:
            record.state = .failed
            record.nextRetryAt = nil
            record.uploadTaskIdentifier = nil
            record.terminalFailure = "invalid_server_state"
        }
    }

    private func applyFailure(_ error: Error, to record: inout DerbyAttachmentTransferRecord) {
        let transportError = (error as? DerbyTransportError) ?? .network
        switch transportError {
        case .api(_, let code, _, _) where code == .capabilityUnavailable:
            record.state = .capability_unavailable
            record.nextRetryAt = nil
            record.uploadTaskIdentifier = nil
            record.terminalFailure = "capability_unavailable"
        case .api(_, let code, _, _) where code == .uploadExpired:
            record.state = .expired
            record.nextRetryAt = nil
            record.uploadTaskIdentifier = nil
            record.terminalFailure = "upload_expired"
        default:
            scheduleRetryOrFail(&record)
        }
    }

    private func scheduleRetryOrFail(_ record: inout DerbyAttachmentTransferRecord) {
        let failedAttempts = min(record.attemptCount + 1, retryPolicy.maxAttempts)
        record.attemptCount = failedAttempts
        record.uploadTaskIdentifier = nil
        if failedAttempts >= retryPolicy.maxAttempts {
            record.state = .failed
            record.nextRetryAt = nil
            record.terminalFailure = "retry_limit_exceeded"
        } else {
            record.state = .retry_waiting
            record.nextRetryAt = now().addingTimeInterval(retryPolicy.delay(for: failedAttempts))
            record.terminalFailure = nil
        }
    }

    private func handleBackgroundEvent(_ event: DerbyAttachmentBackgroundEvent) async {
        switch event {
        case let .taskStarted(uploadID, taskIdentifier):
            guard var record = recordForUploadID(uploadID),
                  record.state == .uploading,
                  record.uploadTaskIdentifier == nil || record.uploadTaskIdentifier == taskIdentifier else { return }
            record.uploadTaskIdentifier = taskIdentifier
            record.nextRetryAt = nil
            record.updatedAt = now()
            recordsByID[record.localID] = record
            try? persist()
        case let .taskFinished(uploadID, taskIdentifier, result):
            guard var record = recordForUploadID(uploadID),
                  record.state == .uploading,
                  record.uploadTaskIdentifier == nil || record.uploadTaskIdentifier == taskIdentifier else { return }
            record.uploadTaskIdentifier = nil
            switch result {
            case let .success(upload):
                guard upload.id == uploadID, matchesAttachment(upload, record: record) else {
                    applyFailure(DerbyTransportError.malformedResponse, to: &record)
                    break
                }
                record.serverUploadState = upload.state
                applyUploadResponse(upload, to: &record)
            case let .failure(error):
                applyFailure(error, to: &record)
            }
            record.updatedAt = now()
            recordsByID[record.localID] = record
            do {
                try persist()
            } catch {
                record.state = .failed
                record.nextRetryAt = nil
                record.uploadTaskIdentifier = nil
                record.terminalFailure = "state_persistence_failed"
                recordsByID[record.localID] = record
            }
            scheduleNextRetryIfNeeded()
        }
    }

    private func cleanupSubmittedRecords() throws {
        let submitted = recordsByID.values.filter { $0.state == .submitted }
        guard !submitted.isEmpty else { return }
        let originalRecords = recordsByID
        for record in submitted { recordsByID.removeValue(forKey: record.localID) }
        do {
            try persist()
            for record in submitted { try? fileManager.removeItem(at: record.attachment.stagedFileURL) }
        } catch {
            recordsByID = originalRecords
            throw error
        }
    }

    private func scheduleNextRetryIfNeeded() {
        retryTask?.cancel()
        retryTask = nil
        guard automaticallySchedulesRetries,
              supportsBackgroundRecovery,
              let retryAt = recordsByID.values.compactMap(\.nextRetryAt).min() else { return }
        let delay = max(0, retryAt.timeIntervalSince(now()))
        retryTask = Task { [weak self] in
            if delay > 0 {
                try? await Task.sleep(nanoseconds: UInt64(min(delay, 86_400) * 1_000_000_000))
            } else {
                await Task.yield()
            }
            guard !Task.isCancelled, let self else { return }
            try? await self.resume()
        }
    }

    private func recordForUploadID(_ uploadID: String) -> DerbyAttachmentTransferRecord? {
        recordsByID.values.first { $0.uploadID == uploadID }
    }

    private func persist() throws {
        try storage.saveTransfers(Array(recordsByID.values))
    }

    private func nextReserveIdempotencyKey() -> String {
        "att_\(UUID().uuidString.replacingOccurrences(of: "-", with: "").lowercased())"
    }

    private static func normalizeForLoad(
        _ record: DerbyAttachmentTransferRecord,
        stateDirectory: URL,
        maxUploadBytes: Int64,
        retryPolicy: DerbyAttachmentRetryPolicy,
        supportsBackgroundRecovery: Bool,
        now: Date
    ) -> DerbyAttachmentTransferRecord {
        var value = record
        value.updatedAt = max(value.updatedAt, value.createdAt)
        if value.attachment.draftConversationID?.hasPrefix("local_") == true {
            value = value.reassigningDraft(to: nil, updatedAt: now)
        }

        if !isSafeStagedFile(value.attachment, expectedSize: value.attachment.byteCount, stateDirectory: stateDirectory, maxUploadBytes: maxUploadBytes) {
            markFailedStagedFile(&value, updatedAt: now)
            return value
        }

        if value.attemptCount >= retryPolicy.maxAttempts && !value.isTerminal {
            value.state = .failed
            value.nextRetryAt = nil
            value.uploadTaskIdentifier = nil
            value.terminalFailure = "retry_limit_exceeded"
            return value
        }

        switch value.state {
        case .reserving:
            value.state = .retry_waiting
            value.nextRetryAt = now
            value.uploadTaskIdentifier = nil
            value.terminalFailure = nil
        case .reserved where value.uploadID == nil:
            value.state = .failed
            value.nextRetryAt = nil
            value.uploadTaskIdentifier = nil
            value.terminalFailure = "invalid_persisted_state"
        case .uploading:
            if value.uploadID == nil {
                value.state = .failed
                value.nextRetryAt = nil
                value.uploadTaskIdentifier = nil
                value.terminalFailure = "invalid_persisted_state"
            } else if !supportsBackgroundRecovery {
                value.state = .retry_waiting
                value.nextRetryAt = now
                value.uploadTaskIdentifier = nil
                value.terminalFailure = nil
            }
        case .retry_waiting:
            if value.nextRetryAt == nil {
                value.nextRetryAt = now
            }
            value.uploadTaskIdentifier = nil
        case .staged:
            value.nextRetryAt = nil
            value.uploadTaskIdentifier = nil
            value.terminalFailure = nil
        case .claimable, .expired, .failed, .capability_unavailable, .submitted:
            value.nextRetryAt = nil
            value.uploadTaskIdentifier = nil
        case .reserved:
            value.nextRetryAt = nil
            value.uploadTaskIdentifier = nil
            value.terminalFailure = nil
        }
        return value
    }

    private static func markFailedStagedFile(_ record: inout DerbyAttachmentTransferRecord, updatedAt: Date) {
        record.state = .failed
        record.nextRetryAt = nil
        record.uploadTaskIdentifier = nil
        record.terminalFailure = "staged_file_unavailable"
        record.updatedAt = updatedAt
    }

    private func markFailedStagedFile(_ record: inout DerbyAttachmentTransferRecord) {
        Self.markFailedStagedFile(&record, updatedAt: now())
    }

    private static func isSafeStagedFile(
        _ attachment: DerbyPreparedAttachment,
        expectedSize: Int64,
        stateDirectory: URL,
        maxUploadBytes: Int64
    ) -> Bool {
        let stagedRootURL = stateDirectory.appendingPathComponent("staged", isDirectory: true).standardizedFileURL
        guard let rootInfo = derbyLstat(stagedRootURL),
              derbyIsDirectory(rootInfo),
              rootInfo.st_uid == getuid(),
              rootInfo.st_mode & 0o777 == 0o700 else { return false }
        let stagedFileURL = attachment.stagedFileURL.standardizedFileURL
        guard stagedFileURL.deletingLastPathComponent().path == stagedRootURL.path else { return false }
        guard let info = derbyLstat(stagedFileURL),
              derbyIsRegular(info),
              info.st_uid == getuid(),
              info.st_mode & 0o777 == 0o600,
              info.st_size == expectedSize,
              expectedSize > 0,
              expectedSize <= maxUploadBytes else {
            return false
        }
        return true
    }

    private func isSafeStagedFile(_ attachment: DerbyPreparedAttachment, expectedSize: Int64) -> Bool {
        Self.isSafeStagedFile(attachment, expectedSize: expectedSize, stateDirectory: stateDirectory, maxUploadBytes: maxUploadBytes)
    }
}

private extension NSLock {
    func withLock<T>(_ body: () -> T) -> T {
        lock()
        defer { unlock() }
        return body()
    }
}
