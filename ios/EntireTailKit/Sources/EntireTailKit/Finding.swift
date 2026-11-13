import Foundation

/// GET /v1/sessions/{id}/info: the terminal's `i` card, without the AI summary.
public struct SessionInfo: Codable, Hashable, Sendable {
    public struct Tokens: Codable, Hashable, Sendable {
        public var input: Int64
        public var output: Int64
        public var cacheRead: Int64
        public var cacheWrite: Int64

        public var total: Int64 { input + output + cacheRead + cacheWrite }
    }

    public struct Link: Codable, Hashable, Sendable, Identifiable {
        public var kind: String
        public var label: String
        public var url: String
        public var id: String { url }
    }

    public var id: String
    public var title: String?
    public var cwd: String?
    public var repo: String?
    public var branch: String?
    public var profile: String?
    public var path: String
    public var started: Int64?
    public var updated: Int64
    public var messages: Int
    public var model: String?
    public var tokens: Tokens
    public var links: [Link]
}

/// GET /v1/sessions/{id}/summary: the on-device AI summary.
public struct AISummary: Codable, Hashable, Sendable {
    public var headline: String
    public var summary: String
    public var keyPoints: [String]
    public var outcome: String
}

/// GET /v1/search: sessions whose content matched, best first.
public struct SearchResults: Codable, Sendable {
    public struct Hit: Codable, Hashable, Sendable, Identifiable {
        public var id: String
        public var title: String?
        public var repo: String?
        public var updated: Int64
        public var profile: String?
        /// False for a session only Entire knows (another machine): listed,
        /// but there's no transcript here to open.
        public var local: Bool
    }

    public var query: String
    public var hits: [Hit]
}

/// Token counts the way the terminal prints them: 300k, 1.2m.
public func compactCount(_ n: Int64) -> String {
    switch n {
    case ..<1000: return String(n)
    case ..<1_000_000:
        let k = Double(n) / 1000
        return k < 10 ? String(format: "%.1fk", k) : "\(Int(k.rounded()))k"
    default:
        return String(format: "%.1fm", Double(n) / 1_000_000)
    }
}
