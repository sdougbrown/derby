import Foundation
import Network
import XCTest
@testable import DerbyCore

private final class RecorderNotifier: DerbyCompletionNotifying {
    private let lock = NSLock()
    private var values: [(String, String, String)] = []

    func notifyCompletion(conversationTitle: String, jobID: String, state: String) {
        lock.lock()
        values.append((conversationTitle, jobID, state))
        lock.unlock()
    }

    var notifications: [(String, String, String)] {
        lock.lock(); defer { lock.unlock() }
        return values
    }
}

private actor Counter {
    private var value = 0

    func increment() -> Int {
        value += 1
        return value
    }

    func read() -> Int { value }
}

/// A latch: every waiter, before or after it opens, receives the same outcome.
/// Transport handlers a store re-invokes (a stream reconnecting after its test
/// ends) can wait on one gate more than once.
private actor Gate<Value> {
    private var waiters: [CheckedContinuation<Value, Error>] = []
    private var outcome: Result<Value, Error>?

    func wait() async throws -> Value {
        if let outcome {
            return try outcome.get()
        }
        return try await withCheckedThrowingContinuation { continuation in
            waiters.append(continuation)
        }
    }

    func resume(_ value: Value) {
        open(.success(value))
    }

    func fail(_ error: Error) {
        open(.failure(error))
    }

    private func open(_ result: Result<Value, Error>) {
        guard outcome == nil else { return }
        outcome = result
        let opened = waiters
        waiters = []
        for waiter in opened {
            waiter.resume(with: result)
        }
    }
}

private extension NSLock {
    func withLock<T>(_ body: () -> T) -> T {
        lock()
        defer { unlock() }
        return body()
    }
}

private final class ScriptedAttachmentManager: DerbyAttachmentManaging {
    private let lock = NSLock()
    private var recordsByID: [String: DerbyAttachmentTransferRecord] = [:]
    private(set) var submittedLocalIDs: [String] = []
    private(set) var resumeCalls = 0

    func enqueue(source: DerbyAttachmentSource) async throws -> DerbyAttachmentTransferRecord {
        let now = Date(timeIntervalSince1970: 1_000)
        let prepared = DerbyPreparedAttachment(localID: source.localID, kind: source.kind, stagedFileURL: source.sourceFileURL, filename: source.filename, mediaType: source.mediaType, byteCount: source.byteCount, draftConversationID: source.draftConversationID)
        let record = DerbyAttachmentTransferRecord(localID: source.localID, attachment: prepared, state: .claimable, uploadID: "upl_aaaaaaaaaaaaaaaaaaaa", serverUploadState: "claimable", createdAt: now, updatedAt: now)
        lock.withLock { recordsByID[record.localID] = record }
        return record
    }

    func list() async -> [DerbyAttachmentTransferRecord] {
        lock.withLock { recordsByID.values.sorted { $0.localID < $1.localID } }
    }

    func cancel(localID: String) async throws {
        lock.withLock { _ = recordsByID.removeValue(forKey: localID) }
    }

    func retry(localID: String) async throws {
        lock.withLock {
            if var record = recordsByID[localID] {
                record.state = .claimable
                record.updatedAt = Date(timeIntervalSince1970: 2_000)
                recordsByID[localID] = record
            }
        }
    }

    func markSubmitted(localIDs: [String]) async throws {
        lock.withLock {
            for localID in localIDs {
                submittedLocalIDs.append(localID)
                if var record = recordsByID[localID] {
                    record.state = .submitted
                    record.updatedAt = Date(timeIntervalSince1970: 3_000)
                    recordsByID[localID] = record
                }
            }
        }
    }

    func reassignDraft(from sourceConversationID: String?, to destinationConversationID: String?) async throws {
        lock.withLock {
            for localID in recordsByID.keys.sorted() {
                guard var record = recordsByID[localID], record.attachment.draftConversationID == sourceConversationID else { continue }
                record.attachment = DerbyPreparedAttachment(
                    localID: record.attachment.localID,
                    kind: record.attachment.kind,
                    stagedFileURL: record.attachment.stagedFileURL,
                    filename: record.attachment.filename,
                    mediaType: record.attachment.mediaType,
                    byteCount: record.attachment.byteCount,
                    draftConversationID: destinationConversationID
                )
                recordsByID[localID] = record
            }
        }
    }

    func resume() async throws {
        lock.withLock { resumeCalls += 1 }
    }
}

private final class ScriptedConversationTransport: DerbyConversationTransport {
    var capabilities: DerbyJSONValue
    var presets: DerbyJSONValue
    var conversations: DerbyJSONValue
    var conversationDetails: [String: DerbyJSONValue]
    var messages: [String: DerbyJSONValue]
    var jobs: [String: DerbyJSONValue]
    var getConversationHandler: ((String) async throws -> DerbyJSONValue)?
    var messagesHandler: ((String, Int?, String?) async throws -> DerbyJSONValue)?
    var jobsHandler: ((String, Int?, String?) async throws -> DerbyJSONValue)?
    var createConversationHandler: ((String?, DerbyConversationSelectionView, String?) async throws -> DerbyJSONValue)?
    var createJobHandler: ((String, String?, [String], DerbyCreateJobOverridesBody?, String?) async throws -> DerbyJSONValue)?
    var cancelJobHandler: ((String, String?) async throws -> DerbyJSONValue)?
    var retryJobHandler: ((String, String?) async throws -> DerbyJSONValue)?
    var forkHandler: ((String, DerbyCreateForkRequestBody, String?) async throws -> DerbyJSONValue)?
    var previewHandler: ((String, String, DerbyConversationSelectionView, [String]?) async throws -> DerbyJSONValue)?
    var promotionHandler: ((String, String, DerbyConversationSelectionView, String, String?) async throws -> DerbyJSONValue)?
    var fetchSnapshotHandler: ((String) async throws -> AuthoritativeJobSnapshot)?
    var streamHandler: ((String, String?) -> AsyncThrowingStream<DerbyEvent, Error>)?

    init(capabilities: DerbyJSONValue, presets: DerbyJSONValue, conversations: DerbyJSONValue, conversationDetails: [String: DerbyJSONValue], messages: [String: DerbyJSONValue], jobs: [String: DerbyJSONValue]) {
        self.capabilities = capabilities
        self.presets = presets
        self.conversations = conversations
        self.conversationDetails = conversationDetails
        self.messages = messages
        self.jobs = jobs
    }

