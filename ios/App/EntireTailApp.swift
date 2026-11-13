import AuthenticationServices
import EntireTailKit
import SwiftUI

@main
struct EntireTailApp: App {
    @State private var model = AppModel()
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup {
            Group {
                if model.signedIn {
                    SessionListView()
                } else {
                    LoginView()
                }
            }
            .environment(model)
            .environment(\.palette, model.palette)
            .onChange(of: phase, initial: true) { _, p in
                if p == .active, model.signedIn { model.startPolling() } else { model.stopPolling() }
            }
            .onChange(of: model.signedIn) { _, on in
                if on, phase == .active { model.startPolling() }
            }
            .onOpenURL { url in
                if let id = WidgetLink.session(from: url) { model.pendingOpen = id }
            }
        }
    }
}

struct LoginView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.webAuthenticationSession) private var web
    @State private var busy = false
    @State private var error: String?

    var body: some View {
        VStack(spacing: 24) {
            Spacer()
            Image(systemName: "text.bubble")
                .font(.system(size: 56))
                .foregroundStyle(.tint)
            Text("Tail").font(.largeTitle.bold())
            Text("Claude sessions on the Mac at home.\nNeeds the home VPN.")
                .multilineTextAlignment(.center)
                .foregroundStyle(.secondary)
            Spacer()
            if let error {
                Text(error).font(.footnote).foregroundStyle(.red).multilineTextAlignment(.center)
            }
            Button {
                Task { await signIn() }
            } label: {
                Text(busy ? "Signing in…" : "Sign in with Pocket ID").frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
            .controlSize(.large)
            .disabled(busy)
        }
        .padding(24)
    }

    private func signIn() async {
        busy = true
        defer { busy = false }
        do {
            let t = try await Login.run(model.config, using: web)
            error = nil
            await model.signIn(t)
        } catch let e as ASWebAuthenticationSessionError where e.code == .canceledLogin {
            error = nil
        } catch {
            self.error = error.localizedDescription
        }
    }
}
