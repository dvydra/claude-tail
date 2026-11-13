import Foundation
import Testing
@testable import EntireTailKit

struct WidgetKeysTests {
    func s(_ id: String, _ state: SessionState, updated: Int64 = 0, running: Bool = true, cwd: String? = nil,
           profile: String? = nil, tab: String? = nil) -> Session {
        Session(id: id, agent: "claude", title: "title-\(id)", cwd: cwd, profile: profile, running: running,
                state: state, updated: updated, tabColor: tab)
    }

    @Test func fillsByStateThenNewest() {
        let groups = [SessionGroup(thread: nil, sessions: [
            s("idle", .idle, updated: 99),
            s("think-old", .thinking, updated: 1),
            s("think-new", .thinking, updated: 5),
            s("needs", .needsYou),
            s("err", .error),
            s("done", .done, updated: 50),
            s("gone", .error, running: false),
        ])]
        let keys = WidgetKeys.pick(groups, seen: [:], slots: 8)
        #expect(keys.map(\.id) == ["err", "needs", "think-new", "think-old", "done", "idle"])
        #expect(keys.map(\.color) == [.error, .needsYou, .thinking, .thinking, .unread, .idle])
        #expect(WidgetKeys.pick(groups, seen: [:], slots: 4).map(\.id) == ["err", "needs", "think-new", "think-old"])
    }

    @Test func doneIsUnreadUntilOpenedAfterItChanged() {
        let groups = [SessionGroup(thread: nil, sessions: [s("d", .done, updated: 100)])]
        #expect(WidgetKeys.pick(groups, seen: ["d": 99], slots: 4).first?.color == .unread)
        #expect(WidgetKeys.pick(groups, seen: ["d": 100], slots: 4).first?.color == .idle)
    }

    @Test func labelIsThreadElseFolder() {
        let t = ThreadInfo(slug: "p", name: "Phone companion app", status: "open")
        let groups = [
            SessionGroup(thread: t, sessions: [s("a", .idle, updated: 2, cwd: "/Users/d/src/claude-tail")]),
            SessionGroup(thread: nil, sessions: [s("b", .idle, updated: 1, cwd: "/Users/d/src/claude-tail", profile: "personal", tab: "red")]),
        ]
        let keys = WidgetKeys.pick(groups, seen: [:], slots: 4)
        #expect(keys[0].label == "Phone companion app")
        #expect(keys[1].label == "claude-tail")
        #expect(keys[1].personal && keys[1].tabColor == "red")
        #expect(!keys[0].personal && keys[0].tabColor == nil)
    }

    @Test func linkRoundTrips() throws {
        #expect(WidgetLink.session(from: WidgetLink.url(session: "abc-123")) == "abc-123")
        #expect(WidgetLink.session(from: try #require(URL(string: "io.entire.entiretail:/oauth/callback?code=x"))) == nil)
        #expect(WidgetLink.session(from: try #require(URL(string: "io.entire.entiretail://session/"))) == nil)
    }

    @Test func sharedStoreSeenKeepsOnlyListed() throws {
        let d = try #require(UserDefaults(suiteName: "test-\(UUID())"))
        let store = SharedStore(defaults: d)
        store.markSeen("a", updated: 10, keep: ["a", "b"])
        store.markSeen("b", updated: 5, keep: ["a", "b"])
        store.markSeen("b", updated: 3, keep: ["b"])
        #expect(store.seen == ["b": 5])
    }

    @Test func sharedStoreLastSessionsRoundTrips() throws {
        let d = try #require(UserDefaults(suiteName: "test-\(UUID())"))
        let store = SharedStore(defaults: d)
        store.lastSessions = SessionsResponse(generatedAt: 7, groups: [SessionGroup(thread: nil, sessions: [s("x", .done, tab: "blue")])])
        #expect(store.lastSessions?.groups.first?.sessions.first?.tabColor == "blue")
    }
}
