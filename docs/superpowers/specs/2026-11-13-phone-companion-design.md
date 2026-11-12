# Phone companion

## Why

entire-tail shows every running Claude session on the Mac, but only to someone sitting at the Mac. Daniel wants the same from his phone: see the active sessions, read them, reply, answer prompts, resume one he closed, and start new ones. It relies on the Mac being on at home and the phone being on the home WireGuard VPN (UniFi). Out-of-house use is out of scope.

## Goals

1. A native iPhone app lists Claude sessions grouped by thread: running ones, ones from the last 24h that have exited, and open threads with nothing running.
2. Opening a session shows its transcript rendered natively and follows it live.
3. From the phone: send a message, tap an answer to a question card or permission prompt, interrupt with Esc, copy any turn as markdown or Slack mrkdwn.
4. From the phone: start a new session in a known folder, resume an exited session, open a thread fresh.
5. Push notifications for `Done`, questions, permission prompts and API errors, only when Daniel is away from the Mac.
6. Last: a Home Screen widget that looks like the Stream Deck agent monitor.

## Non-goals (v1)

- Amp, Codex, agy. Claude only. The API carries an `agent` field so Amp can follow.
- Sessions outside iTerm are listed and readable, but can't be replied to.
- A raw-keys row (arrows, Tab, Ctrl-C). Dialogs the app doesn't recognise wait for the desk.
- Thread writes beyond registering a session: no park, unpark or status changes.
- Model choice, worktree creation, or free-text paths when starting a session.
- Working while the Mac is away from home.

## Decisions

### How input reaches Claude

Typed into the session's iTerm pane, the path Ctrl-T send mode already uses (`sendmode.go`: osascript `write text … newline NO`, addressed by iTerm session id, control bytes as `character id N`). This is the only route that can answer permission prompts and question cards, and it means a session continued from the phone is the same one Daniel finds at his desk.

The peer socket (`messagingSocketPath`) was rejected: Claude frames its messages as a teammate's request and it can't answer a prompt.

Unverified, and checked first (M0): `write text` reaching iTerm while the screen is locked.

### What runs on the Mac

`entire-tail serve`, a KeepAlive LaunchAgent installed by `entire-tail serve install`, following the `tap install` pattern: stable binary path, load, then wait for a real health check before saying it's installed, launchctl behind package-var seams so tests never load a real agent.

It runs in the GUI session so osascript to iTerm works. macOS asks once for Automation permission for `entire-tail` to control iTerm.

It holds a power assertion (the in-process equivalent of `caffeinate -i`) while any Claude session is live, and releases it when none are. Display sleep and screen lock still happen.

### Network and auth

```
phone (WireGuard) → tail.drjelly.org: Traefik, real TLS, pocket-id-auth
                  → Caddy (adds X-Entire-Tail-Secret)
                  → 192.168.1.111:<port>, entire-tail serve
```

- k3s-config gets `apps/entire-tail/`: Ingress with `default-pocket-id-auth@kubernetescrd`, a Caddy deployment in the seedbox style, the shared secret from 1Password vault `k3s`.
- The app authenticates with OIDC + PKCE against a new public Pocket ID client, in `ASWebAuthenticationSession`, using the iCloud Keychain passkey. It sends `Authorization: Bearer <access token>` and keeps the refresh token in the Keychain.
- oauth2-proxy gains `--skip-jwt-bearer-tokens=true` and `--extra-jwt-issuers=https://id.drjelly.org=<app client id>`. Browser apps keep using the cookie.
- `serve` listens on the LAN and rejects any request without the shared secret header. It never sees the user's token.
- The Mac has a DHCP reservation for `192.168.1.111`.

### Data, not text

The server sends the canonical `Record`s as JSON. The app renders them with SwiftUI: markdown bodies, tool calls as collapsible rows, question cards and permission prompts as buttons. The ANSI renderer is not involved. Each assistant turn also carries its Slack mrkdwn (`toSlackMrkdwn` + `mdtable.go`), so the app doesn't port that conversion.

A fixture of API responses is committed and checked by both the Go tests and the Swift tests, so the contract can't drift silently.

### Session list

