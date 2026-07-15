import Foundation
import XCTest
@testable import DerbyCore

private enum WorkTestFixture {
    static let projectID = "demo-app"
    static let projectName = "Demo App"
    static let sourcePath = "src/main.go"
    static let sourceText = "Initial file text."
    static let sourceSHA256 = String(repeating: "a", count: 64)
    static let headSHA = "0123456789abcdef0123456789abcdef01234567"
    static let now = "2026-07-14T10:00:00Z"
    static let expires = "2026-07-14T10:15:00Z"
    static let approvalID = "apr_01hstage1demo0001"
    static let jobID = "job_01hstage1demo0001"
    static let messageID = "msg_01hstage1demo0004"
    static let executeNonce = "nonce_0123456789abcdef01"

    static let project = DerbyProjectView(
        id: projectID,
        name: projectName,
        sourcePathDisplay: ".",
        statusSummary: nil,
        gitHeadSHA: nil,
        createdAt: now,
        updatedAt: now
    )

    static let projectStatus = DerbyProjectStatusView(
        projectID: projectID,
        state: "clean",
        priority: "normal",
        sourcePath: "/workspace",
        focus: nil,
        nextActions: nil,
        risks: nil,
        blockers: nil,
        updatedAt: now
    )

    static let sourceFile = DerbySourceFileView(
        path: sourcePath,
        mediaType: "text/plain; charset=utf-8",
        sizeBytes: Int64(sourceText.utf8.count),
        sha256: sourceSHA256,
        previewText: sourceText,
        truncated: false,
        lineCount: Int64(sourceText.components(separatedBy: "\n").count)
    )

    static let patchResult = DerbySourceEditResultView(
        path: sourcePath,
        sha256: sourceSHA256,
        sizeBytes: Int64(sourceText.utf8.count),
        updatedAt: now,
        auditRecordID: nil
    )

    static func approval(state: DerbyApprovalState, invalidationReason: DerbyApprovalInvalidationReason? = nil, approvedAt: String? = nil, rejectedAt: String? = nil, executedAt: String? = nil, id: String = approvalID) -> DerbyApprovalView {
        DerbyApprovalView(
            id: id,
            state: state,
            operationKind: .sourceEdit,
            projectID: projectID,
            createdAt: now,
            expiresAt: expires,
            approvedAt: approvedAt,
            rejectedAt: rejectedAt,
            executedAt: executedAt,
            invalidationReason: invalidationReason,
            ownerCredentialGeneration: 1,
            activationEpoch: 1,
            executeNonce: executeNonce,
            expectedHeadSHA: headSHA,
            expectedContentSHA256: sourceSHA256,
            summary: nil,
            context: .owner
        )
    }

    static let sourceApprovalRequest = DerbyApprovalRequestInput.sourceEdit(
        projectID: projectID,
        path: sourcePath,
        originalSHA256: sourceSHA256,
        newText: sourceText,
        context: .owner
    )

    static let requestedApproval = approval(state: .requested)
    static let approvedApproval = approval(state: .approved, approvedAt: now)
    static let executedApproval = approval(state: .executed, executedAt: now)
    static let generatedUIRequestedApproval = DerbyApprovalView(
        id: approvalID,
        state: .requested,
        operationKind: .gitCommit,
        projectID: projectID,
        createdAt: now,
        expiresAt: expires,
        ownerCredentialGeneration: 1,
        activationEpoch: 1,
        executeNonce: executeNonce,
        expectedHeadSHA: headSHA,
        summary: "git_commit for demo-app",
        context: .generatedUI(jobID: jobID, messageID: messageID)
    )

    static let executionResult = DerbyApprovalExecutionResultView(
        approval: executedApproval,
        sourceEditResult: patchResult,
        gitCommitSHA: nil,
        stagedPaths: nil,
        unstagedPaths: nil
    )
}

private func listView<Item>(items: [Item]) -> DerbyListView<Item> {
    DerbyListView(items: items, page: DerbyPageMeta(pageSize: 1))
}

private func jsonValue(from object: Any) throws -> DerbyJSONValue {
    try JSONDecoder().decode(DerbyJSONValue.self, from: JSONSerialization.data(withJSONObject: object))
}

private func responseData(fromFixture path: String) throws -> Data {
    let root = try XCTUnwrap(FixtureLoader.jsonObject(path) as? [String: Any])
    let response = try XCTUnwrap(root["response"] as? [String: Any])
    let body = try XCTUnwrap(response["body"] as? [String: Any])
    let data = try XCTUnwrap(body["data"])
    return try JSONSerialization.data(withJSONObject: data)
}

private func generatedUI(fromFixture path: String) throws -> DerbyGeneratedUI {
    let value = try jsonValue(from: FixtureLoader.jsonObject(path))
    return try DerbyGeneratedUI(value: value)
}

