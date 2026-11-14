import Foundation

public enum APIError: Error, LocalizedError, Equatable {
    /// oauth2-proxy turned the request away (401, or a 302 to the login page).
    case unauthorized
    /// The server refused with a message (serve's `http.Error` text).
    case server(Int, String)
    case transport(String)

    public var errorDescription: String? {
        switch self {
        case .unauthorized: "Signed out. Sign in again."
        case let .server(code, msg): msg.isEmpty ? "Server error \(code)" : msg
        case let .transport(m): m
        }
    }
}

/// Supplies the bearer token. `fresh` is false on the retry after a 401, which
/// asks for a refreshed token rather than the cached one.
public protocol TokenSource: Sendable {
    func bearer(forceRefresh: Bool) async throws -> String
}

/// Talks to `entire-tail serve` through tail.drjelly.org.
public final class APIClient: Sendable {
    public let base: URL
    let tokens: TokenSource
    let session: URLSession
    let headers: [String: String]

    /// `headers` go on every request. Only the DEBUG direct-to-serve mode uses
    /// them, for the shared secret Caddy adds in production.
    public init(base: URL = URL(string: "https://tail.drjelly.org")!, tokens: TokenSource,
                headers: [String: String] = [:], session: URLSession? = nil) {
        self.base = base
        self.tokens = tokens
        self.headers = headers
        self.session = session ?? URLSession(configuration: .default, delegate: NoRedirects(), delegateQueue: nil)
    }

    // MARK: read

    public func sessions() async throws -> SessionsResponse {
        try await get("v1/sessions")
    }

    public func folders() async throws -> [Folder] {
        let r: FoldersResponse = try await get("v1/folders")
        return r.folders
    }

    public func info(_ id: String) async throws -> SessionInfo {
        try await get("v1/sessions/\(id)/info")
    }

    /// The on-device summary. Fails with a 503 where the Mac has no `fm`.
    public func summary(_ id: String) async throws -> AISummary {
        try await get("v1/sessions/\(id)/summary")
    }

    public func search(_ query: String, localOnly: Bool = false) async throws -> SearchResults {
        var q = [URLQueryItem(name: "q", value: query)]
        if localOnly { q.append(URLQueryItem(name: "local", value: "1")) }
        return try await get("v1/search", query: q)
    }

    public func trails(of id: String) async throws -> SessionTrails {
        try await get("v1/sessions/\(id)/trails")
    }

    public func trailsDashboard() async throws -> TrailsDashboard {
        try await get("v1/trails")
    }

    public func thread(_ slug: String) async throws -> ThreadDetail {
        try await get("v1/threads/\(slug)")
    }

    public func records(_ id: String, before: Int64 = 0, limit: Int = 200) async throws -> RecordsPage {
        try await get("v1/sessions/\(id)/records", query: [
            URLQueryItem(name: "before", value: String(before)),
            URLQueryItem(name: "limit", value: String(limit)),
        ])
    }

    // MARK: write

    public func send(_ id: String, text: String) async throws {
        try await postOK("v1/sessions/\(id)/send", ["text": text])
    }

    /// Picks option `option` (1-based) in a question card or permission prompt.
    public func answer(_ id: String, option: Int) async throws {
        try await postOK("v1/sessions/\(id)/answer", ["option": option])
    }

    public func interrupt(_ id: String) async throws {
        try await postOK("v1/sessions/\(id)/interrupt", [String: String]())
    }

    public func resume(_ id: String) async throws -> LaunchResponse {
        try await post("v1/sessions/\(id)/resume", [String: String]())
    }

    private struct Uploaded: Decodable { var path: String }

    /// Saves a file on the Mac for the session's Claude to read, and returns
    /// its absolute path there.
    public func upload(_ id: String, data: Data, name: String) async throws -> String {
        let r: Uploaded = try await perform { refresh in
            var req = try await self.request("v1/sessions/\(id)/upload", query: [URLQueryItem(name: "name", value: name)], forceRefresh: refresh)
            req.httpMethod = "POST"
            req.setValue("application/octet-stream", forHTTPHeaderField: "Content-Type")
            req.httpBody = data
            return req
        }
        return r.path
    }

    public func newSession(folder: String, personal: Bool, prompt: String) async throws -> LaunchResponse {
        try await post("v1/sessions", ["folder": folder, "account": personal ? "personal" : "work", "prompt": prompt])
    }

    public func openThread(_ slug: String) async throws -> LaunchResponse {
        try await post("v1/threads/\(slug)/open", [String: String]())
    }

    // MARK: stream

    public enum StreamEvent: Sendable {
        case records([Record], end: Int64)
        /// The transcript shrank; reload from scratch.
        case reset
        /// The session carries on under a new id (a /clear or a worktree
        /// fork). The stream ends after this.
        case continued(String)
    }

