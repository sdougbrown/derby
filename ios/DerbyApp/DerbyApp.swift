import DerbyCore
import SwiftUI

@main
struct DerbyStage0App: App {
    private let status = DerbyStatus(stage: "Stage 0")

    var body: some Scene {
        WindowGroup {
            ContentView(status: status)
        }
    }
}
