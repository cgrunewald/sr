import Foundation

/// An error reported by the sr server.
public struct SRError: Error, Sendable, Hashable, LocalizedError {
    /// The HTTP status, or nil for an error that arrived inside a stream.
    public var status: Int?
    /// For example `rate_limit_exceeded`, `invalid_api_key`, `model_not_found`.
    public var code: String?
    public var message: String
    /// For rate limits: how long until an account frees up, when known.
    public var retryAfter: TimeInterval?

    public var errorDescription: String? { message }
    /// Every subscription account for the model is at its usage limit.
    public var isRateLimited: Bool { status == 429 || code == "rate_limit_exceeded" }
    /// The API key is missing or wrong.
    public var isUnauthorized: Bool { status == 401 }
}

/// A client for a machine running `sr serve`, which serves models through
/// the server’s configured subscription accounts.
///
///     let sr = SRClient(baseURL: URL(string: "https://my-mac.example:8787")!, apiKey: key)
///     let reply = try await sr.chat(.init(model: "claude/default", messages: [.user("Hello")]))
///     print(reply.text)
public struct SRClient: Sendable {
    /// The server's address, with or without a trailing `/v1`.
    public let baseURL: URL
    private let apiKey: String?
    private let session: URLSession
    /// How long to wait for a reply to start. Agent CLIs can take a while.
    public var timeout: TimeInterval = 300

    /// - Parameters:
    ///   - apiKey: The key printed by `sr daemon key` (or `SR_API_KEY` on the server).
    ///     Keep it in the Keychain, not in source or UserDefaults.
    public init(baseURL: URL, apiKey: String? = nil, session: URLSession = .shared) {
        self.baseURL = baseURL
        self.apiKey = apiKey
        self.session = session
    }

    // MARK: Endpoints

    /// The models the server offers.
    public func models() async throws -> [Model] {
        try await get("models", as: List<Model>.self).data
    }

    /// Subscription usage for every account on the server.
    public func usage() async throws -> [AccountUsage] {
        try await get("usage", as: List<AccountUsage>.self).data
    }

    /// The other sr servers on the server's tailnet, itself included. The
    /// server finds them by asking its Tailscale client for its peers.
    public func discover() async throws -> [DiscoveredServer] {
        try await get("discover", as: List<DiscoveredServer>.self).data
    }

    /// Asks the address whether it is an sr server. Needs no API key.
    public func identity() async throws -> ServerIdentity {
        var request = URLRequest(url: root.appendingPathComponent(".well-known/sr"))
        request.timeoutInterval = 45  // a tailnet certificate can take a while the first time
        let (data, response) = try await session.data(for: request)
        _ = try Self.check(response, body: data)
        do {
            return try JSONDecoder().decode(ServerIdentity.self, from: data)
        } catch let error as SRError {
            throw error
        } catch {
            throw SRError(status: nil, code: "not_sr", message: "That address is not an sr server.")
        }
    }

    /// Whether the server answers at all. Does not check the API key.
    public func isReachable() async -> Bool {
        var request = URLRequest(url: root.appendingPathComponent("healthz"))
        request.timeoutInterval = 5
        guard let (_, response) = try? await session.data(for: request) else { return false }
        return (response as? HTTPURLResponse)?.statusCode == 200
    }

    /// Sends a chat and waits for the whole reply.
    public func chat(_ request: ChatRequest) async throws -> ChatCompletion {
        let (data, response) = try await session.data(for: try post(request, stream: false))
        let http = try Self.check(response, body: data)
        var completion = try Self.decode(ChatCompletion.self, from: data)
        completion.ignoredParameters = Self.ignored(http)
        return completion
    }

    /// Sends a chat and delivers the reply as it is generated.
    ///
    ///     for try await chunk in sr.chatStream(request) { text += chunk.text }
    ///
    /// Cancelling the consuming task stops the request.
    public func chatStream(_ request: ChatRequest) -> AsyncThrowingStream<ChatChunk, Error> {
        AsyncThrowingStream { continuation in
            let task = Task {
                do {
                    let (bytes, response) = try await session.bytes(for: try post(request, stream: true))
                    if (response as? HTTPURLResponse)?.statusCode != 200 {
                        var body = Data()
                        for try await byte in bytes { body.append(byte) }
                        _ = try Self.check(response, body: body)
                    }
                    for try await line in bytes.lines {
                        switch try ServerSentEvent.parse(line) {
                        case .chunk(let chunk): continuation.yield(chunk)
                        case .done:
                            continuation.finish()
                            return
                        case nil: continue
                        }
                    }
                    continuation.finish()
                } catch {
                    continuation.finish(throwing: error)
                }
            }
            continuation.onTermination = { _ in task.cancel() }
        }
    }

