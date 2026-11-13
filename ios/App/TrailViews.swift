import EntireTailKit
import SwiftUI

func trailSevColor(_ sev: String) -> Color {
    switch sev {
    case "bad": .red
    case "warn": .orange
    case "good": .green
    case "merged": .purple
    default: .gray
    }
}

/// A trail status line in the transcript: the terminal's full-width band.
struct TrailBand: View {
    let line: TrailLine
    var body: some View {
        let band = HStack(alignment: .firstTextBaseline, spacing: 6) {
            Text(line.text).font(.caption.monospaced().bold()).multilineTextAlignment(.leading)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .foregroundStyle(.white)
        .background(trailSevColor(line.sev).opacity(0.85), in: RoundedRectangle(cornerRadius: 6))
        if let s = line.url, let url = URL(string: s) {
            Link(destination: url) { band }
        } else {
            band
        }
    }
}

/// The terminal's `g` panel: every change this session watches.
struct TrailPanel: View {
    let trails: SessionTrails?
    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            List {
                if let t = trails {
                    if t.changes.isEmpty {
                        Section {
                            Text(t.branch.map { "No trail for branch \($0), and none mentioned in the last day." } ?? "No trails watched.")
                                .foregroundStyle(.secondary)
                        }
                    }
                    ForEach(t.changes) { c in TrailChangeSection(change: c) }
                    if let errs = t.errors, !errs.isEmpty {
                        Section("Couldn't fetch") {
                            ForEach(errs.sorted(by: { $0.key < $1.key }), id: \.key) { k, v in
                                VStack(alignment: .leading) {
                                    Text(k).font(.caption.monospaced())
                                    Text(v).font(.caption).foregroundStyle(.secondary)
                                }
                            }
                        }
                    }
                    if !t.lines.isEmpty {
                        Section("Status lines") {
                            ForEach(Array(t.lines.reversed().enumerated()), id: \.offset) { _, l in
                                HStack(alignment: .firstTextBaseline) {
                                    Circle().fill(trailSevColor(l.sev)).frame(width: 8, height: 8)
                                    Text(l.text).font(.caption)
                                    Spacer()
                                    Text(Date(timeIntervalSince1970: TimeInterval(l.at)), style: .time)
                                        .font(.caption2).foregroundStyle(.secondary)
                                }
                            }
                        }
                    }
                } else {
                    Section { ProgressView().frame(maxWidth: .infinity) }
                }
            }
            .themed(app.palette)
            .navigationTitle("Trails")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() } } }
        }
    }
}

struct TrailChangeSection: View {
    let change: TrailChange

    var body: some View {
        Section {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Circle().fill(trailSevColor(change.headlineSev)).frame(width: 10, height: 10)
                    Text(change.headline).font(.headline)
                }
                if let h = change.headlineHint, !h.isEmpty { Text(h).font(.caption).foregroundStyle(.secondary) }
                if let t = change.title { Text(t).font(.subheadline) }
                HStack(spacing: 8) {
                    if let b = change.branch { Text("⑂ \(b)") }
                    if let base = change.base { Text("→ \(base)") }
                    if let n = change.behindBy, n > 0 { Text("\(n) behind") }
                }
                .font(.caption).foregroundStyle(.secondary)
            }
            ForEach(change.gates, id: \.key) { g in
                HStack(alignment: .firstTextBaseline) {
                    Image(systemName: gateIcon(g)).foregroundStyle(gateColor(g))
                    VStack(alignment: .leading, spacing: 1) {
                        Text(g.key).font(.callout)
                        if let d = g.rationale ?? g.detail, !d.isEmpty { Text(d).font(.caption).foregroundStyle(.secondary) }
                    }
                    Spacer()
                    if g.blocking == true { Text("blocking").font(.caption2).foregroundStyle(.secondary) }
                }
            }
            ForEach(change.agents, id: \.name) { a in
                HStack {
                    Image(systemName: "sparkles").foregroundStyle(trailSevColor(a.sev))
                    Text(a.name)
                    Spacer()
                    Text(a.verdict ?? a.runStatus ?? "").font(.caption.bold()).foregroundStyle(trailSevColor(a.sev))
                }
            }
            ForEach(Array(change.findings.enumerated()), id: \.offset) { _, f in
                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 6) {
                        Text(f.severity.uppercased()).font(.caption2.bold()).foregroundStyle(f.severity == "high" ? .red : .orange)
                        if let file = f.file { Text(file + (f.line.map { ":\($0)" } ?? "")).font(.caption.monospaced()) }
                    }
                    Text(f.body).font(.caption)
                }
            }
            if let s = change.url, let url = URL(string: s) {
                Link("Open \(change.label) on Entire", destination: url)
            }
        } header: {
            Text("\(change.label) · \(change.project)" + (change.projectTitle.map { " · \($0)" } ?? ""))
        }
    }

    private func gateIcon(_ g: TrailChange.Gate) -> String {
        switch g.outcome ?? "" {
        case "passed": "checkmark.circle.fill"
        case "failed": "xmark.octagon.fill"
        default: g.last == "failed" ? "arrow.clockwise.circle" : "circle.dotted"
        }
    }

    private func gateColor(_ g: TrailChange.Gate) -> Color {
        switch g.outcome ?? "" {
        case "passed": .green
        case "failed": .red
        default: .orange
        }
    }
}

