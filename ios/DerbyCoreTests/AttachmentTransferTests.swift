import Foundation
import XCTest
@testable import DerbyCore

private func createTempDirectory(name: String) throws -> URL {
    let directory = FileManager.default.temporaryDirectory
        .appendingPathComponent("DerbyAttachmentTransferTests\(name)-\(UUID().uuidString)", isDirectory: true)
    try? FileManager.default.removeItem(at: directory)
    try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
    return directory
}

private func eventually(_ condition: @escaping () async -> Bool) async throws {
    for _ in 0..<1_000 {
        if await condition() { return }
        await Task.yield()
    }
    throw DerbyTransportError.network
}

private func writeFile(at url: URL, byteCount: Int64) throws {
    let buffer = Data(repeating: 0xAB, count: 32_768)
    try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
    try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.deletingLastPathComponent().path)
    _ = FileManager.default.createFile(atPath: url.path, contents: nil, attributes: [.posixPermissions: 0o600])
    try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: url.path)
    let handle = try FileHandle(forWritingTo: url)
    defer { try? handle.close() }

    var remaining = byteCount
    while remaining > 0 {
        let chunk = Int64(buffer.count)
        if remaining >= chunk {
            try handle.write(contentsOf: buffer)
            remaining -= chunk
        } else {
            try handle.write(contentsOf: buffer.prefix(Int(remaining)))
            remaining = 0
        }
    }
}

private func testUploadView(state: String, uploadID: String = "upl_aaaaaaaaaaaaaaaaaaaa", sizeBytes: Int64 = 10, filename: String = "fixture.txt", mediaType: String = "text/plain") -> DerbyUploadView {
    DerbyUploadView(
        id: uploadID,
        filename: filename,
        mediaType: mediaType,
        sizeBytes: sizeBytes,
        state: state,
        createdAt: "2026-01-01T00:00:00Z",
        expiresAt: "2026-01-02T00:00:00Z",
        sha256: nil,
        mediaID: nil,
        claimedByJobID: nil
    )
}

private final class ScriptedAttachmentTransport: DerbyAttachmentTransport {
    private let reserveSequence: [Result<DerbyUploadView, Error>]
    private let statusSequence: [Result<DerbyUploadView, Error>]
    private let uploadSequence: [Result<DerbyUploadView, Error>]
    private let lock = NSLock()
    private var reserveIndex = 0
    private var statusIndex = 0
    private var uploadIndex = 0

    private(set) var reserveCalls = 0
    private(set) var statusCalls = 0
    private(set) var uploadCalls = 0

    init(
        reserveSequence: [Result<DerbyUploadView, Error>] = [.success(testUploadView(state: "reserved"))],
        statusSequence: [Result<DerbyUploadView, Error>] = [.success(testUploadView(state: "reserved"))],
        uploadSequence: [Result<DerbyUploadView, Error>] = [.success(testUploadView(state: "claimable"))]
    ) {
        self.reserveSequence = reserveSequence
        self.statusSequence = statusSequence
        self.uploadSequence = uploadSequence
    }

    func reserveUpload(filename: String, mediaType: String, sizeBytes: Int64, idempotencyKey: String) async throws -> DerbyUploadView {
        _ = filename
        _ = mediaType
        _ = sizeBytes
        _ = idempotencyKey
        let result = lock.withLock { () -> Result<DerbyUploadView, Error> in
            reserveCalls += 1
            let index = min(reserveIndex, reserveSequence.count - 1)
            reserveIndex += 1
            return reserveSequence[index]
        }
        return try result.get()
    }

    func getUpload(uploadID: String) async throws -> DerbyUploadView {
        _ = uploadID
        let result = lock.withLock { () -> Result<DerbyUploadView, Error> in
            statusCalls += 1
            let index = min(statusIndex, statusSequence.count - 1)
            statusIndex += 1
            return statusSequence[index]
        }
        return try result.get()
    }

    func putUploadContent(uploadID: String, fileURL: URL, expectedSizeBytes: Int64) async throws -> DerbyUploadView {
        _ = uploadID
        _ = fileURL
        _ = expectedSizeBytes
        let result = lock.withLock { () -> Result<DerbyUploadView, Error> in
            uploadCalls += 1
            let index = min(uploadIndex, uploadSequence.count - 1)
            uploadIndex += 1
            return uploadSequence[index]
        }
        return try result.get()
    }
}

private final class RecoveringBackgroundTransport: DerbyAttachmentBackgroundTransport {
    var backgroundEventHandler: (@Sendable (DerbyAttachmentBackgroundEvent) -> Void)?

    private let snapshots: [DerbyBackgroundUploadTaskSnapshot]
    private let lock = NSLock()
    private(set) var reserveCalls = 0
    private(set) var uploadCalls = 0
    private(set) var cancelledUploadIDs: [String] = []

