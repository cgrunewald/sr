import SRClient
import SwiftUI

/// Subscription usage for every account on the server.
struct UsageView: View {
    let server: Server

    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss
    @State private var accounts: [AccountUsage] = []
    @State private var failure: String?
    @State private var isLoaded = false

    var body: some View {
        List {
            if let failure {
                Label(failure, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
            }
            ForEach(accounts) { account in
                Section {
                    AccountUsageRow(account: account)
                } header: {
                    Text("\(account.provider.capitalized) · \(account.account)")
                }
            }
            if isLoaded && failure == nil {
                Section {
                } footer: {
                    Text("Claude usage refreshes with every chat. Codex usage is only learned from interactive “sr codex” sessions on the server, so it can be older.")
                }
            }
        }
        .overlay {
            if !isLoaded { ProgressView() }
        }
        .navigationTitle("Subscription Usage")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() } }
        }
        .refreshable { await load() }
        .task { await load() }
    }

    private func load() async {
        guard let client = app.client(for: server) else { return }
        do {
            accounts = try await client.usage()
            failure = nil
        } catch {
            failure = AppModel.describe(error)
        }
        isLoaded = true
    }
}

struct AccountUsageRow: View {
    let account: AccountUsage

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Label(
                    account.isAvailable ? "Available" : "At its limit",
                    systemImage: account.isAvailable ? "checkmark.circle.fill" : "pause.circle.fill"
                )
                .foregroundStyle(account.isAvailable ? .green : .orange)
                Spacer()
                if let plan = account.plan { Text(plan.capitalized).foregroundStyle(.secondary) }
            }
            if let until = account.availableAt, !account.isAvailable {
                Text("Free again \(until, format: .relative(presentation: .named))")
                    .font(.callout).foregroundStyle(.secondary)
            }
            if account.windows.isEmpty {
                Text("No usage reported yet").font(.callout).foregroundStyle(.secondary)
            }
            ForEach(account.windows, id: \.name) { window in
                VStack(alignment: .leading, spacing: 4) {
                    HStack {
                        Text(Self.title(window.name))
                        Spacer()
                        Text(window.usedPercent / 100, format: .percent.precision(.fractionLength(0)))
                            .monospacedDigit()
                    }
                    ProgressView(value: min(window.usedPercent, 100), total: 100)
                        .tint(window.usedPercent >= 90 ? .red : window.usedPercent >= 70 ? .orange : .accentColor)
                    if let resets = window.resetsAt {
                        Text("Resets \(resets, format: .relative(presentation: .named))")
                            .font(.caption).foregroundStyle(.secondary)
                    }
                }
            }
            if let updated = account.updatedAt {
                Text("Updated \(updated, format: .relative(presentation: .named))")
                    .font(.caption).foregroundStyle(.tertiary)
            }
        }
        .padding(.vertical, 4)
    }

    private static func title(_ window: String) -> String {
        switch window {
        case "5h": "5-hour limit"
        case "7d": "Weekly limit"
        default: "\(window) limit"
        }
    }
}
