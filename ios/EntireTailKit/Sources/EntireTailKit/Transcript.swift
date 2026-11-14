import Foundation

/// The records of one session as the app holds them: a window that grows
/// backwards as older pages load and forwards as the stream delivers.
public struct Transcript: Sendable {
    public private(set) var records: [Record] = []
    /// Offset of the page before the oldest loaded record; 0 once the start of
    /// the file is loaded.
    public private(set) var before: Int64 = 0
    /// Byte offset everything up to has been received; the stream resumes here.
    public private(set) var end: Int64 = 0
    public private(set) var loaded = false
    /// A message sent from the phone that the transcript doesn't hold yet,
    /// shown at once so a send doesn't look like nothing happened. The next
    /// user record from the stream replaces it.
    public private(set) var echo: Record?

    public init() {}

    public mutating func addEcho(_ text: String) {
        let ts = Date().formatted(.dateTime.hour(.twoDigits(amPM: .omitted)).minute(.twoDigits).second(.twoDigits))
        echo = Record(kind: .user, ts: ts, body: text, start: end, end: end)
    }

    public mutating func dropEcho() { echo = nil }

    public var hasOlder: Bool { loaded && before > 0 }

    /// Replaces everything with the newest page.
    public mutating func load(_ page: RecordsPage) {
        records = page.records
        before = page.before
        end = page.end
        loaded = true
    }

    /// Adds an older page in front. Records already held (by span) are skipped,
    /// so a page that overlaps the window can't duplicate a line.
    public mutating func prepend(_ page: RecordsPage) {
        let first = records.first?.start ?? Int64.max
        let older = page.records.filter { $0.end <= first }
        records.insert(contentsOf: older, at: 0)
        before = page.before
    }

    /// Adds streamed records. Records from lines already held are dropped: the
    /// server only sends whole lines starting at or after the offset we asked
    /// for, so anything before `end` is a repeat.
    public mutating func append(_ new: [Record], upTo newEnd: Int64) {
        let fresh = new.filter { $0.start >= end }
        records.append(contentsOf: fresh)
        if echo != nil, fresh.contains(where: { $0.kind == .user }) { echo = nil }
        if newEnd > end { end = newEnd }
    }

    /// A stable id per record: its line's start offset and its place within
    /// that line. Survives prepends, which plain indexes don't.
    public var ids: [String] {
        var out: [String] = []
        out.reserveCapacity(records.count)
        var prev: Int64 = -1
        var k = 0
        for r in records {
            k = r.start == prev ? k + 1 : 0
            prev = r.start
            out.append("\(r.start).\(k)")
        }
        return out
    }

    /// The question still waiting on an answer: the last QUESTION record with
    /// no user turn after it.
    public var openQuestion: Record? {
        for r in records.reversed() {
            switch r.kind {
            case .question: return r
            case .user: return nil
            default: continue
            }
        }
        return nil
    }

    /// The agent turns that end at or before `index`, newest last, back to the
    /// previous user turn. Copying one turn copies all of its text.
    public func agentTurn(endingAt index: Int) -> [Record] {
        guard records.indices.contains(index) else { return [] }
        var out: [Record] = []
        var i = index
        while i >= 0 {
            let r = records[i]
            if r.kind == .user { break }
            if r.kind == .agent { out.insert(r, at: 0) }
            i -= 1
        }
        return out
    }
}