    init(snapshots: [DerbyBackgroundUploadTaskSnapshot]) {
        self.snapshots = snapshots
    }

    func reserveUpload(filename: String, mediaType: String, sizeBytes: Int64, idempotencyKey: String) async throws -> DerbyUploadView {
        _ = filename
        _ = mediaType
        _ = sizeBytes
        _ = idempotencyKey
        lock.withLock { reserveCalls += 1 }
        return testUploadView(state: "reserved", sizeBytes: sizeBytes)
    }

    func getUpload(uploadID: String) async throws -> DerbyUploadView {
        testUploadView(state: "reserved", uploadID: uploadID)
    }

    func putUploadContent(uploadID: String, fileURL: URL, expectedSizeBytes: Int64) async throws -> DerbyUploadView {
        _ = fileURL
        lock.withLock { uploadCalls += 1 }
        return testUploadView(state: "claimable", uploadID: uploadID, sizeBytes: expectedSizeBytes)
    }

    func recoverBackgroundUploadTasks() async -> [DerbyBackgroundUploadTaskSnapshot] {
        snapshots
    }

    func cancelBackgroundUpload(uploadID: String) async {
        lock.withLock { cancelledUploadIDs.append(uploadID) }
    }

    func emitCompletion(uploadID: String, taskIdentifier: Int, result: Result<DerbyUploadView, DerbyTransportError>) {
        backgroundEventHandler?(.taskFinished(uploadID: uploadID, taskIdentifier: taskIdentifier, result: result))
    }
}

private final class MutableClock {
    var now: Date

    init(_ now: Date = Date()) {
        self.now = now
    }

    func tick(_ interval: TimeInterval) {
        now = now.addingTimeInterval(interval)
    }
}

private extension NSLock {
    func withLock<T>(_ body: () -> T) -> T {
        lock()
        defer { unlock() }
        return body()
    }
}

final class AttachmentTransferTests: XCTestCase {
    func testStagingEnforcesRegularPrivateAndBounded() throws {
        let directory = try createTempDirectory(name: "staging")
        let sourceURL = directory.appendingPathComponent("source.bin")
        try writeFile(at: sourceURL, byteCount: 32)

        let validSource = DerbyAttachmentSource(
            localID: "local-1",
            kind: .document,
            sourceFileURL: sourceURL,
            filename: "source report.bin",
            mediaType: "APPLICATION/OCTET-STREAM",
            byteCount: 32
        )
        let stagedDir = directory.appendingPathComponent("staged", isDirectory: true)
        let prepared = try DerbyAttachmentStager(stage: validSource, to: stagedDir, fileManager: .default)

        let attributes = try FileManager.default.attributesOfItem(atPath: prepared.stagedFileURL.path)
        XCTAssertEqual((attributes[.posixPermissions] as? NSNumber).map { Int(truncating: $0) & 0o777 }, 0o600)
        let stagedValues = try prepared.stagedFileURL.resourceValues(forKeys: [.isRegularFileKey, .fileSizeKey])
        XCTAssertEqual(stagedValues.isRegularFile, true)
        XCTAssertEqual(Int64(stagedValues.fileSize ?? -1), 32)
        XCTAssertEqual(prepared.filename, "source_report.bin")
        XCTAssertEqual(prepared.mediaType, "application/octet-stream")

        let hugeURL = directory.appendingPathComponent("huge.bin")
        try writeFile(at: hugeURL, byteCount: DerbyAttachmentTransferConstants.maxUploadBytes + 1)
        let hugeSource = DerbyAttachmentSource(
            localID: "local-2",
            kind: .document,
            sourceFileURL: hugeURL,
            filename: "huge.bin",
            mediaType: "application/octet-stream",
            byteCount: DerbyAttachmentTransferConstants.maxUploadBytes + 1
        )
        XCTAssertThrowsError(try DerbyAttachmentStager(stage: hugeSource, to: stagedDir, fileManager: .default))

        let zeroURL = directory.appendingPathComponent("zero.bin")
        try writeFile(at: zeroURL, byteCount: 0)
        let zeroSource = DerbyAttachmentSource(
            localID: "local-3",
            kind: .document,
            sourceFileURL: zeroURL,
            filename: "zero.bin",
            mediaType: "application/octet-stream",
            byteCount: 0
        )
        XCTAssertThrowsError(try DerbyAttachmentStager(stage: zeroSource, to: stagedDir, fileManager: .default))

        let linkURL = directory.appendingPathComponent("link.bin")
        try FileManager.default.createSymbolicLink(at: linkURL, withDestinationURL: sourceURL)
        let linkSource = DerbyAttachmentSource(
            localID: "local-4",
            kind: .document,
            sourceFileURL: linkURL,
            filename: "link.bin",
            mediaType: "application/octet-stream",
            byteCount: 32
        )
        XCTAssertThrowsError(try DerbyAttachmentStager(stage: linkSource, to: stagedDir, fileManager: .default))

        let shortSource = DerbyAttachmentSource(
            localID: "local-short",
            kind: .document,
            sourceFileURL: sourceURL,
            filename: "short.bin",
            mediaType: "application/octet-stream",
            byteCount: 31
        )
        XCTAssertThrowsError(try DerbyAttachmentStager(stage: shortSource, to: stagedDir, fileManager: .default))

        let dirAsSource = directory.appendingPathComponent("dir", isDirectory: true)
        try FileManager.default.createDirectory(at: dirAsSource, withIntermediateDirectories: true)
        let invalidSource = DerbyAttachmentSource(
            localID: "local-5",
            kind: .document,
            sourceFileURL: dirAsSource,
            filename: "dir",
            mediaType: "application/octet-stream",
            byteCount: 1
        )
        XCTAssertThrowsError(try DerbyAttachmentStager(stage: invalidSource, to: stagedDir, fileManager: .default))
    }

