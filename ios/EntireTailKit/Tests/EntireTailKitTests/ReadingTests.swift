import Foundation
import Testing
@testable import EntireTailKit

struct MDTableTests {
    @Test func parsesAlignmentAndCells() throws {
        let t = try #require(MDTable.parse("| Name | Count | Note |\n|:--|--:|:-:|\n| a `x|y` | 3 | b \\| c |\n| short |"))
        #expect(t.header == ["Name", "Count", "Note"])
        #expect(t.align == [.leading, .trailing, .center])
        #expect(t.rows[0] == ["a `x|y`", "3", "b | c"])
        #expect(t.rows[1] == ["short", "", ""], "a short row is padded")
    }

    @Test func declinesWhatIsntATable() {
        #expect(MDTable.parse("| a |\n| b |") == nil, "no delimiter row")
        #expect(MDTable.parse("| a | b |\n|---|---|\n| 1 | 2 | 3 |") == nil, "extra cells are never dropped")
    }
}

struct QuoteTests {
    @Test func consecutiveQuoteLinesAreOneQuote() {
        #expect(Markdown.blocks("> one\n> two\n\n> three") == [.quote("one\ntwo"), .quote("three")])
    }
}

struct FoldTests {
    @Test func foldsLongBodies() {
        let body = (1...20).map { "line \($0)" }.joined(separator: "\n")
        let f = Fold.fold(body)
        #expect(f?.shown == (1...6).map { "line \($0)" }.joined(separator: "\n"))
        #expect(f?.hidden == 14)
        #expect(Fold.fold("short\nbody") == nil)
    }
}

struct ThemeTests {
    @Test func bundledThemesParse() {
        #expect(TailTheme.bundled.count >= 7)
        for t in TailTheme.bundled {
            for hex in [t.background, t.text, t.user, t.agent, t.dim, t.heading, t.code, t.codeBackground, t.strong, t.link, t.quote] {
                #expect(rgb(hex) != nil, "\(t.id): \(hex)")
            }
        }
        #expect(TailTheme.named("tokyo-night")?.name == "Tokyo Night")
        #expect(TailTheme.named("system") == nil)
    }
}
