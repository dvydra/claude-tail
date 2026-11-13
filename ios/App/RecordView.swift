import EntireTailKit
import SwiftUI

struct RecordView: View {
    let record: Record
    /// True for the question card still waiting on an answer.
    let answerable: Bool
    let onAnswer: (Int) -> Void
    @Environment(\.palette) private var p

    var body: some View {
        switch record.kind {
        case .user:
            UserTurn(record: record)
        case .agent:
            VStack(alignment: .leading, spacing: 4) {
                if record.isDone {
                    Label("Done, over to you", systemImage: "checkmark.circle.fill")
                        .font(.caption.bold())
                        .foregroundStyle(.green)
                }
                if record.isAPIError {
                    Label("API error", systemImage: "exclamationmark.octagon.fill")
                        .font(.caption.bold())
                        .foregroundStyle(.red)
                }
                MarkdownText(source: record.body ?? "")
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        case .toolUse:
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                // Not the ⏺ character: iOS draws it as a blue emoji button.
                Image(systemName: "circle.fill").font(.system(size: 7)).foregroundStyle(.green)
                Text(record.name ?? "tool").bold()
                Text(record.summary ?? "").lineLimit(2).truncationMode(.middle)
            }
            .font(.caption.monospaced())
            .foregroundStyle(p.dim)
        case .toolResult:
            ToolResultView(result: record.result)
        case .taskNote:
            Text("⧗ " + (record.body ?? ""))
                .font(.caption)
                .foregroundStyle(p.dim)
        case .agentSpawn:
            Text("▸ agent: \(record.agentDesc ?? "")" + (record.agentType.map { " (\($0))" } ?? ""))
                .font(.caption.monospaced())
                .foregroundStyle(p.heading)
        case .question:
            QuestionCard(questions: record.questions ?? [], answerable: answerable, onAnswer: onAnswer)
        case .unknown:
            EmptyView()
        }
    }
}

/// A message you sent. Long ones (usually pastes) fold to their first lines,
/// as the terminal's `c` does; a tap shows the rest.
struct UserTurn: View {
    let record: Record
    @State private var expanded = false
    @Environment(\.palette) private var p

    var body: some View {
        let body = record.body ?? ""
        let fold = Fold.fold(body)
        VStack(alignment: .leading, spacing: 4) {
            Meta(label: "You", ts: record.ts).foregroundStyle(p.user)
            if let fold, !expanded {
                MarkdownText(source: fold.shown)
                Button {
                    withAnimation(.snappy) { expanded = true }
                } label: {
                    Label("\(fold.hidden) more lines", systemImage: "chevron.down")
                        .font(.caption.bold())
                }
                .buttonStyle(.plain)
                .foregroundStyle(p.user)
            } else {
                MarkdownText(source: body)
                if fold != nil {
                    Button {
                        withAnimation(.snappy) { expanded = false }
                    } label: {
                        Label("Fold", systemImage: "chevron.up").font(.caption.bold())
                    }
                    .buttonStyle(.plain)
                    .foregroundStyle(p.user)
                }
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(p.user.opacity(0.14), in: RoundedRectangle(cornerRadius: 10))
    }
}

struct Meta: View {
    let label: String
    let ts: String?
    var body: some View {
        HStack(spacing: 6) {
            Text(label).bold()
            if let ts { Text(ts.split(separator: " ").last.map(String.init) ?? ts) }
        }
        .font(.caption2)
    }
}

struct ToolResultView: View {
    let result: ToolResult?
    @State private var open = false
    @Environment(\.palette) private var p

    private var lines: [String] { result?.output ?? [] }
    private var title: String {
        if let s = result?.summary, !s.isEmpty { return s }
        if let f = lines.first { return lines.count > 1 ? "\(f) … +\(lines.count - 1) lines" : f }
        return "done"
    }
    private var hasDetail: Bool { !(result?.diff ?? []).isEmpty || lines.count > 1 }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Button {
                if hasDetail { withAnimation(.snappy) { open.toggle() } }
            } label: {
                HStack(alignment: .firstTextBaseline, spacing: 4) {
                    Text("⎿")
                    Text(title).lineLimit(1)
                    if hasDetail { Image(systemName: open ? "chevron.down" : "chevron.right").font(.caption2) }
                }
            }
            .buttonStyle(.plain)
            .font(.caption.monospaced())
            .foregroundStyle(p.dim)
            if open {
                ScrollView(.horizontal) {
                    VStack(alignment: .leading, spacing: 0) {
                        if let diff = result?.diff, !diff.isEmpty {
                            ForEach(Array(diff.enumerated()), id: \.offset) { _, d in
                                Text("\(d.num) \(d.sign) \(d.text)")
                                    .foregroundStyle(d.sign == "+" ? .green : d.sign == "-" ? .red : p.dim)
                            }
                        } else {
                            ForEach(Array(lines.enumerated()), id: \.offset) { _, l in Text(l) }
                        }
                    }
                    .font(.caption2.monospaced())
                    .textSelection(.enabled)
                    .padding(8)
                }
                .background(p.codeBackground, in: RoundedRectangle(cornerRadius: 6))
            }
        }
        .padding(.leading, 14)
    }
}

