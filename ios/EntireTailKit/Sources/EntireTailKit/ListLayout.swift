import Foundation

/// A session with the thread it's registered on, if any.
public struct ListedSession: Hashable, Identifiable, Sendable {
    public var session: Session
    public var thread: ThreadInfo?
    public var id: String { session.id }

    public init(session: Session, thread: ThreadInfo?) {
        self.session = session
        self.thread = thread
    }

    /// The row's name: the thread's when it's on one, since that's what the
    /// work is called; otherwise the session's own title.
    public var name: String { thread?.name ?? session.label }

    /// The second line's lead: the session's own title, shown only when the
    /// thread's name took the first line.
    public var detail: String? { thread == nil ? nil : session.label }
}

/// The session list as the app shows it: everything running on top, threads
/// or not, then the rest grouped by thread as the server sent them.
public struct ListLayout: Sendable {
    public var live: [ListedSession]
    /// Groups with their running sessions taken out. A group left empty is
    /// kept only when nothing of it is running and it's an open thread, since
    /// that's the "open it fresh" row; a thread whose work is all live is
    /// already shown above.
    public var rest: [SessionGroup]

    public init(_ groups: [SessionGroup]) {
        var live: [ListedSession] = []
        var rest: [SessionGroup] = []
        for g in groups {
            let running = g.sessions.filter(\.running)
            live += running.map { ListedSession(session: $0, thread: g.thread) }
            var stale = g
            stale.sessions = g.sessions.filter { !$0.running }
            if !stale.sessions.isEmpty || (running.isEmpty && g.thread?.status == "open") {
                rest.append(stale)
            }
        }
        // Waiting on you first, then the newest.
        live.sort { a, b in
            let an = a.session.state == .needsYou, bn = b.session.state == .needsYou
            if an != bn { return an }
            return a.session.updated > b.session.updated
        }
        self.live = live
        self.rest = rest
    }

    /// Looks a session up anywhere in the list, with its thread.
    public static func find(_ id: String, in groups: [SessionGroup]) -> ListedSession? {
        for g in groups {
            if let s = g.sessions.first(where: { $0.id == id }) { return ListedSession(session: s, thread: g.thread) }
        }
        return nil
    }
}
