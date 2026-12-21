import SwiftData
import SwiftUI

/// Sidebar and conversation side by side; they collapse into a stack when
/// the window is narrow, and split again when the Duo is unfolded.
struct ChatSplitView: View {
    let server: Server

    @Environment(AppModel.self) private var app
    @Environment(\.modelContext) private var context
    @Query(sort: \ChatThread.updatedAt, order: .reverse) private var threads: [ChatThread]
    @State private var selection: UUID?

    var body: some View {
        NavigationSplitView {
            ThreadListView(server: server, threads: threads, selection: $selection, newChat: newChat)
        } detail: {
            if let thread = threads.first(where: { $0.id == selection }) {
                ChatView(thread: thread, server: server, newChat: newChat)
                    .id(thread.id)
            } else {
                ContentUnavailableView {
                    Label("No Chat Selected", systemImage: "bubble.left.and.bubble.right")
                } actions: {
                    Button("New Chat", action: newChat).buttonStyle(.borderedProminent)
                }
            }
        }
        .task(id: server.id) {
            app.serverID = server.id
            await app.refreshModels(from: server)
        }
        .onAppear {
            if selection == nil { newChat() }
        }
    }

    /// Opens an empty thread, reusing one that was never written in.
    private func newChat() {
        if let empty = threads.first(where: { $0.messages.isEmpty }) {
            empty.modelID = app.defaultModelID
            selection = empty.id
            return
        }
        let thread = ChatThread(modelID: app.defaultModelID)
        context.insert(thread)
        selection = thread.id
    }
}

struct ThreadListView: View {
    let server: Server
    let threads: [ChatThread]
    @Binding var selection: UUID?
    let newChat: () -> Void

    @Environment(\.modelContext) private var context
    @State private var search = ""
    @State private var renaming: ChatThread?
    @State private var newTitle = ""
    @State private var sheet: Sheet?

    enum Sheet: String, Identifiable {
        case usage, servers
        var id: String { rawValue }
    }

    /// Threads with messages, filtered by the search text, in date groups.
    private var groups: [(title: String, threads: [ChatThread])] {
        let shown = threads.filter { thread in
            guard !thread.messages.isEmpty || thread.id == selection else { return false }
            guard !search.isEmpty else { return true }
            return thread.title.localizedCaseInsensitiveContains(search)
                || thread.messages.contains { $0.text.localizedCaseInsensitiveContains(search) }
        }
        let calendar = Calendar.current
        let today = calendar.startOfDay(for: .now)
        let weekAgo = calendar.date(byAdding: .day, value: -7, to: today) ?? today
        let buckets: [(String, (Date) -> Bool)] = [
            ("Today", { $0 >= today }),
            ("Previous 7 Days", { $0 < today && $0 >= weekAgo }),
            ("Older", { $0 < weekAgo }),
        ]
        return buckets.compactMap { title, matches in
            let members = shown.filter { matches($0.updatedAt) }
            return members.isEmpty ? nil : (title, members)
        }
    }

    var body: some View {
        List(selection: $selection) {
            ForEach(groups, id: \.title) { group in
                Section(group.title) {
                    ForEach(group.threads) { thread in
                        ThreadRow(title: thread.title, model: thread.modelID)
                            .tag(thread.id)
                            .swipeActions {
                                Button("Delete", systemImage: "trash", role: .destructive) { delete(thread) }
                            }
                            .contextMenu {
                                Button("Rename", systemImage: "pencil") {
                                    newTitle = thread.title
                                    renaming = thread
                                }
                                Button("Delete", systemImage: "trash", role: .destructive) { delete(thread) }
                            }
                    }
                }
            }
        }
        .overlay {
            if groups.isEmpty {
                if search.isEmpty {
                    ContentUnavailableView("No Chats Yet", systemImage: "bubble.left", description: Text("Start one with the compose button."))
                } else {
                    ContentUnavailableView.search(text: search)
                }
            }
        }
        .searchable(text: $search, prompt: "Search chats")
        .navigationTitle("Chats")
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button("New Chat", systemImage: "square.and.pencil", action: newChat)
            }
            ToolbarItemGroup(placement: .bottomBar) {
                Button("Servers", systemImage: "server.rack") { sheet = .servers }
                Spacer()
                Button("Usage", systemImage: "gauge.with.dots.needle.33percent") { sheet = .usage }
            }
        }
        .sheet(item: $sheet) { sheet in
            NavigationStack {
                switch sheet {
                case .usage: UsageView(server: server)
                case .servers: ServersView(current: server)
                }
            }
        }
        .alert("Rename Chat", isPresented: Binding(get: { renaming != nil }, set: { if !$0 { renaming = nil } })) {
            TextField("Title", text: $newTitle)
            Button("Cancel", role: .cancel) {}
            Button("Rename") {
                let title = newTitle.trimmingCharacters(in: .whitespacesAndNewlines)
                if !title.isEmpty { renaming?.title = title }
            }
        }
    }

    private func delete(_ thread: ChatThread) {
        if selection == thread.id { selection = nil }
        context.delete(thread)
    }
}

struct ThreadRow: View {
    let title: String
    let model: String

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title).lineLimit(1)
            Text(model).font(.caption).foregroundStyle(.secondary)
        }
    }
}
