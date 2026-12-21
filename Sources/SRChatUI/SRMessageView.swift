#if os(iOS) || os(macOS)
import SwiftUI

/// A selectable message row, usable in your own list. Pass a regeneration
/// action only for the reply that can be replaced.
public struct SRMessageView: View {
    private let message: SRChatMessage
    private let isStreaming: Bool
    private let assistantName: String
    private let onRegenerate: (() -> Void)?
    @Environment(\.srChatTheme) private var theme

    public init(message: SRChatMessage, isStreaming: Bool = false,
                assistantName: String = "Assistant", onRegenerate: (() -> Void)? = nil) {
        self.message = message
        self.isStreaming = isStreaming
        self.assistantName = assistantName
        self.onRegenerate = onRegenerate
    }

    public var body: some View {
        Group {
            if message.role == .user {
                user
            } else {
                assistant
            }
        }
        .font(theme.bodyFont)
        .tint(theme.accent)
        .contextMenu {
            if !message.text.isEmpty { CopyButton(text: message.text) }
        }
    }

    private var user: some View {
        VStack(alignment: .trailing, spacing: 6) {
            if !message.images.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        ForEach(message.images.indices, id: \.self) { i in
                            ChatPhoto(data: message.images[i], side: 108)
                        }
                    }
                }
                .frame(maxWidth: CGFloat(message.images.count) * 114 - 6)
            }
            if !message.text.isEmpty {
                Text(verbatim: message.text)
                    .textSelection(.enabled)
                    .foregroundStyle(theme.userText)
                    .padding(.horizontal, 15)
                    .padding(.vertical, 11)
                    .background(theme.userBubble ?? theme.accent.opacity(0.13),
                                in: RoundedRectangle(cornerRadius: theme.cornerRadius, style: .continuous))
            }
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.leading, 38)
    }

    private var assistant: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 7) {
                if let symbol = theme.assistantSymbol {
                    Image(systemName: symbol)
                        .foregroundStyle(theme.accent)
                        .accessibilityHidden(true)
                }
                Text(assistantName).foregroundStyle(theme.secondary)
                if isStreaming {
                    ProgressView().controlSize(.small).accessibilityLabel("Generating reply")
                }
            }
            .font(.subheadline.weight(.semibold))
            if !message.text.isEmpty {
                MarkdownText(source: message.text)
                    .foregroundStyle(theme.foreground)
                    .lineSpacing(3)
            }
            if let failure = message.failure {
                Label(failure, systemImage: "exclamationmark.triangle")
                    .font(.callout)
                    .foregroundStyle(theme.error)
            }
            if !isStreaming {
                HStack(spacing: 2) {
                    if !message.text.isEmpty { CopyButton(text: message.text) }
                    if let onRegenerate {
                        Button(action: onRegenerate) {
                            if message.failure != nil {
                                Label("Retry", systemImage: "arrow.clockwise")
                                    .padding(.horizontal, 8).frame(minHeight: 44)
                            } else {
                                Label("Regenerate", systemImage: "arrow.clockwise")
                                    .labelStyle(.iconOnly).frame(width: 44, height: 44)
                                    .contentShape(Rectangle())
                            }
                        }
                    }
                }
                .padding(.leading, -9)
                .buttonStyle(.plain)
                .font(.callout)
                .foregroundStyle(theme.secondary)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(theme.assistantBubble == .clear ? 0 : 14)
        .background(theme.assistantBubble, in: RoundedRectangle(cornerRadius: theme.cornerRadius))
    }
}

struct CopyButton: View {
    let text: String
    var label: String = "Copy"
    @State private var copied = false

    var body: some View {
        Button {
            #if os(iOS)
            UIPasteboard.general.string = text
            #else
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(text, forType: .string)
            #endif
            copied = true
        } label: {
            Label(copied ? "Copied" : label, systemImage: copied ? "checkmark" : "doc.on.doc")
                .labelStyle(.iconOnly)
                .font(.callout)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .task(id: copied) {
            guard copied else { return }
            try? await Task.sleep(for: .seconds(1.5))
            copied = false
        }
    }
}

struct ChatPhoto: View {
    let data: Data
    let side: CGFloat
    @Environment(\.srChatTheme) private var theme

    var body: some View {
        #if os(iOS)
        let photo = UIImage(data: data).map { Image(uiImage: $0) }
        #else
        let photo = NSImage(data: data).map { Image(nsImage: $0) }
        #endif
        photo?.resizable().scaledToFill()
            .frame(width: side, height: side)
            .clipShape(RoundedRectangle(cornerRadius: theme.cornerRadius * 0.6))
            .accessibilityLabel("Attached photo")
    }
}
#endif
