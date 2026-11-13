import Foundation
import Testing
@testable import EntireTailKit

/// testdata/serve_contract.json is written by the Go tests from real server
/// output. Decoding it here is what keeps the app and the server in step.
struct ContractTests {
    struct Contract: Decodable {
        var records: RecordsPage
        var sessions: SessionsResponse
        var thread: ThreadDetail
        var prompts: [Prompt]
        var continued: Continued
        var info: SessionInfo
        var summary: AISummary
        var search: SearchResults
        var sessionTrails: SessionTrails
        var trails: TrailsDashboard
    }

    @Test func trailsDecode() throws {
        let c = try Self.load()
        let ch = try #require(c.sessionTrails.changes.first)
        #expect(ch.label == "claude-tail/26" && ch.project == "P52" && ch.gates.first?.outcome == "failed")
        #expect(c.sessionTrails.lines.first?.sev == "bad" && c.sessionTrails.lines.first?.offset == 1446)
        #expect(c.trails.trails.first?.active == true && c.trails.trails.first?.sessions.first?.agent == "claude")
    }

    @Test func findingDecodes() throws {
        let c = try Self.load()
        #expect(c.info.model == "claude-opus-5-5" && c.info.tokens.output == 3400 && c.info.links.first?.kind == "PR")
        #expect(c.summary.keyPoints == ["read API", "write API"])
        #expect(c.search.hits.map(\.local) == [true, false])
        #expect(c.search.hits.last?.profile == "personal")
    }

    @Test func compactCounts() {
        #expect(compactCount(950) == "950")
        #expect(compactCount(1200) == "1.2k")
        #expect(compactCount(300_000) == "300k")
        #expect(compactCount(1_234_567) == "1.2m")
    }

    @Test func promptsAndContinuedDecode() throws {
        let c = try Self.load()
        let perm = try #require(c.prompts.first)
        #expect(perm.isPermission && perm.tool == "Bash" && perm.detail == "go test ./...")
        let q = try #require(c.prompts.last)
        #expect(q.isQuestion && q.preamble == ["Tests pass. One thing first:"] && q.questions?.first?.options == ["Yes", "No"])
        #expect(c.continued.id == "aaaaaaaa-0000-0000-0000-000000000003")
    }

    @Test func threadDecodes() throws {
        let t = try Self.load().thread
        #expect(t.slug == "phone" && t.needsYou == true && t.waitingOn == "Daniel to try it")
        #expect(t.sections.map(\.title) == ["What it is", "Where it got to"])
        #expect(t.sections[1].body.contains("- session screen"))
    }

    static func load() throws -> Contract {
        let url = URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent() // EntireTailKitTests
            .deletingLastPathComponent() // Tests
            .deletingLastPathComponent() // EntireTailKit
            .deletingLastPathComponent() // ios
            .deletingLastPathComponent() // repo
            .appending(path: "testdata/serve_contract.json")
        return try JSONDecoder().decode(Contract.self, from: Data(contentsOf: url))
    }

    @Test func recordsDecode() throws {
        let page = try Self.load().records
        #expect(page.before == 0)
        #expect(page.end == 3218)
        #expect(!page.records.contains { $0.kind == .unknown }, "a record kind the app doesn't know")

        let kinds = Set(page.records.map(\.kind))
        #expect(kinds == [.user, .agent, .toolUse, .toolResult, .taskNote, .agentSpawn, .question])

        let agent = try #require(page.records.first { $0.kind == .agent && ($0.body ?? "").contains("```") })
        #expect(agent.slack?.contains("• item one") == true)

        let diffs = page.records.compactMap { $0.result?.diff }
        let diff = try #require(diffs.first)
        #expect(diff.map(\.sign) == [" ", "-", "+"])

        let q = try #require(page.records.first { $0.kind == .question }?.questions?.first)
        #expect(q.options == ["Fast — quick but rough", "Careful"])

        let spawn = try #require(page.records.first { $0.kind == .agentSpawn })
        #expect(spawn.agentDesc == "Investigate the flaky test")
    }

    @Test func sessionsDecode() throws {
        let s = try Self.load().sessions
        #expect(s.groups.count == 2)
        #expect(s.groups[0].thread?.slug == "phone")
        let running = s.groups[0].sessions[0]
        #expect(running.running && running.state == .thinking && running.pid == 7)
        #expect(s.groups[1].thread == nil)
        let exited = s.groups[1].sessions[0]
        #expect(exited.state == .exited && exited.isPersonal && !exited.running)
    }

    @Test func unknownValuesDontFail() throws {
        let json = #"{"kind":"SOMETHINGNEW","start":0,"end":1}"#
        let r = try JSONDecoder().decode(Record.self, from: Data(json.utf8))
        #expect(r.kind == .unknown)
        let s = try JSONDecoder().decode(SessionState.self, from: Data(#""sleeping""#.utf8))
        #expect(s == .unknown)
    }
}
