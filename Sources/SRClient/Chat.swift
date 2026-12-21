import Foundation

// MARK: - Messages

public struct ChatMessage: Sendable, Hashable, Codable {
    public enum Role: String, Sendable, Codable {
        case system, developer, user, assistant, tool
    }

    public var role: Role
    public var content: Content?
    /// Tool calls the assistant made (assistant messages only).
    public var toolCalls: [ToolCall]?
    /// The call this message answers (tool messages only).
    public var toolCallID: String?

    public init(role: Role, content: Content? = nil, toolCalls: [ToolCall]? = nil, toolCallID: String? = nil) {
        self.role = role
        self.content = content
        self.toolCalls = toolCalls
        self.toolCallID = toolCallID
    }

    public static func system(_ text: String) -> ChatMessage { .init(role: .system, content: .text(text)) }
    public static func user(_ text: String) -> ChatMessage { .init(role: .user, content: .text(text)) }
    public static func user(_ parts: [ContentPart]) -> ChatMessage { .init(role: .user, content: .parts(parts)) }
    public static func assistant(_ text: String) -> ChatMessage { .init(role: .assistant, content: .text(text)) }
    /// The result of running a tool call, to send back to the model.
    public static func tool(callID: String, content: String) -> ChatMessage {
        .init(role: .tool, content: .text(content), toolCallID: callID)
    }

    /// The message's text, joining text parts if the content is in parts.
    public var text: String {
        switch content {
        case .text(let s): return s
        case .parts(let parts):
            return parts.compactMap { if case .text(let s) = $0 { s } else { nil } }.joined(separator: "\n")
        case nil: return ""
        }
    }

    enum CodingKeys: String, CodingKey {
        case role, content
        case toolCalls = "tool_calls"
        case toolCallID = "tool_call_id"
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(role, forKey: .role)
        // An assistant message that only calls tools has null content.
        if let content { try c.encode(content, forKey: .content) } else { try c.encodeNil(forKey: .content) }
        try c.encodeIfPresent(toolCalls, forKey: .toolCalls)
        try c.encodeIfPresent(toolCallID, forKey: .toolCallID)
    }
}

public enum Content: Sendable, Hashable, Codable {
    case text(String)
    case parts([ContentPart])

    public init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if let s = try? c.decode(String.self) {
            self = .text(s)
        } else {
            self = .parts(try c.decode([ContentPart].self))
        }
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        switch self {
        case .text(let s): try c.encode(s)
        case .parts(let p): try c.encode(p)
        }
    }
}

public enum ContentPart: Sendable, Hashable, Codable {
    case text(String)
    /// An image by URL: `https://…`, or a `data:` URL holding the image itself.
    case imageURL(String)

    /// An image from memory. Supported types: PNG, JPEG, GIF and WebP.
    public static func image(_ data: Data, mediaType: String = "image/jpeg") -> ContentPart {
        .imageURL("data:\(mediaType);base64,\(data.base64EncodedString())")
    }

    enum CodingKeys: String, CodingKey {
        case type, text
        case imageURL = "image_url"
    }
    private struct ImageURL: Codable { var url: String }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        switch try c.decode(String.self, forKey: .type) {
        case "image_url": self = .imageURL(try c.decode(ImageURL.self, forKey: .imageURL).url)
        default: self = .text(try c.decodeIfPresent(String.self, forKey: .text) ?? "")
        }
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        switch self {
        case .text(let s):
            try c.encode("text", forKey: .type)
            try c.encode(s, forKey: .text)
        case .imageURL(let url):
            try c.encode("image_url", forKey: .type)
            try c.encode(ImageURL(url: url), forKey: .imageURL)
        }
    }
}

// MARK: - Tools

/// A function the model may ask your app to run.
public struct Tool: Sendable, Hashable, Encodable {
    public var name: String
    public var description: String?
    /// JSON Schema for the arguments.
    public var parameters: JSONValue?

    public init(name: String, description: String? = nil, parameters: JSONValue? = nil) {
        self.name = name
        self.description = description
        self.parameters = parameters
    }

    private enum Outer: String, CodingKey { case type, function }
    private enum Inner: String, CodingKey { case name, description, parameters }

    public func encode(to encoder: Encoder) throws {
        var outer = encoder.container(keyedBy: Outer.self)
        try outer.encode("function", forKey: .type)
        var inner = outer.nestedContainer(keyedBy: Inner.self, forKey: .function)
        try inner.encode(name, forKey: .name)
        try inner.encodeIfPresent(description, forKey: .description)
        try inner.encodeIfPresent(parameters, forKey: .parameters)
    }
}

public enum ToolChoice: Sendable, Hashable, Encodable {
    /// The model decides whether to call a tool.
    case auto
    /// The model must not call a tool.
    case none
    /// The model must call some tool.
    case required
    /// The model must call this tool.
    case function(String)

