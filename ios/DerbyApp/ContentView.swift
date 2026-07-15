import DerbyCore
import SwiftUI

@MainActor
struct ContentView: View {
    @StateObject private var store: DerbyChatStore
    @Environment(\.scenePhase) private var scenePhase

    @MainActor init() {
        _store = StateObject(wrappedValue: DerbyChatStore())
    }

    @MainActor init(store: DerbyChatStore) {
        _store = StateObject(wrappedValue: store)
    }

    var body: some View {
        TabView(selection: $store.selectedTab) {
            homeView
                .tabItem {
                    Label("Home", systemImage: "house")
                }
                .badge(store.homeBadgeCount > 0 ? Text(String(store.homeBadgeCount)) : nil)
                .tag(DerbyAppTab.home)

            chatView
                .tabItem {
                    Label("Chat", systemImage: "bubble.left.and.bubble.right")
                }
                .badge(store.chatBadgeCount > 0 ? Text(String(store.chatBadgeCount)) : nil)
                .tag(DerbyAppTab.chat)
        }
        .task {
            await store.reload()
        }
        .onChange(of: scenePhase) { _, newValue in
            store.setForeground(newValue == .active)
        }
        .onOpenURL { store.open(url: $0) }
    }

    private var homeView: some View {
        NavigationStack {
            Group {
                switch store.phase {
                case .idle, .loading:
                    ProgressView("Loading Derby")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                case .failed(let message):
                    ContentUnavailableView("Unable to Load", systemImage: "wifi.exclamationmark", description: Text(message))
                case .empty:
                    ContentUnavailableView("No Conversations", systemImage: "bubble.left.and.exclamationmark", description: Text("Create a chat from the Chat tab."))
                case .loaded:
                    List {
                        Section("Status") {
                            LabeledContent("Active jobs", value: String(store.homeBadgeCount))
                            LabeledContent("Unread", value: String(store.chatBadgeCount))
                        }
                        Section("Actions") {
                            Button("Open Chat") {
                                store.selectedTab = .chat
                            }
                            .accessibilityLabel("Open chat tab")
                        }
                    }
                }
            }
            .navigationTitle("Derby")
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("Reload") {
                        Task { await store.reload() }
                    }
                    .accessibilityLabel("Reload Derby data")
                }
            }
        }
    }

    private var chatView: some View {
        NavigationSplitView {
            sidebar
        } detail: {
            detail
        }
    }

    private var sidebar: some View {
        List {
            ForEach(store.conversations) { conversation in
                Button {
                    Task { await store.selectConversation(conversation.id) }
                } label: {
                    HStack(alignment: .top, spacing: 12) {
                        VStack(alignment: .leading, spacing: 4) {
                            Text(conversation.title)
                                .font(.headline)
                                .lineLimit(1)
                            Text(conversation.subtitle)
                                .font(.subheadline)
                                .foregroundStyle(.secondary)
                                .lineLimit(2)
                        }
                        Spacer(minLength: 8)
                        VStack(alignment: .trailing, spacing: 6) {
                            if conversation.hasActiveJob {
                                ProgressView()
                                    .controlSize(.small)
                            }
                            if conversation.unreadCount > 0 {
                                Text("\(conversation.unreadCount)")
                                    .font(.caption.weight(.semibold))
                                    .padding(.horizontal, 8)
                                    .padding(.vertical, 4)
                                    .background(Capsule().fill(Color.accentColor.opacity(0.15)))
                            }
                        }
                    }
                }
                .accessibilityLabel(conversation.accessibilityLabel)
            }
        }
        .overlay {
            if store.conversations.isEmpty, store.phase == .empty {
                ContentUnavailableView("No Conversations", systemImage: "bubble.left", description: Text("Create a new chat to get started."))
            }
        }
        .navigationTitle("Chat")
        .toolbar {
            ToolbarItem(placement: .topBarLeading) {
                Button {
                    Task { await store.createNewChat() }
                } label: {
                    Label("New Chat", systemImage: "plus")
                }
                .accessibilityLabel("Create new chat")
            }
            ToolbarItem(placement: .topBarTrailing) {
                Button("Reload") {
                    Task { await store.reload() }
                }
                .accessibilityLabel("Reload chats")
            }
        }
    }

    private var detail: some View {
        VStack(spacing: 0) {
            if let message = store.bannerError {
                Text(message)
                    .font(.footnote)
                    .foregroundStyle(.red)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal)
                    .padding(.top, 8)
                    .accessibilityLabel("Error: \(message)")
            }
            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 12) {
                        switch store.detailPhase {
                        case .idle, .loading:
                            ProgressView("Loading conversation")
                                .frame(maxWidth: .infinity, minHeight: 220)
                        case .failed(let message):
                            ContentUnavailableView("Unable to Load", systemImage: "exclamationmark.triangle", description: Text(message))
                        case .empty:
                            ContentUnavailableView("No Messages", systemImage: "text.bubble", description: Text("Send a prompt after Derby finishes creating the conversation."))
                        case .loaded:
                            ForEach(store.transcript) { item in
                                TranscriptRow(item: item) {
                                    store.toggleReasoning(messageID: item.id)
                                }
                                .id(item.id)
                            }
                        }
                    }
                    .padding()
                }
                .onChange(of: store.transcript.count) { _, _ in
                    if let last = store.transcript.last?.id {
                        withAnimation(.easeOut(duration: 0.2)) {
                            proxy.scrollTo(last, anchor: .bottom)
                        }
                    }
                }
            }
            Divider()
            composerSection
                .padding()
        }
        .navigationTitle("Conversation")
        .navigationBarTitleDisplayMode(.inline)
    }

    private var composerSection: some View {
        VStack(alignment: .leading, spacing: 12) {
            selectorSection
            Text(store.composer.summary)
                .font(.footnote)
                .foregroundStyle(.secondary)
                .accessibilityLabel("Resolved settings \(store.composer.summary)")
            if let lockDescription = store.composer.lockDescription {
                Label(lockDescription, systemImage: "lock.fill")
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
            if let validation = store.composer.validationMessage {
                Text(validation)
                    .font(.footnote)
                    .foregroundStyle(.orange)
                    .accessibilityLabel(validation)
            }
            TextField("Message Derby", text: $store.draftPrompt, axis: .vertical)
                .textFieldStyle(.roundedBorder)
                .lineLimit(3 ... 8)
                .accessibilityLabel("Prompt")
            ViewThatFits(in: .horizontal) {
                HStack { composerActionButtons }
                VStack(alignment: .leading) { composerActionButtons }
            }
            if store.composer.canFork {
                Button("Fork with settings") {
                    Task { await store.forkWithSettings() }
                }
                .buttonStyle(.bordered)
                .accessibilityLabel("Fork conversation with current settings")
            }
            if store.composer.canPromote {
                promoteSection
            }
        }
    }

    @ViewBuilder private var composerActionButtons: some View {
        Button("Send") {
            Task { await store.sendPrompt() }
        }
        .buttonStyle(.borderedProminent)
        .disabled(!store.composer.canSend)
        .accessibilityLabel("Send prompt")

        Button("Cancel Job") {
            Task { await store.cancelActiveJob() }
        }
        .buttonStyle(.bordered)
        .disabled(!store.composer.canCancelActiveJob)
        .accessibilityLabel("Cancel active job")

        Button("Retry") {
            Task { await store.retryLatestJob() }
        }
        .buttonStyle(.bordered)
        .disabled(!store.composer.canRetryLatestJob)
        .accessibilityLabel("Retry latest job")
    }

    private var selectorSection: some View {
        GroupBox("Settings") {
            VStack(alignment: .leading, spacing: 12) {
                Picker("Preset", selection: Binding(get: { store.composer.selectedPresetID }, set: { store.updatePreset($0) })) {
                    ForEach(store.composer.presetOptions) { option in
                        Text(option.title).tag(option.id)
                            .disabled(option.disabledReason != nil)
                    }
                }
                .pickerStyle(.menu)
                .accessibilityLabel("Preset; changes to a locked conversation require a fork")

                Picker("Backend", selection: Binding(get: { store.composer.selectedBackendID }, set: { store.updateBackend($0) })) {
                    ForEach(store.composer.backendOptions) { option in
                        Text(option.title).tag(option.id)
                            .disabled(option.disabledReason != nil)
                    }
                }
                .pickerStyle(.menu)
                .accessibilityLabel("Backend; changes to a locked conversation require a fork")

                if !store.composer.profileOptions.isEmpty {
                    Picker("Profile", selection: Binding(get: { store.composer.selectedProfileID ?? "" }, set: { store.updateProfile($0.isEmpty ? nil : $0) })) {
                        Text("None").tag("")
                        ForEach(store.composer.profileOptions) { option in
                            Text(option.title).tag(option.id)
                            .disabled(option.disabledReason != nil)
                        }
                    }
                    .pickerStyle(.menu)
                    .accessibilityLabel("Agent profile; changes to a locked conversation require a fork")
                }

                if !store.composer.modelOptions.isEmpty {
                    Picker("Model", selection: Binding(get: { store.composer.selectedModelID ?? "" }, set: { store.updateModel($0.isEmpty ? nil : $0) })) {
                        Text("Default").tag("")
                        ForEach(store.composer.modelOptions) { option in
                            Text(option.title).tag(option.id)
                            .disabled(option.disabledReason != nil)
                        }
                    }
                    .pickerStyle(.menu)
                    .accessibilityLabel("Model")
                }

                if !store.composer.reasoningOptions.isEmpty {
                    Picker("Reasoning", selection: Binding(get: { store.composer.selectedReasoningLevel ?? "" }, set: { store.updateReasoning($0.isEmpty ? nil : $0) })) {
                        Text("Default").tag("")
                        ForEach(store.composer.reasoningOptions) { option in
                            Text(option.title).tag(option.id)
                            .disabled(option.disabledReason != nil)
                        }
                    }
                    .pickerStyle(.segmented)
                    .accessibilityLabel("Reasoning level")
                }

                TextField("Project ID", text: Binding(get: { store.composer.projectID }, set: { store.updateProjectID($0) }))
                    .textFieldStyle(.roundedBorder)
                    .accessibilityLabel("Project ID; changes to a locked conversation require a fork")
            }
        }
    }

    private var promoteSection: some View {
        GroupBox("Promote to work") {
            VStack(alignment: .leading, spacing: 12) {
                TextField("Objective", text: Binding(get: { store.promotionPreview.objective }, set: { store.updatePromotionObjective($0) }), axis: .vertical)
                    .textFieldStyle(.roundedBorder)
                    .accessibilityLabel("Promotion objective")
                Picker("Execute preset", selection: Binding(get: { store.promotionPreview.presetID }, set: { value in store.updatePromotionPreset(value) })) {
                    Text("Choose execute preset").tag("")
                    ForEach(store.promotionPresetOptions) { option in
                        Text(option.title).tag(option.id)
                            .disabled(option.disabledReason != nil)
                    }
                }
                .pickerStyle(.menu)
                .accessibilityLabel("Execute preset")
                TextField("Project ID", text: Binding(get: { store.promotionPreview.projectID }, set: { store.updatePromotionProjectID($0) }))
                    .textFieldStyle(.roundedBorder)
                    .accessibilityLabel("Promotion project ID")
                ViewThatFits(in: .horizontal) {
                    HStack { promotionActionButtons }
                    VStack(alignment: .leading) { promotionActionButtons }
                }
                switch store.promotionPreview.phase {
                case .idle:
                    EmptyView()
                case .loading:
                    ProgressView("Preparing preview")
                case .failed(let message):
                    Text(message)
                        .font(.footnote)
                        .foregroundStyle(.red)
                case .ready:
                    if let excerpt = store.promotionPreview.excerptMarkdown {
                        MarkdownBlock(markdown: excerpt)
                    }
                    if let projectSummary = store.promotionPreview.projectSummary {
                        Text(projectSummary)
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                    }
                }
            }
        }
    }

    @ViewBuilder private var promotionActionButtons: some View {
        Button("Preview") {
            Task { await store.requestPromotionPreview() }
        }
        .buttonStyle(.bordered)
        .accessibilityLabel("Preview promotion context")
        if case .ready = store.promotionPreview.phase {
            Button("Confirm") {
                Task { await store.confirmPromotion() }
            }
            .buttonStyle(.borderedProminent)
            .accessibilityLabel("Confirm promotion")
        }
    }
}

