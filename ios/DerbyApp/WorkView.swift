import DerbyCore
import SwiftUI

@MainActor
struct WorkView: View {
    @ObservedObject var store: DerbyWorkStore
    @State private var expandedApprovalIDs: Set<String> = []
    @State private var sourceSearchQuery = ""
    @State private var sourceSearchMode: DerbySourceSearchMode = .literal

    private let editorByteLimit = 1_048_576

    var body: some View {
        NavigationSplitView {
            sidebarView
        } detail: {
            detailView
        }
    }

    private var sidebarView: some View {
        List {
            ForEach(store.projects, id: \.id) { project in
                ProjectRow(
                    project: project,
                    isSelected: store.selectedProjectID == project.id
                ) {
                    Task {
                        await store.selectProject(project.id)
                    }
                }
                .disabled(store.sourceEditorDirty || store.sourceSaveInFlight)
            }
        }
        .overlay {
            if store.projects.isEmpty, case .loaded = store.phase {
                ContentUnavailableView("No Projects", systemImage: "folder")
            }
        }
        .navigationTitle("Work")
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) {
                Button("Reload") {
                    Task { await reloadAll() }
                }
                .disabled(store.sourceEditorDirty || store.sourceSaveInFlight)
                .accessibilityLabel("Reload work data")
            }
        }
    }

    private struct ProjectRow: View {
        let project: DerbyProjectView
        let isSelected: Bool
        let onSelect: () -> Void

        var body: some View {
            Button {
                onSelect()
            } label: {
                VStack(alignment: .leading, spacing: 4) {
                    HStack {
                        Text(project.name)
                            .font(.headline)
                        if isSelected {
                            Image(systemName: "checkmark.circle.fill")
                                .foregroundStyle(Color.accentColor)
                        }
                    }
                    Text(project.id)
                        .font(.caption2.monospaced())
                        .foregroundStyle(.secondary)
                    Text(project.sourcePathDisplay)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(2)
                }
            }
            .buttonStyle(.plain)
        }
    }

    private var detailView: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                if let error = store.error {
                    Text(error)
                        .font(.footnote)
                        .foregroundStyle(.red)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }

                if let project = store.selectedProject {
                    projectSection(project)
                    ledgerSection
                    tasksSection
                    sourceSection
                    gitSection
                    approvalsSection
                } else if store.projects.isEmpty, case .loading = store.phase {
                    ProgressView("Loading work")
                        .frame(maxWidth: .infinity, minHeight: 220)
                } else if case .failed(let message) = store.phase {
                    ContentUnavailableView("Unable to Load", systemImage: "exclamationmark.triangle", description: Text(message))
                } else if store.projects.isEmpty {
                    ContentUnavailableView("No Projects", systemImage: "folder")
                } else {
                    ContentUnavailableView("Select a Project", systemImage: "sidebar.left")
                }
            }
            .padding()
        }
        .navigationTitle(store.selectedProject?.name ?? "Work")
        .task {
            if store.projects.isEmpty && store.approvals.isEmpty {
                await reloadAll()
            }
        }
    }

    private func reloadAll() async {
        await store.reloadProjects()
        await store.loadApprovals()
        if store.selectedProjectID == nil, let first = store.projects.first {
            await store.selectProject(first.id)
        } else if store.selectedProjectID != nil {
            await store.reloadSelectedProject()
        }
    }

    private func projectSection(_ project: DerbyProjectView) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            sectionHeader("Project & Status")
            LabeledContent("Project", value: project.name)
            LabeledContent("ID", value: project.id)
            LabeledContent("Source", value: project.sourcePathDisplay)
            if let head = project.gitHeadSHA {
                LabeledContent("HEAD", value: head)
            }
            if let status = store.selectedProjectStatus {
                Divider()
                LabeledContent("State", value: status.state)
                LabeledContent("Priority", value: status.priority)
                LabeledContent("Updated", value: status.updatedAt)
                if let focus = status.focus, !focus.isEmpty {
                    noteBlock(title: "Focus", text: focus)
                }
                bulletList(title: "Next Actions", values: status.nextActions)
                bulletList(title: "Risks", values: status.risks)
                bulletList(title: "Blockers", values: status.blockers)
            }
        }
        .padding()
        .background(sectionBackground)
    }

    private var ledgerSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            sectionHeader("Ledger")
            if store.ledgerEntries.isEmpty {
                Text("No ledger entries")
                    .foregroundStyle(.secondary)
            } else {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(store.ledgerEntries, id: \.date) { entry in
                            Button(entry.date) {
                                Task { await store.loadLedgerEntry(date: entry.date) }
                            }
                            .buttonStyle(.bordered)
                        }
                    }
                }
                if let selected = store.selectedLedgerEntry {
                    if let objective = store.ledgerEntries.first(where: { $0.date == store.selectedLedgerEntryDate })?.objective,
                       !objective.isEmpty {
                        Text(objective)
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                    }
                    Text(selected.markdown)
                        .font(.system(.footnote, design: .monospaced))
                        .textSelection(.enabled)
                }
            }
        }
        .padding()
        .background(sectionBackground)
    }

    private var tasksSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            sectionHeader("Tasks")
            if store.tasks.isEmpty {
                Text("No tasks")
                    .foregroundStyle(.secondary)
            } else {
                ForEach(store.tasks, id: \.id) { task in
                    VStack(alignment: .leading, spacing: 4) {
                        HStack {
                            Text(task.title)
                                .font(.footnote.weight(.semibold))
                            Spacer()
                            Text(task.state.rawValue.replacingOccurrences(of: "_", with: " "))
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                        Text("Priority: \(task.priority?.rawValue ?? "unspecified")")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    .padding(10)
                    .background(RoundedRectangle(cornerRadius: 10).fill(Color.secondary.opacity(0.08)))
                }
            }
        }
        .padding()
        .background(sectionBackground)
    }

    private var sourceSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            sectionHeader("Source Browser")
            HStack {
                Button("Root") {
                    Task { await store.loadSourceEntries(path: "") }
                }
                .buttonStyle(.bordered)
                .disabled(store.sourceEditorDirty || store.sourceSaveInFlight)
                if let parentPath {
                    Button("Up") {
                        Task { await store.loadSourceEntries(path: parentPath) }
                    }
                    .buttonStyle(.bordered)
                    .disabled(store.sourceEditorDirty || store.sourceSaveInFlight)
                }
                Spacer()
                Text(store.sourceEntriesPath ?? "/")
                    .font(.caption.monospaced())
                    .foregroundStyle(.secondary)
            }
            HStack {
                TextField("Search source", text: $sourceSearchQuery)
                    .textFieldStyle(.roundedBorder)
                Picker("Search mode", selection: $sourceSearchMode) {
                    Text("Literal").tag(DerbySourceSearchMode.literal)
                    Text("Regex").tag(DerbySourceSearchMode.regex)
                }
                .pickerStyle(.menu)
                Button("Search") {
                    Task { await store.searchSource(query: sourceSearchQuery, mode: sourceSearchMode) }
                }
                .buttonStyle(.bordered)
                .disabled(sourceSearchQuery.isEmpty || sourceSearchQuery.count > 4_096)
                if store.sourceSearchResult != nil {
                    Button("Clear") { store.clearSourceSearch() }
                        .buttonStyle(.bordered)
                }
            }
            if let search = store.sourceSearchResult {
                if search.matches.isEmpty {
                    Text("No source matches")
                        .foregroundStyle(.secondary)
                } else {
                    ForEach(Array(search.matches.enumerated()), id: \.offset) { item in
                        let match = item.element
                        Button {
                            Task { await store.openSourceFile(path: match.path) }
                        } label: {
                            VStack(alignment: .leading, spacing: 2) {
                                Text("\(match.path):\(match.line):\(match.column)")
                                    .font(.caption.monospaced())
                                Text(match.text)
                                    .font(.footnote)
                                    .lineLimit(3)
                            }
                        }
                        .buttonStyle(.plain)
                        .disabled(store.sourceEditorDirty || store.sourceSaveInFlight)
                    }
                }
                if search.timedOut || search.limitHit {
                    Text(search.timedOut ? "Search timed out; results are partial." : "Search result limit reached.")
                        .font(.caption)
                        .foregroundStyle(.orange)
                }
                Divider()
            }
            if store.sourceEntries.isEmpty {
                Text("No source entries")
                    .foregroundStyle(.secondary)
            } else {
                ForEach(store.sourceEntries, id: \.path) { entry in
                    Button {
                        Task {
                            if entry.kind == .directory {
                                await store.loadSourceEntries(path: entry.path)
                            } else {
                                await store.openSourceFile(path: entry.path)
                            }
                        }
                    } label: {
                        HStack {
                            Image(systemName: entry.kind == .directory ? "folder" : "doc.text")
                            VStack(alignment: .leading, spacing: 2) {
                                Text(entry.name)
                                    .font(.footnote)
                                Text(entry.path)
                                    .font(.caption2.monospaced())
                                    .foregroundStyle(.secondary)
                            }
                            Spacer()
                            if let sizeBytes = entry.sizeBytes {
                                Text(ByteCountFormatter.string(fromByteCount: sizeBytes, countStyle: .file))
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                            }
                        }
                    }
                    .buttonStyle(.plain)
                    .disabled(store.sourceEditorDirty || store.sourceSaveInFlight)
                }
            }
            if let file = store.selectedSourceFile {
                Divider()
                HStack {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(file.path)
                            .font(.footnote.weight(.semibold))
                        Text(file.sha256)
                            .font(.caption2.monospaced())
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    if !store.sourceEditorActive {
                        Button("Edit") { store.beginSourceEdit() }
                            .buttonStyle(.bordered)
                            .disabled(file.truncated || store.sourceSaveInFlight)
                    } else {
                        Button("Discard") {
                            store.discardSourceEdit()
                        }
                        .buttonStyle(.bordered)
                        .disabled(store.sourceSaveInFlight)
                        Button("Save") {
                            Task { await store.saveSourceEdit() }
                        }
                        .buttonStyle(.borderedProminent)
                        .disabled(!store.sourceEditorDirty || editorByteCount > editorByteLimit || store.sourceSaveInFlight)
                    }
                }
                if file.truncated {
                    Text("Preview truncated by bridge limits.")
                        .font(.caption)
                        .foregroundStyle(.orange)
                }
                TextEditor(text: Binding(get: { store.sourceEditorText }, set: { store.updateEditorText($0) }))
                    .font(.system(.footnote, design: .monospaced))
                    .frame(minHeight: 220)
                    .disabled(!store.sourceEditorActive || store.sourceSaveInFlight)
                    .overlay(RoundedRectangle(cornerRadius: 8).stroke(Color.secondary.opacity(0.2)))
                HStack {
                    Text("\(editorByteCount) / \(editorByteLimit) bytes")
                        .font(.caption)
                        .foregroundStyle(editorByteCount > editorByteLimit ? .red : .secondary)
                    Spacer()
                    if store.sourceEditorDirty {
                        Text("Unsaved changes")
                            .font(.caption)
                            .foregroundStyle(.orange)
                    }
                }
            }
        }
        .padding()
        .background(sectionBackground)
    }

    private var gitSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            sectionHeader("Git Status / Diff / Log")
            if let status = store.gitStatus {
                LabeledContent("Branch", value: status.head.branch)
                LabeledContent("HEAD", value: status.head.commitSHA)
                HStack {
                    Button("Working Diff") {
                        Task { await store.loadGitDiff(scope: .working) }
                    }
                    .buttonStyle(.bordered)
                    Button("Staged Diff") {
                        Task { await store.loadGitDiff(scope: .staged) }
                    }
                    .buttonStyle(.bordered)
                }
                gitPathSection(title: "Staged", entries: status.staged, scope: .staged)
                gitPathSection(title: "Unstaged", entries: status.unstaged, scope: .working)
                if !status.untracked.isEmpty {
                    VStack(alignment: .leading, spacing: 4) {
                        Text("Untracked")
                            .font(.footnote.weight(.semibold))
                        ForEach(status.untracked, id: \.self) { path in
                            Button(path) {
                                Task { await store.loadGitDiff(scope: .working, path: path) }
                            }
                            .buttonStyle(.plain)
                            .font(.caption.monospaced())
                        }
                    }
                }
            }
            if let diff = store.gitDiff {
                Divider()
                HStack {
                    Text(diff.scope.rawValue)
                        .font(.footnote.weight(.semibold))
                    Spacer()
                    if let path = diff.path {
                        Text(path)
                            .font(.caption.monospaced())
                            .foregroundStyle(.secondary)
                    }
                }
                ScrollView(.horizontal) {
                    Text(diff.text)
                        .font(.system(.caption, design: .monospaced))
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .textSelection(.enabled)
                }
                if diff.truncated {
                    Text("Diff truncated by bridge limits.")
                        .font(.caption)
                        .foregroundStyle(.orange)
                }
            }
            if !branchRows.isEmpty {
                Divider()
                Text("Branches")
                    .font(.footnote.weight(.semibold))
                ForEach(branchRows, id: \.name) { branch in
                    HStack {
                        Text(branch.name)
                        Spacer()
                        if branch.isHead {
                            Text("HEAD")
                                .font(.caption2)
                                .foregroundStyle(Color.accentColor)
                        }
                    }
                    Text(branch.lastCommitSHA)
                        .font(.caption2.monospaced())
                        .foregroundStyle(.secondary)
                }
            }
            if !store.gitLog.isEmpty {
                Divider()
                Text("Log")
                    .font(.footnote.weight(.semibold))
                ForEach(store.gitLog, id: \.commitSHA) { entry in
                    VStack(alignment: .leading, spacing: 2) {
                        Text(entry.subject)
                            .font(.footnote.weight(.semibold))
                        Text(entry.commitSHA)
                            .font(.caption2.monospaced())
                            .foregroundStyle(.secondary)
                        Text([entry.authorName, entry.committedAt].compactMap { $0 }.joined(separator: " • "))
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                }
            }
        }
        .padding()
        .background(sectionBackground)
    }

    private var approvalsSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            sectionHeader("Approvals")
            if filteredApprovals.isEmpty {
                Text("No approvals for this project")
                    .foregroundStyle(.secondary)
            } else {
                ForEach(filteredApprovals, id: \.id) { approval in
                    VStack(alignment: .leading, spacing: 8) {
                        HStack {
                            Text(approval.operationKind.rawValue)
                                .font(.footnote.weight(.semibold))
                            Spacer()
                            Text(approval.state.rawValue)
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                        Text(approval.id)
                            .font(.caption2.monospaced())
                            .foregroundStyle(.secondary)
                        HStack {
                            Button(expandedApprovalIDs.contains(approval.id) ? "Hide Review" : "Review") {
                                if expandedApprovalIDs.contains(approval.id) {
                                    expandedApprovalIDs.remove(approval.id)
                                } else {
                                    expandedApprovalIDs.insert(approval.id)
                                    store.markApprovalReviewed(approval.id)
                                }
                            }
                            .buttonStyle(.bordered)
                            Button("Approve") {
                                Task { await store.approve(approval.id) }
                            }
                            .buttonStyle(.bordered)
                            .disabled(!canApprove(approval) || !store.isApprovalReviewed(approval.id) || store.approvalMutationInFlight)
                            Button("Reject") {
                                Task { await store.reject(approval.id) }
                            }
                            .buttonStyle(.bordered)
                            .disabled(!canReject(approval) || !store.isApprovalReviewed(approval.id) || store.approvalMutationInFlight)
                            Button("Execute") {
                                Task { await store.execute(approval.id) }
                            }
                            .buttonStyle(.borderedProminent)
                            .disabled(!canExecute(approval) || !store.isApprovalReviewed(approval.id) || store.approvalMutationInFlight)
                        }
                        if expandedApprovalIDs.contains(approval.id) {
                            if store.approvalReviews[approval.id] != nil {
                                Text(reviewSummary(for: approval))
                                    .font(.caption.monospaced())
                                    .textSelection(.enabled)
                            } else {
                                Text("Exact request details are unavailable on this device. Approval actions are disabled.")
                                    .font(.caption.weight(.semibold))
                                    .foregroundStyle(.orange)
                                Text(authoritativeReviewSummary(for: approval))
                                    .font(.caption.monospaced())
                                    .textSelection(.enabled)
                            }
                        }
                    }
                    .padding(10)
                    .background(RoundedRectangle(cornerRadius: 10).fill(Color.secondary.opacity(0.08)))
                }
            }
        }
        .padding()
        .background(sectionBackground)
    }

    @ViewBuilder
    private func gitPathSection(title: String, entries: [DerbyGitPathStatusView], scope: DerbyGitDiffScope) -> some View {
        if !entries.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                Text(title)
                    .font(.footnote.weight(.semibold))
                ForEach(entries, id: \.path) { entry in
                    Button {
                        Task { await store.loadGitDiff(scope: scope, path: entry.path) }
                    } label: {
                        HStack {
                            Text(entry.path)
                                .font(.caption.monospaced())
                            Spacer()
                            Text(entry.status)
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                        }
                    }
                    .buttonStyle(.plain)
                }
            }
        }
    }

    private func reviewSummary(for approval: DerbyApprovalView) -> String {
        if let review = store.approvalReviews[approval.id] {
            return exactReviewSummary(for: review.request)
        }
        return authoritativeReviewSummary(for: approval)
    }

    private func exactReviewSummary(for request: DerbyApprovalRequestInput) -> String {
        switch request {
        case let .sourceEdit(projectID, path, originalSHA256, newText, context):
            return "operation=source_edit project_id=\(projectID) path=\(path) original_sha256=\(originalSHA256) new_text=\(newText) \(contextSummary(context))"
        case let .gitStage(projectID, paths, expectedHeadSHA, context):
            return "operation=git_stage project_id=\(projectID) paths=[\(paths.joined(separator: ", "))] expected_head_sha=\(expectedHeadSHA) \(contextSummary(context))"
        case let .gitUnstage(projectID, paths, expectedHeadSHA, context):
            return "operation=git_unstage project_id=\(projectID) paths=[\(paths.joined(separator: ", "))] expected_head_sha=\(expectedHeadSHA) \(contextSummary(context))"
        case let .gitCommit(projectID, expectedHeadSHA, message, context):
            return "operation=git_commit project_id=\(projectID) expected_head_sha=\(expectedHeadSHA) message=\(message) \(contextSummary(context))"
        }
    }

    private func authoritativeReviewSummary(for approval: DerbyApprovalView) -> String {
        var parts = [
            "approval_id=\(approval.id)",
            "operation=\(approval.operationKind.rawValue)",
            "project_id=\(approval.projectID)",
            "state=\(approval.state.rawValue)",
        ]
        if let expectedHeadSHA = approval.expectedHeadSHA {
            parts.append("expected_head_sha=\(expectedHeadSHA)")
        }
        if let expectedContentSHA256 = approval.expectedContentSHA256 {
            parts.append("expected_content_sha256=\(expectedContentSHA256)")
        }
        if let context = approval.context {
            parts.append(contextSummary(context))
        }
        if let summary = approval.summary, !summary.isEmpty {
            parts.append("summary=\(summary)")
        }
        return parts.joined(separator: " ")
    }

    private func contextSummary(_ context: DerbyApprovalContext) -> String {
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

    private func canApprove(_ approval: DerbyApprovalView) -> Bool {
        approval.state == .requested
    }

    private func canReject(_ approval: DerbyApprovalView) -> Bool {
        approval.state == .requested
    }

    private func canExecute(_ approval: DerbyApprovalView) -> Bool {
        approval.state == .approved
    }

    private func sectionHeader(_ title: String) -> some View {
        Text(title)
            .font(.headline)
    }

    private func noteBlock(title: String, text: String) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(title)
                .font(.footnote.weight(.semibold))
            Text(text)
                .font(.footnote)
                .textSelection(.enabled)
        }
    }

    @ViewBuilder
    private func bulletList(title: String, values: [String]?) -> some View {
        if let values, !values.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                Text(title)
                    .font(.footnote.weight(.semibold))
                ForEach(Array(values.prefix(100)), id: \.self) { value in
                    Text("• \(value)")
                        .font(.footnote)
                }
                if values.count > 100 {
                    Text("\(values.count - 100) additional items are hidden.")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }
        }
    }


    private var branchRows: [DerbyGitBranchView] {
        store.gitBranches
    }

    private var filteredApprovals: [DerbyApprovalView] {
        guard let projectID = store.selectedProjectID else { return store.approvals }
        return store.approvals.filter { $0.projectID == projectID }
    }

    private var editorByteCount: Int {
        store.sourceEditorText.utf8.count
    }

    private var parentPath: String? {
        let path = (store.sourceEntriesPath ?? "").trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        guard !path.isEmpty else { return nil }
        return path.split(separator: "/").dropLast().joined(separator: "/")
    }

    private var sectionBackground: some ShapeStyle {
        Color.secondary.opacity(0.06)
    }
}
