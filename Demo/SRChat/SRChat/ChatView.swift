import PhotosUI
import SRClient
import SwiftData
import SwiftUI

struct ChatView: View {
    @Bindable var thread: ChatThread
    let server: Server
    let newChat: () -> Void

    @Environment(AppModel.self) private var app
    @Environment(\.modelContext) private var context
    @FocusState private var isComposing: Bool

    var body: some View {
        let messages = thread.orderedMessages
        let isBusy = app.isStreaming(thread)
        ScrollView {
            LazyVStack(spacing: 18) {
                ForEach(messages) { message in
                    MessageRow(
                        message: message, isStreaming: app.streaming.contains(message.id),
                        isLast: message.id == messages.last?.id && !isBusy,
                        regenerate: { app.regenerate(in: thread, server: server, context: context) })
                }
            }
            .padding(.horizontal)
            .padding(.vertical, 12)
            // Keep lines readable when the window is wide (unfolded, iPad).
            .frame(maxWidth: 760)
            .frame(maxWidth: .infinity)
        }
        .defaultScrollAnchor(.bottom)
        .scrollDismissesKeyboard(.interactively)
        // Tapping the conversation puts the keyboard away.
        .onTapGesture { isComposing = false }
        .overlay {
            if messages.isEmpty {
                EmptyChatView { send($0, images: []) }
            }
        }
        .safeAreaInset(edge: .bottom) {
            Composer(isBusy: isBusy, isFocused: $isComposing, send: send, stop: { app.stop(thread) })
                .frame(maxWidth: 760)
                .frame(maxWidth: .infinity)
                .background(.bar)
        }
        .navigationTitle(thread.title)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .principal) {
                ModelMenu(selection: $thread.modelID, models: app.models)
            }
            ToolbarItem(placement: .primaryAction) {
                Button("New Chat", systemImage: "square.and.pencil", action: newChat)
                    .disabled(messages.isEmpty)
            }
        }
        .onChange(of: thread.modelID) { _, new in app.defaultModelID = new }
    }

    private func send(_ text: String, images: [Data]) {
        app.send(text, images: images, in: thread, server: server, context: context)
    }
}

/// Picks which subscription model the thread talks to.
struct ModelMenu: View {
    @Binding var selection: String
    let models: [Model]

    private var providers: [String] {
        var seen: [String] = []
        for model in models where !seen.contains(model.ownedBy) { seen.append(model.ownedBy) }
        return seen
    }

    var body: some View {
        Menu {
            Picker("Model", selection: $selection) {
                ForEach(providers, id: \.self) { provider in
                    Section(provider.capitalized) {
                        ForEach(models.filter { $0.ownedBy == provider }) { model in
                            Text(model.id).tag(model.id)
                        }
                    }
                }
                // Keep the current choice selectable while the list loads.
                if !models.contains(where: { $0.id == selection }) {
                    Text(selection).tag(selection)
                }
            }
        } label: {
            HStack(spacing: 4) {
                Text(selection).font(.headline)
                Image(systemName: "chevron.down").font(.caption2.weight(.semibold))
            }
            .foregroundStyle(.primary)
        }
        .accessibilityLabel("Model: \(selection)")
    }
}

struct EmptyChatView: View {
    let ask: (String) -> Void

    private let suggestions = [
        "Explain how a hash map works",
        "Draft a polite follow-up email",
        "Plan a 3-day trip to Lisbon",
        "Write a Swift function that debounces calls",
    ]

    var body: some View {
        VStack(spacing: 20) {
            Text("What can I help with?").font(.title2.weight(.semibold))
            VStack(spacing: 10) {
                ForEach(suggestions, id: \.self) { suggestion in
                    Button { ask(suggestion) } label: {
                        Text(suggestion)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 12)
                    }
                    .buttonStyle(.plain)
                    .background(.quaternary.opacity(0.6), in: .rect(cornerRadius: 14))
                }
            }
            .frame(maxWidth: 420)
        }
        .padding()
    }
}

struct MessageRow: View {
    let message: StoredMessage
    let isStreaming: Bool
    let isLast: Bool
    let regenerate: () -> Void

