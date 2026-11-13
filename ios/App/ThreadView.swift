import EntireTailKit
import SwiftUI

/// One thread in full: thread.md rendered, its sessions, and Open fresh.
struct ThreadView: View {
    let slug: String
    /// Navigates to a session opened from here.
    let openSession: (String) -> Void
    @Environment(AppModel.self) private var app
    @State private var detail: ThreadDetail?
    @State private var error: String?
    @State private var opening = false

    /// This thread's sessions from the list, running first.
    private var sessions: [Session] {
        app.groups.first { $0.thread?.slug == slug }?.sessions ?? []
    }

    var body: some View {
        List {
            if let d = detail {
                Section {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack(spacing: 8) {
                            Text(d.status).font(.caption.bold()).foregroundStyle(.secondary)
                            if d.needsYou == true {
                                Text("needs you").font(.caption.bold()).foregroundStyle(.orange)
                            }
                        }
                        if let w = d.waitingOn, !w.isEmpty {
                            Text("Waiting on: ").bold() + Text(w)
                        }
                    }
                }
                ForEach(d.sections, id: \.title) { s in
                    Section(s.title) { MarkdownText(source: s.body) }
                }
            } else if let error {
                Section { Text(error).foregroundStyle(.red) }
            } else {
                Section { ProgressView().frame(maxWidth: .infinity) }
            }

            Section("Sessions") {
                ForEach(sessions) { s in
                    NavigationLink(value: Route.session(s.id)) { SessionRow(session: s, name: s.label) }
                }
                if !sessions.contains(where: \.running) {
                    Button {
                        Task { await openFresh() }
                    } label: {
                        Label(opening ? "Opening…" : "Open fresh on the Mac", systemImage: "play.circle")
                    }
                    .disabled(opening)
                }
            }
        }
        .listStyle(.insetGrouped)
        .themed(app.palette)
        .navigationTitle(detail?.name ?? "Thread")
        .navigationBarTitleDisplayMode(.inline)
        .refreshable { await load() }
        .task { await load() }
    }

    private func load() async {
        do {
            detail = try await app.api.thread(slug)
            error = nil
        } catch {
            self.error = error.localizedDescription
        }
    }

    private func openFresh() async {
        opening = true
        defer { opening = false }
        do {
            let r = try await app.api.openThread(slug)
            await app.refresh()
            if let id = r.id, !id.isEmpty { openSession(id) }
        } catch {
            self.error = error.localizedDescription
        }
    }
}
