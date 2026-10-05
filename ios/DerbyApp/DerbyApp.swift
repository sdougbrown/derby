import Combine
import DerbyCore
import SwiftUI
import UIKit

@MainActor
final class DerbyAppDelegate: NSObject, UIApplicationDelegate {
    private var completionHandlers: [String: () -> Void] = [:]

    override init() {
        super.init()
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(backgroundEventsDidFinish(_:)),
            name: DerbyBackgroundUploadNetworkTransport.didFinishBackgroundEventsNotification,
            object: nil
        )
    }

    deinit {
        NotificationCenter.default.removeObserver(self)
    }

    func application(
        _ application: UIApplication,
        handleEventsForBackgroundURLSession identifier: String,
        completionHandler: @escaping () -> Void
    ) {
        guard identifier.hasPrefix("com.sdougbrown.derby.attachments.") else {
            completionHandler()
            return
        }
        if let previous = completionHandlers.updateValue(completionHandler, forKey: identifier) {
            previous()
        }
    }

    @objc private func backgroundEventsDidFinish(_ notification: Notification) {
        guard let identifier = notification.object as? String,
              identifier.hasPrefix("com.sdougbrown.derby.attachments.") else { return }
        completionHandlers.removeValue(forKey: identifier)?()
    }
}

@MainActor
final class DerbySession: ObservableObject {
    /// Derby's bridge binds plain HTTP to the loopback interface; the simulator
    /// shares the host's loopback, so this default is directly reachable in
    /// local development. Tailscale Serve terminates TLS in front of it.
    static let defaultEndpointText = "http://127.0.0.1:47821"

    @Published var store: DerbyChatStore?
    @Published var workStore: DerbyWorkStore
    @Published var endpointText: String
    @Published var tokenText = ""
    @Published var errorMessage: String?
    @Published var isEnrolling = false
    @Published var showsEnrollment = false
    @Published private(set) var needsEnrollment = true
    @Published private(set) var storeGeneration = 0

    private let tokenStore: KeychainDerbyTokenStore
    private let endpointDefaultsKey = "derby.endpoint"
    private var configuredEndpointText: String?

    init(tokenStore: KeychainDerbyTokenStore = KeychainDerbyTokenStore()) {
        self.tokenStore = tokenStore
        self.workStore = DerbyWorkStore()
        self.endpointText = UserDefaults.standard.string(forKey: endpointDefaultsKey) ?? Self.defaultEndpointText
        refreshEnrollmentState()
        restore()
    }

    private func configureStores(endpoint: DerbyEndpoint) {
        do {
            store = try DerbyChatStore(endpoint: endpoint, tokenStore: tokenStore)
            workStore = try DerbyWorkStore(endpoint: endpoint, tokenStore: tokenStore)
            configuredEndpointText = endpoint.url.absoluteString
            storeGeneration += 1
        } catch {
            store = nil
            workStore = DerbyWorkStore()
            configuredEndpointText = nil
        }
    }

    private func refreshEnrollmentState() {
        needsEnrollment = ((try? tokenStore.read()) ?? nil) == nil
    }

    // A present-but-rejected token (bridge token rotated, stale dev server)
    // fails every authenticated call while the keychain still holds a value,
    // so the banner would never appear. Probe once per foreground; a 401
    // flips the state back to needs-enrollment and offers the fix.
    func probeConnection() async {
        refreshEnrollmentState()
        guard !needsEnrollment, !endpointText.isEmpty,
              let url = URL(string: endpointText),
              let endpoint = try? DerbyEndpoint(url: url, allowingFixtureLoopback: true) else { return }
        do {
            let client = try DerbyAPIClient(endpoint: endpoint, tokenStore: tokenStore)
            _ = try await client.listConversations(pageSize: 1)
            needsEnrollment = false
        } catch let error as DerbyTransportError {
            switch error {
            case .unauthenticated, .api(_, .unauthenticated, _, _):
                needsEnrollment = true
            default:
                break
            }
        } catch {}
    }

