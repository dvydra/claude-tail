import Foundation

/// A trail status line: what the terminal tail prints into the transcript when
/// a watched change moves (CI, gates, findings, merge state).
public struct TrailLine: Codable, Hashable, Sendable {
    public var text: String
    public var sev: String // neutral | good | warn | bad | merged
    public var url: String?
    /// Transcript byte offset it was printed at.
    public var offset: Int64
    public var at: Int64
}

/// One watched change, as the `g` panel shows it.
public struct TrailChange: Codable, Hashable, Sendable, Identifiable {
    public struct Gate: Codable, Hashable, Sendable {
        public var key: String
        public var outcome: String?
        public var last: String?
        public var detail: String?
        public var rationale: String?
        public var blocking: Bool?
    }

    public struct Agent: Codable, Hashable, Sendable {
        public var name: String
        public var verdict: String?
        public var runStatus: String?
        public var sev: String
    }

    public struct Finding: Codable, Hashable, Sendable {
        public var severity: String
        public var author: String?
        public var file: String?
        public var line: Int?
        public var body: String
    }

    public var key: String
    public var label: String
    public var project: String
    public var projectTitle: String?
    public var title: String?
    public var url: String?
    public var projectUrl: String?
    public var status: String?
    public var branch: String?
    public var base: String?
    public var headline: String
    public var headlineHint: String?
    public var headlineSev: String
    public var mergeable: Bool
    public var behindBy: Int?
    public var conflict: String?
    public var gates: [Gate]
    public var agents: [Agent]
    public var findings: [Finding]
    public var fetchedAt: Int64

    public var id: String { key }
}

/// GET /v1/sessions/{id}/trails.
public struct SessionTrails: Codable, Sendable {
    public var enabled: Bool
    public var branch: String?
    public var changes: [TrailChange]
    public var lines: [TrailLine]
    public var errors: [String: String]?
}

/// GET /v1/trails: the `entire trails` dashboard.
public struct TrailsDashboard: Codable, Sendable {
    public struct Session: Codable, Hashable, Sendable, Identifiable {
        public var key: String
        public var id: String
        public var agent: String
        public var name: String?
        public var active: Bool
    }

    public struct Row: Codable, Hashable, Sendable, Identifiable {
        public var key: String
        public var url: String
        public var repo: String
        public var title: String?
        public var status: String?
        public var branch: String?
        /// "Right now": an active session is on its branch.
        public var active: Bool
        public var lastAt: Int64
        public var stale: Bool?
        public var sessions: [Session]
        public var id: String { key }
    }

    public var updatedAt: Int64
    public var trails: [Row]
}

/// An entry in a session screen: a record, or a trail line placed among them.
public enum TimelineItem: Hashable, Sendable {
    case record(Int)
    case trail(TrailLine)
}

public enum Timeline {
    /// Places each trail line after the last record that ended at or before
    /// its offset, which is where the tail printed it. Lines from before the
    /// loaded window are left out; they belong with an older page.
    public static func merge(records: [Record], lines: [TrailLine]) -> [TimelineItem] {
        guard !lines.isEmpty else { return records.indices.map { .record($0) } }
        let firstStart = records.first?.start ?? 0
        var pending = lines.filter { $0.offset >= firstStart }.sorted { $0.offset < $1.offset }
        var out: [TimelineItem] = []
        out.reserveCapacity(records.count + pending.count)
        for (i, r) in records.enumerated() {
            // A line printed before this record's line was read goes before it.
            while let l = pending.first, l.offset < r.end, l.offset <= r.start, !out.isEmpty {
                out.append(.trail(l))
                pending.removeFirst()
            }
            out.append(.record(i))
        }
        out += pending.map { .trail($0) }
        return out
    }
}
