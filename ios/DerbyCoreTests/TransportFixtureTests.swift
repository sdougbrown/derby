import Foundation
import Network
import XCTest
@testable import DerbyCore

private final class LockedValue<Value>: @unchecked Sendable {
    private let lock = NSLock()
    private var value: Value

    init(_ value: Value) { self.value = value }

    func read() -> Value {
        lock.lock()
        defer { lock.unlock() }
        return value
    }

    @discardableResult
    func update<Result>(_ body: (inout Value) -> Result) -> Result {
        lock.lock()
        defer { lock.unlock() }
        return body(&value)
    }
}

final class RecordingSleeper: DerbyBackoffSleeper {
    private let recorded = LockedValue<[TimeInterval]>([])
    var delays: [TimeInterval] { recorded.read() }
    func sleep(seconds: TimeInterval) async throws { recorded.update { $0.append(seconds) } }
}

final class LimitedSleeper: DerbyBackoffSleeper {
    let failAfter: Int
    private let recorded = LockedValue<(delays: [TimeInterval], sleeps: Int)>(([], 0))
    var delays: [TimeInterval] { recorded.read().delays }

    init(failAfter: Int) { self.failAfter = max(1, failAfter) }

    func sleep(seconds: TimeInterval) async throws {
        let sleeps = recorded.update { state in
            state.delays.append(seconds)
            state.sleeps += 1
            return state.sleeps
        }
        if sleeps >= failAfter { throw DerbyTransportError.network }
    }
}

private struct FixtureRequest {
    let method: String
    let path: String
    let headers: [String: String]
    let body: Data

    func header(_ name: String) -> String? {
        headers[name.lowercased()]
    }
}

private struct FixtureResponse {
    let status: Int
    let headers: [String: String]
    let body: Data

    init(status: Int, headers: [String: String] = [:], body: Data = Data()) {
        self.status = status
        self.headers = headers
        self.body = body
    }
}

private enum FixtureLoopbackServerError: Error {
    case invalidRequest
}

private final class LoopbackHTTPFixtureServer {
    typealias Handler = @Sendable (FixtureRequest) async throws -> FixtureResponse

    private let listener: NWListener
    private let queue = DispatchQueue(label: "DerbyFixtureServer", qos: .userInitiated)
    private var handler: Handler
    private let lock = NSLock()

    init(handler: @escaping Handler = { _ in FixtureResponse(status: 500) }) throws {
        self.handler = handler
        self.listener = try NWListener(using: .tcp, on: NWEndpoint.Port(rawValue: 0)!)
        let started = DispatchSemaphore(value: 0)
        var startupError: Error?
        listener.stateUpdateHandler = { state in
            switch state {
            case .ready:
                started.signal()
            case .failed(let error):
                startupError = error
                started.signal()
            default:
                break
            }
        }
        listener.newConnectionHandler = { [weak self] connection in
            Task { await self?.handle(connection) }
        }
        listener.start(queue: queue)
        if started.wait(timeout: .now() + .seconds(2)) == .timedOut {
            throw URLError(.timedOut)
        }
        if let startupError { throw startupError }
        guard self.listener.port != nil else { throw FixtureLoopbackServerError.invalidRequest }
    }

    deinit {
        stop()
    }

    var port: Int {
        Int(listener.port?.rawValue ?? 0)
    }

    func setHandler(_ handler: @escaping Handler) {
        lock.lock()
        self.handler = handler
        lock.unlock()
    }

    func stop() {
        listener.cancel()
    }

    private func activeHandler() -> Handler {
        lock.lock()
        defer { lock.unlock() }
        return handler
    }

    private func handle(_ connection: NWConnection) async {
        connection.start(queue: queue)
        do {
            let request = try await readRequest(connection)
            let response = try await activeHandler()(request)
            try await send(response, on: connection)
        } catch {
            let body = Data("{}".utf8)
            let response = FixtureResponse(status: 500, headers: ["Content-Type": "application/json", "X-Request-ID": "req_error"], body: body)
            try? await send(response, on: connection)
        }
        connection.cancel()
    }

    private func readRequest(_ connection: NWConnection) async throws -> FixtureRequest {
        let terminator = Data([13, 10, 13, 10])
        var buffered = Data()
        var headerData = Data()
        while true {
            let chunk = try await receive(connection)
            if chunk.isEmpty { throw FixtureLoopbackServerError.invalidRequest }
            buffered.append(contentsOf: chunk)
            if let range = buffered.range(of: terminator) {
                headerData = buffered[buffered.startIndex..<range.lowerBound]
                buffered = Data(buffered[range.upperBound...])
                break
            }
            if buffered.count > 64 * 1024 { throw FixtureLoopbackServerError.invalidRequest }
        }

        guard let headerText = String(data: headerData, encoding: .utf8) else { throw FixtureLoopbackServerError.invalidRequest }
        let lines = headerText.replacingOccurrences(of: "\r\n", with: "\n").split(separator: "\n", omittingEmptySubsequences: false)
        guard let requestLine = lines.first else { throw FixtureLoopbackServerError.invalidRequest }
        let parts = requestLine.split(separator: " ", omittingEmptySubsequences: true)
        guard parts.count >= 2 else { throw FixtureLoopbackServerError.invalidRequest }
        let method = String(parts[0])
        let path = String(parts[1])

        var headers: [String: String] = [:]
        for line in lines.dropFirst() {
            let trimmed = line.trimmingCharacters(in: .whitespacesAndNewlines)
            if trimmed.isEmpty { continue }
            let headerParts = trimmed.split(separator: ":", maxSplits: 1)
            guard headerParts.count == 2 else { continue }
            let key = headerParts[0].lowercased()
            let value = String(headerParts[1]).trimmingCharacters(in: .whitespacesAndNewlines)
            headers[key] = value
        }
        let contentLength = Int(headers["content-length"] ?? "0") ?? 0
        if contentLength > 10 * 1024 * 1024 { throw FixtureLoopbackServerError.invalidRequest }

        var body = buffered
        while body.count < contentLength {
            let chunk = try await receive(connection)
            body.append(contentsOf: chunk)
        }
        if body.count > contentLength { body = body.prefix(contentLength) }

        return FixtureRequest(method: method, path: path, headers: headers, body: body)
    }

    private func receive(_ connection: NWConnection) async throws -> Data {
        try await withCheckedThrowingContinuation { continuation in
            connection.receive(minimumIncompleteLength: 1, maximumLength: 16_384) { data, _, _, error in
                if let error {
                    continuation.resume(throwing: error)
                } else {
                    continuation.resume(returning: data ?? Data())
                }
            }
        }
    }

    private func send(_ response: FixtureResponse, on connection: NWConnection) async throws {
        let status = "HTTP/1.1 \(response.status) \(reason(for: response.status))"
        var head = "\(status)\r\n"
        var headers = response.headers
        headers["Content-Length"] = String(response.body.count)
        headers["Connection"] = "close"
        for (k, v) in headers {
            head += "\(k): \(v)\r\n"
        }
        head += "\r\n"
        let headerData = Data(head.utf8)
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            connection.send(content: headerData + response.body, completion: .contentProcessed { error in
                if let error { continuation.resume(throwing: error) } else { continuation.resume(returning: ()) }
            })
        }
    }

    private func reason(for status: Int) -> String {
        if (200..<300).contains(status) { return "OK" }
        switch status {
        case 400: return "Bad Request"
        case 401: return "Unauthorized"
        case 404: return "Not Found"
        case 500: return "Internal Server Error"
        default: return "Status"
        }
    }
}

