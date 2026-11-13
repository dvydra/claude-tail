import Foundation

/// One of entire-tail's bundled themes, as hex colours. The list itself
/// (`bundled`) is generated from themes/ by the Go test TestIOSThemes, so the
/// phone and the terminal offer the same palettes.
public struct TailTheme: Sendable, Hashable, Identifiable {
    public let id: String
    public let about: String
    public let background: String
    public let text: String
    public let user: String
    public let agent: String
    public let dim: String
    public let heading: String
    public let code: String
    public let codeBackground: String
    public let strong: String
    public let link: String
    public let quote: String

    /// The theme by id, or nil for "follow the system" (and unknown ids).
    public static func named(_ id: String) -> TailTheme? {
        bundled.first { $0.id == id }
    }

    /// The display name: "tokyo-night" → "Tokyo Night".
    public var name: String {
        id.split(separator: "-").map { $0.prefix(1).uppercased() + $0.dropFirst() }.joined(separator: " ")
    }
}

/// "#rrggbb" → (r, g, b) in 0…1, or nil.
public func rgb(_ hex: String) -> (Double, Double, Double)? {
    guard hex.hasPrefix("#"), hex.count == 7, let n = UInt32(hex.dropFirst(), radix: 16) else { return nil }
    return (Double((n >> 16) & 0xff) / 255, Double((n >> 8) & 0xff) / 255, Double(n & 0xff) / 255)
}
