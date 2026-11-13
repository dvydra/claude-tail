import Foundation
import Security

/// Holds the Pocket ID tokens: in memory, mirrored to a Keychain item the app
/// and the widget share. Refreshes on demand.
///
/// Both processes refresh, and a refresh can rotate the refresh token, so the
/// one in memory may already be spent by the other. Before refreshing, and
/// again before giving up on a refused refresh, the store re-reads the
/// Keychain and takes what the other process saved.
public actor TokenStore: TokenSource {
    private let config: OIDCConfig
    private var tokens: Tokens?
    private var refreshing: Task<Tokens, Error>?
    /// Told when the session is gone for good (refresh refused), so the UI can
    /// show the sign-in screen.
    private let onSignedOut: @Sendable () -> Void

    public init(config: OIDCConfig, onSignedOut: @escaping @Sendable () -> Void = {}) {
        self.config = config
        self.onSignedOut = onSignedOut
        tokens = Keychain.load()
    }

    public var hasTokens: Bool { tokens != nil }

    public func set(_ t: Tokens?) {
        tokens = t
        if let t { Keychain.save(t) } else { Keychain.delete() }
    }

    public func bearer(forceRefresh: Bool) async throws -> String {
        guard let t = tokens else { throw APIError.unauthorized }
        if !forceRefresh, t.isFresh(at: Date()) { return t.accessToken }
        return try await refresh(forceRefresh: forceRefresh).accessToken
    }

    private func refresh(forceRefresh: Bool) async throws -> Tokens {
        if let r = refreshing { return try await r.value }
        // The other process may have refreshed already.
        if let k = Keychain.load(), k != tokens {
            tokens = k
            if !forceRefresh, k.isFresh(at: Date()) { return k }
        }
        guard let rt = tokens?.refreshToken else {
            signOut()
            throw APIError.unauthorized
        }
        let config = config
        let task = Task { try await Self.exchange(config, [
            ("grant_type", "refresh_token"),
            ("refresh_token", rt),
            ("client_id", config.clientID),
        ], previousRefresh: rt) }
        refreshing = task
        defer { refreshing = nil }
        do {
            let t = try await task.value
            set(t)
            return t
        } catch APIError.server(let code, _) where code == 400 || code == 401 {
            // invalid_grant. If the other process won a race for the same
            // refresh token, its tokens are in the Keychain (or about to be).
            try? await Task.sleep(for: .seconds(1))
            if let k = Keychain.load(), k.refreshToken != rt {
                tokens = k
                return k
            }
            signOut()
            throw APIError.unauthorized
        }
    }

    public func signOut() {
        set(nil)
        onSignedOut()
    }

    /// POSTs to the token endpoint.
    public static func exchange(_ c: OIDCConfig, _ fields: [(String, String)], previousRefresh: String? = nil) async throws -> Tokens {
        var req = URLRequest(url: c.tokenURL)
        req.httpMethod = "POST"
        req.setValue("application/x-www-form-urlencoded", forHTTPHeaderField: "Content-Type")
        req.httpBody = PKCE.form(fields)
        let (data, resp) = try await URLSession.shared.data(for: req)
        let code = (resp as? HTTPURLResponse)?.statusCode ?? 0
        guard code == 200 else {
            throw APIError.server(code, String(decoding: data, as: UTF8.self))
        }
        let r = try JSONDecoder().decode(TokenResponse.self, from: data)
        return Tokens(r, now: Date(), previousRefresh: previousRefresh)
    }
}

/// The token blob as one generic-password item in the Keychain group the app
/// and the widget share.
public enum Keychain {
    static let service = "io.entire.entiretail.tokens"
    /// `$(AppIdentifierPrefix)` + the group in both targets' entitlements.
    public static let accessGroup = "ZPXQN3927Y.io.entire.entiretail.shared"

    public static func save(_ t: Tokens) {
        guard let data = try? JSONEncoder().encode(t) else { return }
        delete()
        let q: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccessGroup as String: accessGroup,
            // Readable by the widget while the phone is locked, after the
            // first unlock since boot.
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
            kSecValueData as String: data,
        ]
        SecItemAdd(q as CFDictionary, nil)
    }

    /// Finds the item in any group this process can read, so the app still
    /// finds tokens saved before the shared group existed.
    public static func load() -> Tokens? {
        let q: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var out: CFTypeRef?
        guard SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess, let data = out as? Data else { return nil }
        return try? JSONDecoder().decode(Tokens.self, from: data)
    }

    /// Moves tokens saved by an older build (in the app's own group) into the
    /// shared one, where the widget can read them.
    public static func migrateToShared() {
        let q: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccessGroup as String: accessGroup,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        if SecItemCopyMatching(q as CFDictionary, nil) == errSecSuccess { return }
        if let t = load() { save(t) }
    }

    /// Deletes the item from every group this process can reach.
    public static func delete() {
        SecItemDelete([
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
        ] as CFDictionary)
    }
}