    public func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        switch self {
        case .auto: try c.encode("auto")
        case .none: try c.encode("none")
        case .required: try c.encode("required")
        case .function(let name):
            try c.encode(["type": JSONValue.string("function"), "function": ["name": .string(name)]])
        }
    }
}

public struct ToolCall: Sendable, Hashable, Codable, Identifiable {
    public var id: String
    public var name: String
    /// The arguments as JSON text.
    public var arguments: String

    public init(id: String, name: String, arguments: String) {
        self.id = id
        self.name = name
        self.arguments = arguments
    }

    /// Decodes the arguments into your own type.
    public func decodeArguments<T: Decodable>(_ type: T.Type = T.self, decoder: JSONDecoder = .init()) throws -> T {
        try decoder.decode(T.self, from: Data(arguments.utf8))
    }

    private enum Outer: String, CodingKey { case id, type, function }
    private enum Inner: String, CodingKey { case name, arguments }

    public init(from decoder: Decoder) throws {
        let outer = try decoder.container(keyedBy: Outer.self)
        id = try outer.decode(String.self, forKey: .id)
        let inner = try outer.nestedContainer(keyedBy: Inner.self, forKey: .function)
        name = try inner.decode(String.self, forKey: .name)
        arguments = try inner.decode(String.self, forKey: .arguments)
    }

    public func encode(to encoder: Encoder) throws {
        var outer = encoder.container(keyedBy: Outer.self)
        try outer.encode(id, forKey: .id)
        try outer.encode("function", forKey: .type)
        var inner = outer.nestedContainer(keyedBy: Inner.self, forKey: .function)
        try inner.encode(name, forKey: .name)
        try inner.encode(arguments, forKey: .arguments)
    }
}

// MARK: - Request

public enum ResponseFormat: Sendable, Hashable, Encodable {
    case text
    /// The reply is a JSON object.
    case jsonObject
    /// The reply is JSON conforming to the schema.
    case jsonSchema(name: String, schema: JSONValue)

    public func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        switch self {
        case .text: try c.encode(["type": "text"])
        case .jsonObject: try c.encode(["type": "json_object"])
        case .jsonSchema(let name, let schema):
            try c.encode(["type": JSONValue.string("json_schema"),
                          "json_schema": ["name": .string(name), "schema": schema]])
        }
    }
}

public enum ReasoningEffort: String, Sendable, Encodable {
    case low, medium, high
}

public struct ChatRequest: Sendable, Encodable {
    /// `"claude/default"`, `"codex/default"`, `"claude/sonnet"`, … See `SRClient.models()`.
    public var model: String
    public var messages: [ChatMessage]
    public var tools: [Tool]?
    public var toolChoice: ToolChoice?
    /// Whether the model may call several tools in one reply (default true).
    public var parallelToolCalls: Bool?
    public var responseFormat: ResponseFormat?
    /// Generation ends before any of these strings.
    public var stop: [String]?
    /// Upper bound on generated tokens, thinking included. Supported by Claude Code.
    public var maxCompletionTokens: Int?
    /// Number of alternative replies (1–8).
    public var choiceCount: Int?
    public var reasoningEffort: ReasoningEffort?

    public init(
        model: String, messages: [ChatMessage], tools: [Tool]? = nil, toolChoice: ToolChoice? = nil,
        parallelToolCalls: Bool? = nil, responseFormat: ResponseFormat? = nil, stop: [String]? = nil,
        maxCompletionTokens: Int? = nil, choiceCount: Int? = nil, reasoningEffort: ReasoningEffort? = nil
    ) {
        self.model = model
        self.messages = messages
        self.tools = tools
        self.toolChoice = toolChoice
        self.parallelToolCalls = parallelToolCalls
        self.responseFormat = responseFormat
        self.stop = stop
        self.maxCompletionTokens = maxCompletionTokens
        self.choiceCount = choiceCount
        self.reasoningEffort = reasoningEffort
    }

    enum CodingKeys: String, CodingKey {
        case model, messages, tools, stop
        case toolChoice = "tool_choice"
        case parallelToolCalls = "parallel_tool_calls"
        case responseFormat = "response_format"
        case maxCompletionTokens = "max_completion_tokens"
        case choiceCount = "n"
        case reasoningEffort = "reasoning_effort"
    }
}

// MARK: - Response

/// Why the model stopped. New reasons from the server decode without error.
public struct FinishReason: RawRepresentable, Sendable, Hashable, Codable {
    public var rawValue: String
    public init(rawValue: String) { self.rawValue = rawValue }
    public init(from decoder: Decoder) throws { rawValue = try decoder.singleValueContainer().decode(String.self) }
    public func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        try c.encode(rawValue)
    }

    /// The reply is complete, or a stop sequence was reached.
    public static let stop = FinishReason(rawValue: "stop")
    /// `maxCompletionTokens` cut the reply off.
    public static let length = FinishReason(rawValue: "length")
    /// The model is asking for tools to be run; see `ChatMessage.toolCalls`.
    public static let toolCalls = FinishReason(rawValue: "tool_calls")
}

