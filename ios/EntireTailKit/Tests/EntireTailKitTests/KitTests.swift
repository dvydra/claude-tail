import Foundation
import Testing
@testable import EntireTailKit

struct SSETests {
    func parse(_ text: String) -> [SSEEvent] {
        var p = SSEParser()
        var s = LineSplitter()
        var out: [SSEEvent] = []
        for b in Array(text.utf8) {
            if let line = s.push(b), let ev = p.feed(line) { out.append(ev) }
        }
        return out
    }

    @Test func serveFraming() {
        let evs = parse("event: records\nid: 120\ndata: [1]\n\n: ping\n\nevent: reset\ndata: {}\n\n")
        #expect(evs == [
            SSEEvent(event: "records", id: "120", data: "[1]"),
            SSEEvent(event: "reset", id: nil, data: "{}"),
        ])
    }

    @Test func crlfAndMultilineData() {
        let evs = parse("data: a\r\ndata: b\r\n\r\n")
        #expect(evs == [SSEEvent(event: "message", id: nil, data: "a\nb")])
    }

    @Test func eventNotEmittedUntilBlankLine() {
        #expect(parse("event: records\ndata: [1]\n").isEmpty)
    }
}

struct TranscriptTests {
    func rec(_ kind: RecordKind, _ start: Int64, _ end: Int64, body: String? = nil) -> Record {
        Record(kind: kind, body: body, start: start, end: end)
    }

    @Test func loadAppendPrepend() {
        var t = Transcript()
        t.load(RecordsPage(records: [rec(.user, 100, 200), rec(.agent, 200, 300)], before: 100, end: 300))
        #expect(t.hasOlder)

        // A stream that repeats a line already held only adds the new one.
        t.append([rec(.agent, 200, 300), rec(.toolUse, 300, 400)], upTo: 400)
        #expect(t.records.map(\.start) == [100, 200, 300])
        #expect(t.end == 400)

        // An older page overlapping the window doesn't duplicate.
        t.prepend(RecordsPage(records: [rec(.user, 0, 100), rec(.user, 100, 200)], before: 0, end: 200))
        #expect(t.records.map(\.start) == [0, 100, 200, 300])
        #expect(!t.hasOlder)
    }

    @Test func openQuestion() {
        var t = Transcript()
        let q = Record(kind: .question, questions: [Question(question: "Which?", options: ["a", "b"])], start: 10, end: 20)
        t.load(RecordsPage(records: [rec(.user, 0, 10), q, rec(.toolUse, 20, 30)], before: 0, end: 30))
        #expect(t.openQuestion?.start == 10)
        t.append([rec(.user, 30, 40)], upTo: 40)
        #expect(t.openQuestion == nil)
    }

    @Test func agentTurnCollectsTextBackToUser() {
        var t = Transcript()
        t.load(RecordsPage(records: [
            rec(.agent, 0, 5, body: "old"),
            rec(.user, 5, 10),
            rec(.agent, 10, 20, body: "one"),
            rec(.toolUse, 10, 20),
            rec(.agent, 20, 30, body: "two"),
        ], before: 0, end: 30))
        #expect(t.agentTurn(endingAt: 4).compactMap(\.body) == ["one", "two"])
    }

    @Test func attachmentMessageAddsUploadedPaths() {
        let a = [Attachment(name: "a.jpg", path: "/u/a.jpg"), Attachment(name: "b.pdf"), Attachment(name: "c.png", path: "/u/c.png")]
        #expect(Attachments.message(text: " look at these \n", attachments: a) == "look at these\n\nAttached: /u/a.jpg\nAttached: /u/c.png")
        #expect(Attachments.message(text: "", attachments: a) == "Attached: /u/a.jpg\nAttached: /u/c.png")
        #expect(Attachments.message(text: "hi", attachments: []) == "hi")
        #expect(Attachments.message(text: "hi", attachments: [Attachment(name: "x", failed: "too big")]) == "hi")
    }

