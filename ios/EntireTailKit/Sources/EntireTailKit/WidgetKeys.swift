import Foundation

/// One key on the Home Screen widget: a running session, coloured by state,
/// the way streamdeck-agent-monitor draws a Stream Deck key.
public struct WidgetKey: Codable, Hashable, Identifiable, Sendable {
    public enum Color: String, Codable, Sendable {
        case error, needsYou, thinking, unread, idle
    }

    public var id: String
    public var label: String
    public var color: Color
    /// iTerm tab colour name ("red", "blue", …), nil when the tab has none.
    public var tabColor: String?
    public var personal: Bool

    public init(id: String, label: String, color: Color, tabColor: String?, personal: Bool) {
        self.id = id
        self.label = label
        self.color = color
        self.tabColor = tabColor
        self.personal = personal
    }
}

public enum WidgetKeys {
    /// The keys for a widget with `slots` keys: running sessions only, filled
    /// error → needs you → thinking → unread → idle, newest first within each.
    /// A finished session is green (unread) until it's opened on the phone
    /// after it last changed; `seen` holds that, session id → `updated`.
    public static func pick(_ groups: [SessionGroup], seen: [String: Int64], slots: Int) -> [WidgetKey] {
        var rows: [(key: WidgetKey, updated: Int64)] = []
        for g in groups {
            for s in g.sessions where s.running {
                rows.append((key(s, thread: g.thread, seen: seen), s.updated))
            }
        }
        rows.sort { a, b in
            let ra = rank(a.key.color), rb = rank(b.key.color)
            if ra != rb { return ra < rb }
            return a.updated > b.updated
        }
        return Array(rows.prefix(max(slots, 0)).map(\.key))
    }

    static func key(_ s: Session, thread: ThreadInfo?, seen: [String: Int64]) -> WidgetKey {
        WidgetKey(id: s.id, label: label(s, thread: thread), color: color(s, seen: seen),
                  tabColor: s.tabColor, personal: s.isPersonal)
    }

    /// The thread's name when the session is on one, else the folder name.
    static func label(_ s: Session, thread: ThreadInfo?) -> String {
        if let t = thread?.name, !t.isEmpty { return t }
        if let c = s.cwd, !c.isEmpty { return (c as NSString).lastPathComponent }
        return s.label
    }

    static func color(_ s: Session, seen: [String: Int64]) -> WidgetKey.Color {
        switch s.state {
        case .error: .error
        case .needsYou: .needsYou
        case .thinking: .thinking
        case .done: s.updated > (seen[s.id] ?? 0) ? .unread : .idle
        case .idle, .exited, .unknown: .idle
        }
    }

    static func rank(_ c: WidgetKey.Color) -> Int {
        switch c {
        case .error: 0
        case .needsYou: 1
        case .thinking: 2
        case .unread: 3
        case .idle: 4
        }
    }
}

/// What the app and the widget share through the App Group: the last session
/// list either of them fetched (so the widget has something to show when the
/// Mac is out of reach) and which sessions have been read on the phone.
public struct SharedStore: @unchecked Sendable {
    public static let appGroup = "group.io.entire.entiretail"

    // UserDefaults is thread-safe; it just isn't marked Sendable.
    let defaults: UserDefaults

    public init(defaults: UserDefaults? = UserDefaults(suiteName: SharedStore.appGroup)) {
        self.defaults = defaults ?? .standard
    }

    /// Session id → the `updated` it had when last opened on the phone.
    public var seen: [String: Int64] {
        (defaults.dictionary(forKey: "seen") as? [String: Int64])
            ?? (defaults.dictionary(forKey: "seen") as? [String: NSNumber])?.mapValues(\.int64Value)
            ?? [:]
    }

    /// Records that `id` was read at `updated`. Keeps only ids still listed,
    /// so the map doesn't grow forever.
    public func markSeen(_ id: String, updated: Int64, keep listed: Set<String>) {
        var m = seen.filter { listed.contains($0.key) }
        m[id] = max(m[id] ?? 0, updated)
        defaults.set(m.mapValues { NSNumber(value: $0) }, forKey: "seen")
    }

    public var lastSessions: SessionsResponse? {
        get {
            defaults.data(forKey: "lastSessions").flatMap { try? JSONDecoder().decode(SessionsResponse.self, from: $0) }
        }
        nonmutating set {
            defaults.set(newValue.flatMap { try? JSONEncoder().encode($0) }, forKey: "lastSessions")
        }
    }
}

/// The URL a widget key opens: `io.entire.entiretail://session/<id>`, the
/// app's own scheme (the OAuth callback uses it too, on another path).
public enum WidgetLink {
    public static func url(session id: String) -> URL {
        URL(string: "io.entire.entiretail://session/\(id)")!
    }

    public static func session(from url: URL) -> String? {
        guard url.scheme == "io.entire.entiretail", url.host() == "session" else { return nil }
        let id = url.lastPathComponent
        return id.isEmpty || id == "/" ? nil : id
    }
}