    /// Follows a session from `offset`. Ends when the connection drops; the
    /// caller reconnects from the last `end` it saw.
    public func stream(_ id: String, offset: Int64) -> AsyncThrowingStream<StreamEvent, Error> {
        AsyncThrowingStream { cont in
            let task = Task {
                do {
                    var req = try await request("v1/sessions/\(id)/stream", query: [URLQueryItem(name: "offset", value: String(offset))])
                    req.timeoutInterval = 60 * 60
                    req.setValue("text/event-stream", forHTTPHeaderField: "Accept")
                    let (bytes, resp) = try await session.bytes(for: req)
                    try check(resp, body: nil)
                    // Not `bytes.lines`: it drops blank lines, and a blank line is
                    // what ends an SSE event, so each event would wait for the
                    // next one to arrive.
                    var parser = SSEParser()
                    var splitter = LineSplitter()
                    for try await byte in bytes {
                        guard let line = splitter.push(byte) else { continue }
                        if let ev = parser.feed(line) { try emit(ev, cont) }
                    }
                    cont.finish()
                } catch {
                    cont.finish(throwing: error)
                }
            }
            cont.onTermination = { _ in task.cancel() }
        }
    }

    private func emit(_ ev: SSEEvent, _ cont: AsyncThrowingStream<StreamEvent, Error>.Continuation) throws {
        switch ev.event {
        case "records":
            let recs = try JSONDecoder().decode([Record].self, from: Data(ev.data.utf8))
            let end = Int64(ev.id ?? "") ?? (recs.last?.end ?? 0)
            cont.yield(.records(recs, end: end))
        case "reset":
            cont.yield(.reset)
        case "continued":
            let c = try JSONDecoder().decode(Continued.self, from: Data(ev.data.utf8))
            cont.yield(.continued(c.id))
        default:
            break
        }
    }

    // MARK: plumbing

    private func request(_ path: String, query: [URLQueryItem] = [], forceRefresh: Bool = false) async throws -> URLRequest {
        var url = base.appending(path: path)
        if !query.isEmpty { url.append(queryItems: query) }
        var req = URLRequest(url: url)
        let token = try await tokens.bearer(forceRefresh: forceRefresh)
        req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        for (k, v) in headers { req.setValue(v, forHTTPHeaderField: k) }
        return req
    }

    private func get<T: Decodable>(_ path: String, query: [URLQueryItem] = []) async throws -> T {
        try await perform { refresh in
            try await self.request(path, query: query, forceRefresh: refresh)
        }
    }

    private func post<T: Decodable>(_ path: String, _ body: some Encodable & Sendable) async throws -> T {
        let data = try JSONEncoder().encode(body)
        return try await perform { refresh in
            var req = try await self.request(path, forceRefresh: refresh)
            req.httpMethod = "POST"
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = data
            return req
        }
    }

    private struct OK: Decodable { var ok: Bool }

    private func postOK(_ path: String, _ body: some Encodable & Sendable) async throws {
        let _: OK = try await post(path, body)
    }

    /// Sends the request, and once more with a refreshed token if the proxy
    /// says unauthorized.
    private func perform<T: Decodable>(_ make: @Sendable (Bool) async throws -> URLRequest) async throws -> T {
        do {
            return try await once(make(false))
        } catch APIError.unauthorized {
            return try await once(make(true))
        }
    }

    private func once<T: Decodable>(_ req: URLRequest) async throws -> T {
        let data: Data
        let resp: URLResponse
        do {
            (data, resp) = try await session.data(for: req)
        } catch {
            throw APIError.transport(error.localizedDescription)
        }
        try check(resp, body: data)
        return try JSONDecoder().decode(T.self, from: data)
    }
}

/// Maps a response to an error, or nothing for a 2xx.
func check(_ resp: URLResponse, body: Data?) throws {
    guard let h = resp as? HTTPURLResponse else { throw APIError.transport("not HTTP") }
    switch h.statusCode {
    case 200..<300: return
    case 300..<400, 401, 403: throw APIError.unauthorized
    default:
        let msg = body.flatMap { String(data: $0, encoding: .utf8) }?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        throw APIError.server(h.statusCode, msg)
    }
}

/// oauth2-proxy answers an unauthenticated request with a 302 to the login
/// page. Following it would hand an HTML page to the JSON decoder; stopping
/// here turns it into `.unauthorized`.
final class NoRedirects: NSObject, URLSessionTaskDelegate, Sendable {
    func urlSession(_: URLSession, task _: URLSessionTask, willPerformHTTPRedirection _: HTTPURLResponse,
                    newRequest _: URLRequest) async -> URLRequest? { nil }
}