    func testAtomicStateStorePersistsAndRejectsMalformedData() throws {
        let directory = try createTempDirectory(name: "store")
        let store = try DerbyAttachmentTransferFileStore(directoryURL: directory)

        let stagedDirectory = directory.appendingPathComponent("staged", isDirectory: true)
        try FileManager.default.createDirectory(at: stagedDirectory, withIntermediateDirectories: true)
        let stagedFile = stagedDirectory.appendingPathComponent("saved-file")
        try writeFile(at: stagedFile, byteCount: 1)

        let prepared = DerbyPreparedAttachment(
            localID: "local-store",
            kind: .document,
            stagedFileURL: stagedFile,
            filename: "saved-file",
            mediaType: "text/plain",
            byteCount: 1
        )
        let persistedAt = Date(timeIntervalSince1970: 1_000)
        let record = DerbyAttachmentTransferRecord(
            localID: prepared.localID,
            attachment: prepared,
            state: .staged,
            createdAt: persistedAt,
            updatedAt: persistedAt
        )
        try store.saveTransfers([record])

        let loaded = try store.loadTransfers()
        XCTAssertEqual(loaded, [record])

        let stateFile = directory.appendingPathComponent(DerbyAttachmentTransferConstants.stateFileName)
        let directoryAttributes = try FileManager.default.attributesOfItem(atPath: directory.path)
        let fileAttributes = try FileManager.default.attributesOfItem(atPath: stateFile.path)
        XCTAssertEqual((directoryAttributes[.posixPermissions] as? NSNumber).map { Int(truncating: $0) & 0o777 }, 0o700)
        XCTAssertEqual((fileAttributes[.posixPermissions] as? NSNumber).map { Int(truncating: $0) & 0o777 }, 0o600)

        try "not-json".data(using: .utf8)!.write(to: stateFile)
        XCTAssertThrowsError(try store.loadTransfers())
    }

    func testStateStoreRejectsDuplicateUploadIDs() throws {
        let directory = try createTempDirectory(name: "duplicate-upload")
        let store = try DerbyAttachmentTransferFileStore(directoryURL: directory)
        var records: [DerbyAttachmentTransferRecord] = []
        for index in 0..<2 {
            let file = directory.appendingPathComponent("staged-\(index)")
            try writeFile(at: file, byteCount: 10)
            let prepared = DerbyPreparedAttachment(
                localID: "duplicate-\(index)",
                kind: .document,
                stagedFileURL: file,
                filename: "duplicate-\(index).bin",
                mediaType: "application/octet-stream",
                byteCount: 10
            )
            records.append(DerbyAttachmentTransferRecord(
                localID: prepared.localID,
                attachment: prepared,
                state: .reserved,
                uploadID: "upl_aaaaaaaaaaaaaaaaaaaa",
                serverUploadState: "reserved",
                createdAt: Date(timeIntervalSince1970: Double(1_000 + index)),
                updatedAt: Date(timeIntervalSince1970: Double(1_000 + index))
            ))
        }
        XCTAssertThrowsError(try store.saveTransfers(records))
    }

