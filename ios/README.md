# Tail (iOS)

The phone companion's app (milestone 4 of `docs/superpowers/specs/2026-11-13-phone-companion-design.md`). SwiftUI, iOS 18+, iPhone only.

- `EntireTailKit/`: a Swift package with everything that isn't a view: the wire models, the API client, the SSE parser, PKCE, the transcript window and the markdown block splitter. `swift test` here also decodes `../testdata/serve_contract.json`, the fixture the Go tests write, so a server change that breaks the app fails here.
- `App/`: the SwiftUI app: sign-in, session list, session screen, new-session form.
- `project.yml`: the Xcode project is generated from this. `EntireTail.xcodeproj` is not committed.

```sh
cd ios
xcodegen generate
open EntireTail.xcodeproj          # run on the phone from Xcode (team ZPXQN3927Y)
(cd EntireTailKit && swift test)
```

Sign-in is OIDC + PKCE against Pocket ID client "entire-tail remote" (`fb8da89e-…`, redirect `io.entire.entiretail:/oauth/callback`), in the system web sheet so the iCloud Keychain passkey is offered. The access token goes to tail.drjelly.org as `Authorization: Bearer`; oauth2-proxy accepts it and Caddy swaps it for the shared secret.

Simulator development skips Pocket ID and talks to `serve` directly (DEBUG builds only):

```sh
xcrun simctl install booted "<DerivedData>/Build/Products/Debug-iphonesimulator/Entire Tail.app"
SIMCTL_CHILD_TAIL_DEV_URL=http://127.0.0.1:47392 SIMCTL_CHILD_TAIL_DEV_SECRET="$(cat ~/.claude/entire-tail/serve/secret)" xcrun simctl launch --terminate-running-process booted io.entire.entiretail
```

Add `SIMCTL_CHILD_TAIL_DEV_OPEN=<session id>` to open straight onto a session.

Known limits: a permission prompt's text isn't in the API, so the session screen offers its usual three choices by number (1 Yes, 2 Always, 3 No). A question card with several questions is answered at the Mac: a digit doesn't move between its tabs.
