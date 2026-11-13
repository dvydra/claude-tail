import AuthenticationServices
import EntireTailKit
import Foundation
import Security
import SwiftUI

/// Holds the Pocket ID tokens: in memory, mirrored to the Keychain so a
/// relaunch stays signed in. Refreshes on demand.
actor TokenStore: TokenSource {
    private let config: OIDCConfig
    private var tokens: Tokens?
    private var refreshing: Task<Tokens, Error>?
    /// Told when the session is gone for good (refresh refused), so the UI can
    /// show the sign-in screen.
    private let onSignedOut: @Sendable () -> Void

    init(config: OIDCConfig, onSignedOut: @escaping @Sendable () -> Void) {
        self.config = config
        self.onSignedOut = onSignedOut
        tokens = Keychain.load()
    }

    var hasTokens: Bool { tokens != nil }

    func set(_ t: Tokens?) {
        tokens = t
        if let t { Keychain.save(t) } else { Keychain.delete() }
    }

    func bearer(forceRefresh: Bool) async throws -> String {
        guard let t = tokens else { throw APIError.unauthorized }
        if !forceRefresh, t.isFresh(at: Date()) { return t.accessToken }
        return try await refresh().accessToken
    }

    private func refresh() async throws -> Tokens {
        if let r = refreshing { return try await r.value }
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
            // invalid_grant: the refresh token is dead.
            signOut()
            throw APIError.unauthorized
        }
    }

    func signOut() {
        set(nil)
        onSignedOut()
    }

    /// POSTs to the token endpoint.
    static func exchange(_ c: OIDCConfig, _ fields: [(String, String)], previousRefresh: String? = nil) async throws -> Tokens {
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

enum Login {
    /// Runs the PKCE login in the system web sheet (where the iCloud Keychain
    /// passkey is offered) and exchanges the code for tokens.
    @MainActor
    static func run(_ c: OIDCConfig, using web: WebAuthenticationSession) async throws -> Tokens {
        let verifier = PKCE.verifier()
        let state = PKCE.verifier()
        let url = PKCE.authorizeURL(c, verifier: verifier, state: state)
        let callback = try await web.authenticate(
            using: url,
            callback: .customScheme(c.callbackScheme),
            preferredBrowserSession: .shared,
            additionalHeaderFields: [:]
        )
        guard let code = PKCE.code(from: callback, state: state) else {
            throw APIError.server(0, "Sign-in was refused or interrupted.")
        }
        return try await TokenStore.exchange(c, [
            ("grant_type", "authorization_code"),
            ("code", code),
            ("redirect_uri", c.redirectURI),
            ("client_id", c.clientID),
            ("code_verifier", verifier),
        ])
    }
}

/// The token blob as one generic-password item.
enum Keychain {
    static let service = "io.entire.entiretail.tokens"

    static func save(_ t: Tokens) {
        guard let data = try? JSONEncoder().encode(t) else { return }
        delete()
        let q: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
            kSecValueData as String: data,
        ]
        SecItemAdd(q as CFDictionary, nil)
    }

    static func load() -> Tokens? {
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

    static func delete() {
        SecItemDelete([
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
        ] as CFDictionary)
    }
}
