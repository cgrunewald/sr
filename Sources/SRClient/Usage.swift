import Foundation

/// A model the server offers, such as `claude/default`.
public struct Model: Sendable, Hashable, Decodable, Identifiable {
    public var id: String
    /// Provider ID, such as `claude`, `codex`, `antigravity` or `grok`.
    public var ownedBy: String

    enum CodingKeys: String, CodingKey {
        case id
        case ownedBy = "owned_by"
    }
}

/// One rate-limit window of a subscription, such as the 5-hour or weekly limit.
public struct UsageWindow: Sendable, Hashable, Decodable {
    /// `"5h"`, `"7d"`, …
    public var name: String
    /// 0–100.
    public var usedPercent: Double
    public var resetsAt: Date?

    public var remainingPercent: Double { max(0, 100 - usedPercent) }

    enum CodingKeys: String, CodingKey {
        case name
        case usedPercent = "used_percent"
        case resetsAt = "resets_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decode(String.self, forKey: .name)
        usedPercent = try c.decode(Double.self, forKey: .usedPercent)
        resetsAt = try c.decodeIfPresent(Double.self, forKey: .resetsAt).map(Date.init(timeIntervalSince1970:))
    }
}

/// The last known subscription usage of one account on the server.
///
/// Run `sr status` on the server to refresh all accounts. Interactive sessions
/// and Claude API requests also update usage. Check `updatedAt` for freshness.
public struct AccountUsage: Sendable, Hashable, Decodable, Identifiable {
    public var provider: String
    public var account: String
    /// The subscription plan, when the provider reports it.
    public var plan: String?
    /// Whether the server will currently route requests to this account.
    public var isAvailable: Bool
    /// When a limited account becomes usable again.
    public var availableAt: Date?
    /// When the numbers were last refreshed; nil if never.
    public var updatedAt: Date?
    public var windows: [UsageWindow]

    public var id: String { "\(provider)/\(account)" }
    /// The fullest window, which is the one that limits the account.
    public var mostUsedWindow: UsageWindow? { windows.max { $0.usedPercent < $1.usedPercent } }

    enum CodingKeys: String, CodingKey {
        case provider, account, plan, windows
        case isAvailable = "available"
        case availableAt = "available_at"
        case updatedAt = "updated_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        provider = try c.decode(String.self, forKey: .provider)
        account = try c.decode(String.self, forKey: .account)
        let plan = try c.decodeIfPresent(String.self, forKey: .plan)
        self.plan = plan?.isEmpty == false ? plan : nil
        isAvailable = try c.decode(Bool.self, forKey: .isAvailable)
        availableAt = try c.decodeIfPresent(Double.self, forKey: .availableAt).map(Date.init(timeIntervalSince1970:))
        updatedAt = try c.decodeIfPresent(Double.self, forKey: .updatedAt).map(Date.init(timeIntervalSince1970:))
        windows = try c.decodeIfPresent([UsageWindow].self, forKey: .windows) ?? []
    }
}
