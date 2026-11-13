import Foundation

/// A GFM pipe table, parsed so the app can lay it out as a grid rather than
/// show its source.
public struct MDTable: Equatable, Sendable {
    public enum Align: Equatable, Sendable { case leading, center, trailing }

    public var header: [String]
    public var align: [Align]
    public var rows: [[String]]

    /// Parses a table block (lines starting with `|`). nil when the second line
    /// isn't a delimiter row, or a row has more cells than the header: then the
    /// source is shown as it is rather than with cells dropped (mdtable.go's
    /// rule, for the same reason).
    public static func parse(_ src: String) -> MDTable? {
        let lines = src.split(separator: "\n").map(String.init)
        guard lines.count >= 2 else { return nil }
        let header = cells(lines[0])
        let delim = cells(lines[1])
        guard !header.isEmpty, delim.count == header.count,
              delim.allSatisfy({ d in !d.isEmpty && d.allSatisfy { "-:".contains($0) } && d.contains("-") })
        else { return nil }
        let align: [Align] = delim.map { d in
            switch (d.hasPrefix(":"), d.hasSuffix(":")) {
            case (true, true): .center
            case (false, true): .trailing
            default: .leading
            }
        }
        var rows: [[String]] = []
        for line in lines.dropFirst(2) {
            var r = cells(line)
            if r.count > header.count { return nil }
            r += Array(repeating: "", count: header.count - r.count)
            rows.append(r)
        }
        return MDTable(header: header, align: align, rows: rows)
    }

    /// Splits `| a | b \| c |` into ["a", "b | c"]: outer pipes dropped,
    /// escaped pipes kept, pipes inside code spans kept.
    static func cells(_ line: String) -> [String] {
        var s = line.trimmingCharacters(in: .whitespaces)
        if s.hasPrefix("|") { s.removeFirst() }
        if s.hasSuffix("|"), !s.hasSuffix("\\|") { s.removeLast() }
        var out: [String] = []
        var cur = ""
        var inCode = false
        var prev: Character = " "
        for ch in s {
            if ch == "`" { inCode.toggle() }
            if ch == "|", !inCode, prev != "\\" {
                out.append(cur.trimmingCharacters(in: .whitespaces))
                cur = ""
            } else if ch == "|", prev == "\\" {
                cur.removeLast()
                cur.append("|")
            } else {
                cur.append(ch)
            }
            prev = ch
        }
        out.append(cur.trimmingCharacters(in: .whitespaces))
        return out
    }
}

/// Long user messages (usually pastes) fold to their first lines, as the
/// terminal's `c` does, so one giant paste doesn't bury the conversation.
public enum Fold {
    /// Lines over this fold.
    public static let threshold = 12
    /// How many lines a folded message keeps.
    public static let keep = 6

    /// The folded text and how many lines it hides, or nil when the body is
    /// short enough to show whole.
    public static func fold(_ body: String, threshold: Int = threshold, keep: Int = keep) -> (shown: String, hidden: Int)? {
        let lines = body.split(separator: "\n", omittingEmptySubsequences: false)
        guard lines.count > threshold else { return nil }
        return (lines.prefix(keep).joined(separator: "\n"), lines.count - keep)
    }
}
