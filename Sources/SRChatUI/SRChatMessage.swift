import Foundation
import SRClient

/// A visible message. Reuse its ID as the reply grows and across reloads.
public struct SRChatMessage: Identifiable, Equatable, Sendable {
    public enum Role: Sendable { case user, assistant }

    public let id: UUID
    public var role: Role
    public var text: String
    /// JPEG attachments, in display order.
    public var images: [Data]
    /// A displayable failure, kept separate from the model's reply.
    public var failure: String?

    public init(id: UUID = UUID(), role: Role, text: String, images: [Data] = [], failure: String? = nil) {
        self.id = id
        self.role = role
        self.text = text
        self.images = images
        self.failure = failure
    }

    /// Converts completed turns for the chat API, omitting failed or empty replies.
    public var chatMessage: ChatMessage? {
        switch role {
        case .user:
            if images.isEmpty { return .user(text) }
            return .user([.text(text)] + images.map { .image($0) })
        case .assistant:
            guard failure == nil, !text.isEmpty else { return nil }
            return .assistant(text)
        }
    }
}
