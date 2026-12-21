#if os(iOS) || os(macOS)
import SRClient
import SwiftUI

/// A connected, in-memory chat. No navigation container or app-specific storage required.
/// For a persistent thread, drive an ``SRConversationView`` with your own data.
public struct SRChatView: View {
    private let client: SRClient
    private let model: String
    private let systemPrompt: String?
    private let welcomeTitle: String
    private let suggestions: [String]
    private let placeholder: String
    private let assistantName: String
    private let allowsImages: Bool

    /// Images are opt-in. Enable them for models that accept JPEG input.
    public init(client: SRClient, model: String, systemPrompt: String? = nil,
                welcomeTitle: String = "What can I help with?", suggestions: [String] = [],
                placeholder: String = "Message", assistantName: String = "Assistant",
                allowsImages: Bool = false) {
        self.client = client
        self.model = model
        self.systemPrompt = systemPrompt
        self.welcomeTitle = welcomeTitle
        self.suggestions = suggestions
        self.placeholder = placeholder
        self.assistantName = assistantName
        self.allowsImages = allowsImages
    }

    public var body: some View {
        ConnectedChat(configuration: self)
            .id(client.baseURL)
    }

    private struct ConnectedChat: View {
        let configuration: SRChatView
        @StateObject private var session = ChatSession()

        var body: some View {
            SRConversationView(
                messages: session.messages, isStreaming: session.isStreaming,
                welcomeTitle: configuration.welcomeTitle, suggestions: configuration.suggestions,
                placeholder: configuration.placeholder, assistantName: configuration.assistantName,
                allowsImages: configuration.allowsImages,
                onSend: { text, photos in
                    session.send(text, images: photos, model: configuration.model,
                                 systemPrompt: configuration.systemPrompt, stream: configuration.client.chatStream)
                },
                onStop: session.stop,
                onRegenerate: {
                    session.regenerate(model: configuration.model, systemPrompt: configuration.systemPrompt,
                                       stream: configuration.client.chatStream)
                })
                .onDisappear { session.stop() }
        }
    }
}

/// Keep credentials in the caller's client. Only a running request needs the stream.
@MainActor final class ChatSession: ObservableObject {
    typealias Stream = (ChatRequest) -> AsyncThrowingStream<ChatChunk, Error>
    @Published private(set) var messages: [SRChatMessage] = []
    @Published private(set) var isStreaming = false
    private var task: Task<Void, Never>?

    func send(_ text: String, images: [Data], model: String, systemPrompt: String?, stream: Stream) {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !isStreaming, !trimmed.isEmpty || !images.isEmpty else { return }
        messages.append(.init(role: .user, text: trimmed, images: images))
        reply(model: model, systemPrompt: systemPrompt, stream: stream)
    }

    func regenerate(model: String, systemPrompt: String?, stream: Stream) {
        guard !isStreaming, messages.last?.role == .assistant else { return }
        messages.removeLast()
        reply(model: model, systemPrompt: systemPrompt, stream: stream)
    }

    func stop() {
        guard isStreaming else { return }
        task?.cancel()
        task = nil
        isStreaming = false
        if messages.last?.text.isEmpty == true {
            messages[messages.count - 1].failure = "Reply stopped."
        }
    }

    private func reply(model: String, systemPrompt: String?, stream: Stream) {
        var history = messages.compactMap(\.chatMessage)
        if let systemPrompt, !systemPrompt.isEmpty { history.insert(.system(systemPrompt), at: 0) }
        let chunks = stream(ChatRequest(model: model, messages: history))
        let index = messages.count
        messages.append(.init(role: .assistant, text: ""))
        isStreaming = true
        task = Task { [weak self] in
            do {
                for try await chunk in chunks {
                    // A retry may already occupy the same index.
                    guard !Task.isCancelled, let self else { return }
                    if !chunk.text.isEmpty { self.messages[index].text += chunk.text }
                }
                guard !Task.isCancelled, let self else { return }
                if self.messages[index].text.isEmpty {
                    self.messages[index].failure = "No text was returned. Try again."
                }
            } catch {
                guard !Task.isCancelled else { return }
                self?.messages[index].failure = error.localizedDescription
            }
            self?.task = nil
            self?.isStreaming = false
        }
    }

    deinit { task?.cancel() }
}
#endif