    func listRuntimeCapabilities() async throws -> DerbyItemsView<DerbyRuntimeCapabilityView> { try decode(capabilities, as: DerbyItemsView<DerbyRuntimeCapabilityView>.self) }
    func listRunPresets(pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyRunPresetView> { try decode(presets, as: DerbyListView<DerbyRunPresetView>.self) }
    func listConversations(pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyConversationView> { try decode(conversations, as: DerbyListView<DerbyConversationView>.self) }
    func renameConversation(conversationID: String, title: String) async throws -> DerbyConversationView {
        throw DerbyTransportError.invalidEndpoint
    }
    func deleteConversation(conversationID: String) async throws {
        throw DerbyTransportError.invalidEndpoint
    }
    func createConversation(title: String?, selection: DerbyConversationSelectionView, idempotencyKey: String?) async throws -> DerbyConversationView {
        if let createConversationHandler { return try decode(try await createConversationHandler(title, selection, idempotencyKey), as: DerbyConversationView.self) }
        throw DerbyTransportError.network
    }
    func getConversation(conversationID: String) async throws -> DerbyConversationView {
        if let getConversationHandler { return try decode(try await getConversationHandler(conversationID), as: DerbyConversationView.self) }
        guard let value = conversationDetails[conversationID] else { throw DerbyTransportError.network }
        return try decode(value, as: DerbyConversationView.self)
    }
    func listConversationMessages(conversationID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyMessageView> {
        if let messagesHandler { return try decode(try await messagesHandler(conversationID, pageSize, pageToken), as: DerbyListView<DerbyMessageView>.self) }
        guard let value = messages[conversationID] else { throw DerbyTransportError.network }
        return try decode(value, as: DerbyListView<DerbyMessageView>.self)
    }
    func listConversationJobs(conversationID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyJobView> {
        if let jobsHandler { return try decode(try await jobsHandler(conversationID, pageSize, pageToken), as: DerbyListView<DerbyJobView>.self) }
        guard let value = jobs[conversationID] else { throw DerbyTransportError.network }
        return try decode(value, as: DerbyListView<DerbyJobView>.self)
    }
    func createConversationJob(conversationID: String, prompt: String?, attachments: [String], overrides: DerbyCreateJobOverridesBody?, idempotencyKey: String?) async throws -> DerbyJobView {
        if let createJobHandler { return try decode(try await createJobHandler(conversationID, prompt, attachments, overrides, idempotencyKey), as: DerbyJobView.self) }
        throw DerbyTransportError.network
    }
    func cancelJob(jobID: String, idempotencyKey: String?) async throws -> DerbyJobView {
        if let cancelJobHandler { return try decode(try await cancelJobHandler(jobID, idempotencyKey), as: DerbyJobView.self) }
        throw DerbyTransportError.network
    }
    func retryJob(jobID: String, idempotencyKey: String?) async throws -> DerbyJobView {
        if let retryJobHandler { return try decode(try await retryJobHandler(jobID, idempotencyKey), as: DerbyJobView.self) }
        throw DerbyTransportError.network
    }
    func createConversationFork(conversationID: String, request: DerbyCreateForkRequestBody, idempotencyKey: String?) async throws -> DerbyForkResultView {
        if let forkHandler { return try decode(try await forkHandler(conversationID, request, idempotencyKey), as: DerbyForkResultView.self) }
        throw DerbyTransportError.network
    }
    func previewConversationPromotion(conversationID: String, objective: String, selection: DerbyConversationSelectionView, messageIDs: [String]?) async throws -> DerbyPromotionPreviewView {
        if let previewHandler { return try decode(try await previewHandler(conversationID, objective, selection, messageIDs), as: DerbyPromotionPreviewView.self) }
        throw DerbyTransportError.network
    }
    func createConversationPromotion(conversationID: String, objective: String, selection: DerbyConversationSelectionView, contextSHA256: String, idempotencyKey: String?) async throws -> DerbyPromotionResultView {
        if let promotionHandler { return try decode(try await promotionHandler(conversationID, objective, selection, contextSHA256, idempotencyKey), as: DerbyPromotionResultView.self) }
        throw DerbyTransportError.network
    }
    func fetchJobSnapshot(jobID: String) async throws -> AuthoritativeJobSnapshot {
        if let fetchSnapshotHandler { return try await fetchSnapshotHandler(jobID) }
        throw DerbyTransportError.network
    }
    func streamJobEvents(jobID: String, lastEventID: String?) -> AsyncThrowingStream<DerbyEvent, Error> {
        if let streamHandler { return streamHandler(jobID, lastEventID) }
        return AsyncThrowingStream { $0.finish() }
    }
}

private func decode<T: Decodable>(_ value: DerbyJSONValue, as type: T.Type) throws -> T {
    try JSONDecoder().decode(T.self, from: value.encoded())
}

private struct FixtureRequest {
    let method: String
    let path: String
    let headers: [String: String]
    let body: Data
}

private struct FixtureResponse {
    let status: Int
    let headers: [String: String]
    let body: Data
}

private final class LoopbackFixtureServer {
    typealias Handler = @Sendable (FixtureRequest) async throws -> FixtureResponse

    private let listener: NWListener
    private let queue = DispatchQueue(label: "DerbyStage10FixtureServer")
    private var handler: Handler
    private let lock = NSLock()

    init(handler: @escaping Handler) throws {
        self.handler = handler
        listener = try NWListener(using: .tcp, on: NWEndpoint.Port(rawValue: 0)!)
        let started = DispatchSemaphore(value: 0)
        var startupError: Error?
        listener.stateUpdateHandler = { state in
            switch state {
            case .ready: started.signal()
            case .failed(let error): startupError = error; started.signal()
            default: break
            }
        }
        listener.newConnectionHandler = { [weak self] connection in
            Task { await self?.serve(connection) }
        }
        listener.start(queue: queue)
        if started.wait(timeout: .now() + 2) == .timedOut { throw URLError(.timedOut) }
        if let startupError { throw startupError }
    }

    var port: Int { Int(listener.port?.rawValue ?? 0) }

    func stop() { listener.cancel() }

    func setHandler(_ handler: @escaping Handler) {
        lock.lock(); self.handler = handler; lock.unlock()
    }

    private func currentHandler() -> Handler {
        lock.lock(); defer { lock.unlock() }
        return handler
    }

    private func serve(_ connection: NWConnection) async {
        connection.start(queue: queue)
        defer { connection.cancel() }
        do {
            let request = try await readRequest(connection)
            let response = try await currentHandler()(request)
            try await send(response, on: connection)
        } catch {
            let data = try! JSONSerialization.data(withJSONObject: ["error": ["code": "service_unavailable", "message": "fixture", "request_id": "req_fixture"]])
            try? await send(FixtureResponse(status: 503, headers: ["Content-Type": "application/json", "X-Request-ID": "req_fixture"], body: data), on: connection)
        }
    }

    private func readRequest(_ connection: NWConnection) async throws -> FixtureRequest {
        let terminator = Data([13, 10, 13, 10])
        var buffered = Data()
        while true {
            let chunk = try await receive(connection)
            buffered.append(chunk)
            if buffered.range(of: terminator) != nil { break }
        }
        guard let range = buffered.range(of: terminator), let text = String(data: buffered[..<range.lowerBound], encoding: .utf8) else { throw URLError(.badServerResponse) }
        let lines = text.replacingOccurrences(of: "\r\n", with: "\n").split(separator: "\n", omittingEmptySubsequences: false)
        guard let requestLine = lines.first else { throw URLError(.badServerResponse) }
        let parts = requestLine.split(separator: " ")
        guard parts.count >= 2 else { throw URLError(.badServerResponse) }
        var headers: [String: String] = [:]
        for line in lines.dropFirst() {
            let pieces = line.split(separator: ":", maxSplits: 1)
            if pieces.count == 2 {
                headers[String(pieces[0]).lowercased()] = String(pieces[1]).trimmingCharacters(in: .whitespaces)
            }
        }
        let contentLength = Int(headers["content-length"] ?? "0") ?? 0
        guard (0 ... 1_048_576).contains(contentLength) else { throw URLError(.dataLengthExceedsMaximum) }
        var body = Data(buffered[range.upperBound...])
        while body.count < contentLength {
            let chunk = try await receive(connection)
            guard !chunk.isEmpty else { throw URLError(.networkConnectionLost) }
            body.append(chunk)
        }
        guard body.count >= contentLength else { throw URLError(.badServerResponse) }
        body = Data(body.prefix(contentLength))
        return FixtureRequest(method: String(parts[0]), path: String(parts[1]), headers: headers, body: body)
    }

    private func receive(_ connection: NWConnection) async throws -> Data {
        try await withCheckedThrowingContinuation { continuation in
            connection.receive(minimumIncompleteLength: 1, maximumLength: 16_384) { data, _, _, error in
                if let error { continuation.resume(throwing: error) } else { continuation.resume(returning: data ?? Data()) }
            }
        }
    }

    private func send(_ response: FixtureResponse, on connection: NWConnection) async throws {
        var header = "HTTP/1.1 \(response.status) OK\r\n"
        var headers = response.headers
        headers["Content-Length"] = String(response.body.count)
        headers["Connection"] = "close"
        for (key, value) in headers { header += "\(key): \(value)\r\n" }
        header += "\r\n"
        let bytes = Data(header.utf8) + response.body
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            connection.send(content: bytes, completion: .contentProcessed { error in
                if let error { continuation.resume(throwing: error) } else { continuation.resume(returning: ()) }
            })
        }
    }
}

@MainActor
final class ConversationStateTests: XCTestCase {
    private func dataValue(_ path: String) throws -> DerbyJSONValue {
        let root = try FixtureLoader.jsonObject(path) as! [String: Any]
        let response = root["response"] as! [String: Any]
        let body = response["body"] as! [String: Any]
        let data = body["data"]!
        let encoded = try JSONSerialization.data(withJSONObject: data)
        return try JSONDecoder().decode(DerbyJSONValue.self, from: encoded)
    }

    private func jsonValue(_ object: Any) throws -> DerbyJSONValue {
        let data = try JSONSerialization.data(withJSONObject: object)
        return try JSONDecoder().decode(DerbyJSONValue.self, from: data)
    }

    private func makeConversationList(_ conversation: [String: Any]) throws -> DerbyJSONValue {
        try jsonValue(["items": [conversation], "page": ["page_size": 100]])
    }

    private func makeMessageList(_ items: [[String: Any]]) throws -> DerbyJSONValue {
        try jsonValue(["items": items, "page": ["page_size": 100]])
    }

    private func makeJobList(_ items: [[String: Any]]) throws -> DerbyJSONValue {
        try jsonValue(["items": items, "page": ["page_size": 100]])
    }

    private func eventually(timeout: TimeInterval = 2, condition: @escaping @MainActor () -> Bool) async throws {
        let deadline = Date().addingTimeInterval(timeout)
        while !condition() {
            if Date() >= deadline { throw URLError(.timedOut) }
            try await Task.sleep(nanoseconds: 1_000_000)
        }
    }

    private func makeTransport() throws -> ScriptedConversationTransport {
        let capabilities = try dataValue("api/valid/runtime-capabilities.json")
        let presets = try dataValue("api/valid/run-presets.json")
        let baseConversation = try dataValue("api/valid/pagination-conversations.json")
        let baseConversationObject = baseConversation.object!["items"]!.array!.first!.object!
        let job = try dataValue("api/valid/create-job.json").object!
        let promptMessage: [String: Any] = [
            "id": "msg_01hstage1demo0001",
            "conversation_id": "conv_01hstage1demo0001",
            "job_id": "job_01hstage1demo0001",
            "role": "user",
            "created_at": "2026-07-12T18:31:00Z",
            "text": "Summarize the current branch status.",
            "attachments": []
        ]
        return ScriptedConversationTransport(
            capabilities: capabilities,
            presets: presets,
            conversations: try makeConversationList(baseConversationObject.mapValues { any in any.toFoundationObject() }),
            conversationDetails: ["conv_01hstage1demo0001": try jsonValue(baseConversationObject.mapValues { $0.toFoundationObject() })],
            messages: ["conv_01hstage1demo0001": try makeMessageList([promptMessage])],
            jobs: ["conv_01hstage1demo0001": try makeJobList([job.mapValues { $0.toFoundationObject() }])]
        )
    }

    func testProvisionalCreateSuccessAndRollback() async throws {
        let successTransport = try makeTransport()
        successTransport.conversations = try jsonValue(["items": [], "page": ["page_size": 100]])
        let successGate = Gate<DerbyJSONValue>()
        let successCalled = Gate<Void>()
        successTransport.createConversationHandler = { _, _, _ in
            await successCalled.resume(())
            return try await successGate.wait()
        }
        let store = DerbyChatStore(transport: successTransport, notifier: DerbyNoopCompletionNotifier(), idGenerator: { "seed0001" })
        await store.reload()
        let initialPhase = store.phase
        XCTAssertEqual(initialPhase, .empty)

        let successTask = Task { await store.createNewChat() }
        _ = try await successCalled.wait()
        let provisionalID = store.selectedConversationID
        XCTAssertEqual(provisionalID, "local_seed0001")
        let provisional = store.conversations.first?.isProvisional
        XCTAssertEqual(provisional, true)
        await successGate.resume(try dataValue("api/valid/create-conversation.json"))
        await successTask.value
        let selectedID = store.selectedConversationID
        XCTAssertEqual(selectedID, "conv_01hstage1demo0001")
        let committed = store.conversations.first?.isProvisional
        XCTAssertEqual(committed, false)

        let rollbackTransport = try makeTransport()
        rollbackTransport.conversations = try jsonValue(["items": [[
            "id": "conv_existingdemo0001",
            "title": "Existing",
            "created_at": "2026-07-12T18:00:00Z",
            "updated_at": "2026-07-12T18:00:00Z",
            "selection": ["preset_id": "preset_20260712aa01c001", "agent_profile": "profile_20260712aa01b001", "model": "runtime-default", "reasoning_level": "standard"],
            "lock": ["status": "configurable", "locked_fields": [], "model_switch_allowed": false, "reasoning_switch_allowed": false],
            "unread_count": 0,
        ]], "page": ["page_size": 100]])
        rollbackTransport.conversationDetails = ["conv_existingdemo0001": try jsonValue(["id": "conv_existingdemo0001", "title": "Existing", "created_at": "2026-07-12T18:00:00Z", "updated_at": "2026-07-12T18:00:00Z", "selection": ["preset_id": "preset_20260712aa01c001", "agent_profile": "profile_20260712aa01b001", "model": "runtime-default", "reasoning_level": "standard"], "lock": ["status": "configurable", "locked_fields": [], "model_switch_allowed": false, "reasoning_switch_allowed": false], "unread_count": 0])]
        rollbackTransport.messages = ["conv_existingdemo0001": try makeMessageList([])]
        rollbackTransport.jobs = ["conv_existingdemo0001": try makeJobList([])]
        let failGate = Gate<DerbyJSONValue>()
        let failureCalled = Gate<Void>()
        rollbackTransport.createConversationHandler = { _, _, _ in
            await failureCalled.resume(())
            return try await failGate.wait()
        }
        let rollbackStore = DerbyChatStore(transport: rollbackTransport, notifier: DerbyNoopCompletionNotifier(), idGenerator: { "seed0002" })
        await rollbackStore.reload()
        await rollbackStore.selectConversation("conv_existingdemo0001")
        let rollbackTask = Task { await rollbackStore.createNewChat() }
        _ = try await failureCalled.wait()
        await failGate.fail(DerbyTransportError.network)
        await rollbackTask.value
        let rollbackID = rollbackStore.selectedConversationID
        XCTAssertEqual(rollbackID, "conv_existingdemo0001")
        let rollbackCount = rollbackStore.conversations.count
        XCTAssertEqual(rollbackCount, 1)
    }

    func testStage10ModelsAllowAdditiveFieldsAndRejectUnknownEnumsAndHiddenReasoning() throws {
        var conversation = try dataValue("api/valid/create-conversation.json").object!
        conversation["future_optional_field"] = .bool(true)
        XCTAssertNoThrow(try decode(.object(conversation), as: DerbyConversationView.self))
        var invalidLockConversation = conversation
        var invalidLock = invalidLockConversation["lock"]!.object!
        invalidLock["status"] = .string("configurable")
        invalidLock["locked_fields"] = .array([])
        invalidLock["model_switch_allowed"] = .bool(true)
        invalidLockConversation["lock"] = .object(invalidLock)
        XCTAssertThrowsError(try decode(.object(invalidLockConversation), as: DerbyConversationView.self))

        var capabilities = try dataValue("api/valid/runtime-capabilities.json").object!
        var items = capabilities["items"]!.array!
        var first = items[0].object!
        first["backend_kind"] = .string("unknown-backend")
        items[0] = .object(first)
        capabilities["items"] = .array(items)
        XCTAssertThrowsError(try decode(.object(capabilities), as: DerbyItemsView<DerbyRuntimeCapabilityView>.self))

        let hiddenMessage = try jsonValue([
            "id": "msg_01hstage1hidden0001", "conversation_id": "conv_01hstage1demo0001", "role": "assistant",
            "created_at": "2026-07-12T18:31:05Z", "ui": ["hidden_reasoning": "never render"]
        ])
        XCTAssertThrowsError(try decode(hiddenMessage, as: DerbyMessageView.self))
    }

    func testCompatibilitySelectorsAndForkRequirement() async throws {
        let transport = try makeTransport()
        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier())
        await store.reload()
        await store.selectConversation("conv_01hstage1demo0001")
        let composer = store.composer
        XCTAssertEqual(composer.selectedBackendID, "pi")
        XCTAssertFalse(composer.profileOptions.isEmpty)
        store.updateModel("anthropic/claude-sonnet-4")
        store.draftPrompt = "Do not mutate the locked conversation"
        let requiresFork = store.composer.requiresFork
        XCTAssertTrue(requiresFork)
        XCTAssertFalse(store.composer.canSend)
    }

    func testForkAndPromotionContext() async throws {
        let transport = try makeTransport()
        var capturedFork: (DerbyCreateForkRequestBody, String?)?
        var capturedPreview: (String, DerbyConversationSelectionView, [String]?)?
        var capturedPromotion: (String, DerbyConversationSelectionView, String, String?)?
        transport.forkHandler = { _, request, key in
            capturedFork = (request, key)
            return try self.dataValue("api/valid/fork.json")
        }
        transport.previewHandler = { _, objective, selection, messageIDs in
            capturedPreview = (objective, selection, messageIDs)
            return try self.dataValue("api/valid/promotion-preview.json")
        }
        transport.promotionHandler = { _, objective, selection, contextSHA256, key in
            capturedPromotion = (objective, selection, contextSHA256, key)
            return try self.dataValue("api/valid/promotion-create.json")
        }
        let source = try dataValue("api/valid/pagination-conversations.json").object!["items"]!.array!.first!.toFoundationObject()
        let existingFork = try dataValue("api/valid/fork.json").object!["conversation"]!.toFoundationObject()
        let existingPromotion = try dataValue("api/valid/promotion-create.json").object!["conversation"]!.toFoundationObject()
        transport.conversations = try jsonValue(["items": [source, existingFork, existingPromotion], "page": ["page_size": 100]])
        for (id, value) in [("conv_01hstage1fork0001", existingFork), ("conv_01hstage1promo0001", existingPromotion)] {
            transport.conversationDetails[id] = try jsonValue(value)
            transport.messages[id] = try makeMessageList([])
            transport.jobs[id] = try makeJobList([])
        }
        transport.conversationDetails["conv_01hstage1demo0001"] = try dataValue("api/valid/pagination-conversations.json").object!["items"]!.array!.first!
        let messageA: [String: Any] = ["id": "msg_01hstage1demo0001", "conversation_id": "conv_01hstage1demo0001", "job_id": "job_01hstage1demo0001", "role": "user", "created_at": "2026-07-12T18:31:00Z", "text": "Summarize the current branch status."]
        let messageB: [String: Any] = ["id": "msg_01hstage1demo0002", "conversation_id": "conv_01hstage1demo0001", "job_id": "job_01hstage1demo0001", "role": "assistant", "created_at": "2026-07-12T18:31:05Z", "text": "Working / <>&"]
        transport.messages["conv_01hstage1demo0001"] = try makeMessageList([messageA, messageB])
        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier())
        await store.reload()
        await store.selectConversation("conv_01hstage1demo0001")
        store.updateModel("anthropic/claude-sonnet-4")
        await store.forkWithSettings()
        XCTAssertEqual(capturedFork?.0.context.mode, "selected_messages")
        XCTAssertEqual(capturedFork?.0.context.messageIDs, ["msg_01hstage1demo0001", "msg_01hstage1demo0002"])
        XCTAssertEqual(capturedFork?.0.context.messageCount, 2)
        XCTAssertEqual(capturedFork?.0.context.contextSHA256, "5e19ea4841493c868679b6acfa0ca68ed822eac2c83911eb2a4cb92928694629")
        XCTAssertEqual(capturedFork?.0.selection.model, "anthropic/claude-sonnet-4")
        XCTAssertTrue(capturedFork?.1?.hasPrefix("idem_ios_fork_") == true)
        let forkID = store.selectedConversationID
        XCTAssertEqual(forkID, "conv_01hstage1fork0001")
        XCTAssertEqual(store.conversations.filter { $0.id == forkID }.count, 1)

        await store.selectConversation("conv_01hstage1demo0001")
        store.updatePromotionObjective("Implement the reviewed contract files.")
        store.updatePromotionPreset("preset_20260712aa01c003")
        store.updatePromotionProjectID("demo-app")
        await store.requestPromotionPreview()
        let contextSHA256 = store.promotionPreview.contextSHA256
        XCTAssertEqual(contextSHA256, String(repeating: "e", count: 64))
        XCTAssertEqual(capturedPreview?.0, "Implement the reviewed contract files.")
        XCTAssertEqual(capturedPreview?.1.presetID, "preset_20260712aa01c003")
        XCTAssertEqual(capturedPreview?.1.projectID, "demo-app")
        XCTAssertNil(capturedPreview?.2)
        await store.confirmPromotion()
        XCTAssertEqual(capturedPromotion?.0, "Implement the reviewed contract files.")
        XCTAssertEqual(capturedPromotion?.1.projectID, "demo-app")
        XCTAssertEqual(capturedPromotion?.2, String(repeating: "e", count: 64))
        XCTAssertTrue(capturedPromotion?.3?.hasPrefix("idem_ios_promotion_") == true)
        let promotionID = store.selectedConversationID
        XCTAssertEqual(promotionID, "conv_01hstage1promo0001")
        XCTAssertEqual(store.conversations.filter { $0.id == promotionID }.count, 1)
    }

    func testStaleSelectionGuardKeepsCurrentConversation() async throws {
        let transport = try makeTransport()
        transport.conversations = try jsonValue(["items": [[
            "id": "conv_01hstage1demo0001",
            "title": "Demo conversation",
            "created_at": "2026-07-12T18:30:00Z",
            "updated_at": "2026-07-12T18:31:00Z",
            "selection": ["preset_id": "preset_20260712aa01c001", "agent_profile": "profile_20260712aa01b001", "model": "runtime-default", "reasoning_level": "standard"],
            "lock": ["status": "configurable", "locked_fields": [], "model_switch_allowed": false, "reasoning_switch_allowed": false],
            "unread_count": 0,
        ]], "page": ["page_size": 100]])
        let gate = Gate<DerbyJSONValue>()
        let createCalled = Gate<Void>()
        transport.createConversationHandler = { _, _, _ in
            await createCalled.resume(())
            return try await gate.wait()
        }
        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier(), idGenerator: { "seed0003" })
        await store.reload()
        let task = Task { await store.createNewChat() }
        _ = try await createCalled.wait()
        await store.selectConversation("conv_01hstage1demo0001")
        await gate.resume(try dataValue("api/valid/create-conversation.json"))
        await task.value
        let selectedID = store.selectedConversationID
        XCTAssertEqual(selectedID, "conv_01hstage1demo0001")
    }

