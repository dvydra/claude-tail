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
            .listSectionSpacing(.compact)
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
                    Section {
                        ForEach(layout.live) { l in
                            NavigationLink(value: Route.session(l.id)) { SessionRow(session: l.session, name: l.name, detail: l.detail) }
                        }
                    } header: {
                        LiveHeader(sessions: layout.live.map(\.session))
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
                                Label(busy == t.slug ? "Opening…" : "Start a fresh session", systemImage: "play.circle.fill")
                            }
                            .disabled(busy != nil)
                        }
                    } header: {
                        if let t = g.thread {
                            Button { path.append(.thread(t.slug)) } label: { GroupHeader(thread: t) }
                                .buttonStyle(.plain)
                        } else {
                            Text("Not on a thread")
                        }
                    }
                }
                if model.groups.isEmpty, model.listError == nil {
                    if model.lastLoaded == nil {
                        HStack { Spacer(); ProgressView(); Spacer() }.listRowBackground(Color.clear)
                    } else {
                        ContentUnavailableView("No sessions", systemImage: "terminal",
                                               description: Text("Nothing has run on the Mac in the last day."))
                    }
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

/// The Live header: a count, and how many are waiting on you.
struct LiveHeader: View {
    let sessions: [Session]
    var body: some View {
        let waiting = sessions.filter { $0.state.wantsAttention }.count
        HStack(spacing: 6) {
            Text("Live")
            Text("\(sessions.count)").foregroundStyle(.secondary).monospacedDigit()
            if waiting > 0 {
                Spacer()
                Label("\(waiting) waiting", systemImage: "hand.raised.fill")
                    .foregroundStyle(.orange)
                    .textCase(nil)
            }
        }
    }
}

/// A thread's section header: its name, and a badge when it's waiting on you.
/// Tapping it opens the thread page, where the whole thread.md is shown.
struct GroupHeader: View {
    let thread: ThreadInfo
    var body: some View {
        HStack(spacing: 6) {
            Text(thread.name).lineLimit(1)
            if thread.needsYou == true {
                Image(systemName: "hand.raised.fill")
                    .foregroundStyle(.orange)
                    .accessibilityLabel("needs you")
            }
            Spacer(minLength: 8)
            Image(systemName: "chevron.forward").font(.footnote.weight(.semibold)).foregroundStyle(.tertiary)
        }
        .contentShape(Rectangle())
    }
}

/// One search result: what matched, where, and when.
struct SearchRow: View {
    let hit: SearchResults.Hit
    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(hit.title ?? String(hit.id.prefix(8))).font(.body).lineLimit(2)
                if hit.profile == "personal" { PersonalMark() }
                Spacer(minLength: 8)
                AgoText(unix: hit.updated)
            }
            HStack(spacing: 4) {
                if let r = hit.repo, !r.isEmpty { Text(r) }
                if !hit.local { Text("· another machine") }
            }
            .font(.footnote)
            .foregroundStyle(.secondary)
            .lineLimit(1)
        }
    }
}

/// A session in the list. Line one: what it is and when it last moved. Line
/// two (live rows on a thread): the session's own latest title. Last line:
/// state, folder, branch.
struct SessionRow: View {
    let session: Session
    let name: String
    /// The session's own title under a thread's name; nil when `name` is it.
    var detail: String? = nil
    @Environment(\.palette) private var p

    private var faded: Bool { !session.running }

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            StateIcon(state: session.state)
                .font(.body)
                .frame(width: 20)
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(name)
                        .font(.body.weight(session.running ? .semibold : .regular))
                        .foregroundStyle(faded ? AnyShapeStyle(.secondary) : AnyShapeStyle(p.text))
                        .lineLimit(1)
                    if session.isPersonal { PersonalMark() }
                    Spacer(minLength: 8)
                    AgoText(unix: session.updated)
                }
                if let detail {
                    Text(detail).font(.subheadline).foregroundStyle(.secondary).lineLimit(1)
                }
                MetaLine(session: session)
            }
        }
        .padding(.vertical, 1)
        .accessibilityElement(children: .combine)
    }
}

/// state · folder · ⑂ branch, small. The state word takes the state's colour
/// only when it asks for attention.
struct MetaLine: View {
    let session: Session
    var body: some View {
        HStack(spacing: 4) {
            Text(stateText(session.state))
                .foregroundStyle(session.state.wantsAttention ? AnyShapeStyle(stateColor(session.state)) : AnyShapeStyle(.secondary))
                .fontWeight(session.state.wantsAttention ? .semibold : .regular)
            if let c = session.cwd, !c.isEmpty {
                Text("·")
                Text((c as NSString).lastPathComponent)
            }
            if let b = session.branch, !b.isEmpty {
                Text("·")
                Text("\(Image(systemName: "arrow.triangle.branch")) \(b)")
            }
        }
        .font(.footnote)
        .foregroundStyle(.secondary)
        .lineLimit(1)
    }
}

/// Relative time in the trailing column: "4m", "2h". Spoken in full.
struct AgoText: View {
    let unix: Int64
    var body: some View {
        Text(ShortTime.ago(unix))
            .font(.footnote)
            .monospacedDigit()
            .foregroundStyle(.secondary)
            .accessibilityLabel(ShortTime.spoken(unix))
    }
}

/// The personal account's marker, the terminal's pink `@`.
struct PersonalMark: View {
    var body: some View {
        Text("@").font(.subheadline.bold()).foregroundStyle(.pink).accessibilityLabel("personal account")
    }
}

/// A session's state as an SF Symbol: the shape says it even without colour.
struct StateIcon: View {
    let state: SessionState
    var body: some View {
        Image(systemName: stateSymbol(state))
            .symbolRenderingMode(.monochrome)
            .foregroundStyle(stateColor(state))
            .symbolEffect(.variableColor.iterative, options: .repeating, isActive: state == .thinking)
            .accessibilityLabel(stateText(state))
    }
}

extension SessionState {
    /// Needs you or failed: the two worth a glance from across the room.
    var wantsAttention: Bool { self == .needsYou || self == .error }
}

func stateSymbol(_ s: SessionState) -> String {
    switch s {
    case .thinking: "ellipsis.circle.fill"
    case .needsYou: "hand.raised.circle.fill"
    case .done: "checkmark.circle.fill"
    case .error: "exclamationmark.octagon.fill"
    case .idle: "circle"
    case .exited, .unknown: "moon.zzz"
    }
}

func stateColor(_ s: SessionState) -> Color {
    switch s {
    case .thinking: .blue
    case .needsYou: .orange
    case .done: .green
    case .error: .red
    case .idle: .secondary
    case .exited, .unknown: Color.secondary.opacity(0.6)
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
