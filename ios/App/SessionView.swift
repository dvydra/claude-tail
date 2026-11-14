import EntireTailKit
import SwiftUI
import UIKit

struct SessionView: View {
    let id: String
    @Environment(AppModel.self) private var app
    @Environment(\.palette) private var p
    @State private var model: SessionModel?
    @State private var draft = ""
    @State private var resuming = false
    @State private var showInfo = false
    @State private var showTrails = false

    /// The trail button takes the colour of the worst change.
    private func worstSev(_ cs: [TrailChange]) -> String {
        let order = ["neutral", "good", "warn", "bad", "merged"]
        return cs.map(\.headlineSev).max { (order.firstIndex(of: $0) ?? 0) < (order.firstIndex(of: $1) ?? 0) } ?? "neutral"
    }
    @FocusState private var focused: Bool

    /// The session on screen now: the one opened, or what it continued into.
    private var current: String { model?.id ?? id }
    private var session: Session? { app.session(current) }
    /// Named as in the list: the thread's name when it's on one.
    private var title: String { app.listed(current)?.name ?? String(current.prefix(8)) }

    var body: some View {
        Group {
            if let model { content(model) } else { ProgressView() }
        }
        .themed(p)
        .navigationTitle(title)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .principal) {
                VStack(spacing: 0) {
                    Text(title).font(.headline).lineLimit(1)
                    if let s = session {
                        HStack(spacing: 4) {
                            StateIcon(state: s.state).imageScale(.small)
                            Text(stateText(s.state))
                                .foregroundStyle(s.state.wantsAttention ? AnyShapeStyle(stateColor(s.state)) : AnyShapeStyle(p.dim))
                            if s.isPersonal { Text("@").bold().foregroundStyle(.pink) }
                        }
                        .font(.caption2)
                        .foregroundStyle(p.dim)
                    }
                }
            }
            ToolbarItem(placement: .topBarTrailing) {
                HStack(spacing: 4) {
                    if let t = model?.trails, t.enabled, !t.changes.isEmpty {
                        Button { showTrails = true } label: {
                            Image(systemName: "point.topleft.down.to.point.bottomright.curvepath")
                                .foregroundStyle(trailSevColor(worstSev(t.changes)))
                        }
                        .accessibilityLabel("Trails")
                    }
                    Button { showInfo = true } label: { Image(systemName: "info.circle") }
                        .accessibilityLabel("Session info")
                }
            }
        }
        .sheet(isPresented: $showInfo) { InfoView(id: current) }
        .sheet(isPresented: $showTrails) { TrailPanel(trails: model?.trails) }
        .onAppear {
            if model == nil { model = SessionModel(id: id, api: app.api) }
            model?.start()
            app.startViewing(current)
        }
        .onChange(of: current) { old, new in
            app.stopViewing(old)
            app.startViewing(new)
        }
        .onDisappear {
            model?.stop()
            app.stopViewing(current)
        }
        #if DEBUG
        // Simulator repro: the composer focused, keyboard up, as right after a send.
        .task {
            if ProcessInfo.processInfo.environment["TAIL_DEV_FOCUS"] != nil {
                try? await Task.sleep(for: .seconds(2))
                draft = "hello"
                focused = true
                try? await Task.sleep(for: .seconds(8))
                focused = false
            }
        }
        #endif
    }

    @ViewBuilder
    private func content(_ m: SessionModel) -> some View {
        let records = m.transcript.records
        let ids = m.transcript.ids
        let open = m.transcript.openQuestion
        // A question the transcript doesn't hold yet: Claude writes its message
        // only after the answer, so it comes from the tap or the hooks.
        let pendingQuestion = open == nil ? session?.prompt.flatMap { $0.isQuestion ? $0 : nil } : nil
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 4) {
                if let from = m.continuedFrom {
                    Label("Continued from \(from.prefix(8)) after a /clear or a worktree fork", systemImage: "arrow.triangle.turn.up.right.circle")
                        .font(.caption)
                        .foregroundStyle(p.dim)
                }
                if m.transcript.hasOlder {
                    Button(m.loadingOlder ? "Loading…" : "Load earlier") { Task { await m.loadOlder() } }
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 6)
                }
                ForEach(Timeline.merge(records: records, lines: m.trails?.lines ?? []), id: \.self) { item in
                    switch item {
                    case let .record(i):
                        RecordView(
                            record: records[i],
                            answerable: open.map { $0.start == records[i].start && $0.kind == records[i].kind } ?? false,
                            onAnswer: { n in Task { await m.answer(n) } }
                        )
                        .id(ids[i])
                        .contextMenu { copyMenu(m, index: i) }
                    case let .trail(line):
                        TrailBand(line: line)
                    }
                }
                if let q = pendingQuestion {
                    VStack(alignment: .leading, spacing: 8) {
                        ForEach(Array((q.preamble ?? []).enumerated()), id: \.offset) { _, t in
                            MarkdownText(source: t)
                        }
                        QuestionCard(questions: q.questions ?? [], answerable: session?.running == true) { n in
                            Task { await m.answer(n) }
                        }
                    }
                    .id("pending-question")
                }
                if let s = m.status {
                    Text(s).font(.footnote).foregroundStyle(p.dim).frame(maxWidth: .infinity)
                }
                if records.isEmpty, m.transcript.loaded {
                    Text("No messages yet.").foregroundStyle(p.dim).frame(maxWidth: .infinity)
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
        }
        .defaultScrollAnchor(.bottom)
        .scrollDismissesKeyboard(.interactively)
        .safeAreaInset(edge: .bottom) { controls(m, open: open, pendingQuestion: pendingQuestion) }
    }

    @ViewBuilder
    private func copyMenu(_ m: SessionModel, index i: Int) -> some View {
        let r = m.transcript.records[i]
        switch r.kind {
        case .agent:
            let turn = m.transcript.agentTurn(endingAt: i)
            Button("Copy markdown", systemImage: "doc.on.doc") {
                UIPasteboard.general.string = turn.compactMap(\.body).joined(separator: "\n\n")
            }
            Button("Copy for Slack", systemImage: "number") {
                UIPasteboard.general.string = turn.compactMap { $0.slack ?? $0.body }.joined(separator: "\n\n")
            }
        case .user, .taskNote:
            Button("Copy", systemImage: "doc.on.doc") { UIPasteboard.general.string = r.body ?? "" }
        case .toolUse:
            Button("Copy", systemImage: "doc.on.doc") { UIPasteboard.general.string = r.summary ?? "" }
        case .toolResult:
            Button("Copy output", systemImage: "doc.on.doc") {
                UIPasteboard.general.string = (r.result?.output ?? r.result?.diff?.map { "\($0.sign)\($0.text)" } ?? []).joined(separator: "\n")
            }
        default:
            EmptyView()
        }
    }

    @ViewBuilder
    private func controls(_ m: SessionModel, open: Record?, pendingQuestion: Prompt?) -> some View {
        VStack(spacing: 8) {
            if let e = m.lastError {
                Text(e).font(.caption).foregroundStyle(.red).frame(maxWidth: .infinity, alignment: .leading)
            }
            // Waiting on you with no question card to answer: a permission
            // prompt. The hooks tell us what it's for; without them the buttons
            // are its usual three choices by number.
            if let s = session, s.state == .needsYou, open == nil, pendingQuestion == nil, s.running {
                PermissionBar(prompt: s.prompt.flatMap { $0.isPermission ? $0 : nil }) { n in Task { await m.answer(n) } }
            }
            if let s = session, !s.running {
                Button {
                    // Set before the Task starts, so a second tap in the same
                    // frame is already disabled.
                    resuming = true
                    Task { await resume() }
                } label: {
                    Label(resuming ? "Resuming…" : "Resume on the Mac", systemImage: "play.fill").frame(maxWidth: .infinity)
                }
                .buttonStyle(.borderedProminent)
                .disabled(resuming)
            } else {
                HStack(alignment: .bottom, spacing: 8) {
                    if session?.state == .thinking {
                        Button { Task { await m.interrupt() } } label: {
                            Image(systemName: "stop.circle.fill")
                                .font(.title)
                                .symbolRenderingMode(.palette)
                                .foregroundStyle(.white, .red)
                        }
                        .accessibilityLabel("Interrupt")
                    }
                    HStack(alignment: .bottom, spacing: 4) {
                        TextField("Message Claude", text: $draft, axis: .vertical)
                            .lineLimit(1 ... 6)
                            .focused($focused)
                            .padding(.vertical, 8)
                            .padding(.leading, 14)
                        Button { Task { await send(m) } } label: {
                            Image(systemName: "arrow.up.circle.fill")
                                .font(.title)
                                .symbolRenderingMode(.palette)
                                .foregroundStyle(.white, canSend(m) ? Color.accentColor : Color.secondary.opacity(0.4))
                        }
                        .disabled(!canSend(m))
                        .padding(3)
                        .accessibilityLabel("Send")
                    }
                    .background(RoundedRectangle(cornerRadius: 20, style: .continuous).fill(.fill.tertiary))
                    .overlay(RoundedRectangle(cornerRadius: 20, style: .continuous).strokeBorder(.separator, lineWidth: 0.5))
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(.bar)
    }

    private func canSend(_ m: SessionModel) -> Bool {
        !draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && !m.sending
    }

    private func send(_ m: SessionModel) async {
        let text = draft
        if await m.send(text) { draft = "" }
        focused = true
    }

    /// Stays "Resuming…" until the session shows as running: the new claude
    /// takes seconds to register, and a button that came back in that gap
    /// started a second claude on the same session. Gives up after 30s.
    private func resume() async {
        resuming = true
        do {
            _ = try await app.api.resume(current)
        } catch {
            model?.lastError = error.localizedDescription
            resuming = false
            return
        }
        for _ in 0 ..< 15 {
            await app.refresh()
            if session?.running == true { break }
            try? await Task.sleep(for: .seconds(2))
        }
        resuming = false
    }
}

/// Claude Code's permission prompt: what it wants to run, when the hooks say,
/// and its three numbered choices.
struct PermissionBar: View {
    let prompt: Prompt?
    let onAnswer: (Int) -> Void
    @State private var showAll = false
    @Environment(\.palette) private var p

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if let prompt {
                Text("Allow \(prompt.tool ?? "this tool")?").font(.subheadline.bold()).foregroundStyle(.orange)
                if let d = prompt.detail ?? prompt.summary, !d.isEmpty {
                    ScrollView {
                        Text(d).font(.caption.monospaced()).foregroundStyle(p.code)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .textSelection(.enabled)
                            .padding(8)
                    }
                    .frame(maxHeight: showAll ? 320 : 72)
                    .background(p.codeBackground, in: RoundedRectangle(cornerRadius: 6))
                    .onTapGesture { withAnimation(.snappy) { showAll.toggle() } }
                }
            } else {
                Text("Waiting on a permission prompt").font(.caption.bold()).foregroundStyle(.orange)
            }
            HStack {
                Button("1 · Yes") { onAnswer(1) }.buttonStyle(.borderedProminent)
                Button("2 · Always") { onAnswer(2) }.buttonStyle(.bordered)
                Button("3 · No") { onAnswer(3) }.buttonStyle(.bordered).tint(.red)
            }
            .controlSize(.small)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}