    var body: some View {
        if message.isUser {
            VStack(alignment: .trailing, spacing: 6) {
                if !message.images.isEmpty { ImageStrip(images: message.images) }
                if !message.text.isEmpty {
                    Text(message.text)
                        .textSelection(.enabled)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 10)
                        .background(.tint.opacity(0.18), in: .rect(cornerRadius: 18))
                }
            }
            .frame(maxWidth: .infinity, alignment: .trailing)
            .padding(.leading, 40)
            .contextMenu { CopyButton(text: message.text) }
        } else {
            VStack(alignment: .leading, spacing: 10) {
                if message.text.isEmpty && isStreaming {
                    ProgressView().controlSize(.small)
                } else {
                    MarkdownText(source: message.text)
                }
                if let failure = message.failure {
                    Label(failure, systemImage: "exclamationmark.triangle")
                        .font(.callout)
                        .foregroundStyle(.red)
                }
                if isLast {
                    HStack(spacing: 18) {
                        if !message.text.isEmpty { CopyButton(text: message.text).labelStyle(.iconOnly) }
                        Button(message.failure == nil ? "Regenerate" : "Retry", systemImage: "arrow.clockwise", action: regenerate)
                            .labelStyle(.iconOnly)
                    }
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .buttonStyle(.plain)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .contextMenu { CopyButton(text: message.text) }
        }
    }
}

struct CopyButton: View {
    let text: String

    var body: some View {
        Button("Copy", systemImage: "doc.on.doc") { UIPasteboard.general.string = text }
    }
}

struct ImageStrip: View {
    let images: [Data]

    var body: some View {
        HStack(spacing: 6) {
            ForEach(Array(images.enumerated()), id: \.offset) { _, data in
                if let image = UIImage(data: data) {
                    Image(uiImage: image)
                        .resizable()
                        .scaledToFill()
                        .frame(width: 120, height: 120)
                        .clipShape(.rect(cornerRadius: 12))
                }
            }
        }
    }
}

/// The message field, with image attachments and a send or stop button.
struct Composer: View {
    let isBusy: Bool
    var isFocused: FocusState<Bool>.Binding
    let send: (String, [Data]) -> Void
    let stop: () -> Void

    @State private var text = ""
    @State private var picks: [PhotosPickerItem] = []
    @State private var images: [Data] = []

    private var canSend: Bool {
        !isBusy && (!text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || !images.isEmpty)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if !images.isEmpty {
                ScrollView(.horizontal) {
                    HStack(spacing: 8) {
                        ForEach(Array(images.enumerated()), id: \.offset) { index, data in
                            if let image = UIImage(data: data) {
                                Image(uiImage: image)
                                    .resizable()
                                    .scaledToFill()
                                    .frame(width: 64, height: 64)
                                    .clipShape(.rect(cornerRadius: 10))
                                    .overlay(alignment: .topTrailing) {
                                        Button("Remove Image", systemImage: "xmark.circle.fill") {
                                            images.remove(at: index)
                                        }
                                        .labelStyle(.iconOnly)
                                        .symbolRenderingMode(.palette)
                                        .foregroundStyle(.white, .black.opacity(0.6))
                                        .padding(2)
                                    }
                            }
                        }
                    }
                }
                .scrollIndicators(.hidden)
            }
            HStack(alignment: .bottom, spacing: 10) {
                PhotosPicker(selection: $picks, maxSelectionCount: 4, matching: .images) {
                    Image(systemName: "photo.on.rectangle.angled").font(.title3)
                }
                .accessibilityLabel("Attach Images")
                .padding(.bottom, 7)

                TextField("Message", text: $text, axis: .vertical)
                    .lineLimit(1...6)
                    .focused(isFocused)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 9)
                    .background(.quaternary.opacity(0.7), in: .rect(cornerRadius: 20))

                Button(isBusy ? "Stop" : "Send", systemImage: isBusy ? "stop.circle.fill" : "arrow.up.circle.fill") {
                    if isBusy { stop() } else { submit() }
                }
                .labelStyle(.iconOnly)
                .font(.system(size: 32))
                .disabled(!isBusy && !canSend)
                .padding(.bottom, 1)
            }
        }
        .padding(.horizontal)
        .padding(.vertical, 8)
        .onChange(of: picks) { _, new in
            guard !new.isEmpty else { return }
            Task {
                for item in new {
                    if let data = try? await item.loadTransferable(type: Data.self), let jpeg = Self.prepare(data) {
                        images.append(jpeg)
                    }
                }
                picks = []
            }
        }
    }

    private func submit() {
        guard canSend else { return }
        send(text.trimmingCharacters(in: .whitespacesAndNewlines), images)
        text = ""
        images = []
    }

    /// Scales a photo down and re-encodes it as JPEG, so requests stay small.
    private static func prepare(_ data: Data) -> Data? {
        guard let image = UIImage(data: data) else { return nil }
        let longest = max(image.size.width, image.size.height)
        let scale = min(1, 1568 / longest)
        let size = CGSize(width: image.size.width * scale, height: image.size.height * scale)
        let format = UIGraphicsImageRendererFormat.default()
        format.scale = 1
        let resized = UIGraphicsImageRenderer(size: size, format: format).image { _ in
            image.draw(in: CGRect(origin: .zero, size: size))
        }
        return resized.jpegData(compressionQuality: 0.8)
    }
}
