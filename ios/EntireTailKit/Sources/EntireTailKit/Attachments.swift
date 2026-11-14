import Foundation

/// A file picked in the composer, uploaded to the Mac as soon as it's picked.
public struct Attachment: Identifiable, Hashable, Sendable {
    public let id = UUID()
    /// The name shown on the chip.
    public var name: String
    /// Where the Mac saved it; nil while the upload runs.
    public var path: String?
    public var failed: String?

    public init(name: String, path: String? = nil, failed: String? = nil) {
        self.name = name
        self.path = path
        self.failed = failed
    }
}

public enum Attachments {
    /// The message as sent: what was typed, then one line per uploaded file
    /// naming its path on the Mac, which Claude reads with its Read tool.
    /// Files still uploading or failed are left out.
    public static func message(text: String, attachments: [Attachment]) -> String {
        let typed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let lines = attachments.compactMap(\.path).map { "Attached: \($0)" }
        if lines.isEmpty { return typed }
        if typed.isEmpty { return lines.joined(separator: "\n") }
        return typed + "\n\n" + lines.joined(separator: "\n")
    }
}
