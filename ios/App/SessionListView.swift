import EntireTailKit
import SwiftUI

/// Where the navigation stack can go.
enum Route: Hashable {
    case session(String)
    case thread(String)
    case trails
}

struct SessionListView: View {
    @Environment(AppModel.self) private var model
    @State private var path: [Route] = []
    @State private var showNew = false
    @State private var actionError: String?
    @State private var busy: String?
    // Search: what was said, across every session (the terminal's --search).
    @State private var query = ""
    @State private var results: SearchResults?
    @State private var searching = false
    @State private var searchError: String?

    private var showingSearch: Bool { !query.isEmpty && (results != nil || searching || searchError != nil) }

    var body: some View {
        NavigationStack(path: $path) {
            List {
                if showingSearch {
                    searchSection
                } else {
                    sessions
                }
            }
            .searchable(text: $query, prompt: "Search what was said")
            .onSubmit(of: .search) { Task { await runSearch() } }
            .onChange(of: query) { _, q in if q.isEmpty { results = nil; searchError = nil } }
            .listStyle(.insetGrouped)
            .themed(model.palette)
            #if DEBUG
            .task {
                let env = ProcessInfo.processInfo.environment
                if path.isEmpty, let id = env["TAIL_DEV_OPEN"] { path.append(.session(id)) }
                if path.isEmpty, let slug = env["TAIL_DEV_THREAD"] { path.append(.thread(slug)) }
                if let q = env["TAIL_DEV_SEARCH"], query.isEmpty { query = q; await runSearch() }
                if path.isEmpty, env["TAIL_DEV_TRAILS"] != nil { path.append(.trails) }
            }
            #endif
            .onChange(of: model.pendingOpen, initial: true) { _, id in
                guard let id else { return }
                model.pendingOpen = nil
                path = [.session(id)]
            }
            .navigationTitle("Sessions")
            .refreshable { await model.refresh() }
            .navigationDestination(for: Route.self) { r in
                switch r {
                // .id: a widget link swaps [.session(A)] for [.session(B)] in
                // place, and without it SwiftUI keeps A's view and its model.
                case let .session(id): SessionView(id: id).id(id)
                case let .thread(slug): ThreadView(slug: slug) { id in path.append(.session(id)) }
                case .trails: TrailsDashboardView { id in path.append(.session(id)) }
                }
            }
            .toolbar { toolbar }
            .sheet(isPresented: $showNew) {
                NewSessionView { id in
                    showNew = false
                    if let id { path.append(.session(id)) }
                }
            }
            .alert("Couldn't do that", isPresented: Binding(get: { actionError != nil }, set: { if !$0 { actionError = nil } })) {
                Button("OK") { actionError = nil }
            } message: { Text(actionError ?? "") }
        }
    }

    @ViewBuilder
    private var searchSection: some View {
        Section {
            if searching {
                HStack(spacing: 8) { ProgressView(); Text("Searching transcripts and Entire…").foregroundStyle(.secondary) }
            } else if let e = searchError {
                Text(e).foregroundStyle(.red)
            } else if let r = results, r.hits.isEmpty {
                Text("Nothing matched \"\(r.query)\".").foregroundStyle(.secondary)
            }
            ForEach(results?.hits ?? []) { h in
                if h.local {
                    NavigationLink(value: Route.session(h.id)) { SearchRow(hit: h) }
                } else {
                    SearchRow(hit: h).opacity(0.55)
                }
            }
        } header: {
            if let r = results, !searching { Text("\(r.hits.count) results, best match first") }
        } footer: {
            if results?.hits.contains(where: { !$0.local }) == true {
                Text("Dimmed results are sessions on another machine: Entire knows them, this Mac has no transcript to open.")
            }
        }
    }

    private func runSearch() async {
        let q = query.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else { return }
        searching = true
        searchError = nil
        defer { searching = false }
        do {
            results = try await model.api.search(q)
        } catch {
            searchError = error.localizedDescription
        }
    }