    func testSlowHistoryCannotOverwriteNewSelection() async throws {
        let transport = try makeTransport()
        let first = try dataValue("api/valid/pagination-conversations.json").object!["items"]!.array!.first!.toFoundationObject()
        let second: [String: Any] = [
            "id": "conv_01hstage1other0001",
            "title": "Other conversation",
            "created_at": "2026-07-12T17:00:00Z",
            "updated_at": "2026-07-12T17:30:00Z",
            "selection": ["preset_id": "preset_20260712aa01c001", "agent_profile": "profile_20260712aa01b001", "model": "runtime-default", "reasoning_level": "standard"],
            "lock": ["status": "locked", "locked_fields": ["backend_kind", "agent_profile"], "model_switch_allowed": false, "reasoning_switch_allowed": false],
            "unread_count": 0
        ]
        transport.conversations = try jsonValue(["items": [first, second], "page": ["page_size": 100]])
        transport.conversationDetails["conv_01hstage1other0001"] = try jsonValue(second)
        transport.messages["conv_01hstage1other0001"] = try makeMessageList([[
            "id": "msg_01hstage1other0001", "conversation_id": "conv_01hstage1other0001", "role": "status",
            "created_at": "2026-07-12T17:01:00Z", "text": "Other history", "status_code": "ready"
        ]])
        transport.jobs["conv_01hstage1other0001"] = try makeJobList([])
        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier())
        await store.reload()