    @Test func echoShowsUntilTheUserRecordLands() {
        var t = Transcript()
        t.load(RecordsPage(records: [rec(.agent, 0, 10)], before: 0, end: 10))
        t.addEcho("hello")
        #expect(t.echo?.body == "hello")
        #expect(t.echo?.kind == .user)
        // Agent output arriving first (the end of the previous turn) keeps it.
        t.append([rec(.agent, 10, 20)], upTo: 20)
        #expect(t.echo != nil)
        // The user turn landing replaces it.
        t.append([rec(.user, 20, 30)], upTo: 30)
        #expect(t.echo == nil)
        // A failed send takes it back.
        t.addEcho("again")
        t.dropEcho()
        #expect(t.echo == nil)
    }
}

struct PKCETests {
    @Test func challengeMatchesOpenSSL() {
        // Checked against: printf %s <verifier> | openssl dgst -sha256 -binary | base64url.
        #expect(PKCE.challenge(for: "dBjftJeZ4CVP-mJ92IZ0O3VY1DfTKKyOcxp0-mlxHXk") == "dQVoFwOwi2rD6YrSgApn43WukF7zR305I2thGwc9kvg")
    }

    @Test func verifierShape() {
        let v = PKCE.verifier()
        #expect(v.count == 43)
        #expect(v.allSatisfy { $0.isLetter || $0.isNumber || $0 == "-" || $0 == "_" })
    }

    @Test func authorizeURLAndCallback() {
        let c = OIDCConfig.drjelly
        #expect(c.callbackScheme == "io.entire.entiretail")
        let url = PKCE.authorizeURL(c, verifier: "v", state: "s1")
        let items = URLComponents(url: url, resolvingAgainstBaseURL: false)!.queryItems!
        #expect(items.first { $0.name == "redirect_uri" }?.value == "io.entire.entiretail:/oauth/callback")
        #expect(items.first { $0.name == "code_challenge_method" }?.value == "S256")
        #expect(url.absoluteString.hasPrefix("https://id.drjelly.org/authorize?"))

        #expect(PKCE.code(from: URL(string: "io.entire.entiretail:/oauth/callback?code=abc&state=s1")!, state: "s1") == "abc")
        #expect(PKCE.code(from: URL(string: "io.entire.entiretail:/oauth/callback?code=abc&state=evil")!, state: "s1") == nil)
        #expect(PKCE.code(from: URL(string: "io.entire.entiretail:/oauth/callback?error=access_denied&state=s1")!, state: "s1") == nil)
    }

    @Test func formEncoding() {
        let body = String(decoding: PKCE.form([("redirect_uri", "io.entire.entiretail:/oauth/callback"), ("a", "b c")]), as: UTF8.self)
        #expect(body == "redirect_uri=io.entire.entiretail%3A%2Foauth%2Fcallback&a=b%20c")
    }

    @Test func refreshKeepsOldRefreshToken() {
        let now = Date(timeIntervalSince1970: 1000)
        let t = Tokens(TokenResponse(accessToken: "a", idToken: nil, refreshToken: nil, expiresIn: 3600), now: now, previousRefresh: "r")
        #expect(t.refreshToken == "r")
        #expect(t.isFresh(at: now))
        #expect(!t.isFresh(at: now.addingTimeInterval(3550)))
    }
}

struct MarkdownTests {
    @Test func blocks() {
        let src = "# Title\n\nSome *text*\nmore\n\n- one\n  - two\n1. first\n\n```go\nfunc main() {}\n\n// x\n```\n> quoted\n---\n| a | b |\n|---|---|\n| 1 | 2 |"
        #expect(Markdown.blocks(src) == [
            .heading(level: 1, text: "Title"),
            .paragraph("Some *text*\nmore"),
            .bullet(indent: 0, marker: "•", text: "one"),
            .bullet(indent: 1, marker: "•", text: "two"),
            .bullet(indent: 0, marker: "1.", text: "first"),
            .code(lang: "go", text: "func main() {}\n\n// x"),
            .quote("quoted"),
            .rule,
            .table("| a | b |\n|---|---|\n| 1 | 2 |"),
        ])
    }

    @Test func unclosedFenceStillRenders() {
        #expect(Markdown.blocks("```\nhalf") == [.code(lang: "", text: "half")])
    }
}
