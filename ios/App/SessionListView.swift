import EntireTailKit
import SwiftUI

struct SessionListView: View {
    @Environment(AppModel.self) private var model
    @State private var path: [String] = []
    @State private var showNew = false
    @State private var actionError: String?
    @State private var busy: String?

    var body: some View {
        NavigationStack(path: $path) {
            List {
                if let e = model.listError {
                    Section { Label(e, systemImage: "exclamationmark.triangle").foregroundStyle(.orange) }
                }
                ForEach(model.groups, id: \.self) { g in
                    Section {
                        ForEach(g.sessions) { s in
                            NavigationLink(value: s.id) { SessionRow(session: s) }
                                .swipeActions(edge: .trailing) {
                                    if !s.running {
                                        Button("Resume") { Task { await resume(s) } }.tint(.blue)
                                    }
                                }
                        }
                        if g.sessions.isEmpty, let t = g.thread {
                            Button {
                                Task { await openThread(t) }
                            } label: {
                                Label(busy == t.slug ? "Opening…" : "Open fresh", systemImage: "play.circle")
                            }
                            .disabled(busy != nil)
                        }
                    } header: {
                        GroupHeader(thread: g.thread)
                    }
                }
                if model.groups.isEmpty, model.listError == nil {
                    ContentUnavailableView(model.lastLoaded == nil ? "Loading…" : "No sessions",
                                           systemImage: "terminal")
                }
            }
            .listStyle(.insetGrouped)
            #if DEBUG
            .task {
                if let id = ProcessInfo.processInfo.environment["TAIL_DEV_OPEN"], path.isEmpty { path.append(id) }
            }
            #endif
            .navigationTitle("Sessions")
            .refreshable { await model.refresh() }
            .navigationDestination(for: String.self) { id in SessionView(id: id) }
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button { showNew = true } label: { Image(systemName: "plus") }
                }
                ToolbarItem(placement: .topBarLeading) {
                    Menu {
                        Button("Sign out", role: .destructive) { Task { await model.signOut() } }
                    } label: { Image(systemName: "person.crop.circle") }
                }
            }
            .sheet(isPresented: $showNew) {
                NewSessionView { id in
                    showNew = false
                    if let id { path.append(id) }
                }
            }
            .alert("Couldn't do that", isPresented: Binding(get: { actionError != nil }, set: { if !$0 { actionError = nil } })) {
                Button("OK") { actionError = nil }
            } message: { Text(actionError ?? "") }
        }
    }

    private func resume(_ s: Session) async {
        busy = s.id
        defer { busy = nil }
        do {
            let r = try await model.api.resume(s.id)
            await model.refresh()
            path.append((r.id?.isEmpty == false ? r.id : nil) ?? s.id)
        } catch { actionError = error.localizedDescription }
    }

    private func openThread(_ t: ThreadInfo) async {
        busy = t.slug
        defer { busy = nil }
        do {
            let r = try await model.api.openThread(t.slug)
            await model.refresh()
            if let id = r.id, !id.isEmpty { path.append(id) }
        } catch { actionError = error.localizedDescription }
    }
}

struct GroupHeader: View {
    let thread: ThreadInfo?
    var body: some View {
        if let t = thread {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Text(t.name)
                    if t.needsYou == true {
                        Text("needs you").font(.caption2.bold()).foregroundStyle(.orange)
                    }
                }
                if let n = t.next, !n.isEmpty {
                    Text(n).font(.caption).foregroundStyle(.secondary).textCase(nil).lineLimit(2)
                }
            }
        } else {
            Text("No thread")
        }
    }
}

struct SessionRow: View {
    let session: Session
    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            StateDot(state: session.state).padding(.top, 5)
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 4) {
                    Text(session.label).font(.body.weight(.medium)).lineLimit(1)
                    if session.isPersonal { Text("@").font(.body.bold()).foregroundStyle(.pink) }
                }
                HStack(spacing: 6) {
                    Text(stateText(session.state))
                    if let c = session.cwd { Text((c as NSString).lastPathComponent) }
                    if let b = session.branch, !b.isEmpty { Text("⑂ \(b)").lineLimit(1) }
                }
                .font(.caption)
                .foregroundStyle(.secondary)
                .lineLimit(1)
            }
            Spacer()
            Text(Date(timeIntervalSince1970: TimeInterval(session.updated)), style: .relative)
                .font(.caption2)
                .foregroundStyle(.tertiary)
                .monospacedDigit()
        }
    }
}

struct StateDot: View {
    let state: SessionState
    var body: some View {
        Circle().fill(stateColor(state)).frame(width: 10, height: 10)
    }
}

func stateColor(_ s: SessionState) -> Color {
    switch s {
    case .thinking: .gray
    case .needsYou: .orange
    case .done: .green
    case .error: .red
    case .idle: .primary.opacity(0.6)
    case .exited, .unknown: .secondary.opacity(0.4)
    }
}

func stateText(_ s: SessionState) -> String {
    switch s {
    case .thinking: "thinking"
    case .needsYou: "needs you"
    case .done: "done"
    case .error: "error"
    case .idle: "idle"
    case .exited: "exited"
    case .unknown: "?"
    }
}
