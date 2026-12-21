import SRClient
import SwiftData
import SwiftUI

/// Paired servers, plus other sr servers found on the tailnet.
struct ServersView: View {
    let current: Server

    @Environment(AppModel.self) private var app
    @Environment(\.modelContext) private var context
    @Environment(\.dismiss) private var dismiss
    @Query(sort: \Server.addedAt) private var servers: [Server]
    @State private var discovered: [DiscoveredServer] = []
    @State private var discoveryNote: String?
    @State private var isSearching = true
    @State private var adding: PairingLink?
    @State private var isAddingManually = false

    /// Tailnet servers that are not paired yet.
    private var unpaired: [DiscoveredServer] {
        let known = Set(servers.compactMap { $0.url?.host })
        return discovered.filter { !known.contains($0.host) }
    }

    var body: some View {
        List {
            Section("Paired") {
                ForEach(servers) { server in
                    Button {
                        app.serverID = server.id
                        dismiss()
                    } label: {
                        // Row text in the label colour, not the button tint.
                        HStack {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(server.name).foregroundStyle(.primary)
                                Text(server.host).font(.caption).foregroundStyle(.secondary)
                            }
                            Spacer()
                            if server.id == current.id {
                                Image(systemName: "checkmark").foregroundStyle(Color.accentColor)
                            }
                        }
                    }
                    .tint(.primary)
                    .swipeActions {
                        Button("Remove", systemImage: "trash", role: .destructive) { app.remove(server, in: context) }
                    }
                }
            }

            Section {
                ForEach(unpaired) { found in
                    Button {
                        adding = PairingLink(serverURL: found.url, apiKey: "", name: found.name)
                    } label: {
                        HStack {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(found.name).foregroundStyle(.primary)
                                Text("\(found.host) · \(found.os)").font(.caption).foregroundStyle(.secondary)
                            }
                            Spacer()
                            Text("Pair").foregroundStyle(Color.accentColor)
                        }
                    }
                    .tint(.primary)
                }
                if isSearching {
                    HStack {
                        ProgressView()
                        Text("Looking for sr servers…").foregroundStyle(.secondary)
                    }
                } else if unpaired.isEmpty {
                    Text(discoveryNote ?? "No other sr servers found.").foregroundStyle(.secondary)
                }
            } header: {
                Text("On Your Tailnet")
            } footer: {
                Text("\(current.name) asks its Tailscale client which machines are online and checks each for sr. Pairing still needs that server’s code from “sr daemon pair”.")
            }

            Section {
                Button("Add a Server", systemImage: "plus") { isAddingManually = true }
            }
        }
        .navigationTitle("Servers")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() } }
        }
        .sheet(item: $adding) { link in
            NavigationStack { ConnectView(prefill: link, isSheet: true) }
        }
        .sheet(isPresented: $isAddingManually) {
            NavigationStack { ConnectView(prefill: nil, isSheet: true) }
        }
        .task { await search() }
        .refreshable { await search() }
    }

    private func search() async {
        guard let client = app.client(for: current) else { return }
        isSearching = true
        do {
            discovered = try await client.discover()
            discoveryNote = nil
        } catch {
            discoveryNote = AppModel.describe(error)
        }
        isSearching = false
    }
}
