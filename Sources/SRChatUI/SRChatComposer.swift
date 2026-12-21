#if os(iOS) || os(macOS)
import ImageIO
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

/// Multiline input with optional JPEG attachments. The draft remains editable
/// while a response streams and the send button becomes a stop button.
public struct SRChatComposer: View {
    @Binding private var text: String
    private let isStreaming: Bool
    private let placeholder: String
    private let allowsImages: Bool
    private let onSend: (String, [Data]) -> Void
    private let onStop: () -> Void
    @Environment(\.srChatTheme) private var theme
    @State private var picks: [PhotosPickerItem] = []
    @State private var images: [Data] = []
    @State private var imageError = false

    public init(text: Binding<String>, isStreaming: Bool, placeholder: String = "Message",
                allowsImages: Bool = false, onSend: @escaping (String, [Data]) -> Void,
                onStop: @escaping () -> Void) {
        _text = text
        self.isStreaming = isStreaming
        self.placeholder = placeholder
        self.allowsImages = allowsImages
        self.onSend = onSend
        self.onStop = onStop
    }

    private var trimmed: String { text.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var canSend: Bool { picks.isEmpty && (images.isEmpty ? !trimmed.isEmpty : allowsImages) }

    public var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if !images.isEmpty { previews }
            if !picks.isEmpty { ProgressView("Preparing photos…").controlSize(.small) }
            if imageError || (!allowsImages && !images.isEmpty) {
                Text(imageError ? "A photo could not be loaded." : "Remove photos to send to this model.")
                    .font(.caption).foregroundStyle(theme.error)
            }
            HStack(alignment: .bottom, spacing: 2) {
                if allowsImages && images.count < 4 {
                    PhotosPicker(selection: $picks, maxSelectionCount: 4 - images.count, matching: .images) { [secondary = theme.secondary] in
                        Image(systemName: "photo").font(.title3)
                            .foregroundStyle(secondary)
                            .frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    .accessibilityLabel("Attach Images")
                    .disabled(!picks.isEmpty)
                }
                TextField(placeholder, text: $text, axis: .vertical)
                    .textFieldStyle(.plain)
                    .lineLimit(1...6)
                    .font(theme.bodyFont)
                    .foregroundStyle(theme.foreground)
                    .padding(.leading, allowsImages && images.count < 4 ? 0 : 12)
                    .padding(.vertical, 10)
                    .frame(minHeight: 44)
                    .accessibilityLabel(placeholder)
                Button {
                    if isStreaming { onStop() } else { submit() }
                } label: {
                    Image(systemName: isStreaming ? "stop.fill" : "arrow.up")
                        .font(.body.bold())
                        .foregroundStyle(isStreaming || canSend ? theme.onAccent : theme.secondary)
                        .frame(width: 36, height: 36)
                        .background(isStreaming || canSend ? theme.accent : theme.border, in: Circle())
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .accessibilityLabel(isStreaming ? "Stop" : "Send")
                .disabled(!isStreaming && !canSend)
                .keyboardShortcut(.return, modifiers: .command)
            }
        }
        .padding(5)
        .buttonStyle(.plain)
        .tint(theme.accent)
        .background(theme.surface, in: shape)
        .overlay { shape.stroke(theme.border, lineWidth: 1).allowsHitTesting(false) }
        .task(id: picks) {
            guard !picks.isEmpty else { return }
            var prepared: [Data] = []
            for item in picks {
                if let data = try? await item.loadTransferable(type: Data.self),
                   let jpeg = await Self.prepare(data) {
                    prepared.append(jpeg)
                }
                if Task.isCancelled { return }
            }
            imageError = prepared.count != picks.count
            images.append(contentsOf: prepared)
            picks = []
        }
    }

    private var shape: RoundedRectangle {
        RoundedRectangle(cornerRadius: theme.cornerRadius + 6, style: .continuous)
    }

    private var previews: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(images.indices, id: \.self) { index in
                    ChatPhoto(data: images[index], side: 68)
                        .overlay(alignment: .topTrailing) {
                            Button {
                                images.remove(at: index)
                            } label: {
                                Image(systemName: "xmark.circle.fill")
                                    .symbolRenderingMode(.palette)
                                    .foregroundStyle(.white, .black.opacity(0.7))
                                    .frame(width: 32, height: 32)
                            }
                            .accessibilityLabel("Remove Image")
                        }
                }
            }
        }
        .padding([.top, .horizontal], 6)
    }

    private func submit() {
        guard canSend else { return }
        onSend(trimmed, images)
        text = ""
        images = []
        imageError = false
    }

    /// Downsample before decoding a full camera image and apply its EXIF orientation.
    nonisolated static func prepare(_ data: Data) async -> Data? {
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: 1568
        ]
        let output = NSMutableData()
        guard let source = CGImageSourceCreateWithData(data as CFData, nil),
              let image = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary),
              let destination = CGImageDestinationCreateWithData(output, UTType.jpeg.identifier as CFString, 1, nil)
        else { return nil }
        CGImageDestinationAddImage(destination, image, [kCGImageDestinationLossyCompressionQuality: 0.8] as CFDictionary)
        return CGImageDestinationFinalize(destination) ? output as Data : nil
    }
}
#endif
