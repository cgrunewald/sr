import Foundation
import Testing
import os

@testable import SRClient

/// Answers requests from a closure instead of the network.
final class StubProtocol: URLProtocol, @unchecked Sendable {
    typealias Handler = @Sendable (URLRequest, Data) -> (status: Int, headers: [String: String], body: String)
    static let handler = OSAllocatedUnfairLock<Handler?>(initialState: nil)

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func stopLoading() {}

    override func startLoading() {
        // URLSession hands the body to a protocol as a stream.
        var body = request.httpBody ?? Data()
        if let stream = request.httpBodyStream {
            stream.open()
            var buffer = [UInt8](repeating: 0, count: 4096)
            while stream.hasBytesAvailable {
                let n = stream.read(&buffer, maxLength: buffer.count)
                if n <= 0 { break }
                body.append(buffer, count: n)
            }
            stream.close()
        }
        let reply = Self.handler.withLock { $0 }!(request, body)
        let response = HTTPURLResponse(
            url: request.url!, statusCode: reply.status, httpVersion: "HTTP/1.1", headerFields: reply.headers)!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: Data(reply.body.utf8))
        client?.urlProtocolDidFinishLoading(self)
    }
}

func makeClient(base: String = "https://sr.test:8787", _ handler: @escaping StubProtocol.Handler) -> SRClient {
    StubProtocol.handler.withLock { $0 = handler }
    let config = URLSessionConfiguration.ephemeral
    config.protocolClasses = [StubProtocol.self]
    return SRClient(baseURL: URL(string: base)!, apiKey: "sr-key", session: URLSession(configuration: config))
}

func json(_ data: Data) throws -> [String: Any] {
    try #require(try JSONSerialization.jsonObject(with: data) as? [String: Any])
}

@Suite(.serialized) struct SRClientTests {
    @Test func chatSendsTheRequestAndReadsTheReply() async throws {
        let seen = OSAllocatedUnfairLock<(URLRequest, Data)?>(initialState: nil)
        let client = makeClient { request, body in
            seen.withLock { $0 = (request, body) }
            return (200, ["X-SR-Ignored-Params": "max_tokens, seed"], """
                {"id":"chatcmpl-1","object":"chat.completion","model":"codex/default","choices":[{"index":0,\
                "finish_reason":"tool_calls","message":{"role":"assistant","content":null,"refusal":null,\
                "tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather",\
                "arguments":"{\\"city\\":\\"Paris\\"}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5,\
                "total_tokens":15,"prompt_tokens_details":{"cached_tokens":4}}}
                """)
        }
        let request = ChatRequest(
            model: "codex/default",
            messages: [
                .system("be brief"),
                .user([.text("what is this?"), .image(Data([1, 2, 3]), mediaType: "image/png")]),
            ],
            tools: [Tool(name: "get_weather", description: "Weather",
                         parameters: ["type": "object", "properties": ["city": ["type": "string"]], "required": ["city"]])],
            toolChoice: .function("get_weather"), parallelToolCalls: false,
            responseFormat: .jsonSchema(name: "answer", schema: ["type": "object"]),
            stop: ["END"], maxCompletionTokens: 64, choiceCount: 2, reasoningEffort: .low)
        let reply = try await client.chat(request)

        let (sent, body) = try #require(seen.withLock { $0 })
        #expect(sent.url?.absoluteString == "https://sr.test:8787/v1/chat/completions")
        #expect(sent.httpMethod == "POST")
        #expect(sent.value(forHTTPHeaderField: "Authorization") == "Bearer sr-key")
        let wire = try json(body)
        #expect(wire["model"] as? String == "codex/default")
        #expect(wire["stream"] == nil)
        #expect(wire["max_completion_tokens"] as? Int == 64)
        #expect(wire["n"] as? Int == 2)
        #expect(wire["reasoning_effort"] as? String == "low")
        #expect(wire["parallel_tool_calls"] as? Bool == false)
        #expect(wire["stop"] as? [String] == ["END"])
        let choice = try #require(wire["tool_choice"] as? [String: Any])
        #expect((choice["function"] as? [String: Any])?["name"] as? String == "get_weather")
        let tool = try #require((wire["tools"] as? [[String: Any]])?.first)
        #expect(tool["type"] as? String == "function")
        let function = try #require(tool["function"] as? [String: Any])
        #expect(function["name"] as? String == "get_weather")
        #expect(((function["parameters"] as? [String: Any])?["required"] as? [String]) == ["city"])
        let format = try #require(wire["response_format"] as? [String: Any])
        #expect(format["type"] as? String == "json_schema")
        #expect((format["json_schema"] as? [String: Any])?["name"] as? String == "answer")
        let messages = try #require(wire["messages"] as? [[String: Any]])
        #expect(messages[0]["content"] as? String == "be brief")
        let parts = try #require(messages[1]["content"] as? [[String: Any]])
        #expect(parts[0]["text"] as? String == "what is this?")
        #expect((parts[1]["image_url"] as? [String: Any])?["url"] as? String == "data:image/png;base64,AQID")

        #expect(reply.choices.first?.finishReason == .toolCalls)
        let call = try #require(reply.message?.toolCalls?.first)
        #expect(call.id == "call_1" && call.name == "get_weather")
        struct Args: Decodable { var city: String }
        #expect(try call.decodeArguments(Args.self).city == "Paris")
        #expect(reply.message?.content == nil)
        #expect(reply.usage?.totalTokens == 15 && reply.usage?.cachedTokens == 4)
        #expect(reply.ignoredParameters == ["max_tokens", "seed"])
    }