        let gate = Gate<DerbyJSONValue>()
        let firstRequested = Gate<Void>()
        transport.getConversationHandler = { id in
            if id == "conv_01hstage1demo0001" {
                await firstRequested.resume(())
                return try await gate.wait()
            }
            return transport.conversationDetails[id]!
        }
        let staleTask = Task { await store.selectConversation("conv_01hstage1demo0001") }
        _ = try await firstRequested.wait()
        await store.selectConversation("conv_01hstage1other0001")
        await gate.resume(transport.conversationDetails["conv_01hstage1demo0001"]!)
        await staleTask.value

        XCTAssertEqual(store.selectedConversationID, "conv_01hstage1other0001")
        XCTAssertEqual(store.transcript.first?.markdownText, "Other history")
    }

    func testDuplicateSuppressionAndStreamToPollConvergence() async throws {
        let transport = try makeTransport()
        let snapshotWorking = try AuthoritativeJobSnapshot(job: try dataValue("api/valid/get-job.json"))
        let snapshotCompleted = try AuthoritativeJobSnapshot(job: try jsonValue([
            "id": "job_01hstage1demo0001",
            "conversation_id": "conv_01hstage1demo0001",
            "state": "completed",
            "created_at": "2026-07-12T18:31:00Z",
            "updated_at": "2026-07-12T18:31:09Z",
            "resolved_run_config": try dataValue("api/valid/get-job.json").object!["resolved_run_config"]!.toFoundationObject(),
            "prompt": "Summarize the current branch status.",
            "answer_text": "Done.",
            "reasoning_summary_text": "Gathering recent status and task context."
        ]))
        let fetchCount = Counter()
        transport.fetchSnapshotHandler = { _ in
            let count = await fetchCount.increment()
            return count == 1 ? snapshotWorking : snapshotCompleted
        }
        let answerStart = try event("events/valid/answer_start.json", streamID: "str_01hstage1demo0001", eventID: 2, payload: ["message_id": "msg_01hstage1answer01"])
        let answerDelta = try event("events/valid/answer_delta.json", streamID: "str_01hstage1demo0001", eventID: 3, payload: ["message_id": "msg_01hstage1answer01", "delta": "Done."])
        transport.streamHandler = { _, lastEventID in
            if lastEventID == nil {
                return AsyncThrowingStream { continuation in
                    continuation.yield(answerStart)
                    continuation.yield(answerDelta)
                    continuation.yield(answerDelta)
                    continuation.finish(throwing: DerbyTransportError.network)
                }
            }
            return AsyncThrowingStream { continuation in
                continuation.finish()
            }
        }
        let notifier = RecorderNotifier()
        let store = DerbyChatStore(transport: transport, notifier: notifier)
        await store.reload()
        await store.selectConversation("conv_01hstage1demo0001")
        try await eventually { store.transcript.contains { $0.role == .assistant && $0.markdownText == "Done." } }
        let fetches = await fetchCount.read()
        XCTAssertEqual(fetches, 2)
        let assistantMessages = store.transcript.filter { $0.role == .assistant }
        XCTAssertEqual(assistantMessages.count, 1)
        XCTAssertEqual(assistantMessages.first?.markdownText, "Done.")
        XCTAssertEqual(notifier.notifications.count, 1)
    }

    func testForegroundOnlyTerminalNotificationAndLongMessages() async throws {
        let transport = try makeTransport()
        let longMessage = String(repeating: "Long markdown line. ", count: 256)
        let working = try dataValue("api/valid/get-job.json")
        transport.jobs["conv_01hstage1demo0001"] = try makeJobList([working.object!.mapValues { $0.toFoundationObject() }])
        let completed = try jsonValue([
            "id": "job_01hstage1demo0001",
            "conversation_id": "conv_01hstage1demo0001",
            "state": "completed",
            "created_at": "2026-07-12T18:31:00Z",
            "updated_at": "2026-07-12T18:31:09Z",
            "prompt": "Summarize the current branch status.",
            "resolved_run_config": working.object!["resolved_run_config"]!.toFoundationObject(),
            "answer_text": longMessage,
            "reasoning_summary_text": "Short reasoning"
        ])
        transport.fetchSnapshotHandler = { _ in try AuthoritativeJobSnapshot(job: completed) }
        transport.streamHandler = { _, _ in AsyncThrowingStream { $0.finish() } }
        let notifier = RecorderNotifier()
        let store = DerbyChatStore(transport: transport, notifier: notifier)
        store.setForeground(false)
        await store.reload()
        try await eventually { store.transcript.contains { $0.role == .assistant && $0.markdownText == longMessage } }
        XCTAssertEqual(notifier.notifications.count, 0)
        store.setForeground(true)

        XCTAssertEqual(notifier.notifications.count, 1)
        let assistant = try XCTUnwrap(store.transcript.first(where: { $0.role == .assistant }))
        XCTAssertEqual(assistant.markdownText, longMessage)
        XCTAssertTrue(assistant.hasVisibleContent)
    }

    func testHistoricalTerminalJobDoesNotNotify() async throws {
        let transport = try makeTransport()
        let working = try dataValue("api/valid/get-job.json")
        transport.jobs["conv_01hstage1demo0001"] = try makeJobList([[
            "id": "job_01hstage1demo0001", "conversation_id": "conv_01hstage1demo0001", "state": "completed",
            "created_at": "2026-07-12T18:31:00Z", "updated_at": "2026-07-12T18:31:09Z",
            "prompt": "Historical work", "resolved_run_config": working.object!["resolved_run_config"]!.toFoundationObject(),
            "answer_text": "Already completed"
        ]])
        let notifier = RecorderNotifier()
        let store = DerbyChatStore(transport: transport, notifier: notifier)
        store.setForeground(false)
        await store.reload()
        store.setForeground(true)
        XCTAssertTrue(notifier.notifications.isEmpty)
    }

    func testPerConversationActiveAndUnreadState() async throws {
        let transport = try makeTransport()
        let first = try dataValue("api/valid/pagination-conversations.json").object!["items"]!.array!.first!.toFoundationObject()
        let second: [String: Any] = [
            "id": "conv_01hstage1other0001",
            "title": "Other conversation",
            "created_at": "2026-07-12T17:00:00Z",
            "updated_at": "2026-07-12T17:30:00Z",
            "selection": ["preset_id": "preset_20260712aa01c001", "agent_profile": "profile_20260712aa01b001", "model": "runtime-default", "reasoning_level": "standard"],
            "lock": ["status": "locked", "locked_fields": ["backend_kind", "agent_profile"], "model_switch_allowed": false, "reasoning_switch_allowed": false],
            "unread_count": 2
        ]
        transport.conversations = try jsonValue(["items": [first, second], "page": ["page_size": 100]])
        transport.conversationDetails["conv_01hstage1other0001"] = try jsonValue(second)
        transport.messages["conv_01hstage1other0001"] = try makeMessageList([])
        transport.jobs["conv_01hstage1other0001"] = try makeJobList([])
        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier())
        await store.reload()
        XCTAssertTrue(store.conversations.first { item in item.id == "conv_01hstage1demo0001" }?.hasActiveJob ?? false)
        XCTAssertEqual(store.conversations.first { item in item.id == "conv_01hstage1other0001" }?.unreadCount, 2)
        await store.selectConversation("conv_01hstage1other0001")
        XCTAssertEqual(store.conversations.first { item in item.id == "conv_01hstage1other0001" }?.unreadCount, 0)
        store.draftPrompt = "Ready to send"
        XCTAssertTrue(store.composer.canSend)
        await store.selectConversation("conv_01hstage1demo0001")
        XCTAssertEqual(store.draftPrompt, "")
        XCTAssertFalse(store.composer.canSend)
        await store.reload()
        XCTAssertEqual(store.conversations.first { $0.id == "conv_01hstage1other0001" }?.unreadCount, 0)
    }

    func testActiveJobPrefersWriterOverNewerQueuedJob() async throws {
        let transport = try makeTransport()
        let working = try dataValue("api/valid/get-job.json").object!
        var queued = try dataValue("api/valid/create-job.json").object!
        queued["id"] = .string("job_01hstage1demo0002")
        queued["created_at"] = .string("2026-07-12T18:32:00Z")
        queued["updated_at"] = .string("2026-07-12T18:32:00Z")
        transport.jobs["conv_01hstage1demo0001"] = try makeJobList([
            working.mapValues { $0.toFoundationObject() },
            queued.mapValues { $0.toFoundationObject() },
        ])
        var cancelled = working
        cancelled["state"] = .string("cancelled")
        cancelled["updated_at"] = .string("2026-07-12T18:32:01Z")
        var cancelledJobID: String?
        transport.cancelJobHandler = { jobID, _ in
            cancelledJobID = jobID
            return .object(cancelled)
        }
        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier())
        await store.reload()
        await store.cancelActiveJob()
        XCTAssertEqual(cancelledJobID, "job_01hstage1demo0001")
    }

    func testSubmitCancelAndRetryUpdatesConversationLane() async throws {
        let transport = try makeTransport()
        var cancelled = try dataValue("api/valid/create-job.json").object!
        cancelled["state"] = .string("cancelled")
        cancelled["updated_at"] = .string("2026-07-12T18:31:09Z")
        var retried = try dataValue("api/valid/create-job.json").object!
        retried["id"] = .string("job_01hstage1demo0002")
        retried["state"] = .string("queued")
        retried["updated_at"] = .string("2026-07-12T18:31:10Z")
        transport.cancelJobHandler = { _, _ in .object(cancelled) }
        transport.retryJobHandler = { _, _ in .object(retried) }
        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier())
        await store.reload()
        await store.selectConversation("conv_01hstage1demo0001")
        await store.cancelActiveJob()
        XCTAssertFalse(store.conversations.first?.hasActiveJob ?? true)
        XCTAssertTrue(store.transcript.contains { item in item.role == .status && item.statusCode == "cancelled" })
        await store.retryLatestJob()
        XCTAssertTrue(store.conversations.first?.hasActiveJob ?? false)
        XCTAssertEqual(store.conversations.first?.id, "conv_01hstage1demo0001")
    }

    func testStage11SendPromptSubmitsClaimableAttachmentsAndMarksSubmittedOn202() async throws {
        let transport = try makeTransport()
        let attachmentManager = ScriptedAttachmentManager()
        var capturedPrompt: String?
        var capturedAttachments: [String] = []
        transport.createJobHandler = { _, prompt, attachments, _, _ in
            capturedPrompt = prompt
            capturedAttachments = attachments
            return try self.dataValue("api/valid/create-job.json")
        }

        let store = DerbyChatStore(transport: transport, attachmentManager: attachmentManager, notifier: DerbyNoopCompletionNotifier())
        await store.reload()
        await store.selectConversation("conv_01hstage1demo0001")

        let sourceURL = FileManager.default.temporaryDirectory.appendingPathComponent("stage11-attachment-\(UUID().uuidString)")
        try Data("attachment".utf8).write(to: sourceURL)
        await store.addAttachmentSource(DerbyAttachmentSource(localID: "local-stage11-1", kind: .document, sourceFileURL: sourceURL, filename: "attachment.txt", mediaType: "text/plain", byteCount: 10))
        try await eventually { store.composerAttachments.first?.state == .claimable }

        store.updatePrompt("Attach this")
        await store.sendPrompt()

        XCTAssertEqual(capturedPrompt, "Attach this")
        XCTAssertEqual(capturedAttachments, ["upl_aaaaaaaaaaaaaaaaaaaa"])
        XCTAssertEqual(attachmentManager.submittedLocalIDs, ["local-stage11-1"])
        XCTAssertTrue(store.composerAttachments.isEmpty)
    }

    func testStage11AttachmentOnlySendDoesNotMarkSubmittedWhenJobCreationFails() async throws {
        let transport = try makeTransport()
        var capabilities = try XCTUnwrap(transport.capabilities.object)
        var items = try XCTUnwrap(capabilities["items"]?.array)
        var piCapability = try XCTUnwrap(items.first?.object)
        var supports = try XCTUnwrap(piCapability["supports"]?.object)
        supports["attachments"] = .bool(false)
        piCapability["supports"] = .object(supports)
        items[0] = .object(piCapability)
        capabilities["items"] = .array(items)
        transport.capabilities = .object(capabilities)
        let attachmentManager = ScriptedAttachmentManager()
        var capturedPrompt: String?
        var capturedAttachments: [String] = []
        transport.createJobHandler = { _, prompt, attachments, _, _ in
            capturedPrompt = prompt
            capturedAttachments = attachments
            throw DerbyTransportError.api(status: 422, code: .capabilityUnavailable, requestID: "req_stage11", details: nil)
        }

        let store = DerbyChatStore(transport: transport, attachmentManager: attachmentManager, notifier: DerbyNoopCompletionNotifier())
        await store.reload()
        await store.selectConversation("conv_01hstage1demo0001")

        let sourceURL = FileManager.default.temporaryDirectory.appendingPathComponent("stage11-attachment-fail-\(UUID().uuidString)")
        try Data("attachment".utf8).write(to: sourceURL)
        await store.addAttachmentSource(DerbyAttachmentSource(localID: "local-stage11-2", kind: .photo, sourceFileURL: sourceURL, filename: "photo.jpg", mediaType: "image/jpeg", byteCount: 10))
        try await eventually { store.composerAttachments.first?.state == .claimable }
        XCTAssertTrue(store.composer.canSend)
        XCTAssertNotNil(store.attachmentRelayNotice)

        await store.sendPrompt()

        XCTAssertNil(capturedPrompt)
        XCTAssertEqual(capturedAttachments, ["upl_aaaaaaaaaaaaaaaaaaaa"])
        XCTAssertTrue(attachmentManager.submittedLocalIDs.isEmpty)
        XCTAssertEqual(store.composerAttachments.first?.state, .claimable)
        XCTAssertEqual(store.bannerError, "capability_unavailable")
    }

    func testStage11AuthoritativeHistoryProjectsAttachmentsAndMediaReferences() async throws {
        let transport = try makeTransport()
        var overdeepNode: [String: Any] = [
            "kind": "image_ref",
            "media_id": "med_cccccccccccccccc",
            "alt_text": "Must not escape the projection depth bound",
        ]
        for _ in 0..<8 {
            overdeepNode = ["kind": "vertical_stack", "children": [overdeepNode]]
        }
        transport.messagesHandler = { _, _, _ in
            try self.makeMessageList([
                [
                    "id": "msg_aaaaaaaaaaaaaaaa",
                    "conversation_id": "conv_01hstage1demo0001",
                    "job_id": "job_01hstage1demo0001",
                    "role": "user",
                    "created_at": "2026-07-12T18:31:00Z",
                    "attachments": [[
                        "upload_id": "upl_aaaaaaaaaaaaaaaa",
                        "filename": "diagram.png",
                        "media_type": "image/png",
                        "size_bytes": 128,
                    ]],
                ],
                [
                    "id": "msg_bbbbbbbbbbbbbbbb",
                    "conversation_id": "conv_01hstage1demo0001",
                    "job_id": "job_01hstage1demo0001",
                    "role": "assistant",
                    "created_at": "2026-07-12T18:32:00Z",
                    "ui": [
                        "schema_version": "derby.ui-blocks.v1",
                        "root": [
                            "kind": "vertical_stack",
                            "children": [[
                                "kind": "image_ref",
                                "media_id": "med_aaaaaaaaaaaaaaaa",
                                "alt_text": "Generated diagram",
                            ], [
                                "kind": "audio_ref",
                                "media_id": "art_bbbbbbbbbbbbbbbb",
                                "alt_text": "Spoken summary",
                                "caption": "Summary audio",
                            ]],
                        ],
                    ],
                ],
                [
                    "id": "msg_cccccccccccccccc",
                    "conversation_id": "conv_01hstage1demo0001",
                    "job_id": "job_cccccccccccccccc",
                    "role": "assistant",
                    "created_at": "2026-07-12T18:33:00Z",
                    "ui": ["schema_version": "derby.ui-blocks.v1", "root": overdeepNode],
                ],
            ])
        }

        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier())
        await store.reload()

        let user = try XCTUnwrap(store.transcript.first { $0.role == .user })
        XCTAssertEqual(user.attachments.map(\.filename), ["diagram.png"])
        let assistant = try XCTUnwrap(store.transcript.first { $0.role == .assistant })
        XCTAssertEqual(assistant.mediaReferences.map(\.mediaID), ["med_aaaaaaaaaaaaaaaa", "art_bbbbbbbbbbbbbbbb"])
        XCTAssertEqual(assistant.mediaReferences.map(\.altText), ["Generated diagram", "Spoken summary"])
        XCTAssertFalse(store.transcript.contains { $0.id == "msg_cccccccccccccccc" })
    }

    func testHistoricalGeneratedActionRemainsInertWhenSSEReplaysTheSameUI() async throws {
        let transport = try makeTransport()
        let historicalUI = try XCTUnwrap(FixtureLoader.jsonObject("ui-blocks/valid/complete-tree.json") as? [String: Any])
        let historyStarted = Gate<Void>()
        let releaseHistory = Gate<Void>()
        let historicalMessages = try makeMessageList([[
            "id": "msg_01hstage1demo0004",
            "conversation_id": "conv_01hstage1demo0001",
            "job_id": "job_01hstage1demo0001",
            "role": "assistant",
            "created_at": "2026-07-12T18:31:05Z",
            "ui": historicalUI,
        ]])
        transport.messagesHandler = { _, _, _ in
            await historyStarted.resume(())
            _ = try await releaseHistory.wait()
            return historicalMessages
        }
        var working = try dataValue("api/valid/get-job.json").object!
        working.removeValue(forKey: "answer_text")
        working.removeValue(forKey: "reasoning_summary_text")
        let snapshotWorking = try AuthoritativeJobSnapshot(job: .object(working))
        transport.fetchSnapshotHandler = { _ in snapshotWorking }
        let streamSnapshotData = try JSONSerialization.data(withJSONObject: FixtureLoader.jsonObject("events/valid/job_snapshot.json"))
        let streamSnapshot = try JSONDecoder().decode(DerbyEvent.self, from: streamSnapshotData)
        let uiBlockData = try JSONSerialization.data(withJSONObject: FixtureLoader.jsonObject("events/valid/ui_block_created.json"))
        let uiBlock = try JSONDecoder().decode(DerbyEvent.self, from: uiBlockData)
        let started = Gate<Void>()
        let finish = Gate<Void>()
        transport.streamHandler = { _, _ in
            AsyncThrowingStream { continuation in
                Task {
                    continuation.yield(streamSnapshot)
                    continuation.yield(uiBlock)
                    await started.resume(())
                    _ = try? await finish.wait()
                    continuation.finish()
                }
            }
        }

        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier())
        let reloadTask = Task { await store.reload() }
        _ = try await historyStarted.wait()
        _ = try await started.wait()
        try await eventually {
            store.transcript.first { $0.id == "msg_01hstage1demo0004" }?.generatedUIIsHistorical == true
        }

        await releaseHistory.resume(())
        await reloadTask.value
        let historical = try XCTUnwrap(store.transcript.first { $0.id == "msg_01hstage1demo0004" })
        XCTAssertNotNil(historical.generatedUI)
        XCTAssertTrue(historical.generatedUIIsHistorical)

        store.setForeground(false)
        await finish.resume(())
    }

    func testUIBlockCreatedReplacesAssistantPlaceholderAndPreservesToolCalls() async throws {
        let transport = try makeTransport()
        var working = try dataValue("api/valid/get-job.json").object!
        working.removeValue(forKey: "answer_text")
        working.removeValue(forKey: "reasoning_summary_text")
        let snapshotWorking = try AuthoritativeJobSnapshot(job: .object(working))
        transport.fetchSnapshotHandler = { _ in snapshotWorking }
        let toolStart = try event(
            "events/valid/tool_start.json",
            streamID: "str_01hstage1demo0001",
            eventID: 14,
            payload: [
                "tool_call_id": "tool_demo_status",
                "tool_name": "project_status",
                "summary": "Reading STATUS.md",
            ]
        )
        let streamSnapshotData = try JSONSerialization.data(withJSONObject: FixtureLoader.jsonObject("events/valid/job_snapshot.json"))
        let streamSnapshot = try JSONDecoder().decode(DerbyEvent.self, from: streamSnapshotData)
        let uiBlockData = try JSONSerialization.data(withJSONObject: FixtureLoader.jsonObject("events/valid/ui_block_created.json"))
        let uiBlock = try JSONDecoder().decode(DerbyEvent.self, from: uiBlockData)
        XCTAssertNoThrow(try DerbyGeneratedUI(value: try XCTUnwrap(uiBlock.payload["ui"])))
        let releaseStream = Gate<Void>()
        let started = Gate<Void>()
        let finish = Gate<Void>()
        transport.streamHandler = { _, _ in
            AsyncThrowingStream { continuation in
                Task {
                    _ = try? await releaseStream.wait()
                    continuation.yield(streamSnapshot)
                    continuation.yield(toolStart)
                    continuation.yield(uiBlock)
                    await started.resume(())
                    _ = try? await finish.wait()
                    continuation.finish()
                }
            }
        }

        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier())
        await store.reload()
        await releaseStream.resume(())
        _ = try await started.wait()
        try await eventually { store.transcript.contains { $0.id == "msg_01hstage1demo0004" } }

        let assistant = try XCTUnwrap(store.transcript.first { $0.id == "msg_01hstage1demo0004" })
        XCTAssertNotNil(assistant.generatedUI)
        XCTAssertFalse(assistant.generatedUIIsHistorical)
        XCTAssertEqual(assistant.toolCalls.map(\.id), ["tool_demo_status"])
        XCTAssertEqual(assistant.toolCalls.first?.summary, "Reading STATUS.md")
        XCTAssertEqual(store.transcript.filter { $0.role == .assistant && $0.jobID == snapshotWorking.jobID }.count, 1)
        XCTAssertFalse(store.transcript.contains { $0.id == "assistant_\(snapshotWorking.jobID)" })

        store.setForeground(false)
        await finish.resume(())
    }

    func testAnswerStartDoesNotCreateEmptyAssistantPlaceholder() async throws {
        let transport = try makeTransport()
        var working = try dataValue("api/valid/get-job.json").object!
        working.removeValue(forKey: "answer_text")
        working.removeValue(forKey: "reasoning_summary_text")
        let snapshotWorking = try AuthoritativeJobSnapshot(job: .object(working))
        transport.fetchSnapshotHandler = { _ in snapshotWorking }
        let answerStart = try event("events/valid/answer_start.json", streamID: "str_01hstage1demo0001", eventID: 2, payload: ["message_id": "msg_01hstage1answer01"])
        let started = Gate<Void>()
        let finish = Gate<Void>()
        transport.streamHandler = { _, _ in
            AsyncThrowingStream { continuation in
                Task {
                    continuation.yield(answerStart)
                    await started.resume(())
                    _ = try? await finish.wait()
                    continuation.finish()
                }
            }
        }
        let store = DerbyChatStore(transport: transport, notifier: DerbyNoopCompletionNotifier())
        await store.reload()
        _ = try await started.wait()
        for _ in 0..<20 { await Task.yield() }
        XCTAssertEqual(store.transcript.filter { $0.role == .assistant }.count, 0)
        XCTAssertTrue(store.transcript.allSatisfy(\.hasVisibleContent))
        store.setForeground(false)
        await finish.resume(())
    }
}

