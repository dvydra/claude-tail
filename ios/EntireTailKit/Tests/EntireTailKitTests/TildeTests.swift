import Foundation
import Testing
@testable import EntireTailKit

/// The Swift twin of tilde.go: Apple's markdown parser, like glamour, reads a
/// single `~` pair as strikethrough, so an iCloud Obsidian path lost its
/// tildes and had `md` struck out.
struct TildeTests {
    @Test func loneTildesAreEscaped() {
        #expect(Markdown.escapeLoneTildes("~/Library/Mobile Documents/iCloud~md~obsidian/x")
            == #"\~/Library/Mobile Documents/iCloud\~md\~obsidian/x"#)
    }

    @Test func doubleTildesStillStrike() {
        #expect(Markdown.escapeLoneTildes("~~gone~~ and a~b") == #"~~gone~~ and a\~b"#)
    }

    @Test func codeSpansAndAutolinksUntouched() {
        #expect(Markdown.escapeLoneTildes("`iCloud~md~obsidian` then ~x") == #"`iCloud~md~obsidian` then \~x"#)
        #expect(Markdown.escapeLoneTildes("``a ` b~c`` d~e") == #"``a ` b~c`` d\~e"#)
        #expect(Markdown.escapeLoneTildes("<https://x/~me/> ~") == #"<https://x/~me/> \~"#)
    }

    @Test func noTildeIsUnchanged() {
        #expect(Markdown.escapeLoneTildes("plain *text*") == "plain *text*")
    }

    /// The point of it: rendered, the path keeps its tildes and nothing is
    /// struck through.
    @Test func renderedPathKeepsTildes() throws {
        let src = Markdown.escapeLoneTildes("vault: iCloud~md~obsidian/Entire")
        let a = try AttributedString(markdown: src, options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace))
        #expect(String(a.characters) == "vault: iCloud~md~obsidian/Entire")
        #expect(!a.runs.contains { $0.inlinePresentationIntent?.contains(.strikethrough) == true })
    }
}
