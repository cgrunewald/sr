import Foundation
import Observation
import SRClient
import SwiftData

/// App-wide state: which server is in use, what it offers, and the replies
/// currently being generated.
@MainActor @Observable final class AppModel {
    /// The server requests go to.
    var serverID: UUID? {
        didSet { UserDefaults.standard.set(serverID?.uuidString, forKey: "serverID") }
    }
    /// The model new threads start with.
    var defaultModelID: String {
        didSet { UserDefaults.standard.set(defaultModelID, forKey: "defaultModelID") }
    }
    private(set) var models: [Model] = []
    /// A pairing link opened from outside the app, waiting to be confirmed.
    var pendingLink: PairingLink?

    /// Replies in progress, by assistant message id.
    private(set) var streaming: Set<UUID> = []
    private var tasks: [UUID: Task<Void, Never>] = [:]  // by thread id

    init() {
        serverID = UserDefaults.standard.string(forKey: "serverID").flatMap(UUID.init)
        defaultModelID = UserDefaults.standard.string(forKey: "defaultModelID") ?? "claude/default"
    }

    // MARK: Servers

    func client(for server: Server) -> SRClient? {
        guard let url = server.url else { return nil }
        return SRClient(baseURL: url, apiKey: Keychain.get(server.id.uuidString))
    }

    /// Checks that the address is an sr server that accepts the key, then saves it.
    func pair(url: URL, apiKey: String, name: String?, in context: ModelContext) async throws {
        let client = SRClient(baseURL: url, apiKey: apiKey)
        let identity = try await client.identity()
        let models = try await client.models()  // proves the key works
        let host = url.host ?? ""
        let existing = try context.fetch(FetchDescriptor<Server>()).first { $0.url?.host == host }
        let displayName = name ?? (identity.name.isEmpty ? host : identity.name)
        let server = existing ?? Server(name: displayName, url: url)
        server.name = displayName
        server.urlString = url.absoluteString
        if existing == nil { context.insert(server) }
        Keychain.set(apiKey, for: server.id.uuidString)
        try context.save()
        serverID = server.id
        self.models = models
        pendingLink = nil
    }

    func remove(_ server: Server, in context: ModelContext) {
        Keychain.remove(server.id.uuidString)
        if serverID == server.id { serverID = nil }
        context.delete(server)
        try? context.save()
    }

    func refreshModels(from server: Server) async {
        guard let client = client(for: server), let found = try? await client.models() else { return }
        models = found
    }

    // MARK: Chat

    func isStreaming(_ thread: ChatThread) -> Bool { tasks[thread.id] != nil }

    /// Adds the user's message to the thread and streams the reply.
    func send(_ text: String, images: [Data], in thread: ChatThread, server: Server, context: ModelContext) {
        let message = StoredMessage(isUser: true, text: text, images: images)
        message.thread = thread
        context.insert(message)
        if thread.title == ChatThread.untitled {
            let firstLine = text.split(whereSeparator: \.isNewline).first.map(String.init) ?? "Image"
            thread.title = String(firstLine.prefix(60))
        }
        reply(in: thread, server: server, context: context)
    }

    /// Replaces the last reply with a new one.
    func regenerate(in thread: ChatThread, server: Server, context: ModelContext) {
        if let last = thread.orderedMessages.last, !last.isUser {
            context.delete(last)
        }
        reply(in: thread, server: server, context: context)
    }

    func stop(_ thread: ChatThread) {
        tasks[thread.id]?.cancel()
    }

    private func reply(in thread: ChatThread, server: Server, context: ModelContext) {
        guard tasks[thread.id] == nil else { return }
        // Failed and empty replies are not part of the conversation.
        let history: [ChatMessage] = thread.orderedMessages
            .filter { $0.isUser || ($0.failure == nil && !$0.text.isEmpty) }
            .map { stored in
                guard stored.isUser else { return .assistant(stored.text) }
                guard !stored.images.isEmpty else { return .user(stored.text) }
                return .user([.text(stored.text)] + stored.images.map { .image($0, mediaType: "image/jpeg") })
            }
        let answer = StoredMessage(isUser: false, text: "")
        // Keep the reply after the message it answers even if clocks are coarse.
        answer.createdAt = max(.now, (thread.orderedMessages.last?.createdAt ?? .now).addingTimeInterval(0.001))
        answer.thread = thread
        context.insert(answer)
        thread.updatedAt = .now
        streaming.insert(answer.id)

        guard let client = client(for: server) else {
            answer.failure = "This server's address is not valid."
            streaming.remove(answer.id)
            return
        }
        let request = ChatRequest(model: thread.modelID, messages: history)
        let threadID = thread.id
        tasks[threadID] = Task {
            do {
                for try await chunk in client.chatStream(request) {
                    answer.text += chunk.text
                }
            } catch is CancellationError {
            } catch let error as URLError where error.code == .cancelled {
            } catch {
                answer.failure = Self.describe(error)
            }
            streaming.remove(answer.id)
            tasks[threadID] = nil
            thread.updatedAt = .now
            try? context.save()
        }
    }

    /// Turns an error into something the user can act on.
    static func describe(_ error: Error) -> String {
        if let error = error as? SRError {
            if error.isUnauthorized { return "The server rejected this app's key. Pair with it again." }
            if error.isRateLimited { return "Every account for this model is at its usage limit. \(error.message)" }
            return error.message
        }
        if let error = error as? URLError {
            switch error.code {
            case .cannotFindHost, .cannotConnectToHost, .timedOut, .dnsLookupFailed, .notConnectedToInternet,
                .networkConnectionLost:
                return "Can't reach the server. Check that Tailscale is connected on this device and the server is running."
            case .secureConnectionFailed, .serverCertificateUntrusted, .appTransportSecurityRequiresSecureConnection:
                return "A secure connection to the server could not be made. The server needs HTTPS (sr daemon install --tailscale)."
            default: break
            }
        }
        return error.localizedDescription
    }
}