final class ConversationLoopbackFixtureTests: XCTestCase {
    func testLoopbackFixtureServerParsesStage10Routes() async throws {
        let server = try LoopbackFixtureServer { request in
            XCTAssertEqual(request.headers["authorization"], "Bearer \(String(repeating: "A", count: 43))")
            XCTAssertEqual(request.headers["accept"], "application/json")
            let path = request.path.components(separatedBy: "?").first ?? request.path
            if request.method == "POST" {
                let isBodyless = path.hasSuffix("/cancel") || path.hasSuffix("/retry")
                XCTAssertEqual(request.body.isEmpty, isBodyless)
                if !isBodyless {
                    XCTAssertEqual(request.headers["content-type"], "application/json")
                    let body = try! JSONSerialization.jsonObject(with: request.body) as! [String: Any]
                    switch path {
                    case "/api/v1/conversations":
                        XCTAssertEqual(body["title"] as? String, "Demo conversation")
                        XCTAssertEqual((body["selection"] as? [String: Any])?["preset_id"] as? String, "preset_20260712aa01c001")
                    case "/api/v1/conversations/conv_01hstage1demo0001/jobs":
                        XCTAssertEqual(body["prompt"] as? String, "Summarize the current branch status.")
                        XCTAssertEqual((body["attachments"] as? [Any])?.count, 0)
                    case "/api/v1/conversations/conv_01hstage1demo0001/forks":
                        XCTAssertEqual((body["context"] as? [String: Any])?["mode"] as? String, "selected_messages")
                    case "/api/v1/conversations/conv_01hstage1demo0001/promotions/preview":
                        XCTAssertEqual(body["objective"] as? String, "Implement the reviewed contract files.")
                    case "/api/v1/conversations/conv_01hstage1demo0001/promotions":
                        XCTAssertEqual(body["context_sha256"] as? String, String(repeating: "e", count: 64))
                    default:
                        break
                    }
                }
                if !path.hasSuffix("/promotions/preview") {
                    XCTAssertNotNil(request.headers["idempotency-key"])
                }
            }
            switch (request.method, path) {
            case ("GET", "/api/v1/runtime-capabilities"):
                return try self.fixtureResponse("api/valid/runtime-capabilities.json")
            case ("GET", "/api/v1/run-presets"):
                XCTAssertEqual(request.path, "/api/v1/run-presets?page_size=2")
                return try self.fixtureResponse("api/valid/run-presets.json")
            case ("GET", "/api/v1/conversations"):
                return try self.fixtureResponse("api/valid/pagination-conversations.json")
            case ("POST", "/api/v1/conversations"):
                return try self.fixtureResponse("api/valid/create-conversation.json")
            case ("POST", "/api/v1/conversations/conv_01hstage1demo0001/jobs"):
                return try self.fixtureResponse("api/valid/create-job.json")
            case ("POST", "/api/v1/conversations/conv_01hstage1demo0001/forks"):
                return try self.fixtureResponse("api/valid/fork.json")
            case ("POST", "/api/v1/conversations/conv_01hstage1demo0001/promotions/preview"):
                return try self.fixtureResponse("api/valid/promotion-preview.json")
            case ("POST", "/api/v1/conversations/conv_01hstage1demo0001/promotions"):
                return try self.fixtureResponse("api/valid/promotion-create.json")
            case ("POST", "/api/v1/jobs/job_01hstage1demo0001/cancel"), ("POST", "/api/v1/jobs/job_01hstage1demo0001/retry"):
                return try self.fixtureResponse("api/valid/create-job.json")
            default:
                return try self.fixtureResponse("api/valid/runtime-capabilities.json")
            }
        }
        defer { server.stop() }
        let endpoint = try DerbyEndpoint(url: URL(string: "http://127.0.0.1:\(server.port)")!, allowingFixtureLoopback: true)
        let tokenStore = InMemoryDerbyTokenStore(token: String(repeating: "A", count: 43))
        let client = try DerbyAPIClient(endpoint: endpoint, tokenStore: tokenStore)
        let runtime = try await client.listRuntimeCapabilities()
        XCTAssertFalse(runtime.items.isEmpty)
        let presets = try await client.listRunPresets(pageSize: 2, pageToken: nil)
        XCTAssertEqual(presets.page.pageSize, 2)
        let conversation = try await client.createConversation(title: "Demo conversation", selection: DerbyConversationSelectionView(presetID: "preset_20260712aa01c001", projectID: nil, agentProfile: "profile_20260712aa01b001", model: "runtime-default", reasoningLevel: "standard"), idempotencyKey: "idem_fixture")
        XCTAssertEqual(conversation.id, "conv_01hstage1demo0001")
        let job = try await client.createConversationJob(conversationID: "conv_01hstage1demo0001", prompt: "Summarize the current branch status.", attachments: [], overrides: nil, idempotencyKey: "idem_job")
        XCTAssertEqual(job.id, "job_01hstage1demo0001")
        let cancelled = try await client.cancelJob(jobID: job.id, idempotencyKey: "idem_cancel")
        XCTAssertEqual(cancelled.id, job.id)
        let retried = try await client.retryJob(jobID: job.id, idempotencyKey: "idem_retry")
        XCTAssertEqual(retried.id, job.id)
        let fork = try await client.createConversationFork(
            conversationID: "conv_01hstage1demo0001",
            request: DerbyCreateForkRequestBody(
                selection: DerbyConversationSelectionView(presetID: "preset_20260712aa01c001", projectID: nil, agentProfile: "profile_20260712aa01b001", model: "anthropic/claude-sonnet-4", reasoningLevel: "standard"),
                context: DerbyForkContextBody(mode: "selected_messages", messageIDs: ["msg_01hstage1demo0001", "msg_01hstage1demo0002"], contextSHA256: String(repeating: "d", count: 64), messageCount: 2)
            ),
            idempotencyKey: "idem_fork"
        )
        XCTAssertEqual(fork.conversation.id, "conv_01hstage1fork0001")
        let preview = try await client.previewConversationPromotion(
            conversationID: "conv_01hstage1demo0001",
            objective: "Implement the reviewed contract files.",
            selection: DerbyConversationSelectionView(presetID: "preset_20260712aa01c003", projectID: "demo-app", agentProfile: nil, model: nil, reasoningLevel: nil),
            messageIDs: nil
        )
        XCTAssertEqual(preview.sourceConversationID, "conv_01hstage1demo0001")
        let promotion = try await client.createConversationPromotion(
            conversationID: "conv_01hstage1demo0001",
            objective: "Implement the reviewed contract files.",
            selection: DerbyConversationSelectionView(presetID: "preset_20260712aa01c003", projectID: "demo-app", agentProfile: nil, model: nil, reasoningLevel: nil),
            contextSHA256: String(repeating: "e", count: 64),
            idempotencyKey: "idem_promotion"
        )
        XCTAssertEqual(promotion.conversation.id, "conv_01hstage1promo0001")

        server.setHandler { _ in
            var response = try self.fixtureResponse("api/valid/create-conversation.json")
            response = FixtureResponse(status: 200, headers: response.headers, body: response.body)
            return response
        }
        do {
            _ = try await client.createConversation(
                title: "Wrong status",
                selection: DerbyConversationSelectionView(presetID: "preset_20260712aa01c001"),
                idempotencyKey: "idem_wrong_status"
            )
            XCTFail("expected exact success-status refusal")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .malformedResponse)
        }

