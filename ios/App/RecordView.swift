import EntireTailKit
import SwiftUI

struct RecordView: View {
    let record: Record
    /// True for the question card still waiting on an answer.
    let answerable: Bool
    let onAnswer: (Int) -> Void

    var body: some View {
        switch record.kind {
        case .user:
            VStack(alignment: .leading, spacing: 4) {
                Meta(label: "You", ts: record.ts)
                MarkdownText(source: record.body ?? "")
            }
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Color.accentColor.opacity(0.12), in: RoundedRectangle(cornerRadius: 10))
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
            .foregroundStyle(.secondary)
        case .toolResult:
            ToolResultView(result: record.result)
        case .taskNote:
            Text("⧗ " + (record.body ?? ""))
                .font(.caption)
                .foregroundStyle(.secondary)
        case .agentSpawn:
            Text("▸ agent: \(record.agentDesc ?? "")" + (record.agentType.map { " (\($0))" } ?? ""))
                .font(.caption.monospaced())
                .foregroundStyle(.purple)
        case .question:
            QuestionCard(questions: record.questions ?? [], answerable: answerable, onAnswer: onAnswer)
        case .unknown:
            EmptyView()
        }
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
        .foregroundStyle(.secondary)
    }
}

struct ToolResultView: View {
    let result: ToolResult?
    @State private var open = false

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
            .foregroundStyle(.secondary)
            if open {
                ScrollView(.horizontal) {
                    VStack(alignment: .leading, spacing: 0) {
                        if let diff = result?.diff, !diff.isEmpty {
                            ForEach(Array(diff.enumerated()), id: \.offset) { _, d in
                                Text("\(d.num) \(d.sign) \(d.text)")
                                    .foregroundStyle(d.sign == "+" ? .green : d.sign == "-" ? .red : .secondary)
                            }
                        } else {
                            ForEach(Array(lines.enumerated()), id: \.offset) { _, l in Text(l) }
                        }
                    }
                    .font(.caption2.monospaced())
                    .textSelection(.enabled)
                    .padding(8)
                }
                .background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 6))
            }
        }
        .padding(.leading, 14)
    }
}

struct QuestionCard: View {
    let questions: [Question]
    let answerable: Bool
    let onAnswer: (Int) -> Void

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
                            Text("\(i + 1). \(opt)").font(.callout).foregroundStyle(.secondary)
                        }
                    }
                }
            }
            if answerable, questions.count > 1 {
                Text("Several questions: answer this one at the Mac.").font(.caption).foregroundStyle(.secondary)
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(answerable ? Color.orange : Color.secondary.opacity(0.4), lineWidth: answerable ? 2 : 1))
    }
}

/// Renders a markdown body: blocks from EntireTailKit's splitter, inline
/// styling from AttributedString.
struct MarkdownText: View {
    let source: String

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(Array(Markdown.blocks(source).enumerated()), id: \.offset) { _, b in
                block(b)
            }
        }
        .textSelection(.enabled)
    }

    @ViewBuilder
    private func block(_ b: MDBlock) -> some View {
        switch b {
        case let .paragraph(t):
            Text(inline(t))
        case let .heading(level, t):
            Text(inline(t)).font(level <= 1 ? .title3.bold() : level == 2 ? .headline : .subheadline.bold())
        case let .bullet(indent, marker, t):
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(marker).foregroundStyle(.secondary)
                Text(inline(t))
            }
            .padding(.leading, CGFloat(indent) * 16)
        case let .quote(t):
            Text(inline(t))
                .foregroundStyle(.secondary)
                .padding(.leading, 8)
                .overlay(alignment: .leading) { Rectangle().fill(.secondary).frame(width: 2) }
        case .rule:
            Divider()
        case let .code(_, t), let .table(t):
            ScrollView(.horizontal, showsIndicators: false) {
                Text(t).font(.caption.monospaced()).padding(8)
            }
            .background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 6))
        }
    }

    private func inline(_ s: String) -> AttributedString {
        (try? AttributedString(markdown: Markdown.escapeLoneTildes(s), options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace))) ?? AttributedString(s)
    }
}