    func testSubmittedAttachmentsAreCleanedUpAsOnePersistedBatch() async throws {
        let directory = try createTempDirectory(name: "submitted-batch")
        let stagedDirectory = directory.appendingPathComponent("staged", isDirectory: true)
        try FileManager.default.createDirectory(at: stagedDirectory, withIntermediateDirectories: true)
        var records: [DerbyAttachmentTransferRecord] = []
        for (index, uploadID) in ["upl_aaaaaaaaaaaaaaaa", "upl_bbbbbbbbbbbbbbbb"].enumerated() {
            let file = stagedDirectory.appendingPathComponent("submitted-\(index)")
            try writeFile(at: file, byteCount: 10)
            let prepared = DerbyPreparedAttachment(
                localID: "submitted-\(index)",
                kind: .document,
                stagedFileURL: file,
                filename: "submitted-\(index).bin",
                mediaType: "application/octet-stream",
                byteCount: 10
            )
            records.append(DerbyAttachmentTransferRecord(
                localID: prepared.localID,
                attachment: prepared,
                state: .claimable,
                uploadID: uploadID,
                serverUploadState: "claimable",
                createdAt: Date(timeIntervalSince1970: Double(1_000 + index)),
                updatedAt: Date(timeIntervalSince1970: Double(1_000 + index))
            ))
        }
        let store = try DerbyAttachmentTransferFileStore(directoryURL: directory)
        try store.saveTransfers(records)
        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: ScriptedAttachmentTransport(),
            storage: store
        )

        try await coordinator.markSubmitted(localIDs: records.map(\.localID))