    func restore() {
        guard let url = URL(string: endpointText),
              let endpoint = try? DerbyEndpoint(url: url, allowingFixtureLoopback: true) else {
            store = nil
            workStore = DerbyWorkStore()
            return
        }
        configureStores(endpoint: endpoint)
    }

    func enroll() async {
        errorMessage = nil
        let trimmedEndpoint = endpointText.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedToken = tokenText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let url = URL(string: trimmedEndpoint), let endpoint = try? DerbyEndpoint(url: url, allowingFixtureLoopback: true) else {
            errorMessage = "Enter a valid bridge endpoint."
            return
        }
        guard !trimmedToken.isEmpty else {
            errorMessage = "Owner token is required."
            return
        }
        isEnrolling = true
        defer { isEnrolling = false }
        do {
            try await DerbyTokenEnrollment(store: tokenStore).enroll(endpoint: endpoint, token: trimmedToken)
            UserDefaults.standard.set(trimmedEndpoint, forKey: endpointDefaultsKey)
            endpointText = trimmedEndpoint
            tokenText = ""
            if configuredEndpointText != endpoint.url.absoluteString {
                configureStores(endpoint: endpoint)
            }
            refreshEnrollmentState()
            showsEnrollment = false
        } catch {
            errorMessage = "Enrollment failed: \(String(describing: error))"
        }
    }
}

@MainActor
struct DerbyRootView: View {
    @StateObject private var session = DerbySession()
    @Environment(\.scenePhase) private var scenePhase

    var body: some View {
        Group {
            if let store = session.store {
                ContentView(store: store, workStore: session.workStore)
                    .id(session.storeGeneration)
                    .overlay(alignment: .top) {
                        if session.needsEnrollment {
                            DerbyConnectionBanner { session.showsEnrollment = true }
                                .padding(.top, 4)
                        }
                    }
                    .sheet(isPresented: $session.showsEnrollment) {
                        DerbyEnrollmentView(session: session)
                    }
            } else {
                DerbyEnrollmentView(session: session)
            }
        }
        .task { await session.probeConnection() }
        .onChange(of: scenePhase) { _, phase in
            if phase == .active {
                Task { await session.probeConnection() }
            }
        }
    }
}

@MainActor
private struct DerbyConnectionBanner: View {
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            Label("Not connected to a bridge — tap to connect", systemImage: "antenna.radiowaves.left.and.right.slash")
                .font(.footnote.weight(.medium))
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .background(.thinMaterial, in: Capsule())
        }
        .accessibilityLabel("Connect to a Derby bridge")
    }
}

@MainActor
private struct DerbyEnrollmentView: View {
    @ObservedObject var session: DerbySession

    var body: some View {
        NavigationStack {
            Form {
                Section("Private bridge") {
                    TextField("HTTPS endpoint", text: $session.endpointText)
                        .textContentType(.URL)
                        .keyboardType(.URL)
                        .accessibilityLabel("Bridge HTTPS endpoint")
                    SecureField("Owner token", text: $session.tokenText)
                        .textContentType(.password)
                        .accessibilityLabel("Owner bearer token")
                }
                Section {
                    Button(session.isEnrolling ? "Enrolling…" : "Enroll device") {
                        Task { await session.enroll() }
                    }
                    .disabled(session.isEnrolling)
                    .accessibilityLabel("Enroll device with bridge")
                    if let errorMessage = session.errorMessage {
                        Text(errorMessage)
                            .foregroundStyle(.red)
                            .accessibilityLabel("Enrollment error: \(errorMessage)")
                    }
                } footer: {
                    Text("The endpoint is stored as visible configuration. The owner token is written only to Keychain after the bridge health check.")
                }
            }
            .navigationTitle("Connect Derby")
        }
    }
}

@main
@MainActor
struct DerbyApp: App {
    @UIApplicationDelegateAdaptor(DerbyAppDelegate.self) private var appDelegate

    var body: some Scene {
        WindowGroup {
            DerbyRootView()
                .task {
#if canImport(UserNotifications)
                    await DerbyLocalCompletionNotifier.shared.requestAuthorization()
#endif
                }
        }
    }
}
