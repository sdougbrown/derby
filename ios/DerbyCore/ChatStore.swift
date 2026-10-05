import Combine
import CryptoKit
import Darwin
import Foundation
#if canImport(UserNotifications)
import UserNotifications
#endif

protocol DerbyConversationTransport: DerbyJobTransport {
    func listRuntimeCapabilities() async throws -> DerbyItemsView<DerbyRuntimeCapabilityView>
    func listRunPresets(pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyRunPresetView>
    func listConversations(pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyConversationView>
    func createConversation(title: String?, selection: DerbyConversationSelectionView, idempotencyKey: String?) async throws -> DerbyConversationView
    func renameConversation(conversationID: String, title: String) async throws -> DerbyConversationView
    func deleteConversation(conversationID: String) async throws
    func getConversation(conversationID: String) async throws -> DerbyConversationView
    func listConversationMessages(conversationID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyMessageView>
    func listConversationJobs(conversationID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyJobView>
    func createConversationJob(conversationID: String, prompt: String?, attachments: [String], overrides: DerbyCreateJobOverridesBody?, idempotencyKey: String?) async throws -> DerbyJobView
    func cancelJob(jobID: String, idempotencyKey: String?) async throws -> DerbyJobView
    func retryJob(jobID: String, idempotencyKey: String?) async throws -> DerbyJobView
    func createConversationFork(conversationID: String, request: DerbyCreateForkRequestBody, idempotencyKey: String?) async throws -> DerbyForkResultView
    func previewConversationPromotion(conversationID: String, objective: String, selection: DerbyConversationSelectionView, messageIDs: [String]?) async throws -> DerbyPromotionPreviewView
    func createConversationPromotion(conversationID: String, objective: String, selection: DerbyConversationSelectionView, contextSHA256: String, idempotencyKey: String?) async throws -> DerbyPromotionResultView
}

extension DerbyAPIClient: DerbyConversationTransport {}

public protocol DerbyCompletionNotifying: AnyObject {
    func notifyCompletion(conversationTitle: String, jobID: String, state: String)
}

public final class DerbyNoopCompletionNotifier: DerbyCompletionNotifying {
    public init() {}
    public func notifyCompletion(conversationTitle: String, jobID: String, state: String) {}
}

#if canImport(UserNotifications)
public final class DerbyLocalCompletionNotifier: DerbyCompletionNotifying {
    public static let shared = DerbyLocalCompletionNotifier()
    private let center: UNUserNotificationCenter

    public init(center: UNUserNotificationCenter = .current()) {
        self.center = center
    }

    public func requestAuthorization() async {
        _ = try? await center.requestAuthorization(options: [.alert, .sound])
    }

    public func notifyCompletion(conversationTitle _: String, jobID: String, state: String) {
        let content = UNMutableNotificationContent()
        content.title = "Derby job update"
        content.body = state == "completed" ? "A job completed." : "A job ended with state \(state)."
        content.sound = .default
        let request = UNNotificationRequest(identifier: "derby-\(jobID)", content: content, trigger: nil)
        center.add(request)
    }
}
#endif

public enum DerbyAppTab: Hashable, Sendable {
    case home
    case chat
    case work
}

public enum DerbyViewPhase: Equatable, Sendable {
    case idle
    case loading
    case loaded
    case empty
    case failed(String)
}

public struct DerbySelectorOption: Identifiable, Equatable, Sendable {
    public let id: String
    public let title: String
    public let subtitle: String?
    public let disabledReason: String?

    public init(id: String, title: String, subtitle: String? = nil, disabledReason: String? = nil) {
        self.id = id
        self.title = title
        self.subtitle = subtitle
        self.disabledReason = disabledReason
    }
}

public struct DerbyConversationRow: Identifiable, Equatable, Sendable {
    public let id: String
    public let title: String
    public let subtitle: String
    public let unreadCount: Int
    public let hasActiveJob: Bool
    public let isProvisional: Bool
    public let accessibilityLabel: String

    public init(id: String, title: String, subtitle: String, unreadCount: Int, hasActiveJob: Bool, isProvisional: Bool, accessibilityLabel: String) {
        self.id = id
        self.title = title
        self.subtitle = subtitle
        self.unreadCount = unreadCount
        self.hasActiveJob = hasActiveJob
        self.isProvisional = isProvisional
        self.accessibilityLabel = accessibilityLabel
    }
}

public struct DerbyToolRenderState: Identifiable, Equatable, Sendable {
    public let id: String
    public var name: String
    public var summary: String
    public var status: String

    public init(id: String, name: String, summary: String, status: String) {
        self.id = id
        self.name = name
        self.summary = summary
        self.status = status
    }
}

public struct DerbyMediaRenderReference: Identifiable, Equatable, Sendable {
    public let id: String
    public let kind: String
    public let mediaID: String
    public let altText: String
    public let caption: String?

    public init(kind: String, mediaID: String, altText: String, caption: String? = nil) {
        self.id = "\(kind)-\(mediaID)"
        self.kind = kind
        self.mediaID = mediaID
        self.altText = altText
        self.caption = caption
    }
}

public struct DerbyTranscriptItem: Identifiable, Equatable, Sendable {
    public enum Role: String, Sendable {
        case user
        case assistant
        case status
    }

    public let id: String
    public let conversationID: String
    public var jobID: String?
    public var role: Role
    public var createdAt: String
    public var markdownText: String?
    public var reasoningSummary: String?
    public var reasoningExpanded: Bool
    public var toolCalls: [DerbyToolRenderState]
    public var statusCode: String?
    public var attachments: [DerbyAttachmentSnapshot]
    public var mediaReferences: [DerbyMediaRenderReference]
    public var generatedUI: DerbyGeneratedUI?
    public var generatedUIIsHistorical: Bool

    public init(id: String, conversationID: String, jobID: String?, role: Role, createdAt: String, markdownText: String? = nil, reasoningSummary: String? = nil, reasoningExpanded: Bool = false, toolCalls: [DerbyToolRenderState] = [], statusCode: String? = nil, attachments: [DerbyAttachmentSnapshot] = [], mediaReferences: [DerbyMediaRenderReference] = [], generatedUI: DerbyGeneratedUI? = nil, generatedUIIsHistorical: Bool = false) {
        self.id = id
        self.conversationID = conversationID
        self.jobID = jobID
        self.role = role
        self.createdAt = createdAt
        self.markdownText = markdownText
        self.reasoningSummary = reasoningSummary
        self.reasoningExpanded = reasoningExpanded
        self.toolCalls = toolCalls
        self.statusCode = statusCode
        self.attachments = attachments
        self.mediaReferences = mediaReferences
        self.generatedUI = generatedUI
        self.generatedUIIsHistorical = generatedUIIsHistorical
    }

    var hasVisibleContent: Bool {
        !(markdownText?.isEmpty ?? true) || !(reasoningSummary?.isEmpty ?? true) || !toolCalls.isEmpty || statusCode != nil || !attachments.isEmpty || !mediaReferences.isEmpty || generatedUI != nil
    }
}

public struct DerbyComposerState: Equatable, Sendable {
    public var presetOptions: [DerbySelectorOption]
    public var backendOptions: [DerbySelectorOption]
    public var profileOptions: [DerbySelectorOption]
    public var modelOptions: [DerbySelectorOption]
    public var reasoningOptions: [DerbySelectorOption]
    public var selectedPresetID: String
    public var selectedBackendID: String
    public var selectedProfileID: String?
    public var selectedModelID: String?
    public var selectedReasoningLevel: String?
    public var projectID: String
    public var lockDescription: String?
    public var summary: String
    public var canSend: Bool
    public var requiresFork: Bool
    public var canFork: Bool
    public var canPromote: Bool
    public var modelSwitchAllowed: Bool
    public var reasoningSwitchAllowed: Bool
    public var canCancelActiveJob: Bool
    public var canRetryLatestJob: Bool
    public var validationMessage: String?

    static let empty = DerbyComposerState(presetOptions: [], backendOptions: [], profileOptions: [], modelOptions: [], reasoningOptions: [], selectedPresetID: "", selectedBackendID: "", selectedProfileID: nil, selectedModelID: nil, selectedReasoningLevel: nil, projectID: "", lockDescription: nil, summary: "No preset selected", canSend: false, requiresFork: false, canFork: false, canPromote: false, modelSwitchAllowed: false, reasoningSwitchAllowed: false, canCancelActiveJob: false, canRetryLatestJob: false, validationMessage: nil)
}

public struct DerbyPromotionPreviewState: Equatable, Sendable {
    public enum Phase: Equatable, Sendable {
        case idle
        case loading
        case ready
        case failed(String)
    }

    public var phase: Phase
    public var objective: String
    public var presetID: String
    public var projectID: String
    public var excerptMarkdown: String?
    public var contextSHA256: String?
    public var sourceConversationID: String?
    public var sourceJobIDs: [String]
    public var projectSummary: String?

    static let empty = DerbyPromotionPreviewState(phase: .idle, objective: "", presetID: "", projectID: "", excerptMarkdown: nil, contextSHA256: nil, sourceConversationID: nil, sourceJobIDs: [], projectSummary: nil)
}

private struct DraftSelection: Equatable {
    var presetID: String
    var projectID: String?
    var agentProfile: String?
    var model: String?
    var reasoningLevel: String?
}

private struct ThreadState {
    var conversation: DerbyConversationView
    var transcript: [DerbyTranscriptItem] = []
    var jobs: [String: DerbyJobView] = [:]
    var hasLoadedHistory = false
    var historyError: String?
    var lastViewedUpdatedAt: String?
    var notifiedTerminalJobs: Set<String> = []
    var unreadJobIDs: Set<String> = []
    var assistantMessageIDByJobID: [String: String] = [:]
    var reasoningActiveJobIDs: Set<String> = []
    var isProvisional = false
}

private struct UnavailableConversationTransport: DerbyConversationTransport {
    func listRuntimeCapabilities() async throws -> DerbyItemsView<DerbyRuntimeCapabilityView> { throw DerbyTransportError.invalidEndpoint }
    func listRunPresets(pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyRunPresetView> { throw DerbyTransportError.invalidEndpoint }
    func listConversations(pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyConversationView> { throw DerbyTransportError.invalidEndpoint }
    func createConversation(title: String?, selection: DerbyConversationSelectionView, idempotencyKey: String?) async throws -> DerbyConversationView { throw DerbyTransportError.invalidEndpoint }
    func renameConversation(conversationID: String, title: String) async throws -> DerbyConversationView { throw DerbyTransportError.invalidEndpoint }
    func deleteConversation(conversationID: String) async throws { throw DerbyTransportError.invalidEndpoint }
    func getConversation(conversationID: String) async throws -> DerbyConversationView { throw DerbyTransportError.invalidEndpoint }
    func listConversationMessages(conversationID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyMessageView> { throw DerbyTransportError.invalidEndpoint }
    func listConversationJobs(conversationID: String, pageSize: Int?, pageToken: String?) async throws -> DerbyListView<DerbyJobView> { throw DerbyTransportError.invalidEndpoint }
    func createConversationJob(conversationID: String, prompt: String?, attachments: [String], overrides: DerbyCreateJobOverridesBody?, idempotencyKey: String?) async throws -> DerbyJobView { throw DerbyTransportError.invalidEndpoint }
    func cancelJob(jobID: String, idempotencyKey: String?) async throws -> DerbyJobView { throw DerbyTransportError.invalidEndpoint }
    func retryJob(jobID: String, idempotencyKey: String?) async throws -> DerbyJobView { throw DerbyTransportError.invalidEndpoint }
    func createConversationFork(conversationID: String, request: DerbyCreateForkRequestBody, idempotencyKey: String?) async throws -> DerbyForkResultView { throw DerbyTransportError.invalidEndpoint }
    func previewConversationPromotion(conversationID: String, objective: String, selection: DerbyConversationSelectionView, messageIDs: [String]?) async throws -> DerbyPromotionPreviewView { throw DerbyTransportError.invalidEndpoint }
    func createConversationPromotion(conversationID: String, objective: String, selection: DerbyConversationSelectionView, contextSHA256: String, idempotencyKey: String?) async throws -> DerbyPromotionResultView { throw DerbyTransportError.invalidEndpoint }
    func fetchJobSnapshot(jobID: String) async throws -> AuthoritativeJobSnapshot { throw DerbyTransportError.invalidEndpoint }
    func streamJobEvents(jobID: String, lastEventID: String?) -> AsyncThrowingStream<DerbyEvent, Error> { AsyncThrowingStream { $0.finish(throwing: DerbyTransportError.invalidEndpoint) } }
}

@MainActor
public final class DerbyChatStore: ObservableObject {
    @Published public private(set) var phase: DerbyViewPhase = .idle
    @Published public private(set) var detailPhase: DerbyViewPhase = .idle
    @Published public private(set) var conversations: [DerbyConversationRow] = []
    @Published public private(set) var transcript: [DerbyTranscriptItem] = []
    @Published public private(set) var composer = DerbyComposerState.empty
    @Published public private(set) var promotionPreview = DerbyPromotionPreviewState.empty
    @Published public private(set) var promotionPresetOptions: [DerbySelectorOption] = []
    @Published public private(set) var composerAttachments: [DerbyAttachmentTransferRecord] = []
    @Published public private(set) var loadedMediaURLs: [String: URL] = [:]
    @Published public var selectedTab: DerbyAppTab = .chat
    @Published public var selectedConversationID: String?
    @Published public var draftPrompt = "" {
        didSet {
            guard draftPrompt != oldValue else { return }
            composer = currentComposerState(for: currentConversation())
        }
    }
    @Published public private(set) var bannerError: String?
    @Published public private(set) var homeBadgeCount = 0
    @Published public private(set) var chatBadgeCount = 0

    private let transport: DerbyConversationTransport
    private let attachmentManager: DerbyAttachmentManaging?
    private let mediaTransport: DerbyMediaTransport?
    private let notifier: DerbyCompletionNotifying
    private let idGenerator: () -> String
    private let now: () -> Date

    private var capabilities: [String: DerbyRuntimeCapabilityView] = [:]
    private var presets: [String: DerbyRunPresetView] = [:]
    private var threads: [String: ThreadState] = [:]
    private var orderedConversationIDs: [String] = []
    private var reconcilers: [String: DerbyJobReconciler] = [:]
    private var draftSelectionByConversationID: [String: DraftSelection] = [:]
    private var draftSelectionForNewChat: DraftSelection?
    private var attachmentRecordsByLocalID: [String: DerbyAttachmentTransferRecord] = [:]
    private var mediaLoadTasks: [String: Task<URL?, Never>] = [:]
    private var previousSelectionBeforeProvisional: String?
    private var isForeground = true
    private var pendingDeepLinkConversationID: String?
    private var reloadGeneration = 0
    private var selectionGeneration = 0
    private var historyGenerationByConversationID: [String: Int] = [:]
    private var pendingForegroundNotifications: [(String, String, String)] = []
    private var reachabilityMonitor: DerbyReachabilityMonitor? = nil
    private var attachmentMonitorTask: Task<Void, Never>?
    private var attachmentResumeTask: Task<Void, Never>?

#if canImport(UserNotifications)
    public convenience init() {
        self.init(transport: UnavailableConversationTransport(), notifier: DerbyLocalCompletionNotifier.shared)
    }
#else
    public convenience init() {
        self.init(transport: UnavailableConversationTransport(), notifier: DerbyNoopCompletionNotifier())
    }
#endif

    public convenience init(endpoint: DerbyEndpoint, tokenStore: DerbyTokenStore = KeychainDerbyTokenStore()) throws {
        let client = try DerbyAPIClient(endpoint: endpoint, tokenStore: tokenStore)
        let attachmentCoordinator = try DerbyBackgroundUploadCoordinator(endpoint: endpoint, tokenStore: tokenStore, stateDirectory: Self.defaultAttachmentStateDirectory())
#if canImport(UserNotifications)
        self.init(transport: client, attachmentManager: attachmentCoordinator, automaticallyMonitorAttachments: true, notifier: DerbyLocalCompletionNotifier.shared)
#else
        self.init(transport: client, attachmentManager: attachmentCoordinator, automaticallyMonitorAttachments: true, notifier: DerbyNoopCompletionNotifier())
#endif
    }

    init(transport: DerbyConversationTransport, attachmentManager: DerbyAttachmentManaging? = nil, automaticallyMonitorAttachments: Bool = false, notifier: DerbyCompletionNotifying, idGenerator: @escaping () -> String = { UUID().uuidString.lowercased().replacingOccurrences(of: "-", with: "") }, now: @escaping () -> Date = Date.init) {
        self.transport = transport
        self.attachmentManager = attachmentManager
        self.mediaTransport = transport as? DerbyMediaTransport
        self.notifier = notifier
        self.idGenerator = idGenerator
        self.now = now
        startReachabilityMonitoring()
        if automaticallyMonitorAttachments { startAttachmentMonitoring() }
    }

    public func reload() async {
        reloadGeneration &+= 1
        let requestGeneration = reloadGeneration
        phase = .loading
        detailPhase = .idle
        bannerError = nil
        await refreshAttachmentTransfers(clearBanner: false)
        do {
            let capabilityResult = try await transport.listRuntimeCapabilities()
            let presetItems = try await fetchAllPages { pageSize, pageToken in
                try await transport.listRunPresets(pageSize: pageSize, pageToken: pageToken)
            }
            let conversationItems = try await fetchAllPages { pageSize, pageToken in
                try await transport.listConversations(pageSize: pageSize, pageToken: pageToken)
            }
            guard requestGeneration == reloadGeneration else { return }

            capabilities = Dictionary<String, DerbyRuntimeCapabilityView>(uniqueKeysWithValues: capabilityResult.items.map { ($0.backendKind, $0) })
            presets = Dictionary(uniqueKeysWithValues: presetItems.map { preset in (preset.id, preset) })
            mergeConversations(conversationItems)
            if orderedConversationIDs.isEmpty {
                phase = .empty
                selectedConversationID = nil
            } else {
                phase = .loaded
                if let pending = pendingDeepLinkConversationID, threads[pending] != nil {
                    selectedConversationID = pending
                    pendingDeepLinkConversationID = nil
                } else if selectedConversationID == nil || threads[selectedConversationID!] == nil {
                    selectedConversationID = orderedConversationIDs.first
                }
            }
            refreshPublishedState()
            bootstrapReconcilers()
            if let selectedConversationID {
                await selectConversation(selectedConversationID)
            }
        } catch {
            guard requestGeneration == reloadGeneration else { return }
            phase = .failed(Self.describe(error))
            detailPhase = .failed(Self.describe(error))
            bannerError = Self.describe(error)
            refreshPublishedState()
        }
    }

    public func createNewChat() async {
        guard !threads.values.contains(where: { thread in thread.isProvisional }) else { return }
        let selection = normalizedDraftSelection(for: nil)
        guard !selection.presetID.isEmpty else {
            bannerError = "No compatible preset is available."
            refreshPublishedState()
            return
        }
        let provisionalID = "local_\(idGenerator())"
        previousSelectionBeforeProvisional = selectedConversationID
        do {
            try await attachmentManager?.reassignDraft(from: nil, to: provisionalID)
            await refreshAttachmentTransfers(clearBanner: false)
        } catch {
            bannerError = Self.describe(error)
            refreshPublishedState()
            return
        }
        let provisional = provisionalConversation(id: provisionalID, selection: selection)
        threads[provisionalID] = ThreadState(conversation: provisional, isProvisional: true)
        orderedConversationIDs.insert(provisionalID, at: 0)
        draftPrompt = ""
        selectedConversationID = provisionalID
        detailPhase = .loading
        refreshPublishedState()

        do {
            let conversation = try await transport.createConversation(title: provisional.title, selection: selection.asAPISelection, idempotencyKey: nextIdempotencyKey(prefix: "conversation"))
            let insertionIndex = orderedConversationIDs.firstIndex(of: provisionalID) ?? 0
            threads.removeValue(forKey: provisionalID)
            orderedConversationIDs.removeAll { $0 == provisionalID || $0 == conversation.id }
            if var existing = threads[conversation.id] {
                existing.conversation = conversation
                existing.isProvisional = false
                threads[conversation.id] = existing
            } else {
                threads[conversation.id] = ThreadState(conversation: conversation)
            }
            orderedConversationIDs.insert(conversation.id, at: min(insertionIndex, orderedConversationIDs.count))
            try await attachmentManager?.reassignDraft(from: provisionalID, to: conversation.id)
            await refreshAttachmentTransfers(clearBanner: false)
            if selectedConversationID == provisionalID {
                selectedConversationID = conversation.id
            }
            phase = .loaded
            detailPhase = .loaded
            refreshPublishedState()
            if selectedConversationID == conversation.id {
                await loadConversationHistory(conversationID: conversation.id, markViewed: true)
            }
        } catch {
            threads.removeValue(forKey: provisionalID)
            orderedConversationIDs.removeAll { $0 == provisionalID }
            do {
                try await attachmentManager?.reassignDraft(from: provisionalID, to: nil)
                await refreshAttachmentTransfers(clearBanner: false)
            } catch {
                bannerError = Self.describe(error)
            }
            if selectedConversationID == provisionalID {
                selectedConversationID = previousSelectionBeforeProvisional
            }
            bannerError = Self.describe(error)
            phase = orderedConversationIDs.isEmpty ? .empty : .loaded
            detailPhase = selectedConversationID == nil ? .empty : .loaded
            refreshPublishedState()
        }
    }

    public func selectConversation(_ conversationID: String) async {
        guard threads[conversationID] != nil else {
            pendingDeepLinkConversationID = conversationID
            return
        }
        selectionGeneration &+= 1
        let requestGeneration = selectionGeneration
        if selectedConversationID != conversationID { draftPrompt = "" }
        selectedConversationID = conversationID
        promotionPreview = .empty
        if let thread = threads[conversationID], thread.isProvisional {
            detailPhase = .loading
            transcript = []
            refreshPublishedState()
            return
        }
        await loadConversationHistory(conversationID: conversationID, markViewed: true, requestGeneration: requestGeneration)
    }

    /// Clears the active selection so a compact-width split view can push the
    /// detail column again when the same row is tapped after navigating back.
    public func clearSelection() {
        selectionGeneration &+= 1
        selectedConversationID = nil
        transcript = []
        promotionPreview = .empty
        detailPhase = .empty
        refreshPublishedState()
    }

    public func renameConversation(_ conversationID: String, title: String) async {
        do {
            let conversation = try await transport.renameConversation(conversationID: conversationID, title: title)
            if var thread = threads[conversationID] {
                thread.conversation = conversation
                threads[conversationID] = thread
            }
            refreshPublishedState()
        } catch {
            bannerError = Self.describe(error)
            refreshPublishedState()
        }
    }

    public func deleteConversation(_ conversationID: String) async {
        do {
            try await transport.deleteConversation(conversationID: conversationID)
            threads.removeValue(forKey: conversationID)
            orderedConversationIDs.removeAll { $0 == conversationID }
            if selectedConversationID == conversationID {
                selectedConversationID = nil
                transcript = []
                detailPhase = .empty
            }
            refreshPublishedState()
        } catch {
            bannerError = Self.describe(error)
            refreshPublishedState()
        }
    }

    public func updatePrompt(_ value: String) {
        draftPrompt = value
    }

    public var attachmentsAvailable: Bool {
        attachmentManager != nil
    }

    public var attachmentRelayNotice: String? {
        guard let preset = presets[composer.selectedPresetID],
              let capability = capabilities[preset.backendKind],
              !capability.supports.attachments else { return nil }
        return "The selected runtime does not advertise attachment relay. Uploads can become claimable, but submission will return capability unavailable until the runtime exposes a versioned relay contract."
    }

    public func loadMedia(mediaID: String, range: String? = nil) async -> URL? {
        guard mediaID.range(of: "^(?:med|art)_[a-z0-9]{16,32}$", options: .regularExpression) != nil else { return nil }
        let loadKey = "\(mediaID)|\(range ?? "full")"
        if let existing = mediaLoadTasks[loadKey] { return await existing.value }
        let task = Task { [weak self] in
            await self?.downloadMedia(mediaID: mediaID, range: range)
        }
        mediaLoadTasks[loadKey] = task
        let result = await task.value
        mediaLoadTasks.removeValue(forKey: loadKey)
        return result
    }

    private func downloadMedia(mediaID: String, range: String?) async -> URL? {
        guard let mediaTransport else { return nil }
        let directory = Self.defaultAttachmentStateDirectory().appendingPathComponent("media-cache", isDirectory: true)
        let cacheName = range == nil ? mediaID : "\(mediaID)-range-\(idGenerator())"
        let destination = directory.appendingPathComponent(cacheName, isDirectory: false)
        do {
            try Self.ensurePrivateDirectory(directory)
            if range == nil,
               let cached = loadedMediaURLs[mediaID],
               Self.isSafeCachedMedia(cached) {
                return cached
            }
            let result: DerbyMediaDownloadResult
            if mediaID.hasPrefix("med_") {
                result = try await mediaTransport.getMedia(mediaID: mediaID, range: range, to: destination)
            } else {
                result = try await mediaTransport.getArtifact(artifactID: mediaID, range: range, to: destination)
            }
            guard Self.isRenderableMediaType(result.headers["content-type"]) else {
                try? FileManager.default.removeItem(at: destination)
                throw DerbyTransportError.invalidContentType
            }
            let finalURL = try Self.addMediaExtensionIfKnown(
                to: destination,
                contentType: result.headers["content-type"]
            )
            try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: finalURL.path)
            guard Self.isSafeCachedMedia(finalURL) else { throw DerbyTransportError.malformedResponse }
            if range == nil { loadedMediaURLs[mediaID] = finalURL }
            pruneMediaCache(in: directory, preserving: finalURL)
            return finalURL
        } catch {
            if range == nil { loadedMediaURLs.removeValue(forKey: mediaID) }
            return nil
        }
    }

    public func addAttachmentSource(_ source: DerbyAttachmentSource) async {
        await addAttachmentSource(source, draftConversationID: selectedConversationID)
    }

    public func addAttachmentSource(_ source: DerbyAttachmentSource, draftConversationID: String?) async {
        guard let attachmentManager else {
            bannerError = "Attachments are unavailable on this client."
            refreshPublishedState()
            return
        }
        defer { try? FileManager.default.removeItem(at: source.sourceFileURL) }
        guard attachmentRecordsByLocalID.values.filter({
            $0.attachment.draftConversationID == draftConversationID && $0.state != .submitted
        }).count < 10 else {
            bannerError = "A job can include at most 10 attachments."
            refreshPublishedState()
            return
        }
        let contextualSource = DerbyAttachmentSource(
            localID: source.localID,
            kind: source.kind,
            sourceFileURL: source.sourceFileURL,
            filename: source.filename,
            mediaType: source.mediaType,
            byteCount: source.byteCount,
            draftConversationID: draftConversationID
        )
        do {
            _ = try await attachmentManager.enqueue(source: contextualSource)
            await refreshAttachmentTransfers(clearBanner: false)
        } catch {
            bannerError = Self.describe(error)
            await refreshAttachmentTransfers(clearBanner: false)
        }
    }

    public func removeAttachment(localID: String) async {
        if let attachmentManager {
            do {
                try await attachmentManager.cancel(localID: localID)
            } catch {
                bannerError = Self.describe(error)
            }
        }
        await refreshAttachmentTransfers(clearBanner: false)
    }

    public func retryAttachment(localID: String) async {
        guard let attachmentManager else { return }
        do {
            try await attachmentManager.retry(localID: localID)
        } catch {
            bannerError = Self.describe(error)
        }
        await refreshAttachmentTransfers(clearBanner: false)
    }

    public func updatePreset(_ presetID: String) {
        var draft = normalizedDraftSelection(for: currentConversation())
        draft.presetID = presetID
        draft.agentProfile = nil
        draft.model = nil
        draft.reasoningLevel = nil
        storeDraftSelection(draft, for: currentConversation())
        refreshPublishedState()
    }

    public func updateBackend(_ backendID: String) {
        let choices = presets.values
            .filter { $0.backendKind == backendID }
            .sorted { presetRank($0) < presetRank($1) }
        guard let preset = choices.first(where: { capabilityUnavailableReason(for: capabilities[$0.backendKind], preset: $0) == nil }) else { return }
        updatePreset(preset.id)
    }

    public func updateProfile(_ profileID: String?) {
        var draft = normalizedDraftSelection(for: currentConversation())
        draft.agentProfile = profileID
        storeDraftSelection(draft, for: currentConversation())
        refreshPublishedState()
    }

    public func updateModel(_ modelID: String?) {
        var draft = normalizedDraftSelection(for: currentConversation())
        draft.model = modelID
        storeDraftSelection(draft, for: currentConversation())
        refreshPublishedState()
    }

    public func updateReasoning(_ reasoningLevel: String?) {
        var draft = normalizedDraftSelection(for: currentConversation())
        draft.reasoningLevel = reasoningLevel
        storeDraftSelection(draft, for: currentConversation())
        refreshPublishedState()
    }

    public func updateProjectID(_ projectID: String) {
        var draft = normalizedDraftSelection(for: currentConversation())
        let trimmed = projectID.trimmingCharacters(in: .whitespacesAndNewlines)
        draft.projectID = trimmed.isEmpty ? nil : trimmed
        storeDraftSelection(draft, for: currentConversation())
        refreshPublishedState()
    }

    public func toggleReasoning(messageID: String) {
        guard let conversationID = selectedConversationID, var thread = threads[conversationID], let index = thread.transcript.firstIndex(where: { $0.id == messageID }) else { return }
        thread.transcript[index].reasoningExpanded.toggle()
        threads[conversationID] = thread
        transcript = thread.transcript
    }

    public func sendPrompt() async {
        guard let conversation = currentConversation(), !currentThread().isProvisional else {
            bannerError = "Wait for Derby to finish creating the conversation before sending."
            refreshPublishedState()
            return
        }
        let composer = currentComposerState(for: conversation)
        guard composer.canSend else {
            bannerError = composer.validationMessage ?? "This conversation cannot send with the current settings."
            refreshPublishedState()
            return
        }
        let prompt = draftPrompt.trimmingCharacters(in: .whitespacesAndNewlines)
        let claimableAttachments = currentAttachmentRecords(for: conversation).filter { $0.state == .claimable }
        guard !prompt.isEmpty || !claimableAttachments.isEmpty else {
            bannerError = "Prompt or at least one claimable attachment is required."
            return
        }
        if !prompt.isEmpty, prompt.utf8.count > 1_048_576 {
            bannerError = "Prompt exceeds the Derby v1 limit."
            return
        }
        let draft = normalizedDraftSelection(for: conversation)
        let attachmentUploadIDs = claimableAttachments.compactMap(\.uploadID)
        guard attachmentUploadIDs.count == claimableAttachments.count,
              Set(attachmentUploadIDs).count == attachmentUploadIDs.count else {
            bannerError = "Attachment state is unavailable."
            return
        }
        do {
            let currentSelection = conversation.selection
            let modelOverride = currentSelection.model == draft.model ? nil : draft.model
            let reasoningOverride = currentSelection.reasoningLevel == draft.reasoningLevel ? nil : draft.reasoningLevel
            let overrides = (modelOverride != nil || reasoningOverride != nil) ? DerbyCreateJobOverridesBody(model: modelOverride, reasoningLevel: reasoningOverride) : nil
            let job = try await transport.createConversationJob(conversationID: conversation.id, prompt: prompt.isEmpty ? nil : prompt, attachments: attachmentUploadIDs, overrides: overrides, idempotencyKey: nextIdempotencyKey(prefix: "job"))
            if let attachmentManager, !claimableAttachments.isEmpty {
                do {
                    try await attachmentManager.markSubmitted(localIDs: claimableAttachments.map(\.localID))
                } catch {
                    bannerError = "Job started, but Derby could not finish local attachment cleanup."
                }
            }
            draftPrompt = ""
            mergeJob(job, conversationID: conversation.id)
            await refreshAttachmentTransfers(clearBanner: false)
            if selectedConversationID == conversation.id {
                await loadConversationHistory(conversationID: conversation.id, markViewed: true)
            }
            startReconcilerIfNeeded(jobID: job.id, conversationID: conversation.id)
            refreshPublishedState()
        } catch {
            bannerError = Self.describe(error)
            await refreshAttachmentTransfers(clearBanner: false)
            refreshPublishedState()
        }
    }

    public func cancelActiveJob() async {
        guard let conversation = currentConversation(), let jobID = currentThread().conversation.activeJobID else { return }
        do {
            let job = try await transport.cancelJob(jobID: jobID, idempotencyKey: nextIdempotencyKey(prefix: "cancel"))
            mergeJob(job, conversationID: conversation.id)
            refreshPublishedState()
        } catch {
            bannerError = Self.describe(error)
            refreshPublishedState()
        }
    }

    public func retryLatestJob() async {
        guard let conversation = currentConversation(), let jobID = currentThread().conversation.latestJobID else { return }
        do {
            let job = try await transport.retryJob(jobID: jobID, idempotencyKey: nextIdempotencyKey(prefix: "retry"))
            mergeJob(job, conversationID: conversation.id)
            startReconcilerIfNeeded(jobID: job.id, conversationID: conversation.id)
            refreshPublishedState()
        } catch {
            bannerError = Self.describe(error)
            refreshPublishedState()
        }
    }

    public func forkWithSettings() async {
        guard let conversation = currentConversation() else { return }
        let draft = normalizedDraftSelection(for: conversation)
        let preview = forkContext(for: currentThread())
        guard !preview.messageIDs.isEmpty else {
            bannerError = "Fork requires authoritative message history."
            refreshPublishedState()
            return
        }
        do {
            let context = DerbyForkContextBody(mode: preview.mode, messageIDs: preview.messageIDs, contextSHA256: preview.contextSHA256, messageCount: preview.messageCount, excerptMarkdown: preview.excerptMarkdown)
            let result = try await transport.createConversationFork(conversationID: conversation.id, request: DerbyCreateForkRequestBody(selection: draft.asAPISelection, context: context), idempotencyKey: nextIdempotencyKey(prefix: "fork"))
            upsertLinkedConversation(result.conversation)
            selectedConversationID = result.conversation.id
            draftSelectionByConversationID[result.conversation.id] = DraftSelection(selection: result.conversation.selection)
            refreshPublishedState()
            await loadConversationHistory(conversationID: result.conversation.id, markViewed: true)
        } catch {
            bannerError = Self.describe(error)
            refreshPublishedState()
        }
    }

    public func updatePromotionObjective(_ value: String) {
        invalidatePromotionPreview()
        promotionPreview.objective = value
    }

    public func updatePromotionPreset(_ presetID: String) {
        invalidatePromotionPreview()
        promotionPreview.presetID = presetID
    }

    public func updatePromotionProjectID(_ projectID: String) {
        invalidatePromotionPreview()
        promotionPreview.projectID = projectID
    }

    public func requestPromotionPreview() async {
        guard let conversation = currentConversation() else { return }
        let objective = promotionPreview.objective.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !objective.isEmpty, objective.count <= 8_192 else {
            promotionPreview.phase = .failed("Objective must contain 1 to 8192 characters.")
            return
        }
        let executePresetID = promotionPreview.presetID.isEmpty ? executePreset()?.id ?? "" : promotionPreview.presetID
        guard let executePreset = presets[executePresetID], executePreset.workflowKind == WorkflowKind.execute.rawValue,
              capabilityUnavailableReason(for: capabilities[executePreset.backendKind], preset: executePreset) == nil else {
            promotionPreview.phase = .failed("Choose an available execute preset.")
            return
        }
        let projectID = promotionPreview.projectID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard isValidProjectID(projectID) else {
            promotionPreview.phase = .failed("Enter a valid project ID.")
            return
        }
        let selection = DerbyConversationSelectionView(presetID: executePresetID, projectID: projectID.isEmpty ? nil : projectID, agentProfile: nil, model: nil, reasoningLevel: nil)
        promotionPreview.phase = .loading
        do {
            let preview = try await transport.previewConversationPromotion(conversationID: conversation.id, objective: objective, selection: selection, messageIDs: nil)
            promotionPreview = DerbyPromotionPreviewState(phase: .ready, objective: preview.objective, presetID: preview.selection.presetID, projectID: preview.selection.projectID ?? "", excerptMarkdown: preview.excerptMarkdown, contextSHA256: preview.contextSHA256, sourceConversationID: preview.sourceConversationID, sourceJobIDs: preview.sourceJobIDs, projectSummary: preview.projectSnapshot.projectID + " • tasks \(preview.projectSnapshot.taskCount ?? 0)")
        } catch {
            promotionPreview.phase = .failed(Self.describe(error))
        }
    }

    public func confirmPromotion() async {
        guard let conversation = currentConversation(),
              case .ready = promotionPreview.phase,
              promotionPreview.sourceConversationID == conversation.id,
              let contextSHA256 = promotionPreview.contextSHA256 else { return }
        let selection = DerbyConversationSelectionView(presetID: promotionPreview.presetID, projectID: promotionPreview.projectID.isEmpty ? nil : promotionPreview.projectID, agentProfile: nil, model: nil, reasoningLevel: nil)
        do {
            let result = try await transport.createConversationPromotion(conversationID: conversation.id, objective: promotionPreview.objective, selection: selection, contextSHA256: contextSHA256, idempotencyKey: nextIdempotencyKey(prefix: "promotion"))
            upsertLinkedConversation(result.conversation)
            selectedConversationID = result.conversation.id
            promotionPreview = .empty
            refreshPublishedState()
            await loadConversationHistory(conversationID: result.conversation.id, markViewed: true)
        } catch {
            promotionPreview.phase = .failed(Self.describe(error))
        }
    }

    public func setReachability(_ reachable: Bool) {
        for reconciler in reconcilers.values {
            Task { await reconciler.setReachability(reachable) }
        }
    }

    private func startReachabilityMonitoring() {
        let monitor = DerbyReachabilityMonitor()
        monitor.onChange = { [weak self] reachable in
            Task { @MainActor in
                self?.setReachability(reachable)
            }
        }
        monitor.start()
        reachabilityMonitor = monitor
    }

    private func startAttachmentMonitoring() {
        guard attachmentManager != nil, attachmentMonitorTask == nil else { return }
        attachmentMonitorTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 5_000_000_000)
                guard !Task.isCancelled, let self else { return }
                if self.isForeground {
                    await self.refreshAttachmentTransfers(clearBanner: false)
                }
            }
        }
    }

    public func setForeground(_ foreground: Bool) {
        isForeground = foreground
        if foreground {
            if let selectedConversationID, var thread = threads[selectedConversationID] {
                thread.conversation.unreadCount = 0
                thread.unreadJobIDs.removeAll()
                thread.lastViewedUpdatedAt = thread.conversation.updatedAt
                threads[selectedConversationID] = thread
            }
            for reconciler in reconcilers.values {
                Task { await reconciler.foreground() }
            }
            let pending = pendingForegroundNotifications
            pendingForegroundNotifications.removeAll()
            for (title, jobID, state) in pending {
                notifier.notifyCompletion(conversationTitle: title, jobID: jobID, state: state)
            }
            Task { await self.refreshAttachmentTransfers(clearBanner: false) }
            refreshPublishedState()
        }
    }

    public func open(url: URL) {
        let parts = url.pathComponents.filter { $0 != "/" }
        let conversationID: String? = if url.host == "chat" {
            parts.first
        } else if parts.first == "chat" {
            parts.dropFirst().first
        } else {
            nil
        }
        guard let conversationID else { return }
        selectedTab = .chat
        pendingDeepLinkConversationID = conversationID
        if threads[conversationID] != nil {
            Task { await selectConversation(conversationID) }
        }
    }

    private func bootstrapReconcilers() {
        for id in orderedConversationIDs {
            guard let thread = threads[id], let activeJobID = thread.conversation.activeJobID else { continue }
            startReconcilerIfNeeded(jobID: activeJobID, conversationID: id)
        }
    }

    private func startReconcilerIfNeeded(jobID: String, conversationID: String) {
        guard reconcilers[jobID] == nil else { return }
        let reconciler = DerbyJobReconciler(jobID: jobID, transport: transport) { [weak self] update in
            Task { @MainActor in
                self?.apply(update: update, conversationID: conversationID)
            }
        }
        reconcilers[jobID] = reconciler
        Task { await reconciler.start() }
    }

    private func apply(update: DerbyReconciliationUpdate, conversationID: String) {
        switch update {
        case let .snapshot(snapshot):
            apply(snapshot: snapshot, conversationID: conversationID)
        case let .event(event):
            apply(event: event, conversationID: conversationID)
        case let .streamLost(error):
            if selectedConversationID == conversationID {
                bannerError = Self.describe(error)
            }
        case .reachability:
            break
        }
        refreshPublishedState()
    }

    private func apply(snapshot: AuthoritativeJobSnapshot, conversationID: String) {
        guard var thread = threads[conversationID], let decoded = try? decode(snapshot.payload, as: DerbyJobView.self) else { return }
        mergeJob(decoded, thread: &thread)
        if ["completed", "failed", "cancelled", "recovered"].contains(decoded.state) {
            reconcilers.removeValue(forKey: decoded.id)
        }
        threads[conversationID] = thread
    }

    private func apply(event: DerbyEvent, conversationID: String) {
        guard var thread = threads[conversationID] else { return }
        switch event.type {
        case "answer.start":
            guard let messageID = event.payload["message_id"]?.string else { return }
            _ = assistantMessageID(for: event.jobID, messageID: messageID, thread: &thread, createdAt: event.occurredAt)
        case "answer.delta":
            guard let messageID = event.payload["message_id"]?.string, let delta = event.payload["delta"]?.string else { return }
            let itemID = assistantMessageID(for: event.jobID, messageID: messageID, thread: &thread, createdAt: event.occurredAt)
            thread.reasoningActiveJobIDs.remove(event.jobID)
            mutateTranscriptItem(in: &thread, itemID: itemID, conversationID: conversationID, role: .assistant, createdAt: event.occurredAt, jobID: event.jobID) { item in
                let previous = item.markdownText ?? ""
                if previous.utf8.count + delta.utf8.count <= 1_048_576 {
                    item.markdownText = previous + delta
                } else {
                    item.statusCode = "content_too_large"
                }
                if !(item.markdownText?.isEmpty ?? true) {
                    item.reasoningExpanded = false
                }
            }
        case "answer.end":
            thread.reasoningActiveJobIDs.remove(event.jobID)
        case "reasoning_summary.start":
            guard let messageID = event.payload["message_id"]?.string else { return }
            _ = assistantMessageID(for: event.jobID, messageID: messageID, thread: &thread, createdAt: event.occurredAt)
            thread.reasoningActiveJobIDs.insert(event.jobID)
        case "reasoning_summary.delta":
            guard let messageID = event.payload["message_id"]?.string, let delta = event.payload["delta"]?.string else { return }
            let itemID = assistantMessageID(for: event.jobID, messageID: messageID, thread: &thread, createdAt: event.occurredAt)
            let reasoningIsActive = thread.reasoningActiveJobIDs.contains(event.jobID)
            mutateTranscriptItem(in: &thread, itemID: itemID, conversationID: conversationID, role: .assistant, createdAt: event.occurredAt, jobID: event.jobID) { item in
                let previous = item.reasoningSummary ?? ""
                if previous.utf8.count + delta.utf8.count <= 262_144 {
                    item.reasoningSummary = previous + delta
                } else {
                    item.statusCode = "content_too_large"
                }
                if reasoningIsActive, item.markdownText?.isEmpty ?? true {
                    item.reasoningExpanded = true
                }
            }
        case "reasoning_summary.end":
            thread.reasoningActiveJobIDs.remove(event.jobID)
        case "tool.start":
            guard let toolID = event.payload["tool_call_id"]?.string, let name = event.payload["tool_name"]?.string, let summary = event.payload["summary"]?.string else { return }
            let itemID = assistantMessageID(for: event.jobID, messageID: thread.assistantMessageIDByJobID[event.jobID] ?? "assistant_\(event.jobID)", thread: &thread, createdAt: event.occurredAt)
            mutateTranscriptItem(in: &thread, itemID: itemID, conversationID: conversationID, role: .assistant, createdAt: event.occurredAt, jobID: event.jobID) { item in
                if let index = item.toolCalls.firstIndex(where: { $0.id == toolID }) {
                    item.toolCalls[index].name = name
                    item.toolCalls[index].summary = summary
                    item.toolCalls[index].status = "running"
                } else if item.toolCalls.count < 100 {
                    item.toolCalls.append(DerbyToolRenderState(id: toolID, name: name, summary: summary, status: "running"))
                }
            }
        case "tool.update":
            guard let toolID = event.payload["tool_call_id"]?.string, let status = event.payload["status"]?.string else { return }
            let itemID = thread.assistantMessageIDByJobID[event.jobID] ?? "assistant_\(event.jobID)"
            mutateTranscriptItem(in: &thread, itemID: itemID, conversationID: conversationID, role: .assistant, createdAt: event.occurredAt, jobID: event.jobID) { item in
                if let index = item.toolCalls.firstIndex(where: { $0.id == toolID }) {
                    item.toolCalls[index].status = status
                    if let summary = event.payload["summary"]?.string { item.toolCalls[index].summary = summary }
                }
            }
        case "tool.end":
            guard let toolID = event.payload["tool_call_id"]?.string, let outcome = event.payload["outcome"]?.string else { return }
            let itemID = thread.assistantMessageIDByJobID[event.jobID] ?? "assistant_\(event.jobID)"
            mutateTranscriptItem(in: &thread, itemID: itemID, conversationID: conversationID, role: .assistant, createdAt: event.occurredAt, jobID: event.jobID) { item in
                if let index = item.toolCalls.firstIndex(where: { $0.id == toolID }) {
                    item.toolCalls[index].status = outcome
                    if let summary = event.payload["summary"]?.string { item.toolCalls[index].summary = summary }
                }
            }
        case "ui_block.created":
            guard let uiValue = event.payload["ui"],
                  let generatedUI = try? DerbyGeneratedUI(value: uiValue),
                  let messageID = event.payload["message_id"]?.string,
                  generatedUI.actionContextsAreBound(toJobID: event.jobID, messageID: messageID) else { return }
            let itemID = assistantMessageID(for: event.jobID, messageID: messageID, thread: &thread, createdAt: event.occurredAt)
            let references = Self.mediaReferences(in: generatedUI)
            let eventPredatesHistoryBaseline = !thread.hasLoadedHistory
            mutateTranscriptItem(in: &thread, itemID: itemID, conversationID: conversationID, role: .assistant, createdAt: event.occurredAt, jobID: event.jobID) { item in
                let isHistoricalReplay = eventPredatesHistoryBaseline || (item.generatedUIIsHistorical && item.generatedUI == generatedUI)
                item.generatedUI = generatedUI
                item.generatedUIIsHistorical = isHistoricalReplay
                item.mediaReferences = references
            }
        default:
            break
        }
        threads[conversationID] = thread
    }

    private func loadConversationHistory(conversationID: String, markViewed: Bool, requestGeneration: Int? = nil) async {
        let generation = requestGeneration ?? selectionGeneration
        let historyGeneration = (historyGenerationByConversationID[conversationID] ?? 0) &+ 1
        historyGenerationByConversationID[conversationID] = historyGeneration
        guard threads[conversationID] != nil, threads[conversationID]?.isProvisional != true else {
            detailPhase = .loading
            refreshPublishedState()
            return
        }
        detailPhase = .loading
        refreshPublishedState()
        do {
            let conversation = try await transport.getConversation(conversationID: conversationID)
            let messages = try await fetchAllPages { pageSize, pageToken in
                try await transport.listConversationMessages(conversationID: conversationID, pageSize: pageSize, pageToken: pageToken)
            }
            let jobs = try await fetchAllPages { pageSize, pageToken in
                try await transport.listConversationJobs(conversationID: conversationID, pageSize: pageSize, pageToken: pageToken)
            }
            guard historyGenerationByConversationID[conversationID] == historyGeneration,
                  var mergedThread = threads[conversationID], !mergedThread.isProvisional else { return }
            let localUnreadCount = mergedThread.conversation.unreadCount
            mergedThread.conversation = conversation
            mergedThread.conversation.unreadCount = max(conversation.unreadCount, localUnreadCount)
            mergedThread.hasLoadedHistory = true
            mergedThread.historyError = nil
            for message in messages.sorted(by: { $0.createdAt < $1.createdAt }) {
                mergeAuthoritativeMessage(message, into: &mergedThread)
            }
            for job in jobs.sorted(by: { $0.createdAt < $1.createdAt }) {
                mergeJob(job, thread: &mergedThread)
            }
            let isCurrentSelection = selectedConversationID == conversationID && selectionGeneration == generation
            if markViewed, isCurrentSelection {
                mergedThread.conversation.unreadCount = 0
                mergedThread.unreadJobIDs.removeAll()
                mergedThread.lastViewedUpdatedAt = mergedThread.conversation.updatedAt
            }
            threads[conversationID] = mergedThread
            if isCurrentSelection {
                detailPhase = mergedThread.transcript.isEmpty ? .empty : .loaded
                transcript = mergedThread.transcript
            }
            if let activeJobID = mergedThread.conversation.activeJobID {
                startReconcilerIfNeeded(jobID: activeJobID, conversationID: conversationID)
            }
            refreshPublishedState()
        } catch {
            guard historyGenerationByConversationID[conversationID] == historyGeneration else { return }
            if var currentThread = threads[conversationID] {
                currentThread.historyError = Self.describe(error)
                threads[conversationID] = currentThread
            }
            if selectedConversationID == conversationID && selectionGeneration == generation {
                detailPhase = .failed(Self.describe(error))
                bannerError = Self.describe(error)
                refreshPublishedState()
            }
        }
    }

    private func upsertLinkedConversation(_ conversation: DerbyConversationView) {
        if var existing = threads[conversation.id] {
            let unreadCount = existing.conversation.unreadCount
            existing.conversation = conversation
            existing.conversation.unreadCount = max(conversation.unreadCount, unreadCount)
            existing.isProvisional = false
            threads[conversation.id] = existing
        } else {
            threads[conversation.id] = ThreadState(conversation: conversation)
        }
        orderedConversationIDs.removeAll { $0 == conversation.id }
        orderedConversationIDs.insert(conversation.id, at: 0)
    }

    private func mergeConversations(_ items: [DerbyConversationView]) {
        let previous = Set(orderedConversationIDs)
        var nextIDs: [String] = []
        for item in items.sorted(by: { $0.updatedAt > $1.updatedAt }) {
            nextIDs.append(item.id)
            if var existing = threads[item.id] {
                var authoritative = item
                if existing.lastViewedUpdatedAt == item.updatedAt {
                    authoritative.unreadCount = 0
                } else {
                    authoritative.unreadCount = max(item.unreadCount, existing.conversation.unreadCount)
                }
                existing.conversation = authoritative
                existing.isProvisional = false
                threads[item.id] = existing
            } else {
                threads[item.id] = ThreadState(conversation: item)
            }
        }
        orderedConversationIDs = nextIDs + orderedConversationIDs.filter { !nextIDs.contains($0) && threads[$0]?.isProvisional == true }
        for removed in previous.subtracting(nextIDs) where threads[removed]?.isProvisional != true {
            threads.removeValue(forKey: removed)
            orderedConversationIDs.removeAll { $0 == removed }
        }
    }

    private func mergeAuthoritativeMessage(_ message: DerbyMessageView, into thread: inout ThreadState) {
        let role = DerbyTranscriptItem.Role(rawValue: message.role) ?? .status
        let generatedUI = message.ui.flatMap { value -> DerbyGeneratedUI? in
            guard let parsed = try? DerbyGeneratedUI(value: value) else { return nil }
            guard let jobID = message.jobID else {
                return parsed.containsActionRequest ? nil : parsed
            }
            return parsed.actionContextsAreBound(toJobID: jobID, messageID: message.id) ? parsed : nil
        }
        let mediaReferences = Self.mediaReferences(in: generatedUI)
        guard !(message.text?.isEmpty ?? true) || !(message.reasoningSummaryText?.isEmpty ?? true) || message.statusCode != nil || !message.attachments.isEmpty || !mediaReferences.isEmpty || generatedUI != nil else { return }
        var item = DerbyTranscriptItem(id: message.id, conversationID: message.conversationID, jobID: message.jobID, role: role, createdAt: message.createdAt, markdownText: message.text, reasoningSummary: message.reasoningSummaryText, reasoningExpanded: false, toolCalls: [], statusCode: message.statusCode, attachments: message.attachments, mediaReferences: mediaReferences, generatedUI: generatedUI, generatedUIIsHistorical: generatedUI != nil)
        if role == .assistant, let jobID = message.jobID {
            thread.assistantMessageIDByJobID[jobID] = message.id
        }
        if let index = thread.transcript.firstIndex(where: { $0.id == message.id }) {
            let current = thread.transcript[index]
            item.reasoningSummary = current.reasoningSummary ?? message.reasoningSummaryText
            item.reasoningExpanded = current.reasoningExpanded
            item.toolCalls = current.toolCalls
            if item.mediaReferences.isEmpty { item.mediaReferences = current.mediaReferences }
            if item.generatedUI == nil {
                item.generatedUI = current.generatedUI
                item.generatedUIIsHistorical = current.generatedUIIsHistorical
            } else if item.generatedUI == current.generatedUI {
                item.generatedUIIsHistorical = current.generatedUIIsHistorical
            }
            thread.transcript[index] = item
        } else if let index = thread.transcript.firstIndex(where: { $0.jobID == message.jobID && $0.role == role && currentTextMatches($0.markdownText, message.text) }) {
            let current = thread.transcript[index]
            item.reasoningSummary = current.reasoningSummary ?? message.reasoningSummaryText
            item.reasoningExpanded = current.reasoningExpanded
            item.toolCalls = current.toolCalls
            if item.mediaReferences.isEmpty { item.mediaReferences = current.mediaReferences }
            if item.generatedUI == nil {
                item.generatedUI = current.generatedUI
                item.generatedUIIsHistorical = current.generatedUIIsHistorical
            } else if item.generatedUI == current.generatedUI {
                item.generatedUIIsHistorical = current.generatedUIIsHistorical
            }
            thread.transcript[index] = item
        } else {
            thread.transcript.append(item)
            thread.transcript.sort(by: { $0.createdAt < $1.createdAt })
        }
    }

    private func mergeJob(_ job: DerbyJobView, conversationID: String) {
        guard var thread = threads[conversationID] else { return }
        mergeJob(job, thread: &thread)
        threads[conversationID] = thread
    }

    private func mergeJob(_ job: DerbyJobView, thread: inout ThreadState) {
        let previousState = thread.jobs[job.id]?.state
        thread.jobs[job.id] = job
        let orderedJobs = thread.jobs.values.sorted { lhs, rhs in
            if lhs.createdAt != rhs.createdAt { return lhs.createdAt < rhs.createdAt }
            if lhs.updatedAt != rhs.updatedAt { return lhs.updatedAt < rhs.updatedAt }
            return lhs.id < rhs.id
        }
        thread.conversation.latestJobID = orderedJobs.last?.id
        thread.conversation.activeJobID = orderedJobs.first(where: { ["working", "cancelling"].contains($0.state) })?.id
            ?? orderedJobs.first(where: { $0.state == "queued" })?.id
        mergePromptMessage(into: &thread, from: job)
        mergeAssistantContent(into: &thread, from: job)
        maybeNotifyTerminal(thread: &thread, conversationID: thread.conversation.id, jobID: job.id, previousState: previousState, currentState: job.state)
    }

    private func mergePromptMessage(into thread: inout ThreadState, from job: DerbyJobView) {
        guard let prompt = job.prompt, !prompt.isEmpty else { return }
        let syntheticID = "prompt_\(job.id)"
        if let index = thread.transcript.firstIndex(where: { $0.jobID == job.id && $0.role == .user }) {
            thread.transcript[index].markdownText = prompt
            if thread.transcript[index].id.hasPrefix("prompt_") {
                thread.transcript[index] = DerbyTranscriptItem(id: syntheticID, conversationID: job.conversationID, jobID: job.id, role: .user, createdAt: job.createdAt, markdownText: prompt)
            }
        } else {
            thread.transcript.append(DerbyTranscriptItem(id: syntheticID, conversationID: job.conversationID, jobID: job.id, role: .user, createdAt: job.createdAt, markdownText: prompt))
            thread.transcript.sort(by: { $0.createdAt < $1.createdAt })
        }
    }

    private func mergeAssistantContent(into thread: inout ThreadState, from job: DerbyJobView) {
        let assistantID = thread.assistantMessageIDByJobID[job.id] ?? "assistant_\(job.id)"
        let hasAssistantText = !(job.answerText?.isEmpty ?? true) || !(job.reasoningSummaryText?.isEmpty ?? true)
        if hasAssistantText {
            mutateTranscriptItem(in: &thread, itemID: assistantID, conversationID: job.conversationID, role: .assistant, createdAt: job.createdAt, jobID: job.id) { item in
                item.jobID = job.id
                if let answerText = job.answerText, !answerText.isEmpty { item.markdownText = answerText }
                if let reasoning = job.reasoningSummaryText, !reasoning.isEmpty {
                    item.reasoningSummary = reasoning
                    if item.markdownText?.isEmpty ?? true { item.reasoningExpanded = true }
                }
                if !(item.markdownText?.isEmpty ?? true) {
                    item.reasoningExpanded = false
                }
            }
            thread.assistantMessageIDByJobID[job.id] = assistantID
        }
        if ["failed", "cancelled", "recovered"].contains(job.state), let index = thread.transcript.firstIndex(where: { $0.id == assistantID }), !thread.transcript[index].hasVisibleContent {
            thread.transcript.remove(at: index)
        }
        if ["failed", "cancelled", "recovered"].contains(job.state), !hasAssistantText {
            let code = job.failureCode ?? job.state
            let statusID = "status_\(job.id)"
            let item = DerbyTranscriptItem(id: statusID, conversationID: job.conversationID, jobID: job.id, role: .status, createdAt: job.updatedAt, markdownText: statusText(for: job.state, failureCode: job.failureCode), reasoningExpanded: false, statusCode: code)
            upsertTranscript(into: &thread, item, markUnreadFor: thread.conversation.id)
        }
        thread.transcript.sort(by: { $0.createdAt < $1.createdAt })
    }

    private func maybeNotifyTerminal(thread: inout ThreadState, conversationID: String, jobID: String, previousState: String?, currentState: String) {
        guard let previousState,
              ["queued", "working", "cancelling"].contains(previousState),
              ["completed", "failed", "cancelled", "recovered"].contains(currentState),
              !thread.notifiedTerminalJobs.contains(jobID) else { return }
        thread.notifiedTerminalJobs.insert(jobID)
        let title = thread.conversation.title ?? "Conversation"
        if isForeground {
            notifier.notifyCompletion(conversationTitle: title, jobID: jobID, state: currentState)
        } else {
            pendingForegroundNotifications.append((title, jobID, currentState))
        }
        markUnread(thread: &thread, jobID: jobID)
    }

    private func markUnread(thread: inout ThreadState, jobID: String) {
        guard (!isForeground || selectedConversationID != thread.conversation.id), thread.unreadJobIDs.insert(jobID).inserted else { return }
        thread.conversation.unreadCount += 1
    }

    private func statusText(for state: String, failureCode: String?) -> String {
        switch state {
        case "failed": return "Assistant failed with `\(failureCode ?? "failed")`."
        case "cancelled": return "Job cancelled."
        case "recovered": return "Job requires explicit retry after recovery."
        default: return "Job ended with state `\(state)`."
        }
    }

    private func upsertTranscript(into thread: inout ThreadState, _ item: DerbyTranscriptItem, markUnreadFor _: String) {
        if let index = thread.transcript.firstIndex(where: { $0.id == item.id }) {
            thread.transcript[index] = item
        } else {
            thread.transcript.append(item)
            thread.transcript.sort(by: { $0.createdAt < $1.createdAt })
            if let jobID = item.jobID { markUnread(thread: &thread, jobID: jobID) }
        }
    }

    private func mutateTranscriptItem(in thread: inout ThreadState, itemID: String, conversationID: String, role: DerbyTranscriptItem.Role, createdAt: String, jobID: String? = nil, mutate: (inout DerbyTranscriptItem) -> Void) {
        if let index = thread.transcript.firstIndex(where: { $0.id == itemID }) {
            if thread.transcript[index].jobID == nil { thread.transcript[index].jobID = jobID }
            mutate(&thread.transcript[index])
            if let jobID { markUnread(thread: &thread, jobID: jobID) }
            return
        }
        var item = DerbyTranscriptItem(id: itemID, conversationID: conversationID, jobID: jobID, role: role, createdAt: createdAt)
        mutate(&item)
        if item.hasVisibleContent {
            thread.transcript.append(item)
            thread.transcript.sort(by: { $0.createdAt < $1.createdAt })
            if let jobID { markUnread(thread: &thread, jobID: jobID) }
        }
    }

    private func assistantMessageID(for jobID: String, messageID: String, thread: inout ThreadState, createdAt: String) -> String {
        if thread.assistantMessageIDByJobID[jobID] == nil || thread.assistantMessageIDByJobID[jobID]?.hasPrefix("assistant_") == true {
            thread.assistantMessageIDByJobID[jobID] = messageID
            if let index = thread.transcript.firstIndex(where: { $0.id == "assistant_\(jobID)" }) {
                thread.transcript[index] = DerbyTranscriptItem(id: messageID, conversationID: thread.transcript[index].conversationID, jobID: thread.transcript[index].jobID ?? jobID, role: thread.transcript[index].role, createdAt: thread.transcript[index].createdAt, markdownText: thread.transcript[index].markdownText, reasoningSummary: thread.transcript[index].reasoningSummary, reasoningExpanded: thread.transcript[index].reasoningExpanded, toolCalls: thread.transcript[index].toolCalls, statusCode: thread.transcript[index].statusCode, attachments: thread.transcript[index].attachments, mediaReferences: thread.transcript[index].mediaReferences, generatedUI: thread.transcript[index].generatedUI, generatedUIIsHistorical: thread.transcript[index].generatedUIIsHistorical)
            }
        }
        return thread.assistantMessageIDByJobID[jobID] ?? messageID
    }

    private func refreshPublishedState() {
        promotionPresetOptions = presets.values.filter { preset in preset.workflowKind == WorkflowKind.execute.rawValue }.sorted { lhs, rhs in lhs.name < rhs.name }.map { preset in
            DerbySelectorOption(id: preset.id, title: preset.name, subtitle: preset.backendKind, disabledReason: capabilityUnavailableReason(for: capabilities[preset.backendKind], preset: preset))
        }
        conversations = orderedConversationIDs.compactMap { id in
            guard let thread = threads[id] else { return nil }
            let title = thread.conversation.title ?? (thread.isProvisional ? "Creating…" : "Untitled conversation")
            let summaryPreset = presets[thread.conversation.selection.presetID]?.name ?? thread.conversation.selection.presetID
            let subtitle = thread.isProvisional ? "Creating…" : summaryPreset
            let active = thread.conversation.activeJobID != nil
            let label = title + ", " + subtitle + (thread.conversation.unreadCount > 0 ? ", \(thread.conversation.unreadCount) unread" : "")
            return DerbyConversationRow(id: id, title: title, subtitle: subtitle, unreadCount: thread.conversation.unreadCount, hasActiveJob: active, isProvisional: thread.isProvisional, accessibilityLabel: label)
        }
        chatBadgeCount = conversations.reduce(0) { $0 + $1.unreadCount }
        homeBadgeCount = conversations.filter(\.hasActiveJob).count
        if let selectedConversationID, let thread = threads[selectedConversationID] {
            transcript = thread.transcript
            composerAttachments = currentAttachmentRecords(for: thread.conversation)
            composer = currentComposerState(for: thread.conversation)
            if phase == .loaded && detailPhase == .idle {
                detailPhase = thread.transcript.isEmpty ? .empty : .loaded
            }
        } else {
            transcript = []
            composerAttachments = currentAttachmentRecords(for: nil)
            composer = currentComposerState(for: nil)
            detailPhase = phase == .loading ? .loading : .empty
        }
    }

    private func currentConversation() -> DerbyConversationView? {
        guard let selectedConversationID else { return nil }
        return threads[selectedConversationID]?.conversation
    }

    private func currentThread() -> ThreadState {
        guard let selectedConversationID, let thread = threads[selectedConversationID] else {
            return ThreadState(conversation: provisionalConversation(id: "", selection: normalizedDraftSelection(for: nil)))
        }
        return thread
    }

    private func currentAttachmentRecords(for conversation: DerbyConversationView?) -> [DerbyAttachmentTransferRecord] {
        let conversationID = conversation?.id ?? selectedConversationID
        return attachmentRecordsByLocalID.values
            .filter { $0.attachment.draftConversationID == conversationID && $0.state != .submitted }
            .sorted { lhs, rhs in
                if lhs.createdAt == rhs.createdAt { return lhs.localID < rhs.localID }
                return lhs.createdAt < rhs.createdAt
            }
    }

    private func refreshAttachmentTransfers(clearBanner: Bool) async {
        guard let attachmentManager else {
            attachmentRecordsByLocalID = [:]
            if clearBanner { bannerError = nil }
            refreshPublishedState()
            return
        }
        let records = await attachmentManager.list()
        attachmentRecordsByLocalID = records.reduce(into: [:]) { result, record in
            result[record.localID] = record
        }
        if clearBanner { bannerError = nil }
        refreshPublishedState()
        startAttachmentResumeIfNeeded()
    }

    private func startAttachmentResumeIfNeeded() {
        guard attachmentResumeTask == nil, attachmentManager != nil else { return }
        attachmentResumeTask = Task { [weak self] in
            guard let self, let attachmentManager = self.attachmentManager else { return }
            do {
                try await attachmentManager.resume()
                let records = await attachmentManager.list()
                self.attachmentRecordsByLocalID = records.reduce(into: [:]) { result, record in
                    result[record.localID] = record
                }
            } catch {
                self.bannerError = Self.describe(error)
            }
            self.attachmentResumeTask = nil
            self.refreshPublishedState()
        }
    }

    private func currentComposerState(for conversation: DerbyConversationView?) -> DerbyComposerState {
        guard !presets.isEmpty else {
            return DerbyComposerState.empty
        }
        let draft = normalizedDraftSelection(for: conversation)
        guard let preset = presets[draft.presetID] else {
            return DerbyComposerState.empty
        }
        let capability = capabilities[preset.backendKind]
        let backendReason = capabilityUnavailableReason(for: capability, preset: preset)
        let backendIDs = Set(presets.values.map(\.backendKind)).sorted()
        let backendOptions = backendIDs.compactMap { backend -> DerbySelectorOption? in
            let backendPresets = presets.values.filter { $0.backendKind == backend }.sorted { presetRank($0) < presetRank($1) }
            guard let representative = backendPresets.first else { return nil }
            let usable = backendPresets.first(where: { capabilityUnavailableReason(for: capabilities[backend], preset: $0) == nil })
            return DerbySelectorOption(id: backend, title: backend, disabledReason: usable == nil ? capabilityUnavailableReason(for: capabilities[backend], preset: representative) : nil)
        }
        let presetOptions = presets.values.sorted { presetRank($0) < presetRank($1) }.map { option in
            DerbySelectorOption(id: option.id, title: option.name, subtitle: option.workflowKind, disabledReason: capabilityUnavailableReason(for: capabilities[option.backendKind], preset: option))
        }
        let profileOptions = profileSelectorOptions(preset: preset, capability: capability)
        let modelOptions = modelSelectorOptions(preset: preset, capability: capability)
        let reasoningOptions = reasoningSelectorOptions(preset: preset, capability: capability)

        let requiresProject = preset.requiresProject && (draft.projectID?.isEmpty ?? true)
        let invalidProject = draft.projectID.map { !isValidProjectID($0) } ?? false
        let thread = conversation.flatMap { threads[$0.id] }
        let hasSelectionChanges = conversation.map { self.selectionChanged(from: $0.selection, to: draft) } ?? false
        let requiresFork = conversation.map { lockedConversationRequiresFork($0, draft: draft) } ?? false
        let hasForkContext = thread?.transcript.contains(where: { $0.id.hasPrefix("msg_") && $0.hasVisibleContent }) ?? false
        let lockDescriptionText = conversation.map { self.lockDescription(for: $0) }.flatMap { $0 }
        let attachmentRecords = currentAttachmentRecords(for: conversation)
        let hasClaimableAttachments = attachmentRecords.contains { $0.state == .claimable }
        let hasPendingAttachments = attachmentRecords.contains { [.staged, .reserving, .reserved, .uploading, .retry_waiting].contains($0.state) }
        let hasExpiredAttachments = attachmentRecords.contains { $0.state == .expired }
        let hasFailedAttachments = attachmentRecords.contains { $0.state == .failed }
        let hasCapabilityUnavailableAttachments = attachmentRecords.contains { $0.state == .capability_unavailable }
        let validationMessage: String? = if backendReason != nil {
            backendReason
        } else if requiresProject {
            "This preset requires a project ID."
        } else if invalidProject {
            "Project ID is invalid."
        } else if hasCapabilityUnavailableAttachments {
            "Retry or remove attachments that Derby could not continue after relaunch."
        } else if hasExpiredAttachments {
            "Retry or remove expired attachments."
        } else if hasFailedAttachments {
            "Retry or remove failed attachments."
        } else if hasPendingAttachments {
            "Wait for attachments to finish uploading."
        } else if requiresFork && !hasForkContext {
            "Reload authoritative history before forking with settings."
        } else if requiresFork {
            "These settings require Fork with settings after the first send."
        } else if conversation.map({ $0.id.hasPrefix("local_") }) == true {
            "Creating conversation…"
        } else {
            nil
        }
        let summaryParts = [preset.name, preset.backendKind, draft.agentProfile, draft.model, draft.reasoningLevel].compactMap { $0 }
        let summary = summaryParts.joined(separator: " • ") + (hasClaimableAttachments ? " • attachments \(attachmentRecords.filter { $0.state == .claimable }.count)" : "")
        let latestJob = thread?.conversation.latestJobID.flatMap { thread?.jobs[$0] }
        return DerbyComposerState(
            presetOptions: presetOptions,
            backendOptions: backendOptions,
            profileOptions: profileOptions,
            modelOptions: modelOptions,
            reasoningOptions: reasoningOptions,
            selectedPresetID: draft.presetID,
            selectedBackendID: preset.backendKind,
            selectedProfileID: draft.agentProfile,
            selectedModelID: draft.model,
            selectedReasoningLevel: draft.reasoningLevel,
            projectID: draft.projectID ?? "",
            lockDescription: lockDescriptionText,
            summary: summary,
            canSend: validationMessage == nil && (!draftPrompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || hasClaimableAttachments) && (!hasSelectionChanges || !requiresFork),
            requiresFork: requiresFork,
            canFork: conversation != nil && requiresFork && hasForkContext,
            canPromote: canPromote(conversation),
            modelSwitchAllowed: conversation.map { $0.lock.status != "locked" || $0.lock.modelSwitchAllowed } ?? true,
            reasoningSwitchAllowed: conversation.map { $0.lock.status != "locked" || $0.lock.reasoningSwitchAllowed } ?? true,
            canCancelActiveJob: thread?.conversation.activeJobID != nil,
            canRetryLatestJob: latestJob.map { ["failed", "cancelled", "recovered"].contains($0.state) } ?? false,
            validationMessage: validationMessage
        )
    }

    private func storeDraftSelection(_ selection: DraftSelection, for conversation: DerbyConversationView?) {
        if let conversation {
            draftSelectionByConversationID[conversation.id] = selection
        } else {
            draftSelectionForNewChat = selection
        }
    }

    private func normalizedDraftSelection(for conversation: DerbyConversationView?) -> DraftSelection {
        let base: DraftSelection
        if let conversation, let saved = draftSelectionByConversationID[conversation.id] {
            base = saved
        } else if let conversation {
            base = DraftSelection(selection: conversation.selection)
        } else if let draftSelectionForNewChat {
            base = draftSelectionForNewChat
        } else {
            base = defaultDraftSelection()
        }
        guard let preset = presets[base.presetID] ?? defaultPreset() else {
            return DraftSelection(presetID: "", projectID: nil, agentProfile: nil, model: nil, reasoningLevel: nil)
        }
        let capability = capabilities[preset.backendKind]
        var selection = base
        selection.presetID = preset.id
        let profileIDs = profileSelectorOptions(preset: preset, capability: capability).filter { $0.disabledReason == nil }.map(\.id)
        if let current = selection.agentProfile, !profileIDs.contains(current) {
            selection.agentProfile = profileIDs.contains(preset.defaultAgentProfile ?? "") ? preset.defaultAgentProfile : profileIDs.first
        } else if selection.agentProfile == nil {
            selection.agentProfile = profileIDs.contains(preset.defaultAgentProfile ?? "") ? preset.defaultAgentProfile : profileIDs.first
        }
        let modelIDs = modelSelectorOptions(preset: preset, capability: capability).filter { $0.disabledReason == nil }.map(\.id)
        if let current = selection.model, !modelIDs.contains(current) {
            selection.model = modelIDs.contains(preset.defaultModelID ?? "") ? preset.defaultModelID : modelIDs.first
        } else if selection.model == nil {
            selection.model = modelIDs.contains(preset.defaultModelID ?? "") ? preset.defaultModelID : modelIDs.first
        }
        let reasoningIDs = reasoningSelectorOptions(preset: preset, capability: capability).filter { $0.disabledReason == nil }.map(\.id)
        if let current = selection.reasoningLevel, !reasoningIDs.contains(current) {
            selection.reasoningLevel = reasoningIDs.contains(preset.defaultReasoningLevel ?? "") ? preset.defaultReasoningLevel : reasoningIDs.first
        } else if selection.reasoningLevel == nil {
            selection.reasoningLevel = reasoningIDs.contains(preset.defaultReasoningLevel ?? "") ? preset.defaultReasoningLevel : reasoningIDs.first
        }
        if !preset.requiresProject {
            selection.projectID = nil
        }
        storeDraftSelection(selection, for: conversation)
        return selection
    }

    private func defaultDraftSelection() -> DraftSelection {
        guard let preset = defaultPreset() else {
            return DraftSelection(presetID: "", projectID: nil, agentProfile: nil, model: nil, reasoningLevel: nil)
        }
        return DraftSelection(presetID: preset.id, projectID: nil, agentProfile: preset.defaultAgentProfile, model: preset.defaultModelID, reasoningLevel: preset.defaultReasoningLevel)
    }

    private func defaultPreset() -> DerbyRunPresetView? {
        let ordered = presets.values.sorted { presetRank($0) < presetRank($1) }
        return ordered.first(where: { !$0.requiresProject && capabilityUnavailableReason(for: capabilities[$0.backendKind], preset: $0) == nil })
            ?? ordered.first(where: { capabilityUnavailableReason(for: capabilities[$0.backendKind], preset: $0) == nil })
            ?? ordered.first
    }

    private func presetRank(_ preset: DerbyRunPresetView) -> (Int, String) {
        let workflowRank: Int
        switch preset.workflowKind {
        case WorkflowKind.chat.rawValue: workflowRank = 0
        case WorkflowKind.explore.rawValue: workflowRank = 1
        case WorkflowKind.execute.rawValue: workflowRank = 2
        default: workflowRank = 3
        }
        return (workflowRank, preset.name)
    }

    private func profileSelectorOptions(preset: DerbyRunPresetView, capability: DerbyRuntimeCapabilityView?) -> [DerbySelectorOption] {
        guard let capability else { return [] }
        guard capability.supports.agentProfileSelection else { return [] }
        let discovered = Dictionary(uniqueKeysWithValues: capability.discoveredProfiles.map { ($0.id, $0) })
        let allowed = preset.allowedAgentProfiles.isEmpty ? Array(discovered.keys).sorted() : preset.allowedAgentProfiles
        return allowed.map { id in
            if let profile = discovered[id], profile.available {
                return DerbySelectorOption(id: id, title: profile.label)
            }
            let reason = discovered[id]?.reason?.message ?? "Unavailable on this backend"
            return DerbySelectorOption(id: id, title: discovered[id]?.label ?? id, disabledReason: reason)
        }
    }

    private func modelSelectorOptions(preset: DerbyRunPresetView, capability: DerbyRuntimeCapabilityView?) -> [DerbySelectorOption] {
        guard let capability else {
            return preset.modelChoices.map { choice in DerbySelectorOption(id: choice.id, title: choice.label, subtitle: choice.validationState, disabledReason: "Capabilities are unavailable.") }
        }
        let supported = Set(capability.modelChoices.map(\.id))
        return preset.modelChoices.map { choice in
            let isRuntimeDefault = choice.id == preset.defaultModelID || choice.id == "runtime-default"
            let reason: String?
            if !supported.contains(choice.id) {
                reason = "Unavailable on this backend"
            } else if !capability.supports.modelOverride && !isRuntimeDefault {
                reason = "Backend does not support model overrides"
            } else {
                reason = nil
            }
            return DerbySelectorOption(id: choice.id, title: choice.label, subtitle: choice.validationState, disabledReason: reason)
        }
    }

    private func reasoningSelectorOptions(preset: DerbyRunPresetView, capability: DerbyRuntimeCapabilityView?) -> [DerbySelectorOption] {
        guard let capability else {
            return preset.reasoningChoices.map { choice in DerbySelectorOption(id: choice, title: choice.capitalized, disabledReason: "Capabilities are unavailable.") }
        }
        return preset.reasoningChoices.map { choice in
            let canUse = capability.supports.reasoningOverride || choice == preset.defaultReasoningLevel
            return DerbySelectorOption(id: choice, title: choice.capitalized, disabledReason: canUse ? nil : "Backend does not support reasoning changes")
        }
    }

    private func capabilityUnavailableReason(for capability: DerbyRuntimeCapabilityView?, preset: DerbyRunPresetView) -> String? {
        guard let capability else { return "Capabilities are unavailable." }
        if !capability.available { return capability.unavailableReason?.message ?? "Backend unavailable." }
        if !capability.workflowKinds.contains(preset.workflowKind) { return "Workflow unavailable on backend." }
        return nil
    }

    private func lockDescription(for conversation: DerbyConversationView) -> String? {
        guard conversation.lock.status == "locked" else { return nil }
        let locked = conversation.lock.lockedFields.joined(separator: ", ")
        return locked.isEmpty ? "Settings locked after first send." : "Locked: \(locked.replacingOccurrences(of: "_", with: " "))."
    }

    private func selectionChanged(from current: DerbyConversationSelectionView, to draft: DraftSelection) -> Bool {
        current.presetID != draft.presetID || current.projectID != draft.projectID || current.agentProfile != draft.agentProfile || current.model != draft.model || current.reasoningLevel != draft.reasoningLevel
    }

    private func lockedConversationRequiresFork(_ conversation: DerbyConversationView, draft: DraftSelection) -> Bool {
        guard conversation.lock.status == "locked" else { return false }
        if draft.presetID != conversation.selection.presetID { return true }
        if draft.projectID != conversation.selection.projectID { return true }
        if draft.agentProfile != conversation.selection.agentProfile { return true }
        if draft.model != conversation.selection.model && !conversation.lock.modelSwitchAllowed { return true }
        if draft.reasoningLevel != conversation.selection.reasoningLevel && !conversation.lock.reasoningSwitchAllowed { return true }
        return false
    }

    private func invalidatePromotionPreview() {
        promotionPreview.phase = .idle
        promotionPreview.excerptMarkdown = nil
        promotionPreview.contextSHA256 = nil
        promotionPreview.sourceConversationID = nil
        promotionPreview.sourceJobIDs = []
        promotionPreview.projectSummary = nil
    }

    private func isValidProjectID(_ value: String) -> Bool {
        value.range(of: "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$", options: .regularExpression) != nil
    }

    private func canPromote(_ conversation: DerbyConversationView?) -> Bool {
        guard let conversation,
              let preset = presets[conversation.selection.presetID],
              preset.backendKind == BackendKind.pi.rawValue,
              conversation.lock.status == "locked",
              [WorkflowKind.chat.rawValue, WorkflowKind.explore.rawValue].contains(preset.workflowKind) else { return false }
        return executePreset() != nil
    }

    private func executePreset() -> DerbyRunPresetView? {
        presets.values.filter { preset in preset.workflowKind == WorkflowKind.execute.rawValue && capabilityUnavailableReason(for: capabilities[preset.backendKind], preset: preset) == nil }.sorted { lhs, rhs in lhs.name < rhs.name }.first
    }

    private func provisionalConversation(id: String, selection: DraftSelection) -> DerbyConversationView {
        DerbyConversationView(id: id, title: "New chat", createdAt: iso8601(now()), updatedAt: iso8601(now()), selection: selection.asAPISelection, lock: DerbyConversationLockView(status: "configurable", lockedFields: [], modelSwitchAllowed: false, reasoningSwitchAllowed: false), latestJobID: nil, activeJobID: nil, unreadCount: 0, forkOf: nil, promotedFrom: nil)
    }

    private func forkContext(for thread: ThreadState) -> (mode: String, messageIDs: [String], messageCount: Int, contextSHA256: String, excerptMarkdown: String) {
        let authoritative = thread.transcript.filter { $0.id.hasPrefix("msg_") && $0.hasVisibleContent }
        let candidates = Array(authoritative.suffix(100))
        var excerpt = "### Conversation context\n"
        var ids: [String] = []
        for item in candidates {
            let body = item.markdownText?.isEmpty == false ? item.markdownText! : "[no text]"
            let line = "\n**\(item.role.rawValue):** \(body)\n"
            guard excerpt.utf8.count + line.utf8.count <= 65_536 else { break }
            excerpt.append(line)
            ids.append(item.id)
        }
        let payload = "{\"mode\":\"selected_messages\",\"message_ids\":\(goJSONArray(ids)),\"excerpt\":\(goJSONString(excerpt))}"
        let hash = SHA256.hash(data: Data(payload.utf8)).map { String(format: "%02x", $0) }.joined()
        return ("selected_messages", ids, ids.count, hash, excerpt)
    }

    private static func mediaReferences(in generatedUI: DerbyGeneratedUI?) -> [DerbyMediaRenderReference] {
        guard let generatedUI else { return [] }
        var references: [DerbyMediaRenderReference] = []
        var seen = Set<String>()
        collectMediaReferences(from: generatedUI.root, references: &references, seen: &seen)
        return references
    }

    private static func collectMediaReferences(from node: DerbyGeneratedUINode, references: inout [DerbyMediaRenderReference], seen: inout Set<String>) {
        guard references.count < 50 else { return }
        switch node.kind {
        case .imageRef, .audioRef, .videoRef:
            guard let mediaID = node.mediaID, let altText = node.altText else { return }
            let reference = DerbyMediaRenderReference(kind: node.kind.rawValue, mediaID: mediaID, altText: altText, caption: node.caption)
            if seen.insert(reference.id).inserted {
                references.append(reference)
            }
        case .toggleDisplay:
            if let child = node.child {
                collectMediaReferences(from: child, references: &references, seen: &seen)
            }
        default:
            break
        }
        for child in node.children where references.count < 50 {
            collectMediaReferences(from: child, references: &references, seen: &seen)
        }
    }

    private func nextIdempotencyKey(prefix: String) -> String {
        "idem_ios_\(prefix)_\(idGenerator())"
    }

    private func fetchAllPages<Item: Codable & Equatable & Sendable>(_ fetch: (Int?, String?) async throws -> DerbyListView<Item>) async throws -> [Item] {
        var items: [Item] = []
        var nextPageToken: String?
        var seenTokens: Set<String> = []
        for _ in 0..<10 {
            let page = try await fetch(100, nextPageToken)
            guard items.count + page.items.count <= 1_000 else { throw DerbyTransportError.responseTooLarge }
            items.append(contentsOf: page.items)
            guard let token = page.page.nextPageToken else { return items }
            guard seenTokens.insert(token).inserted else { throw DerbyTransportError.invalidRequest }
            nextPageToken = token
        }
        throw DerbyTransportError.invalidRequest
    }

    private func decode<T: Decodable>(_ value: DerbyJSONValue, as type: T.Type) throws -> T {
        try JSONDecoder().decode(T.self, from: value.encoded())
    }

    private static func defaultAttachmentStateDirectory(fileManager: FileManager = .default) -> URL {
        let base = fileManager.urls(for: .applicationSupportDirectory, in: .userDomainMask).first ?? fileManager.temporaryDirectory
        return base.appendingPathComponent("Derby/attachments", isDirectory: true)
    }

    private func pruneMediaCache(in directory: URL, preserving: URL) {
        let keys: Set<URLResourceKey> = [.isRegularFileKey, .isSymbolicLinkKey, .fileSizeKey, .contentModificationDateKey]
        guard let urls = try? FileManager.default.contentsOfDirectory(at: directory, includingPropertiesForKeys: Array(keys)) else { return }
        var entries: [(url: URL, size: Int64, modified: Date)] = []
        for url in urls {
            if url.lastPathComponent.hasPrefix(".") {
                if let values = try? url.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey]),
                   values.isRegularFile == true || values.isSymbolicLink == true {
                    try? FileManager.default.removeItem(at: url)
                }
                continue
            }
            guard Self.isSafeCachedMedia(url),
                  let values = try? url.resourceValues(forKeys: keys),
                  let size = values.fileSize else {
                try? FileManager.default.removeItem(at: url)
                continue
            }
            entries.append((url, Int64(size), values.contentModificationDate ?? .distantPast))
        }
        entries.sort { lhs, rhs in
            if lhs.modified == rhs.modified { return lhs.url.lastPathComponent < rhs.url.lastPathComponent }
            return lhs.modified < rhs.modified
        }
        var total = entries.reduce(Int64(0)) { partial, entry in partial + entry.size }
        var count = entries.count
        for entry in entries where count > 20 || total > 500 * 1_048_576 {
            guard entry.url != preserving else { continue }
            if (try? FileManager.default.removeItem(at: entry.url)) != nil {
                total -= entry.size
                count -= 1
                loadedMediaURLs = loadedMediaURLs.filter { $0.value != entry.url }
            }
        }
    }

    private static func ensurePrivateDirectory(_ directory: URL) throws {
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        let values = try directory.resourceValues(forKeys: [.isDirectoryKey, .isSymbolicLinkKey])
        guard values.isDirectory == true, values.isSymbolicLink != true else { throw DerbyTransportError.invalidRequest }
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: directory.path)
        let attributes = try FileManager.default.attributesOfItem(atPath: directory.path)
        guard let permissions = attributes[.posixPermissions] as? NSNumber,
              Int(truncating: permissions) & 0o777 == 0o700,
              let owner = attributes[.ownerAccountID] as? NSNumber,
              owner.uint32Value == getuid() else { throw DerbyTransportError.invalidRequest }
    }

