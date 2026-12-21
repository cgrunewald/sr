import Foundation
import SRChatUI
import SwiftData

/// A paired sr server. Its API key lives in the Keychain under `id`.
@Model final class Server {
    @Attribute(.unique) var id: UUID
    var name: String
    var urlString: String
    var addedAt: Date

    init(name: String, url: URL) {
        id = UUID()
        self.name = name
        urlString = url.absoluteString
        addedAt = .now
    }

    var url: URL? { URL(string: urlString) }
    var host: String { url?.host ?? urlString }
}

@Model final class ChatThread {
    @Attribute(.unique) var id: UUID
    var title: String
    var createdAt: Date
    var updatedAt: Date
    /// The model this thread talks to, such as "claude/default".
    var modelID: String
    @Relationship(deleteRule: .cascade, inverse: \StoredMessage.thread) var messages: [StoredMessage] = []

    static let untitled = "New chat"

    init(modelID: String) {
        id = UUID()
        title = Self.untitled
        createdAt = .now
        updatedAt = .now
        self.modelID = modelID
    }

    var orderedMessages: [StoredMessage] { messages.sorted { $0.createdAt < $1.createdAt } }
}

@Model final class StoredMessage {
    @Attribute(.unique) var id: UUID
    var isUser: Bool
    var text: String
    var createdAt: Date
    /// JPEG images attached to a user message.
    @Attribute(.externalStorage) var images: [Data]
    /// Why the reply failed, if it did.
    var failure: String?
    var thread: ChatThread?

    init(isUser: Bool, text: String, images: [Data] = []) {
        id = UUID()
        self.isUser = isUser
        self.text = text
        self.images = images
        createdAt = .now
    }
}

extension StoredMessage {
    var displayMessage: SRChatMessage {
        SRChatMessage(id: id, role: isUser ? .user : .assistant, text: text, images: images, failure: failure)
    }
}
