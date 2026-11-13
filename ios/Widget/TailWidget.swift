import EntireTailKit
import SwiftUI
import WidgetKit

/// The Home Screen widget: running sessions as Stream Deck-style keys.
/// Medium is 4 keys in a row, large 8 in two rows.
@main
struct TailWidgetBundle: WidgetBundle {
    var body: some Widget { TailWidget() }
}

struct TailWidget: Widget {
    var body: some WidgetConfiguration {
        StaticConfiguration(kind: "TailKeys", provider: Provider()) { entry in
            KeysView(entry: entry)
                .containerBackground(Color.black, for: .widget)
        }
        .configurationDisplayName("Agents")
        .description("Running Claude sessions, coloured like the Stream Deck monitor.")
        .supportedFamilies([.systemMedium, .systemLarge])
        .contentMarginsDisabled()
    }
}

struct Entry: TimelineEntry {
    var date: Date
    var keys: [WidgetKey]
    /// When the list was fetched; old when the Mac couldn't be reached.
    var fetched: Date?
    var signedOut = false
}

struct Provider: TimelineProvider {
    /// How often to ask for a refresh. WidgetKit spaces reloads out to its
    /// own budget, so this is a floor, not a promise.
    static let every: TimeInterval = 5 * 60

    func placeholder(in _: Context) -> Entry {
        Entry(date: Date(), keys: [
            WidgetKey(id: "1", label: "claude-tail", color: .needsYou, tabColor: "blue", personal: false),
            WidgetKey(id: "2", label: "Phone companion app", color: .thinking, tabColor: nil, personal: false),
            WidgetKey(id: "3", label: "k3s-config", color: .unread, tabColor: "green", personal: true),
        ], fetched: Date())
    }

    func getSnapshot(in context: Context, completion: @escaping (Entry) -> Void) {
        if context.isPreview { return completion(placeholder(in: context)) }
        completion(Self.cached(slots: slots(context)))
    }

    func getTimeline(in context: Context, completion: @escaping (WidgetKit.Timeline<Entry>) -> Void) {
        let slots = slots(context)
        // WidgetKit calls this once and waits for the one completion.
        nonisolated(unsafe) let done = completion
        Task {
            let entry = await Self.fetch(slots: slots)
            done(WidgetKit.Timeline(entries: [entry], policy: .after(Date().addingTimeInterval(Self.every))))
        }
    }

    private func slots(_ c: Context) -> Int { c.family == .systemLarge ? 8 : 4 }

    private static func cached(slots: Int) -> Entry {
        let store = SharedStore()
        guard let r = store.lastSessions else { return Entry(date: Date(), keys: [], fetched: nil) }
        return Entry(date: Date(), keys: WidgetKeys.pick(r.groups, seen: store.seen, slots: slots),
                     fetched: Date(timeIntervalSince1970: TimeInterval(r.generatedAt)))
    }

    private static func fetch(slots: Int) async -> Entry {
        let tokens = TokenStore(config: .drjelly)
        guard await tokens.hasTokens else { return Entry(date: Date(), keys: [], fetched: nil, signedOut: true) }
        let store = SharedStore()
        do {
            let r = try await APIClient(tokens: tokens).sessions()
            store.lastSessions = r
            return Entry(date: Date(), keys: WidgetKeys.pick(r.groups, seen: store.seen, slots: slots), fetched: Date())
        } catch {
            return cached(slots: slots)
        }
    }
}

// MARK: views

struct KeysView: View {
    var entry: Entry
    @Environment(\.widgetFamily) private var family

    private var rows: Int { family == .systemLarge ? 2 : 1 }

    var body: some View {
        VStack(spacing: 6) {
            ForEach(0 ..< rows, id: \.self) { row in
                HStack(spacing: 6) {
                    ForEach(0 ..< 4, id: \.self) { col in
                        let i = row * 4 + col
                        if i < entry.keys.count {
                            Link(destination: WidgetLink.url(session: entry.keys[i].id)) { KeyView(key: entry.keys[i]) }
                        } else {
                            EmptyKey()
                        }
                    }
                }
            }
            footer
        }
        .padding(10)
    }

    @ViewBuilder private var footer: some View {
        if entry.signedOut {
            Text("Open Tail to sign in").font(.caption2).foregroundStyle(.secondary)
        } else if let f = entry.fetched, Date().timeIntervalSince(f) > 15 * 60 {
            Text("as of \(f, style: .time)").font(.caption2).foregroundStyle(.secondary)
        } else if entry.fetched == nil {
            Text("Open Tail to load").font(.caption2).foregroundStyle(.secondary)
        }
    }
}

/// One key: edge-to-edge state colour, bold wrapped label, the iTerm tab
/// colour as a dot top-left, `@` top-right for the personal account.
struct KeyView: View {
    var key: WidgetKey

    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 12, style: .continuous).fill(KeyStyle.fill(key.color))
            Text(key.label)
                .font(.system(size: 15, weight: .bold))
                .multilineTextAlignment(.center)
                .lineLimit(3)
                .minimumScaleFactor(0.6)
                .foregroundStyle(KeyStyle.text(key.color))
                .padding(.horizontal, 5)
                .padding(.top, 8)
        }
        .overlay(alignment: .topLeading) {
            if let c = key.tabColor.flatMap(KeyStyle.tab) {
                Circle().fill(c).frame(width: 10, height: 10)
                    .overlay(Circle().stroke(.black.opacity(0.4), lineWidth: 1))
                    .padding(6)
            }
        }
        .overlay(alignment: .topTrailing) {
            if key.personal {
                Text("@").font(.system(size: 12, weight: .bold))
                    .foregroundStyle(KeyStyle.text(key.color).opacity(0.6))
                    .padding(.top, 3).padding(.trailing, 6)
            }
        }
        .aspectRatio(1, contentMode: .fit)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

struct EmptyKey: View {
    var body: some View {
        RoundedRectangle(cornerRadius: 12, style: .continuous)
            .fill(KeyStyle.off)
            .aspectRatio(1, contentMode: .fit)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

/// streamdeck-agent-monitor's key-image.ts colours.
enum KeyStyle {
    static let off = Color(hex: 0x0D0D0D)

    static func fill(_ c: WidgetKey.Color) -> Color {
        switch c {
        case .thinking: Color(hex: 0x3A3A3A)
        case .needsYou: Color(hex: 0xFFD0B8)
        case .unread: Color(hex: 0x9BF396)
        case .idle: off
        case .error: Color(hex: 0xFF7373)
        }
    }

    /// Dark faces get light text.
    static func text(_ c: WidgetKey.Color) -> Color {
        switch c {
        case .thinking, .idle: Color(hex: 0xE6E6E6)
        case .needsYou, .unread, .error: Color(hex: 0x101010)
        }
    }

    static func tab(_ name: String) -> Color? {
        switch name {
        case "red": .red
        case "orange": .orange
        case "yellow": .yellow
        case "green": .green
        case "blue": .blue
        case "purple": .purple
        case "black": Color(hex: 0x222222)
        default: nil
        }
    }
}

extension Color {
    init(hex: UInt32) {
        self.init(red: Double((hex >> 16) & 0xFF) / 255, green: Double((hex >> 8) & 0xFF) / 255, blue: Double(hex & 0xFF) / 255)
    }
}