private struct TranscriptRow: View {
    let item: DerbyTranscriptItem
    let toggleReasoning: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text(roleTitle)
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(.secondary)
                Spacer()
                Text(item.createdAt)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }
            if let reasoning = item.reasoningSummary, !reasoning.isEmpty {
                VStack(alignment: .leading, spacing: 6) {
                    Button(item.reasoningExpanded ? "Hide reasoning summary" : "Show reasoning summary") {
                        toggleReasoning()
                    }
                    .buttonStyle(.plain)
                    .font(.footnote.weight(.medium))
                    .accessibilityLabel(item.reasoningExpanded ? "Hide reasoning summary" : "Show reasoning summary")
                    if item.reasoningExpanded {
                        MarkdownBlock(markdown: reasoning)
                    }
                }
            }
            if let text = item.markdownText, !text.isEmpty {
                MarkdownBlock(markdown: text)
            }
            if !item.toolCalls.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach(item.toolCalls) { tool in
                        VStack(alignment: .leading, spacing: 4) {
                            Text(tool.name)
                                .font(.footnote.weight(.semibold))
                            Text(tool.summary)
                                .font(.footnote)
                            Text(tool.status.replacingOccurrences(of: "_", with: " "))
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                        .padding(10)
                        .background(RoundedRectangle(cornerRadius: 12).fill(Color.secondary.opacity(0.08)))
                        .accessibilityLabel("Tool \(tool.name), \(tool.summary), status \(tool.status)")
                    }
                }
            }
            if let statusCode = item.statusCode {
                Label(statusCode.replacingOccurrences(of: "_", with: " "), systemImage: "exclamationmark.circle")
                    .font(.footnote)
                    .foregroundStyle(.orange)
            }
        }
        .padding()
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 18).fill(backgroundColor))
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(roleTitle). \(accessibilitySummary)")
    }

    private var accessibilitySummary: String {
        var parts: [String] = [item.markdownText, item.reasoningSummary, item.statusCode].compactMap { value -> String? in
            guard let value, !value.isEmpty else { return nil }
            return value
        }
        parts.append(contentsOf: item.toolCalls.map { "Tool \($0.name), \($0.summary), status \($0.status)" })
        return parts.joined(separator: ". ")
    }

    private var roleTitle: String {
        switch item.role {
        case .user: return "You"
        case .assistant: return "Derby"
        case .status: return "Status"
        }
    }

    private var backgroundColor: Color {
        switch item.role {
        case .user: return .accentColor.opacity(0.12)
        case .assistant: return .secondary.opacity(0.10)
        case .status: return .orange.opacity(0.10)
        }
    }
}

private struct MarkdownBlock: View {
    let markdown: String

    var body: some View {
        if let attributed = try? AttributedString(markdown: markdown) {
            Text(attributed)
                .textSelection(.enabled)
        } else {
            Text(markdown)
                .textSelection(.enabled)
        }
    }
}
