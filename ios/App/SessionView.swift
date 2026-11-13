import EntireTailKit
import SwiftUI
import UIKit

struct SessionView: View {
    let id: String
    @Environment(AppModel.self) private var app
    @State private var model: SessionModel?
    @State private var draft = ""
    @State private var resuming = false
    @FocusState private var focused: Bool

    private var session: Session? { app.session(id) }
    /// Named as in the list: the thread's name when it's on one.
    private var title: String { app.listed(id)?.name ?? String(id.prefix(8)) }

    var body: some View {
        Group {
            if let model { content(model) } else { ProgressView() }
        }
        .navigationTitle(title)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .principal) {
                VStack(spacing: 0) {
                    Text(title).font(.headline).lineLimit(1)
                    if let s = session {
                        HStack(spacing: 4) {
                            StateDot(state: s.state).scaleEffect(0.7)
                            Text(stateText(s.state))
                            if s.isPersonal { Text("@").foregroundStyle(.pink) }
                        }
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                    }
                }
            }
        }
        .onAppear {
            if model == nil { model = SessionModel(id: id, api: app.api) }
            model?.start()
        }
        .onDisappear { model?.stop() }
    }

    @ViewBuilder
    private func content(_ m: SessionModel) -> some View {
        let records = m.transcript.records
        let ids = m.transcript.ids
        let open = m.transcript.openQuestion
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 10) {
                if m.transcript.hasOlder {
                    Button(m.loadingOlder ? "Loading…" : "Load earlier") { Task { await m.loadOlder() } }
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 6)
                }
                ForEach(Array(records.indices), id: \.self) { i in
                    RecordView(
                        record: records[i],
                        answerable: open.map { $0.start == records[i].start && $0.kind == records[i].kind } ?? false,
                        onAnswer: { n in Task { await m.answer(n) } }
                    )
                    .id(ids[i])
                    .contextMenu { copyMenu(m, index: i) }
                }
                if let s = m.status {
                    Text(s).font(.footnote).foregroundStyle(.secondary).frame(maxWidth: .infinity)
                }
                if records.isEmpty, m.transcript.loaded {
                    Text("No messages yet.").foregroundStyle(.secondary).frame(maxWidth: .infinity)
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
        }
        .defaultScrollAnchor(.bottom)
        .scrollDismissesKeyboard(.interactively)
        .safeAreaInset(edge: .bottom) { controls(m, open: open) }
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
    private func controls(_ m: SessionModel, open: Record?) -> some View {
        VStack(spacing: 8) {
            if let e = m.lastError {
                Text(e).font(.caption).foregroundStyle(.red).frame(maxWidth: .infinity, alignment: .leading)
            }
            if let s = session, s.state == .needsYou, open == nil, s.running {
                PermissionBar { n in Task { await m.answer(n) } }
            }
            if let s = session, !s.running {
                Button {
                    Task { await resume() }
                } label: {
                    Label(resuming ? "Resuming…" : "Resume on the Mac", systemImage: "play.fill").frame(maxWidth: .infinity)
                }
                .buttonStyle(.borderedProminent)
                .disabled(resuming)
            } else {
                HStack(alignment: .bottom, spacing: 8) {
                    TextField("Message", text: $draft)
                        .textFieldStyle(.roundedBorder)
                        .submitLabel(.send)
                        .focused($focused)
                        .onSubmit { Task { await send(m) } }
                    if session?.state == .thinking {
                        Button { Task { await m.interrupt() } } label: {
                            Image(systemName: "stop.circle.fill").font(.title2)
                        }
                        .tint(.red)
                        .accessibilityLabel("Interrupt")
                    }
                    Button { Task { await send(m) } } label: {
                        Image(systemName: "arrow.up.circle.fill").font(.title2)
                    }
                    .disabled(draft.trimmingCharacters(in: .whitespaces).isEmpty || m.sending)
                    .accessibilityLabel("Send")
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(.bar)
    }

    private func send(_ m: SessionModel) async {
        let text = draft
        if await m.send(text) { draft = "" }
        focused = true
    }

    private func resume() async {
        resuming = true
        defer { resuming = false }
        do {
            _ = try await app.api.resume(id)
            await app.refresh()
        } catch {
            model?.lastError = error.localizedDescription
        }
    }
}

/// Claude Code's permission prompt is a numbered menu whose text the server
/// doesn't carry, so the buttons are its usual three choices by number.
struct PermissionBar: View {
    let onAnswer: (Int) -> Void
    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("Waiting on a permission prompt").font(.caption.bold()).foregroundStyle(.orange)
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