    @ViewBuilder
    private var sessions: some View {
                if let e = model.listError {
                    Section { Label(e, systemImage: "exclamationmark.triangle").foregroundStyle(.orange) }
                }
                let layout = ListLayout(model.groups)
                if !layout.live.isEmpty {
                    Section("Live") {
                        ForEach(layout.live) { l in
                            NavigationLink(value: Route.session(l.id)) { SessionRow(session: l.session, name: l.name, detail: l.detail) }
                        }
                    }
                }
                ForEach(layout.rest, id: \.self) { g in
                    Section {
                        ForEach(g.sessions) { s in
                            NavigationLink(value: Route.session(s.id)) { SessionRow(session: s, name: s.label) }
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
                        if let t = g.thread {
                            Button { path.append(.thread(t.slug)) } label: { GroupHeader(thread: t) }
                                .buttonStyle(.plain)
                        } else {
                            Text("No thread")
                        }
                    }
                }
                if model.groups.isEmpty, model.listError == nil {
                    ContentUnavailableView(model.lastLoaded == nil ? "Loading…" : "No sessions",
                                           systemImage: "terminal")
                }
    }

    @ToolbarContentBuilder
    private var toolbar: some ToolbarContent {
        ToolbarItem(placement: .topBarTrailing) {
            HStack(spacing: 4) {
                Button { path.append(.trails) } label: { Image(systemName: "point.topleft.down.to.point.bottomright.curvepath") }
                    .accessibilityLabel("Trails")
                Button { showNew = true } label: { Image(systemName: "plus") }
            }
        }
        ToolbarItem(placement: .topBarLeading) {
            Menu {
                // The terminal's themes, generated from themes/.
                Picker("Theme", selection: Bindable(model).themeID) {
                    Text("System").tag("system")
                    ForEach(TailTheme.bundled) { t in Text(t.name).tag(t.id) }
                }
                .pickerStyle(.menu)
                Button("Sign out", role: .destructive) { Task { await model.signOut() } }
            } label: { Image(systemName: "person.crop.circle") }
        }
    }

    private func resume(_ s: Session) async {
        busy = s.id
        defer { busy = nil }
        do {
            let r = try await model.api.resume(s.id)
            await model.refresh()
            path.append(.session((r.id?.isEmpty == false ? r.id : nil) ?? s.id))
        } catch { actionError = error.localizedDescription }
    }

    private func openThread(_ t: ThreadInfo) async {
        busy = t.slug
        defer { busy = nil }
        do {
            let r = try await model.api.openThread(t.slug)
            await model.refresh()
            if let id = r.id, !id.isEmpty { path.append(.session(id)) }
        } catch { actionError = error.localizedDescription }
    }
}

/// A thread's section header: just its name. Tapping it opens the thread page,
/// where the whole thread.md is shown rather than a cut-off line here.
struct GroupHeader: View {
    let thread: ThreadInfo
    var body: some View {
        HStack(spacing: 6) {
            Text(thread.name)
            if thread.needsYou == true {
                Text("needs you").font(.caption2.bold()).foregroundStyle(.orange)
            }
            Spacer()
            Image(systemName: "chevron.right").font(.caption2)
        }
        .contentShape(Rectangle())
    }
}

/// One search result: what matched, where, and when.
struct SearchRow: View {
    let hit: SearchResults.Hit
    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 4) {
                Text(hit.title ?? String(hit.id.prefix(8))).lineLimit(2)
                if hit.profile == "personal" { Text("@").bold().foregroundStyle(.pink) }
            }
            HStack(spacing: 6) {
                if let r = hit.repo, !r.isEmpty { Text(r) }
                Text(Date(timeIntervalSince1970: TimeInterval(hit.updated)), style: .relative)
                if !hit.local { Text("· another machine") }
            }
            .font(.caption)
            .foregroundStyle(.secondary)
            .lineLimit(1)
        }
    }
}

struct SessionRow: View {
    let session: Session
    let name: String
    /// The session's own title under a thread's name; nil when `name` is it.
    var detail: String? = nil
    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            StateDot(state: session.state).padding(.top, 5)
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 4) {
                    Text(name).font(.body.weight(.medium)).lineLimit(1)
                    if session.isPersonal { Text("@").font(.body.bold()).foregroundStyle(.pink) }
                }
                if let detail {
                    Text(detail).font(.subheadline).foregroundStyle(.secondary).lineLimit(1)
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
