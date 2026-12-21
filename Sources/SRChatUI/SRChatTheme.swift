#if os(iOS) || os(macOS)
import SwiftUI

/// Styles a whole conversation or individual components. Use semantic colors
/// or asset catalog colors to adapt to light, dark and high-contrast modes.
public struct SRChatTheme: Sendable {
    public var accent: Color
    public var onAccent: Color = .white
    public var background: Color
    public var foreground: Color = .primary
    public var secondary: Color = .secondary
    public var surface: Color = .primary.opacity(0.055)
    public var border: Color = .primary.opacity(0.12)
    /// Leave nil to derive the bubble from the current accent.
    public var userBubble: Color?
    public var userText: Color = .primary
    public var assistantBubble: Color = .clear
    public var error: Color = .red
    /// The SF Symbol beside the assistant and above the welcome title. Set nil to hide.
    public var assistantSymbol: String? = "sparkles"
    public var titleFont: Font = .title2.bold()
    public var bodyFont: Font = .body
    public var codeFont: Font = .callout.monospaced()
    public var cornerRadius: CGFloat
    public var maxWidth: CGFloat = 760
    public var messageSpacing: CGFloat = 22

    public init(accent: Color = .accentColor, userBubble: Color? = nil,
                userText: Color = .primary, cornerRadius: CGFloat = 20) {
        self.accent = accent
        self.userBubble = userBubble
        self.userText = userText
        self.cornerRadius = cornerRadius
        #if os(iOS)
        background = Color(uiColor: .systemBackground)
        #else
        background = Color(nsColor: .windowBackgroundColor)
        #endif
    }

    public static let standard = SRChatTheme()

    /// A saturated blue user bubble with a softer tint on controls.
    public static let ocean: SRChatTheme = {
        let blue = Color(red: 0.03, green: 0.37, blue: 0.76)
        return SRChatTheme(accent: blue, userBubble: blue, userText: .white)
    }()

    /// Rounded typography and softly tinted plum surfaces.
    public static let orchid: SRChatTheme = {
        var theme = SRChatTheme(accent: .purple, cornerRadius: 14)
        theme.titleFont = .system(.title2, design: .rounded, weight: .bold)
        theme.bodyFont = .system(.body, design: .rounded)
        theme.surface = .purple.opacity(0.07)
        theme.border = .purple.opacity(0.22)
        return theme
    }()
}

private struct ChatThemeKey: EnvironmentKey {
    static let defaultValue = SRChatTheme.standard
}

public extension EnvironmentValues {
    /// The theme inherited by all SRChatUI components.
    var srChatTheme: SRChatTheme {
        get { self[ChatThemeKey.self] }
        set { self[ChatThemeKey.self] = newValue }
    }
}

public extension View {
    /// Apply a theme to this chat, a subtree, or an entire window.
    func srChatTheme(_ theme: SRChatTheme) -> some View {
        environment(\.srChatTheme, theme)
    }
}
#endif
