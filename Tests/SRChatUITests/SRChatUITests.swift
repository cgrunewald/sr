#if os(iOS) || os(macOS)
import Foundation
import SRClient
import SwiftUI
import Testing

@testable import SRChatUI

@MainActor struct SRChatUITests {
    private typealias Response = AsyncThrowingStream<ChatChunk, Error>

    private func chunk(_ text: String) throws -> ChatChunk {
        let data = try JSONSerialization.data(withJSONObject: [
            "id": "id", "model": "test", "choices": [["index": 0, "delta": ["content": text]]]
        ])
        return try JSONDecoder().decode(ChatChunk.self, from: data)
    }

    private func waitUntil(_ condition: () -> Bool) async throws {
        let deadline = ContinuousClock.now + .seconds(3)
        while !condition() && .now < deadline { try await Task.sleep(for: .milliseconds(10)) }
        try #require(condition())
    }

    @Test func sendsSingleRequestAndKeepsStableIdentity() async throws {
        let chat = ChatSession()
        let (stream, response) = Response.makeStream()
        chat.send("  Hi  ", images: [], model: "codex/default", systemPrompt: "Be brief") { request in
            #expect(request.model == "codex/default")
            #expect(request.messages == [.system("Be brief"), .user("Hi")])
            return stream
        }
        let replyID = chat.messages.last?.id
        chat.send("duplicate", images: [], model: "m", systemPrompt: nil) { _ in
            Issue.record("Sent twice")
            return stream
        }
        response.yield(try chunk("Good"))
        try await waitUntil { chat.messages.last?.text == "Good" }
        #expect(chat.isStreaming)
        response.yield(try chunk(" morning"))
        response.finish()
        try await waitUntil { !chat.isStreaming }
        #expect(chat.messages.last?.id == replyID)
        #expect(chat.messages.last?.text == "Good morning")
        chat.send("Again", images: [], model: "m", systemPrompt: nil) { request in
            #expect(request.messages == [.user("Hi"), .assistant("Good morning"), .user("Again")])
            return Response { $0.finish() }
        }
        try await waitUntil { !chat.isStreaming }
        #expect(chat.messages.last?.failure != nil)
    }

    @Test func stopAndRetryIgnoresLateEvents() async throws {
        let chat = ChatSession()
        let (first, old) = Response.makeStream()
        chat.send("Hello", images: [], model: "m", systemPrompt: nil) { _ in first }
        chat.stop()
        #expect(!chat.isStreaming)
        #expect(chat.messages.last?.failure != nil)
        let (second, current) = Response.makeStream()
        chat.regenerate(model: "m", systemPrompt: nil) { request in
            #expect(request.messages == [.user("Hello")])
            return second
        }
        old.yield(try chunk("stale"))
        old.finish()
        current.yield(try chunk("fresh"))
        current.finish()
        try await waitUntil { !chat.isStreaming }
        #expect(chat.messages.count == 2)
        #expect(chat.messages.last?.text == "fresh")
        #expect(chat.messages.last?.failure == nil)
    }

    @Test func failedPartialReplyIsVisibleButOmittedFromHistory() async throws {
        let chat = ChatSession()
        let (stream, response) = Response.makeStream()
        chat.send(" ", images: [], model: "m", systemPrompt: nil) { _ in stream }
        #expect(chat.messages.isEmpty)
        chat.send("", images: [Data([1])], model: "m", systemPrompt: nil) { request in
            #expect(request.messages == [.user([.text(""), .image(Data([1]))])])
            return stream
        }
        response.yield(try chunk("partial"))
        response.finish(throwing: URLError(.timedOut))
        try await waitUntil { !chat.isStreaming }
        let message = try #require(chat.messages.last)
        #expect(message.text == "partial")
        #expect(message.failure != nil)
        #expect(message.chatMessage == nil)
    }

    @Test func markdownKeepsUnfinishedCodeStable() throws {
        let source = "# Summary\n\n- First\n- Second\n\n```swift\nlet n = 1"
        let partial = Block.parse(source)
        let complete = Block.parse(source + "\n```")
        #expect(partial.map(\.kind) == [.heading(1), .text, .code("swift")])
        #expect(partial.last?.id == complete.last?.id)
        #expect(partial.last?.text == "let n = 1")
        #expect(complete.last?.text == "let n = 1")
    }

    @Test func themesAreScopedValues() {
        var theme = SRChatTheme.orchid
        theme.accent = .orange
        var environment = EnvironmentValues()
        environment.srChatTheme = theme
        #expect(environment.srChatTheme.accent == .orange)
        #expect(SRChatTheme.orchid.accent == .purple)
        #expect(EnvironmentValues().srChatTheme.accent == SRChatTheme.standard.accent)
    }
}
#endif
