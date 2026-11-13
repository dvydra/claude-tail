import Foundation

/// A markdown body cut into what SwiftUI renders differently: fenced code goes
/// out monospaced and unwrapped, everything else through AttributedString's
/// markdown parser one block at a time (it handles inline styling only, so
/// headings, lists and quotes are recognised here).
public enum MDBlock: Equatable, Sendable {
    case code(lang: String, text: String)
    case heading(level: Int, text: String)
    case bullet(indent: Int, marker: String, text: String)
    case quote(String)
    case rule
    case paragraph(String)
    /// A table is passed through as monospaced text: it's laid out by column.
    case table(String)
}

public enum Markdown {
    public static func blocks(_ src: String) -> [MDBlock] {
        var out: [MDBlock] = []
        var para: [String] = []
        var table: [String] = []
        var fence: (marker: String, lang: String, lines: [String])?

        func flushPara() {
            if !para.isEmpty { out.append(.paragraph(para.joined(separator: "\n"))); para = [] }
        }
        func flushTable() {
            if !table.isEmpty { out.append(.table(table.joined(separator: "\n"))); table = [] }
        }

        for raw in src.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = String(raw)
            let trimmed = line.trimmingCharacters(in: .whitespaces)
            if var f = fence {
                if trimmed.hasPrefix(f.marker) && trimmed.allSatisfy({ String($0) == String(f.marker.first!) }) {
                    out.append(.code(lang: f.lang, text: f.lines.joined(separator: "\n")))
                    fence = nil
                } else {
                    f.lines.append(line)
                    fence = f
                }
                continue
            }
            if trimmed.hasPrefix("```") || trimmed.hasPrefix("~~~") {
                flushPara(); flushTable()
                let ch = trimmed.first!
                let marker = String(trimmed.prefix { $0 == ch })
                let lang = trimmed.dropFirst(marker.count).trimmingCharacters(in: .whitespaces)
                fence = (marker, lang, [])
                continue
            }
            if trimmed.hasPrefix("|") {
                flushPara()
                table.append(trimmed)
                continue
            }
            flushTable()
            if trimmed.isEmpty { flushPara(); continue }
            if trimmed == "---" || trimmed == "***" || trimmed == "___" {
                flushPara(); out.append(.rule); continue
            }
            if trimmed.hasPrefix("#") {
                let level = trimmed.prefix { $0 == "#" }.count
                let rest = trimmed.dropFirst(level)
                if level <= 6, rest.hasPrefix(" ") {
                    flushPara()
                    out.append(.heading(level: level, text: rest.trimmingCharacters(in: .whitespaces)))
                    continue
                }
            }
            if trimmed.hasPrefix(">") {
                flushPara()
                out.append(.quote(trimmed.dropFirst().trimmingCharacters(in: .whitespaces)))
                continue
            }
            if let b = bullet(line) {
                flushPara()
                out.append(b)
                continue
            }
            para.append(line)
        }
        if let f = fence { out.append(.code(lang: f.lang, text: f.lines.joined(separator: "\n"))) }
        flushPara(); flushTable()
        return out
    }

    /// `- x`, `* x`, `+ x` or `12. x`, with its indent in levels of two spaces.
    static func bullet(_ line: String) -> MDBlock? {
        let spaces = line.prefix { $0 == " " }.count
        let rest = line.dropFirst(spaces)
        if let c = rest.first, "-*+".contains(c), rest.dropFirst().hasPrefix(" ") {
            return .bullet(indent: spaces / 2, marker: "•", text: String(rest.dropFirst(2)))
        }
        let digits = rest.prefix { $0.isNumber }
        if !digits.isEmpty, digits.count < 4 {
            let after = rest.dropFirst(digits.count)
            if after.hasPrefix(". ") || after.hasPrefix(") ") {
                return .bullet(indent: spaces / 2, marker: digits + ".", text: String(after.dropFirst(2)))
            }
        }
        return nil
    }
}