    /// A conversation that includes a tool call and its result must round-trip to the wire format.
    @Test func toolResultTurnIsEncoded() async throws {
        let seen = OSAllocatedUnfairLock<Data?>(initialState: nil)
        let client = makeClient(base: "http://10.0.0.2:8787/v1") { request, body in
            seen.withLock { $0 = body }
            #expect(request.url?.absoluteString == "http://10.0.0.2:8787/v1/chat/completions")
            return (200, [:], #"{"id":"x","model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"18C"}}]}"#)
        }
        let call = ToolCall(id: "call_1", name: "get_weather", arguments: #"{"city":"Paris"}"#)
        let reply = try await client.chat(.init(model: "m", messages: [
            .user("weather?"),
            ChatMessage(role: .assistant, toolCalls: [call]),
            .tool(callID: "call_1", content: "18C sunny"),
        ]))
        #expect(reply.text == "18C" && reply.choices[0].finishReason == .stop)
        let body = try #require(seen.withLock { $0 })
        let messages = try #require(try json(body)["messages"] as? [[String: Any]])
        #expect(messages[1]["content"] is NSNull)
        let sentCall = try #require((messages[1]["tool_calls"] as? [[String: Any]])?.first)
        #expect(sentCall["id"] as? String == "call_1" && sentCall["type"] as? String == "function")
        #expect((sentCall["function"] as? [String: Any])?["arguments"] as? String == #"{"city":"Paris"}"#)
        #expect(messages[2]["role"] as? String == "tool" && messages[2]["tool_call_id"] as? String == "call_1")
    }

    @Test func streamDeliversTextToolCallsAndUsage() async throws {
        let seen = OSAllocatedUnfairLock<Data?>(initialState: nil)
        let base = #""id":"c1","object":"chat.completion.chunk","created":1,"model":"claude/default""#
        let client = makeClient { _, body in
            seen.withLock { $0 = body }
            return (200, ["Content-Type": "text/event-stream"], """
                data: {\(base),"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}],"usage":null}

                data: {\(base),"choices":[{"index":0,"delta":{"content":"Checking"},"finish_reason":null}],"usage":null}

                data: {\(base),"choices":[{"index":0,"delta":{"content":" now."},"finish_reason":null}],"usage":null}

                data: {\(base),"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_9","type":"function","function":{"name":"f","arguments":"{\\"x\\":"}}]},"finish_reason":null}],"usage":null}

                data: {\(base),"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":null}],"usage":null}

                data: {\(base),"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":null}

                data: {\(base),"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}

                data: [DONE]


                """)
        }
        var text = ""
        var all = ChatStreamAccumulator()
        for try await chunk in client.chatStream(.init(model: "claude/default", messages: [.user("go")])) {
            text += chunk.text
            all.add(chunk)
        }
        #expect(text == "Checking now.")
        let choice = try #require(all.choices.first)
        #expect(choice.message.text == "Checking now." && choice.finishReason == .toolCalls)
        #expect(choice.message.toolCalls == [ToolCall(id: "call_9", name: "f", arguments: #"{"x":1}"#)])
        #expect(all.usage?.totalTokens == 10)
        let body = try #require(seen.withLock { $0 })
        let wire = try json(body)
        #expect(wire["stream"] as? Bool == true)
        #expect((wire["stream_options"] as? [String: Any])?["include_usage"] as? Bool == true)
    }

    @Test func serverErrorsAreThrown() async throws {
        let limited = makeClient { _, _ in
            (429, ["Retry-After": "120"], #"{"error":{"message":"all claude accounts are at their limit","type":"rate_limit_exceeded","code":"rate_limit_exceeded"}}"#)
        }
        let request = ChatRequest(model: "claude/default", messages: [.user("hi")])
        let error = try await #require(throws: SRError.self) { _ = try await limited.chat(request) }
        #expect(error.isRateLimited && error.status == 429 && error.retryAfter == 120)
        #expect(error.message == "all claude accounts are at their limit")
        // The same failure before a stream starts.
        let streamError = try await #require(throws: SRError.self) {
            for try await _ in limited.chatStream(request) {}
        }
        #expect(streamError.isRateLimited)

        let unauthorized = makeClient { _, _ in
            (401, [:], #"{"error":{"message":"missing or invalid API key","code":"invalid_api_key"}}"#)
        }
        let denied = try await #require(throws: SRError.self) { _ = try await unauthorized.usage() }
        #expect(denied.isUnauthorized && denied.code == "invalid_api_key")
    }

    /// Once the stream has started, the server reports a failure as an event.
    @Test func errorInsideAStreamIsThrown() async throws {
        let client = makeClient { _, _ in
            (200, [:], """
                data: {"id":"c","model":"m","choices":[{"index":0,"delta":{"content":"par"},"finish_reason":null}]}

                data: {"error":{"message":"codex ended without a result","type":"upstream_error","code":"upstream_error"}}

                data: [DONE]

                """)
        }
        var text = ""
        let error = try await #require(throws: SRError.self) {
            for try await chunk in client.chatStream(.init(model: "m", messages: [.user("x")])) { text += chunk.text }
        }
        #expect(text == "par" && error.code == "upstream_error" && error.status == nil)
    }

    @Test func usageAndModels() async throws {
        let client = makeClient { request, _ in
            if request.url?.path == "/v1/models" {
                return (200, [:], #"{"object":"list","data":[{"id":"claude/default","object":"model","created":0,"owned_by":"claude"}]}"#)
            }
            #expect(request.url?.path == "/v1/usage" && request.httpMethod == "GET")
            return (200, [:], """
                {"object":"list","data":[
                 {"object":"account_usage","provider":"claude","account":"work","available":false,"available_at":1800000000,
                  "plan":"max","updated_at":1799990000,"windows":[{"name":"5h","used_percent":100,"resets_at":1800000000},
                  {"name":"7d","used_percent":41.5,"resets_at":1800400000}]},
                 {"object":"account_usage","provider":"codex","account":"default","available":true,"available_at":null,
                  "plan":"","updated_at":null,"windows":[]}]}
                """)
        }
        let usage = try await client.usage()
        #expect(usage.count == 2)
        let work = usage[0]
        #expect(work.id == "claude/work" && work.plan == "max" && !work.isAvailable)
        #expect(work.availableAt == Date(timeIntervalSince1970: 1_800_000_000))
        #expect(work.mostUsedWindow?.name == "5h" && work.mostUsedWindow?.remainingPercent == 0)
        #expect(work.windows[1].usedPercent == 41.5 && work.windows[1].remainingPercent == 58.5)
        let fresh = usage[1]
        #expect(fresh.isAvailable && fresh.plan == nil && fresh.updatedAt == nil && fresh.windows.isEmpty)
        #expect(try await client.models() == [Model(id: "claude/default", ownedBy: "claude")])
    }

    @Test func pairingLinks() throws {
        let link = try #require(PairingLink("  sr://pair?key=sr-abc%2B1&name=studio&url=https%3A%2F%2Fstudio.tail1.ts.net%3A8787\n"))
        #expect(link.serverURL.absoluteString == "https://studio.tail1.ts.net:8787")
        #expect(link.apiKey == "sr-abc+1" && link.name == "studio")
        // Without a name, the host stands in.
        #expect(PairingLink("sr://pair?key=k&url=http://10.0.0.2:8787")?.name == "10.0.0.2")
        for bad in ["https://example.com", "sr://pair?url=https://h", "sr://pair?key=k&url=ftp://h", "sr://other?key=k&url=https://h", ""] {
            #expect(PairingLink(bad) == nil, "accepted \(bad)")
        }
    }

    @Test func discoveryAndIdentity() async throws {
        let client = makeClient { request, _ in
            if request.url?.path == "/.well-known/sr" {
                #expect(request.value(forHTTPHeaderField: "Authorization") == nil)
                return (200, [:], #"{"service":"sr","name":"studio","auth":true}"#)
            }
            #expect(request.url?.path == "/v1/discover")
            return (200, [:], #"{"object":"list","data":[{"name":"studio","host":"studio.t.ts.net","url":"https://studio.t.ts.net:8787","os":"macOS","self":true},{"name":"pi","host":"pi.t.ts.net","url":"http://pi.t.ts.net:8787","os":"linux","self":false}]}"#)
        }
        let found = try await client.discover()
        #expect(found.map(\.name) == ["studio", "pi"] && found[0].isSelf && !found[1].isSelf)
        #expect(found[1].url.absoluteString == "http://pi.t.ts.net:8787")
        let identity = try await client.identity()
        #expect(identity.name == "studio" && identity.requiresKey)

        let other = makeClient { _, _ in (200, [:], #"{"service":"something-else"}"#) }
        let error = try await #require(throws: SRError.self) { _ = try await other.identity() }
        #expect(error.code == "not_sr")
    }

    @Test func jsonValueWritesWholeNumbersWithoutAFraction() throws {
        let schema: JSONValue = ["minimum": 1, "ratio": 0.5, "ok": true, "none": nil, "tags": ["a"]]
        let text = String(decoding: try JSONEncoder().encode(schema), as: UTF8.self)
        #expect(text.contains(#""minimum":1"#) && !text.contains("1.0") && text.contains(#""ratio":0.5"#))
        #expect(try JSONValue(json: text) == schema)
    }
}

/// Runs against a real server: SR_LIVE_URL=http://127.0.0.1:8787 SR_LIVE_KEY=… swift test --filter Live
@Suite(.enabled(if: ProcessInfo.processInfo.environment["SR_LIVE_URL"] != nil)) struct LiveTests {
    let client = SRClient(
        baseURL: URL(string: ProcessInfo.processInfo.environment["SR_LIVE_URL"] ?? "http://127.0.0.1:8787")!,
        apiKey: ProcessInfo.processInfo.environment["SR_LIVE_KEY"])
    let model = ProcessInfo.processInfo.environment["SR_LIVE_MODEL"] ?? "claude/haiku"

    @Test func reachabilityModelsAndUsage() async throws {
        #expect(await client.isReachable())
        #expect(try await client.models().contains { $0.id == "claude/default" })
        #expect(try await client.usage().contains { $0.provider == "claude" })
    }

    @Test func streamedChat() async throws {
        var text = ""
        var all = ChatStreamAccumulator()
        for try await chunk in client.chatStream(.init(model: model, messages: [.user("Reply with just: pong")])) {
            text += chunk.text
            all.add(chunk)
        }
        #expect(text.lowercased().contains("pong"))
        #expect(all.choices.first?.finishReason == .stop)
        #expect((all.usage?.totalTokens ?? 0) > 0)
    }

    @Test func toolCall() async throws {
        let reply = try await client.chat(.init(
            model: model, messages: [.user("What is the weather in Paris?")],
            tools: [Tool(name: "get_weather", description: "Get current weather for a city",
                         parameters: ["type": "object", "properties": ["city": ["type": "string"]], "required": ["city"]])],
            toolChoice: .required))
        struct Args: Decodable { var city: String }
        let call = try #require(reply.message?.toolCalls?.first)
        #expect(call.name == "get_weather")
        #expect(try call.decodeArguments(Args.self).city.lowercased().contains("paris"))
        #expect(reply.choices.first?.finishReason == .toolCalls)
    }
}
