import Foundation

/// Splits a byte stream into lines on `\n`, dropping a trailing `\r`, and
/// keeps empty lines (which end SSE events).
public struct LineSplitter: Sendable {
    private var buf: [UInt8] = []
    public init() {}

    public mutating func push(_ b: UInt8) -> String? {
        guard b == 0x0A else { buf.append(b); return nil }
        if buf.last == 0x0D { buf.removeLast() }
        defer { buf.removeAll(keepingCapacity: true) }
        return String(decoding: buf, as: UTF8.self)
    }
}

/// One server-sent event.
public struct SSEEvent: Equatable, Sendable {
    public var event: String
    public var id: String?
    public var data: String
}

/// A line-fed server-sent-events parser. Feed it the stream one line at a time
/// (without the line ending); it returns an event when a blank line ends one.
/// Comments (`: ping`) and events with no data are dropped.
public struct SSEParser: Sendable {
    private var event = ""
    private var id: String?
    private var data: [String] = []

    public init() {}

    public mutating func feed(_ line: String) -> SSEEvent? {
        if line.isEmpty {
            defer { event = ""; id = nil; data = [] }
            guard !data.isEmpty else { return nil }
            return SSEEvent(event: event.isEmpty ? "message" : event, id: id, data: data.joined(separator: "\n"))
        }
        if line.hasPrefix(":") { return nil }
        let field: Substring
        var value: Substring
        if let colon = line.firstIndex(of: ":") {
            field = line[..<colon]
            value = line[line.index(after: colon)...]
            if value.hasPrefix(" ") { value = value.dropFirst() }
        } else {
            field = Substring(line)
            value = ""
        }
        switch field {
        case "event": event = String(value)
        case "data": data.append(String(value))
        case "id": id = String(value)
        default: break
        }
        return nil
    }
}
