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

        var prevQuote = false
        for raw in src.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = String(raw)
            let wasQuote = prevQuote
            prevQuote = false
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
                let text = trimmed.dropFirst().trimmingCharacters(in: .whitespaces)
                // Consecutive quote lines are one quote; a blank line ends it.
                if wasQuote, case let .quote(prev)? = out.last {
                    out[out.count - 1] = .quote(prev + "\n" + text)
                } else {
                    out.append(.quote(text))
                }
                prevQuote = true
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

    /// Escapes every lone `~` as `\~` so AttributedString's parser doesn't read
    /// a single-tilde pair as strikethrough (`iCloud~md~obsidian` lost both
    /// tildes and had `md` struck out). The twin of tilde.go, for one inline
    /// block: `~~double~~` still strikes through, and code spans and autolinks
    /// are copied as they are, since a backslash there would show.
    public static func escapeLoneTildes(_ s: String) -> String {
        guard s.contains("~") else { return s }
        let c = Array(s)
        var out = ""
        out.reserveCapacity(c.count + 8)
        var i = 0
        while i < c.count {
            // A code span: a backtick run up to the next run of the same length.
            if c[i] == "`" {
                var n = 0
                while i + n < c.count, c[i + n] == "`" { n += 1 }
                var j = i + n, close = -1
                while j < c.count {
                    if c[j] == "`" {
                        var m = 0
                        while j + m < c.count, c[j + m] == "`" { m += 1 }
                        if m == n { close = j + m; break }
                        j += m
                    } else { j += 1 }
                }
                let end = close == -1 ? i + n : close
                out += String(c[i..<end])
                i = end
                continue
            }
            // An autolink: `<scheme:…>` with no space inside.
            if c[i] == "<", let gt = c[(i + 1)...].firstIndex(of: ">") {
                let inner = c[(i + 1)..<gt]
                if inner.contains(":"), !inner.contains(" "), inner.first?.isLetter == true {
                    out += String(c[i...gt])
                    i = gt + 1
                    continue
                }
            }
            if c[i] == "~" {
                var n = 0
                while i + n < c.count, c[i + n] == "~" { n += 1 }
                out += n == 1 ? #"\~"# : String(repeating: "~", count: n)
                i += n
                continue
            }
            out.append(c[i])
            i += 1
        }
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