    private static func isRenderableMediaType(_ contentType: String?) -> Bool {
        guard let contentType,
              let mime = contentType.split(separator: ";", maxSplits: 1).first?.lowercased() else { return false }
        if mime == "application/pdf" || mime == "text/plain" { return true }
        return mime.hasPrefix("image/") || mime.hasPrefix("audio/") || mime.hasPrefix("video/")
    }

    private static func addMediaExtensionIfKnown(to url: URL, contentType: String?) throws -> URL {
        guard let contentType else { return url }
        let mime = contentType.split(separator: ";", maxSplits: 1).first?.lowercased()
        let fileExtension: String? = switch mime {
        case "image/jpeg": "jpg"
        case "image/png": "png"
        case "image/heic", "image/heif": "heic"
        case "image/gif": "gif"
        case "audio/mpeg": "mp3"
        case "audio/mp4", "audio/x-m4a": "m4a"
        case "audio/wav", "audio/x-wav": "wav"
        case "video/mp4": "mp4"
        case "video/quicktime": "mov"
        case "application/pdf": "pdf"
        case "text/plain": "txt"
        default: nil
        }
        guard let fileExtension else { return url }
        let extended = url.appendingPathExtension(fileExtension)
        if FileManager.default.fileExists(atPath: extended.path) {
            let values = try extended.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey])
            guard values.isRegularFile == true, values.isSymbolicLink != true else { throw DerbyTransportError.invalidRequest }
            _ = try FileManager.default.replaceItem(at: extended, withItemAt: url, backupItemName: nil, options: [], resultingItemURL: nil)
        } else {
            try FileManager.default.moveItem(at: url, to: extended)
        }
        return extended
    }

    private static func isSafeCachedMedia(_ url: URL) -> Bool {
        guard let values = try? url.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey, .fileSizeKey]),
              values.isRegularFile == true,
              values.isSymbolicLink != true,
              let size = values.fileSize,
              size >= 0,
              size <= 50 * 1_048_576,
              let attributes = try? FileManager.default.attributesOfItem(atPath: url.path),
              let permissions = attributes[.posixPermissions] as? NSNumber,
              Int(truncating: permissions) & 0o777 == 0o600,
              let owner = attributes[.ownerAccountID] as? NSNumber,
              owner.uint32Value == getuid() else { return false }
        return true
    }

    private static func describe(_ error: Error) -> String {
        if let transport = error as? DerbyTransportError { return transport.description }
        if error is DerbyAttachmentTransferStoreError { return "Attachment state is unavailable." }
        if error is DerbyAttachmentPrepareError { return "Attachment preparation failed." }
        return "Request failed."
    }

    private func iso8601(_ date: Date) -> String {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime]
        return formatter.string(from: date)
    }

    private func currentTextMatches(_ current: String?, _ authoritative: String?) -> Bool {
        current == authoritative || current?.trimmingCharacters(in: .whitespacesAndNewlines) == authoritative?.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    // The bridge hashes Go encoding/json output, whose HTML and slash escaping differs from JSONEncoder.
    private func goJSONString(_ value: String) -> String {
        var result = "\""
        for scalar in value.unicodeScalars {
            switch scalar.value {
            case 0x08: result += "\\b"
            case 0x09: result += "\\t"
            case 0x0a: result += "\\n"
            case 0x0c: result += "\\f"
            case 0x0d: result += "\\r"
            case 0x22: result += "\\\""
            case 0x5c: result += "\\\\"
            case 0x3c, 0x3e, 0x26, 0x2028, 0x2029:
                result += String(format: "\\u%04x", scalar.value)
            case 0x00 ... 0x1f:
                result += String(format: "\\u%04x", scalar.value)
            default:
                result.unicodeScalars.append(scalar)
            }
        }
        result.append("\"")
        return result
    }

    private func goJSONArray(_ values: [String]) -> String {
        "[" + values.map(goJSONString).joined(separator: ",") + "]"
    }
}

private extension DraftSelection {
    init(selection: DerbyConversationSelectionView) {
        self.init(presetID: selection.presetID, projectID: selection.projectID, agentProfile: selection.agentProfile, model: selection.model, reasoningLevel: selection.reasoningLevel)
    }

    var asAPISelection: DerbyConversationSelectionView {
        DerbyConversationSelectionView(presetID: presetID, projectID: projectID, agentProfile: agentProfile, model: model, reasoningLevel: reasoningLevel)
    }
}
