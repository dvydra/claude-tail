import EntireTailKit
import Foundation
import Observation

/// One open session screen: the transcript window, the live stream, and the
/// controls.
@MainActor @Observable
final class SessionModel {
    /// The session being shown. Changes when it carries on under a new id
    /// (a /clear or a worktree fork), so the screen follows the work.
    private(set) var id: String
    /// The id it carried on from, for the banner at the top.
    private(set) var continuedFrom: String?
    @ObservationIgnored let api: APIClient

    var transcript = Transcript()
    var status: String?
    var loadingOlder = false
    var sending = false
    var lastError: String?
    /// Bumped each time records arrive, so the view can scroll to the bottom.
    var tick = 0

    /// The trails this session watches (T1 lines, T2 panel), polled while open.
    var trails: SessionTrails?

    @ObservationIgnored private var follower: Task<Void, Never>?
    @ObservationIgnored private var trailPoller: Task<Void, Never>?

    init(id: String, api: APIClient) {
        self.id = id
        self.api = api
    }

    func start() {
        guard follower == nil else { return }
        follower = Task { [weak self] in await self?.follow() }
        // The Mac's tracker polls entire every 10s while something runs; asking
        // as often keeps the lines current and the tracker alive.
        trailPoller = Task { [weak self] in
            while !Task.isCancelled {
                guard let self else { return }
                if let t = try? await self.api.trails(of: self.id) { self.trails = t }
                try? await Task.sleep(for: .seconds(10))
            }
        }
    }

    func stop() {
        follower?.cancel()
        follower = nil
        trailPoller?.cancel()
        trailPoller = nil
    }

    /// Loads the newest page, then streams from its end, reconnecting from the
    /// last offset seen. A session launched a moment ago has no transcript yet
    /// (the file appears with the first turn), so a 404 waits and retries.
    private func follow() async {
        var backoff = 1.0
        while !Task.isCancelled {
            do {
                if !transcript.loaded {
                    let page = try await api.records(id)
                    transcript.load(page)
                    tick += 1
                }
                status = nil
                backoff = 1
                streaming: for try await ev in api.stream(id, offset: transcript.end) {
                    switch ev {
                    case let .records(recs, end):
                        transcript.append(recs, upTo: end)
                        tick += 1
                    case .reset:
                        transcript = Transcript()
                        break streaming
                    case let .continued(next):
                        // Follow it: start the new session from its beginning.
                        continuedFrom = id
                        id = next
                        transcript = Transcript()
                        trails = nil
                        backoff = 0
                        break streaming
                    }
                }
            } catch is CancellationError {
                return
            } catch APIError.server(404, _) {
                status = "Waiting for the session to start…"
            } catch {
                if Task.isCancelled { return }
                status = "Reconnecting… (\(error.localizedDescription))"
            }
            if backoff > 0 { try? await Task.sleep(for: .seconds(backoff)) }
            backoff = min(max(backoff, 0.5) * 2, 10)
        }
    }

    func loadOlder() async {
        guard transcript.hasOlder, !loadingOlder else { return }
        loadingOlder = true
        defer { loadingOlder = false }
        do {
            transcript.prepend(try await api.records(id, before: transcript.before))
        } catch {
            lastError = error.localizedDescription
        }
    }

    // MARK: controls

    func send(_ text: String) async -> Bool {
        let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !t.isEmpty else { return false }
        sending = true
        defer { sending = false }
        transcript.addEcho(t)
        tick += 1
        let ok = await run { try await self.api.send(self.id, text: t) }
        if !ok { transcript.dropEcho() }
        return ok
    }

    func answer(_ option: Int) async {
        _ = await run { try await self.api.answer(self.id, option: option) }
    }

    func interrupt() async {
        _ = await run { try await self.api.interrupt(self.id) }
    }

    private func run(_ op: () async throws -> Void) async -> Bool {
        do {
            try await op()
            lastError = nil
            return true
        } catch {
            lastError = error.localizedDescription
            return false
        }
    }
}
