import AuthenticationServices
import EntireTailKit
import Foundation
import SwiftUI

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