private func generatedUITextNode(text: String) throws -> DerbyGeneratedUI {
    try DerbyGeneratedUI(value: jsonValue(from: [
        "schema_version": "derby.ui-blocks.v1",
        "root": [
            "kind": "text",
            "text": text,
        ]
    ]))
}

private func oversizedSerializedValidDepthUI() throws -> DerbyJSONValue {
    var children: [[String: String]] = []
    let line = String(repeating: "x", count: 1700)
    for _ in 0..<50 {
        children.append(["kind": "text", "text": line])
    }
    return try jsonValue(from: [
        "schema_version": "derby.ui-blocks.v1",
        "root": [
            "kind": "vertical_stack",
            "children": children,
        ]
    ])
}

private func findActionRequest(in node: DerbyGeneratedUINode) -> DerbyGeneratedUIActionRequest? {
    if let request = node.request { return request }
    for child in node.children {
        if let request = findActionRequest(in: child) { return request }
    }
    if let child = node.child {
        return findActionRequest(in: child)
    }
    return nil
}

private final class WorkTransportSpy: DerbyWorkTransport {
    private enum CallCounter {
        case listProjects
        case getProject
        case getProjectLedgerEntry
        case getProjectStatus
        case listProjectLedgerEntries
        case listProjectTasks
        case listProjectSourceEntries
        case getProjectSourceFile
        case patchProjectSourceFile
        case searchProjectSource
        case getProjectGitStatus
        case getProjectGitDiff
        case listProjectGitBranches
        case listProjectGitLog
        case listApprovals
        case createApprovalRequest
        case getApproval
        case approveApproval
        case rejectApproval
        case executeApproval
    }

    private let lock = NSLock()

    private var listProjectsCalls = 0
    private var getProjectCalls = 0
    private var getProjectLedgerEntryCalls = 0
    private var getProjectStatusCalls = 0
    private var listProjectLedgerEntriesCalls = 0
    private var listProjectTasksCalls = 0
    private var listProjectSourceEntriesCalls = 0
    private var getProjectSourceFileCalls = 0
    private var patchProjectSourceFileCalls = 0
    private var searchProjectSourceCalls = 0
    private var lastSearchProjectSourceRequest: DerbySearchSourceRequestBody?
    private var getProjectGitStatusCalls = 0
    private var getProjectGitDiffCalls = 0
    private var listProjectGitBranchesCalls = 0
    private var listProjectGitLogCalls = 0
    private var listApprovalsCalls = 0
    private var createApprovalRequestCalls = 0
    private var getApprovalCalls = 0
    private var approveApprovalCalls = 0
    private var rejectApprovalCalls = 0
    private var executeApprovalCalls = 0

    private let listProjectsResult: Result<DerbyListView<DerbyProjectView>, Error>
    private let getProjectResult: Result<DerbyProjectView, Error>
    private let getProjectStatusResult: Result<DerbyProjectStatusView, Error>
    private let listProjectLedgerEntriesResult: Result<DerbyListView<DerbyLedgerEntryRefView>, Error>
    private let listProjectTasksResult: Result<DerbyListView<DerbyTaskView>, Error>
    private let listProjectSourceEntriesResult: Result<DerbyListView<DerbySourceEntryView>, Error>
    private let sourceFileByPath: [String: Result<DerbySourceFileView, Error>]
    private let patchProjectSourceFileResult: Result<DerbySourceEditResultView, Error>
    private let searchProjectSourceResult: Result<DerbySearchResultView, Error>
    private let getProjectGitStatusResult: Result<DerbyGitStatusView, Error>
    private let getProjectGitDiffResult: Result<DerbyGitDiffView, Error>
    private let listProjectGitBranchesResult: Result<DerbyGitBranchListView, Error>
    private let listProjectGitLogResult: Result<DerbyListView<DerbyGitLogEntryView>, Error>

    private let listApprovalsResult: Result<DerbyListView<DerbyApprovalView>, Error>
    private let createApprovalRequestResult: Result<DerbyApprovalView, Error>
    private let getApprovalResultByID: [String: Result<DerbyApprovalView, Error>]
    private let defaultGetApprovalResult: Result<DerbyApprovalView, Error>
    private let approveApprovalResult: Result<DerbyApprovalView, Error>
    private let rejectApprovalResult: Result<DerbyApprovalView, Error>
    private let executeApprovalResult: Result<DerbyApprovalExecutionResultView, Error>

