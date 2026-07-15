import Combine
import DerbyCore
import SwiftUI

@MainActor
final class DerbySession: ObservableObject {
    @Published var store: DerbyChatStore?
    @Published var endpointText: String
    @Published var tokenText = ""
    @Published var errorMessage: String?
    @Published var isEnrolling = false

    private let tokenStore: KeychainDerbyTokenStore
    private let endpointDefaultsKey = "derby.endpoint"

    init(tokenStore: KeychainDerbyTokenStore = KeychainDerbyTokenStore()) {
        self.tokenStore = tokenStore
        self.endpointText = UserDefaults.standard.string(forKey: endpointDefaultsKey) ?? ""
        restore()
    }

    func restore() {
        guard let url = URL(string: endpointText),
              let endpoint = try? DerbyEndpoint(url: url),
              let _ = try? tokenStore.read(),
              let configuredStore = try? DerbyChatStore(endpoint: endpoint, tokenStore: tokenStore) else { return }
        store = configuredStore
    }

    func enroll() async {
        errorMessage = nil
        let trimmedEndpoint = endpointText.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedToken = tokenText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let url = URL(string: trimmedEndpoint), let endpoint = try? DerbyEndpoint(url: url) else {
            errorMessage = "Enter a valid HTTPS endpoint."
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
            store = try DerbyChatStore(endpoint: endpoint, tokenStore: tokenStore)
        } catch {
            errorMessage = "Enrollment failed: \(String(describing: error))"
        }
    }
}

@MainActor
struct DerbyRootView: View {
    @StateObject private var session = DerbySession()

    var body: some View {
        Group {
            if let store = session.store {
                ContentView(store: store)
            } else {
                DerbyEnrollmentView(session: session)
            }
        }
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
