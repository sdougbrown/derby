import RuneView
import SwiftUI
import UIKit

@MainActor
final class DerbyPlatform: ObservableObject {
    static let shared = DerbyPlatform()

    let handle = RuneViewHandle()

    private init() {}
}

@MainActor
final class DerbyRuneAppDelegate: NSObject, UIApplicationDelegate {
    func application(
        _ application: UIApplication,
        didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil
    ) -> Bool {
        true
    }

    func application(
        _ application: UIApplication,
        handleEventsForBackgroundURLSession identifier: String,
        completionHandler: @escaping () -> Void
    ) {
        guard identifier == DerbyBackgroundUploadManager.identifier else {
            completionHandler()
            return
        }
        DerbyBackgroundUploadManager.shared.handleBackgroundEvents(completionHandler: completionHandler)
    }
}

@main
@MainActor
struct DerbyRuneApp: App {
    @UIApplicationDelegateAdaptor(DerbyRuneAppDelegate.self) private var appDelegate

    var body: some Scene {
        WindowGroup {
            RuneHostView(
                factory: { derby_create_view() },
                handle: DerbyPlatform.shared.handle
            )
            .ignoresSafeArea()
        }
    }
}
