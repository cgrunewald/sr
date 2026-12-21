#if os(iOS) || os(macOS)
import SwiftUI

/// Renders a model reply: paragraphs with inline Markdown, headings, and
/// fenced code blocks with a copy button.
struct MarkdownText: View {
    @Environment(\.srChatTheme) private var theme
    let source: String

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            ForEach(Block.parse(source)) { block in
                switch block.kind {
                case .code(let language):
                    CodeBlock(code: block.text, language: language)
                case .heading(let level):
                    Text(Block.inline(block.text))
                        .font(level <= 1 ? theme.titleFont : level == 2 ? .title3.bold() : .headline)
                        .accessibilityAddTraits(.isHeader)
                        .padding(.top, 4)
                case .text:
                    Text(Block.inline(block.text))
                        .textSelection(.enabled)
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

struct Block: Identifiable {
    enum Kind: Equatable {
        case text
        case heading(Int)
        case code(String)
    }

    /// Position in the reply, which is stable while text streams in at the end.
    let id: Int
    let kind: Kind
    let text: String

    static func inline(_ text: String) -> AttributedString {
        let options = AttributedString.MarkdownParsingOptions(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        return (try? AttributedString(markdown: text, options: options)) ?? AttributedString(text)
    }

    /// Splits a reply into paragraphs, headings and code blocks. A code fence
    /// that is still open (the reply is streaming) is shown as code so far.
    static func parse(_ source: String) -> [Block] {
        var blocks: [Block] = []
        var paragraph: [String] = []
        var code: [String]?
        var language = ""

        func flush() {
            let text = paragraph.joined(separator: "\n").trimmingCharacters(in: .whitespacesAndNewlines)
            if !text.isEmpty { blocks.append(Block(id: blocks.count, kind: .text, text: text)) }
            paragraph = []
        }
        for line in source.split(separator: "\n", omittingEmptySubsequences: false).map(String.init) {
            let trimmed = line.trimmingCharacters(in: .whitespaces)
            if trimmed.hasPrefix("```") {
                if let lines = code {
                    blocks.append(Block(id: blocks.count, kind: .code(language), text: lines.joined(separator: "\n")))
                    code = nil
                } else {
                    flush()
                    language = String(trimmed.dropFirst(3)).trimmingCharacters(in: .whitespaces)
                    code = []
                }
            } else if code != nil {
                code?.append(line)
            } else if trimmed.isEmpty {
                flush()
            } else if let level = headingLevel(trimmed) {
                flush()
                let title = trimmed.drop { $0 == "#" }.trimmingCharacters(in: .whitespaces)
                blocks.append(Block(id: blocks.count, kind: .heading(level), text: title))
            } else if trimmed.hasPrefix("- ") || trimmed.hasPrefix("* ") {
                paragraph.append("•  " + trimmed.dropFirst(2))
            } else {
                paragraph.append(line)
            }
        }
        if let lines = code {
            blocks.append(Block(id: blocks.count, kind: .code(language), text: lines.joined(separator: "\n")))
        }
        flush()
        return blocks
    }

    private static func headingLevel(_ line: String) -> Int? {
        let hashes = line.prefix { $0 == "#" }.count
        guard (1...6).contains(hashes), line.dropFirst(hashes).first == " " else { return nil }
        return hashes
    }
}

private struct CodeBlock: View {
    let code: String
    let language: String
    @Environment(\.srChatTheme) private var theme

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(language.isEmpty ? "code" : language).font(.caption.weight(.medium))
                Spacer()
                CopyButton(text: code, label: "Copy Code")
            }
            .padding(.leading, 14)
            .padding(.trailing, 4)
            .foregroundStyle(theme.secondary)
            .background(theme.surface)
            ScrollView(.horizontal) {
                Text(verbatim: code)
                    .font(theme.codeFont)
                    .textSelection(.enabled)
                    .padding(14)
            }
        }
        .background(theme.surface)
        .clipShape(RoundedRectangle(cornerRadius: theme.cornerRadius * 0.65))
    }
}
#endif
