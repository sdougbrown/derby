import AVKit
import DerbyCore
import ImageIO
import PhotosUI
import SwiftUI
import UIKit

@MainActor
struct ContentView: View {
    @StateObject private var store: DerbyChatStore
    @StateObject private var workStore: DerbyWorkStore
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.horizontalSizeClass) private var horizontalSizeClass
    @State private var isDocumentImporterPresented = false
    @State private var selectedPhotoItem: PhotosPickerItem?
    @State private var isCameraPresented = false
    @State private var isScannerPresented = false
    @State private var attachmentSourceError: String?
    @State private var attachmentDraftBySourcePath: [String: String] = [:]

    @MainActor init() {
        _store = StateObject(wrappedValue: DerbyChatStore())
        _workStore = StateObject(wrappedValue: DerbyWorkStore())
    }

    @MainActor init(store: DerbyChatStore) {
        _store = StateObject(wrappedValue: store)
        _workStore = StateObject(wrappedValue: DerbyWorkStore())
    }

    @MainActor init(store: DerbyChatStore, workStore: DerbyWorkStore) {
        _store = StateObject(wrappedValue: store)
        _workStore = StateObject(wrappedValue: workStore)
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

            WorkView(store: workStore)
                .tabItem {
                    Label("Work", systemImage: "hammer")
                }
                .tag(DerbyAppTab.work)
        }
        .task {
            await store.reload()
        }
        .onChange(of: scenePhase) { _, newValue in
            store.setForeground(newValue == .active)
        }
        .onOpenURL { store.open(url: $0) }
        .derbyFileImporterSource(isPresented: $isDocumentImporterPresented, destinationURL: { attachmentPreparationURL(for: .document) }) { result in
            handleAttachmentSource(result)
        }
        .sheet(isPresented: $isCameraPresented) {
            DerbyCameraPickerRepresentable(isPresented: $isCameraPresented, destinationURL: { attachmentPreparationURL(for: .camera) }) { result in
                handleAttachmentSource(result)
            }
        }
        .sheet(isPresented: $isScannerPresented) {
            DerbyDocumentScannerRepresentable(isPresented: $isScannerPresented, destinationURL: { attachmentPreparationURL(for: .scanner) }) { result in
                handleAttachmentSource(result)
            }
        }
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

                            Button("Open Work") {
                                store.selectedTab = .work
                            }
                            .accessibilityLabel("Open work tab")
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
        List(selection: Binding(
            get: { store.selectedConversationID },
            set: { selection in
                if let conversationID = selection {
                    Task { await store.selectConversation(conversationID) }
                }
            }
        )) {
            ForEach(store.conversations) { conversation in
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
                .tag(conversation.id)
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
                                TranscriptRow(item: item, workStore: workStore, toggleReasoning: {
                                    store.toggleReasoning(messageID: item.id)
                                }, loadMedia: { mediaID in
                                    await store.loadMedia(mediaID: mediaID)
                                })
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
        .onDisappear {
            // Popping back to the sidebar on compact width must clear the List
            // selection, otherwise re-tapping the same row never pushes the
            // detail column again.
            if horizontalSizeClass == .compact {
                store.clearSelection()
            }
        }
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
            if let attachmentSourceError {
                Text(attachmentSourceError)
                    .font(.footnote)
                    .foregroundStyle(.orange)
                    .accessibilityLabel(attachmentSourceError)
            }
            attachmentSection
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

    private var attachmentSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Button {
                    attachmentSourceError = nil
                    isDocumentImporterPresented = true
                } label: {
                    Label("Document", systemImage: "doc")
                }
                .buttonStyle(.bordered)
                .disabled(!store.attachmentsAvailable)

                Label("Photo", systemImage: "photo")
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .background(RoundedRectangle(cornerRadius: 8).strokeBorder(Color.accentColor.opacity(store.attachmentsAvailable ? 1 : 0.4)))
                    .foregroundStyle(store.attachmentsAvailable ? Color.accentColor : Color.secondary)
                    .derbyPhotosPickerSource(selection: $selectedPhotoItem, destinationURL: { attachmentPreparationURL(for: .photo) }) { result in
                        handleAttachmentSource(result)
                    }
                    .disabled(!store.attachmentsAvailable)

                Button {
                    attachmentSourceError = nil
                    isCameraPresented = true
                } label: {
                    Label("Camera", systemImage: "camera")
                }
                .buttonStyle(.bordered)
                .disabled(!store.attachmentsAvailable || !DerbyCameraPickerRepresentable.isSupported)

                Button {
                    attachmentSourceError = nil
                    isScannerPresented = true
                } label: {
                    Label("Scan", systemImage: "doc.text.viewfinder")
                }
                .buttonStyle(.bordered)
                .disabled(!store.attachmentsAvailable || !DerbyDocumentScannerRepresentable.isSupported)
            }

            if !store.composerAttachments.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach(store.composerAttachments, id: \.localID) { record in
                        HStack(alignment: .top, spacing: 10) {
                            VStack(alignment: .leading, spacing: 4) {
                                Text(record.attachment.filename)
                                    .font(.footnote.weight(.semibold))
                                Text("\(attachmentKindLabel(record.attachment.kind)) • \(attachmentStateLabel(record.state))")
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                            }
                            Spacer(minLength: 8)
                            if [.expired, .failed, .capability_unavailable].contains(record.state) {
                                Button("Retry") {
                                    Task { await store.retryAttachment(localID: record.localID) }
                                }
                                .buttonStyle(.bordered)
                                .font(.caption)
                            }
                            Button("Remove") {
                                Task { await store.removeAttachment(localID: record.localID) }
                            }
                            .buttonStyle(.borderless)
                            .font(.caption)
                        }
                        .padding(10)
                        .background(RoundedRectangle(cornerRadius: 12).fill(Color.secondary.opacity(0.08)))
                    }
                }
            }

            if let relayNotice = store.attachmentRelayNotice {
                Text(relayNotice)
                    .font(.caption)
                    .foregroundStyle(.secondary)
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

    @State private var settingsExpanded = false

    private var selectorSection: some View {
        DisclosureGroup("Settings", isExpanded: $settingsExpanded) {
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

    private func handleAttachmentSource(_ result: Result<DerbyFileBackedAttachmentSource, DerbyAttachmentSourceError>) {
        switch result {
        case .success(let prepared):
            attachmentSourceError = nil
            let draftKey = attachmentDraftBySourcePath.removeValue(forKey: prepared.sourceFileURL.path)
            let draftConversationID: String? = if let draftKey {
                draftKey.isEmpty ? nil : draftKey
            } else {
                store.selectedConversationID
            }
            Task { await store.addAttachmentSource(prepared.source, draftConversationID: draftConversationID) }
        case .failure(let error):
            attachmentSourceError = String(describing: error)
        }
    }

    private func attachmentPreparationURL(for source: AttachmentPreparationKind) -> URL {
        let root = (try? FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true)) ?? FileManager.default.temporaryDirectory
        let directory = root.appendingPathComponent("Derby/attachment-sources", isDirectory: true)
        let filename = UUID().uuidString.lowercased().replacingOccurrences(of: "-", with: "")
        let destination = directory.appendingPathComponent(filename).appendingPathExtension(source.fileExtension)
        if attachmentDraftBySourcePath.count >= 20, let oldest = attachmentDraftBySourcePath.keys.sorted().first {
            attachmentDraftBySourcePath.removeValue(forKey: oldest)
        }
        attachmentDraftBySourcePath[destination.path] = store.selectedConversationID ?? ""
        return destination
    }

    private func attachmentStateLabel(_ state: DerbyAttachmentTransferState) -> String {
        switch state {
        case .staged:
            return "staged"
        case .reserving:
            return "reserving"
        case .reserved:
            return "reserved"
        case .uploading:
            return "uploading"
        case .retry_waiting:
            return "waiting to retry"
        case .claimable:
            return "claimable"
        case .expired:
            return "expired"
        case .failed:
            return "failure"
        case .capability_unavailable:
            return "capability unavailable"
        case .submitted:
            return "submitted"
        }
    }

    private func attachmentKindLabel(_ kind: DerbyAttachmentSourceKind) -> String {
        switch kind {
        case .document:
            return "document"
        case .photo:
            return "photo"
        case .camera:
            return "camera"
        case .scanner:
            return "scanner"
        }
    }
}

private enum AttachmentPreparationKind {
    case document
    case photo
    case camera
    case scanner

    var fileExtension: String {
        switch self {
        case .document:
            return "bin"
        case .photo, .camera:
            return "jpg"
        case .scanner:
            return "pdf"
        }
    }
}

private struct TranscriptRow: View {
    let item: DerbyTranscriptItem
    let workStore: DerbyWorkStore
    let toggleReasoning: () -> Void
    let loadMedia: (String) async -> URL?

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
            if !item.attachments.isEmpty {
                VStack(alignment: .leading, spacing: 6) {
                    ForEach(item.attachments) { attachment in
                        Label {
                            Text("\(attachment.filename) • \(ByteCountFormatter.string(fromByteCount: attachment.sizeBytes, countStyle: .file))")
                                .font(.caption)
                        } icon: {
                            Image(systemName: "paperclip")
                        }
                    }
                }
            }
            if let text = item.markdownText, !text.isEmpty {
                MarkdownBlock(markdown: text)
            }
            if let generatedUI = item.generatedUI {
                GeneratedUIBlockView(ui: generatedUI, workStore: workStore, generatedUIIsHistorical: item.generatedUIIsHistorical, loadMedia: loadMedia)
            } else if !item.mediaReferences.isEmpty {
                ForEach(item.mediaReferences) { reference in
                    MediaReferenceView(reference: reference, loadMedia: loadMedia)
                }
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
        if let generatedUI = item.generatedUI {
            parts.append(generatedUISummary(for: generatedUI.root))
        }
        parts.append(contentsOf: item.toolCalls.map { "Tool \($0.name), \($0.summary), status \($0.status)" })
        parts.append(contentsOf: item.attachments.map { "Attachment \($0.filename)" })
        parts.append(contentsOf: item.mediaReferences.map { $0.altText })
        return parts.filter { !$0.isEmpty }.joined(separator: ". ")
    }

    private func generatedUISummary(for node: DerbyGeneratedUINode) -> String {
        var parts: [String] = []
        if let text = node.text, !text.isEmpty { parts.append(text) }
        if let label = node.label, !label.isEmpty { parts.append(label) }
        if let title = node.title, !title.isEmpty { parts.append(title) }
        if let description = node.description, !description.isEmpty { parts.append(description) }
        if let child = node.child {
            parts.append(generatedUISummary(for: child))
        }
        for child in node.children {
            parts.append(generatedUISummary(for: child))
        }
        return parts.filter { !$0.isEmpty }.joined(separator: ". ")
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

private struct GeneratedUIBlockView: View {
    let ui: DerbyGeneratedUI
    let workStore: DerbyWorkStore
    let generatedUIIsHistorical: Bool
    let loadMedia: (String) async -> URL?

    var body: some View {
        GeneratedUINodeView(node: ui.root, workStore: workStore, generatedUIIsHistorical: generatedUIIsHistorical, loadMedia: loadMedia)
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 12).fill(Color.secondary.opacity(0.06)))
    }
}

private struct GeneratedUINodeView: View {
    let node: DerbyGeneratedUINode
    let workStore: DerbyWorkStore
    let generatedUIIsHistorical: Bool
    let loadMedia: (String) async -> URL?
    @State private var isExpanded = false

    var body: some View {
        content
            .onAppear {
                if !isExpanded {
                    isExpanded = node.defaultOpen ?? false
                }
            }
    }

    @ViewBuilder
    private var content: some View {
        switch node.kind {
        case .text:
            if let text = node.text {
                Text(text)
                    .font(.footnote)
                    .foregroundStyle(textToneColor)
                    .textSelection(.enabled)
            }
        case .heading:
            if let text = node.text {
                Text(text)
                    .font(headingFont)
            }
        case .keyValue:
            VStack(alignment: .leading, spacing: 6) {
                ForEach(Array(node.keyValueEntries.enumerated()), id: \.offset) { item in
                    let entry = item.element
                    HStack(alignment: .top) {
                        Text(entry.key)
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.secondary)
                        Spacer(minLength: 12)
                        Text(entry.value)
                            .font(entry.emphasis == .strong ? .footnote.weight(.semibold) : .footnote)
                            .foregroundStyle(entry.emphasis == .muted ? .secondary : .primary)
                            .multilineTextAlignment(.trailing)
                            .textSelection(.enabled)
                    }
                }
            }
        case .progress:
            VStack(alignment: .leading, spacing: 6) {
                if let label = node.label, !label.isEmpty {
                    Text(label)
                        .font(.footnote.weight(.semibold))
                }
                ProgressView(value: node.value ?? 0)
                if let detail = node.detail, !detail.isEmpty {
                    Text(detail)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }
        case .choices:
            VStack(alignment: .leading, spacing: 6) {
                if let label = node.label, !label.isEmpty {
                    Text(label)
                        .font(.footnote.weight(.semibold))
                }
                ForEach(Array(node.options.enumerated()), id: \.offset) { item in
                    let option = item.element
                    VStack(alignment: .leading, spacing: 2) {
                        Label(option.label, systemImage: option.selected == true ? "checkmark.circle.fill" : "circle")
                            .font(.footnote)
                        if let description = option.description, !description.isEmpty {
                            Text(description)
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                    }
                }
            }
        case .actionRequest:
            VStack(alignment: .leading, spacing: 6) {
                if let title = node.title, !title.isEmpty {
                    Text(title)
                        .font(.footnote.weight(.semibold))
                }
                if let description = node.description, !description.isEmpty {
                    Text(description)
                        .font(.footnote)
                }
                if let request = node.request {
                    Text(requestSummary(request))
                        .font(.caption.monospaced())
                        .textSelection(.enabled)
                    Text(generatedUIIsHistorical ? "This request is from conversation history and is read-only." : "Action requests are preview-only here. Review them in Work.")
                        .font(.caption)
                        .foregroundStyle(.secondary)

                    if generatedUIIsHistorical == false,
                       let typedRequest = try? request.asApprovalRequestInput() {
                        let alreadyRequested = workStore.hasActiveApprovalRequest(typedRequest)
                        Button(alreadyRequested ? "Approval requested" : (node.confirmLabel ?? "Request approval")) {
                            Task { await workStore.requestApproval(typedRequest) }
                        }
                        .buttonStyle(.bordered)
                        .disabled(alreadyRequested || workStore.approvalMutationInFlight)
                    }
                }
                if generatedUIIsHistorical == false, node.request == nil {
                    Text("No request payload available.")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 10).strokeBorder(Color.secondary.opacity(0.2)))
        case .imageRef, .audioRef, .videoRef:
            if let mediaID = node.mediaID, let altText = node.altText {
                MediaReferenceView(reference: DerbyMediaRenderReference(kind: node.kind.rawValue, mediaID: mediaID, altText: altText, caption: node.caption), loadMedia: loadMedia)
            }
        case .verticalStack:
            VStack(alignment: .leading, spacing: stackSpacing) {
                ForEach(Array(node.children.enumerated()), id: \.offset) { item in
                    GeneratedUINodeView(node: item.element, workStore: workStore, generatedUIIsHistorical: generatedUIIsHistorical, loadMedia: loadMedia)
                }
            }
        case .horizontalStack:
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(alignment: .top, spacing: stackSpacing) {
                    ForEach(Array(node.children.enumerated()), id: \.offset) { item in
                        GeneratedUINodeView(node: item.element, workStore: workStore, generatedUIIsHistorical: generatedUIIsHistorical, loadMedia: loadMedia)
                    }
                }
            }
        case .toggleDisplay:
            if let child = node.child {
                DisclosureGroup(isExpanded: $isExpanded) {
                    GeneratedUINodeView(node: child, workStore: workStore, generatedUIIsHistorical: generatedUIIsHistorical, loadMedia: loadMedia)
                        .padding(.top, 6)
                } label: {
                    Text(node.label ?? "Details")
                        .font(.footnote.weight(.semibold))
                }
            }
        case .gauge:
            VStack(alignment: .leading, spacing: 6) {
                if let label = node.label, !label.isEmpty {
                    Text(label)
                        .font(.footnote.weight(.semibold))
                }
                ProgressView(value: gaugeProgress)
                Text(gaugeValueText)
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        case .divider:
            Divider()
        case .spacer:
            Color.clear.frame(height: spacerHeight)
        }
    }

    private var headingFont: Font {
        switch node.level ?? 2 {
        case 1: return .title3.weight(.bold)
        case 2: return .headline
        default: return .subheadline.weight(.semibold)
        }
    }

    private var textToneColor: Color {
        switch node.tone {
        case .success: return .green
        case .warning: return .orange
        case .danger: return .red
        case .muted: return .secondary
        default: return .primary
        }
    }

    private var stackSpacing: CGFloat {
        switch node.gap {
        case .some(.none): return 0
        case .some(.xs): return 4
        case .some(.sm): return 8
        case .some(.md): return 12
        case .some(.lg): return 16
        case Optional.none: return 10
        }
    }

    private var spacerHeight: CGFloat {
        switch node.spacerSize {
        case .xs: return 4
        case .sm: return 8
        case .md: return 16
        case .lg: return 24
        default: return 12
        }
    }

    private var gaugeProgress: Double {
        guard let value = node.value, let minimum = node.minimum, let maximum = node.maximum, maximum > minimum else { return 0 }
        return (value - minimum) / (maximum - minimum)
    }

    private var gaugeValueText: String {
        guard let value = node.value else { return "" }
        switch node.gaugeFormat {
        case .percent:
            return NumberFormatter.localizedString(from: NSNumber(value: value), number: .percent)
        default:
            return NumberFormatter.localizedString(from: NSNumber(value: value), number: .decimal)
        }
    }

    private func requestSummary(_ request: DerbyGeneratedUIActionRequest) -> String {
        var parts = [
            "operation=\(request.operationKind.rawValue)",
            "project_id=\(request.projectID)",
        ]
        switch request.operationKind {
        case .sourceEdit:
            parts.append("path=\(request.path ?? "")")
            parts.append("original_sha256=\(request.originalSHA256 ?? "")")
            parts.append("new_text=\(request.newText ?? "")")
        case .gitStage, .gitUnstage:
            parts.append("paths=[\((request.paths ?? []).joined(separator: ", "))]")
            parts.append("expected_head_sha=\(request.expectedHeadSHA ?? "")")
        case .gitCommit:
            parts.append("expected_head_sha=\(request.expectedHeadSHA ?? "")")
            parts.append("message=\(request.message ?? "")")
        }
        parts.append(contextSummary(request.context))
        return parts.joined(separator: " ")
    }

    private func contextSummary(_ context: DerbyGeneratedUIApprovalContext) -> String {
        switch context.requestSource {
        case .owner:
            return "context={request_source=owner}"
        case .job:
            if let messageID = context.messageID {
                return "context={request_source=job job_id=\(context.jobID) message_id=\(messageID)}"
            }
            return "context={request_source=job job_id=\(context.jobID)}"
        case .generatedUI:
            return "context={request_source=generated_ui job_id=\(context.jobID) message_id=\(context.messageID ?? "")}"
        }
    }
}

private struct MediaReferenceView: View {
    let reference: DerbyMediaRenderReference
    let loadMedia: (String) async -> URL?
    @State private var url: URL?
    @State private var loadFailed = false

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if let url {
                switch reference.kind {
                case "image_ref":
                    if let image = Self.thumbnail(at: url) {
                        Image(uiImage: image)
                            .resizable()
                            .scaledToFit()
                            .frame(maxHeight: 320)
                    } else {
                        Text(reference.altText)
                    }
                case "video_ref":
                    DerbyVideoPlaybackView(url: url)
                case "audio_ref":
                    Button {
                        DerbyAudioPlayback.shared.play(url: url)
                    } label: {
                        Label("Play audio", systemImage: "play.circle")
                    }
                    .buttonStyle(.bordered)
                default:
                    Text(reference.altText)
                }
            } else if loadFailed {
                Label("Media unavailable", systemImage: "exclamationmark.triangle")
                    .foregroundStyle(.secondary)
            } else {
                ProgressView("Loading media")
            }
            if let caption = reference.caption, !caption.isEmpty {
                Text(caption)
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        }
        .task {
            guard url == nil, !loadFailed else { return }
            url = await loadMedia(reference.mediaID)
            loadFailed = url == nil
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel(reference.altText)
    }

    private static func thumbnail(at url: URL) -> UIImage? {
        guard let source = CGImageSourceCreateWithURL(url as CFURL, nil) else { return nil }
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: 1_280,
            kCGImageSourceShouldCacheImmediately: false,
        ]
        guard let image = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary) else { return nil }
        return UIImage(cgImage: image)
    }
}

private struct DerbyVideoPlaybackView: View {
    @State private var player: AVPlayer

    init(url: URL) {
        _player = State(initialValue: AVPlayer(url: url))
    }

    var body: some View {
        VideoPlayer(player: player)
            .frame(minHeight: 220, maxHeight: 320)
            .onDisappear { player.pause() }
    }
}

private final class DerbyAudioPlayback: NSObject, AVAudioPlayerDelegate {
    static let shared = DerbyAudioPlayback()
    private var player: AVAudioPlayer?

    func play(url: URL) {
        player = try? AVAudioPlayer(contentsOf: url)
        player?.delegate = self
        player?.play()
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
