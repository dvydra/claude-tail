import Foundation

/// How long ago, in the fewest characters: "now", "4m", "2h", "3d", "5w".
/// The list's trailing column, where "1 min, 33 sec" pushed the name aside.
public enum ShortTime {
    public static func ago(_ unix: Int64, now: Date = Date()) -> String {
        let s = max(0, Int64(now.timeIntervalSince1970) - unix)
        switch s {
        case ..<60: return "now"
        case ..<3600: return "\(s / 60)m"
        case ..<86400: return "\(s / 3600)h"
        case ..<(86400 * 14): return "\(s / 86400)d"
        default: return "\(s / (86400 * 7))w"
        }
    }

    /// Spoken form for VoiceOver.
    public static func spoken(_ unix: Int64, now: Date = Date()) -> String {
        let f = RelativeDateTimeFormatter()
        f.unitsStyle = .full
        return f.localizedString(for: Date(timeIntervalSince1970: TimeInterval(unix)), relativeTo: now)
    }
}
