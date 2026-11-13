import EntireTailKit
import Foundation
import Observation
import WidgetKit

/// App-wide state: sign-in, and the session list polled while the app is in
/// front. Session screens read their session's live state from here.
@MainActor @Observable
final class AppModel {
    let config = OIDCConfig.drjelly
    @ObservationIgnored private(set) var tokens: TokenStore!
    @ObservationIgnored private(set) var api: APIClient!

    /// "system", or one of entire-tail's theme ids. Remembered on the phone.
    var themeID: String = UserDefaults.standard.string(forKey: "theme") ?? "system" {
        didSet { UserDefaults.standard.set(themeID, forKey: "theme") }
    }
    var palette: Palette { Palette(TailTheme.named(themeID)) }

    var signedIn = false
    var groups: [SessionGroup] = []
    var listError: String?
    var lastLoaded: Date?

    @ObservationIgnored private var poller: Task<Void, Never>?

    // MARK: widget

    @ObservationIgnored let shared = SharedStore()
    /// Sessions on screen now: whatever they say is read as it arrives.
    @ObservationIgnored private var viewing: Set<String> = []
    /// What the large widget would show, to reload it only when that changes.
    @ObservationIgnored private var widgetKeys: [WidgetKey]?
    /// A session to open, from a widget key's link.
    var pendingOpen: String?

    init() {
        Keychain.migrateToShared()
        let store = TokenStore(config: config) { [weak self] in
            Task { @MainActor in self?.signedOut() }
        }
        tokens = store
        #if DEBUG
        // Simulator development: talk to serve directly, skipping Pocket ID.
        // SIMCTL_CHILD_TAIL_DEV_URL=http://127.0.0.1:47392 SIMCTL_CHILD_TAIL_DEV_SECRET=… xcrun simctl launch …
        let env = ProcessInfo.processInfo.environment
        if let u = env["TAIL_DEV_URL"].flatMap(URL.init(string:)), let secret = env["TAIL_DEV_SECRET"] {
            api = APIClient(base: u, tokens: DevToken(), headers: ["X-Entire-Tail-Secret": secret])
            signedIn = true
            return
        }
        #endif
        api = APIClient(tokens: store)
        Task { signedIn = await store.hasTokens }
    }

    func signIn(_ t: Tokens) async {
        await tokens.set(t)
        signedIn = true
        listError = nil
        await refresh()
    }

    func signOut() async {
        await tokens.signOut()
    }

    private func signedOut() {
        signedIn = false
        groups = []
        shared.lastSessions = nil
        WidgetCenter.shared.reloadAllTimelines()
        stopPolling()
    }

    // MARK: list

    func session(_ id: String) -> Session? { listed(id)?.session }

    /// The session with its thread, for naming it the way the list does.
    func listed(_ id: String) -> ListedSession? { ListLayout.find(id, in: groups) }

    func refresh() async {
        guard signedIn else { return }
        do {
            let r = try await api.sessions()
            groups = r.groups
            listError = nil
            lastLoaded = Date()
            shared.lastSessions = r
            for id in viewing { markSeen(id) }
            reloadWidgetIfChanged()
        } catch APIError.unauthorized {
            // TokenStore already tried a refresh; a second unauthorized after
            // that means the proxy won't take this token.
            listError = "The proxy refused the token. Sign out and in again."
        } catch {
            listError = error.localizedDescription
        }
    }

    func startViewing(_ id: String) {
        viewing.insert(id)
        markSeen(id)
        reloadWidgetIfChanged()
    }

    func stopViewing(_ id: String) {
        markSeen(id)
        viewing.remove(id)
        reloadWidgetIfChanged()
    }

    private func markSeen(_ id: String) {
        guard let s = session(id) else { return }
        let listed = Set(groups.flatMap { $0.sessions.map(\.id) })
        shared.markSeen(id, updated: s.updated, keep: listed)
    }

    /// Reloads the widgets when what they'd show has changed. A reload asked
    /// for while the app is in front doesn't count against the widget's
    /// daily budget.
    private func reloadWidgetIfChanged() {
        let keys = WidgetKeys.pick(groups, seen: shared.seen, slots: 8)
        guard keys != widgetKeys else { return }
        widgetKeys = keys
        WidgetCenter.shared.reloadAllTimelines()
    }

    func startPolling() {
        guard poller == nil else { return }
        poller = Task { [weak self] in
            while !Task.isCancelled {
                await self?.refresh()
                try? await Task.sleep(for: .seconds(3))
            }
        }
    }

    func stopPolling() {
        poller?.cancel()
        poller = nil
    }
}

#if DEBUG
struct DevToken: TokenSource {
    func bearer(forceRefresh _: Bool) async throws -> String { "dev" }
}
#endif