/// `entire trails`: the trails your sessions are on, right now and today.
struct TrailsDashboardView: View {
    let openSession: (String) -> Void
    @Environment(AppModel.self) private var app
    @State private var board: TrailsDashboard?
    @State private var error: String?
    @State private var poller: Task<Void, Never>?

    var body: some View {
        List {
            if let e = error { Section { Text(e).foregroundStyle(.red) } }
            if let b = board {
                let now = b.trails.filter(\.active)
                let today = b.trails.filter { !$0.active }
                if b.trails.isEmpty {
                    ContentUnavailableView("No trails today", systemImage: "point.topleft.down.to.point.bottomright.curvepath",
                                           description: Text("Trails your sessions mention show up here."))
                        .listRowBackground(Color.clear)
                }
                if !now.isEmpty { Section("Right now") { ForEach(now) { row($0) } } }
                if !today.isEmpty {
                    Section {
                        ForEach(today) { row($0) }
                    } header: {
                        Text("Earlier today")
                    } footer: {
                        Text("Updated \(ShortTime.ago(b.updatedAt)) ago")
                    }
                } else {
                    Section {} footer: { Text("Updated \(ShortTime.ago(b.updatedAt)) ago") }
                }
            } else if error == nil {
                Section { ProgressView().frame(maxWidth: .infinity) }
            }
        }
        .themed(app.palette)
        .navigationTitle("Trails")
        .refreshable { await load() }
        .onAppear {
            poller = Task {
                while !Task.isCancelled {
                    await load()
                    try? await Task.sleep(for: .seconds(5))
                }
            }
        }
        .onDisappear { poller?.cancel() }
    }

    @ViewBuilder
    private func row(_ r: TrailsDashboard.Row) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            if let url = URL(string: r.url) {
                Link(destination: url) {
                    HStack(spacing: 6) {
                        Text(r.title ?? r.url).font(.body.weight(.medium)).multilineTextAlignment(.leading)
                        if r.stale == true { Text("stale").font(.caption2).foregroundStyle(.orange) }
                    }
                }
            }
            HStack(spacing: 6) {
                Text(r.repo)
                if let s = r.status { Text(s) }
                if let b = r.branch, !b.isEmpty { Text("⑂ \(b)").lineLimit(1) }
            }
            .font(.caption).foregroundStyle(.secondary)
            ForEach(r.sessions) { s in
                if s.agent == "claude" {
                    Button { openSession(s.id) } label: { sessionLabel(s) }.buttonStyle(.borderless)
                } else {
                    sessionLabel(s).foregroundStyle(.secondary)
                }
            }
        }
    }

    private func sessionLabel(_ s: TrailsDashboard.Session) -> some View {
        HStack(spacing: 4) {
            Image(systemName: s.active ? "circle.fill" : "circle").font(.system(size: 7))
                .foregroundStyle(s.active ? .green : .secondary)
            Text(s.name ?? String(s.id.prefix(8))).font(.caption)
            Text(s.agent == "amp" ? "A" : "C").font(.caption2.monospaced()).foregroundStyle(.secondary)
        }
    }

    private func load() async {
        do {
            board = try await app.api.trailsDashboard()
            error = nil
        } catch {
            self.error = error.localizedDescription
        }
    }
}
