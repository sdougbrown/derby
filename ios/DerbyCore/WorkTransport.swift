import Foundation

public protocol DerbyWorkTransport {
    func listProjects(pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyProjectView>
    func getProject(projectID: String) async throws -> DerbyProjectView

    func getProjectStatus(projectID: String) async throws -> DerbyProjectStatusView

    func listProjectLedgerEntries(projectID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyLedgerEntryRefView>
    func getProjectLedgerEntry(projectID: String, entryDate: String) async throws -> DerbyLedgerEntryView

    func listProjectTasks(projectID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyTaskView>

    func listProjectSourceEntries(projectID: String, path: String?, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbySourceEntryView>
    func getProjectSourceFile(projectID: String, path: String) async throws -> DerbySourceFileView
    func patchProjectSourceFile(projectID: String, request: DerbyPatchSourceFileRequestBody, idempotencyKey: String?) async throws -> DerbySourceEditResultView
    func searchProjectSource(projectID: String, request: DerbySearchSourceRequestBody) async throws -> DerbySearchResultView

    func getProjectGitStatus(projectID: String) async throws -> DerbyGitStatusView
    func getProjectGitDiff(projectID: String, scope: DerbyGitDiffScope, path: String?) async throws -> DerbyGitDiffView
    func listProjectGitBranches(projectID: String) async throws -> DerbyGitBranchListView
    func listProjectGitLog(projectID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyGitLogEntryView>

    func listApprovals(pageSize: Int?, pageToken: String?, state: DerbyApprovalState?) async throws -> DerbyListView<DerbyApprovalView>
    func createApprovalRequest(request: DerbyApprovalRequestInput, idempotencyKey: String?) async throws -> DerbyApprovalView
    func getApproval(approvalID: String) async throws -> DerbyApprovalView
    func approveApproval(approvalID: String, idempotencyKey: String?) async throws -> DerbyApprovalView
    func rejectApproval(approvalID: String, idempotencyKey: String?) async throws -> DerbyApprovalView
    func executeApproval(approvalID: String, request: DerbyExecuteApprovalRequestBody, idempotencyKey: String?) async throws -> DerbyApprovalExecutionResultView
}

extension DerbyAPIClient: DerbyWorkTransport {
    public func listProjects(pageSize: Int? = nil, pageToken: String? = nil) async throws -> DerbyListView<DerbyProjectView> {
        try await requestDecoded(path: "/api/v1/projects", authenticated: true, queryItems: try buildQueryItems(pageSize: pageSize, pageToken: pageToken))
    }

    public func getProject(projectID: String) async throws -> DerbyProjectView {
        try validateProjectID(projectID)
        return try await requestDecoded(path: "/api/v1/projects/\(projectID)", authenticated: true)
    }

    public func getProjectStatus(projectID: String) async throws -> DerbyProjectStatusView {
        try validateProjectID(projectID)
        return try await requestDecoded(path: "/api/v1/projects/\(projectID)/status", authenticated: true)
    }

    public func listProjectLedgerEntries(projectID: String, pageSize: Int? = nil, pageToken: String? = nil) async throws -> DerbyListView<DerbyLedgerEntryRefView> {
        try validateProjectID(projectID)
        return try await requestDecoded(
            path: "/api/v1/projects/\(projectID)/ledger",
            authenticated: true,
            queryItems: try buildQueryItems(pageSize: pageSize, pageToken: pageToken)
        )
    }

    public func getProjectLedgerEntry(projectID: String, entryDate: String) async throws -> DerbyLedgerEntryView {
        try validateProjectID(projectID)
        try validateEntryDate(entryDate)
        return try await requestDecoded(path: "/api/v1/projects/\(projectID)/ledger/\(entryDate)", authenticated: true)
    }

    public func listProjectTasks(projectID: String, pageSize: Int? = nil, pageToken: String? = nil) async throws -> DerbyListView<DerbyTaskView> {
        try validateProjectID(projectID)
        return try await requestDecoded(
            path: "/api/v1/projects/\(projectID)/tasks",
            authenticated: true,
            queryItems: try buildQueryItems(pageSize: pageSize, pageToken: pageToken)
        )
    }

    public func listProjectSourceEntries(projectID: String, path: String? = nil, pageSize: Int? = nil, pageToken: String? = nil) async throws -> DerbyListView<DerbySourceEntryView> {
        try validateProjectID(projectID)
        var queryItems = try buildQueryItems(pageSize: pageSize, pageToken: pageToken)
        if let path {
            guard !path.isEmpty else { throw DerbyTransportError.invalidRequest }
            try validatePath(path)
            queryItems.append(URLQueryItem(name: "path", value: path))
        }
        return try await requestDecoded(path: "/api/v1/projects/\(projectID)/source/entries", authenticated: true, queryItems: queryItems)
    }

    public func getProjectSourceFile(projectID: String, path: String) async throws -> DerbySourceFileView {
        try validateProjectID(projectID)
        try validatePath(path)
        return try await requestDecoded(
            path: "/api/v1/projects/\(projectID)/source/file",
            authenticated: true,
            queryItems: [URLQueryItem(name: "path", value: path)]
        )
    }

    public func patchProjectSourceFile(projectID: String, request: DerbyPatchSourceFileRequestBody, idempotencyKey: String?) async throws -> DerbySourceEditResultView {
        try validateProjectID(projectID)
        try request.validate()
        return try await patchDecoded(
            path: "/api/v1/projects/\(projectID)/source/file",
            body: request,
            headers: try requestHeaders(idempotencyKey: idempotencyKey),
            expectedStatuses: [200]
        )
    }

    public func searchProjectSource(projectID: String, request: DerbySearchSourceRequestBody) async throws -> DerbySearchResultView {
        try validateProjectID(projectID)
        try request.validate()
        return try await postDecoded(
            path: "/api/v1/projects/\(projectID)/source/search",
            body: request,
            headers: [:],
            expectedStatuses: [200]
        )
    }

    public func getProjectGitStatus(projectID: String) async throws -> DerbyGitStatusView {
        try validateProjectID(projectID)
        return try await requestDecoded(path: "/api/v1/projects/\(projectID)/git/status", authenticated: true)
    }

    public func getProjectGitDiff(projectID: String, scope: DerbyGitDiffScope, path: String? = nil) async throws -> DerbyGitDiffView {
        try validateProjectID(projectID)
        var queryItems: [URLQueryItem] = [URLQueryItem(name: "scope", value: scope.rawValue)]
        if let path {
            guard !path.isEmpty else { throw DerbyTransportError.invalidRequest }
            try validatePath(path)
            queryItems.append(URLQueryItem(name: "path", value: path))
        }
        return try await requestDecoded(
            path: "/api/v1/projects/\(projectID)/git/diff",
            authenticated: true,
            queryItems: queryItems
        )
    }

    public func listProjectGitBranches(projectID: String) async throws -> DerbyGitBranchListView {
        try validateProjectID(projectID)
        return try await requestDecoded(path: "/api/v1/projects/\(projectID)/git/branches", authenticated: true)
    }

    public func listProjectGitLog(projectID: String, pageSize: Int? = nil, pageToken: String? = nil) async throws -> DerbyListView<DerbyGitLogEntryView> {
        try validateProjectID(projectID)
        return try await requestDecoded(
            path: "/api/v1/projects/\(projectID)/git/log",
            authenticated: true,
            queryItems: try buildQueryItems(pageSize: pageSize, pageToken: pageToken)
        )
    }

    public func listApprovals(pageSize: Int? = nil, pageToken: String? = nil, state: DerbyApprovalState? = nil) async throws -> DerbyListView<DerbyApprovalView> {
        var queryItems = try buildQueryItems(pageSize: pageSize, pageToken: pageToken)
        if let state {
            queryItems.append(URLQueryItem(name: "state", value: state.rawValue))
        }
        return try await requestDecoded(
            path: "/api/v1/approvals",
            authenticated: true,
            queryItems: queryItems
        )
    }

    public func createApprovalRequest(request: DerbyApprovalRequestInput, idempotencyKey: String?) async throws -> DerbyApprovalView {
        try request.validate()
        return try await postDecoded(
            path: "/api/v1/approvals/requests",
            body: request,
            headers: try requestHeaders(idempotencyKey: idempotencyKey),
            expectedStatuses: [201]
        )
    }

    public func getApproval(approvalID: String) async throws -> DerbyApprovalView {
        try validateApprovalID(approvalID)
        return try await requestDecoded(path: "/api/v1/approvals/\(approvalID)", authenticated: true)
    }

    public func approveApproval(approvalID: String, idempotencyKey: String?) async throws -> DerbyApprovalView {
        try validateApprovalID(approvalID)
        return try await postDecoded(
            path: "/api/v1/approvals/\(approvalID)/approve",
            body: Optional<DerbyJSONValue>.none,
            headers: try requestHeaders(idempotencyKey: idempotencyKey),
            expectedStatuses: [200]
        )
    }

    public func rejectApproval(approvalID: String, idempotencyKey: String?) async throws -> DerbyApprovalView {
        try validateApprovalID(approvalID)
        return try await postDecoded(
            path: "/api/v1/approvals/\(approvalID)/reject",
            body: Optional<DerbyJSONValue>.none,
            headers: try requestHeaders(idempotencyKey: idempotencyKey),
            expectedStatuses: [200]
        )
    }

    public func executeApproval(approvalID: String, request: DerbyExecuteApprovalRequestBody, idempotencyKey: String?) async throws -> DerbyApprovalExecutionResultView {
        try validateApprovalID(approvalID)
        try request.validate()
        return try await postDecoded(
            path: "/api/v1/approvals/\(approvalID)/execute",
            body: request,
            headers: try requestHeaders(idempotencyKey: idempotencyKey),
            expectedStatuses: [200]
        )
    }

    private func validateProjectID(_ projectID: String) throws {
        guard DerbyWireValidation.matches(projectID, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$") else {
            throw DerbyTransportError.invalidRequest
        }
    }

    private func validateApprovalID(_ approvalID: String) throws {
        guard DerbyWireValidation.matches(approvalID, "^apr_[a-z0-9]{16,32}$") else {
            throw DerbyTransportError.invalidRequest
        }
    }

    private func validateEntryDate(_ entryDate: String) throws {
        guard entryDate.range(of: "^\\d{4}-\\d{2}-\\d{2}$", options: .regularExpression) != nil else {
            throw DerbyTransportError.invalidRequest
        }
    }

    private func validatePath(_ path: String) throws {
        do {
            try Validators.validateRelativePath(field: "path", value: path)
        } catch {
            throw DerbyTransportError.invalidRequest
        }
    }
}
