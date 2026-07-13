import DerbyCore
import SwiftUI

struct ContentView: View {
    let status: DerbyStatus

    var body: some View {
        Text(status.displayText)
            .padding()
    }
}

#Preview {
    ContentView(status: DerbyStatus(stage: "Preview"))
}
