import CryptoKit
import Foundation

/// OIDC configuration for the app's public Pocket ID client.
public struct OIDCConfig: Sendable {
    public var issuer: URL
    public var clientID: String
    public var redirectURI: String
    public var scopes: [String]

    public init(issuer: URL, clientID: String, redirectURI: String, scopes: [String]) {
        self.issuer = issuer
        self.clientID = clientID
        self.redirectURI = redirectURI
        self.scopes = scopes
    }

    /// Pocket ID at id.drjelly.org, client "entire-tail remote".
    public static let drjelly = OIDCConfig(
        issuer: URL(string: "https://id.drjelly.org")!,
        clientID: "fb8da89e-4ba4-4ec6-8163-f562964e4652",
        redirectURI: "io.entire.entiretail:/oauth/callback",
        scopes: ["openid", "profile", "email", "offline_access"]
    )

    public var callbackScheme: String {
        String(redirectURI.prefix { $0 != ":" })
    }
    public var authorizeURL: URL { issuer.appending(path: "authorize") }
    public var tokenURL: URL { issuer.appending(path: "api/oidc/token") }
}

public enum PKCE {
    /// A 43-character verifier from 32 random bytes (RFC 7636 §4.1).
    public static func verifier() -> String {
        var g = SystemRandomNumberGenerator()
        let bytes = (0..<32).map { _ in UInt8.random(in: .min ... .max, using: &g) }
        return base64URL(Data(bytes))
    }

    public static func challenge(for verifier: String) -> String {
        base64URL(Data(SHA256.hash(data: Data(verifier.utf8))))
    }

    public static func base64URL(_ data: Data) -> String {
        data.base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }

    public static func authorizeURL(_ c: OIDCConfig, verifier: String, state: String) -> URL {
        var comps = URLComponents(url: c.authorizeURL, resolvingAgainstBaseURL: false)!
        comps.queryItems = [
            .init(name: "response_type", value: "code"),
            .init(name: "client_id", value: c.clientID),
            .init(name: "redirect_uri", value: c.redirectURI),
            .init(name: "scope", value: c.scopes.joined(separator: " ")),
            .init(name: "state", value: state),
            .init(name: "code_challenge", value: challenge(for: verifier)),
            .init(name: "code_challenge_method", value: "S256"),
        ]
        return comps.url!
    }

    /// Pulls the code out of the redirect, checking state. Returns nil on a
    /// mismatch or an error redirect.
    public static func code(from callback: URL, state: String) -> String? {
        let items = URLComponents(url: callback, resolvingAgainstBaseURL: false)?.queryItems ?? []
        func v(_ n: String) -> String? { items.first { $0.name == n }?.value }
        guard v("state") == state, v("error") == nil else { return nil }
        return v("code")
    }

    /// The form body for the token endpoint.
    public static func form(_ fields: [(String, String)]) -> Data {
        var allowed = CharacterSet.alphanumerics
        allowed.insert(charactersIn: "-._~")
        return Data(fields.map { k, v in
            "\(k)=\(v.addingPercentEncoding(withAllowedCharacters: allowed) ?? v)"
        }.joined(separator: "&").utf8)
    }
}

/// What the token endpoint returns.
public struct TokenResponse: Codable, Sendable {
    public var accessToken: String
    public var idToken: String?
    public var refreshToken: String?
    public var expiresIn: Double?

    enum CodingKeys: String, CodingKey {
        case accessToken = "access_token"
        case idToken = "id_token"
        case refreshToken = "refresh_token"
        case expiresIn = "expires_in"
    }
}

/// Tokens as the app keeps them.
public struct Tokens: Codable, Sendable, Equatable {
    public var accessToken: String
    public var idToken: String?
    public var refreshToken: String?
    public var expiresAt: Date

    public init(accessToken: String, idToken: String?, refreshToken: String?, expiresAt: Date) {
        self.accessToken = accessToken
        self.idToken = idToken
        self.refreshToken = refreshToken
        self.expiresAt = expiresAt
    }

    /// Builds from a token response; a refresh that omits the refresh token
    /// keeps the old one.
    public init(_ r: TokenResponse, now: Date, previousRefresh: String? = nil) {
        accessToken = r.accessToken
        idToken = r.idToken
        refreshToken = r.refreshToken ?? previousRefresh
        expiresAt = now.addingTimeInterval(r.expiresIn ?? 3600)
    }

    /// Stale a minute early, so a request never leaves with a token that
    /// expires on the way.
    public func isFresh(at now: Date) -> Bool { expiresAt.timeIntervalSince(now) > 60 }
}