private final class ScriptedJobTransport: DerbyJobTransport {
    private struct State {
        var snapshotIndex = 0
        var streamIndex = 0
        var snapshotCount = 0
        var streamCount = 0
        var streamRequestIDs: [String?] = []
    }

    private let snapshots: [() async throws -> AuthoritativeJobSnapshot]
    private let streams: [((String?) -> AsyncThrowingStream<DerbyEvent, Error>)]
    private let state = LockedValue(State())

    var snapshotCount: Int { state.read().snapshotCount }
    var streamCount: Int { state.read().streamCount }
    var streamRequestIDs: [String?] { state.read().streamRequestIDs }

    init(
        snapshots: [() async throws -> AuthoritativeJobSnapshot],
        streams: [((String?) -> AsyncThrowingStream<DerbyEvent, Error>)]
    ) {
        self.snapshots = snapshots
        self.streams = streams
    }

    func fetchJobSnapshot(jobID: String) async throws -> AuthoritativeJobSnapshot {
        let index = state.update { state -> Int in
            defer { state.snapshotCount += 1 }
            let index = state.snapshotIndex
            state.snapshotIndex += 1
            return index
        }
        guard index < snapshots.count else { throw DerbyTransportError.network }
        return try await snapshots[index]()
    }

    func streamJobEvents(jobID: String, lastEventID: String?) -> AsyncThrowingStream<DerbyEvent, Error> {
        let index = state.update { state -> Int in
            state.streamCount += 1
            state.streamRequestIDs.append(lastEventID)
            defer { state.streamIndex += 1 }
            return state.streamIndex
        }
        guard index < streams.count else { return AsyncThrowingStream { $0.finish(throwing: DerbyTransportError.network) } }
        return streams[index](lastEventID)
    }
}

private final class BlockingJobTransport: DerbyJobTransport {
    private struct State { var snapshotCount = 0; var streamRequestIDs: [String?] = [] }
    private let snapshot: AuthoritativeJobSnapshot
    private let event: DerbyEvent
    private let state = LockedValue(State())

    var snapshotCount: Int { state.read().snapshotCount }
    var streamRequestIDs: [String?] { state.read().streamRequestIDs }

    init(snapshot: AuthoritativeJobSnapshot, event: DerbyEvent) {
        self.snapshot = snapshot
        self.event = event
    }

    func fetchJobSnapshot(jobID: String) async throws -> AuthoritativeJobSnapshot {
        state.update { $0.snapshotCount += 1 }
        return snapshot
    }

    func streamJobEvents(jobID: String, lastEventID: String?) -> AsyncThrowingStream<DerbyEvent, Error> {
        state.update { $0.streamRequestIDs.append(lastEventID) }
        return AsyncThrowingStream { continuation in
            continuation.yield(event)
        }
    }
}

final class TransportFixtureTests: XCTestCase {
    private let jobID = "job_01hstage1demo0001"
    private let streamID = "str_01hstage1demo0001"
    private let token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
    private let endpointToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

    private var server: LoopbackHTTPFixtureServer!

    override func setUpWithError() throws {
        try super.setUpWithError()
        server = try LoopbackHTTPFixtureServer()
        server.setHandler { _ in
            FixtureResponse(status: 200, headers: ["Content-Type": "application/json", "X-Request-ID": "req_default"], body: Data("{}".utf8))
        }
    }

    override func tearDownWithError() throws {
        server.stop()
        server = nil
        try super.tearDownWithError()
    }

    private var baseRequestURL: URL {
        URL(string: "http://127.0.0.1:\(server.port)")!
    }

    private func endpoint() throws -> DerbyEndpoint {
        try DerbyEndpoint(url: baseRequestURL, allowingFixtureLoopback: true)
    }

    private func temporaryFileURL(name: String) -> URL {
        FileManager.default.temporaryDirectory.appendingPathComponent("\(name)-\(UUID().uuidString)")
    }