    init(
        listProjectsResult: Result<DerbyListView<DerbyProjectView>, Error> = .success(listView(items: [])),
        getProjectResult: Result<DerbyProjectView, Error> = .success(WorkTestFixture.project),
        getProjectStatusResult: Result<DerbyProjectStatusView, Error> = .success(WorkTestFixture.projectStatus),
        listProjectLedgerEntriesResult: Result<DerbyListView<DerbyLedgerEntryRefView>, Error> = .success(listView(items: [])),
        listProjectTasksResult: Result<DerbyListView<DerbyTaskView>, Error> = .success(listView(items: [])),
        listProjectSourceEntriesResult: Result<DerbyListView<DerbySourceEntryView>, Error> = .success(listView(items: [])),
        sourceFileByPath: [String: DerbySourceFileView] = [WorkTestFixture.sourcePath: WorkTestFixture.sourceFile],
        patchProjectSourceFileResult: Result<DerbySourceEditResultView, Error> = .success(WorkTestFixture.patchResult),
        searchProjectSourceResult: Result<DerbySearchResultView, Error> = .success(DerbySearchResultView(matches: [], timedOut: false, limitHit: false)),
        getProjectGitStatusResult: Result<DerbyGitStatusView, Error> = .success(DerbyGitStatusView(
            head: DerbyGitStatusHeadView(branch: "main", commitSHA: WorkTestFixture.headSHA, dirty: false),
            staged: [],
            unstaged: [],
            untracked: []
        )),
        getProjectGitDiffResult: Result<DerbyGitDiffView, Error> = .success(DerbyGitDiffView(scope: .working, path: nil, headSHA: WorkTestFixture.headSHA, text: "", truncated: false)),
        listProjectGitBranchesResult: Result<DerbyGitBranchListView, Error> = .success(DerbyGitBranchListView(current: "main", items: [])),
        listProjectGitLogResult: Result<DerbyListView<DerbyGitLogEntryView>, Error> = .success(listView(items: [])),
        listApprovalsResult: Result<DerbyListView<DerbyApprovalView>, Error> = .success(listView(items: [])),
        createApprovalRequestResult: Result<DerbyApprovalView, Error> = .success(WorkTestFixture.requestedApproval),
        getApprovalResultByID: [String: Result<DerbyApprovalView, Error>] = [:],
        defaultGetApprovalResult: Result<DerbyApprovalView, Error> = .success(WorkTestFixture.requestedApproval),
        approveApprovalResult: Result<DerbyApprovalView, Error> = .success(WorkTestFixture.approvedApproval),
        rejectApprovalResult: Result<DerbyApprovalView, Error> = .success(WorkTestFixture.requestedApproval),
        executeApprovalResult: Result<DerbyApprovalExecutionResultView, Error> = .success(WorkTestFixture.executionResult)
    ) {
        self.listProjectsResult = listProjectsResult
        self.getProjectResult = getProjectResult
        self.getProjectStatusResult = getProjectStatusResult
        self.listProjectLedgerEntriesResult = listProjectLedgerEntriesResult
        self.listProjectTasksResult = listProjectTasksResult
        self.listProjectSourceEntriesResult = listProjectSourceEntriesResult
        self.sourceFileByPath = sourceFileByPath.reduce(into: [:]) { result, pair in
            result[pair.key] = .success(pair.value)
        }
        self.patchProjectSourceFileResult = patchProjectSourceFileResult
        self.searchProjectSourceResult = searchProjectSourceResult
        self.getProjectGitStatusResult = getProjectGitStatusResult
        self.getProjectGitDiffResult = getProjectGitDiffResult
        self.listProjectGitBranchesResult = listProjectGitBranchesResult
        self.listProjectGitLogResult = listProjectGitLogResult
        self.listApprovalsResult = listApprovalsResult
        self.createApprovalRequestResult = createApprovalRequestResult
        self.getApprovalResultByID = getApprovalResultByID
        self.defaultGetApprovalResult = defaultGetApprovalResult
        self.approveApprovalResult = approveApprovalResult
        self.rejectApprovalResult = rejectApprovalResult
        self.executeApprovalResult = executeApprovalResult
    }

    var createApprovalRequestCount: Int { lock.withLock { createApprovalRequestCalls } }
    var getProjectSourceFileCount: Int { lock.withLock { getProjectSourceFileCalls } }
    var patchProjectSourceFileCount: Int { lock.withLock { patchProjectSourceFileCalls } }
    var searchProjectSourceCount: Int { lock.withLock { searchProjectSourceCalls } }
    var lastSearchRequest: DerbySearchSourceRequestBody? { lock.withLock { lastSearchProjectSourceRequest } }
    var executeApprovalCount: Int { lock.withLock { executeApprovalCalls } }
    var approveApprovalCount: Int { lock.withLock { approveApprovalCalls } }

