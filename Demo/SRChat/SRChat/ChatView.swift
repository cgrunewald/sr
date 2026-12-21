import SRChatUI
import SRClient
import SwiftData
import SwiftUI

struct ChatView: View {
    @Bindable var thread: ChatThread
    let server: Server
    let newChat: () -> Void

    @Environment(AppModel.self) private var app
    @Environment(\.modelContext) private var context

    var body: some View {
        let messages = thread.orderedMessages.map(\.displayMessage)
        SRConversationView(
            messages: messages, isStreaming: app.isStreaming(thread),
            suggestions: [
                "Explain how a hash map works",
                "Draft a polite follow-up email",
                "Plan a 3-day trip to Lisbon",
                "Write a Swift function that debounces calls",
            ],
            allowsImages: thread.modelID.hasPrefix("claude/") || thread.modelID.hasPrefix("codex/"),
            onSend: { app.send($0, images: $1, in: thread, server: server, context: context) },
            onStop: { app.stop(thread) },
            onRegenerate: { app.regenerate(in: thread, server: server, context: context) })
        .srChatTheme(.ocean)
        .navigationTitle(thread.title)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .principal) {
                ModelMenu(selection: $thread.modelID, models: app.models)
            }
            ToolbarItem(placement: .primaryAction) {
                Button("New Chat", systemImage: "square.and.pencil", action: newChat)
                    .disabled(messages.isEmpty)
            }
        }
        .onChange(of: thread.modelID) { _, new in app.defaultModelID = new }
    }
}

/// Picks which subscription model the thread talks to.
struct ModelMenu: View {
    @Binding var selection: String
    let models: [Model]

    private var providers: [String] {
        var seen: [String] = []
        for model in models where !seen.contains(model.ownedBy) { seen.append(model.ownedBy) }
        return seen
    }

    var body: some View {
        Menu {
            Picker("Model", selection: $selection) {
                ForEach(providers, id: \.self) { provider in
                    Section(provider.capitalized) {
                        ForEach(models.filter { $0.ownedBy == provider }) { model in
                            Text(model.id).tag(model.id)
                        }
                    }
                }
                // Keep the current choice selectable while the list loads.
                if !models.contains(where: { $0.id == selection }) {
                    Text(selection).tag(selection)
                }
            }
        } label: {
            HStack(spacing: 4) {
                Text(selection).font(.headline)
                Image(systemName: "chevron.down").font(.caption2.weight(.semibold))
            }
            .foregroundStyle(.primary)
        }
        .accessibilityLabel("Model: \(selection)")
    }
}

/// Try a different palette or Dynamic Type size without pairing a server.
#Preview("Chat themes") {
    @Previewable @State var selection = 0
    let themes: [SRChatTheme] = [.standard, .ocean, .orchid]
    VStack(spacing: 0) {
        Picker("Theme", selection: $selection) {
            Text("Standard").tag(0)
            Text("Ocean").tag(1)
            Text("Orchid").tag(2)
        }
        .pickerStyle(.segmented)
        .padding()
        SRConversationView(
            messages: [
                .init(role: .user, text: "How do I enable the Ocean theme?"),
                .init(role: .assistant, text: "Apply **one modifier** to your chat view.\n\n```swift\n.srChatTheme(.ocean)\n```")
            ],
            isStreaming: false, allowsImages: true,
            onSend: { _, _ in }, onStop: {}, onRegenerate: {})
        .srChatTheme(themes[selection])
    }
}
