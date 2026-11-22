import Foundation

// The wire types of `entire-tail serve` (serve_api.go). testdata/serve_contract.json
// pins them; ContractTests decodes that file, so a server change that breaks the
// app fails here.

public enum RecordKind: String, Codable, Sendable {
    case user = "USER"
    case agent = "CLAUDE"
    case toolUse = "TOOLUSE"
    case toolResult = "TOOLRESULT"
    case agentSpawn = "AGENTSPAWN"
    case question = "QUESTION"
    case taskNote = "TASKNOTE"
    case thinking = "THINKING"
    case unknown

    public init(from decoder: Decoder) throws {
        let raw = try decoder.singleValueContainer().decode(String.self)
        self = RecordKind(rawValue: raw) ?? .unknown
    }
}

public struct DiffLine: Codable, Hashable, Sendable {
    public var sign: String
    public var num: Int
    public var text: String
}

public struct ToolResult: Codable, Hashable, Sendable {
    public var summary: String?
    public var diff: [DiffLine]?
    public var output: [String]?
}

public struct Question: Codable, Hashable, Sendable {
    public var header: String?
    public var question: String
    public var options: [String]
}

public struct Record: Codable, Hashable, Sendable {
    public var kind: RecordKind
    public var ts: String?
    public var body: String?
    public var slack: String?
    public var name: String?
    public var summary: String?
    public var n: Int?
    public var result: ToolResult?
    public var done: Bool?
    public var apiError: Bool?
    public var msgId: String?
    public var agentDesc: String?
    public var agentType: String?
    public var qid: String?
    public var questions: [Question]?
    /// Byte span of the transcript line this record came from. Several records
    /// can share one line.
    public var start: Int64
    public var end: Int64

    public var isDone: Bool { done ?? false }
    public var isAPIError: Bool { apiError ?? false }
}

public struct RecordsPage: Codable, Sendable {
    public var records: [Record]
    /// Offset to pass as `before` for the previous page; 0 when this page starts the file.
    public var before: Int64
    /// Byte offset the page was read up to; the stream resumes from here.
    public var end: Int64
}

public enum SessionState: String, Codable, Sendable {
    case thinking
    case needsYou = "needs_you"
    case done
    case error
    case idle
    case exited
    case unknown

    public init(from decoder: Decoder) throws {
        let raw = try decoder.singleValueContainer().decode(String.self)
        self = SessionState(rawValue: raw) ?? .unknown
    }
}

/// What a session is blocked on, which the transcript doesn't hold yet: a
/// permission request (from the pending hooks) or a question (from the API
/// tap, with the text Claude wrote before asking, or from the hooks).
public struct Prompt: Codable, Hashable, Sendable {
    public var kind: String
    public var tool: String?
    public var summary: String?
    public var detail: String?
    public var questions: [Question]?
    public var preamble: [String]?

    public var isPermission: Bool { kind == "permission" }
    public var isQuestion: Bool { kind == "question" }
}

/// The stream's `continued` event: the session this one carries on in after a
/// /clear or a worktree fork.
public struct Continued: Codable, Hashable, Sendable {
    public var id: String
}

public struct Session: Codable, Hashable, Identifiable, Sendable {
    public var id: String
    public var agent: String
    public var title: String?
    public var cwd: String?
    public var branch: String?
    public var profile: String?
    public var running: Bool
    public var pid: Int?
    public var state: SessionState
    public var updated: Int64
    public var thread: String?
    /// iTerm tab colour of a running session's pane ("red", "blue", …).
    public var tabColor: String?
    /// What a running session waiting on you is blocked on.
    public var prompt: Prompt?

    public var isPersonal: Bool { profile == "personal" }

    /// What the row is called: the session title, else the folder name.
    public var label: String {
        if let t = title, !t.isEmpty { return t }
        if let c = cwd, !c.isEmpty { return (c as NSString).lastPathComponent }
        return String(id.prefix(8))
    }
}

public struct ThreadInfo: Codable, Hashable, Sendable {
    public var slug: String
    public var name: String
    public var status: String
    public var needsYou: Bool?
    public var next: String?
}

/// A thread in full (GET /v1/threads/{slug}): its thread.md sections as
/// markdown, in file order, empty ones left out.
public struct ThreadDetail: Codable, Hashable, Sendable {
    public struct Section: Codable, Hashable, Sendable {
        public var title: String
        public var body: String
    }

    public var slug: String
    public var name: String
    public var status: String
    public var needsYou: Bool?
    public var waitingOn: String?
    public var sections: [Section]
}

public struct SessionGroup: Codable, Hashable, Sendable {
    public var thread: ThreadInfo?
    public var sessions: [Session]
}

public struct SessionsResponse: Codable, Sendable {
    public var generatedAt: Int64
    public var groups: [SessionGroup]
}

public struct Folder: Codable, Hashable, Identifiable, Sendable {
    public var name: String
    public var dir: String
    public var updated: Int64
    public var id: String { dir }
}

public struct FoldersResponse: Codable, Sendable {
    public var folders: [Folder]
}

/// The reply to a launch (new session, resume, thread open). `id` is the
/// session the server minted, or empty when it could not pin one.
public struct LaunchResponse: Codable, Sendable {
    public var ok: Bool
    public var id: String?
}