    private func waitUntil(timeout: TimeInterval = 2, condition: () -> Bool) async throws {
        let deadline = Date().addingTimeInterval(timeout)
        while !condition() {
            guard Date() < deadline else {
                XCTFail("timed out waiting for transport state")
                throw FixtureLoopbackServerError.invalidRequest
            }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
    }

    private func makeResponse(_ path: String, status override: Int? = nil, headers: [String: String] = [:], body: Any? = nil) throws -> FixtureResponse {
        let root = try FixtureLoader.jsonObject(path)
        guard let fixture = root as? [String: Any], let response = fixture["response"] as? [String: Any], let status = response["status"] as? Int, let responseHeaders = response["headers"] as? [String: Any] else {
            throw FixtureLoopbackServerError.invalidRequest
        }
        let responseBody = try JSONSerialization.data(withJSONObject: body ?? (response["body"] ?? [:]))
        var allHeaders = responseHeaders.reduce(into: [String: String]()) { output, pair in
            if let value = pair.value as? String {
                output[pair.key] = value
            } else if let value = pair.value as? Bool {
                output[pair.key] = value ? "true" : "false"
            } else if let value = pair.value as? NSNumber {
                output[pair.key] = value.stringValue
            }
        }
        allHeaders["Content-Type"] = allHeaders["Content-Type"] ?? "application/json"
        allHeaders.merge(headers) { _, new in new }
        return FixtureResponse(status: override ?? status, headers: allHeaders, body: responseBody)
    }

    private func eventFrame(_ event: DerbyEvent) throws -> Data {
        let payload = String(data: try event.encoded(), encoding: .utf8) ?? "{}"
        return Data("id: \(event.cursor.description)\r\ndata: \(payload)\r\n\r\n".utf8)
    }

    private func eventFrame(_ path: String, streamID overrideStreamID: String, eventID: Int, state: String? = nil, type: String? = nil, additional: [String: Any]? = nil) throws -> Data {
        guard var root = try FixtureLoader.jsonObject(path) as? [String: Any] else {
            throw FixtureLoopbackServerError.invalidRequest
        }
        root["stream_id"] = overrideStreamID
        root["event_id"] = eventID
        if let type { root["type"] = type }
        if let state {
            var payload = root["payload"] as? [String: Any] ?? [:]
            if var job = payload["job"] as? [String: Any] {
                job["state"] = state
                payload["job"] = job
                root["payload"] = payload
            }
        }
        if let additional {
            var payload = root["payload"] as? [String: Any] ?? [:]
            for (k, v) in additional { payload[k] = v }
            root["payload"] = payload
        }
        let event = try JSONDecoder().decode(DerbyEvent.self, from: try JSONSerialization.data(withJSONObject: root))
        return try eventFrame(event)
    }

    private func streamFrame(from path: String, streamID overrideStreamID: String, eventID: Int, multiline: Bool = false) throws -> Data {
        let json = try FixtureLoader.data(path)
        let text = String(data: json, encoding: .utf8) ?? "{}"
        let jsonLines = multiline ? text.components(separatedBy: .newlines) : [text]
        var body = "id: \(overrideStreamID):\(eventID)\r\n"
        for line in jsonLines {
            body += "data: \(line)\r\n"
        }
        body += "\r\n"
        return Data(body.utf8)
    }

    private func makeEvent(path: String = "events/valid/job_snapshot.json", streamID overrideStreamID: String, eventID: Int) throws -> DerbyEvent {
        guard var root = try FixtureLoader.jsonObject(path) as? [String: Any] else {
            throw FixtureLoopbackServerError.invalidRequest
        }
        root["stream_id"] = overrideStreamID
        root["event_id"] = eventID
        return try JSONDecoder().decode(DerbyEvent.self, from: try JSONSerialization.data(withJSONObject: root))
    }

    private func makeSuccessEnvelope(_ data: Any) -> Data {
        try! JSONSerialization.data(withJSONObject: ["data": data])
    }

    private func makeErrorResponse(code: String, requestID: String, status: Int = 401, message: String = "test", details: [String: Any]? = nil, headers: [String: String]? = nil) -> FixtureResponse {
        var error: [String: Any] = [
            "code": code,
            "message": message,
            "request_id": requestID,
        ]
        if let details { error["details"] = details }
        var responseHeaders = headers ?? [:]
        responseHeaders["Content-Type"] = "application/json"
        if responseHeaders["X-Request-ID"] == nil { responseHeaders["X-Request-ID"] = requestID }
        return FixtureResponse(status: status, headers: responseHeaders, body: try! JSONSerialization.data(withJSONObject: ["error": error]))
    }

    func testEndpointValidationAndRedaction() throws {
        XCTAssertNoThrow(try DerbyEndpoint(url: URL(string: "https://cockpit.example.invalid:443")!))
        XCTAssertThrowsError(try DerbyEndpoint(url: URL(string: "http://cockpit.example.invalid")!))
        XCTAssertThrowsError(try DerbyEndpoint(url: URL(string: "http://localhost:8080")!, allowingFixtureLoopback: true))
        XCTAssertThrowsError(try DerbyEndpoint(url: URL(string: "https://user:secret@cockpit.example.invalid")!))
        let endpoint = try DerbyEndpoint(url: URL(string: "https://cockpit.example.invalid")!)
        XCTAssertThrowsError(try endpoint.appending(path: "/api/../health"))

        let redacted = DerbyRedaction.redact("Authorization: Bearer \(token), token=\(token)")
        XCTAssertFalse(redacted.contains(token))
        XCTAssertTrue(redacted.contains("token=[REDACTED]"))
    }

    func testEnrollmentWritesToKeychainAndHealthIsUnauthenticated() async throws {
        let service = "com.sdougbrown.derby.transport.test.\(UUID().uuidString)"
        let store = KeychainDerbyTokenStore(service: service, account: "owner")
        defer { try? store.delete() }
        let sawAuth = LockedValue(false)

        server.setHandler { request in
            if request.path == "/health" {
                sawAuth.update { $0 = request.header("authorization") != nil }
                return try! self.makeResponse("api/valid/health.json")
            }
            if request.path.hasPrefix("/api/v1/conversations") {
                XCTAssertTrue(request.header("authorization") != nil)
                return try! self.makeResponse("api/valid/pagination-conversations.json")
            }
            XCTFail("unexpected request path \(request.path)")
            return try! self.makeResponse("api/valid/health.json")
        }

        let enrollment = DerbyTokenEnrollment(store: store)
        let endpoint = try self.endpoint()
        try await enrollment.enroll(endpoint: endpoint, token: endpointToken, session: .shared)

        XCTAssertEqual(try store.read(), endpointToken)
        let rotatedToken = String(repeating: "B", count: 45)
        try store.write(rotatedToken)
        XCTAssertEqual(try store.read(), rotatedToken)
        XCTAssertFalse(sawAuth.read())
    }

    func testEnrollmentRejectsRejectedTokenAndClearsKeychain() async throws {
        let service = "com.sdougbrown.derby.transport.test.\(UUID().uuidString)"
        let store = KeychainDerbyTokenStore(service: service, account: "owner")
        defer { try? store.delete() }

        server.setHandler { request in
            if request.path == "/health" {
                return try! self.makeResponse("api/valid/health.json")
            }
            return self.makeErrorResponse(code: "unauthenticated", requestID: "req_unauth_test0001")
        }

        let enrollment = DerbyTokenEnrollment(store: store)
        let endpoint = try self.endpoint()
        do {
            try await enrollment.enroll(endpoint: endpoint, token: endpointToken, session: .shared)
            XCTFail("expected rejected token")
        } catch let error as DerbyTransportError {
            guard case .unauthenticated = error else {
                XCTFail("unexpected error \(error)")
                return
            }
        }
        XCTAssertNil(try store.read())
    }

    func testLoopbackExceptionProducesNetworkError() async throws {
        server.stop()
        let store = InMemoryDerbyTokenStore(token: token)
        let endpoint = try DerbyEndpoint(url: baseRequestURL, allowingFixtureLoopback: true)
        let client = try DerbyAPIClient(endpoint: endpoint, tokenStore: store)
        do {
            _ = try await client.health()
            XCTFail("expected network failure")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .network)
        }
    }

    func testMissingAndInvalidTokens() async throws {
        let calls = LockedValue(0)
        server.setHandler { request in
            calls.update { $0 += 1 }
            XCTAssertEqual(request.path, "/api/v1/jobs/\(self.jobID)")
            return try! self.makeResponse("api/valid/get-job.json")
        }

        let store = InMemoryDerbyTokenStore()
        let client = try DerbyAPIClient(endpoint: try endpoint(), tokenStore: store)

        do {
            _ = try await client.getJob(jobID: jobID)
            XCTFail("expected missing token")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .missingToken)
        }