        server.setHandler { _ in
            FixtureResponse(
                status: 201,
                headers: ["Content-Type": "application/json", "X-Request-ID": "req_stage10_oversized"],
                body: Data("{\"data\":{\"padding\":\"\(String(repeating: "x", count: 2_048))\"}}".utf8)
            )
        }
        let smallClient = try DerbyAPIClient(endpoint: endpoint, tokenStore: tokenStore, maxResponseBytes: 512)
        do {
            _ = try await smallClient.createConversation(
                title: "Oversized response",
                selection: DerbyConversationSelectionView(presetID: "preset_20260712aa01c001"),
                idempotencyKey: "idem_oversized_response"
            )
            XCTFail("expected bounded POST response refusal")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .responseTooLarge)
        }
    }

    private func fixtureResponse(_ path: String) throws -> FixtureResponse {
        let root = try FixtureLoader.jsonObject(path) as! [String: Any]
        let response = root["response"] as! [String: Any]
        let rawHeaders = response["headers"] as! [String: Any]
        let headers = rawHeaders.mapValues { String(describing: $0) }
        let body = try JSONSerialization.data(withJSONObject: response["body"]!)
        return FixtureResponse(status: response["status"] as! Int, headers: headers.merging(["Content-Type": "application/json"]) { current, _ in current }, body: body)
    }
}

private extension DerbyJSONValue {
    func toFoundationObject() -> Any {
        switch self {
        case .null: return NSNull()
        case .bool(let value): return value
        case .number(let value): return value
        case .string(let value): return value
        case .array(let values): return values.map { $0.toFoundationObject() }
        case .object(let values): return values.mapValues { $0.toFoundationObject() }
        }
    }
}

private extension ConversationStateTests {
    func event(_ path: String, streamID: String, eventID: Int64, payload: [String: Any]) throws -> DerbyEvent {
        var root = try FixtureLoader.jsonObject(path) as! [String: Any]
        root["stream_id"] = streamID
        root["event_id"] = eventID
        root["payload"] = payload
        let data = try JSONSerialization.data(withJSONObject: root)
        return try JSONDecoder().decode(DerbyEvent.self, from: data)
    }
}
