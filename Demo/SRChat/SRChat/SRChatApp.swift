import SRClient
import SwiftData
import SwiftUI

@main struct SRChatApp: App {
    @State private var app = AppModel()

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(app)
                .onOpenURL { url in
                    if let link = PairingLink(url) { app.pendingLink = link }
                }
                #if DEBUG
                .task {
                    // Lets UI tests pair without the system's "Open in app?" prompt.
                    if let text = ProcessInfo.processInfo.environment["SR_PAIR_LINK"], let link = PairingLink(text) {
                        app.pendingLink = link
                    }
                }
                #endif
        }
        .modelContainer(for: [Server.self, ChatThread.self, StoredMessage.self])
    }
}

/// Onboarding until a server is paired, then the chat interface.
struct RootView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.modelContext) private var context
    @Query(sort: \Server.addedAt) private var servers: [Server]

    var body: some View {
        @Bindable var app = app
        Group {
            if servers.isEmpty {
                // With nothing paired yet, an opened link fills in this form.
                NavigationStack { ConnectView(prefill: app.pendingLink) }
            } else {
                ChatSplitView(server: servers.first { $0.id == app.serverID } ?? servers[0])
            }
        }
        // A link opened from outside the app (camera, Messages, simctl).
        .sheet(item: servers.isEmpty ? .constant(nil) : $app.pendingLink) { link in
            NavigationStack { ConnectView(prefill: link, isSheet: true) }
        }
    }
}

extension PairingLink: @retroactive Identifiable {
    public var id: String { serverURL.absoluteString + apiKey }
}