    private func next(_ call: CallCounter) {
        lock.withLock {
            switch call {
            case .listProjects: listProjectsCalls += 1
            case .getProject: getProjectCalls += 1
            case .getProjectLedgerEntry: getProjectLedgerEntryCalls += 1
            case .getProjectStatus: getProjectStatusCalls += 1
            case .listProjectLedgerEntries: listProjectLedgerEntriesCalls += 1
            case .listProjectTasks: listProjectTasksCalls += 1
            case .listProjectSourceEntries: listProjectSourceEntriesCalls += 1
            case .getProjectSourceFile: getProjectSourceFileCalls += 1
            case .patchProjectSourceFile: patchProjectSourceFileCalls += 1
            case .searchProjectSource: searchProjectSourceCalls += 1
            case .getProjectGitStatus: getProjectGitStatusCalls += 1
            case .getProjectGitDiff: getProjectGitDiffCalls += 1
            case .listProjectGitBranches: listProjectGitBranchesCalls += 1
            case .listProjectGitLog: listProjectGitLogCalls += 1
            case .listApprovals: listApprovalsCalls += 1
            case .createApprovalRequest: createApprovalRequestCalls += 1
            case .getApproval: getApprovalCalls += 1
            case .approveApproval: approveApprovalCalls += 1
            case .rejectApproval: rejectApprovalCalls += 1
            case .executeApproval: executeApprovalCalls += 1
            }
        }
    }

