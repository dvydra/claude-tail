# Tail (iOS)

The phone companion's app (milestone 4 of `docs/superpowers/specs/2026-11-13-phone-companion-design.md`). SwiftUI, iOS 18+, iPhone only.

- `EntireTailKit/`: a Swift package with everything that isn't a view: the wire models, the API client, the SSE parser, PKCE, the transcript window and the markdown block splitter. `swift test` here also decodes `../testdata/serve_contract.json`, the fixture the Go tests write, so a server change that breaks the app fails here.
- `App/`: the SwiftUI app: sign-in, session list, session screen, new-session form.
- `Widget/`: the Home Screen widget (medium, 4 keys; large, 8), the Stream Deck monitor's keys: state colour, thread or folder name, the iTerm tab colour as a dot, `@` for the personal account. It fetches `/v1/sessions` itself on WidgetKit's schedule; the app also reloads it whenever what it would show changes. The two share tokens through the Keychain group `ZPXQN3927Y.io.entire.entiretail.shared` and the last session list plus "seen" marks through the App Group `group.io.entire.entiretail`. Green (done, unread) clears when the session is opened on the phone, not at the desk. A key opens `io.entire.entiretail://session/<id>`.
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

Add `SIMCTL_CHILD_TAIL_DEV_OPEN=<session id>` to open straight onto a session. `SIMCTL_CHILD_TAIL_DEV_FOCUS=1` then focuses the composer 2s in and drops it 8s later, for checking the transcript's scroll while the keyboard comes and goes (the simulator can't be tapped from a script).

The App Group needs an explicit provisioning profile, so building for the phone needs the Apple account signed in to Xcode (Settings, Accounts) for `-allowProvisioningUpdates` to create it; the wildcard team profile doesn't carry App Groups.

Known limits: a permission prompt's text isn't in the API, so the session screen offers its usual three choices by number (1 Yes, 2 Always, 3 No). A question card with several questions is answered at the Mac: a digit doesn't move between its tabs.