struct QuestionCard: View {
    let questions: [Question]
    let answerable: Bool
    let onAnswer: (Int) -> Void
    @Environment(\.palette) private var p

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            ForEach(Array(questions.enumerated()), id: \.offset) { _, q in
                VStack(alignment: .leading, spacing: 6) {
                    if let h = q.header, !h.isEmpty { Text(h.uppercased()).font(.caption2.bold()).foregroundStyle(.orange) }
                    Text(q.question).font(.body.bold())
                    ForEach(Array(q.options.enumerated()), id: \.offset) { i, opt in
                        // A digit picks an option only in a single-question
                        // card (verified live); a multi-question card has tabs
                        // the digit doesn't move between, so it's answered at
                        // the desk.
                        if answerable, questions.count == 1, i < 9 {
                            Button { onAnswer(i + 1) } label: {
                                Text("\(i + 1). \(opt)").frame(maxWidth: .infinity, alignment: .leading)
                            }
                            .buttonStyle(.bordered)
                        } else {
                            Text("\(i + 1). \(opt)").font(.callout).foregroundStyle(p.dim)
                        }
                    }
                }
            }
            if answerable, questions.count > 1 {
                Text("Several questions: answer this one at the Mac.").font(.caption).foregroundStyle(p.dim)
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(answerable ? Color.orange : p.dim.opacity(0.5), lineWidth: answerable ? 2 : 1))
    }
}

/// Renders a markdown body: blocks from EntireTailKit's splitter, inline
/// styling from AttributedString, coloured by the theme.
struct MarkdownText: View {
    let source: String
    @Environment(\.palette) private var p

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(Array(Markdown.blocks(source).enumerated()), id: \.offset) { _, b in
                block(b)
            }
        }
        .textSelection(.enabled)
        .tint(p.link)
    }

    @ViewBuilder
    private func block(_ b: MDBlock) -> some View {
        switch b {
        case let .paragraph(t):
            Text(inline(t))
        case let .heading(level, t):
            Text(inline(t))
                .font(level <= 1 ? .title3.bold() : level == 2 ? .headline : .subheadline.bold())
                .foregroundStyle(p.heading)
        case let .bullet(indent, marker, t):
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(marker).foregroundStyle(p.dim)
                Text(inline(t))
            }
            .padding(.leading, CGFloat(indent) * 16)
        case let .quote(t):
            Text(inline(t))
                .foregroundStyle(p.quote)
                .padding(.leading, 10)
                .overlay(alignment: .leading) { Rectangle().fill(p.quote.opacity(0.6)).frame(width: 2) }
        case .rule:
            Divider()
        case let .code(_, t):
            codeBox(t)
        case let .table(t):
            if let table = MDTable.parse(t) {
                TableView(table: table, inline: inline)
            } else {
                codeBox(t)
            }
        }
    }

    private func codeBox(_ t: String) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            Text(t).font(.caption.monospaced()).foregroundStyle(p.code).padding(8)
        }
        .background(p.codeBackground, in: RoundedRectangle(cornerRadius: 6))
    }

    /// Inline markdown with the theme's colours on bold and code spans.
    private func inline(_ s: String) -> AttributedString {
        guard var a = try? AttributedString(markdown: Markdown.escapeLoneTildes(s),
                                            options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace))
        else { return AttributedString(s) }
        for run in a.runs {
            guard let intent = run.inlinePresentationIntent else { continue }
            if intent.contains(.code) {
                a[run.range].foregroundColor = p.code
                a[run.range].backgroundColor = p.codeBackground
            } else if intent.contains(.stronglyEmphasized) {
                a[run.range].foregroundColor = p.strong
            }
        }
        return a
    }
}

/// A markdown table as a grid, scrolling sideways when wider than the screen.
struct TableView: View {
    let table: MDTable
    let inline: (String) -> AttributedString
    @Environment(\.palette) private var p

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            Grid(alignment: .leading, horizontalSpacing: 14, verticalSpacing: 6) {
                GridRow {
                    ForEach(Array(table.header.enumerated()), id: \.offset) { i, h in
                        Text(inline(h)).bold().foregroundStyle(p.heading).gridColumnAlignment(align(i))
                    }
                }
                Divider().gridCellUnsizedAxes(.horizontal)
                ForEach(Array(table.rows.enumerated()), id: \.offset) { _, row in
                    GridRow {
                        ForEach(Array(row.enumerated()), id: \.offset) { _, cell in
                            Text(inline(cell)).frame(maxWidth: 260, alignment: .leading)
                        }
                    }
                }
            }
            .font(.callout)
            .padding(10)
        }
        .background(p.codeBackground.opacity(0.6), in: RoundedRectangle(cornerRadius: 8))
    }

    private func align(_ i: Int) -> HorizontalAlignment {
        switch table.align[i] {
        case .leading: .leading
        case .center: .center
        case .trailing: .trailing
        }
    }
}