        let remaining = await coordinator.list()
        XCTAssertTrue(remaining.isEmpty)
        XCTAssertTrue(try store.loadTransfers().isEmpty)
        XCTAssertTrue(records.allSatisfy { !FileManager.default.fileExists(atPath: $0.attachment.stagedFileURL.path) })
    }

    func testDraftAssociationPersistsAcrossRelaunchAndEnforcesTenAttachmentLimit() async throws {
        let directory = try createTempDirectory(name: "draft-association")
        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: ScriptedAttachmentTransport()
        )
        let sourceURL = directory.appendingPathComponent("draft-source.bin")
        try writeFile(at: sourceURL, byteCount: 10)
        let firstConversationID = "conv_aaaaaaaaaaaaaaaa"
        let secondConversationID = "conv_bbbbbbbbbbbbbbbb"

        for index in 0..<10 {
            let source = DerbyAttachmentSource(
                localID: "draft-\(index)",
                kind: .document,
                sourceFileURL: sourceURL,
                filename: "draft-\(index).bin",
                mediaType: "application/octet-stream",
                byteCount: 10,
                draftConversationID: firstConversationID
            )
            _ = try await coordinator.enqueue(source: source)
        }

        do {
            _ = try await coordinator.enqueue(source: DerbyAttachmentSource(
                localID: "draft-overflow",
                kind: .document,
                sourceFileURL: sourceURL,
                filename: "overflow.bin",
                mediaType: "application/octet-stream",
                byteCount: 10,
                draftConversationID: firstConversationID
            ))
            XCTFail("expected ten-attachment limit")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .invalidRequest)
        }

        try await coordinator.reassignDraft(from: firstConversationID, to: secondConversationID)
        let records = try DerbyAttachmentTransferFileStore(directoryURL: directory).loadTransfers()
        XCTAssertEqual(records.count, 10)
        XCTAssertTrue(records.allSatisfy { $0.attachment.draftConversationID == secondConversationID })
    }

    func testRetryBackoffSequenceIsBounded() {
        let policy = DerbyAttachmentRetryPolicy()
        XCTAssertEqual((1...5).map(policy.delay(for:)), [1, 2, 4, 8, 16])
        XCTAssertTrue(policy.isBounded)
    }

    func testRetryStopsAtFiveFailedRequests() async throws {
        let directory = try createTempDirectory(name: "retry")
        let transport = ScriptedAttachmentTransport(
            reserveSequence: Array(repeating: .failure(DerbyTransportError.network), count: 8),
            uploadSequence: Array(repeating: .failure(DerbyTransportError.network), count: 8)
        )
        let clock = MutableClock(Date(timeIntervalSince1970: 1_000))
        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: transport,
            retryPolicy: DerbyAttachmentRetryPolicy(),
            now: { clock.now }
        )

        let sourceURL = directory.appendingPathComponent("small.bin")
        try writeFile(at: sourceURL, byteCount: 10)
        let source = DerbyAttachmentSource(
            localID: "retry-local",
            kind: .document,
            sourceFileURL: sourceURL,
            filename: "small.bin",
            mediaType: "application/octet-stream",
            byteCount: 10
        )
        _ = try await coordinator.enqueue(source: source)

        for expectedAttempt in 1...5 {
            let before = clock.now
            try await coordinator.resume()
            let records = await coordinator.list()
            let record = try XCTUnwrap(records.first { $0.localID == source.localID })
            if expectedAttempt < 5 {
                XCTAssertEqual(record.state, .retry_waiting)
                XCTAssertEqual(record.attemptCount, expectedAttempt)
                XCTAssertEqual(record.nextRetryAt, before.addingTimeInterval(DerbyAttachmentRetryPolicy().delay(for: expectedAttempt)))
                clock.tick(30)
            } else {
                XCTAssertEqual(record.state, .failed)
                XCTAssertEqual(record.attemptCount, 5)
                XCTAssertEqual(record.terminalFailure, "retry_limit_exceeded")
                XCTAssertNil(record.nextRetryAt)
            }
        }
        XCTAssertEqual(transport.reserveCalls, 5)
        XCTAssertEqual(transport.uploadCalls, 0)
    }

    func testRelaunchWithoutBackgroundTransportNormalizesUploadingToRetryWaiting() async throws {
        let directory = try createTempDirectory(name: "relaunch-retry")
        let transport = ScriptedAttachmentTransport(
            statusSequence: [.success(testUploadView(state: "reserved", sizeBytes: 11, filename: "relaunch.bin", mediaType: "application/octet-stream"))],
            uploadSequence: [.success(testUploadView(state: "claimable", sizeBytes: 11, filename: "relaunch.bin", mediaType: "application/octet-stream"))]
        )
        let store = try DerbyAttachmentTransferFileStore(directoryURL: directory)

        let stagedDirectory = directory.appendingPathComponent("staged", isDirectory: true)
        try FileManager.default.createDirectory(at: stagedDirectory, withIntermediateDirectories: true)
        let stagedFile = stagedDirectory.appendingPathComponent("relaunch-file")
        try writeFile(at: stagedFile, byteCount: 11)
        let prepared = DerbyPreparedAttachment(
            localID: "upload-1",
            kind: .document,
            stagedFileURL: stagedFile,
            filename: "relaunch.bin",
            mediaType: "application/octet-stream",
            byteCount: 11,
            draftConversationID: "local_provisional"
        )
        let stale = DerbyAttachmentTransferRecord(
            localID: prepared.localID,
            attachment: prepared,
            state: .uploading,
            uploadID: "upl_aaaaaaaaaaaaaaaaaaaa",
            createdAt: Date(),
            updatedAt: Date()
        )
        try store.saveTransfers([stale])

        let reloadedCoordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: transport,
            storage: store
        )

        let initialRecords = await reloadedCoordinator.list()
        let initial = try XCTUnwrap(initialRecords.first { $0.localID == "upload-1" })
        XCTAssertEqual(initial.state, .retry_waiting)
        XCTAssertNil(initial.attachment.draftConversationID)

        try await reloadedCoordinator.resume()
        let finalRecords = await reloadedCoordinator.list()
        let final = try XCTUnwrap(finalRecords.first { $0.localID == "upload-1" })
        XCTAssertEqual(final.state, .claimable)
        XCTAssertEqual(transport.uploadCalls, 1)
    }

    func testReplayedWritingReservationWaitsForStatusInsteadOfStartingDuplicatePut() async throws {
        let directory = try createTempDirectory(name: "reserve-writing")
        let sourceURL = directory.appendingPathComponent("writing-source.bin")
        try writeFile(at: sourceURL, byteCount: 10)
        let clock = MutableClock(Date(timeIntervalSince1970: 1_000))
        let transport = ScriptedAttachmentTransport(
            reserveSequence: [.success(testUploadView(state: "writing", filename: "writing.bin", mediaType: "application/octet-stream"))]
        )
        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: transport,
            now: { clock.now }
        )
        _ = try await coordinator.enqueue(source: DerbyAttachmentSource(
            localID: "writing-local",
            kind: .document,
            sourceFileURL: sourceURL,
            filename: "writing.bin",
            mediaType: "application/octet-stream",
            byteCount: 10
        ))

        try await coordinator.resume()

        let records = await coordinator.list()
        let record = try XCTUnwrap(records.first)
        XCTAssertEqual(record.state, .retry_waiting)
        XCTAssertEqual(record.serverUploadState, "writing")
        XCTAssertEqual(record.attemptCount, 1)
        XCTAssertEqual(record.nextRetryAt, clock.now.addingTimeInterval(1))
        XCTAssertEqual(transport.reserveCalls, 1)
        XCTAssertEqual(transport.statusCalls, 0)
        XCTAssertEqual(transport.uploadCalls, 0)
    }

    func testWriteFailedStatusConsumesRetryBudgetBeforeNewReservation() async throws {
        let directory = try createTempDirectory(name: "status-write-failed")
        let stagedDirectory = directory.appendingPathComponent("staged", isDirectory: true)
        try FileManager.default.createDirectory(at: stagedDirectory, withIntermediateDirectories: true)
        let stagedFile = stagedDirectory.appendingPathComponent("write-failed-file")
        try writeFile(at: stagedFile, byteCount: 10)
        let prepared = DerbyPreparedAttachment(
            localID: "write-failed-1",
            kind: .document,
            stagedFileURL: stagedFile,
            filename: "write-failed.bin",
            mediaType: "application/octet-stream",
            byteCount: 10
        )
        let clock = MutableClock(Date(timeIntervalSince1970: 1_000))
        let stale = DerbyAttachmentTransferRecord(
            localID: prepared.localID,
            attachment: prepared,
            state: .reserved,
            uploadID: "upl_aaaaaaaaaaaaaaaaaaaa",
            serverUploadState: "writing",
            createdAt: clock.now,
            updatedAt: clock.now
        )
        let store = try DerbyAttachmentTransferFileStore(directoryURL: directory)
        try store.saveTransfers([stale])
        let transport = ScriptedAttachmentTransport(
            statusSequence: [.success(testUploadView(state: "write_failed", filename: "write-failed.bin", mediaType: "application/octet-stream"))]
        )
        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: transport,
            storage: store,
            now: { clock.now }
        )

        try await coordinator.resume()

        let records = await coordinator.list()
        let record = try XCTUnwrap(records.first)
        XCTAssertEqual(record.state, .retry_waiting)
        XCTAssertEqual(record.attemptCount, 1)
        XCTAssertEqual(record.nextRetryAt, clock.now.addingTimeInterval(1))
        XCTAssertNil(record.uploadID)
        XCTAssertNil(record.reserveIdempotencyKey)
        XCTAssertEqual(transport.statusCalls, 1)
        XCTAssertEqual(transport.reserveCalls, 0)
        XCTAssertEqual(transport.uploadCalls, 0)
    }

    func testRelaunchReconcilesClaimableStatusWithoutDuplicatePut() async throws {
        let directory = try createTempDirectory(name: "relaunch-claimable")
        let stagedDirectory = directory.appendingPathComponent("staged", isDirectory: true)
        try FileManager.default.createDirectory(at: stagedDirectory, withIntermediateDirectories: true)
        let stagedFile = stagedDirectory.appendingPathComponent("claimable-file")
        try writeFile(at: stagedFile, byteCount: 10)
        let prepared = DerbyPreparedAttachment(
            localID: "claimable-1",
            kind: .document,
            stagedFileURL: stagedFile,
            filename: "claimable.bin",
            mediaType: "application/octet-stream",
            byteCount: 10
        )
        let stale = DerbyAttachmentTransferRecord(
            localID: prepared.localID,
            attachment: prepared,
            state: .reserved,
            uploadID: "upl_aaaaaaaaaaaaaaaaaaaa",
            serverUploadState: "reserved",
            createdAt: Date(timeIntervalSince1970: 1_000),
            updatedAt: Date(timeIntervalSince1970: 1_000)
        )
        let store = try DerbyAttachmentTransferFileStore(directoryURL: directory)
        try store.saveTransfers([stale])
        let transport = ScriptedAttachmentTransport(
            statusSequence: [.success(testUploadView(state: "claimable", filename: "claimable.bin", mediaType: "application/octet-stream"))],
            uploadSequence: [.failure(DerbyTransportError.network)]
        )
        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: transport,
            storage: store
        )

        try await coordinator.resume()
        let records = await coordinator.list()
        XCTAssertEqual(records.first?.state, .claimable)
        XCTAssertEqual(transport.statusCalls, 1)
        XCTAssertEqual(transport.uploadCalls, 0)
    }

    func testStatusRefreshSurfacesExpiredUploadWithoutPut() async throws {
        let directory = try createTempDirectory(name: "status-expired")
        let sourceURL = directory.appendingPathComponent("expired-source.bin")
        try writeFile(at: sourceURL, byteCount: 10)
        let transport = ScriptedAttachmentTransport(
            reserveSequence: [.success(testUploadView(state: "reserved", filename: "expired.bin", mediaType: "application/octet-stream"))],
            statusSequence: [.success(testUploadView(state: "expired", filename: "expired.bin", mediaType: "application/octet-stream"))]
        )
        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: transport
        )
        _ = try await coordinator.enqueue(source: DerbyAttachmentSource(
            localID: "expired-local",
            kind: .document,
            sourceFileURL: sourceURL,
            filename: "expired.bin",
            mediaType: "application/octet-stream",
            byteCount: 10
        ))

        try await coordinator.resume()
        let records = await coordinator.list()
        XCTAssertEqual(records.first?.state, .expired)
        XCTAssertEqual(records.first?.terminalFailure, "upload_expired")
        XCTAssertEqual(transport.uploadCalls, 0)
    }

    func testRelaunchCancelsRecoveredTaskWithoutDurableOwner() async throws {
        let directory = try createTempDirectory(name: "relaunch-ownerless")
        let transport = RecoveringBackgroundTransport(snapshots: [
            DerbyBackgroundUploadTaskSnapshot(uploadID: "upl_cccccccccccccccccccc", taskIdentifier: 99),
            DerbyBackgroundUploadTaskSnapshot(uploadID: "upl_cccccccccccccccccccc", taskIdentifier: 100),
        ])
        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: transport
        )

        try await coordinator.resume()

        XCTAssertEqual(transport.cancelledUploadIDs, ["upl_cccccccccccccccccccc"])
        let remaining = await coordinator.list()
        XCTAssertTrue(remaining.isEmpty)
    }

    func testRelaunchRecoveryReassociatesActiveBackgroundUpload() async throws {
        let directory = try createTempDirectory(name: "relaunch-active")
        let stagedDirectory = directory.appendingPathComponent("staged", isDirectory: true)
        try FileManager.default.createDirectory(at: stagedDirectory, withIntermediateDirectories: true)
        let stagedFile = stagedDirectory.appendingPathComponent("bg-file")
        try writeFile(at: stagedFile, byteCount: 10)

        let prepared = DerbyPreparedAttachment(
            localID: "upload-2",
            kind: .document,
            stagedFileURL: stagedFile,
            filename: "bg.bin",
            mediaType: "application/octet-stream",
            byteCount: 10
        )
        let record = DerbyAttachmentTransferRecord(
            localID: prepared.localID,
            attachment: prepared,
            state: .uploading,
            uploadID: "upl_bbbbbbbbbbbbbbbbbbbb",
            serverUploadState: "writing",
            attemptCount: 1,
            nextRetryAt: nil,
            uploadTaskIdentifier: 7,
            terminalFailure: nil,
            createdAt: Date(),
            updatedAt: Date()
        )
        let store = try DerbyAttachmentTransferFileStore(directoryURL: directory)
        try store.saveTransfers([record])

        let transport = RecoveringBackgroundTransport(snapshots: [
            DerbyBackgroundUploadTaskSnapshot(uploadID: "upl_bbbbbbbbbbbbbbbbbbbb", taskIdentifier: 42),
        ])
        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: transport,
            storage: store
        )

        let loadedRecords = await coordinator.list()
        let loaded = try XCTUnwrap(loadedRecords.first { $0.localID == "upload-2" })
        XCTAssertEqual(loaded.state, .uploading)

        try await coordinator.resume()
        let recoveredRecords = await coordinator.list()
        let recovered = try XCTUnwrap(recoveredRecords.first { $0.localID == "upload-2" })
        XCTAssertEqual(recovered.state, .uploading)
        XCTAssertEqual(recovered.uploadTaskIdentifier, 42)
        XCTAssertEqual(transport.uploadCalls, 0)
        XCTAssertTrue(transport.cancelledUploadIDs.isEmpty)

        transport.emitCompletion(
            uploadID: "upl_bbbbbbbbbbbbbbbbbbbb",
            taskIdentifier: 41,
            result: .success(testUploadView(state: "claimable", uploadID: "upl_bbbbbbbbbbbbbbbbbbbb", filename: "bg.bin", mediaType: "application/octet-stream"))
        )
        transport.emitCompletion(
            uploadID: "upl_bbbbbbbbbbbbbbbbbbbb",
            taskIdentifier: 42,
            result: .failure(.network)
        )
        try await eventually {
            await coordinator.list().first { $0.localID == "upload-2" }?.state == .retry_waiting
        }

        let finishedRecords = await coordinator.list()
        let finished = try XCTUnwrap(finishedRecords.first { $0.localID == "upload-2" })
        XCTAssertEqual(finished.state, .retry_waiting)
        XCTAssertEqual(finished.attemptCount, 2)
        XCTAssertNil(finished.uploadTaskIdentifier)
    }

    func testRelaunchRejectsNestedSymlinkStagedPath() async throws {
        let directory = try createTempDirectory(name: "relaunch-nested-symlink")
        let stagedDirectory = directory.appendingPathComponent("staged", isDirectory: true)
        let outsideDirectory = directory.appendingPathComponent("outside", isDirectory: true)
        try FileManager.default.createDirectory(at: stagedDirectory, withIntermediateDirectories: true)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: stagedDirectory.path)
        try FileManager.default.createDirectory(at: outsideDirectory, withIntermediateDirectories: true)
        let outsideFile = outsideDirectory.appendingPathComponent("nested-link")
        try writeFile(at: outsideFile, byteCount: 10)
        let nestedLink = stagedDirectory.appendingPathComponent("nested", isDirectory: true)
        try FileManager.default.createSymbolicLink(at: nestedLink, withDestinationURL: outsideDirectory)

        let prepared = DerbyPreparedAttachment(
            localID: "nested-link",
            kind: .document,
            stagedFileURL: nestedLink.appendingPathComponent("nested-link"),
            filename: "nested.bin",
            mediaType: "application/octet-stream",
            byteCount: 10
        )
        let record = DerbyAttachmentTransferRecord(
            localID: prepared.localID,
            attachment: prepared,
            state: .staged,
            createdAt: Date(timeIntervalSince1970: 1_000),
            updatedAt: Date(timeIntervalSince1970: 1_000)
        )
        let store = try DerbyAttachmentTransferFileStore(directoryURL: directory)
        try store.saveTransfers([record])

        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: ScriptedAttachmentTransport(),
            storage: store
        )

        let loaded = await coordinator.list()
        XCTAssertEqual(loaded.first?.state, .failed)
        XCTAssertEqual(loaded.first?.terminalFailure, "staged_file_unavailable")
    }

    func testRelaunchWithMissingStagedFileFailsExplicitly() async throws {
        let directory = try createTempDirectory(name: "relaunch-missing")
        let prepared = DerbyPreparedAttachment(
            localID: "missing-1",
            kind: .document,
            stagedFileURL: directory.appendingPathComponent("staged/missing-file"),
            filename: "missing.bin",
            mediaType: "application/octet-stream",
            byteCount: 9
        )
        let stale = DerbyAttachmentTransferRecord(
            localID: prepared.localID,
            attachment: prepared,
            state: .retry_waiting,
            uploadID: "upl_cccccccccccccccccccc",
            serverUploadState: "reserved",
            attemptCount: 2,
            nextRetryAt: Date(),
            uploadTaskIdentifier: nil,
            terminalFailure: nil,
            createdAt: Date(),
            updatedAt: Date()
        )
        let store = try DerbyAttachmentTransferFileStore(directoryURL: directory)
        try store.saveTransfers([stale])

        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: ScriptedAttachmentTransport(),
            storage: store
        )

        let loadedRecords = await coordinator.list()
        let loaded = try XCTUnwrap(loadedRecords.first { $0.localID == "missing-1" })
        XCTAssertEqual(loaded.state, .failed)
        XCTAssertEqual(loaded.terminalFailure, "staged_file_unavailable")
    }

    func testMissingCredentialSchedulesRetry() async throws {
        let directory = try createTempDirectory(name: "missing-token")
        let endpoint = try DerbyEndpoint(url: URL(string: "http://127.0.0.1:1")!, allowingFixtureLoopback: true)
        let coordinator = try DerbyBackgroundUploadCoordinator(
            endpoint: endpoint,
            tokenStore: InMemoryDerbyTokenStore(),
            stateDirectory: directory,
            automaticallySchedulesRetries: false,
            now: { Date(timeIntervalSince1970: 500) }
        )

        let sourceURL = directory.appendingPathComponent("private.bin")
        try writeFile(at: sourceURL, byteCount: 5)
        let source = DerbyAttachmentSource(
            localID: "cred-local",
            kind: .document,
            sourceFileURL: sourceURL,
            filename: "private.bin",
            mediaType: "application/octet-stream",
            byteCount: 5
        )
        _ = try await coordinator.enqueue(source: source)

        try await coordinator.resume()
        let records = await coordinator.list()
        let record = try XCTUnwrap(records.first { $0.localID == "cred-local" })
        XCTAssertEqual(record.state, .retry_waiting)
        XCTAssertEqual(record.attemptCount, 1)
        XCTAssertNotNil(record.nextRetryAt)
    }

    func testSerializedStateNeverWritesCredentials() async throws {
        let directory = try createTempDirectory(name: "credentials")
        let coordinator = try DerbyBackgroundUploadCoordinator(
            stateDirectory: directory,
            transport: ScriptedAttachmentTransport()
        )

        let sourceURL = directory.appendingPathComponent("private.bin")
        try writeFile(at: sourceURL, byteCount: 5)
        let source = DerbyAttachmentSource(
            localID: "cred-local",
            kind: .document,
            sourceFileURL: sourceURL,
            filename: "private.bin",
            mediaType: "application/octet-stream",
            byteCount: 5
        )
        _ = try await coordinator.enqueue(source: source)

        let stateURL = directory.appendingPathComponent(DerbyAttachmentTransferConstants.stateFileName)
        let stored = try String(contentsOf: stateURL, encoding: .utf8)
        XCTAssertFalse(stored.contains("Authorization"))
        XCTAssertFalse(stored.contains("Bearer "))
        XCTAssertFalse(stored.contains("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"))
    }
}
