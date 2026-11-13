import EntireTailKit
import SwiftUI

/// Starts a fresh Claude in a folder the Mac already knows (no free paths), as
/// a new tab in the Mac's "phone" window.
struct NewSessionView: View {
    /// Called with the new session's id, or nil when cancelled or when the
    /// server couldn't pin one.
    let done: (String?) -> Void
    @Environment(AppModel.self) private var app
    @State private var folders: [Folder] = []
    @State private var folder: String?
    @State private var personal = false
    @State private var prompt = ""
    @State private var filter = ""
    @State private var busy = false
    @State private var error: String?

    private var shown: [Folder] {
        filter.isEmpty ? folders : folders.filter { $0.name.localizedCaseInsensitiveContains(filter) || $0.dir.localizedCaseInsensitiveContains(filter) }
    }

    var body: some View {
        NavigationStack {
            Form {
                Section("First message (optional)") {
                    TextField("What should it do?", text: $prompt, axis: .vertical).lineLimit(2...6)
                }
                Section {
                    Toggle("Personal account (@)", isOn: $personal)
                }
                Section("Folder") {
                    TextField("Filter", text: $filter)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    if folders.isEmpty, error == nil { ProgressView() }
                    ForEach(shown) { f in
                        Button {
                            folder = f.dir
                        } label: {
                            HStack {
                                VStack(alignment: .leading) {
                                    Text(f.name).foregroundStyle(.primary)
                                    Text(f.dir).font(.caption2).foregroundStyle(.secondary).lineLimit(1).truncationMode(.head)
                                }
                                Spacer()
                                if folder == f.dir { Image(systemName: "checkmark").foregroundStyle(.tint) }
                            }
                        }
                    }
                }
                if let error { Section { Text(error).foregroundStyle(.red) } }
            }
            .navigationTitle("New session")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { done(nil) } }
                ToolbarItem(placement: .confirmationAction) {
                    Button(busy ? "Starting…" : "Start") { Task { await start() } }
                        .disabled(folder == nil || busy)
                }
            }
            .task {
                do { folders = try await app.api.folders() } catch { self.error = error.localizedDescription }
            }
        }
    }

    private func start() async {
        guard let folder else { return }
        busy = true
        defer { busy = false }
        do {
            let r = try await app.api.newSession(folder: folder, personal: personal, prompt: prompt)
            await app.refresh()
            done(r.id?.isEmpty == false ? r.id : nil)
        } catch {
            self.error = error.localizedDescription
        }
    }
}