public struct TokenUsage: Sendable, Hashable, Decodable {
    public var promptTokens: Int
    public var completionTokens: Int
    public var totalTokens: Int
    /// The part of `promptTokens` served from the provider's cache.
    public var cachedTokens: Int

    enum CodingKeys: String, CodingKey {
        case promptTokens = "prompt_tokens"
        case completionTokens = "completion_tokens"
        case totalTokens = "total_tokens"
        case details = "prompt_tokens_details"
    }
    private struct Details: Decodable {
        var cached_tokens: Int?
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        promptTokens = try c.decodeIfPresent(Int.self, forKey: .promptTokens) ?? 0
        completionTokens = try c.decodeIfPresent(Int.self, forKey: .completionTokens) ?? 0
        totalTokens = try c.decodeIfPresent(Int.self, forKey: .totalTokens) ?? promptTokens + completionTokens
        cachedTokens = try c.decodeIfPresent(Details.self, forKey: .details)?.cached_tokens ?? 0
    }
}

public struct ChatCompletion: Sendable, Decodable {
    public struct Choice: Sendable, Decodable {
        public var index: Int
        public var message: ChatMessage
        public var finishReason: FinishReason?

        enum CodingKeys: String, CodingKey {
            case index, message
            case finishReason = "finish_reason"
        }
    }

    public var id: String
    public var model: String
    public var choices: [Choice]
    public var usage: TokenUsage?
    /// Request parameters the server accepted but could not honour.
    public var ignoredParameters: [String] = []

    enum CodingKeys: String, CodingKey { case id, model, choices, usage }

    /// The first choice's message.
    public var message: ChatMessage? { choices.first?.message }
    /// The first choice's text.
    public var text: String { message?.text ?? "" }
}

/// One piece of a streamed reply.
public struct ChatChunk: Sendable, Decodable {
    public struct ToolCallDelta: Sendable, Hashable, Decodable {
        public var index: Int
        public var id: String?
        public var name: String?
        public var arguments: String?

        private enum Outer: String, CodingKey { case index, id, function }
        private enum Inner: String, CodingKey { case name, arguments }

        public init(from decoder: Decoder) throws {
            let outer = try decoder.container(keyedBy: Outer.self)
            index = try outer.decodeIfPresent(Int.self, forKey: .index) ?? 0
            id = try outer.decodeIfPresent(String.self, forKey: .id)
            if let inner = try? outer.nestedContainer(keyedBy: Inner.self, forKey: .function) {
                name = try inner.decodeIfPresent(String.self, forKey: .name)
                arguments = try inner.decodeIfPresent(String.self, forKey: .arguments)
            }
        }
    }

    public struct Delta: Sendable, Decodable {
        public var content: String?
        public var toolCalls: [ToolCallDelta]?

        enum CodingKeys: String, CodingKey {
            case content
            case toolCalls = "tool_calls"
        }
    }

    public struct Choice: Sendable, Decodable {
        public var index: Int
        public var delta: Delta
        public var finishReason: FinishReason?

        enum CodingKeys: String, CodingKey {
            case index, delta
            case finishReason = "finish_reason"
        }
    }

    public var id: String
    public var model: String
    public var choices: [Choice]
    /// Present on the final chunk only.
    public var usage: TokenUsage?

    /// New text for the first choice, or "" if this chunk carries none.
    public var text: String { choices.first(where: { $0.index == 0 })?.delta.content ?? "" }
}

/// Builds complete messages out of streamed chunks.
public struct ChatStreamAccumulator: Sendable {
    private struct Partial: Sendable {
        var text = ""
        var calls: [Int: ToolCall] = [:]
        var finish: FinishReason?
    }
    private var partials: [Int: Partial] = [:]
    public private(set) var usage: TokenUsage?

    public init() {}

    public mutating func add(_ chunk: ChatChunk) {
        if let u = chunk.usage { usage = u }
        for choice in chunk.choices {
            var p = partials[choice.index] ?? Partial()
            p.text += choice.delta.content ?? ""
            for d in choice.delta.toolCalls ?? [] {
                var call = p.calls[d.index] ?? ToolCall(id: "", name: "", arguments: "")
                if let id = d.id { call.id = id }
                call.name += d.name ?? ""
                call.arguments += d.arguments ?? ""
                p.calls[d.index] = call
            }
            if let f = choice.finishReason { p.finish = f }
            partials[choice.index] = p
        }
    }

    /// The choices received so far, in index order.
    public var choices: [ChatCompletion.Choice] {
        partials.keys.sorted().map { index in
            let p = partials[index]!
            let calls = p.calls.keys.sorted().map { p.calls[$0]! }
            let message = ChatMessage(
                role: .assistant, content: p.text.isEmpty && !calls.isEmpty ? nil : .text(p.text),
                toolCalls: calls.isEmpty ? nil : calls)
            return .init(index: index, message: message, finishReason: p.finish)
        }
    }

    /// The first choice's message so far.
    public var message: ChatMessage? { choices.first?.message }
}
