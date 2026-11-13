import EntireTailKit
import SwiftUI

/// The terminal's `i` card: an on-device summary, the session's details, and
/// the trails and PRs it mentions.
struct InfoView: View {
    let id: String
    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss
    @State private var info: SessionInfo?
    @State private var summary: AISummary?
    @State private var summaryNote: String? = "Summarising on the Mac…"
    @State private var error: String?

    var body: some View {
        NavigationStack {
            List {
                Section("Summary") {
                    if let s = summary {
                        VStack(alignment: .leading, spacing: 8) {
                            Text(s.headline).font(.headline)
                            Text(s.summary)
                            if !s.keyPoints.isEmpty {
                                VStack(alignment: .leading, spacing: 4) {
                                    ForEach(s.keyPoints, id: \.self) { k in
                                        HStack(alignment: .firstTextBaseline, spacing: 6) {
                                            Text("•").foregroundStyle(.secondary)
                                            Text(k)
                                        }
                                    }
                                }
                            }
                            Text(s.outcome).italic().foregroundStyle(.secondary)
                        }
                        .padding(.vertical, 4)
                    } else if let n = summaryNote {
                        HStack(spacing: 8) {
                            if n.hasSuffix("…") { ProgressView() }
                            Text(n).foregroundStyle(.secondary)
                        }
                    }
                }
                if let i = info {
                    Section("Session") {
                        row("Title", i.title)
                        row("Repo", i.repo)
                        row("Folder", i.cwd.map { ($0 as NSString).abbreviatingWithTildeInPath })
                        row("Branch", i.branch)
                        row("Account", i.profile == "personal" ? "personal (@)" : "work")
                        row("Model", i.model)
                        row("Messages", String(i.messages))
                        if let s = i.started { row("Started", date(s)) }
                        row("Updated", date(i.updated))
                    }
                    Section("Tokens") {
                        row("Total", compactCount(i.tokens.total))
                        row("Input", compactCount(i.tokens.input))
                        row("Output", compactCount(i.tokens.output))
                        row("Cache read", compactCount(i.tokens.cacheRead))
                        row("Cache write", compactCount(i.tokens.cacheWrite))
                    }
                    if !i.links.isEmpty {
                        Section("Trails and PRs") {
                            ForEach(i.links) { l in
                                if let url = URL(string: l.url) {
                                    Link(destination: url) {
                                        Label(l.label, systemImage: l.kind == "trail" ? "point.topleft.down.to.point.bottomright.curvepath" : "arrow.triangle.pull")
                                    }
                                }
                            }
                        }
                    }
                    Section("Transcript") {
                        Text(i.path).font(.caption.monospaced()).textSelection(.enabled)
                        Text(i.id).font(.caption.monospaced()).textSelection(.enabled)
                    }
                } else if let error {
                    Section { Text(error).foregroundStyle(.red) }
                } else {
                    Section { ProgressView().frame(maxWidth: .infinity) }
                }
            }
            .themed(app.palette)
            .navigationTitle("Info")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() } } }
            .task { await load() }
        }
    }

    @ViewBuilder
    private func row(_ label: String, _ value: String?) -> some View {
        if let value, !value.isEmpty {
            LabeledContent(label) {
                Text(value).multilineTextAlignment(.trailing).textSelection(.enabled)
            }
        }
    }

    private func date(_ unix: Int64) -> String {
        Date(timeIntervalSince1970: TimeInterval(unix)).formatted(date: .abbreviated, time: .shortened)
    }

    private func load() async {
        do {
            info = try await app.api.info(id)
        } catch {
            self.error = error.localizedDescription
        }
        do {
            summary = try await app.api.summary(id)
            summaryNote = nil
        } catch APIError.server(503, let msg) {
            // The Mac's own reason: fm missing, or its terms not accepted yet.
            summaryNote = msg.isEmpty ? "No summary on this Mac." : msg.prefix(1).uppercased() + msg.dropFirst()
        } catch {
            summaryNote = "No summary: \(error.localizedDescription)"
        }
    }
}
