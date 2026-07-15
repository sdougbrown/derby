import Combine
import Foundation

private struct UnavailableWorkTransport: DerbyWorkTransport {
    func listProjects(pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyProjectView> {
        throw DerbyTransportError.invalidEndpoint
    }

    func getProject(projectID: String) async throws -> DerbyProjectView {
        throw DerbyTransportError.invalidEndpoint
    }

    func getProjectStatus(projectID: String) async throws -> DerbyProjectStatusView {
        throw DerbyTransportError.invalidEndpoint
    }

    func listProjectLedgerEntries(projectID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyLedgerEntryRefView> {
        throw DerbyTransportError.invalidEndpoint
    }

    func getProjectLedgerEntry(projectID: String, entryDate: String) async throws -> DerbyLedgerEntryView {
        throw DerbyTransportError.invalidEndpoint
    }

    func listProjectTasks(projectID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyTaskView> {
        throw DerbyTransportError.invalidEndpoint
    }

    func listProjectSourceEntries(projectID: String, path: String?, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbySourceEntryView> {
        throw DerbyTransportError.invalidEndpoint
    }

    func getProjectSourceFile(projectID: String, path: String) async throws -> DerbySourceFileView {
        throw DerbyTransportError.invalidEndpoint
    }

    func patchProjectSourceFile(projectID: String, request: DerbyPatchSourceFileRequestBody, idempotencyKey: String?) async throws -> DerbySourceEditResultView {
        throw DerbyTransportError.invalidEndpoint
    }

    func searchProjectSource(projectID: String, request: DerbySearchSourceRequestBody) async throws -> DerbySearchResultView {
        throw DerbyTransportError.invalidEndpoint
    }

    func getProjectGitStatus(projectID: String) async throws -> DerbyGitStatusView {
        throw DerbyTransportError.invalidEndpoint
    }

    func getProjectGitDiff(projectID: String, scope: DerbyGitDiffScope, path: String?) async throws -> DerbyGitDiffView {
        throw DerbyTransportError.invalidEndpoint
    }

    func listProjectGitBranches(projectID: String) async throws -> DerbyGitBranchListView {
        throw DerbyTransportError.invalidEndpoint
    }

    func listProjectGitLog(projectID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyGitLogEntryView> {
        throw DerbyTransportError.invalidEndpoint
    }

    func listApprovals(pageSize: Int?, pageToken: String?, state: DerbyApprovalState?) async throws -> DerbyListView<DerbyApprovalView> {
        throw DerbyTransportError.invalidEndpoint
    }

    func createApprovalRequest(request: DerbyApprovalRequestInput, idempotencyKey: String?) async throws -> DerbyApprovalView {
        throw DerbyTransportError.invalidEndpoint
    }

    func getApproval(approvalID: String) async throws -> DerbyApprovalView {
        throw DerbyTransportError.invalidEndpoint
    }

    func approveApproval(approvalID: String, idempotencyKey: String?) async throws -> DerbyApprovalView {
        throw DerbyTransportError.invalidEndpoint
    }

    func rejectApproval(approvalID: String, idempotencyKey: String?) async throws -> DerbyApprovalView {
        throw DerbyTransportError.invalidEndpoint
    }

    func executeApproval(approvalID: String, request: DerbyExecuteApprovalRequestBody, idempotencyKey: String?) async throws -> DerbyApprovalExecutionResultView {
        throw DerbyTransportError.invalidEndpoint
    }
}

@MainActor
public final class DerbyWorkStore: ObservableObject {
    public enum Phase: Equatable {
        case idle
        case loading
        case loaded
        case failed(String)
    }

    public struct ApprovalReview: Equatable, Sendable {
        public let approvalID: String
        public let request: DerbyApprovalRequestInput
        public let executeNonce: String
        public let summary: String
        public let createdAt: String
    }

    @Published public private(set) var phase: Phase = .idle
    @Published public private(set) var error: String?

    @Published public private(set) var projects: [DerbyProjectView] = []
    @Published public private(set) var selectedProjectID: String?
    @Published public private(set) var selectedProject: DerbyProjectView?
    @Published public private(set) var selectedProjectStatus: DerbyProjectStatusView?

    @Published public private(set) var ledgerEntries: [DerbyLedgerEntryRefView] = []
    @Published public private(set) var selectedLedgerEntryDate: String?
    @Published public private(set) var selectedLedgerEntry: DerbyLedgerEntryView?

    @Published public private(set) var tasks: [DerbyTaskView] = []

    @Published public private(set) var sourceEntries: [DerbySourceEntryView] = []
    @Published public private(set) var sourceEntriesPath: String?
    @Published public private(set) var sourceSearchResult: DerbySearchResultView?
    @Published public private(set) var selectedSourcePath: String?
    @Published public private(set) var selectedSourceFile: DerbySourceFileView?
    @Published public private(set) var sourceEditorText: String = ""
    @Published public private(set) var sourceEditorDirty: Bool = false
    @Published public private(set) var sourceEditorActive: Bool = false
    @Published public private(set) var sourceSaveInFlight: Bool = false

    @Published public private(set) var gitStatus: DerbyGitStatusView?
    @Published public private(set) var gitDiff: DerbyGitDiffView?
    @Published public private(set) var gitBranches: [DerbyGitBranchView] = []
    @Published public private(set) var gitLog: [DerbyGitLogEntryView] = []

    @Published public private(set) var approvals: [DerbyApprovalView] = []
    @Published public private(set) var approvalReviews: [String: ApprovalReview] = [:]
    @Published public private(set) var reviewedApprovalIDs: Set<String> = []
    @Published public private(set) var approvalMutationInFlight: Bool = false

    private let transport: DerbyWorkTransport
    private let idGenerator: () -> String

    private var projectsGeneration = 0
    private var selectionGeneration = 0
    private var sourceEntriesGeneration = 0
    private var sourceSearchGeneration = 0
    private var sourceFileGeneration = 0
    private var sourceSaveGeneration = 0
    private var sourceSaveInFlightGeneration: Int?
    private var gitGeneration = 0
    private var approvalsGeneration = 0
    private var editorOriginSHA = ""
    private var editorOriginalText = ""
    private var approvalReviewOrder: [String] = []

    private static let maximumRetainedApprovalReviews = 20

    public convenience init() {
        self.init(transport: UnavailableWorkTransport())
    }

    public convenience init(endpoint: DerbyEndpoint, tokenStore: DerbyTokenStore = KeychainDerbyTokenStore()) throws {
        let client = try DerbyAPIClient(endpoint: endpoint, tokenStore: tokenStore)
        self.init(transport: client)
    }

    public init(transport: DerbyWorkTransport, idGenerator: @escaping () -> String = { UUID().uuidString.lowercased().replacingOccurrences(of: "-", with: "") }) {
        self.transport = transport
        self.idGenerator = idGenerator
    }

    public func reloadProjects() async {
        guard allowSourceNavigation() else { return }
        projectsGeneration += 1
        let generation = projectsGeneration
        phase = .loading
        error = nil

        do {
            let items = try await fetchAllPages(generation: generation, isFresh: { generation == self.projectsGeneration }) { pageSize, pageToken in
                try await self.transport.listProjects(pageSize: pageSize, pageToken: pageToken)
            }
            guard generation == self.projectsGeneration else { return }
            projects = items
            if let currentSelection = selectedProjectID, !projects.contains(where: { $0.id == currentSelection }) {
                selectionGeneration += 1
                selectedProjectID = nil
                clearSelectedProjectState()
            }
            phase = .loaded
            if selectedProjectID == nil {
                selectedProject = nil
                selectedProjectStatus = nil
            }
        } catch {
            guard generation == projectsGeneration else { return }
            phase = .failed(Self.describe(error))
            self.error = Self.describe(error)
        }
    }

    public func selectProject(_ projectID: String?) async {
        guard allowSourceNavigation() else { return }
        selectionGeneration += 1
        let generation = selectionGeneration
        selectedProjectID = projectID
        clearSelectedProjectState()
        if selectedProjectID == nil {
            phase = .idle
            return
        }
        guard generation == selectionGeneration else { return }
        await reloadSelectedProject()
    }

    public func reloadSelectedProject() async {
        guard allowSourceNavigation() else { return }
        guard let projectID = selectedProjectID else {
            selectedProject = nil
            selectedProjectStatus = nil
            phase = .idle
            return
        }
        let generation = selectionGeneration
        phase = .loading
        error = nil

        do {
            let project = try await transport.getProject(projectID: projectID)
            guard generation == selectionGeneration, selectedProjectID == projectID else { return }
            guard project.id == projectID else { throw DerbyTransportError.malformedResponse }

            let status = try await transport.getProjectStatus(projectID: projectID)
            guard generation == selectionGeneration, selectedProjectID == projectID else { return }
            guard status.projectID == projectID else { throw DerbyTransportError.malformedResponse }

            let entries = try await fetchAllPages(generation: generation, isFresh: { generation == self.selectionGeneration && self.selectedProjectID == projectID }) { pageSize, pageToken in
                try await self.transport.listProjectLedgerEntries(projectID: projectID, pageSize: pageSize, pageToken: pageToken)
            }
            guard generation == selectionGeneration, selectedProjectID == projectID else { return }

            let latestLedgerEntry: DerbyLedgerEntryView?
            if let firstEntry = entries.first {
                let entry = try await transport.getProjectLedgerEntry(projectID: projectID, entryDate: firstEntry.date)
                guard generation == selectionGeneration, selectedProjectID == projectID else { return }
                guard entry.projectID == projectID, entry.date == firstEntry.date else { throw DerbyTransportError.malformedResponse }
                latestLedgerEntry = entry
            } else {
                latestLedgerEntry = nil
            }

            let taskRefs = try await fetchAllPages(generation: generation, isFresh: { generation == self.selectionGeneration && self.selectedProjectID == projectID }) { pageSize, pageToken in
                try await self.transport.listProjectTasks(projectID: projectID, pageSize: pageSize, pageToken: pageToken)
            }
            guard generation == selectionGeneration, selectedProjectID == projectID else { return }
            let sources = try await fetchAllPages(generation: generation, isFresh: { generation == self.selectionGeneration && self.selectedProjectID == projectID }) { pageSize, pageToken in
                try await self.transport.listProjectSourceEntries(projectID: projectID, path: nil, pageSize: pageSize, pageToken: pageToken)
            }
            guard generation == selectionGeneration, selectedProjectID == projectID else { return }
            let statusView = try await transport.getProjectGitStatus(projectID: projectID)
            guard generation == selectionGeneration, selectedProjectID == projectID else { return }
            let branches = try await transport.listProjectGitBranches(projectID: projectID)
            guard generation == selectionGeneration, selectedProjectID == projectID else { return }
            let log = try await fetchAllPages(generation: generation, isFresh: { generation == self.selectionGeneration && self.selectedProjectID == projectID }) { pageSize, pageToken in
                try await self.transport.listProjectGitLog(projectID: projectID, pageSize: pageSize, pageToken: pageToken)
            }
            guard generation == selectionGeneration, selectedProjectID == projectID else { return }

            selectedProject = project
            selectedProjectStatus = status
            ledgerEntries = entries
            selectedLedgerEntryDate = latestLedgerEntry?.date
            selectedLedgerEntry = latestLedgerEntry
            tasks = taskRefs
            sourceEntries = sources
            sourceEntriesPath = nil
            sourceSearchGeneration += 1
            sourceSearchResult = nil
            gitStatus = statusView
            gitBranches = branches.items.sorted { lhs, rhs in lhs.name < rhs.name }
            gitLog = log

            sourceEditorText = ""
            editorOriginalText = ""
            editorOriginSHA = ""
            sourceEditorDirty = false
            sourceEditorActive = false
            sourceSaveInFlight = false
            selectedSourcePath = nil
            selectedSourceFile = nil

            phase = .loaded
        } catch {
            guard generation == selectionGeneration, selectedProjectID == projectID else { return }
            let message = Self.describe(error)
            phase = .failed(message)
            self.error = message
        }
    }

    public func loadLedgerEntry(date: String) async {
        guard let projectID = selectedProjectID else {
            error = "No project selected."
            return
        }
        let generation = selectionGeneration

        phase = .loading
        error = nil

        do {
            let entry = try await transport.getProjectLedgerEntry(projectID: projectID, entryDate: date)
            guard generation == selectionGeneration,
                  selectedProjectID == projectID else { return }
            guard entry.projectID == projectID, entry.date == date else {
                throw DerbyTransportError.malformedResponse
            }
            selectedLedgerEntryDate = date
            selectedLedgerEntry = entry
            phase = .loaded
        } catch {
            guard generation == selectionGeneration, selectedProjectID == projectID else { return }
            let message = Self.describe(error)
            phase = .failed(message)
            self.error = message
        }
    }

    public func loadLatestLedgerEntry() async {
        guard let firstEntry = ledgerEntries.first else {
            selectedLedgerEntry = nil
            selectedLedgerEntryDate = nil
            return
        }
        await loadLedgerEntry(date: firstEntry.date)
    }

    public func loadSourceEntries(path: String) async {
        guard allowSourceNavigation() else { return }
        guard let projectID = selectedProjectID else {
            error = "No project selected."
            return
        }
        let normalizedPath = normalizePath(path)
        let generation = sourceEntriesGeneration + 1
        sourceEntriesGeneration = generation
        let selectionSnapshot = selectionGeneration

        phase = .loading
        error = nil

        do {
            let entries = try await fetchAllPages(generation: generation, isFresh: { generation == self.sourceEntriesGeneration }) { pageSize, pageToken in
                try await self.transport.listProjectSourceEntries(
                    projectID: projectID,
                    path: normalizedPath,
                    pageSize: pageSize,
                    pageToken: pageToken
                )
            }
            guard generation == sourceEntriesGeneration,
                  selectionSnapshot == selectionGeneration else { return }
            sourceEntries = entries
            sourceEntriesPath = normalizedPath
            sourceSearchGeneration += 1
            sourceSearchResult = nil
            selectedSourcePath = nil
            selectedSourceFile = nil
            sourceEditorText = ""
            editorOriginalText = ""
            editorOriginSHA = ""
            sourceEditorDirty = false
            sourceEditorActive = false
            phase = .loaded
        } catch {
            guard generation == sourceEntriesGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            let message = Self.describe(error)
            phase = .failed(message)
            self.error = message
        }
    }

    public func searchSource(query: String, mode: DerbySourceSearchMode = .literal) async {
        guard let projectID = selectedProjectID else {
            error = "No project selected."
            return
        }
        let generation = sourceSearchGeneration + 1
        sourceSearchGeneration = generation
        let selectionSnapshot = selectionGeneration
        let request = DerbySearchSourceRequestBody(mode: mode, query: query, path: sourceEntriesPath)

        phase = .loading
        error = nil

        do {
            try request.validate()
            let result = try await transport.searchProjectSource(projectID: projectID, request: request)
            guard generation == sourceSearchGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            sourceSearchResult = result
            phase = .loaded
        } catch {
            guard generation == sourceSearchGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            let message = Self.describe(error)
            phase = .failed(message)
            self.error = message
        }
    }

    public func clearSourceSearch() {
        sourceSearchGeneration += 1
        sourceSearchResult = nil
    }

    public func openSourceFile(path: String) async {
        guard allowSourceNavigation() else { return }
        guard let projectID = selectedProjectID else {
            error = "No project selected."
            return
        }
        let generation = sourceFileGeneration + 1
        sourceFileGeneration = generation
        let selectionSnapshot = selectionGeneration

        phase = .loading
        error = nil

        do {
            let file = try await transport.getProjectSourceFile(projectID: projectID, path: path)
            guard generation == sourceFileGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            guard file.path == path else { throw DerbyTransportError.malformedResponse }
            selectedSourceFile = file
            selectedSourcePath = file.path
            sourceEditorText = file.previewText
            editorOriginalText = file.previewText
            editorOriginSHA = file.sha256
            sourceEditorActive = false
            sourceEditorDirty = false
            phase = .loaded
        } catch {
            guard generation == sourceFileGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            let message = Self.describe(error)
            phase = .failed(message)
            self.error = message
        }
    }

    public func beginSourceEdit() {
        guard let file = selectedSourceFile, !file.truncated, !sourceSaveInFlight else { return }
        sourceEditorActive = true
        sourceEditorText = file.previewText
        editorOriginalText = file.previewText
        editorOriginSHA = file.sha256
        sourceEditorDirty = false
    }

    public func updateEditorText(_ text: String) {
        guard sourceEditorActive, !sourceSaveInFlight else { return }
        sourceEditorText = text
        sourceEditorDirty = text != editorOriginalText
    }

    public func discardSourceEdit() {
        guard !sourceSaveInFlight, let file = selectedSourceFile else { return }
        sourceEditorText = file.previewText
        editorOriginalText = file.previewText
        editorOriginSHA = file.sha256
        sourceEditorDirty = false
        sourceEditorActive = false
        error = nil
        phase = .loaded
    }

    public func saveSourceEdit() async {
        guard let projectID = selectedProjectID,
              sourceEditorActive,
              !sourceSaveInFlight,
              let sourceFile = selectedSourceFile,
              !sourceFile.truncated,
              let path = selectedSourcePath,
              sourceFile.path == path,
              !editorOriginSHA.isEmpty else { return }

        let submittedText = sourceEditorText
        guard submittedText.utf8.count <= 1_048_576 else {
            let message = "request_too_large"
            phase = .failed(message)
            error = message
            return
        }
        guard !submittedText.contains("\u{0000}") else {
            let message = "invalid request"
            phase = .failed(message)
            error = message
            return
        }

        let generation = sourceSaveGeneration + 1
        sourceSaveGeneration = generation
        let selectionSnapshot = selectionGeneration
        sourceSaveInFlight = true
        sourceSaveInFlightGeneration = generation
        phase = .loading
        error = nil
        defer {
            if sourceSaveInFlightGeneration == generation {
                sourceSaveInFlightGeneration = nil
                sourceSaveInFlight = false
            }
        }

        let request = DerbyPatchSourceFileRequestBody(path: path, originalSHA256: editorOriginSHA, newText: submittedText)

        do {
            let result = try await transport.patchProjectSourceFile(
                projectID: projectID,
                request: request,
                idempotencyKey: nextIdempotencyKey(prefix: "save_source")
            )
            guard generation == sourceSaveGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            guard result.path == path,
                  result.sizeBytes == Int64(submittedText.utf8.count) else {
                throw DerbyTransportError.malformedResponse
            }

            let lineCount = submittedText.isEmpty ? 0 : submittedText.reduce(into: Int64(1)) { count, character in
                if character == "\n" { count += 1 }
            }
            selectedSourceFile = DerbySourceFileView(
                path: path,
                mediaType: sourceFile.mediaType,
                sizeBytes: result.sizeBytes,
                sha256: result.sha256,
                previewText: submittedText,
                truncated: false,
                lineCount: lineCount
            )
            sourceEditorText = submittedText
            editorOriginSHA = result.sha256
            editorOriginalText = submittedText
            sourceEditorDirty = false
            sourceEditorActive = false
            await refreshGitProjectionAfterMutation(projectID: projectID)
            phase = .loaded
        } catch {
            guard generation == sourceSaveGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            let message = Self.describe(error)
            phase = .failed(message)
            self.error = message
        }
    }

    public func loadGitDiff(scope: DerbyGitDiffScope, path: String? = nil) async {
        guard let projectID = selectedProjectID else {
            error = "No project selected."
            return
        }
        let requestedPath = path
        let generation = gitGeneration + 1
        gitGeneration = generation
        let selectionSnapshot = selectionGeneration

        phase = .loading
        error = nil

        do {
            let diff = try await transport.getProjectGitDiff(projectID: projectID, scope: scope, path: requestedPath)
            guard generation == gitGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            guard diff.scope == scope, diff.path == requestedPath else {
                throw DerbyTransportError.malformedResponse
            }
            gitDiff = diff
            phase = .loaded
        } catch {
            guard generation == gitGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            let message = Self.describe(error)
            phase = .failed(message)
            self.error = message
        }
    }

    public func loadApprovals() async {
        guard !approvalMutationInFlight else { return }
        let generation = approvalsGeneration + 1
        approvalsGeneration = generation
        phase = .loading
        error = nil

        do {
            let items = try await fetchAllPages(generation: generation, isFresh: { generation == self.approvalsGeneration }) { pageSize, pageToken in
                try await self.transport.listApprovals(pageSize: pageSize, pageToken: pageToken, state: nil)
            }
            guard generation == approvalsGeneration else { return }
            approvals = items
            let validReviewIDs = Set(items.compactMap { approval -> String? in
                guard let review = approvalReviews[approval.id],
                      Self.approval(approval, matches: review.request) else { return nil }
                return approval.id
            })
            approvalReviewOrder.removeAll { !validReviewIDs.contains($0) }
            approvalReviews = approvalReviews.filter { validReviewIDs.contains($0.key) }
            reviewedApprovalIDs.formIntersection(validReviewIDs)
            phase = .loaded
        } catch {
            guard generation == approvalsGeneration else { return }
            phase = .failed(Self.describe(error))
            self.error = Self.describe(error)
        }
    }

    public func requestApproval(_ request: DerbyApprovalRequestInput) async {
        guard !hasActiveApprovalRequest(request), beginApprovalMutation() else { return }
        defer { approvalMutationInFlight = false }
        let generation = approvalsGeneration

        do {
            try request.validate()
            let approval = try await transport.createApprovalRequest(
                request: request,
                idempotencyKey: nextIdempotencyKey(prefix: "approval_request")
            )
            guard generation == approvalsGeneration else { return }
            guard approval.state == .requested,
                  Self.approval(approval, matches: request) else {
                throw DerbyTransportError.malformedResponse
            }
            upsertApproval(approval)
            retainApprovalReview(ApprovalReview(
                approvalID: approval.id,
                request: request,
                executeNonce: approval.executeNonce,
                summary: Self.describeApprovalRequest(request),
                createdAt: approval.createdAt
            ))
            phase = .loaded
        } catch {
            guard generation == approvalsGeneration else { return }
            let message = Self.describe(error)
            phase = .failed(message)
            self.error = message
        }
    }

    public func hasActiveApprovalRequest(_ request: DerbyApprovalRequestInput) -> Bool {
        approvalReviews.values.contains { review in
            guard review.request == request,
                  let approval = approvals.first(where: { $0.id == review.approvalID }) else { return false }
            return approval.state == .requested || approval.state == .approved
        }
    }

    public func markApprovalReviewed(_ approvalID: String) {
        guard let review = approvalReviews[approvalID],
              let approval = approvals.first(where: { $0.id == approvalID }),
              Self.approval(approval, matches: review.request) else {
            reviewedApprovalIDs.remove(approvalID)
            return
        }
        reviewedApprovalIDs.insert(approvalID)
    }

    public func isApprovalReviewed(_ approvalID: String) -> Bool {
        reviewedApprovalIDs.contains(approvalID)
            && exactApprovalReview(approvalID) != nil
    }

    public func approve(_ approvalID: String) async {
        guard let review = requireExactReviewedApproval(approvalID), beginApprovalMutation() else { return }
        defer { approvalMutationInFlight = false }
        let generation = approvalsGeneration

        do {
            let approval = try await transport.approveApproval(
                approvalID: approvalID,
                idempotencyKey: nextIdempotencyKey(prefix: "approval_approve")
            )
            guard generation == approvalsGeneration else { return }
            guard approval.id == approvalID,
                  approval.state == .approved,
                  Self.approval(approval, matches: review.request) else {
                throw DerbyTransportError.malformedResponse
            }
            upsertApproval(approval)
            phase = .loaded
        } catch {
            guard generation == approvalsGeneration else { return }
            await refreshApproval(approvalID: approvalID, generation: generation)
            guard generation == approvalsGeneration else { return }
            phase = .failed(Self.describe(error))
            self.error = Self.describe(error)
        }
    }

    public func reject(_ approvalID: String) async {
        guard let review = requireExactReviewedApproval(approvalID), beginApprovalMutation() else { return }
        defer { approvalMutationInFlight = false }
        let generation = approvalsGeneration

        do {
            let approval = try await transport.rejectApproval(
                approvalID: approvalID,
                idempotencyKey: nextIdempotencyKey(prefix: "approval_reject")
            )
            guard generation == approvalsGeneration else { return }
            guard approval.id == approvalID,
                  approval.state == .rejected,
                  Self.approval(approval, matches: review.request) else {
                throw DerbyTransportError.malformedResponse
            }
            upsertApproval(approval)
            phase = .loaded
        } catch {
            guard generation == approvalsGeneration else { return }
            await refreshApproval(approvalID: approvalID, generation: generation)
            guard generation == approvalsGeneration else { return }
            phase = .failed(Self.describe(error))
            self.error = Self.describe(error)
        }
    }

    public func execute(_ approvalID: String) async {
        guard let review = requireExactReviewedApproval(approvalID), beginApprovalMutation() else { return }
        defer { approvalMutationInFlight = false }
        let generation = approvalsGeneration

        do {
            let loadedApproval = try await transport.getApproval(approvalID: approvalID)
            guard generation == approvalsGeneration else { return }
            guard loadedApproval.id == approvalID,
                  Self.approval(loadedApproval, matches: review.request) else {
                throw DerbyTransportError.malformedResponse
            }
            upsertApproval(loadedApproval)
            guard loadedApproval.state == .approved else {
                let message = Self.executionPreconditionCode(for: loadedApproval.state)
                phase = .failed(message)
                error = message
                return
            }

            let executeRequest = DerbyExecuteApprovalRequestBody(executeNonce: loadedApproval.executeNonce)
            let result = try await transport.executeApproval(
                approvalID: approvalID,
                request: executeRequest,
                idempotencyKey: nextIdempotencyKey(prefix: "approval_execute")
            )
            guard generation == approvalsGeneration else { return }
            guard result.hasOperationSpecificResult,
                  result.approval.id == approvalID,
                  result.approval.state == .executed,
                  result.approval.projectID == loadedApproval.projectID,
                  result.approval.operationKind == loadedApproval.operationKind,
                  Self.approval(result.approval, matches: review.request) else {
                throw DerbyTransportError.malformedResponse
            }
            upsertApproval(result.approval)

            if let sourceEditResult = result.sourceEditResult,
               selectedProjectID == loadedApproval.projectID,
               selectedSourcePath == sourceEditResult.path {
                let selectionSnapshot = selectionGeneration
                if let refreshed = try? await transport.getProjectSourceFile(projectID: loadedApproval.projectID, path: sourceEditResult.path),
                   generation == approvalsGeneration,
                   selectionSnapshot == selectionGeneration,
                   selectedProjectID == loadedApproval.projectID,
                   refreshed.path == sourceEditResult.path {
                    selectedSourceFile = refreshed
                    sourceEditorText = refreshed.previewText
                    editorOriginSHA = refreshed.sha256
                    editorOriginalText = refreshed.previewText
                    sourceEditorDirty = false
                    sourceEditorActive = false
                } else if selectionSnapshot == selectionGeneration,
                          selectedProjectID == loadedApproval.projectID,
                          selectedSourcePath == sourceEditResult.path {
                    selectedSourceFile = nil
                    selectedSourcePath = nil
                    sourceEditorText = ""
                    editorOriginSHA = ""
                    editorOriginalText = ""
                    sourceEditorDirty = false
                    sourceEditorActive = false
                }
            }
            await refreshGitProjectionAfterMutation(projectID: loadedApproval.projectID)
            guard generation == approvalsGeneration else { return }
            phase = .loaded
        } catch {
            guard generation == approvalsGeneration else { return }
            await refreshApproval(approvalID: approvalID, generation: generation)
            guard generation == approvalsGeneration else { return }
            let message = Self.describe(error)
            phase = .failed(message)
            self.error = message
        }
    }

    private func refreshGitProjectionAfterMutation(projectID: String) async {
        guard selectedProjectID == projectID else { return }
        let generation = gitGeneration + 1
        gitGeneration = generation
        let selectionSnapshot = selectionGeneration
        let previousDiff = gitDiff.map { (scope: $0.scope, path: $0.path) }

        do {
            let status = try await transport.getProjectGitStatus(projectID: projectID)
            guard generation == gitGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            let branches = try await transport.listProjectGitBranches(projectID: projectID)
            guard generation == gitGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            let log = try await fetchAllPages(generation: generation, isFresh: {
                generation == self.gitGeneration
                    && selectionSnapshot == self.selectionGeneration
                    && self.selectedProjectID == projectID
            }) { pageSize, pageToken in
                try await self.transport.listProjectGitLog(projectID: projectID, pageSize: pageSize, pageToken: pageToken)
            }
            guard generation == gitGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }

            let refreshedDiff: DerbyGitDiffView?
            if let previousDiff {
                let value = try await transport.getProjectGitDiff(projectID: projectID, scope: previousDiff.scope, path: previousDiff.path)
                guard generation == gitGeneration,
                      selectionSnapshot == selectionGeneration,
                      selectedProjectID == projectID,
                      value.scope == previousDiff.scope,
                      value.path == previousDiff.path else { return }
                refreshedDiff = value
            } else {
                refreshedDiff = nil
            }

            gitStatus = status
            gitBranches = branches.items.sorted { $0.name < $1.name }
            gitLog = log
            gitDiff = refreshedDiff
        } catch {
            guard generation == gitGeneration,
                  selectionSnapshot == selectionGeneration,
                  selectedProjectID == projectID else { return }
            gitStatus = nil
            gitBranches = []
            gitLog = []
            gitDiff = nil
            self.error = "Mutation completed, but the Git projection could not be refreshed."
        }
    }

    private func refreshApproval(approvalID: String, generation: Int) async {
        guard let approval = try? await transport.getApproval(approvalID: approvalID) else { return }
        guard generation == approvalsGeneration, approval.id == approvalID else { return }
        upsertApproval(approval)
    }

    private func clearSelectedProjectState() {
        selectedProject = nil
        selectedProjectStatus = nil
        ledgerEntries = []
        selectedLedgerEntry = nil
        selectedLedgerEntryDate = nil
        tasks = []
        sourceEntries = []
        sourceEntriesPath = nil
        sourceSearchResult = nil
        selectedSourceFile = nil
        selectedSourcePath = nil
        sourceEditorText = ""
        sourceEditorActive = false
        sourceEditorDirty = false
        sourceSaveGeneration += 1
        sourceSaveInFlightGeneration = nil
        sourceSaveInFlight = false
        editorOriginalText = ""
        editorOriginSHA = ""
        gitStatus = nil
        gitDiff = nil
        gitBranches = []
        gitLog = []
    }

    private func normalizePath(_ path: String) -> String? {
        path.isEmpty ? nil : path
    }

    private func allowSourceNavigation() -> Bool {
        guard !sourceEditorDirty, !sourceSaveInFlight else {
            let message = "unsaved_source_changes"
            phase = .failed(message)
            error = message
            return false
        }
        return true
    }

    private func exactApprovalReview(_ approvalID: String) -> ApprovalReview? {
        guard let review = approvalReviews[approvalID],
              let approval = approvals.first(where: { $0.id == approvalID }),
              Self.approval(approval, matches: review.request) else { return nil }
        return review
    }

    private func requireExactReviewedApproval(_ approvalID: String) -> ApprovalReview? {
        guard reviewedApprovalIDs.contains(approvalID),
              let review = exactApprovalReview(approvalID) else {
            let message = "approval_review_required"
            phase = .failed(message)
            error = message
            return nil
        }
        return review
    }

    private func beginApprovalMutation() -> Bool {
        guard !approvalMutationInFlight else {
            let message = "approval_operation_in_progress"
            phase = .failed(message)
            error = message
            return false
        }
        approvalsGeneration += 1
        approvalMutationInFlight = true
        phase = .loading
        error = nil
        return true
    }

    private func retainApprovalReview(_ review: ApprovalReview) {
        approvalReviewOrder.removeAll { $0 == review.approvalID }
        approvalReviewOrder.append(review.approvalID)
        approvalReviews[review.approvalID] = review
        reviewedApprovalIDs.remove(review.approvalID)
        while approvalReviewOrder.count > Self.maximumRetainedApprovalReviews {
            let removed = approvalReviewOrder.removeFirst()
            approvalReviews.removeValue(forKey: removed)
            reviewedApprovalIDs.remove(removed)
        }
    }

    private func upsertApproval(_ value: DerbyApprovalView) {
        if let review = approvalReviews[value.id],
           !Self.approval(value, matches: review.request) {
            approvalReviews.removeValue(forKey: value.id)
            approvalReviewOrder.removeAll { $0 == value.id }
            reviewedApprovalIDs.remove(value.id)
        }
        if let index = approvals.firstIndex(where: { $0.id == value.id }) {
            approvals[index] = value
        } else {
            approvals.append(value)
        }
        approvals.sort { lhs, rhs in lhs.createdAt > rhs.createdAt }
    }

    private func fetchAllPages<Item: Codable & Equatable & Sendable>(generation: Int, isFresh: @escaping () -> Bool, _ fetch: (Int?, String?) async throws -> DerbyListView<Item>) async throws -> [Item] {
        var items: [Item] = []
        var nextPageToken: String?
        var seenPageTokens: Set<String> = []

        for _ in 0..<10 {
            guard isFresh() else { throw WorkStoreLoadError.stale }
            let page = try await fetch(100, nextPageToken)
            guard isFresh() else { throw WorkStoreLoadError.stale }

            guard items.count + page.items.count <= 1_000 else {
                throw DerbyTransportError.responseTooLarge
            }
            items.append(contentsOf: page.items)

            guard let pageToken = page.page.nextPageToken else {
                return items
            }
            guard seenPageTokens.insert(pageToken).inserted else {
                throw DerbyTransportError.invalidRequest
            }
            nextPageToken = pageToken
        }

        throw DerbyTransportError.invalidRequest
    }

    private func nextIdempotencyKey(prefix: String) -> String {
        "idem_ios_work_\(prefix)_\(idGenerator())"
    }

    private static func approval(_ approval: DerbyApprovalView, matches request: DerbyApprovalRequestInput) -> Bool {
        switch request {
        case let .sourceEdit(projectID, _, originalSHA256, _, context):
            return approval.operationKind == .sourceEdit
                && approval.projectID == projectID
                && approval.expectedContentSHA256 == originalSHA256
                && approval.context == context
        case let .gitStage(projectID, _, expectedHeadSHA, context):
            return approval.operationKind == .gitStage
                && approval.projectID == projectID
                && approval.expectedHeadSHA == expectedHeadSHA
                && approval.context == context
        case let .gitUnstage(projectID, _, expectedHeadSHA, context):
            return approval.operationKind == .gitUnstage
                && approval.projectID == projectID
                && approval.expectedHeadSHA == expectedHeadSHA
                && approval.context == context
        case let .gitCommit(projectID, expectedHeadSHA, _, context):
            return approval.operationKind == .gitCommit
                && approval.projectID == projectID
                && approval.expectedHeadSHA == expectedHeadSHA
                && approval.context == context
        }
    }

    private static func executionPreconditionCode(for state: DerbyApprovalState) -> String {
        switch state {
        case .expired:
            return DerbyAPIErrorCode.approvalExpired.rawValue
        case .invalidated:
            return DerbyAPIErrorCode.approvalStale.rawValue
        case .executed:
            return DerbyAPIErrorCode.approvalConsumed.rawValue
        case .requested, .rejected, .approved:
            return DerbyAPIErrorCode.stateConflict.rawValue
        }
    }

    private static func describe(_ error: Error) -> String {
        if let transportError = error as? DerbyTransportError {
            return transportError.description
        }
        return "Request failed."
    }

    private static func describeApprovalRequest(_ request: DerbyApprovalRequestInput) -> String {
        switch request {
        case let .sourceEdit(projectID, path, originalSHA256, newText, context):
            return "operation=source_edit project_id=\(projectID) path=\(path) original_sha256=\(originalSHA256) new_text_bytes=\(newText.utf8.count) \(describeApprovalContext(context))"
        case let .gitStage(projectID, paths, expectedHeadSHA, context):
            return "operation=git_stage project_id=\(projectID) path_count=\(paths.count) expected_head_sha=\(expectedHeadSHA) \(describeApprovalContext(context))"
        case let .gitUnstage(projectID, paths, expectedHeadSHA, context):
            return "operation=git_unstage project_id=\(projectID) path_count=\(paths.count) expected_head_sha=\(expectedHeadSHA) \(describeApprovalContext(context))"
        case let .gitCommit(projectID, expectedHeadSHA, message, context):
            return "operation=git_commit project_id=\(projectID) expected_head_sha=\(expectedHeadSHA) message=\(message) \(describeApprovalContext(context))"
        }
    }

    private static func describeApprovalContext(_ context: DerbyApprovalContext) -> String {
        switch context {
        case .owner:
            return "context={request_source=owner}"
        case let .job(jobID, messageID):
            if let messageID {
                return "context={request_source=job job_id=\(jobID) message_id=\(messageID)}"
            }
            return "context={request_source=job job_id=\(jobID)}"
        case let .generatedUI(jobID, messageID):
            return "context={request_source=generated_ui job_id=\(jobID) message_id=\(messageID)}"
        }
    }
}

private enum WorkStoreLoadError: Error {
    case stale
}
