# entire-tail

Pretty live-view of your current AI coding agent session: Claude Code, Amp,
Codex CLI, or Antigravity. Ships as an [`entire`](https://docs.entire.io) plugin,
also runs standalone.

## Why

CLI coding agents render their TUIs directly into the main terminal buffer
with cursor moves (they don't use the alt-screen). The terminal scrollback
captures every partial repaint — so scrolling up to re-read a long
conversation gives you overlapping fragments of UI chrome, not a clean
history. Most agents also have no in-app scroll keybind, no `/history`, no
`/transcript`. Once a message has left the visible viewport, there's no good
way to read it back without exiting.

File-backed agents append each event to a local JSONL file. Amp threads can run
locally, on a runner, or in an orb, so entire-tail reads them through Amp's
supported `threads` and `top` CLI commands and keeps a local last-good cache.

`entire-tail` discovers the session source, follows it, formats each event
nicely, and renders the markdown bodies **in-process**
with [glamour](https://github.com/charmbracelet/glamour) (the same renderer
[glow](https://github.com/charmbracelet/glow) is built on) using a custom
flush-left style. It's a single self-contained Go binary — no `jq`, `glow`,
`awk`, or other runtime dependencies.

Open it in a separate Zellij pane next to the agent. New messages stream in.
Scroll back through the pane buffer to read clean, full-width markdown of
the session.

## Supported agents

| Agent          | Discovery                                                        |
|----------------|------------------------------------------------------------------|
| Claude Code    | `~/.claude/projects/<encoded-cwd>/*.jsonl`                       |
| Amp            | `amp threads list/export/search`, `amp top --stream-jsonl`, cache under `~/.cache/entire-tail/amp` |
| Codex CLI      | `~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl` (cwd from `session_meta`) |
| Antigravity    | `~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript.jsonl` (metadata from `cache/conversation_metadata.json` & `cache/last_conversations.json`, live PIDs via `presence/<id>.lock`) |

The default tree combines Claude, Amp, Codex, and Antigravity (`C`/`A`/`X`/`Y`). `--agent auto --no-pick` chooses the
newest matching session for `$PWD`. Force one source with
`--agent claude|amp|codex|agy`.

## Install

```sh
./install.sh
```

The script does three things in one shot:

1. Builds the Go binary in place (requires the [Go toolchain](https://go.dev/dl/)).
2. Symlinks `entire-tail`, `entire-wtf`, and `entire-trails` into `~/.local/bin/`.
3. Registers it via `entire plugin install` if the [`entire`](https://docs.entire.io)
   CLI is on `$PATH`, so you can invoke it as `entire tail` or open the dashboard
   directly with `entire wtf` or `entire trails`.

The binary embeds its themes, so it's self-contained — the symlink works from
anywhere. After editing source or themes, re-run `./install.sh` (or
`go build -o entire-tail .`) to rebuild.

**No runtime dependencies** beyond the binary itself. The session tree
additionally uses `pgrep` + `lsof` when present (both ship with macOS and most
Linux) to mark which sessions are live; without them the tree still works, just
without live markers.

On **macOS 26+** the `i` card's AI summary uses Apple's built-in Foundation
Models CLI (`fm`, `/usr/bin/fm`) on the on-device model — no build step, no extra
dependency. When `fm` is absent the card falls back to metadata only.

## Where are my trails?

`entire trails` (standalone: `entire-trails`, or `entire-tail trails`) shows trails associated with your Claude and Amp sessions. **Right now** lists trails backed by an active session on the matching repository and branch. **Earlier today** keeps trails mentioned or worked on since local midnight, including stopped sessions and merged trails. A link alone is labelled `mentioned`, not proof that a session owns the branch.

Use `/` to search titles, repositories, trail numbers, and session names. Arrow keys select a trail; Enter opens its canonical Entire URL. `s` tails an associated session, offering a choice when there are several; quitting the tail returns to the same search and selection. `r` requests a scan and `q` exits.

Collection runs while the view is open. For collection while it is closed, explicitly enable `entire trails install`; `entire trails status` reports collector health, and `entire trails uninstall` stops background collection without deleting history. Installation requires a stable binary outside a worktree. The main installer registers commands but does not enable monitoring.

The catalog lives at `~/Library/Application Support/entire-tail/trails/catalog.json`. Claude transcripts are read incrementally; Amp uses its CLI exports and the local live feed when present. Trail titles, status, and branch matches need the authenticated `entire` CLI. Unavailable metadata retains the last known title with a stale marker. Remote sessions without a locally resolvable repository remain mention-only unless repository and branch identity can be established. Scans are serialized, with cached inventory and bounded metadata requests; a cold catalog can take several scans to fill.

This command does not run WTF conflict checks, send notifications, or modify trails or sessions. Codex harvesting is not included.

## Usage

```sh
entire tail                                # adopt a nearby Claude/Amp agent, else open the combined tree
entire-tail                                # same, when called standalone
entire tail --no-pick                      # skip the picker: auto-detect + tail $PWD
entire tail --agent codex                  # force a specific agent (tails directly)
entire tail --agent amp --no-pick          # newest Amp thread for $PWD
entire tail --follow-session T-...         # follow one Amp thread exactly
entire tail /path/to/session.jsonl         # follow an explicit session
entire tail --theme dracula                # pick a bundled theme (default: tokyo-night)
entire tail -t nord -b 50                  # short flags also work
entire tail --no-backfill                  # skip history, only follow new events
entire tail --tool-style dots              # show tool calls as colored dots
entire tail --tool-style full              # Claude-style: ⏺ Update(main.go) + ⎿ diff
entire tail --collapse 10                  # collapse user pastes over 10 lines
entire tail --no-collapse                  # show every user message in full
entire tail --wrap                         # wrap prose between words (default: terminal soft-wrap)
entire tail --list                         # static ls-style dump of every session
entire tail --list --days 3                # ...only sessions from the last 3 days
entire tail --live                         # only the sessions running right now
entire wtf                                 # active sessions plus sessions seen today
entire wtf install                         # install and load the monitoring LaunchAgent
entire wtf status                          # report monitoring health
entire wtf uninstall                       # unload monitoring; preserve registry history
entire-tail wtf                            # same dashboard, standalone
entire tail --list-themes                  # see what's available
entire tail --help                         # full options
```

All flags also have env-var equivalents (`ENTIRE_TAIL_AGENT`,
`ENTIRE_TAIL_THEME`, `ENTIRE_TAIL_BACKFILL`, `ENTIRE_TAIL_TOOL_STYLE`,
`ENTIRE_TAIL_COLLAPSE`, `ENTIRE_TAIL_PICK`, `ENTIRE_TAIL_DAYS`,
`ENTIRE_TAIL_CLAUDE_BIN`, `ENTIRE_TAIL_NO_WRAP`, `GLOW_STYLE`) for shell-rc
convenience — flags override env vars when both are set. The legacy
`CLAUDE_TAIL_*` variants are still honored.

### Today's dashboard (`entire wtf`)

`entire wtf`, or `entire-tail wtf` when run standalone, shows **Badness**, **Now**, **WIP trails**, and **Recently stopped**, in that order. Sessions remain selectable; findings and trail rows are informational. The registry at `~/Library/Application Support/entire-tail/wtf/state.json` keeps trail and worktree history indefinitely, while ended session rows expire after local midnight.

Each row gets a concise summary from Apple's on-device Foundation Models CLI when it is available. If `fm` is missing, fails, or returns unusable output, the dashboard keeps the row and uses a deterministic session title or id instead. Claude pending-question and permission markers add a `needsUser` note without relying on the model.

Only a full trail URL, `https://entire.io/gh/<owner>/<repo>/trails/<id>` or `https://entire.io/et/…`, counts as a trail reference. It counts only in the user's or the agent's own words, not in tool input or output, and only from a checkout of that trail's repo. Shorthands such as `<owner>/<repo>#<id>` or `trail 11` are ignored, because GitHub writes PRs and issues the same way and sessions use them to talk about a trail as well as to work on one. The first timestamped valid session/worktree reference owns the trail and survives restarts. The canonical worktree is selected once: a source-branch match wins, otherwise the first valid claim wins.

A trail is WIP while an associated session is active, an associated worktree is dirty, or it has commits absent from the local remote-default ref. Clean merged history is hidden. Missing and unknown worktree state are never treated as clean, and old dirty or unmerged associations remain visible regardless of age.

Badness reports five finding kinds: duplicate active claims, existing WIP elsewhere, work outside the canonical worktree, work on the default branch, and a missing canonical worktree with active or unfinished work elsewhere. Each finding shows its owner, challenger, canonical and actual paths, deterministic evidence, and delivery state.

Use `↑`/`↓` to select a session, `Enter` to open it, `r` to refresh, and `q` or Escape to quit. With monitoring installed, the LaunchAgent scans every two seconds and `r` requests its next scan. Without monitoring, opening the dashboard and each `r` perform one read-only fallback scan; the foreground never writes state or a scan-request marker. The daemon saves conservative partial state after a degraded scan, counts it as a successful scan, and lists the unreadable sources in `health.json`; the footer shows how many there are. Facts from unavailable or errored worktrees remain unknown, so they cannot support clean-state claims or trigger unsafe findings.

`entire wtf install` installs and loads the `io.entire.entire-tail.wtf` LaunchAgent. The plist records the PATH of the shell that ran the install, because launchd's default PATH has neither `entire` (trail metadata) nor `amp` (thread exports); re-run the install after moving either. Worktrees an active session is in are inspected on every scan; the rest are refreshed at most once a minute, eight at a time, each with its own ten-second budget. `entire wtf status` reports its current health, and `entire wtf uninstall` unloads it. The plist is `~/Library/LaunchAgents/io.entire.entire-tail.wtf.plist`, health is `~/Library/Application Support/entire-tail/wtf/health.json`, and daemon output is `~/Library/Application Support/entire-tail/wtf/daemon.log`. Uninstall removes the plist and health file but preserves `state.json` and its registry history.

For each new finding occurrence, monitoring allows at most one successful or unknown delivery per channel. Claude receipts are recorded as `held`, `sent`, or `refused`; no receipt after the bounded wait is treated as sent because the complete frame reached Claude's socket. An Amp command that times out after starting is `unknown` and is not retried, because delivery may have happened. Failed attempts retry independently per channel with backoff. Restart converts an interrupted `sending` delivery to `unknown`, preventing a duplicate. Warnings tell the challenger to **stop and check with Daniel**.

Monitoring is advisory. It never cleans a worktree, reassigns a trail, switches a branch, mutates a trail, or performs any other automatic cleanup or repair.

### It picks its own mode (iTerm2, macOS)

Run `entire-tail` bare and the pane layout decides what you get:

| Where you ran it | What opens |
|---|---|
| a tab with no split | the tree; `⏎` lays out the 3-pane workspace here |
| a pane beside Claude or Amp in the same tab | `--live`, cursor on that agent's session; `⏎` tails it |
| anywhere else | the tree; `⏎` tails in place |

Any flag that already says what to show (`--live`, `-p`, `--no-pick`, `--follow-session`, a file, a search) skips the detection.

Every terminal carries `ITERM_SESSION_ID` (`wNtNpM:…`, window, tab, pane) in its environment. entire-tail matches Claude and Amp processes in its own tab. Claude supplies an exact pid-to-session registry entry; Amp is matched to the `T-…` diagnostic log open by that process. Agents in another tab or window never count.

### …and the tree points at it too

`Ctrl-X` from a tail asks for the tree, and you used to land in a list with no clue which row was the agent you were just looking at.

So the tree runs the same placement without the "exactly one" rule: every running
claude is located by its `ITERM_SESSION_ID` and resolved to the transcript it's
writing. Sessions in **this tab** get a `◀`, and the tree **opens with the cursor
already on one** (expanding its group to get there). The footer names the mark
when it's on screen:

```
  11 folders · 35 sessions · ◀ runs in this tab
```

Only **this tab** counts. A claude in another tab of the same window is ignored,
so a fresh terminal in a folder opens with the cursor on **that folder's row**,
where `⏎` starts a new session in it — one key, no hunting.

It's strictly additive — nothing gets *un*-marked because no process was found
near you — and inert off iTerm or without `pgrep`/`lsof`, where the cursor starts
where it always did.

## Live keys

While following on an interactive terminal, single keypresses adjust what new
events show as they stream:

| key            | effect                                                        |
|----------------|---------------------------------------------------------------|
| `?`            | **settings** — a live panel of everything you can change, with its current value; see below |
| `y`            | **copy the last agent message as Slack mrkdwn** — press again within 3s to add the one before it |
| `m`            | toggle agent text between rendered markdown and **Slack mrkdwn source** |
| `w`            | toggle **word wrap** (off by default) — off, each paragraph is one long logical line, so a mouse drag-select copies it unbroken (the bar shows `wrap` while it's on) |
| `t`            | cycle tool-call rendering: **full → dots → hidden**           |
| `T`            | cycle the color **theme** — steps through the bundled themes and re-renders the whole transcript in the new theme |
| `c`            | toggle collapsing of long user pastes                         |
| `p`            | **pin to bottom** — the tail in a full-screen view that follows the end as it grows. Scrolling up (wheel, ↑, PgUp) pauses it and the footer counts the lines below; End, `G` or `p` pins it again. `p` while pinned, or `q`/Esc, returns to the normal tail. Plain drag-select is off in this view (Option-drag works in iTerm) |
| `→`            | **focus subagents** — open the session's subagent transcripts (see below) |
| `g`            | **trail status**: agents, gates, findings and merge state for every Entire trail this session watches (see "Trail status lines") |
| `r`            | re-render the whole transcript with current settings (`t`/`T`/`c`/`m`/`w` already do this themselves) |
| Ctrl-T         | **send mode** — every key goes to the agent pane in this iTerm tab (the claude or amp writing this session, or the only one in the tab) while the tail keeps streaming, and what you type is echoed under a `---` at the bottom; Ctrl-T again to stop. Ctrl-C still quits the tail, so use Esc to interrupt the agent |
| Ctrl-X         | **back to the tree** — pop out of a Claude or Amp tail; pick another with `t`, or use `Enter`/`c`/`a` for a workspace |
| Ctrl-W         | Open a workspace around the current Claude or Amp tail: keep the tail on the left, resume the agent above a shell on the right. Refuses if this iTerm tab already has split panes. |
| Ctrl-R, `y`    | **restart the tail** on whatever `entire-tail` binary is installed now (run after `./install.sh`). Keeps the session it is following, the theme, tool style, wrap and collapse. Any key other than `y` cancels |
| `q` / Ctrl-D / Ctrl-C | quit                                                   |

`t`/`c` declutter the view on the fly — handy when an agent goes on a long
tool-call spree and you just want the prose. Each of `t`/`T`/`c`/`m`/`w`
**re-renders as it goes**, so what's on screen reflects the new setting
immediately. This is a streaming view, not an alt-screen TUI, so a re-render
appends a fresh copy rather than repainting in place — your terminal's /
Zellij's native scrollback keeps working.

Every re-render prints the **whole transcript** — a toggle and `r` do the same
amount of work, and the only difference is that a toggle changes a setting
first. Rendering a session is cheap, and a partial copy is its own kind of
confusing: scroll up out of it and you're back in the stale one with no seam to
tell you where the boundary was. This way your scrollback holds one complete
transcript in whatever settings you just picked.
### The settings panel (`?`)

A one-line `keys:` legend prints in the startup banner; **`?`** opens the panel
it points at. Every setting is a row with its **current value** beside it, so it
also answers "which tool style / theme am I in now?" after a few `t`/`T` presses
have scrolled the banner away:

```
╭─ entire-tail 1.20261111.3 ───────────────────────────────────────╮
│                                                                  │
│ ▸ theme         ████████████████  tokyo-night                    │
│   tools         dots                                             │
│   collapse      user pastes > 5 lines                            │
│   wrap          on, 99 columns  · this session only              │
│   bodies        rendered markdown  · this session only           │
│   prompt hooks  installed  · writes ~/.claude/settings.json      │
│   api tap       running  · launchd agent                         │
│                                                                  │
│ ── session ───────────────────────────────────────────────────── │
│   agent     claude                                               │
│   session   ~/.claude/projects/-repo/abc.jsonl                   │
│   backfill  all (1..188 of 188)                                  │
│                                                                  │
│ ── keys ────────────────────────────────────────────────────────  ⋯
╰──────────────────────────── ↑↓ move · ←→ change · q close ───────╯
```

`↑↓` moves, `←→` (or `⏎`) changes the row, `q`/`Esc`/`?` closes. Changes take
effect immediately; the transcript re-renders once when the panel closes, since
nothing underneath an alt-screen is visible while it's open. The theme row
carries a strip of the theme's colours ahead of its name, most visible first
(USER box, AGENT box, dim, body text, heading, inline code, bold, link), so `←→`
previews a palette before the transcript is redrawn in it. The session
context, the key map and the dot legend live below the settings in the same
scroll, so nothing the old help card showed was lost.

**Changes are remembered.** Theme, tool style and collapse
are written to `~/.claude/entire-tail/settings.json` and picked up next launch.
They sit *below* flags and env vars in precedence — `--theme dracula` still wins
for that run — and the file is created only once you change something, so an
install that never opens the panel behaves exactly as it always did. Delete the
file to go back to the defaults.

Not every row is remembered:

- **wrap** and **bodies** (the `w` word wrap and the `m` mrkdwn view) are modes
  you flip for a moment, to read or to copy something out, not preferences, so
  neither is remembered. A wrap that came back pinned on the next morning read
  as "wrap won't turn off", and coming back tomorrow to raw mrkdwn would read as
  a broken renderer. (Older versions did save wrap; a leftover `"wrap"` key in
  the file is ignored and dropped on the next write.)
- **prompt hooks** and **api tap** reach outside this process (they edit
  `~/.claude/settings.json` and load a launchd agent), so they don't move on a
  stray arrow key: `⏎` arms the row, a second `⏎` does it, and any other key
  cancels.

### Getting text out into Slack

Most of what you copy out of a tail ends up pasted into Slack, so `y` copies it
already converted: **`y` puts the last agent message on the clipboard as Slack
mrkdwn.** Press it again within 3 seconds and it extends backwards one message
at a time (`copied 2 messages as slack mrkdwn`).

The unit is one *message*, not everything since your last prompt — a working
turn can be twenty minutes of narration around tool calls, and what you want in
Slack is almost always the last thing the agent actually said. A message that
arrives as two records still yanks as one (they share a message id).

It converts from the transcript's **raw markdown**, not from the screen — a
mouse-drag gets you glamour's soft-wrapped, indented, ANSI-colored rendering,
while `y` gets the text itself. `**bold**` becomes `*bold*`, `*italic*` becomes
`_italic_`, `~~strike~~` becomes `~strike~`, headings become bold lines, bullets
become `•`. Links stay as `[text](url)` — the composer understands that form.

**Code is never rewritten.** Anything inside a fence or backticks is passed
through byte-for-byte, and a fence keeps its fence (minus the language tag,
which mrkdwn ignores) — so a command you copy still runs when you paste it into
a terminal, and in Slack it lands in a code box you can copy back out of. Each
` ``` ` is put on a line of its own, since a one-line ` ```code``` ` renders in
Slack as literal backticks.

The conversion targets the Slack **composer** — a human pasting into the message
box — not the Web API. So no HTML escaping (`&amp;` would paste literally) and
never `<url|text>` (that form is only parsed for API-posted messages, so it
would paste literally too).

### Tables get padded, and wide ones collapse into blocks

Slack renders no tables at all, so one that fits goes into a code fence — the box
is monospaced, so the columns line up — and the cells are **re-padded on the way
in**, because a source table almost never arrives aligned:

```
| Agent       | Discovery        | Notes     |
|-------------|------------------|-----------|
| Claude Code | projects/*.jsonl | default   |
| agy         | brain logs       | id lookup |
```

Alignment markers (`:--`, `:-:`, `--:`) are kept and decide which side the
padding goes on. Widths are measured in display columns, so a CJK glyph or an
emoji — two cells wide in a monospaced box — doesn't knock every column after it
out by one. Only the whitespace *between* cells is touched: a command in a cell
still runs when you paste it back out.

Past **80 columns laid out**, an aligned table stops fitting a message pane, so
it's turned inside out into one block per row instead:

```
*api-gateway* · prod · us-east-1 · healthy
• Cluster: eks-prod-use1 · Replicas: 6 · CPU req: 500m
• Mem req: 1Gi · Image tag: v2.14.3 · Owner: platform
• Last deploy: 2026-09-08 14:02
```

- The **first column is the heading**, in bold.
- The columns you'd *filter* on join it bare — short, repeating, word-like values
  (`prod`, `us-east-1`, `healthy`) that still read with their names removed. A
  bare `6` or `500m` would be a riddle, so numeric columns stay in the body.
- Everything else keeps its **column name inline**, so a line still makes sense
  once the header row has scrolled away, packed a few to a line.
- A column with the **same value in every row** is stated once above the blocks
  and dropped from them: `_Same for every row: Env prod · Status healthy_`.

A table inside a code fence is someone's output, not a table to reformat, and is
passed through untouched — as is a table with more cells in a row than in its
header, since reformatting that one would mean dropping the extras. This is a
**mrkdwn-only** transform: the terminal rendering keeps its box-drawn table,
which is what a monospaced pane is for.

`m` is the same conversion applied to the screen: agent text renders as mrkdwn
source instead of glamour, so whatever you drag-select with the mouse already
*is* mrkdwn. Handy when you want one paragraph rather than a whole turn. User
turns keep rendering normally, and like `t`/`c` it affects new events — press
`r` to redraw the history.

Clipboard access is `pbcopy` on macOS (`wl-copy`/`xclip` on Linux), falling back
to OSC 52 through the terminal, which is what makes `y` work over ssh/tmux.

`T` (shift-`t`) cycles the color theme. Unlike `t`/`c`, it re-renders the whole
transcript itself — glamour body colors already in the scrollback can't be
recolored in place, so it appends a fresh copy in the new theme (a `⟳ theme:
<name>` divider marks it). It steps through the bundled themes in order (same
set as `--list-themes` / the `-t` flag), wrapping around; a `-s/--style` body
override is not carried into the cycle.

## Trail status lines

A Claude or Amp tail on a terminal watches the Entire trails its session works on, and prints a coloured line into the transcript when one changes:

```
⛬ k3s-config/10 (P32) · build failed · 2 new findings (1 high)
```

The line is a full-width band: red when something broke, amber for something to look at, green when something got better, grey for merged or closed. A red line also rings the bell. The change id and the project trail id are links to entire.com.

Which trails:

- **Pushing:** the change on the session's current branch, found with `entire trail show --branch`. Claude only, since only Claude transcripts record a cwd.
- **Reviewing:** a trail URL in your messages or the agent's text, or an `entire trail <subcommand> <selector>` command the agent ran, in the last 24 hours. Tool output doesn't count: a `trail show` that lists ten changes isn't ten trails you're working on. A project trail URL watches each of its open changes.
- At most 10 changes. The pushing one always stays. A merged or closed change prints that and is dropped.

What prints a line: build failed or green again, main build red or green again, a plugin gate (e.g. buildkite) failing or recovering, falling behind main, a merge conflict or its fix, new findings, findings cleared, an agent's verdict flipping, needs review / approved, ready to merge, merged, closed. The first fetch of a trail prints one summary line so you know it is being watched. Nothing prints when nothing changed.

`g` opens a list, one line per tracked trail with its merge state, and the trails this session ignores below it. `↑↓` select, `x` ignores the selected trail for this session (or tracks an ignored one again), `o` opens its page on entire.com, `r` refetches and `q` closes. `⏎` opens the trail's full card: its project trail, agents with their last runs, gates, merge state, open findings by severity, sessions and activity; there `⏎` opens the page, `x` ignores it and `Esc` goes back to the list.

Ignores are saved per session under `~/.claude/entire-tail/trailignore/`, so they survive a tail restart and follow the tail across a `/clear`. Ignoring a project trail drops all its changes. From a shell, or from Claude itself:

```sh
entire-tail trails tracked              # what this session's tail tracks
entire-tail trails ignore <url|label>   # e.g. k3s-config/10, P32, or the trail URL
entire-tail trails ignored
entire-tail trails unignore <url|label>
```

The session is `$CLAUDE_CODE_SESSION_ID` (set inside Claude Code), or `--session <id>`. The `/trail-ignore` skill wraps these, and each trail FYI ends with the exact `ignore` command, so Claude can drop a trail it isn't working on without being asked.

It polls through the `entire` CLI: every 10 seconds while an agent or gate is running, every 60 seconds otherwise, and right away when the session's HEAD moves. Tails on the same machine share fetched state, so several tails watching one trail cost about one set of calls. If `entire` is missing, logged out or offline, nothing prints; the `g` panel shows the error. Status lines survive `c`/`t`/`T`/`w`/`r` re-renders. `--no-trails` or `ENTIRE_TAIL_NO_TRAILS=1` turns it off.

A Claude tail also sends each change to the Claude session it follows, as a one-line FYI over Claude Code's cross-session messaging, so the agent can stop polling or sleeping on CI. A busy Claude reads it between tool calls, so nothing running is cut off; an idle one starts a new turn on it, which is what you want when it handed back saying it's waiting on CI. The first summary line is never sent, and several tails on one session send each FYI once. `--no-trail-fyi` or `ENTIRE_TAIL_NO_TRAIL_FYI=1` turns it off.

## Deploys: is this commit in prod?

```sh
entire-tail deploys                    # HEAD of the current repo
entire-tail deploys 5e6dca7 --repo ~/src/entirehq/entire-api
entire-tail deploys watch              # from inside Claude: tell this session as it lands
entire-tail deploys watching
entire-tail deploys unwatch <sha>      # or --all
entire-tail deploys wait               # foreground, until every region has it
```

```
entiredb 57f151f · fleet origin/main 5436996b3 (pinned in fleet; pods follow a few minutes later)
  entire-backup       staging 3/3  prod 0/7 (at c9cf38d)
  entire-ci-webhooks  staging 3/3  prod 0/7 (at c9cf38d)
  entire-core         staging 2/2  prod 6/7 (sa-east-1 at c9cf38d)
```

It reads the fleet repo's pins: each overlay, `apps/<app>/overlays/eks-<env>-<region>/kustomization.yaml` on fleet's `origin/main`, carries `fleet.entire.io/source-revision`, which the promote PR writes. A commit is in a region when it is an ancestor of that region's pin. Apps are found by their pins, not by name: any app pinned to a commit of this repo counts, so entiredb gives entire-core, entire-ci-webhooks and entire-backup. The exit code is 0 only when every region of every app has the commit.

"Pinned" means the promote PR merged. Pods pick it up a few minutes later. Everything is local git: fleet is `~/src/entirehq/fleet` (or `$ENTIRE_TAIL_FLEET`), read as last fetched (the `io.entire.repo-fetch` LaunchAgent fetches every 5 minutes). A pin the source clone doesn't have yet triggers one `git fetch` of that clone, and shows as "pin not fetched yet" if it still isn't there.

`deploys watch`, run by Claude, registers the commit on its session (`~/.claude/entire-tail/deploys/<session>.json`) and returns at once. The tail on that session re-checks whenever fleet's line in `~/.cache/repo-fetch/status.tsv` changes (and every 5 minutes regardless), and when a count moves it prints a teal band and sends the same text as an FYI:

```
⇡ entiredb c9cf38d deploys · entire-backup, entire-ci-webhooks, entire-core staging 3/3, prod 7/7 · pinned everywhere
```

### Nothing to deploy, and stuck deploys (entiredb)

entiredb deploys only the apps a main run's own commit touched (`dorny/paths-filter` over `.github/deploy-path-filters.yml`), and only one run waits in the queue. Two things follow, and both are shown when the repo has that file:

- **Nothing to deploy:** if nothing between an app's pin and your commit is in that app's paths, the app never needs a new pin for it. It counts as done, so a docs-only commit finishes at once.
- **Stuck:** if a run that would have deployed an app was replaced before it started, a later run that touched other paths won't pick it up. An app is called stuck when the change in its paths is 20 minutes old and another app of the repo is already pinned past it (a later run finished), or once it is an hour old regardless. If staging has it and prod doesn't after an hour, it says the promote didn't land.

```
  entire-ci-webhooks  staging 0/3 (at c9cf38d)  prod 0/7 (at c9cf38d) · stuck: 3a1b2c4 changed cmd/entire-ci-webhooks/main.go 42m ago and no deploy of entire-ci-webhooks has run since
```

Filters map to apps by their `cmd/<app>/**` entry. Other repos deploy every app on every build, so they keep the plain counts, plus a hint when an app is an hour behind other apps of the same repo that already have the commit. A watch sends an FYI when an app becomes stuck.

The watch ends when every region has the commit (or doesn't need it), or after 48 hours. It is off with the trail lines (`--no-trails`); the FYI is off with `--no-trail-fyi`.

## Subagents & pending questions (Claude)

When the agent you're tailing spawns **subagents** (the `Agent`/Task tool — often
several background agents at once), entire-tail surfaces them so the
orchestration isn't invisible:

- **Spawn markers** in the main stream — `⏺ ▸ agent: <task>  (<type>)` — appear
  in every tool style, so you always see what was launched.
- **`→` focus overlay** — press `→` to open a full-screen view of the subagent
  transcripts. `←`/`→` cycle between them (the header shows `focus 2/3 · <task> ·
  ✔ done 8m47s`), `↑↓`/PgUp/PgDn scroll, `r` reloads, `q`/Esc returns to the live
  tail. The focused subagent **live-follows** — new turns stream in while you
  watch. entire-tail finds the subagent files next to the main transcript
  (`…/<sessionId>/subagents/agent-*.jsonl`).

When the agent asks you an **AskUserQuestion**, entire-tail renders a prominent
card the instant it's asked — *before* you answer, since your answer is a
separate later event — and rings the terminal bell once so you notice even if
you've looked away:

```
╭─ ⁉ WAITING FOR YOUR ANSWER ────────────────────────────╮
│ Scope: What are we building this session?              │
│   1. Reconcile process, ledger first — Treat the led…  │
│   2. Reconcile process, ledger stays WIP — Design + …  │
╰────────────────────────────────────────────────────────╯
```

### Instant alert on permission requests (opt-in)

Claude Code blocks on permission requests *before* appending them to your
transcript, so a plain tail stays dark until you answer — you might miss that
the session is waiting. entire-tail can surface these instantly via **opt-in
hooks** that write a marker file the moment a prompt appears:

```sh
entire-tail install-hooks       # Install the hooks into ~/.claude/settings.json
entire-tail uninstall-hooks     # Remove them (reversible)
```

The hooks are **entirely optional** — install them only if you want the instant
alert. They edit `~/.claude/settings.json` (backed up automatically) and spawn a
single small bash script per event. Pass `--no-hook-install` to suppress the
one-time first-run offer. The alert surfaces the same question/permission cards
as the deferred JSONL — dedup prevents doubling once the real record arrives.

This feature is **Claude-only** and has no effect on Amp, Codex, or Antigravity.

### The API tap: see the question's *reasoning*, not just the question (opt-in)

The hooks above tell you a question is waiting, but not *why*. Claude Code
withholds the entire message an `AskUserQuestion` belongs to — **including the
text it wrote just before asking** — until you answer. So the card appears alone,
and the paragraph that explains it only shows up afterwards, below the card,
reading backwards.

The transcript can't fix this: while a question is pending, those bytes are
nowhere on disk. The tap gets them from the wire instead — a local reverse proxy
that agents launched from the tree are pointed at:

```sh
./install-tap.sh                # turn it on for good (KeepAlive LaunchAgent)
./disable-tap.sh                # turn it off again
```

`install-tap.sh` makes sure entire-tail is installed at a stable path first — a
LaunchAgent outlives the shell that wrote it, so pinning it to a git worktree or a
temp build gives you a daemon that quietly stops coming back. It then loads the
agent and **verifies something is listening** rather than telling you it probably
worked. `disable-tap.sh` unloads it, stops a hand-started daemon too, warns about
sessions that are already routed, and confirms the port is free.

Or drive it directly:

```sh
entire-tail tap start           # run it in the foreground (127.0.0.1:47391)
entire-tail tap status          # is it up? which sessions are generating?
entire-tail tap install         # write + load the KeepAlive LaunchAgent
entire-tail tap install --binary /usr/local/bin/entire-tail   # pin a specific one
entire-tail tap uninstall       # unload, remove, stop
entire-tail tap stop
```

With it running, a blocked question renders **preamble first, then the card**, at
the moment it's asked. When the transcript finally flushes the same text, it's
suppressed rather than repeated (matched on the provider's own message id, so the
match is exact).

It also gives the picker something no amount of file-mtime guessing can: the tap
knows *which* session has a request in flight, marked `◉` instead of `●`.

Deliberately conservative:

- **Opt-in and fail-open.** A session is routed only if the daemon answers a
  health check at launch. No daemon → agents launch exactly as they did before.
- **Only `POST /v1/messages` is inspected**; everything else is proxied
  untouched, and request headers are never logged or stored (they carry your auth
  token).
- **Ordinary turns still come from the transcript** — measured, it lands ~200ms
  after the wire, so there's nothing to win there and the tap stays out of it.
- **The cost:** a session launched through the tap depends on it. If the daemon
  dies mid-session, that session's API endpoint is gone until it's back — hence
  the KeepAlive agent (verified: kill the daemon and launchd returns it on the
  same port within seconds). `--no-tap` makes the tail ignore the tap entirely.

**The tap is never required.** With no daemon running, `entire-tail` behaves
exactly as it did before it existed: launched agents get no `ANTHROPIC_BASE_URL`,
the tail renders everything from the transcript, and a blocked question still
alerts via the opt-in hooks — you just don't see its preamble until you answer.
That fallback is asserted in `e2e_tap.sh` (stage 4) against a completely bare
`HOME`, not just assumed.

**If you route a session by hand, set `ENABLE_TOOL_SEARCH=true` too:**

```sh
ANTHROPIC_BASE_URL=http://127.0.0.1:47391 ENABLE_TOOL_SEARCH=true claude
```

A custom base URL makes Claude Code stop deferring MCP tool schemas (it can't
know a proxy forwards `tool_reference` blocks), so every schema ships inline —
with a big MCP fleet that alone can push you past the context limit and you'll
see **"Prompt is too long"** a turn or two in. The tap's own launcher sets both
vars for you; this only matters when you export `ANTHROPIC_BASE_URL` yourself.

Without the tap, entire-tail still fixes the *ordering*: when the withheld
preamble finally arrives, the question card is redrawn beneath it so the pane
reads in the order things actually happened.

### "I'm done" marker (Claude)

Most agent turns are the agent *continuing* — it says a sentence and fires more
tools. Only some turns actually hand control back. Claude records which is
which: every assistant record carries `message.stop_reason`, and it's `end_turn`
(not `tool_use`) exactly when the agent is finished and waiting on you.

entire-tail leads that closing message with a bright-green banner, so you can
tell "still working" from "your move" at a glance while scrolling:

```
─── ◀ AGENT ────────────────────────────── 2026-07-29 16:16:00
✔ DONE — over to you
Post this to #progress:
```

It's read straight from the transcript — no hooks, nothing to install. A
subagent's `end_turn` is ignored (that's the subagent finishing, not the agent),
and transcripts predating `stop_reason` simply render as before. Amp derives the
same marker from its idle state and final message id. Codex and Antigravity don't
report the signal.

### Background-task notes (Claude)

When the agent is watching something in the background — a `Monitor` on a CI
run, say — Claude Code feeds each update back into the transcript as a `user`
record, even though you never typed it. Rendered naively that's a full USER box
header over a task id, a temp output-file path, a pile of check statuses, and an
instruction addressed to the agent ("send a PushNotification if…"), all
attributed to you.

entire-tail recognises those records (`promptSource: "system"`) and renders one
dim line instead:

```
─── ◀ AGENT ────────────────────────────── 2026-08-21 15:45:28
✔ DONE — over to you
integration + test-db green — only lint left. Merge fires on the settle.
  ⧗ Monitor event: "CI on #3304 workload-rename — settle then I… · Entire Gates: fail, lint: pass, test: pass…
  ⧗ Monitor "CI on #3304 workload-rename — settle then I merge (authorized)" stream ended
```

Kept: the notification's own summary and the event body. Dropped: the task id,
the tool-use id, the output-file path, and the agent-directed instruction. When
the line has to be cut, the **title** gives way rather than the event — the
title repeats on every tick of the same Monitor, the checks are what changed.

## The session tree (default)

Can't remember which session that was? Just run `entire tail` — with no session
to tail, it opens an interactive tree of your sessions, grouped by **repo**:

```
  AGENT SESSIONS   ↑↓ move · → expand · ⏎ workspace↗ · i info · t tail · c Claude↗ · a Amp↗ · x Codex↗ · @ personal↗ · / filter · q

▾ entirehq/infra  (4)  20h ago
    ○ C   8babea4d  20h ago  Monitor Kubernetes Node Disk Usage
    ○ A   T-19e0f1  1d ago   Investigate ENT-977 telemetry regression
    ○ C @ 9de20fff  4d ago   Rewire the greenhouse thermostat
▸ entirehq/entiredb  (7)  27h ago
▸ @ dvydra/side-quest  (3)  2d ago

  4 repos · 16 sessions
```

### Where the sessions come from

The default combines Claude and Amp, with fixed-width `C` and `A` markers on
every row. Claude metadata is local; Amp inventory includes local, runner, and
orb threads. A warm Amp cache opens immediately and refreshes in the background.

1. **Claude**: every local session from a `~/.claude` crawl (nothing omitted),
   **grouped by repo** via each session's `cwd` git `origin` remote (for
   [`entire`](https://docs.entire.io)-enabled repos that's `entire://…/owner/repo`,
   so it lands on the same `owner/repo` the cloud uses; non-git dirs fall back to
   the folder path). No network — a few hundred milliseconds.
2. **Amp**: `amp threads list --json --include-archived`, covering local, runner,
   and orb threads. A warm cache opens immediately and refreshes in the
   background. Successful exports are cached for filtering, previews, and
   offline use.
3. **Entire (opt-in) — `--cloud`** enriches Claude rows with generated titles and
   appends sessions tracked on **other machines** (listed, not tailable here).
   The fetch takes a few seconds and is **cached ~10 min**, so ordinary runs
   afterward stay instant *and* keep the nicer titles.

`--local` is the pure `~/.claude` crawl plus cached Amp inventory and exports,
grouped by **folder**. It performs no Amp or Entire network calls.

```
▾ ~/src/entirehq/entiredb  (3)  3m ago  ● live
    ● 99044a91  3m ago   [main] Lightweight HubSpot product properties sync
    ○ 6e18caf2  18h ago  [main] User self deletion and erasure epic
```

Each session row shows its id (the session uuid), age, **token spend**
(compact — `300k`, `1.2m`; entire-tracked sessions only), and a one-line title;
the local view adds the git branch and live markers.

**Navigation:** arrow keys or `hjkl` move; `→` expands a group and `←`
collapses; `/` filters as you type (`Esc` clears) — matching name/title/id/branch
**and the session's recent transcript content** (the newest ~8KB of message
text), so you can find a session by what you talked about, not just what it's
called; `q`/`Esc` quits. The most recent group starts expanded. On a session:

- **`Enter`** → open the **iTerm workspace** for it (see below).
- **`i`** → the combined **info view**: an info card fixed at the top, a divider,
  then the session's recent transcript in a **scrollable** pane below (starts at
  the latest turns; works for cloud-only sessions too — reconstructed from git
  checkpoint refs). The card holds, in order:
  - an **on-device AI summary** (headline · 2-3 sentence summary · key points ·
    outcome), generated locally in ~1-2s via the `fm` Foundation Models CLI on
    macOS — no cloud, no keys, works offline (dropped when unavailable);
  - **entire's metadata** — repo, model, token spend, checkpoints, activity,
    **last-updated**, and the transcript **path**; Amp cards instead show the
    thread URL, mode, executor, working tree, and current state;
  - a **trails & prs** section listing the entire trails
    (`entire.io/gh/owner/repo/trails/id`) and GitHub PRs
    (`github.com/owner/repo/pull/n`) referenced in the transcript, each a
    clickable link (OSC 8 — ⌘-click in iTerm2), capped with a `+N more`.

  Metadata sits above the link list so path/last-updated stay visible even when
  the card is clipped on a short terminal. `↑↓`/PgUp/PgDn scroll the preview,
  `q`/`Esc` returns.
- **`t`** → just tail the session in the current pane.
- **`c`** → open a workspace for a **new** Claude session in the **highlighted
  folder's** directory (or `$PWD` if it has none) — a fresh agent (`claude` by
  default, see [`--claude-bin`](#which-agent-pane-a-launches---claude-bin)) +
  tail + shell. Pick a repo group, hit `c`, and it `cd`s there and starts fresh.
  Both panes **pin a shared session id**, so the tail latches onto exactly that
  session even with other Claude sessions live in the same repo. Under a wrapper
  that doesn't forward `--session-id` (happy included — see below) the pane
  instead uses `--wait-new` and waits for whatever session the agent creates.
- **`a`** → open a workspace for a **new Amp thread**. Pane A runs `amp`, pane B
  waits for the new thread in that directory, and pane C is a shell. `n` remains
  an undocumented alias for `c`.
- **`@`** → the Claude workspace, but for a new session on your **second Claude
  account** — see [Two Claude accounts](#two-claude-accounts-the-pink-) below.

The **current directory always appears** in the tree — even with no sessions yet
(shown as an empty folder row), so you can always land on "here" and hit `c` or
`a` to start one.

### Two Claude accounts (the pink `@`)

If you run a second Claude subscription alongside your main one, its sessions
live in a **different config dir** — `~/.claude-personal` — and, before this,
were invisible here: entire-tail only ever looked in `~/.claude`.

Both accounts are now scanned and **merged into the same tree**. Grouping is by
directory, not by account, so a repo you've worked in from both shows one group
holding both sets of sessions. Personal ones are marked with a **pink `@`**:

```
▾ dvydra/greenhouse  (3)  2h ago
    ● @ 892d905c  8m ago    [main] rewire the thermostat
    ○ @ 3dc641de  47m ago   [main] order the new sensors
    ○   b364d6d2  2d ago    [main] the work-account one
```

A group header gets the `@` when **every** session in it is personal, and a
dimmer `@` when it holds both — so a collapsed group never claims to be more
personal than it is. The marker also shows in `--list` (plain `@` when piped, so
it stays greppable) and the `i` card names the account.

**Filtering by account:** `/@` keeps only personal sessions. (It matches the `@`
you can see, not the word "personal" — otherwise filtering for `n` would drag in
every personal session.)

**Launching.** `⏎` on a personal session resumes it **as that account**:
entire-tail sets `CLAUDE_CONFIG_DIR` and pins the account's OAuth token for the
agent pane. `c` always starts a session on your main account (`n` remains an
undocumented alias); **`@`** starts one
on the personal account. The tail pane needs no account context — it watches both
config dirs, so it latches on either way.

The token is looked up from the **macOS Keychain by the launched shell**, in a
command substitution — it never passes through entire-tail's memory, never lands
in `argv` (where any process could read it via `ps`), and is never logged. If
it's missing, entire-tail prints a one-line warning and launches anyway (the
agent will just show its login screen).

None of this activates unless `~/.claude-personal/projects` exists: with one
account, entire-tail scans exactly the one root it always did.

**Setting the second account up** is out of scope for entire-tail — the short
version is `claude setup-token` with the personal account, store the token in the
Keychain under `claude-personal-token`, and point `CLAUDE_CONFIG_DIR` at
`~/.claude-personal`. (On macOS subscription logins live in the shared Keychain,
so two accounts using `/login` flip each other; a long-lived token is what keeps
them apart.)

**Recency at a glance** — rows are colored on a four-step scale by last activity:

| color        | meaning                                             |
|--------------|-----------------------------------------------------|
| bright green | **live now** — active in the last ~2 min (or, in `--local`, a running `claude` process) |
| muted green  | **recently active** — last 15 min                   |
| white        | **recent** — today                                  |
| grey         | **older**                                           |

**Scope.** The tree covers the last **`--days`** days (default **7**); widen with
`--days 30`, or `--days all` for everything. The `--local` crawl stays fast on
huge histories via a cheap directory-mtime gate that skips cold folders without
opening their session files; the `entire`-sourced view gets a bounded set from
the cloud and reads no session files for the listing at all.

**Skipping the picker.** `--no-pick` (or a non-interactive/piped run) goes
straight to auto-discovering `$PWD`'s most recent session and tailing it in
place. An explicit `SESSION_FILE` argument tails that file directly. Set a
default via `ENTIRE_TAIL_PICK=always|never`.

`-L`/`--list` prints the same tree as a **static, greppable `ls`-style dump** and
exits — handy for `grep`/`fzf` or just a full inventory. It's uncapped by default
(narrow it with `--days`) and only colorizes when writing to a terminal:

```sh
entire tail --list | grep -i erasure     # find that session about account erasure
entire tail --list --days 1              # what did I work on today?
```

### `--live` — only what's running right now

`--live` combines Claude's exact running-session registry with Amp activity.
Local Amp processes are matched to the `T-…` log they hold open; runner and orb
activity comes from `amp top --stream-jsonl`. If that stream reconnects, the
last remote set stays visible while local process matches continue working.
Every session gets an expanded block, and the view refreshes every second:

```
▸ ◉ claude-tail-b3         busy · pid 86544 · v2.1.273
    21c1a476-e137-4951-8a9a-1bb471096870  interactive · cli
    ~/src/dvydra/claude-tail  ⑂ live-view  ⎇ worktree-live-view
    up 40m 29s · busy 9m 18s · /tmp/cc-socks/86544.sock
    │ Now the dispatch in run(). [..]
    │ Three fixes from the eyeball: the worktree line repeats the cwd…
    │ Name collision with tree.go's tailWindow. Renaming mine. [......]

  ○ entiredb-16            idle · pid 41763 · v2.1.273
    eab90abf-1b59-4244-ac0d-9803fc257e94  interactive · cli
    ~/src/entirehq/entiredb  ⎇ main
    up 16h 38m · idle 2m 02s · /tmp/cc-socks/41763.sock
    │ Order: connect route (2d), status intake + projection (3–4d)…
```

Busy sessions sort first, then by most recent status change. A worktree names
its checkout once (`~/src/repo  ⑂ live-view`) rather than repeating the path.
The transcript tail drops blank lines and turn seams first, so six rows are six
rows of what the agent actually said.

| key | |
|---|---|
| `↑` `↓` | move between sessions |
| `⏎` `t` | tail it in place |
| `j` | show the raw registry json for every block |
| `+` `-` | more / fewer transcript lines |
| `r` | refresh now |
| `q` `Esc` | quit |

Piped, it prints one line per live session and exits:

```sh
entire tail --live                       # the interactive view
entire tail --live | grep busy           # what's actually generating right now
```

For Claude, a session only registers once it has taken its **first
turn** — that's when Claude mints the id, and also when the transcript first
appears, so "absent" and "nothing to tail" mean the same thing. And the registry
arrived in **claude 2.1.273**; on anything older `--live` says so rather than
showing an empty list.

**Tailing** prefers the session's local `~/.claude` jsonl. If it's not there — a
**cloud-only** session pruned locally or created on another machine — entire-tail
**reconstructs the transcript from the repo's local git checkpoint refs**
(`refs/entire/checkpoints/**`, where entire stores each session's transcript) as
long as that repo is checked out here, and tails that. Only if the repo isn't
cloned locally does it report the session can't be opened. Amp (`A`), Codex (`X`),
and Antigravity (`Y`) sessions all appear in the tree beside Claude (`C`) and can
be tailed in place (`t`), resumed into a workspace (`Enter`), or launched fresh
(`c`/`a`/`x`/`y`).

## The iTerm2 workspace (macOS)

Pressing **`Enter`** on a session (on macOS + iTerm2) turns the **current**
window into a 3-pane workspace for it, via AppleScript — no extra deps,
`osascript` ships with the OS. The pane you launched from becomes the agent,
resuming the picked session, with a live tail and a shell beside it — all `cd`'d
to that **session's** folder (wherever it was, not necessarily `$PWD`):

```
┌──────────┬──────────┐
│ claude   │          │   A = claude --resume <picked id>  (the pane you were in)
│ --resume │ entire-  │   B = entire-tail, following that session
├──────────┤ tail     │   C = a plain shell
│ shell    │          │
└──────────┴──────────┘
```

(Nothing is typed into any pane. B and C are started with their commands, and
`entire-tail` turns into the agent in the current pane, so that pane becomes A.
When the agent exits you're back at your shell. The resume command isn't in
your shell history; press `?` in any tail to see it under `session`, and `c` there to copy it.)

### Pane link: select one side, the other window follows (opt-in)

The workspace above puts an agent and its tail in one tab, so both are always on
screen. A layout it does *not* produce is the one that appears once you have a
few sessions going: Claude and Amp sessions as tabs of one window, their tails
as tabs of another. Click an agent tab there and the other window still shows whichever
tail you looked at last, so the pair has to be re-aligned by hand every time.

With the pane link on, selecting either side switches the **other window** to the
tab holding its partner — in both directions, and never the window you are
working in:

```
window A (agents)          window B (tails)
┌───┬───┬───┐              ┌───┬───┬───┐
│ 1 │[2]│ 3 │   click ──▶  │ 1 │[2]│ 3 │   B switches to the tail of A's tab 2
└───┴───┴───┘              └───┴───┴───┘   focus stays in A
```

It never takes focus. Selecting a tab in a window that is not the current one
leaves `current window` and `current session` untouched (measured, iTerm2
3.6.11), which is what makes it safe to do automatically — there is no way for
the two windows to bounce focus off each other. Nothing here activates an app,
raises a window, or moves the keyboard anywhere.

Pairs are discovered live, so this works for windows you laid out by hand:

- every running entire-tail publishes the session it is following **right now**
  to `~/.claude/entire-tail/link/panes/<iterm-session-id>.json`, rewritten on a
  worktree fork, a `/clear` or a relocation (a tail's current target is not in
  its argv — after a fork its argv names an ancestor);
- the watcher resolves running Claude and Amp agents to their sessions itself, every few
  seconds, with the same `pgrep`/`lsof` join the tree uses. Nothing registers
  the agent, so restarting it in a different tab re-pairs on its own.

Two panes of the same **window** are never linked — you cannot show both at
once, and switching would drag you off the tab you just chose. That is what
makes it a no-op in the 3-pane workspace.

Setup is a one-time offer the first time a tail sees a real pair across two
windows, or run it directly:

```sh
entire-tail link install      # build the watcher venv, start it
entire-tail link status       # watching? how many tails and agents are placed?
entire-tail link stop         # stop the watcher (a tail restarts it)
entire-tail link uninstall    # remove the venv, turn it off
```

The watcher is a ~15-line Python script (embedded in the binary) using iTerm2's
`FocusMonitor` — the only event-driven way to learn that a neighbouring pane was
clicked, since `it2api monitor-focus` awaits exactly one update and exits.
Everything else stays in Go. `link install` builds it a private venv under
`~/.claude/entire-tail/link/venv` rather than touching your Python, preferring a
stable interpreter over a `mise`/`pyenv` one (a version-managed path disappears
when you upgrade, taking a running daemon's interpreter with it). iTerm asks once
to allow the script to connect; click **Allow**.

The daemon starts on demand from the first tail and exits a minute after the last
one closes, so there is no launchd agent and nothing runs on a machine that has
stopped using it. Everything is gated on your yes: declined or unanswered, no
pane file is written and no watcher is spawned. `--no-pane-link` suppresses it
for one run, and the `?` panel has a **pane link** row.

Failures are all quiet, and one is deliberate: if you click **Deny** on iTerm's
prompt, the watcher stops instead of respawning — a retry loop would re-prompt
you forever.

### Which agent pane A launches (`--claude-bin`)

Pane A runs plain **`claude`** by default. Any claude-compatible wrapper works
instead (a shim script, an absolute path, [`happy`](https://github.com/slopus/happy)
for mobile control) — a wrapper spawns the real Claude binary and its sessions
land in the same `~/.claude/projects/…` transcripts, so the tail in pane B reads
exactly the same thing either way.

```sh
entire-tail --claude-bin happy           # Claude Code with mobile control
export ENTIRE_TAIL_CLAUDE_BIN=happy      # ...as your default
```

If the named binary isn't on `PATH`, entire-tail falls back to `claude` —
silently for the built-in default, with a one-line warning when you asked for
something specific, so a typo isn't swallowed. The same preference picks the
agent that `entire-tail handover` launches.

**Why plain `claude` is the default.** happy held the job for one release and
lost it: `n` (a *fresh* session) came back already at its context limit —
"Context limit reached · /compact or /clear to continue" on the first turn —
because it resumes rather than starting clean. Which is the pinning problem
below, with teeth.

**How the id pinning differs per launcher.** `⏎` (resume) passes `--resume <id>`,
which wrappers generally forward — the session keeps appending to the same
`<id>.jsonl`, so the tail pins it exactly. `n` (fresh) passes `--session-id <id>`,
which plain `claude` honors, so both panes agree on one id up front. happy
**extracts that flag and doesn't forward it** (in the hook mode it runs
interactive sessions under, it only forwards `--resume`), so Claude mints its own
id. entire-tail therefore omits the id for any launcher that isn't plain `claude`
and has the tail pane use `--wait-new` instead — slightly racier, but it actually
finds the session.

The workspace only fires when the current window is a **single pane**. If the
window already has splits, `Enter` just **tails the session in the current pane**
— no scripting, no new window — so your existing layout is never touched.

Off iTerm (or non-macOS), `Enter` likewise falls back to tailing in place, same
as `t`. `-w`/`--workspace` just forces the picker (it's already the default).
tmux / other terminals are a possible follow-up.

### Restore after a reboot

After a reboot iTerm brings back every tab, but nothing runs in them. To get the workspaces back:

```sh
entire-tail restore
```

It reopens every tab that was open before the reboot, each in a new window: Claude tabs resume their session with a tail beside it, Amp tabs continue their thread, and plain shell tabs open in their old folder. It prints one line per tab, then asks `close the restored windows? y/N`. Only windows where every pane is an idle shell are closed.

This works because every running tail saves the iTerm layout every 30 seconds to `~/.claude/entire-tail/layout/<boot>/snapshot.json`. Restore reads the snapshot from the previous boot, so only layouts saved after this feature shipped can be restored, and only if a tail was running.

After a reboot the tree's footer shows `⟲ N tabs from before the reboot · R to restore`, and `R` runs the same restore.

| Flag | Effect |
| --- | --- |
| `--dry-run` | print the plan, open nothing |
| `--pick` | choose one saved window by number |
| `--force` | restore again after a restore already ran |
| `--dismiss` | mark the snapshot restored without opening anything |

## Search

Can't find the session where you said *"fire socks"*? `--search` (or `-S`) finds
sessions by their **content**, not just titles, and ranks them by relevance:

```sh
entire tail fire socks                   # bare words = search — no flag needed
entire tail --search "fire socks"        # explicit flag, identical
entire tail --list fire socks            # static ranked dump
entire tail fire socks --local           # local transcripts only, no network
```

Any bare arguments are treated as a search query (a single argument that's an
existing file still tails that file). So `entire tail fire socks` just works.

```
🔎 "fire socks" — 11 result(s), best match first
  b7dd3e4a  just now  [dvydra/claude-tail]  …we mentioned "fire socks" but i can't fin…
  8e6bd2c4  72d ago   [browser-extension]   This is a chrome extension for the entire.io…
  edec5f4a  46d ago   [infra]               we have set up a new datadog account…
```

It searches three sources and merges them by agent and session id:

- **Local transcripts** via [ripgrep](https://github.com/BurntSushi/ripgrep)
  (a literal, case-insensitive scan of `~/.claude`) — the exact phrase you typed.
- **`entire` checkpoint search** — hybrid semantic + keyword across all your
  repos, so it also surfaces sessions that *mean* the same thing without the
  exact words (skipped with `--local`, or when offline).
- **Amp thread search** via `amp threads search --json`. `--local` instead
  searches cached Amp titles and exported message text without a network call.

**Ranking**: an exact local phrase match weighs heaviest (you typed those words),
`entire`'s semantic score adds on top, and matching both sources ranks highest;
recency breaks ties. Each row shows the **matching snippet** so you can see why
it hit. `Enter`/`t` resume or tail the result like any tree row. Results are
uncapped; use a narrower query when a common term returns too much.

## Threads (`entire-tail threads`)

A thread is one piece of work that outlives any single agent session. Each lives in its own folder under `$ENTIRE_TAIL_HANDOVER_VAULT/Entire/Threads/<slug>/`, with a `thread.md` (what it is, where it got to, what's in the way) and an optional `knowledge.md`. Closed threads move to `_closed/`.

`entire-tail threads` on a terminal opens a triage view: open threads first, parked ones below. Each row says whether the thread is waiting on someone, whether it needs you, and whether its claims still hold (worktree gone, branch moved, trail state changed, a session already running). Checks run in the background, so the list shows at once and the notes fill in as they arrive.

| Key | Does |
| --- | --- |
| `⏎` | open the thread as a fresh Claude session primed to read its files and reassess where it stands, in a new 3-pane tab of the current window, which it switches to. The triage screen keeps running in its own tab. It never resumes an old session |
| `r` | reopen the thread's newest session: Claude resumes it, Amp continues it, in a new 3-pane tab the same way |
| `O` | open every open thread in the (filtered) list, each as a fresh Claude session in a new tab of the current window, asked to reassess the thread and report before changing anything. Asks `y` first; skips threads with a session already running |
| `P` | sweep the parked threads in the (filtered) list: one fresh Claude session in a new tab checks each against what it waits on (trails, Linear, Slack, Plain, git). It unparks a thread when something changed and the next action is yours, marks it **pending closure** when the work looks finished, and leaves the rest alone, then prints a table of verdicts. It only reads from those sources. Skips someday, pending closure, and threads with a session running. Asks `y` first |
| `p` | park: pick a reason, optionally type a note (see below) |
| `u` | unpark |
| `x` | close |
| `d` / `k` | details / knowledge |
| `/` | filter |
| `q` | quit |

`p` opens a picker with six reasons: **not today** (the default, so `p ⏎` parks it), waiting on review, waiting on customer, waiting on someone, someday, and pending closure (what `P` sets on a thread whose work looks done; close it with `x`). `↑↓` picks one, and typing adds a note to it. A "not today" park wakes the thread the next working day: it is back on the open list the first time `threads` or `threads list` runs on or after that date. The others stay parked until you unpark them. From the CLI: `entire-tail threads park <slug> --kind not-today|review|customer|someone|someday|pending-close [note...]`; without `--kind` the reason is free text and required, as before.

Piped, it prints the list as JSON. The agent-facing subcommands (`new`, `lookup`, `register`, `park`, `begin`, `commit`, and so on) run `entire-tail threads <subcommand>`.

## Handover docs

`entire-tail handover` turns a day's work into per-project handover notes in your
Obsidian vault — so tomorrow (or a teammate) can pick up any thread without
re-reading the transcripts.

```sh
entire-tail handover
```

It enumerates every Claude session and Amp thread with activity **today** and
opens a grouping picker:

```
[x] 656c39a3  entirehq/entiredb        184k  COR-562 CRDB cutover dry-run
[2] a1b2c3d4  entirehq/entiredb         42k  flaky CI on aurora monitors
[2] e5f6a7b8  entirehq/entiredb         31k  more CI: queue-wait alert
[ ] 9f62efce  entirehq/entiredb          8k  scratch / throwaway
```

- **`1`–`9`** tag a session into a group — sessions sharing a digit become **one**
  doc (e.g. tag all your CI sessions `2`).
- **`x`** (default) keeps a session on its own doc; **`-`** skips it; **⏎** writes;
  **`q`** aborts.

On confirm it launches Claude by default, or Amp with `--agent amp`, to process
the same manifest. For each group, the agent reads the transcripts and
**live-fetches current state** — Linear issues
(MCP), GitHub PRs (`gh`), Entire Trails (`entire trail show`) — and writes one
Markdown doc per group to `Entire/Handover/YYYY-MM-DD/` in the vault. Each doc carries a
summary and where you left it, the session ids (with `claude --resume` or
`amp threads continue`), and the associated Entire sessions / Trails / PRs /
Linear issues with their **current**
state, any ADRs or artifacts created, and — where states disagree (PR merged but
issue still open, Trail open but PR closed, …) — **recommended reconciliations**.

The writing is done by the **`handover-sessions` skill** (installed under
`~/.claude/skills/`; a reference copy lives in `docs/`), so you can tune the
prompt without rebuilding the binary. Set `ENTIRE_TAIL_HANDOVER_VAULT` to point at
a different vault root (default: the iCloud Obsidian Documents folder).

## Tool calls

By default, each tool call collapses to a **single colored dot**, and the streak
**rides the end of the agent's turn** as a bracketed group — a flurry of reads,
greps, and edits shows up appended to the last line of what the agent just said,
growing `[.]` → `[.....]`:

```
Reading the files, then I'll bump the version. [.....]
  ⋯ 14:03:11
Done — version is now 0.7.1.
```

rather than on a line of its own below it (which wasted a whole row for one or two
dots). The color encodes the kind: blue=read, green=edit, yellow=bash/exec,
magenta=grep, cyan=web, lavender=task, orange=mcp. A legend prints to stderr
at startup as a key. Tool results are dropped — each one is 1:1 with the
preceding tool call, so rendering both would just double-count every action.

Color mapping is agent-agnostic. Codex's `exec_command` and Antigravity's
shell tools get the same yellow as Claude's `Bash`; `apply_patch` gets the
same green as `Edit`/`Write`; etc.

Tool rendering is a **tristate** — set it with `--tool-style` (default `dots`)
or cycle it live with the `t` key (full → dots → hidden):

- `dots` — the colored-dot streak described above.
- `full` — Claude-Code-style tool rendering: a `⏺ Label(arg)` line per call
  (`⏺ Update(main.go)`, `⏺ Bash(go test ./...)`, `⏺ Read(render.go)`) and, under
  a `⎿`, the result — a **line-numbered red/green diff** for edits (from the
  session's `structuredPatch`), the command's **full** output, or a short
  summary (`Read 1304 lines`). Full means full: command output is never
  truncated. (aliases: `lines`; `--no-compact-tools`.)
- `hidden` — drop tool events entirely; just user + assistant text. Useful
  when re-reading a long session as prose. (alias: `none`.)

The rich diff/output detail comes from Claude's `toolUseResult`, Amp's exported
tool runs, and Antigravity's tool-output steps. Codex shows the `⏺ Label(arg)` line without the diff. Tip:
cycle to `full` with `t` and press `r` to re-render the
whole transcript as diffs. (Tool calls batched into one assistant turn render as
a group of `⏺` lines followed by their `⎿` results, rather than strictly
interleaved.)

Override the default via `ENTIRE_TAIL_TOOL_STYLE=full|dots|hidden`.

## Collapsing long pastes

When you paste a big blob into the agent — command output, a stack trace, a
log dump — that single user turn can dwarf the rest of the conversation in the
tail. By default, any **user** message longer than **5 lines** is collapsed to
its first 5 lines followed by a marker:

```
… 29 more lines — press c to expand
```

(Piped output says `re-run with --no-collapse to expand` instead — there's no
keyboard on the other end of a pipe.)

- `--collapse N` — change the threshold to N lines (default 5).
- `--no-collapse` — never collapse; show every user message in full.
- `ENTIRE_TAIL_COLLAPSE=N` (or `off`) — env equivalent.

Only user turns collapse — assistant replies and tool calls are never
truncated. The line count is the raw number of lines you pasted, so it matches
what you typed regardless of terminal width (a single very long line that
soft-wraps still counts as one line). If a paste is cut off mid-code-fence, the
preview gets a synthetic closing ``` ``` ``` so the rest of the transcript
still renders cleanly.

This is a **render-time** collapse, not an interactive fold: the tail appends
to the terminal scrollback rather than running an alt-screen TUI. Pressing `c`
while following flips the setting and reprints the whole transcript with it
applied — already-printed lines stay where they are, the new copy is appended
below them. That matters most here: what expanding reveals is by definition text
that was hidden, and the big paste is usually the message that opened the
session, hundreds of lines up.

## Themes

Bundled dark IDE themes (run `entire tail --list-themes` to see them with
descriptions):

- `tokyo-night` (default) — Folke's modern blue/purple palette
- `dracula` — pink keywords, comment-blue dim text
- `nord` — frosted blues and arctic neutrals
- `catppuccin-mocha` — mauve and pastels on dark slate
- `one-dark` — Atom's classic editor palette
- `claude` — the original style (cyan/magenta box headers, gray dim)
- `synthwave` — garish-but-legible neon: hot magenta / electric cyan / lime /
  electric-yellow on deep purple-black

Every theme color-codes structure: each heading level (`#`…`######`) renders in
a distinct palette color, with bold, emphasis, and block quotes tinted too — so
a transcript's shape reads at a glance. Full truecolor depth (the in-process
renderer no longer downsamples to 256 colors).

Each theme is a pair under `themes/`, embedded into the binary at build time:

- `themes/<name>.json` — glamour style (text + chroma syntax highlighting)
- `themes/<name>.sh` — the truecolor ANSI codes for the box headers,
  timestamps, and tool-use one-liners. The binary parses the `THEME_*_ANSI`
  values directly (it doesn't shell out to bash). The first comment line is
  the description shown by `--list-themes`.

To add your own: copy a pair, rename, swap colors, and rebuild — anything
that lands in `themes/<name>.json` + `themes/<name>.sh` is picked up
automatically.

**Full truecolor.** Rendering happens in-process, so each theme's exact hex
colors come through at full 24-bit depth — code-block syntax highlighting,
box headers, and timestamps all in the precise theme palette. (The old bash
version piped through `glow`, which downsampled bodies to 256 colors; that
limitation is gone.)

### Theme Gallery

Original output inside the agent TUI.

![](doc/images/Pasted%20image%2020260518150130.png)
`entire tail --theme=catppuccin-mocha`

![](doc/images/Pasted%20image%2020260518150205.png)
`entire tail --theme=original`

![](doc/images/Pasted%20image%2020260518150227.png)
`entire tail --theme=dracula`

![](doc/images/Pasted%20image%2020260518150250.png)
`entire tail --theme=nord`

![](doc/images/Pasted%20image%2020260518150307.png)
`entire tail --theme=tokyo-night`


## Files

- `*.go` — the source (single `package main`; see Architecture below)
- `themes/<name>.{json,sh}` — bundled themes, embedded at build (see Themes)
- `install.sh` — builds the binary, symlinks it into `~/.local/bin`, and
  registers the entire plugin
- `install-tap.sh` / `disable-tap.sh` — turn the optional API tap on (KeepAlive
  LaunchAgent) and off again; see [the tap](#the-api-tap-see-the-questions-reasoning-not-just-the-question-opt-in)
- `e2e_tap.sh` — manual end-to-end check of the tap render path and the
  no-daemon fallback (`sh e2e_tap.sh`)
- `entire-tail.bash` — the original bash implementation, kept as a reference
  oracle for the equivalence test (`RUN_ORACLE=1 go test`)
- `testdata/` — synthetic session fixtures + golden render output

## Architecture

A single Go package with per-agent **adapters**. Each adapter is a `normalize`
function (`adapter_claude.go`, `adapter_amp.go`, `adapter_codex.go`, `adapter_agy.go`) that lowers
each jsonl event to a canonical `Record`:

```go
type Record struct {
    Kind    Kind   // USER | CLAUDE | TOOLUSE | TOOLRESULT
    Ts      string // "YYYY-MM-DD HH:MM:SS"  (USER/CLAUDE)
    Body    string // markdown               (USER/CLAUDE)
    Name    string // tool name              (TOOLUSE)
    Summary string // one-line input preview (TOOLUSE)
    N       int    // count                  (TOOLRESULT)
}
```

Everything downstream, including turn headers, glamour rendering, and tool-dot
coloring, consumes only `Record`. A complete agent source also owns inventory,
stable identity, transcript snapshots or files, search, live activity, resume
and fresh-launch commands, cache/offline behavior, and capability flags. Amp's
CLI/cache boundary is in `amp.go`; the combined tree model is in `tree.go`.

Which Claude *account* a session belongs to is a separate axis, owned by
`profile.go`: an ordered list of config dirs (`~/.claude`, plus
`~/.claude-personal` when it exists) that discovery, the tree, search and
auto-adopt all iterate instead of assuming one root — plus the pink `@` and the
env prefix that launches a session back under its own account.

The rendering state machine (`render.go`) is one path shared by backfill and
live: it tracks the previous participant (so consecutive same-participant turns
collapse to a dim `⋯ ts` marker) and the open-line/dot-streak state (a body
defers its trailing newline so a dots-mode streak rides the end of the turn as a
bracketed `[.....]` group), and renders each body through an in-process glamour
renderer.

## Notes

- **One in-process render path.** Both backfill (the whole session by default)
  and live events render each markdown body through the same in-process glamour
  renderer. The bash version needed two separate paths — a batched
  `glow`-subprocess + `awk` pipeline for backfill and a per-event loop for live
  — purely because spawning `glow` per event was slow. In-process rendering is
  fast enough that backfill stays `all` by default with no batching tricks.
- Each turn header gets a dimmed local-time timestamp from the jsonl event
  (`─── ▶ USER ──── 2026-05-18 14:02:33`), stripping the millisecond fraction
  before parsing the ISO-8601 instant.
- Tool uses are dimmed and truncated to ~140 chars (just a marker that a tool
  ran; the args aren't usually what you want to re-read).
- Reasoning / "thinking" blocks (Claude `thinking`, Amp `thinking`, Codex
  `reasoning` summaries, Antigravity `thinking` field on `PLANNER_RESPONSE`)
  render dimmed by default and toggle live with `h` ("hmm"), `--thinking` /
  `--no-thinking`, `ENTIRE_TAIL_THINKING`, or the `?` settings panel.
- `tool_result` blocks are summarized as `↩ tool_result (×N)` in `lines`
  mode and dropped in `dots` mode (1:1 with the preceding tool_use).
- Prose is **not wrapped by default**: each paragraph goes out as one long
  logical line your terminal soft-wraps, which splits words at the column edge,
  but the terminal rejoins its own soft wraps on copy, so a mouse drag-select
  gives you unbroken paragraphs.
- `--wrap` (or **`w`** live, or the `?` panel, for this run only) wraps prose
  to your terminal width (one column short of it), so lines
  break between words — and only between words: a token too long for the line
  (a URL, a `--flag=value`) goes out whole and is soft-wrapped by the terminal,
  so it still pastes as one piece. Wrapped list items and block quotes indent
  their continuations under themselves; tables and rules are left alone.
  Resizing re-wraps: the transcript is re-rendered once the drag settles, and
  only when the width actually changed. Piped output is never wrapped.
- There's no way to have both at once: any break entire-tail emits is
  a real newline your clipboard will keep. So with wrap on, the copy workflow is
  **press `w`, drag out the paragraph, press `w` again** — or skip it entirely, since `y` and
  `m` convert from the raw markdown rather than the screen and are unaffected by
  either setting.

## Live following

- **Claude / Codex** append to their jsonl, so the follower resumes from the
  byte offset where backfill ended and emits each new line.
- **Antigravity** rewrites the whole transcript on every step (atomic rename or
  truncate-in-place), so the follower re-reads the file on each change and
  dedups by `step_index` (seeded from the backfill snapshot).

### Following a Claude session across a fork

Claude Code mints a **new** `<id>.jsonl` (same project dir) when it re-enters a
worktree or when you `/clear` — the old file just stops. A plain tail would
freeze there. entire-tail instead keeps a *lineage* of the session ids it owns
and, once the current file falls quiet, adopts the successor — matching an
explicit pointer, never "newest file", so a concurrent unrelated Claude in the
same repo is never picked up. A **worktree** fork says so on disk: the new
file's `worktreeSession.sessionId` names the session it came from. A **`/clear`
in a plain checkout says nothing at all** — neither file references the other —
so the successor is read from Claude Code's running-session registry instead,
where the same pid's entry is rewritten in place to name the new session id. At
the flip it prints a two-line boundary naming both ends so you can find either
file on disk:

```
⟳ continued in <new-id>        ← tail of the old session
⟳ …continuing from <old-id>    ← head of the new session
```

That boundary lives only in the live window. Pass **`--mark-continuation`**
(off by default — entire-tail is otherwise strictly read-only on transcripts) to
*also* leave the forward pointer on disk: it appends one Claude-Code-native
`system`/`informational` record to the now-stopped file, so reopening that
session in Claude Code (`claude --resume <old-id>`) shows
`entire-tail · session continued in <new-id>`. It's the kind of record Claude
Code renders in the transcript but never feeds back to the model, so it's a
breadcrumb for you, not an instruction to Claude. Only the stopped file is
touched (the child is live and already records its own backward pointer), the
write is idempotent, and any failure is a silent no-op. Enable it persistently
with `ENTIRE_TAIL_MARK_CONTINUATION=1`.

## Tested against golden files

`go test` runs a golden-file suite (`testdata/*.golden`) over synthetic fixtures
— that's the rendering contract. The port *started* byte-identical to the
original bash implementation, but has since deliberately diverged (see the
improvements below), so the bash oracle (`entire-tail.bash`,
`RUN_ORACLE=1 go test`) is retired as a live parity gate and kept only for manual
A/B inspection.

Deliberate improvements over the bash version:

- **Full truecolor** bodies (the bash `glow` pipe capped them at 256 colors).
- **Dots ride the agent turn** — a `dots`-mode tool streak attaches to the end of
  the agent's last line as a bracketed `[.....]` group instead of a standalone row.
- **Claude questions / subagent spawns** render as a bordered card / a
  `⏺ ▸ agent:` marker instead of the bash oracle's raw markdown.
- **`--tool-style lines`** shows tool-input previews literally; the bash version
  piped them through markdown, which silently ate `*`, `\`, and trailing spaces.

## Caveats / known weirdness

- Chroma (glamour's code-block syntax highlighter) is strict about hex colors —
  all 6-char hex values in each theme JSON are prefixed with `#`. If you fork
  a theme, keep that prefix.
- The binary reads the session file from disk — there's a tiny delay between
  the agent emitting an event and the line appearing here (usually <100ms,
  whatever the OS flushes the append at).
- If the agent is mid-stream on a long assistant message, the partial text
  won't show up until the message completes and gets written as a final
  event. This is a session-log limitation.
- Antigravity tool calls live inside `PLANNER_RESPONSE.tool_calls[]` rather
  than as separate step records — the adapter emits one TOOLUSE per item
  in that array. The matching tool *outputs* arrive as separate events
  named after the tool (`RUN_COMMAND`, `VIEW_FILE`, `LIST_DIRECTORY`,
  `GREP_SEARCH`, `WRITE_TO_FILE`, …) and lower to TOOLRESULT n=1. Unknown
  step types are silently skipped.