Grouped by thread (from the vault's session registry, `lookupSession`), open threads first, then "no thread":

- Running sessions, from `live.go`'s registry read.
- Exited sessions from the last 24h, with Resume.
- Open threads with nothing running, with their next step from `thread.md` and Open fresh.

States per session: thinking (registry `busy`), needs you (question, permission marker), done/unread (`Done` not yet opened in the app), error (API error line, cleared by the next activity), idle. An idle session with no `Done` and nothing pending shows "waiting on something I can't show".

### Launching

All launches open a 3-pane workspace (`workspaceScript`: claude + tail + shell) as a new tab in one dedicated "phone" iTerm window. If iTerm isn't running or that window is gone, `serve` starts iTerm and creates it. The session id is minted up front (`newSessionID`) so the app can open the session before Claude writes anything.

- New session: folder from the tree's repo groups (no free-text path), account (work default, `@` personal via `accountEnvPrefix`), optional first prompt passed as argv through `paneSafePrompt`.
- Resume: `claude --resume <id>` in `workspaceCwd`.
- Open thread fresh: `threadFreshTarget` + `threadReassessPrompt`, `registerSession` before launch, the same as `⏎` in the threads view.

### Session screen

1. Message box, sent with Enter.
2. Answer buttons on questions and permission prompts; a tap sends that option's digit.
3. Interrupt: sends Esc.
4. Long-press a turn: Copy markdown, Copy for Slack.

Opening a session loads the last 200 records; scrolling up pages back. While open, it follows over SSE from a byte offset and resumes from that offset after a reconnect.

### Push

Sent straight from the Mac to APNs with a `.p8` key from Entire's developer account. No relay. Events: `Done`, question, permission prompt (early only if the pending hooks are installed), API error. Sent only when HID idle time (`ioreg -c IOHIDSystem`) is over 5 minutes or the screen is locked. Per-session mute in the app. Tapping a push opens that session.

### Widget (last milestone)

Large (4×2, 8 keys) and medium (4×1, 4 keys), the look of `streamdeck-agent-monitor`'s `key-image.ts`: edge-to-edge state colour (grey thinking, amber needs you, green done/unread, red error, black idle), bold wrapped label, iTerm tab-colour badge top-left, `@` top-right for a personal-account session. Label: thread title, else folder name. Keys fill by error → needs-approval → thinking → unread → idle, running sessions only. Tapping a key opens the session; opening it clears green.

Freshness is push-driven: every state change that matters sends a push (silent while Daniel is at the desk) and the app reloads the widget timeline. The iOS widget-push API and its budget are unverified and get checked before this milestone starts. Fallback: a Live Activity for "needs you".

### Code layout

- Server: `serve*.go` in this repo's `package main`.
- App: `ios/` in this repo, SwiftUI, installed through Xcode on Entire's developer account.
- Cluster: a separate change in `k3s-config`.

## API sketch

All under `/v1`, JSON, behind the shared secret.

| Method | Path | Does |
|---|---|---|
| GET | `/sessions` | list grouped by thread, with state |
| GET | `/sessions/{id}/records?before=&limit=200` | page of Records, newest last |
| GET | `/sessions/{id}/stream?offset=` | SSE of Records from a byte offset |
| POST | `/sessions/{id}/send` | `{text}` typed + Enter |
| POST | `/sessions/{id}/answer` | `{option}` digit |
| POST | `/sessions/{id}/interrupt` | Esc |
| POST | `/sessions/{id}/resume` | resume workspace tab |
| POST | `/sessions` | `{folder, account, prompt}` new workspace tab |
| POST | `/threads/{slug}/open` | fresh session on a thread |
| GET | `/folders` | tree repo groups for the new-session form |
| POST | `/devices` | register an APNs token |
| POST | `/sessions/{id}/mute` | `{muted}` |

## Milestones

0. **Spike.** Done in part on 2026-11-13: from a one-shot LaunchAgent (`launchctl bootstrap gui/501`), osascript typed into an iTerm session by id and opened a tab with a `command`, with no Automation prompt. Still unverified: the same with the screen locked. Daniel chose to assume it works; M2 gets checked locked before it's called done. Lock state is readable from `ioreg -n Root -d1`: `CGSSessionScreenIsLocked"=Yes` appears only while locked, and `IOConsoleLocked` read `No` in every sample, so it isn't trusted.
1. **Read API.** `serve` with `/sessions`, `/records`, `/stream`, `/folders`, shared-secret check, LaunchAgent install, power assertion. Contract fixture.
2. **Write API.** send, answer, interrupt; new, resume, thread open into the phone window. Done 2026-11-13, verified live with the screen unlocked: new session, single-line and two-line sends, a question card answered with `2`, Esc mid-reply, `/exit` through its numbered dialog, resume. Still unverified with the screen locked. Thread open is covered by tests only.
3. **Cluster.** `tail.drjelly.org`, Caddy, Pocket ID app client, oauth2-proxy flags (k3s-config).
4. **App.** Login, list, session screen, controls, copy, new-session form.
5. **Push.** APNs from the Mac, idle/lock gate, mute, tap-through.
6. **Widget.** Verify widget push, then large + medium widgets.

## Open

- Pocket ID client and APNs key creation are Daniel's (Entire developer account).
