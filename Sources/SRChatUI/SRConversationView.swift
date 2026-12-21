#if os(iOS) || os(macOS)
import SwiftUI

/// A complete chat surface driven by your data. Append a user message and
/// one assistant placeholder on send, then update the placeholder in place.
/// Use a separate view identity for each thread to keep drafts isolated.
public struct SRConversationView: View {
    private let messages: [SRChatMessage]
    private let isStreaming: Bool
    private let welcomeTitle: String
    private let suggestions: [String]
    private let placeholder: String
    private let assistantName: String
    private let allowsImages: Bool
    private let onSend: (String, [Data]) -> Void
    private let onStop: () -> Void
    private let onRegenerate: (() -> Void)?

    @Environment(\.srChatTheme) private var theme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @FocusState private var isComposing: Bool
    @State private var draft = ""
    @State private var followsReply = true
    @State private var previousHeight: CGFloat = 0
    private enum Anchor { case bottom }
    @Namespace private var transcript

    public init(messages: [SRChatMessage], isStreaming: Bool,
                welcomeTitle: String = "What can I help with?", suggestions: [String] = [],
                placeholder: String = "Message", assistantName: String = "Assistant",
                allowsImages: Bool = false, onSend: @escaping (String, [Data]) -> Void,
                onStop: @escaping () -> Void, onRegenerate: (() -> Void)? = nil) {
        self.messages = messages
        self.isStreaming = isStreaming
        self.welcomeTitle = welcomeTitle
        self.suggestions = suggestions
        self.placeholder = placeholder
        self.assistantName = assistantName
        self.allowsImages = allowsImages
        self.onSend = onSend
        self.onStop = onStop
        self.onRegenerate = onRegenerate
    }

    public var body: some View {
        VStack(spacing: 0) {
            GeometryReader { viewport in
                if messages.isEmpty {
                    ScrollView {
                        welcome.frame(maxWidth: .infinity, minHeight: viewport.size.height)
                    }
                } else {
                    conversation(height: viewport.size.height)
                }
            }
            .scrollDismissesKeyboard(.interactively)
            .onTapGesture { isComposing = false }

            SRChatComposer(text: $draft, isStreaming: isStreaming, placeholder: placeholder,
                           allowsImages: allowsImages, onSend: send, onStop: onStop)
                .focused($isComposing)
                .padding(.horizontal, 16)
                .padding(.vertical, 10)
                .frame(maxWidth: theme.maxWidth)
        }
        .tint(theme.accent)
        .background(theme.background)
    }

    private func send(_ text: String, images: [Data]) {
        followsReply = true
        onSend(text, images)
    }

    private func conversation(height: CGFloat) -> some View {
        ScrollViewReader { reader in
            ScrollView {
                VStack(spacing: 0) {
                    LazyVStack(spacing: theme.messageSpacing) {
                        ForEach(messages) { message in
                            let last = message.id == messages.last?.id
                            SRMessageView(message: message, isStreaming: last && isStreaming,
                                          assistantName: assistantName, onRegenerate: last ? onRegenerate : nil)
                        }
                    }
                    .padding(.horizontal, 18)
                    .padding(.vertical, 16)
                    .frame(maxWidth: theme.maxWidth)
                    .frame(maxWidth: .infinity)
                    Color.clear.frame(height: 1).id(Anchor.bottom)
                }
                .onGeometryChange(for: CGRect.self) { [transcript] proxy in
                    proxy.frame(in: .named(transcript))
                } action: { frame in
                    // Growth moves the bottom just like scrolling up. Only a
                    // scroll should turn off following the streaming reply.
                    if frame.height != previousHeight && followsReply {
                        reader.scrollTo(Anchor.bottom, anchor: .bottom)
                    } else {
                        followsReply = frame.maxY - height < 48
                    }
                    previousHeight = frame.height
                }
            }
            .coordinateSpace(name: transcript)
            .onChange(of: height) { _ in
                if followsReply { reader.scrollTo(Anchor.bottom, anchor: .bottom) }
            }
            .overlay(alignment: .bottom) {
                if !followsReply {
                    Button {
                        followsReply = true
                        withAnimation(reduceMotion ? nil : .easeOut(duration: 0.2)) {
                            reader.scrollTo(Anchor.bottom, anchor: .bottom)
                        }
                    } label: {
                        Image(systemName: "arrow.down")
                            .font(.body.weight(.medium))
                            .foregroundStyle(theme.foreground)
                            .frame(width: 44, height: 44)
                            .background(theme.background, in: Circle())
                            .overlay { Circle().stroke(theme.border) }
                            .shadow(color: .black.opacity(0.1), radius: 4, y: 2)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("Jump to latest")
                    .padding(.bottom, 6)
                }
            }
        }
    }

    private var welcome: some View {
        VStack(spacing: 18) {
            if let symbol = theme.assistantSymbol {
                Image(systemName: symbol)
                    .font(.system(.largeTitle, design: .rounded))
                    .foregroundStyle(theme.accent)
                    .frame(width: 72, height: 72)
                    .background(theme.accent.opacity(0.1), in: Circle())
                    .accessibilityHidden(true)
            }
            Text(welcomeTitle)
                .font(theme.titleFont)
                .multilineTextAlignment(.center)
                .accessibilityAddTraits(.isHeader)
            if !suggestions.isEmpty {
                VStack(spacing: 10) {
                    ForEach(suggestions.indices, id: \.self) { i in
                        Button { send(suggestions[i], images: []) } label: {
                            HStack(spacing: 12) {
                                Text(suggestions[i]).font(theme.bodyFont).multilineTextAlignment(.leading)
                                Spacer(minLength: 0)
                                Image(systemName: "arrow.up.right")
                                    .font(.callout.weight(.medium)).foregroundStyle(theme.accent)
                            }
                            .padding(.horizontal, 16)
                            .padding(.vertical, 14)
                            .background(theme.surface, in: RoundedRectangle(cornerRadius: theme.cornerRadius * 0.75))
                        }
                        .buttonStyle(.plain)
                        .disabled(isStreaming)
                    }
                }
                .padding(.top, 6)
            }
        }
        .foregroundStyle(theme.foreground)
        .frame(maxWidth: 440)
        .padding(24)
    }
}
#endif
