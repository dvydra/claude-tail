import Foundation
import Testing
@testable import EntireTailKit

struct ListLayoutTests {
    func s(_ id: String, running: Bool, state: SessionState = .idle, updated: Int64 = 0, title: String? = nil) -> Session {
        Session(id: id, agent: "claude", title: title, running: running, state: state, updated: updated)
    }
    func t(_ slug: String, status: String = "open") -> ThreadInfo {
        ThreadInfo(slug: slug, name: "Thread \(slug)", status: status)
    }

    @Test func liveOnTopIncludingUnlinked() {
        let groups = [
            SessionGroup(thread: t("a"), sessions: [s("a1", running: true, updated: 10, title: "claude-tail-5b"), s("a0", running: false)]),
            SessionGroup(thread: t("b"), sessions: [s("b1", running: true, state: .needsYou, updated: 5)]),
            SessionGroup(thread: t("c"), sessions: []),
            SessionGroup(thread: t("d", status: "parked"), sessions: [s("d0", running: false)]),
            SessionGroup(thread: nil, sessions: [s("n1", running: true, updated: 20), s("n0", running: false)]),
        ]
        let l = ListLayout(groups)

        // needs-you first, then newest; the unlinked one is in Live too.
        #expect(l.live.map(\.id) == ["b1", "n1", "a1"])

        // a keeps only its exited session; b is all live so it's gone below;
        // c is an open thread with nothing running (Open fresh); d and the
        // no-thread group keep their exited sessions.
        #expect(l.rest.map { $0.thread?.slug } == ["a", "c", "d", nil])
        #expect(l.rest[0].sessions.map(\.id) == ["a0"])
        #expect(l.rest[3].sessions.map(\.id) == ["n0"])
    }

    @Test func threadNameLeads() {
        let onThread = ListedSession(session: s("x", running: true, title: "claude-tail-5b"), thread: t("a"))
        #expect(onThread.name == "Thread a")
        #expect(onThread.detail == "claude-tail-5b")
        let loose = ListedSession(session: s("y", running: true, title: "fix the build"), thread: nil)
        #expect(loose.name == "fix the build")
        #expect(loose.detail == nil)
    }

    @Test func find() {
        let groups = [SessionGroup(thread: t("a"), sessions: [s("a1", running: true)])]
        #expect(ListLayout.find("a1", in: groups)?.thread?.slug == "a")
        #expect(ListLayout.find("zz", in: groups) == nil)
    }
}