    // MARK: Plumbing

    private struct List<T: Decodable & Sendable>: Decodable, Sendable { var data: [T] }

    /// The server address without `/v1`.
    private var root: URL {
        baseURL.lastPathComponent == "v1" ? baseURL.deletingLastPathComponent() : baseURL
    }

    private func request(_ path: String) -> URLRequest {
        var request = URLRequest(url: root.appendingPathComponent("v1").appendingPathComponent(path))
        request.timeoutInterval = timeout
        if let apiKey { request.setValue("Bearer \(apiKey)", forHTTPHeaderField: "Authorization") }
        return request
    }

    private func get<T: Decodable>(_ path: String, as type: T.Type) async throws -> T {
        let (data, response) = try await session.data(for: request(path))
        _ = try Self.check(response, body: data)
        return try Self.decode(T.self, from: data)
    }

    /// The request body: the caller's fields plus the streaming switches.
    private struct Body: Encodable {
        var request: ChatRequest
        var stream: Bool

        enum CodingKeys: String, CodingKey {
            case stream
            case streamOptions = "stream_options"
        }

        func encode(to encoder: Encoder) throws {
            try request.encode(to: encoder)
            guard stream else { return }
            var c = encoder.container(keyedBy: CodingKeys.self)
            try c.encode(true, forKey: .stream)
            try c.encode(["include_usage": true], forKey: .streamOptions)
        }
    }

    private func post(_ chat: ChatRequest, stream: Bool) throws -> URLRequest {
        var request = request("chat/completions")
        request.httpMethod = "POST"
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        if stream { request.setValue("text/event-stream", forHTTPHeaderField: "Accept") }
        request.httpBody = try JSONEncoder().encode(Body(request: chat, stream: stream))
        return request
    }

    private static func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        do {
            return try JSONDecoder().decode(T.self, from: data)
        } catch {
            throw SRError(status: nil, code: "invalid_response",
                          message: "The server's reply could not be read: \(error.localizedDescription)")
        }
    }

    struct ErrorEnvelope: Decodable {
        struct Detail: Decodable {
            var message: String
            var code: String?
        }
        var error: Detail
    }

    /// Returns the response if it is a 200, otherwise throws the server's error.
    private static func check(_ response: URLResponse, body: Data) throws -> HTTPURLResponse {
        guard let http = response as? HTTPURLResponse else {
            throw SRError(status: nil, code: "invalid_response", message: "Not an HTTP response.")
        }
        guard http.statusCode != 200 else { return http }
        let detail = (try? JSONDecoder().decode(ErrorEnvelope.self, from: body))?.error
        throw SRError(
            status: http.statusCode, code: detail?.code,
            message: detail?.message ?? HTTPURLResponse.localizedString(forStatusCode: http.statusCode),
            retryAfter: http.value(forHTTPHeaderField: "Retry-After").flatMap(TimeInterval.init))
    }

    private static func ignored(_ http: HTTPURLResponse) -> [String] {
        (http.value(forHTTPHeaderField: "X-SR-Ignored-Params") ?? "")
            .split(separator: ",").map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
    }
}

/// One line of the server's event stream.
enum ServerSentEvent {
    case chunk(ChatChunk)
    case done

    /// Parses a line; nil for lines that carry no event (blank lines, comments).
    static func parse(_ line: String) throws -> ServerSentEvent? {
        guard line.hasPrefix("data:") else { return nil }
        let payload = line.dropFirst(5).trimmingCharacters(in: .whitespaces)
        if payload == "[DONE]" { return .done }
        let data = Data(payload.utf8)
        // A failure after the stream has started arrives as an error event.
        if let failure = try? JSONDecoder().decode(SRClient.ErrorEnvelope.self, from: data) {
            throw SRError(status: nil, code: failure.error.code, message: failure.error.message)
        }
        do {
            return .chunk(try JSONDecoder().decode(ChatChunk.self, from: data))
        } catch {
            throw SRError(status: nil, code: "invalid_response",
                          message: "A stream event could not be read: \(error.localizedDescription)")
        }
    }
}