    func listProjects(pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyProjectView> {
        next(.listProjects)
        return try listProjectsResult.get()
    }

    func getProject(projectID: String) async throws -> DerbyProjectView {
        next(.getProject)
        return try getProjectResult.get()
    }

    func getProjectStatus(projectID: String) async throws -> DerbyProjectStatusView {
        next(.getProjectStatus)
        return try getProjectStatusResult.get()
    }

    func listProjectLedgerEntries(projectID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyLedgerEntryRefView> {
        next(.listProjectLedgerEntries)
        return try listProjectLedgerEntriesResult.get()
    }

    func getProjectLedgerEntry(projectID: String, entryDate: String) async throws -> DerbyLedgerEntryView {
        next(.getProjectLedgerEntry)
        throw DerbyTransportError.invalidRequest
    }

    func listProjectTasks(projectID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyTaskView> {
        next(.listProjectTasks)
        return try listProjectTasksResult.get()
    }

    func listProjectSourceEntries(projectID: String, path: String?, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbySourceEntryView> {
        next(.listProjectSourceEntries)
        return try listProjectSourceEntriesResult.get()
    }

    func getProjectSourceFile(projectID: String, path: String) async throws -> DerbySourceFileView {
        next(.getProjectSourceFile)
        guard let result = sourceFileByPath[path] else { throw DerbyTransportError.invalidRequest }
        return try result.get()
    }

    func patchProjectSourceFile(projectID: String, request: DerbyPatchSourceFileRequestBody, idempotencyKey: String?) async throws -> DerbySourceEditResultView {
        next(.patchProjectSourceFile)
        return try patchProjectSourceFileResult.get()
    }

    func searchProjectSource(projectID: String, request: DerbySearchSourceRequestBody) async throws -> DerbySearchResultView {
        next(.searchProjectSource)
        lock.withLock { lastSearchProjectSourceRequest = request }
        return try searchProjectSourceResult.get()
    }

    func getProjectGitStatus(projectID: String) async throws -> DerbyGitStatusView {
        next(.getProjectGitStatus)
        return try getProjectGitStatusResult.get()
    }

    func getProjectGitDiff(projectID: String, scope: DerbyGitDiffScope, path: String?) async throws -> DerbyGitDiffView {
        next(.getProjectGitDiff)
        return try getProjectGitDiffResult.get()
    }

    func listProjectGitBranches(projectID: String) async throws -> DerbyGitBranchListView {
        next(.listProjectGitBranches)
        return try listProjectGitBranchesResult.get()
    }

    func listProjectGitLog(projectID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyGitLogEntryView> {
        next(.listProjectGitLog)
        return try listProjectGitLogResult.get()
    }

    func listApprovals(pageSize: Int?, pageToken: String?, state: DerbyApprovalState?) async throws -> DerbyListView<DerbyApprovalView> {
        next(.listApprovals)
        return try listApprovalsResult.get()
    }

    func createApprovalRequest(request: DerbyApprovalRequestInput, idempotencyKey: String?) async throws -> DerbyApprovalView {
        next(.createApprovalRequest)
        return try createApprovalRequestResult.get()
    }

    func getApproval(approvalID: String) async throws -> DerbyApprovalView {
        next(.getApproval)
        if let result = getApprovalResultByID[approvalID] {
            return try result.get()
        }
        return try defaultGetApprovalResult.get()
    }

    func approveApproval(approvalID: String, idempotencyKey: String?) async throws -> DerbyApprovalView {
        next(.approveApproval)
        return try approveApprovalResult.get()
    }

    func rejectApproval(approvalID: String, idempotencyKey: String?) async throws -> DerbyApprovalView {
        next(.rejectApproval)
        return try rejectApprovalResult.get()
    }

    func executeApproval(approvalID: String, request: DerbyExecuteApprovalRequestBody, idempotencyKey: String?) async throws -> DerbyApprovalExecutionResultView {
        next(.executeApproval)
        return try executeApprovalResult.get()
    }
}

private extension NSLock {
    func withLock<T>(_ body: () -> T) -> T {
        lock(); defer { unlock() }
        return body()
    }
}

@MainActor
final class WorkTests: XCTestCase {
    func testFrozenStage12ResponseFixturesDecodeIntoStrictModels() throws {
        _ = try JSONDecoder().decode(DerbyProjectView.self, from: responseData(fromFixture: "api/valid/project-detail.json"))
        _ = try JSONDecoder().decode(DerbyListView<DerbySourceEntryView>.self, from: responseData(fromFixture: "api/valid/source-list.json"))
        _ = try JSONDecoder().decode(DerbySourceFileView.self, from: responseData(fromFixture: "api/valid/source-read.json"))
        _ = try JSONDecoder().decode(DerbySourceEditResultView.self, from: responseData(fromFixture: "api/valid/source-edit.json"))
        _ = try JSONDecoder().decode(DerbySearchResultView.self, from: responseData(fromFixture: "api/valid/source-search.json"))
        _ = try JSONDecoder().decode(DerbyGitStatusView.self, from: responseData(fromFixture: "api/valid/git-status.json"))
        _ = try JSONDecoder().decode(DerbyGitDiffView.self, from: responseData(fromFixture: "api/valid/git-diff.json"))
        _ = try JSONDecoder().decode(DerbyListView<DerbyGitLogEntryView>.self, from: responseData(fromFixture: "api/valid/git-log.json"))
        _ = try JSONDecoder().decode(DerbyApprovalView.self, from: responseData(fromFixture: "api/valid/approval-request.json"))
        _ = try JSONDecoder().decode(DerbyApprovalView.self, from: responseData(fromFixture: "api/valid/owner-approval-request.json"))
        _ = try JSONDecoder().decode(DerbyApprovalView.self, from: responseData(fromFixture: "api/valid/approval-get.json"))
        _ = try JSONDecoder().decode(DerbyApprovalView.self, from: responseData(fromFixture: "api/valid/approval-approve.json"))
        _ = try JSONDecoder().decode(DerbyApprovalExecutionResultView.self, from: responseData(fromFixture: "api/valid/approval-execute.json"))

        var additiveProject = try XCTUnwrap(JSONSerialization.jsonObject(with: responseData(fromFixture: "api/valid/project-detail.json")) as? [String: Any])
        additiveProject["future_optional"] = ["enabled": true]
        XCTAssertNoThrow(try JSONDecoder().decode(DerbyProjectView.self, from: JSONSerialization.data(withJSONObject: additiveProject)))

        let unknownTaskState = try jsonValue(from: [
            "id": "task_01hstage1demo0001",
            "title": "Unknown state",
            "state": "future_state",
            "created_at": WorkTestFixture.now,
            "updated_at": WorkTestFixture.now,
        ]).encoded()
        XCTAssertThrowsError(try JSONDecoder().decode(DerbyTaskView.self, from: unknownTaskState))
    }

    func testOwnerEditRetainsDirtyTextOnStaleContent() async throws {
        let spy = WorkTransportSpy(
            patchProjectSourceFileResult: .failure(DerbyTransportError.api(status: 409, code: .staleContent, requestID: "req_stage12", details: nil))
        )
        let store = DerbyWorkStore(transport: spy)

        await store.selectProject(WorkTestFixture.projectID)
        await store.openSourceFile(path: WorkTestFixture.sourcePath)

        store.beginSourceEdit()
        let editedText = "Edited source text for stale-content check."
        store.updateEditorText(editedText)
        XCTAssertTrue(store.sourceEditorDirty)
        XCTAssertTrue(store.sourceEditorActive)

        await store.saveSourceEdit()

        XCTAssertEqual(store.sourceEditorText, editedText)
        XCTAssertTrue(store.sourceEditorDirty)
        XCTAssertTrue(store.sourceEditorActive)
        XCTAssertEqual(store.phase, .failed(DerbyAPIErrorCode.staleContent.rawValue))

        await store.selectProject("other-project")
        XCTAssertEqual(store.selectedProjectID, WorkTestFixture.projectID)
        XCTAssertEqual(store.sourceEditorText, editedText)
        XCTAssertTrue(store.sourceEditorDirty)
        XCTAssertEqual(store.phase, .failed("unsaved_source_changes"))
        XCTAssertEqual(spy.createApprovalRequestCount, 0)
        XCTAssertEqual(spy.approveApprovalCount, 0)
        XCTAssertEqual(spy.executeApprovalCount, 0)
    }

    func testSuccessfulOwnerEditPublishesPatchResultWithoutAStaleFollowupRead() async throws {
        let updatedText = "Updated source text."
        let updatedSHA = String(repeating: "c", count: 64)
        let result = DerbySourceEditResultView(
            path: WorkTestFixture.sourcePath,
            sha256: updatedSHA,
            sizeBytes: Int64(updatedText.utf8.count),
            updatedAt: WorkTestFixture.now
        )
        let spy = WorkTransportSpy(patchProjectSourceFileResult: .success(result))
        let store = DerbyWorkStore(transport: spy)

        await store.selectProject(WorkTestFixture.projectID)
        await store.openSourceFile(path: WorkTestFixture.sourcePath)
        let readsBeforeSave = spy.getProjectSourceFileCount
        store.beginSourceEdit()
        store.updateEditorText(updatedText)
        await store.saveSourceEdit()

        XCTAssertEqual(spy.getProjectSourceFileCount, readsBeforeSave)
        XCTAssertEqual(store.selectedSourceFile?.previewText, updatedText)
        XCTAssertEqual(store.selectedSourceFile?.sha256, updatedSHA)
        XCTAssertEqual(store.selectedSourceFile?.sizeBytes, Int64(updatedText.utf8.count))
        XCTAssertFalse(store.sourceEditorActive)
        XCTAssertFalse(store.sourceEditorDirty)
    }

    func testTruncatedSourcePreviewCannotEnterEditMode() async throws {
        let truncated = DerbySourceFileView(
            path: WorkTestFixture.sourcePath,
            mediaType: "text/plain; charset=utf-8",
            sizeBytes: Int64(WorkTestFixture.sourceText.utf8.count),
            sha256: WorkTestFixture.sourceSHA256,
            previewText: WorkTestFixture.sourceText,
            truncated: true,
            lineCount: 1
        )
        let spy = WorkTransportSpy(sourceFileByPath: [WorkTestFixture.sourcePath: truncated])
        let store = DerbyWorkStore(transport: spy)

        await store.selectProject(WorkTestFixture.projectID)
        await store.openSourceFile(path: WorkTestFixture.sourcePath)
        store.beginSourceEdit()
        store.updateEditorText("must not apply")
        await store.saveSourceEdit()

        XCTAssertFalse(store.sourceEditorActive)
        XCTAssertFalse(store.sourceEditorDirty)
        XCTAssertEqual(spy.patchProjectSourceFileCount, 0)
    }

    func testSourceSearchUsesSelectedDirectoryAndPublishesBoundedResult() async throws {
        let match = DerbySearchMatchView(path: WorkTestFixture.sourcePath, line: 3, column: 5, text: "needle")
        let result = DerbySearchResultView(matches: [match], timedOut: false, limitHit: false)
        let spy = WorkTransportSpy(searchProjectSourceResult: .success(result))
        let store = DerbyWorkStore(transport: spy)

        await store.selectProject(WorkTestFixture.projectID)
        await store.loadSourceEntries(path: "src")
        await store.searchSource(query: "needle", mode: .literal)

        XCTAssertEqual(store.sourceSearchResult, result)
        XCTAssertEqual(spy.searchProjectSourceCount, 1)
        XCTAssertEqual(spy.lastSearchRequest, DerbySearchSourceRequestBody(mode: .literal, query: "needle", path: "src"))
    }

    func testApproveNeverExecutesAndExplicitExecuteIsSeparate() async throws {
        let requested = WorkTestFixture.requestedApproval
        let approved = WorkTestFixture.approvedApproval
        let executed = WorkTestFixture.executedApproval
        let execution = DerbyApprovalExecutionResultView(approval: executed, sourceEditResult: WorkTestFixture.patchResult, gitCommitSHA: nil, stagedPaths: nil, unstagedPaths: nil)

        let spy = WorkTransportSpy(
            listApprovalsResult: .success(listView(items: [requested])),
            defaultGetApprovalResult: .success(approved),
            approveApprovalResult: .success(approved),
            executeApprovalResult: .success(execution)
        )
        let store = DerbyWorkStore(transport: spy)

        await store.requestApproval(WorkTestFixture.sourceApprovalRequest)
        store.markApprovalReviewed(WorkTestFixture.approvalID)
        await store.approve(WorkTestFixture.approvalID)

        XCTAssertEqual(store.approvals.first?.state, .approved)
        XCTAssertEqual(spy.executeApprovalCount, 0)

        await store.execute(WorkTestFixture.approvalID)

        XCTAssertEqual(store.approvals.first?.state, .executed)
        XCTAssertEqual(spy.executeApprovalCount, 1)
    }

    func testApprovalWithoutExactLocalReviewCannotMutate() async throws {
        let spy = WorkTransportSpy(listApprovalsResult: .success(listView(items: [WorkTestFixture.requestedApproval])))
        let store = DerbyWorkStore(transport: spy)

        await store.loadApprovals()
        store.markApprovalReviewed(WorkTestFixture.approvalID)
        await store.approve(WorkTestFixture.approvalID)

        XCTAssertFalse(store.isApprovalReviewed(WorkTestFixture.approvalID))
        XCTAssertEqual(spy.approveApprovalCount, 0)
        XCTAssertEqual(store.phase, .failed("approval_review_required"))
    }

    func testExecuteRefreshesStateAndRefusesNonApprovedApprovalWithoutMutation() async throws {
        let spy = WorkTransportSpy(
            listApprovalsResult: .success(listView(items: [WorkTestFixture.requestedApproval])),
            defaultGetApprovalResult: .success(WorkTestFixture.requestedApproval)
        )
        let store = DerbyWorkStore(transport: spy)

        await store.requestApproval(WorkTestFixture.sourceApprovalRequest)
        await store.execute(WorkTestFixture.approvalID)

        XCTAssertEqual(spy.executeApprovalCount, 0)
        XCTAssertEqual(store.phase, .failed("approval_review_required"))

        store.markApprovalReviewed(WorkTestFixture.approvalID)
        await store.execute(WorkTestFixture.approvalID)

        XCTAssertEqual(spy.executeApprovalCount, 0)
        XCTAssertEqual(store.phase, .failed(DerbyAPIErrorCode.stateConflict.rawValue))
        XCTAssertEqual(store.approvals.first?.state, .requested)
    }

    func testApprovalFailureStillSurfacesErrorWhenAuthoritativeRefreshFails() async throws {
        let original = DerbyTransportError.api(status: 409, code: .stateConflict, requestID: "req_stage12", details: nil)
        let spy = WorkTransportSpy(
            listApprovalsResult: .success(listView(items: [WorkTestFixture.requestedApproval])),
            defaultGetApprovalResult: .failure(DerbyTransportError.network),
            approveApprovalResult: .failure(original)
        )
        let store = DerbyWorkStore(transport: spy)

        await store.requestApproval(WorkTestFixture.sourceApprovalRequest)
        store.markApprovalReviewed(WorkTestFixture.approvalID)
        await store.approve(WorkTestFixture.approvalID)

        XCTAssertEqual(store.phase, .failed(DerbyAPIErrorCode.stateConflict.rawValue))
        XCTAssertFalse(store.approvalMutationInFlight)
        XCTAssertEqual(store.approvals.first?.state, .requested)
    }

    func testApprovalFailureStatesRefreshAuthoritativeState() async throws {
        let requested = WorkTestFixture.requestedApproval
        let scenarios: [(code: DerbyAPIErrorCode, status: Int, expectedState: DerbyApprovalState)] = [
            (.approvalExpired, 410, .expired),
            (.approvalStale, 422, .invalidated),
            (.approvalConsumed, 422, .executed),
            (.stateConflict, 409, .requested),
        ]

        for scenario in scenarios {
            let refreshed = WorkTestFixture.approval(
                state: scenario.expectedState,
                invalidationReason: scenario.expectedState == .invalidated ? .activationEpochMismatch : nil,
                id: WorkTestFixture.approvalID
            )

            let spy = WorkTransportSpy(
                listApprovalsResult: .success(listView(items: [requested])),
                getApprovalResultByID: [WorkTestFixture.approvalID: .success(refreshed)],
                executeApprovalResult: .failure(DerbyTransportError.api(status: scenario.status, code: scenario.code, requestID: "req_\(scenario.code)", details: nil))
            )
            let store = DerbyWorkStore(transport: spy)

            await store.requestApproval(WorkTestFixture.sourceApprovalRequest)
            store.markApprovalReviewed(WorkTestFixture.approvalID)
            await store.execute(WorkTestFixture.approvalID)

            XCTAssertEqual(store.phase, .failed(scenario.code.rawValue))
            XCTAssertEqual(store.approvals.first { $0.id == WorkTestFixture.approvalID }?.state, scenario.expectedState)
        }
    }

    func testProjectSelectionLoadsReadOnlyWorkProjection() async throws {
        let store = DerbyWorkStore(transport: WorkTransportSpy())

        await store.selectProject(WorkTestFixture.projectID)

        XCTAssertEqual(store.selectedProject, WorkTestFixture.project)
        XCTAssertEqual(store.selectedProjectStatus, WorkTestFixture.projectStatus)
        XCTAssertNil(store.sourceEntriesPath)
        XCTAssertNotNil(store.gitStatus)
        XCTAssertNotNil(store.gitBranches)
        XCTAssertEqual(store.phase, .loaded)

        let taskData = try jsonValue(from: ["id": "task_01hstage1demo0001", "title": "Optional priority", "state": "open", "created_at": WorkTestFixture.now, "updated_at": WorkTestFixture.now]).encoded()
        let task = try JSONDecoder().decode(DerbyTaskView.self, from: taskData)
        XCTAssertNil(task.priority)
    }

    func testConfinedSourceRequestsRejectUnsafePathsAndOversizedText() throws {
        XCTAssertThrowsError(try DerbyPatchSourceFileRequestBody(
            path: "../outside.txt",
            originalSHA256: WorkTestFixture.sourceSHA256,
            newText: "safe"
        ).validate())
        XCTAssertThrowsError(try DerbySearchSourceRequestBody(
            mode: .literal,
            query: "needle",
            path: "src/../outside"
        ).validate())
        XCTAssertThrowsError(try DerbyPatchSourceFileRequestBody(
            path: WorkTestFixture.sourcePath,
            originalSHA256: WorkTestFixture.sourceSHA256,
            newText: String(repeating: "x", count: 1_048_577)
        ).validate())
    }

    func testGeneratedUISchemaLimitsAndFixtures() throws {
        XCTAssertNoThrow(try generatedUI(fromFixture: "ui-blocks/valid/complete-tree.json"))

        XCTAssertThrowsError(try generatedUI(fromFixture: "ui-blocks/invalid/depth-nine.json"))
        XCTAssertThrowsError(try generatedUI(fromFixture: "ui-blocks/invalid/oversized-action-request.json"))
        XCTAssertThrowsError(try generatedUI(fromFixture: "ui-blocks/invalid/credential-path-action-request.json"))
        XCTAssertThrowsError(try generatedUI(fromFixture: "ui-blocks/invalid/url-media.json"))

        let maxText = String(repeating: "x", count: 8192)
        XCTAssertNoThrow(try generatedUITextNode(text: maxText))

        let overLongText = String(repeating: "x", count: 8193)
        XCTAssertThrowsError(try generatedUITextNode(text: overLongText))

        let oversizedUTF8Text = String(repeating: "é", count: 4097)
        XCTAssertGreaterThan(oversizedUTF8Text.utf8.count, 8_192)
        XCTAssertThrowsError(try generatedUITextNode(text: oversizedUTF8Text))

        let largeDepthValidUI = try oversizedSerializedValidDepthUI()
        let oversizedSerialized = try largeDepthValidUI.encoded()
        XCTAssertGreaterThan(oversizedSerialized.count, 65_536)
        XCTAssertThrowsError(try DerbyGeneratedUI(value: largeDepthValidUI))
    }

    func testGeneratedActionContextMustBindToEnclosingJobAndMessage() throws {
        let ui = try generatedUI(fromFixture: "ui-blocks/valid/complete-tree.json")

        XCTAssertTrue(ui.containsActionRequest)
        XCTAssertTrue(ui.actionContextsAreBound(toJobID: WorkTestFixture.jobID, messageID: WorkTestFixture.messageID))
        XCTAssertFalse(ui.actionContextsAreBound(toJobID: "job_bbbbbbbbbbbbbbbb", messageID: WorkTestFixture.messageID))
        XCTAssertFalse(ui.actionContextsAreBound(toJobID: WorkTestFixture.jobID, messageID: "msg_bbbbbbbbbbbbbbbb"))
    }

    func testGeneratedActionIsPureAndNeedsExplicitRequestGesture() async throws {
        let transport = WorkTransportSpy(createApprovalRequestResult: .success(WorkTestFixture.generatedUIRequestedApproval))
        let store = DerbyWorkStore(transport: transport)

        let ui = try generatedUI(fromFixture: "ui-blocks/valid/complete-tree.json")
        let actionRequest = try XCTUnwrap(findActionRequest(in: ui.root))
        let approvalInput = try actionRequest.asApprovalRequestInput()

        XCTAssertEqual(transport.createApprovalRequestCount, 0)

        guard case let .gitCommit(_, _, _, context) = approvalInput else {
            XCTFail("Expected git_commit action request")
            return
        }
        guard case let .generatedUI(jobID, messageID) = context else {
            XCTFail("Expected generated-ui context")
            return
        }
        XCTAssertEqual(jobID, WorkTestFixture.jobID)
        XCTAssertEqual(messageID, WorkTestFixture.messageID)

        await store.requestApproval(approvalInput)
        await store.requestApproval(approvalInput)
        XCTAssertEqual(transport.createApprovalRequestCount, 1)
        XCTAssertTrue(store.hasActiveApprovalRequest(approvalInput))
        let review = try XCTUnwrap(store.approvalReviews[WorkTestFixture.approvalID])
        XCTAssertTrue(review.summary.contains("project_id=\(WorkTestFixture.projectID)"))
        XCTAssertTrue(review.summary.contains("request_source=generated_ui"))
        XCTAssertTrue(review.summary.contains("job_id=\(WorkTestFixture.jobID)"))
        XCTAssertTrue(review.summary.contains("message_id=\(WorkTestFixture.messageID)"))
    }

    func testHistoricalGeneratedUIIsMarkedInert() throws {
        let transport = WorkTransportSpy()
        let ui = try generatedUI(fromFixture: "ui-blocks/valid/complete-tree.json")

        let item = DerbyTranscriptItem(
            id: "msg_01hstage1history0001",
            conversationID: "conv_01hstage1demo0001",
            jobID: WorkTestFixture.jobID,
            role: .assistant,
            createdAt: WorkTestFixture.now,
            generatedUI: ui,
            generatedUIIsHistorical: true
        )

        XCTAssertTrue(item.generatedUIIsHistorical)
        XCTAssertEqual(transport.createApprovalRequestCount, 0)
    }
}