        let invalidStore = InMemoryDerbyTokenStore(token: "short")
        let invalidClient = try DerbyAPIClient(endpoint: try endpoint(), tokenStore: invalidStore)
        do {
            _ = try await invalidClient.getJob(jobID: jobID)
            XCTFail("expected invalid token")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .invalidToken)
        }

        try store.write(token)
        _ = try await client.getJob(jobID: jobID)
        XCTAssertEqual(calls.read(), 1)
    }

    func testAuthenticatedCallsAndTokenRotationAcrossRequests() async throws {
        let observedTokens = LockedValue<[String]>([])
        let observedLastEventID = LockedValue<[String?]>([])
        let streamEvent = try makeEvent(streamID: streamID, eventID: 1)

        server.setHandler { request in
            guard let authorization = request.header("authorization") else {
                return self.makeErrorResponse(code: "unauthenticated", requestID: "req_missing_auth", status: 401, message: "missing")
            }
            XCTAssertTrue(authorization.starts(with: "Bearer "))
            let token = String(authorization.dropFirst(7))
            observedTokens.update { $0.append(token) }
            if request.path == "/api/v1/jobs/\(self.jobID)" {
                return try! self.makeResponse("api/valid/get-job.json")
            }
            observedLastEventID.update { $0.append(request.header("last-event-id")) }
            XCTAssertEqual(request.path, "/api/v1/jobs/\(self.jobID)/events")
            return FixtureResponse(status: 200, headers: ["Content-Type": "text/event-stream", "X-Request-ID": "req_events"], body: try! self.eventFrame(streamEvent))
        }

        let store = InMemoryDerbyTokenStore(token: "\(token)A")
        let client = try DerbyAPIClient(endpoint: try endpoint(), tokenStore: store)

        _ = try await client.getJob(jobID: jobID)
        try store.write("\(token)B")
        _ = try await client.getJob(jobID: jobID)
        var events: [DerbyEvent] = []
        for try await event in client.streamJobEvents(jobID: jobID, lastEventID: "\(streamID):7") {
            events.append(event)
        }
        XCTAssertEqual(events.count, 1)
        XCTAssertEqual(observedTokens.read(), ["\(token)A", "\(token)B", "\(token)B"])
        XCTAssertEqual(observedLastEventID.read(), ["\(streamID):7"])
    }

    func testWorkTransportUsesFrozenRoutesBodiesStatusesAndCurrentToken() async throws {
        let fixtureNames = [
            "GET /api/v1/projects/demo-app": "api/valid/project-detail.json",
            "GET /api/v1/projects/demo-app/source/entries?path=bridge": "api/valid/source-list.json",
            "GET /api/v1/projects/demo-app/source/file?path=README.md": "api/valid/source-read.json",
            "PATCH /api/v1/projects/demo-app/source/file": "api/valid/source-edit.json",
            "POST /api/v1/projects/demo-app/source/search": "api/valid/source-search.json",
            "GET /api/v1/projects/demo-app/git/status": "api/valid/git-status.json",
            "GET /api/v1/projects/demo-app/git/diff?scope=staged&path=README.md": "api/valid/git-diff.json",
            "GET /api/v1/projects/demo-app/git/log?page_size=2": "api/valid/git-log.json",
            "POST /api/v1/approvals/requests": "api/valid/approval-request.json",
            "GET /api/v1/approvals/apr_01hstage1demo0001": "api/valid/approval-get.json",
            "POST /api/v1/approvals/apr_01hstage1demo0001/approve": "api/valid/approval-approve.json",
            "POST /api/v1/approvals/apr_01hstage1demo0001/execute": "api/valid/approval-execute.json",
        ]
        var builtResponses: [String: FixtureResponse] = [:]
        for (key, fixture) in fixtureNames {
            builtResponses[key] = try makeResponse(fixture)
        }
        let responses = builtResponses
        let observedTokens = LockedValue<[String]>([])
        let observedRequests = LockedValue<[String]>([])

        server.setHandler { request in
            let key = "\(request.method) \(request.path)"
            observedRequests.update { $0.append(key) }
            guard let authorization = request.header("authorization") else {
                return self.makeErrorResponse(code: "unauthenticated", requestID: "req_missing_auth", status: 401, message: "missing")
            }
            observedTokens.update { $0.append(String(authorization.dropFirst(7))) }

            if request.method == "PATCH" {
                XCTAssertEqual(request.header("idempotency-key"), "idem_source_edit_0001")
                XCTAssertEqual(request.header("content-type"), "application/json")
                let body = try XCTUnwrap(JSONSerialization.jsonObject(with: request.body) as? [String: Any])
                XCTAssertEqual(body["path"] as? String, "README.md")
                XCTAssertEqual(body["original_sha256"] as? String, String(repeating: "b", count: 64))
                XCTAssertEqual(body["new_text"] as? String, "# Demo App\n\nContract freeze notes.\n")
            } else if key == "POST /api/v1/projects/demo-app/source/search" {
                let body = try XCTUnwrap(JSONSerialization.jsonObject(with: request.body) as? [String: Any])
                XCTAssertEqual(body["mode"] as? String, "literal")
                XCTAssertEqual(body["query"] as? String, "TODO")
                XCTAssertEqual(body["path"] as? String, "bridge")
            } else if key == "POST /api/v1/approvals/requests" {
                XCTAssertEqual(request.header("idempotency-key"), "idem_approval_request_0001")
                let body = try XCTUnwrap(JSONSerialization.jsonObject(with: request.body) as? [String: Any])
                XCTAssertEqual(body["operation_kind"] as? String, "git_commit")
                XCTAssertEqual(body["expected_head_sha"] as? String, "0123456789abcdef0123456789abcdef01234567")
                let context = try XCTUnwrap(body["context"] as? [String: Any])
                XCTAssertEqual(context["request_source"] as? String, "job")
                XCTAssertEqual(context["job_id"] as? String, "job_01hstage1demo0001")
                XCTAssertEqual(context["message_id"] as? String, "msg_01hstage1demo0003")
            } else if key.hasSuffix("/approve") {
                XCTAssertEqual(request.header("idempotency-key"), "idem_approval_approve_0001")
                XCTAssertTrue(request.body.isEmpty)
            } else if key.hasSuffix("/execute") {
                XCTAssertEqual(request.header("idempotency-key"), "idem_approval_execute_0001")
                let body = try XCTUnwrap(JSONSerialization.jsonObject(with: request.body) as? [String: Any])
                XCTAssertEqual(body["execute_nonce"] as? String, "nonce_demo_execute_approved_0001")
            }
            return try XCTUnwrap(responses[key])
        }

        let firstToken = "\(token)A"
        let secondToken = "\(token)B"
        let store = InMemoryDerbyTokenStore(token: firstToken)
        let client = try DerbyAPIClient(endpoint: try endpoint(), tokenStore: store)

        _ = try await client.getProject(projectID: "demo-app")
        _ = try await client.listProjectSourceEntries(projectID: "demo-app", path: "bridge")
        _ = try await client.getProjectSourceFile(projectID: "demo-app", path: "README.md")
        _ = try await client.patchProjectSourceFile(
            projectID: "demo-app",
            request: DerbyPatchSourceFileRequestBody(
                path: "README.md",
                originalSHA256: String(repeating: "b", count: 64),
                newText: "# Demo App\n\nContract freeze notes.\n"
            ),
            idempotencyKey: "idem_source_edit_0001"
        )
        _ = try await client.searchProjectSource(
            projectID: "demo-app",
            request: DerbySearchSourceRequestBody(mode: .literal, query: "TODO", path: "bridge")
        )
        _ = try await client.getProjectGitStatus(projectID: "demo-app")

        try store.write(secondToken)
        _ = try await client.getProjectGitDiff(projectID: "demo-app", scope: .staged, path: "README.md")
        _ = try await client.listProjectGitLog(projectID: "demo-app", pageSize: 2)
        _ = try await client.createApprovalRequest(
            request: .gitCommit(
                projectID: "demo-app",
                expectedHeadSHA: "0123456789abcdef0123456789abcdef01234567",
                message: "🧪 Freeze Stage 1 Derby contracts",
                context: .job(jobID: "job_01hstage1demo0001", messageID: "msg_01hstage1demo0003")
            ),
            idempotencyKey: "idem_approval_request_0001"
        )
        _ = try await client.getApproval(approvalID: "apr_01hstage1demo0001")
        _ = try await client.approveApproval(approvalID: "apr_01hstage1demo0001", idempotencyKey: "idem_approval_approve_0001")
        _ = try await client.executeApproval(
            approvalID: "apr_01hstage1demo0001",
            request: DerbyExecuteApprovalRequestBody(executeNonce: "nonce_demo_execute_approved_0001"),
            idempotencyKey: "idem_approval_execute_0001"
        )

        XCTAssertEqual(observedRequests.read().count, fixtureNames.count)
        XCTAssertEqual(Set(observedRequests.read()), Set(fixtureNames.keys))
        XCTAssertEqual(observedTokens.read(), Array(repeating: firstToken, count: 6) + Array(repeating: secondToken, count: 6))
    }

    func testReserveAndPutUploadUseCurrentTokenAndExactContracts() async throws {
        let observedTokens = LockedValue<[String]>([])
        let payload = Data("hello".utf8)
        let uploadID = "upl_aaaaaaaaaaaaaaaaaaaa"
        let sourceURL = temporaryFileURL(name: "upload-source")
        try payload.write(to: sourceURL)
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: sourceURL.path)

        server.setHandler { request in
            guard let authorization = request.header("authorization") else {
                return self.makeErrorResponse(code: "unauthenticated", requestID: "req_missing_auth", status: 401, message: "missing")
            }
            observedTokens.update { $0.append(String(authorization.dropFirst(7))) }
            switch request.method {
            case "POST":
                XCTAssertEqual(request.path, "/api/v1/uploads")
                XCTAssertEqual(request.header("idempotency-key"), "idem_upload")
                let body = try XCTUnwrap(JSONSerialization.jsonObject(with: request.body) as? [String: Any])
                XCTAssertEqual(body["filename"] as? String, "hello.txt")
                XCTAssertEqual(body["media_type"] as? String, "text/plain")
                XCTAssertEqual((body["size_bytes"] as? NSNumber)?.intValue, payload.count)
                return FixtureResponse(status: 201, headers: ["Content-Type": "application/json", "X-Request-ID": "req_reserve"], body: self.makeSuccessEnvelope([
                    "id": uploadID,
                    "filename": "hello.txt",
                    "media_type": "text/plain",
                    "size_bytes": payload.count,
                    "state": "reserved",
                    "created_at": "2026-01-01T00:00:00Z",
                    "expires_at": "2026-01-02T00:00:00Z",
                ]))
            case "GET":
                XCTAssertEqual(request.path, "/api/v1/uploads/\(uploadID)")
                return FixtureResponse(status: 200, headers: ["Content-Type": "application/json", "X-Request-ID": "req_status"], body: self.makeSuccessEnvelope([
                    "id": uploadID,
                    "filename": "hello.txt",
                    "media_type": "text/plain",
                    "size_bytes": payload.count,
                    "state": "reserved",
                    "created_at": "2026-01-01T00:00:00Z",
                    "expires_at": "2026-01-02T00:00:00Z",
                ]))
            case "PUT":
                XCTAssertEqual(request.path, "/api/v1/uploads/\(uploadID)")
                XCTAssertEqual(request.header("content-type"), "application/octet-stream")
                XCTAssertNil(request.header("idempotency-key"))
                XCTAssertEqual(request.body, payload)
                return FixtureResponse(status: 201, headers: ["Content-Type": "application/json", "X-Request-ID": "req_put"], body: self.makeSuccessEnvelope([
                    "id": uploadID,
                    "filename": "hello.txt",
                    "media_type": "text/plain",
                    "size_bytes": payload.count,
                    "state": "claimable",
                    "created_at": "2026-01-01T00:00:00Z",
                    "expires_at": "2026-01-02T00:00:00Z",
                ]))
            default:
                return self.makeErrorResponse(code: "invalid_request", requestID: "req_method", status: 400, message: "bad method")
            }
        }

        let store = InMemoryDerbyTokenStore(token: "\(token)A")
        let client = try DerbyAPIClient(endpoint: try endpoint(), tokenStore: store)
        let reserved = try await client.reserveUpload(filename: "hello.txt", mediaType: "text/plain", sizeBytes: Int64(payload.count), idempotencyKey: "idem_upload")
        XCTAssertEqual(reserved.state, "reserved")
        try store.write("\(token)B")
        let status = try await client.getUpload(uploadID: uploadID)
        XCTAssertEqual(status.state, "reserved")
        try store.write("\(token)C")
        let uploaded = try await client.putUploadContent(uploadID: uploadID, fileURL: sourceURL, expectedSizeBytes: Int64(payload.count))
        XCTAssertEqual(uploaded.state, "claimable")
        XCTAssertEqual(observedTokens.read(), ["\(token)A", "\(token)B", "\(token)C"])
    }

    func testBackgroundUploadTransportUsesCurrentTokenAndExactStatuses() async throws {
        let payload = Data("background".utf8)
        let uploadID = "upl_bbbbbbbbbbbbbbbbbbbb"
        let sourceURL = temporaryFileURL(name: "background-upload")
        try payload.write(to: sourceURL)
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: sourceURL.path)
        let observed = LockedValue<[(String, String)]>([])

        server.setHandler { request in
            let authorization = request.header("authorization") ?? ""
            observed.update { $0.append((request.method, String(authorization.dropFirst(7)))) }
            let state = request.method == "PUT" ? "claimable" : "reserved"
            let status = request.method == "GET" ? 200 : 201
            let requestID = "req_background_\(request.method.lowercased())"
            if request.method == "POST" {
                XCTAssertEqual(request.path, "/api/v1/uploads")
                XCTAssertEqual(request.header("idempotency-key"), "idem_background")
            } else {
                XCTAssertEqual(request.path, "/api/v1/uploads/\(uploadID)")
            }
            if request.method == "PUT" { XCTAssertEqual(request.body, payload) }
            return FixtureResponse(status: status, headers: ["Content-Type": "application/json", "X-Request-ID": requestID], body: self.makeSuccessEnvelope([
                "id": uploadID,
                "filename": "background.txt",
                "media_type": "text/plain",
                "size_bytes": payload.count,
                "state": state,
                "created_at": "2026-01-01T00:00:00Z",
                "expires_at": "2026-01-02T00:00:00Z",
            ]))
        }

        let tokenStore = InMemoryDerbyTokenStore(token: "\(token)A")
        let transport = DerbyBackgroundUploadNetworkTransport(
            endpoint: try endpoint(),
            tokenStore: tokenStore,
            backgroundSessionIdentifier: "com.sdougbrown.derby.tests.\(UUID().uuidString)"
        )
        defer { transport.destroy() }
        let reserved = try await transport.reserveUpload(filename: "background.txt", mediaType: "text/plain", sizeBytes: Int64(payload.count), idempotencyKey: "idem_background")
        XCTAssertEqual(reserved.state, "reserved")
        try tokenStore.write("\(token)B")
        let status = try await transport.getUpload(uploadID: uploadID)
        XCTAssertEqual(status.state, "reserved")
        try tokenStore.write("\(token)C")
        let uploaded = try await transport.putUploadContent(uploadID: uploadID, fileURL: sourceURL, expectedSizeBytes: Int64(payload.count))
        XCTAssertEqual(uploaded.state, "claimable")
        XCTAssertEqual(observed.read().map(\.0), ["POST", "GET", "PUT"])
        XCTAssertEqual(observed.read().map(\.1), ["\(token)A", "\(token)B", "\(token)C"])
    }

    func testMediaAndArtifactDownloadsStreamInlineContentWithSingleRangeAndTokenRotation() async throws {
        let observedTokens = LockedValue<[String]>([])
        let observedRanges = LockedValue<[String?]>([])
        let mediaBody = Data([0x01, 0x02, 0x03, 0x04])
        let artifactBody = Data([0x41, 0x42])
        server.setHandler { request in
            guard let authorization = request.header("authorization") else {
                return self.makeErrorResponse(code: "unauthenticated", requestID: "req_missing_auth", status: 401, message: "missing")
            }
            observedTokens.update { $0.append(String(authorization.dropFirst(7))) }
            observedRanges.update { $0.append(request.header("range")) }
            switch request.path {
            case "/api/v1/media/med_aaaaaaaaaaaaaaaaaaaa":
                XCTAssertEqual(request.method, "GET")
                return FixtureResponse(status: 200, headers: [
                    "Content-Type": "image/jpeg",
                    "Content-Disposition": "inline; filename=\"preview.jpg\"",
                    "Accept-Ranges": "bytes",
                    "ETag": "\"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"",
                    "X-Request-ID": "req_media",
                ], body: mediaBody)
            case "/api/v1/artifacts/art_aaaaaaaaaaaaaaaaaaaa":
                XCTAssertEqual(request.method, "GET")
                XCTAssertEqual(request.header("range"), "bytes=1-2")
                return FixtureResponse(status: 206, headers: [
                    "Content-Type": "application/pdf",
                    "Content-Disposition": "inline; filename=\"artifact.pdf\"",
                    "Accept-Ranges": "bytes",
                    "Content-Range": "bytes 1-2/4",
                    "ETag": "\"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\"",
                    "X-Request-ID": "req_artifact",
                ], body: artifactBody)
            default:
                return self.makeErrorResponse(code: "not_found", requestID: "req_missing", status: 404, message: "missing")
            }
        }

        let store = InMemoryDerbyTokenStore(token: "\(token)A")
        let client = try DerbyAPIClient(endpoint: try endpoint(), tokenStore: store)
        let mediaURL = temporaryFileURL(name: "media.bin")
        let artifactURL = temporaryFileURL(name: "artifact.bin")

        let mediaResult = try await client.getMedia(mediaID: "med_aaaaaaaaaaaaaaaaaaaa", to: mediaURL)
        XCTAssertEqual(mediaResult.statusCode, 200)
        XCTAssertEqual(mediaResult.byteCount, Int64(mediaBody.count))
        XCTAssertEqual(try Data(contentsOf: mediaURL), mediaBody)

        try store.write("\(token)B")
        let artifactResult = try await client.getArtifact(artifactID: "art_aaaaaaaaaaaaaaaaaaaa", range: "bytes=1-2", to: artifactURL)
        XCTAssertEqual(artifactResult.statusCode, 206)
        XCTAssertEqual(artifactResult.byteCount, Int64(artifactBody.count))
        XCTAssertEqual(try Data(contentsOf: artifactURL), artifactBody)
        XCTAssertEqual(observedTokens.read(), ["\(token)A", "\(token)B"])
        XCTAssertEqual(observedRanges.read(), [nil, "bytes=1-2"])
    }

    func testMediaDownloadsRejectConfiguredOverflowAndContentRangeLengthMismatch() async throws {
        let call = LockedValue(0)
        server.setHandler { _ in
            let index = call.update { value -> Int in defer { value += 1 }; return value }
            if index == 0 {
                return FixtureResponse(status: 200, headers: [
                    "Content-Type": "image/jpeg",
                    "Content-Disposition": "inline; filename=\"preview.jpg\"",
                    "Accept-Ranges": "bytes",
                    "ETag": "\"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"",
                    "X-Request-ID": "req_media_overflow",
                ], body: Data([0x01, 0x02, 0x03, 0x04]))
            }
            return FixtureResponse(status: 206, headers: [
                "Content-Type": "application/pdf",
                "Content-Disposition": "inline; filename=\"partial.pdf\"",
                "Accept-Ranges": "bytes",
                "Content-Range": "bytes 1-2/4",
                "ETag": "\"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\"",
                "X-Request-ID": index == 1 ? "req_range_length_mismatch" : "req_range_request_mismatch",
            ], body: index == 1 ? Data([0x41]) : Data([0x41, 0x42]))
        }

        let destination = temporaryFileURL(name: "bounded-media")
        try Data("existing".utf8).write(to: destination)
        let boundedClient = try DerbyAPIClient(
            endpoint: try endpoint(),
            tokenStore: InMemoryDerbyTokenStore(token: token),
            maxMediaReadBytes: 3
        )
        do {
            _ = try await boundedClient.getMedia(mediaID: "med_aaaaaaaaaaaaaaaaaaaa", to: destination)
            XCTFail("expected configured media bound")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .responseTooLarge)
        }
        XCTAssertEqual(try Data(contentsOf: destination), Data("existing".utf8))

        let client = try DerbyAPIClient(endpoint: try endpoint(), tokenStore: InMemoryDerbyTokenStore(token: token))
        do {
            _ = try await client.getArtifact(artifactID: "art_aaaaaaaaaaaaaaaaaaaa", range: "bytes=1-2", to: destination)
            XCTFail("expected content range mismatch")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .malformedResponse)
        }
        XCTAssertEqual(try Data(contentsOf: destination), Data("existing".utf8))

        do {
            _ = try await client.getArtifact(artifactID: "art_aaaaaaaaaaaaaaaaaaaa", range: "bytes=2-3", to: destination)
            XCTFail("expected response range mismatch")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .malformedResponse)
        }
        XCTAssertEqual(try Data(contentsOf: destination), Data("existing".utf8))
    }

    func testArtifactDownloadAcceptsFrozenOctetStreamContent() async throws {
        let body = Data([0x00, 0x01, 0x02])
        server.setHandler { _ in
            FixtureResponse(status: 200, headers: [
                "Content-Type": "application/octet-stream",
                "Content-Disposition": "inline; filename=\"artifact.bin\"",
                "Accept-Ranges": "bytes",
                "ETag": "\"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"",
                "X-Request-ID": "req_octet_artifact",
            ], body: body)
        }
        let client = try DerbyAPIClient(endpoint: try endpoint(), tokenStore: InMemoryDerbyTokenStore(token: token))
        let destination = temporaryFileURL(name: "octet-artifact")
        let result = try await client.getArtifact(artifactID: "art_aaaaaaaaaaaaaaaaaaaa", to: destination)
        XCTAssertEqual(result.byteCount, 3)
        XCTAssertEqual(try Data(contentsOf: destination), body)
    }

    func testMediaAndArtifactRejectUnsupportedInlineContentAndInvalidRanges() async throws {
        let call = LockedValue(0)
        server.setHandler { request in
            let index = call.update { value -> Int in defer { value += 1 }; return value }
            switch index {
            case 0:
                return FixtureResponse(status: 200, headers: [
                    "Content-Type": "invalid content type",
                    "Content-Disposition": "inline; filename=\"blob.bin\"",
                    "Accept-Ranges": "bytes",
                    "ETag": "\"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"",
                    "X-Request-ID": "req_octet",
                ], body: Data([0x00]))
            case 1:
                return FixtureResponse(status: 200, headers: [
                    "Content-Type": "image/jpeg",
                    "Content-Disposition": "attachment; filename=\"blob.jpg\"",
                    "Accept-Ranges": "bytes",
                    "ETag": "\"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"",
                    "X-Request-ID": "req_attachment",
                ], body: Data([0x00]))
            default:
                return self.makeErrorResponse(code: "invalid_request", requestID: "req_redirect_media", status: 302, message: "redirect", headers: ["Location": "/redirected"])
            }
        }

        let client = try DerbyAPIClient(endpoint: try endpoint(), tokenStore: InMemoryDerbyTokenStore(token: token))
        do {
            _ = try await client.getMedia(mediaID: "med_aaaaaaaaaaaaaaaaaaaa", to: temporaryFileURL(name: "bad-media"))
            XCTFail("expected invalid MIME rejection")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .invalidContentType)
        }
        do {
            _ = try await client.getArtifact(artifactID: "art_aaaaaaaaaaaaaaaaaaaa", to: temporaryFileURL(name: "bad-artifact"))
            XCTFail("expected inline disposition rejection")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .invalidContentType)
        }
        do {
            _ = try await client.getMedia(mediaID: "med_aaaaaaaaaaaaaaaaaaaa", range: "bytes=0-1,3-4", to: temporaryFileURL(name: "bad-range"))
            XCTFail("expected invalid range")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .invalidRequest)
        }
        do {
            _ = try await client.getArtifact(artifactID: "art_aaaaaaaaaaaaaaaaaaaa", to: temporaryFileURL(name: "redirect-artifact"))
            XCTFail("expected redirect refusal")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .malformedResponse)
        }
    }

    func testErrorEnvelopeTypesAndRedactedDetails() async throws {
        let endpoint = try endpoint()
        let store = InMemoryDerbyTokenStore(token: token)
        let calls = LockedValue(0)
        server.setHandler { _ in
            let call = calls.update { value -> Int in defer { value += 1 }; return value }
            switch call {
            case 0:
                return self.makeErrorResponse(code: "unsupported_code", requestID: "req_unknown", status: 400, message: "bad")
            case 1:
                return self.makeErrorResponse(code: "unauthenticated", requestID: "req_body", status: 401, message: "bad", details: ["token": self.token], headers: ["X-Request-ID": "req_header"])
            case 2:
                return self.makeErrorResponse(code: "unauthenticated", requestID: "req_body", status: 401, message: "bad", details: ["token": self.token])
            case 3:
                return self.makeErrorResponse(code: "invalid_request", requestID: "req_body", status: 500, message: "bad")
            default:
                return self.makeErrorResponse(code: "invalid_request", requestID: "req_body", status: 400, message: "bad", details: ["token": self.token])
            }
        }

        let client = try DerbyAPIClient(endpoint: endpoint, tokenStore: store)

        do {
            _ = try await client.getJob(jobID: jobID)
            XCTFail("expected malformed response")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .malformedResponse)
        }

        do {
            _ = try await client.getJob(jobID: jobID)
            XCTFail("expected malformed response")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .malformedResponse)
        }

        do {
            _ = try await client.getJob(jobID: jobID)
            XCTFail("expected typed authentication error")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .unauthenticated(requestID: "req_body"))
            XCTAssertFalse(String(describing: error).contains(token))
        }

        do {
            _ = try await client.getJob(jobID: jobID)
            XCTFail("expected status/code mismatch rejection")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .malformedResponse)
        }

        do {
            _ = try await client.getJob(jobID: jobID)
            XCTFail("expected api error")
        } catch let error as DerbyTransportError {
            if case let .api(status, code, requestID, details) = error {
                XCTAssertEqual(status, 400)
                XCTAssertEqual(code, .invalidRequest)
                XCTAssertEqual(requestID, "req_body")
                XCTAssertFalse(String(describing: details).contains(token))
                XCTAssertTrue(String(describing: details).contains("[REDACTED]"))
                XCTAssertFalse(String(reflecting: error).contains(token))
            } else {
                XCTFail("wrong error: \(error)")
            }
        }
    }

    func testMalformedAndOversizedAPIAndSSEBodies() async throws {
        let endpoint = try endpoint()
        let store = InMemoryDerbyTokenStore(token: token)

        server.setHandler { _ in
            return FixtureResponse(status: 200, headers: ["Content-Type": "application/json", "X-Request-ID": "req_bad"], body: Data("not-json".utf8))
        }
        let jsonClient = try DerbyAPIClient(endpoint: endpoint, tokenStore: store)
        do {
            _ = try await jsonClient.getJob(jobID: jobID)
            XCTFail("expected malformed response")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .malformedResponse)
        }

        let largeBody = String(repeating: "x", count: 64)
        server.setHandler { _ in
            return FixtureResponse(status: 200, headers: ["Content-Type": "application/json", "X-Request-ID": "req_tiny"], body: Data(largeBody.utf8))
        }
        let tinyBufferClient = try DerbyAPIClient(endpoint: endpoint, tokenStore: store, maxResponseBytes: 16)
        do {
            _ = try await tinyBufferClient.getJob(jobID: jobID)
            XCTFail("expected response too large")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .responseTooLarge)
        }

        server.setHandler { request in
            XCTAssertEqual(request.path, "/api/v1/jobs/\(self.jobID)/events")
            let response = try! self.eventFrame("events/valid/job_snapshot.json", streamID: self.streamID, eventID: 2)
            return FixtureResponse(status: 200, headers: ["Content-Type": "text/event-stream", "X-Request-ID": "req_sse"], body: response)
        }
        let tinyStreamClient = try DerbyAPIClient(endpoint: endpoint, tokenStore: store, maxSSEBytes: 32)
        do {
            for try await _ in tinyStreamClient.streamJobEvents(jobID: jobID) { XCTFail("expected stream to fail") }
            XCTFail("expected stream failure")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .streamTooLarge)
        }
    }

    func testSSEParserCommentsMultilineAndEOF() throws {
        let fixture = try FixtureLoader.jsonObject("events/valid/job_snapshot.json") as! [String: Any]
        var parser = SSEParser(maxEventBytes: 8192, maxBufferedBytes: 8192)

        var body = ": keepalive\r\n"
        body += "id: \(streamID):1\r\n"
        let pretty = try! String(data: JSONSerialization.data(withJSONObject: fixture, options: .prettyPrinted), encoding: .utf8) ?? "{}"
        for line in pretty.split(separator: "\n") {
            body += "data: \(line)\r\n"
        }
        body += "\r\n"

        var parsed: [DerbyEvent] = []
        for byte in body.utf8 {
            if let event = try parser.append(byte) { parsed.append(event) }
        }
        if let event = try parser.finish() { parsed.append(event) }
        XCTAssertEqual(parsed.map(\.cursor.description), ["\(streamID):1"])

        var eofParser = SSEParser(maxEventBytes: 8192, maxBufferedBytes: 8192)
        let eofEvent = try makeEvent(streamID: streamID, eventID: 1)
        let eofJSON = String(data: try eofEvent.encoded(), encoding: .utf8)!
        let eofBody = "id: \(streamID):1\r\ndata: \(eofJSON)"
        for byte in eofBody.utf8 { _ = try eofParser.append(byte) }
        XCTAssertEqual(try eofParser.finish()?.cursor.description, "\(streamID):1")

        let bad = "id:\(streamID):1\u{0}\\n\r\ndata: {}\r\n\r\n"
        var badParser = SSEParser(maxEventBytes: 16, maxBufferedBytes: 16)
        XCTAssertThrowsError(try bad.utf8.forEach { _ = try badParser.append($0) })
    }

    func testFrozenEventFixturesDecodeStrictly() throws {
        for path in try FixtureLoader.jsonPaths(under: "events/valid") {
            XCTAssertNoThrow(try FixtureLoader.decode(path, as: DerbyEvent.self), path)
        }
        for path in try FixtureLoader.jsonPaths(under: "events/invalid") {
            XCTAssertThrowsError(try FixtureLoader.decode(path, as: DerbyEvent.self), path)
        }

        var eventID: Int64 = 100
        for path in try FixtureLoader.jsonPaths(under: "ui-blocks/valid") {
            let ui = try JSONDecoder().decode(DerbyJSONValue.self, from: FixtureLoader.data(path))
            XCTAssertNoThrow(try DerbyEvent(streamID: streamID, eventID: eventID, jobID: jobID, type: "ui_block.created", occurredAt: "2026-07-12T18:31:05Z", payload: .object(["message_id": .string("msg_01hstage1demo0001"), "ui": ui])), path)
            eventID += 1
        }
        for path in try FixtureLoader.jsonPaths(under: "ui-blocks/invalid") {
            let ui = try JSONDecoder().decode(DerbyJSONValue.self, from: FixtureLoader.data(path))
            XCTAssertThrowsError(try DerbyEvent(streamID: streamID, eventID: eventID, jobID: jobID, type: "ui_block.created", occurredAt: "2026-07-12T18:31:05Z", payload: .object(["message_id": .string("msg_01hstage1demo0001"), "ui": ui])), path)
            eventID += 1
        }
    }

    func testLongStreamKeepsOnlyBoundedPendingState() throws {
        var parser = SSEParser(maxEventBytes: 8192, maxBufferedBytes: 8192)
        for _ in 0..<2_000 {
            for byte in Data(": keepalive\r\n".utf8) { _ = try parser.append(byte) }
        }
        let event = try makeEvent(streamID: streamID, eventID: 1)
        var parsed: DerbyEvent?
        for byte in try eventFrame(event) {
            if let value = try parser.append(byte) { parsed = value }
        }
        XCTAssertEqual(parsed?.cursor, event.cursor)
    }

    func testRejectsWrongContentTypeAndDoesNotFollowRedirects() async throws {
        let calls = LockedValue(0)
        server.setHandler { request in
            let call = calls.update { value -> Int in defer { value += 1 }; return value }
            if call == 0 {
                return try! self.makeResponse("api/valid/get-job.json", headers: ["Content-Type": "text/plain"])
            }
            if call == 1 {
                return self.makeErrorResponse(
                    code: "invalid_request",
                    requestID: "req_redirect",
                    status: 302,
                    headers: ["Location": "/redirected"]
                )
            }
            XCTFail("authenticated request followed a redirect to \(request.path)")
            return try! self.makeResponse("api/valid/get-job.json")
        }

        let client = try DerbyAPIClient(endpoint: try endpoint(), tokenStore: InMemoryDerbyTokenStore(token: token))
        do {
            _ = try await client.getJob(jobID: jobID)
            XCTFail("expected content-type rejection")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .invalidContentType)
        }

        do {
            _ = try await client.getJob(jobID: jobID)
            XCTFail("expected redirect response")
        } catch let error as DerbyTransportError {
            XCTAssertEqual(error, .malformedResponse)
        }
        XCTAssertEqual(calls.read(), 2)
    }

    func testReconcilerUsesSnapshotThenSSEAndSuppressesDuplicateEvents() async throws {
        let first = try makeEvent(streamID: streamID, eventID: 1)
        let duplicate = try makeEvent(streamID: streamID, eventID: 1)
        let later = try makeEvent(path: "events/valid/job_snapshot.json", streamID: streamID, eventID: 2)

        let updates = LockedValue<[DerbyReconciliationUpdate]>([])
        let snapshot = try AuthoritativeJobSnapshot(job: first.payload["job"]!)
        let transport = ScriptedJobTransport(
            snapshots: [
                { snapshot }
            ],
            streams: [
                { _ in
                    AsyncThrowingStream { continuation in
                        continuation.yield(first)
                        continuation.yield(duplicate)
                        continuation.yield(later)
                        continuation.finish()
                    }
                }
            ]
        )

        let reconciler = DerbyJobReconciler(jobID: jobID, transport: transport) { update in
            updates.update { $0.append(update) }
        }
        await reconciler.start()
        try await waitUntil { updates.read().filter { if case .event = $0 { return true }; return false }.count >= 2 }
        await reconciler.stop()

        let recordedUpdates = updates.read()
        let snapshotCount = recordedUpdates.filter {
            if case .snapshot = $0 { return true } else { return false }
        }.count
        let eventCount = recordedUpdates.filter {
            if case .event = $0 { return true } else { return false }
        }.count
        let cursor = await reconciler.currentCursor()

        XCTAssertEqual(snapshotCount, 1)
        XCTAssertEqual(eventCount, 2)
        XCTAssertEqual(cursor?.eventID, 2)
    }

    func testReconcilerStaleStreamForcesFallbackPollAndResetsCursor() async throws {
        let firstSnapshot = try AuthoritativeJobSnapshot(job: makeEvent(path: "events/valid/job_snapshot.json", streamID: streamID, eventID: 1).payload["job"]!)
        let terminal = try {
            var obj = try FixtureLoader.jsonObject("events/valid/job_snapshot.json") as! [String: Any]
            var payload = obj["payload"] as! [String: Any]
            var job = payload["job"] as! [String: Any]
            job["state"] = "completed"
            payload["job"] = job
            obj["payload"] = payload
            obj["event_id"] = 2
            return try JSONDecoder().decode(DerbyEvent.self, from: try JSONSerialization.data(withJSONObject: obj))
        }()
        let initialEvent = try makeEvent(streamID: streamID, eventID: 1)
        let staleEvent = try makeEvent(path: "events/valid/job_state.json", streamID: "str_01hstage1other0001", eventID: 2)

        let updates = LockedValue<[DerbyReconciliationUpdate]>([])
        let sleeper = LimitedSleeper(failAfter: 2)
        let transport = ScriptedJobTransport(
            snapshots: [
                { firstSnapshot },
                { try! AuthoritativeJobSnapshot(job: terminal.payload["job"]!) }
            ],
            streams: [
                { _ in
                    AsyncThrowingStream { continuation in
                        continuation.yield(initialEvent)
                        continuation.yield(staleEvent)
                        continuation.finish()
                    }
                }
            ]
        )
        let reconciler = DerbyJobReconciler(jobID: jobID, transport: transport, sleeper: sleeper, backoff: DerbyBackoffPolicy(initial: 1, maximum: 1)) { update in
            updates.update { $0.append(update) }
        }

        await reconciler.start()
        try await waitUntil { transport.snapshotCount >= 2 }
        await reconciler.stop()

        let hasStreamLost = updates.read().contains {
            if case .streamLost = $0 { return true }
            return false
        }
        XCTAssertTrue(hasStreamLost)
        XCTAssertEqual(transport.snapshotCount, 2)
    }

    func testReachabilityAndForegroundResetsLastEventID() async throws {
        let snapshot = try AuthoritativeJobSnapshot(job: makeEvent(path: "events/valid/job_snapshot.json", streamID: streamID, eventID: 1).payload["job"]!)
        let event = try makeEvent(path: "events/valid/job_snapshot.json", streamID: streamID, eventID: 1)

        let transport = BlockingJobTransport(snapshot: snapshot, event: event)
        let reconciler = DerbyJobReconciler(jobID: jobID, transport: transport)

        await reconciler.start()
        try await waitUntil { transport.snapshotCount >= 1 && transport.streamRequestIDs.count >= 1 }
        await reconciler.setReachability(false)
        let afterPause = transport.snapshotCount
        try await Task.sleep(nanoseconds: 20_000_000)
        XCTAssertEqual(transport.snapshotCount, afterPause)

        await reconciler.setReachability(true)
        try await waitUntil { transport.snapshotCount > afterPause }

        await reconciler.foreground()
        try await waitUntil { transport.streamRequestIDs.count >= 3 }
        XCTAssertEqual(transport.streamRequestIDs, [nil, "\(streamID):1", nil])

        await reconciler.stop()
    }

    func testExponentialBackoffBounded() async throws {
        let snapshot = try AuthoritativeJobSnapshot(job: makeEvent(path: "events/valid/job_snapshot.json", streamID: streamID, eventID: 1).payload["job"]!)
        let transport = ScriptedJobTransport(
            snapshots: [
                { snapshot },
                { snapshot },
                { snapshot }
            ],
            streams: [
                { _ in AsyncThrowingStream { $0.finish(throwing: DerbyTransportError.network) } },
                { _ in AsyncThrowingStream { $0.finish(throwing: DerbyTransportError.network) } },
                { _ in AsyncThrowingStream { $0.finish(throwing: DerbyTransportError.network) }
                }
            ]
        )
        let sleeper = LimitedSleeper(failAfter: 3)
        let reconciler = DerbyJobReconciler(jobID: jobID, transport: transport, sleeper: sleeper, backoff: DerbyBackoffPolicy(initial: 1, maximum: 2))

        await reconciler.start()
        try await waitUntil { sleeper.delays.count >= 3 }
        await reconciler.stop()
        XCTAssertEqual(sleeper.delays, [1, 2, 2])
    }

    func testCancellationStopsReconciler() async throws {
        let snapshot = try AuthoritativeJobSnapshot(job: makeEvent(path: "events/valid/job_snapshot.json", streamID: streamID, eventID: 1).payload["job"]!)
        let event = try makeEvent(path: "events/valid/job_snapshot.json", streamID: streamID, eventID: 1)
        let transport = BlockingJobTransport(snapshot: snapshot, event: event)
        let reconciler = DerbyJobReconciler(jobID: jobID, transport: transport)

        await reconciler.start()
        try await waitUntil { transport.snapshotCount >= 1 }
        let calls = transport.snapshotCount
        await reconciler.stop()
        try await Task.sleep(nanoseconds: 30_000_000)
        XCTAssertEqual(transport.snapshotCount, calls)
    }
}
