import Foundation

/// What `sr daemon pair` hands to an app, as a QR code or link:
/// `sr://pair?url=https://host:8787&key=sr-…&name=host`.
public struct PairingLink: Sendable, Hashable {
    public var serverURL: URL
    public var apiKey: String
    /// The server's host name, for display.
    public var name: String

    public init(serverURL: URL, apiKey: String, name: String) {
        self.serverURL = serverURL
        self.apiKey = apiKey
        self.name = name
    }

    /// Parses a pairing link; nil if the text is not one.
    public init?(_ text: String) {
        guard let components = URLComponents(string: text.trimmingCharacters(in: .whitespacesAndNewlines)),
              components.scheme == "sr", components.host == "pair"
        else { return nil }
        let items = Dictionary(
            (components.queryItems ?? []).map { ($0.name, $0.value ?? "") }, uniquingKeysWith: { first, _ in first })
        guard let address = items["url"], let url = URL(string: address),
              let scheme = url.scheme, ["http", "https"].contains(scheme), url.host != nil,
              let key = items["key"], !key.isEmpty
        else { return nil }
        self.init(serverURL: url, apiKey: key, name: items["name"].flatMap { $0.isEmpty ? nil : $0 } ?? url.host!)
    }

    public init?(_ url: URL) { self.init(url.absoluteString) }
}

/// An sr server found on the tailnet.
public struct DiscoveredServer: Sendable, Hashable, Decodable, Identifiable {
    public var name: String
    /// The MagicDNS name.
    public var host: String
    public var url: URL
    public var os: String
    /// True for the server that answered the discovery request.
    public var isSelf: Bool

    public var id: String { host }

    enum CodingKeys: String, CodingKey {
        case name, host, url, os
        case isSelf = "self"
    }
}

/// How a server identifies itself before any key is known.
public struct ServerIdentity: Sendable, Hashable, Decodable {
    public var name: String
    /// Whether the server requires an API key.
    public var requiresKey: Bool

    enum CodingKeys: String, CodingKey {
        case service, name
        case requiresKey = "auth"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        guard try c.decode(String.self, forKey: .service) == "sr" else {
            throw SRError(status: nil, code: "not_sr", message: "That address is not an sr server.")
        }
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        requiresKey = try c.decodeIfPresent(Bool.self, forKey: .requiresKey) ?? true
    }
}
