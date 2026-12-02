# CLAUDE.md — entire-tail

## What this is

`entire-tail` is a **live pretty-viewer for AI coding-agent sessions**: Claude
Code, Amp, Codex CLI, and Antigravity (agy). Agents render their TUIs straight into
the terminal with cursor moves (no alt-screen), so scrollback is a mess of
partial repaints and there's no `/transcript`. File-backed agents append JSONL;
Amp exposes server-backed local, runner, and orb threads through its CLI.
entire-tail follows either source and renders each turn: markdown bodies through
in-process [glamour](https://github.com/charmbracelet/glamour), tool calls as
colored dots or Claude-style `⏺/⎿` lines. Run it in a second pane next to the
agent.

It ships as an [`entire`](https://docs.entire.io) plugin (`entire tail`) and
also runs standalone (`entire-tail`).

**This is a Go rewrite of an original bash script** (`entire-tail.bash`, kept as
a reference oracle). The Go port started **byte-identical** (ANSI-stripped) to the
bash output for Claude/Codex/agy in `dots` and `none` modes; it has since
deliberately diverged (dots ride the agent turn; Claude questions/subagent spawns
render as cards/markers — see below), so the **committed goldens are the parity
contract now**, not the bash oracle (`RUN_ORACLE`/`TestEquivalenceVsBash` is
retired to skips). The rewrite fixed two things bash couldn't: full truecolor
bodies (bash piped `glow`, capped at 256 colors) and a multi-second autodetect
latency (per-file codex rollout scans). See the `CT-2` plan in agent-planner for
the full investigation/decision.

## Build / test / install

```sh
go build -o entire-tail .        # build
go test ./...                    # unit + golden-file suite (no external deps)
bun test amp-plugin              # Amp plugin tests
RUN_ORACLE=1 go test ./...       # ALSO diff Go output vs entire-tail.bash (needs bash/jq/glow)
go vet ./... && go test -race ./...   # what CI/the review gate expects
./install.sh                     # build + symlink ~/.local/bin + register entire plugin
```

Versions are `1.YYYYMMDD.N`: the local date of HEAD's commit and the count of commits on HEAD that day, plus `-dirty` for uncommitted tracked changes. `version.sh` works it out and `install.sh` passes it in with `-ldflags "-X main.version=..."`. A plain `go build` reports `1.0.0-dev`. There is no version const to bump.

`install.sh` signs the binary with an Apple Development certificate (found by team, `ENTIRE_TAIL_SIGN_TEAM`, default ZPXQN3927Y) under the fixed identifier `io.entire.entire-tail`. Go's own ad-hoc signature (`a.out`) pins macOS privacy grants to one build, and the `serve` LaunchAgent needs iCloud Drive (the threads vault lives in Obsidian's iCloud folder): ad-hoc, every reinstall lost that grant and the Settings toggle wouldn't stick. A plain `go build` is still ad-hoc, which is fine for tests but not for the installed daemon.

After editing source **or** a theme, rebuild (`go build -o entire-tail .` or
`./install.sh`) — themes are **embedded into the binary** at build time.

Quick manual render of a fixture (backfill then exit):
`timeout 2 ./entire-tail --agent claude --no-pick --tool-style full testdata/claude_session.jsonl`

## Architecture (single `package main`, ~10 files)

Per-agent **adapters** lower each JSONL event to a canonical `Record`
(`Kind` = USER | ASSISTANT | TOOLUSE | TOOLRESULT | AGENTSPAWN | QUESTION).
Everything downstream is agent-agnostic and consumes only `Record`s.

- `adapter_claude.go` / `adapter_amp.go` / `adapter_codex.go` / `adapter_agy.go` / `adapter_entire.go` — `normalize(line) []Record`
  (`adapter_entire.go` handles entire's own transcript format — top-level
  `content`/`ts` — used for reconstructed cloud-only sessions; `adapter_agy.go`
  handles modern `agy` tools including `read_file`/`write_file`/`multi_replace_file_content`/
  `ask_question`/`invoke_subagent`, `Done` on tool-less `DONE` `PLANNER_RESPONSE`,
  `MsgID`, rich `ToolResult` output, `ERROR_MESSAGE`/`SYSTEM_MESSAGE` task notes,
  and `markPastes`)
- `agy_tree.go` / `agy_proc.go` — first-class Antigravity (`agy`) support:
  `buildAgyTree` (glyph `Y`, hotkey `y` launching plain `agy` respecting
  `~/.gemini/antigravity-cli/settings.json`, resume via `agy --conversation <id>`),
  metadata from `cache/conversation_metadata.json` + `last_conversations.json`
  (model/tokens/cwd/subagent exclusion), exact live process join via `ps` + `lsof`
  (`presence/<uuid>.lock` → `conversations/<uuid>.db` fallback) for `--live`,
  `adopt`, `nearby`, `Ctrl-T` send mode, `panelink`, `layout`/`restore`, local
  `--search`, `→` subagent focus from `invoke_subagent` results, `~/.gemini/config/hooks.json`
  pending-question hooks, and `handover`/`trails`/`wtf`/`threads`/`serve` integration
- `reconstruct.go` — recovers a cloud-only session's transcript (not under
  `~/.claude`) from its repo's local `refs/entire/checkpoints/**` git objects
  (`git grep` the session id → largest `transcript.jsonl` → temp file), so search
  hits from pruned/other-machine sessions stay tailable when the repo is local
- `adapter.go` — the `Record`/`Kind` types and the adapter interface
- `amp.go` / `amp_tree.go` — the supported Amp CLI boundary, last-good cache,
  export snapshots, `amp top` activity stream, and combined tree inventory.
  A tail backfills with one `amp threads export`. After that, if the
  `amp-plugin/entire-tail.ts` feed exists at
  `~/.cache/entire-tail/amp/live/<T-…>.jsonl`, `followAmpLive` appends its lines
  to the render file and **no further exports run**. So the export cache goes
  stale while the render file doesn't: `live.go` only **seeds** a render file
  (`seedAmpSnapshot`). Rewriting it from the cache on each `--live` tick
  silently dropped every feed line (whole turns missing). Busy threads used to
  re-export on every log event (a subprocess plus a full JSON rewrite, ~1–2 MB/s
  per busy thread). The plugin runs inside Amp and writes each settled message
  as an `ampEnvelope` line, so `normalizeAmp` renders it unchanged. Message ids
  (`M-…`) match the export's `protocolMessageID`; dedupe counts only *complete*
  export messages, so one caught mid-stream still lands from the feed. Plugin
  gotchas, verified against a real `amp -x` run: `thread.messages()` still
  lags the turn's last messages when `agent.end` fires, so the final sync uses
  `event.messages`. `agent.end` is not guaranteed to fire, so one state
  subscription per thread also reconciles on `idle`: it reads the newest 20
  messages, paging backward only until it reaches an emitted id. On plugin
  reload, the emitted-id set is seeded from the existing feed before that API
  page, or older messages outside the newest 20 can be appended again. Handlers
  must be awaited, since `amp -x` exits right after the turn. Tool output arrives
  JSON-encoded (shell's `{output, exitCode}`), so
  it is parsed and spread into `run.result` to match the export. `tool.call` is
  deliberately unused: it is a request event, and returning `allow` could
  override another plugin's rejection. The plugin watches Amp's thread log to
  pick up tool calls as they start. Without the feed (plugin not installed, or
  runner/orb threads, where the plugin isn't local), local diagnostic logs
  trigger an export when a `message_added` or `agent_state` event lands. Local
  tails keep a 10-second fallback refresh; remote tails, which have no local
  log, poll exports every second. The logs themselves never carry transcript
  content.
- `profile.go` — **which Claude ACCOUNT a session belongs to.** A second Claude
  subscription can't just `/login` on macOS (subscription logins live in the
  shared Keychain, so the last login flips every session, running ones
  included); it's pinned with a long-lived `claude setup-token` OAuth token and
  its own `CLAUDE_CONFIG_DIR` — by convention `~/.claude-personal`. Since Claude
  Code stores transcripts under `$CLAUDE_CONFIG_DIR/projects`, that's a SECOND
  parallel projects tree everything here used to be blind to. `claudeProfiles`
  returns the ordered roots (**default first — that order is the tiebreak** when
  two roots offer an equally good match, preserving pre-profiles behaviour), and
  the personal one appears **only when its `projects/` dir exists**, so a
  single-account machine does exactly the work it always did. Everything that
  used to derive a root from `home` now iterates `claudeProjectsRoots`:
  `findSessionClaude` (per *tier*, so an exact-cwd hit in one account beats a
  same-tree guess in the other), `detectAgentForFile`, `buildClaudeTree`,
  `localCandidates`/`localPathForID`, `resolveClaudeSession` (auto-adopt),
  `waitForNewSession`/`waitForSessionFile`, `localRepoDirs`. The one that must
  NOT is relocation: `relocatedSession` takes `projectsRootOf(cur)` — the root is
  already encoded in the path we're following, and re-deriving it from `home`
  would silently never find a personal session's worktree hop. Tree grouping is
  by **cwd, not cwd-and-account** (`buildClaudeTree` pools by slug across roots,
  then `sortSessions` — concatenating two newest-first lists isn't newest-first,
  and `sessions[0]` feeds `folder.Mtime`/`Cwd`/`Dir`). Marker: pink `@` per
  session (`profileMark`, a fixed 2-col cell so ids stay aligned), and on folder
  headers via `folderProfile` — `@` only when EVERY session is personal, dim `@`
  when mixed, nothing for work-only (folder rows reserve no cell, so work rows
  are unchanged). Both take a `restore` ANSI because `styleRow` colors the whole
  row — without handing the tier color back, everything after the `@` renders
  pink to EOL; `truncVisible` already skips CSI escapes uncounted, so truncation
  is safe. Launch: `accountEnvPrefix` prepends `CLAUDE_CONFIG_DIR` +
  `CLAUDE_CODE_OAUTH_TOKEN="$(security find-generic-password …)"` to pane A only
  (`resumeWorkspaceLaunch`/`newWorkspaceLaunch` gained an `acctEnv` param, `""` for the
  default account → byte-identical launch). **Both halves are load-bearing:**
  `CLAUDE_CONFIG_DIR` alone moves the transcripts but not the credentials (the
  Keychain login still decides the account, so a "personal" resume quietly runs
  as work), and the token alone authenticates the right account into the wrong
  projects tree. The token is a **shell** command substitution on purpose — it
  never enters our memory, argv (`ps`-visible), or a log; the double quotes are
  required. Pane B needs no account context — it watches every root. Keys: `c`
  = default-account Claude, `n` = its hidden compatibility alias, `a` = Amp,
  and `@` = personal Claude (a separate key, not inference from the cursor: "which account
  am I starting as" is not a thing to guess). `/@` filters by account, matching
  the visible marker rather than the word "personal" — substring-matching that
  word would make a filter of `n` or `e` drag in every personal session
- `live.go` — **`--live`: the Claude and Amp sessions running RIGHT NOW, read rather than
  guessed.** Amp local processes are joined exactly to their open
  `~/.cache/amp/logs/threads/T-….log`; `amp top --stream-jsonl` adds runner and
  orb activity and retains the last set across reconnects. Everywhere else "is
  this live?" is inference — `liveCwds`
  (pgrep+lsof) sees a claude process and its cwd but not *which* transcript it
  writes, so `buildClaudeTree` marks the folder and takes the newest file. Claude
  Code answers the question itself: every running session registers at
  `<config-dir>/sessions/<pid>.json` (pid, sessionId, cwd, version,
  `busy`/`idle`, `messagingSocketPath`) — the registry behind its own peer
  messaging (`peerProtocol:1`). Reading it gives **pid → session id exactly**,
  with no subprocess, no mtime race, no argv scraping and no tap. Four things
  are load-bearing. (1) **The entry survives a SIGKILL**, so liveness is the
  PID (`syscall.Kill(pid,0)`, free every tick), not the file's presence; a
  recycled pid is caught by `liveIsClaude`, which shells out **once per
  newly-seen pid** and caches — the cost lands on a new session, never on the 1s
  tick. (2) **`updatedAt` is not a heartbeat** (measured 113–167s stale on idle
  sessions), so it can never be a freshness window; the block prints
  `idle 15m 00s` from `statusUpdatedAt`, which is a real edge. (3) **`procStart`
  is malformed** — a session started 16:54:54 records `Wed Sep 16 06:54:54 2026`
  — so it looks like the obvious pid-reuse guard and is read for nothing.
  (4) **The registry is per `CLAUDE_CONFIG_DIR`**, so `liveRoots` walks
  `claudeProfiles` exactly as everything else does; a single-root read would be
  blind to the personal account. A hand-started `claude` at its prompt with no
  turns yet is absent (verified live, 25s+): the id is minted with the first
  turn, which is also when the transcript appears — so "no entry" and "nothing
  to tail" are the same fact, not a gap. Split the usual three ways
  (`collectLiveSessions` + `liveBlockLines`/`renderLive` + `updateLive`, then the
  tty driver `runLiveTUI`), and `liveChoice` hands back a `treeChoice` so the
  picker↔tail loop in `run` needs no live-specific code. **`⏎` and `t` are the
  same key here** (both `treeChosen`): every row is a session that already has
  an agent sitting in front of it, so the tree's `⏎` — launch a 3-pane
  workspace — has nothing to launch, it would only open a second pane onto a
  session someone is already using. The read is raw+TIMED (the `focus.go`
  contract, including its `(0, io.EOF)`-is-a-timeout gotcha) so a quiet terminal
  still re-polls. Two rendering decisions are deliberate: a worktree's checkout
  is named ONCE (`~/src/repo  ⑂ live-view`) because the full worktree path
  already contains it and the repeat costs a row in a multi-block view; and
  `tailGlance` drops blank lines **and** the renderer's `⋯ <ts>` turn seams
  *before* taking the last N, because at a six-row budget three seams crowd out
  every line of text. Transcript tails are cached on the transcript's mtime, so
  the tick is a stat per session rather than a re-render
- `threads*.go`: **`entire-tail threads`: long-running work as folders in the
  handover vault.** `threads.go`/`threads_store.go` are the files (a `thread.md`
  with frontmatter, an optional `knowledge.md`, a session registry, one lock) and
  the agent-facing subcommands live in `threads_cmd.go`. `threads_check.go` looks
  at reality (worktrees, trails, running sessions) and never blocks the first
  frame. `threads_view.go` is the pure triage screen, split reduce/render like
  `tree.go`, and `threads_run.go` is the tty driver plus `threadLaunch`, which
  turns `⏎` into a FRESH Claude session primed with `threadReassessPrompt` in
  a NEW 3-pane tab of the current window (`openTabScript`, the `O` and
  spawn-workspace route), selected once it opens; the triage screen keeps
  running in its own tab and reloads. It used to replace the triage pane and
  needed an unsplit tab; Daniel asked for the new-tab route. It never
  resumes an old session, even when the thread has one: that was the behaviour
  once and Daniel rejected it, since the thread files are the handover and an
  old session drags its stale context back. `threadFreshTarget` (claim first,
  then the newest session's cwd; that session's account) is shared with `O`.
  `r` (`threadResumeWith`) is the explicit resume of the newest session. The
  running guards in `openThreadWith`/`planOpenAll` read ONLY the live list taken
  at the keypress, never `ui.Facts`: the facts are a snapshot (reloaded right
  after `O`, while its tabs run), so a tab closed since read as "already
  running" and `⏎` refused. Neither function takes facts any more. A session is registered before pane
  A replaces the process. `threadsOsa`/`threadsExec` are seams, so tests never run
  osascript. `threads_park.go` holds the park kinds (`parkKinds`, listed from
  the BOTTOM up so the default "not today" sits by the footer and `p ⏎` parks),
  the picker box drawn over the screen with `overlayRows`/`spliceVisible`, and
  `wakeThreads`. Only "not today" has behaviour: it writes `wakes_on` (the next
  working day), and the list paths (TUI start, `threads list`) unpark due
  threads. There is no "until" date and no trail-driven wake, on purpose: keep
  it simple. `O` (`planOpenAll`) opens every open thread in view as a FRESH
  Claude session, never a resume, with `threadReassessPrompt`. Each is a new
  3-pane tab in the CURRENT window (`openAllScript`). Don't make it open a new
  window: that was asked for explicitly. It needs no unsplit tab, it selects
  the triage tab again at the end, and sessions are registered only after the
  tabs open. The prompt has the fresh session pick a 1 to 3 word title and run
  `entire-tail threads title <title>` (`threads_title.go`, the embedded
  `tabtitle.py` through `uv run --with iterm2`), which names the TAB via
  `tab.async_set_title`, never the pane. No `ITERM_SESSION_ID` means not in
  iTerm: exit 0, nothing done. The `thread-title` skill (`/thread-title`) runs
  the same subcommand on demand.
  `P` (`threads_sweep.go`) is the parked-thread sweep: ONE fresh Claude in a
  new tab (the `O` path, cwd = the vault, default account, registered on no
  thread) primed with `threadSweepPrompt` over every sweepable parked thread in
  view (`sweepable`: not `someday`, not `pending_close`; running ones skipped
  from the live list). The agent, not entire-tail, decides: it unparks a thread
  whose next action is Daniel's, re-parks a finished one as `pending_close`
  (never closes), and writes nothing for the rest. It updates thread.md through
  `begin`/`commit` BEFORE changing status, since commit forces status back. The
  prompt is one line on purpose: iTerm's `command` splitter is only verified
  with single-line messages.
- `discovery.go` — find the session file for `$PWD` per agent
- `tree.go` — the interactive session **tree** picker (the DEFAULT): Claude and
  Amp sessions grouped by repo/folder, marked `C`/`A`, arrow-key navigable,
  recency-colored, type-to-filter
  (`/` matches name/title/id/branch AND recent transcript content — each
  session's newest ~8KB of message text, extracted by `extractTailContent` from
  the tail window `loadClaudeMeta` already reads, so the filter costs no extra
  I/O);
  also the static `--list` dump. Pure build/reduce/render split from a thin tty
  driver (alt-screen + `setRaw`), so navigation/render are unit-tested without a tty
- `entire.go` — builds the DEFAULT tree, tuned to stay instant + local:
  `buildSessionTree` takes the complete local `~/.claude` crawl as the base and
  `mergeEntire` regroups it by repo via each cwd's git `origin` remote (for
  entire repos the remote is `entire://…/owner/repo` → same `owner/repo` the
  cloud uses). Cloud metadata (`entire api /me/sessions`: generated titles +
  cross-machine sessions) is **opt-in via `--cloud`** and disk-cached (~10 min,
  `cachedEntireSessions`), so the default never blocks on the network — it only
  reads a warm cache. `--local` skips git+cloud (pure folder-grouped crawl).
  `loadClaudeMeta` reads only each session's head (early-out) to keep the crawl
  cheap regardless of transcript size. `buildSessionTree`/`mergeEntire` always
  surface the **current directory's group even with zero sessions**
  (`ensureCurrentDirFolder` / the `curRepo` inject, `Dir`=cwd, `Mtime`=now) so it's
  always visible and `n`-able from the picker; `composeFolderRow` renders an empty
  group as `▸ path  (no sessions — n to start one)`
- `picker.go` — picker glue: live-cwd detection (`pgrep`+`lsof`, optional) for
  the `--local` view's live markers, plus `runPicker`/`resolveTreeChoice`. The
  tree is the DEFAULT entry point (bare `entire-tail` on a tty); `--no-pick` /
  piped runs / explicit SESSION_FILE skip it and tail directly
- `adopt.go` — **finds the Claude in the sibling iTerm pane, which picks the
  start mode.** A bare `entire-tail` (`bareStart`: no `--live`/`-p`/`--no-pick`/
  `--follow-session`/positional/search) run in a pane beside a `claude` opens
  `--live` with the cursor on that claude's row (`paneClaudePIDs` →
  `liveCursorFor`, an exact pid match against the registry, first load only);
  otherwise the tree, whose `⏎` lays out the workspace in an unsplit tab
  (`terminal.SinglePane`). This replaced tailing the lone sibling directly
  (`adoptPaneSession`): `--live`'s `⏎` gets there in one key and also handles
  a tab with two claudes. The rest below still describes how `nearby.go`,
  `agentpane.go` and `panelinkd.go` resolve a pane's claude. The
  session id isn't interrogable from a bare `claude` — it's absent from argv,
  env (no `CLAUDE_*` vars), and open files (the transcript is open-append-closed,
  never held; verified live) — so we pin the *process* and resolve its file. The
  process is matched by **iTerm tab**: every terminal carries `ITERM_SESSION_ID`
  ("wNtNpM:UUID") in its env, readable via `ps eww`; `itermTab` strips it to the
  `wNtN` window+tab prefix and `siblingPIDs` keeps the `claude`s sharing OUR tab
  (so one in another tab/window is never grabbed). Adopt only fires when the tab
  holds **exactly one** claude (`adoptPaneSession`); zero/many → fall through.
  `resolveClaudeSession` then locates the file: an id on the claude's command
  line (`scrapeSessionIDArg`: `--session-id`/`--resume`) pins it exactly, else the
  actively-written `.jsonl` in its cwd's project dir wins (`liveSessionInDir` →
  `newestClear`, with a brief mtime re-sample `activePick` only when two sessions
  are near-simultaneous). On adopt, `run` re-bases `pwd` onto the adopted claude's
  cwd (`lsofCwd`) so the cwd-mismatch note and Ctrl-X tree reflect what's watched.
  Self-disables off iTerm / without `pgrep`+`lsof`. Pure parsers (`itermTab`,
  `parsePsEnv`, `scrapeSessionIDArg`, `siblingPIDs`, `newestClear`) are
  unit-tested; the `ps`/`lsof` shell-outs are the thin IO layer
- `nearby.go` — **the tree's half of the same trick, for when adopt declines.**
  `adopt.go` bails on purpose in two cases (a tab holding two claudes, and
  `Ctrl-X`), and both dropped the user into a list with no indication which row
  was the agent three feet away. `nearbySessions` runs the same placement
  WITHOUT the exactly-one rule: every running claude is located by
  `ITERM_SESSION_ID` as sharing our tab (`paneTab`) or not, and resolved with
  adopt's own `resolveClaudeSession`. **The tab is the whole horizon.** #65 also
  ranked a claude in another tab of the same window (`paneWindow`, a dim mark),
  and that made a fresh terminal in a folder open with the cursor on whatever
  was running next door, so `⏎` resumed THAT instead of starting a session
  here. With nothing in this tab the cursor falls to the current folder's
  header, where `⏎` is a new session in it (`TestOtherTabLeavesCursorOnCurrentFolder`).
  Don't re-add a window tier. `applyNearby` is an overlay in the mould of
  `applyTapActivity` — **strictly additive**, because not finding a process near
  you is not evidence about a session — and it promotes a nearby session (and its
  folder) to Live, or the group holding the agent you're using would sort cold.
  `nearbyCursor` then feeds two places: `mergeEntire` expands that folder (a
  session row doesn't exist until its group is open, so the cursor would land
  somewhere arbitrary) and `initialCursor` puts the cursor on it, ahead of the
  current-repo/`$PWD` fallbacks. Resolution is deliberately cheap — a
  workspace-launched claude carries `--session-id` in argv, so it costs a string
  scan; only a hand-started one reads a project dir, and nothing here samples
  activity over time the way adopt may, because the tree has to open instantly.
  `nearbyMark` is a fixed two-column cell (the `profileMark` pattern) that hands
  the row colour back, and the footer names only the marks actually on screen
- `terminal.go` / `iterm.go` / `workspace.go` — **every terminal call goes through the `Terminal` interface (`terminal` var), and `itermTerminal` (iterm.go) is the only implementation.** iterm.go holds all the AppleScript builders, the `ITERM_SESSION_ID` parsing, the Python helpers (tab title, tab colour, pane-link watcher) and their test seams (`layoutOsa`, `restoreOsa`, `threadsOsa`, `serveOsa`, `sendRun`, `paneLinkRun`). Outside iterm.go, code asks `terminal` and never names iTerm, except user-facing messages and the `link install` setup. A pane ref is the raw env value (`terminal.EnvKey()`, read from a process with `psPaneRef`); `PaneOf`/`TabOf` turn it into ids. Added so a second terminal (Rex) can slot in beside iTerm.
- `workspace.go` — the workspace launches: the tree's `Enter`
  opens the 3-pane workspace (`<bin> --resume` + live tail + shell) in the
  CURRENT window, cd'd to the picked session's folder; `n` opens the same
  workspace for a FRESH session in `$PWD` (new window if the current
  one is already split, since there's nothing to tail in place). Pure `resumeWorkspaceLaunch`
  builder split from `terminal.OpenWorkspace` so quoting/layout are unit-tested
  without launching iTerm. **No pane is typed into** (`workspaceLaunch`): B and
  C are created with `split … command`, each wrapped by `paneCommand` in
  `$SHELL -lc '<cmd>; exec $SHELL -l'` so the pane is still a shell when the
  command ends (a started pane otherwise closes with it), and pane A is the
  picker's own pane, which `execAgent` replaces with `/bin/sh -c <agent line>`
  after the splits exist (a fresh workspace in an already-split window starts A
  as `create window … command` instead). This replaced `write text`, which
  echoed every command, printed A's twice (echo while we held the tty, then at
  the prompt), and queued A's line in the tty input buffer. `/bin/sh` rather
  than a Go exec of the agent because the line carries the `cd` and
  accountEnvPrefix's Keychain substitution, which must stay the shell's.
  `paneBin` resolves the agent to an absolute path first, since a login shell
  skips the rc files where `~/.local/bin` usually joins PATH. iTerm splits
  `command` with shell quoting, `'\''` included (verified live, 3.6.11), but
  only ONE level of it: an apostrophe in an agent prompt is escaped twice (once
  by shQuote, again by paneCommand), and iTerm cut every `O` tab's prompt off
  at it ("We\re"). `paneSafePrompt` swaps `'` and `\` out of every prompt. The
  cost: the resume line is no longer in shell history, so the `?` panel shows
  it (`resumeCommand`, under `session`). Both panes **pin a
  shared session id** — fresh: `<bin> --session-id <id>` + `entire-tail
  --follow-session <id>`; resume: `<bin> --resume <id>` + `--follow-session
  <id>` — so the tail latches onto exactly that session even with other Claude
  sessions live in the same repo (replaces the racy `--wait-new` newest-file
  heuristic; `newSessionID` mints a v4 UUID via crypto/rand) — **but only for a
  launcher that forwards `--session-id`; see `pinsSessionID`**. `<bin>` is
  `resolveClaudeBin` (config.go): **plain `claude` by default** (`--claude-bin` /
  `ENTIRE_TAIL_CLAUDE_BIN` to pick another), falling back to `claude` when the
  named binary isn't on PATH — silently for the built-in default, with a warning
  when the choice was explicit (`ClaudeBinSet`), so a typo isn't swallowed. Any
  such launcher is a *wrapper*, not a different agent: it spawns the real Claude
  binary and its sessions land in the same
  `~/.claude/projects/<slug>/<id>.jsonl`, so discovery/lineage/pending-hooks and
  every golden are untouched. Auto-adopt needs no wrapper-specific code either —
  `pgrep -x claude` matches the spawned `claude`, and a wrapper that passes
  `--resume=<uuid>` hits the equals form `scrapeSessionIDArg` already handles. The
  same preference picks the agent `handover` execs (`launchClaude`).
  **happy was the default for one release (#47) and lost the job:** on a fresh
  `n` workspace it handed back a session already at its context limit — first
  turn dead with "Context limit reached · /compact or /clear to continue". Root
  cause is the trap below: it drops `--session-id` and its spawn only pushes
  `--resume`, so "new session here" silently became "resume something". Reverted
  to `claude` in #49, which also restores the pinned-id contract (`pinsSessionID`
  is true again, so the fresh workspace pins instead of racing `--wait-new`).
  Don't re-promote a wrapper to the default without checking that a fresh
  workspace actually yields a FRESH session.
  **The `--session-id` trap (cost us a broken `n` workspace twice):** happy
  forwards `--resume` but *extracts and drops* `--session-id` — in the hook mode
  it runs interactive sessions under, the spawn only ever pushes `--resume`
  (`dist/index-*.mjs`). So `happy --session-id X` makes Claude mint its OWN id,
  `X.jsonl` never appears, and a `--follow-session X` pane waits forever. Hence
  `pinsSessionID` (workspace.go) gates the pin on `filepath.Base(bin) == "claude"`
  and the fresh workspace falls back to `--wait-new` for everything else.
  Conservative on purpose: a wrapper that *does* forward the flag merely loses the
  pin, while wrongly assuming support strands the tail. Do NOT "restore" the pin
  for wrappers without verifying the spawned claude's argv (`pgrep -x claude` +
  `ps -o args=`), not the wrapper's own argv — the wrapper accepting a flag says
  nothing about whether it passes it on. Amp resume runs `amp threads continue
  T-…`; `a` starts `amp` beside an `--agent amp --wait-new` tail. `c` starts
  Claude; `n` remains its hidden alias
- `search.go` — `--search`: content search across local and cached Claude/Amp
  transcripts (literal) + `entire checkpoint search` (semantic session results)
  + `amp threads search`, merged by agent and session id and ranked
  (`searchHit.score`: exact local match dominates, entire score adds, recency
  tiebreak). Builds a single-group ranked `sessionTree` (reuses the same
  TUI/`renderList`); rows show the match snippet and results are uncapped
- `preview.go` — the tree's `i` **combined info view** (`showInfo`): a fixed info
  card on top, a divider, and the session's recent transcript in a scrollable
  pane below (`pagerSplit`; `splitPaneHeights` divides the rows, reserving
  `minPreviewRows` so the CARD is what clips — its path/last-updated stay
  visible). The card body is the pure `summaryCardLines` (unit-tested without a
  tty): optional AI summary, then entire's metadata
  (repo/model/tokens/activity/**updated**/**path**), then a capped **trails & prs**
  section (`extractLinks` greps the transcript for `entire.io/gh/o/r/trails/id`
  and `github.com/o/r/pull/n` URLs, rendered as `osc8` clickable hyperlinks —
  metadata comes first so it survives clipping). `truncVisible` is OSC-8-aware so
  hyperlinks survive truncation. Runs inside the alt-screen, returns on q/Esc.
  Token totals (`formatTokens`) also show in tree rows + `--list`. (There's no
  separate `p` preview anymore — it folded into `i`.)
- `aisummary.go` — on-device AI summary for the `i` card via Apple's built-in
  Foundation Models CLI (`fm`, `/usr/bin/fm`, macOS 26+): `fm respond --model
  system --no-stream --schema <file> -i <instr>` with the transcript on stdin →
  structured {headline, summary, keyPoints, outcome} JSON. The schema needs fm's
  `title`+`x-order` keys (a bare JSON Schema is rejected). Always the on-device
  `system` model (no PCC). `transcriptText`/`sampleTurns` clean + head/tail-sample
  the transcript to fit the context. `fm` absent/unavailable → card is
  metadata-only (no build-time dependency)
- `render.go` — the **rendering state machine** (one path shared by backfill +
  live): tracks previous participant (consecutive same-participant turns collapse
  to a dim `⋯ ts` marker) and `lineOpen`/dot-streak state; tool tristate lives here.
  A body **defers its trailing newline** (`lineOpen`) so a following dots-mode tool
  streak **rides the end of the agent turn** as a bracketed group (` [.]` → ` [.....]`)
  instead of a standalone line; the first dot opens the `[`, `endLine()` writes the
  closing `]` + the owed newline before the next header/marker/block. Backfill and
  live leave the last line open (streaming); the quit path (and preview/focus) flush it
- `wraptext.go` — the **word wrapper** applied to glamour's rendered output
  (`wrapANSI`), because glamour's own mis-counts hyphens; see the load-bearing
  note below
- `paste.go` — **what the human pasted into the prompt.** Claude Code wraps it in
  `<pasted_content id="…">` … `</pasted_content id="…">`, each tag alone on its
  line — and that pair is not valid HTML (the closing tag repeats the
  attributes), so glamour treats it as a raw tag and ESCAPES it: the reader was
  shown `<\pasted_content id="e840">` and `<\/pasted_content id="e840">`, plus an
  id that means nothing to them. `markPastes` (called from the claude adapter's
  user path) replaces the pair with an italic `⎘ pasted N lines` marker and
  passes the pasted text through **byte-for-byte** — it's the human's words, and
  it's also what the collapse threshold counts. Two rules are deliberate: a tag
  is only a wrapper when it is **alone on its line** (inline, it's a human
  writing *about* the wrapper — this very session did that), and blank lines are
  inserted around the marker only where the source lacks them, or the marker gets
  absorbed into the paragraph above and the paste's last line into the prose
  below. An empty wrapper renders nothing rather than "pasted 0 lines". This is
  the same class of problem as `tasknote.go` — glamour eating an unknown tag —
  and has the same shape of fix
- `toolresult.go` — parse Claude `toolUseResult` into diffs / output / read-summary
- `tail.go` — follow loop (byte-offset resume for claude/codex; whole-file
  re-read + `step_index` dedup for agy)
- `lineage.go` — **follows a Claude session across a worktree fork.** Claude Code
  mints a NEW session id (new `<id>.jsonl`, same project dir) on a worktree
  re-enter; the fresh file's `worktree-state` record carries the id it forked
  FROM (`worktreeSession.sessionId`). Without this, a tail latched on the old
  file freezes at the fork (the "drift-noise orphaning"). `tailSession` keeps a
  **lineage set** and, once the current file goes quiet (`rolloverIdleTicks`),
  adopts a sibling whose `forkPointer` is in that set (`lineageChild`) — matching
  the explicit pointer, NOT "newest file", so a concurrent unrelated Claude in
  the same repo is never adopted. Rollover prints a two-line boundary naming both
  ids — `⟳ continued in <new-id>` (tail of the old session) then `⟳ …continuing
  from <old-id>` (head of the new) — because on disk the old file just stops with
  no forward pointer, so the printed ids are the only way to find the
  continuation; then streams the child from its start. `cur` (mutable) replaces the immutable
  `session` param inside the live loop's poll/reload/rollover closures. **A
  `/clear` is NOT followed by this path, and believing it was cost a silent
  freeze.** `worktree-state` is a record about the WORKTREE: it is re-emitted by
  every session in a worktree's lineage and always names the session that
  *entered* the worktree. So a `/clear` inside a worktree comes out looking like
  a fork — the post-clear file re-emits it, its `sessionId` is already in our
  lineage set, `lineageChild` adopts — and that is what "verified live" saw (the
  fixture in `TestForkPointerClear` is itself worktree data, `worktreePath:
  /x/.claude/worktrees/wt`). A `/clear` in a **plain checkout** writes no pointer
  in either direction: the old transcript stops, the new one has no
  `worktree-state` record, and nothing on disk names the other file. Measured on
  Claude Code 2.1.278 — `b52a3e4b`→`a82e0c86` in entire-ci-webhooks: zero
  `worktreeSession` records, zero cross-references. Hence the third rollover
  shape, `registryChild` — read, not guessed, from the same registry `live.go`
  reads: **a `/clear` rewrites the running session's `<config-dir>/sessions/<pid>.json`
  entry in place**, same pid, same cwd, new `sessionId`, so the PID is the only
  surviving link. Two things there are load-bearing. (1) The host pid is
  **pinned while the session is still ours** (`registryHostPID`, on the idle
  ticks that precede any `/clear`) — by the time the flip happens the registry
  no longer names an id we know, so a lazy lookup at the moment of need finds
  nothing. It is re-pinned when the pid dies, so quitting Claude and resuming
  the same session under a new process doesn't leave the tail watching a corpse;
  the steady state is one `pidAlive` syscall per idle tick, not a registry scan.
  (2) Adoption **waits for the new transcript to exist** — the id is minted at
  the clear, the file only when the first turn lands — and re-checks on the next
  idle tick until then. Still no "newest file in the dir" heuristic anywhere, so
  a concurrent unrelated Claude in the same repo is never adopted. The live divider only
  names the flip in *this* window; **`--mark-continuation`** (opt-in, off by
  default — entire-tail is otherwise strictly read-only on transcripts) also
  leaves the pointer on disk: `markContinuation` appends a Claude-Code-native
  `system`/`informational` record to the now-stopped file, so reopening that
  session in Claude Code shows `entire-tail · session continued in <new-id>`.
  Only the STOPPED side is written — the child is live (Claude is mid-write) and
  already carries the backward `worktreeSession` pointer. The record type is one
  Claude Code renders in the transcript UI but never replays to the model, so it
  shows on resume without steering Claude; it chains off the last uuid-bearing
  record (parentUuid, so it renders as the thread leaf), copies that record's
  cwd/version/gitBranch/sessionId, is idempotent (skips if the tail already
  names `<new-id>`), and is best-effort (any failure is a silent no-op — a failed
  annotation must never disrupt the tail). `TestMarkContinuation`. A worktree
  *cwd switch* (the harness `EnterWorktree`/`ExitWorktree`, not a `claude`
  re-enter) is a different shape: Claude Code keeps the SAME id but moves the
  whole `<id>.jsonl` into the project dir matching the new cwd. `forkPointer` can't
  see it (no new id; `worktreeSession.sessionId` is the session's own id), so
  rollover falls back to `relocatedSession` — the newest same-id file under
  another project dir, adopted only once its size has caught up to our byte offset
  (so a mid-write candidate can't trip appendStep's truncation reset). The offset
  is KEPT across the hop (identical content prefix → stream only the continuation,
  no re-render); the divider is `⟳ following session into <dir>`
  (`TestRelocatedSession`)
- `subagents.go` — discovers a Claude session's subagent transcripts
  (`<transcript>/<sessionId>/subagents/agent-*.jsonl` + `.meta.json`), ordered by
  spawn time, with best-effort running/done + duration from each file's timespan.
  Subagent files are standard Claude JSONL, so the normal renderer handles them
- `focus.go` — the `→` focus overlay: an alt-screen live view over the selected
  Claude subagent or exported Amp child thread, `←/→` to cycle channels,
  `↑↓`/PgUp/PgDn scroll, `r` reload, `q`/Esc back. Reuses the renderer (dots) to
  format each channel; follows via a timed
  raw read (`setRawTimed`, MIN 0 TIME 5) so it re-reads the file between
  keystrokes. Runs on the render goroutine while the keyboard goroutine is parked
  on `resumeCh`, sharing the SAME tty fd (two fds on one tty race for input).
  **Gotcha:** a raw timed read reports a 0-byte timeout as `(0, io.EOF)` — treat
  that as a follow tick, not end-of-input, or the overlay exits instantly
- `pinview.go` — the `p` **pin view**: the tail in an alt-screen view that
  entire-tail scrolls itself, because iTerm never says when the reader scrolls
  its scrollback. It opens pinned to the bottom and follows; scrolling up
  (wheel, ↑, PgUp, g) pauses it and the footer counts the lines below; End/G/p
  re-pins; p while pinned or q/Esc leaves. The overlay hand-off is the focus
  overlay's (keyboard parks on `resumeCh`). It renders with its OWN renderer
  (`pinRenderer` copies the tail's theme/tool style/collapse/mrkdwn), so the
  tail's layout state is untouched and the live loop just catches up on exit.
  `pinSource` renders append-only transcripts incrementally (byte offset, like
  the tail) and Amp/agy or a width change in full. Mouse reporting
  (`?1000h`+`?1006h`) is on only inside the view, so the wheel is input; plain
  drag-select is lost there (Option-drag works), never in the tail. Trail
  status lines are not shown in the view
- `agentpane.go` — finds the agent pane beside this tail for Ctrl-T send mode
  (`agentPaneFor` → `tabAgentPane`): a claude/amp in OUR iTerm tab, preferring the
  one writing the tailed session, else a lone one in the tab (adopt.go's
  exactly-one rule), else "" so keys never land in someone else's work. Also
  `sessionCwdNow`/`tailCwd`: the newest user/assistant cwd from the transcript's
  bounded tail window, i.e. where the session is NOW. **Don't confuse it with
  entire.go's `sessionCwd`**, which reads the HEAD (where the session STARTED).
  A resumed workspace uses `workspaceCwd`: `sessionCwdNow` while that dir
  exists, `sessionCwd` once the worktree is gone, and so does the `?` panel's
  resume line, so the two always name the same folder
- `sendmode.go` — **Ctrl-T: type into the tail, keys land in the agent pane.**
  Not an overlay: the keyboard goroutine asks the render goroutine for the pane
  (`overlayCh <- keySend`, answered on `sendPaneCh` with `agentPaneFor`'s
  pane, "" refuses) and then forwards keys itself (`forwardKeys`) until the next
  Ctrl-T, so the transcript keeps streaming while you type. Keys go through
  `write text <expr> newline NO` addressed by session id, control bytes as
  `character id N` (verified live on iTerm: Esc, Backspace and `\r` arrive as
  keystrokes). cbreak delivers Enter as `\n` (ICRNL), so `sendBytes` maps it
  back to `\r`, which is what submits. `startSender` batches whatever arrived
  while the last osascript ran (one call per key lags a typist) and holds a
  rune split across reads (`completeUTF8`). `sendRun` is the osascript seam:
  tests must never type into a real pane. Ctrl-C still signals (ISIG stays on).
  `sendecho.go` echoes what you type below the transcript (`---` / `> text`):
  `composeWriter` sits UNDER the renderer's bufio writer and, while send mode is
  on, wraps every write in erase (`ESC 8 ESC [J`) + write + redraw; `note` goes
  through `around` for the same reason. Rows are reserved with IND (`ESC D`)
  and the cursor moved back up BEFORE `ESC 7`, because a saved cursor doesn't
  follow a scroll, so drawing must never scroll (verified live: output keeps
  riding an open body line, nothing stale is left in scrollback). The echo is
  an approximation: escape sequences dropped, Backspace/Ctrl-U edit, Enter
  clears (the transcript shows the message once it lands)
- `help.go` — the alt-screen **panel chrome**: `drawPanel` (a centered bordered
  box, title in the top border, caller-supplied hint in the bottom one) plus
  `helpInfo`, `visWidth` and `padVisible`. It used to hold a read-only `?` card;
  `settings.go` replaced that, and only the box survived
- `settings.go` — the `?` **settings panel**: every changeable thing as a row
  with its CURRENT value, then the session context / key map / dot legend under
  dividers in the same scroll. Same hand-off as `focus.go` (keyboard signals
  `overlayCh` and parks on `resumeCh`; the render goroutine draws on the SAME tty
  fd), so there's one tty reader — and because the applying code runs on the
  render goroutine it may touch the renderer's non-atomic state and the status
  bar directly, which is the same reason the display keys only *signal*
  `actionCh`. Split the usual three ways (as `tree.go` is): `settingsRowsFor` +
  `updateSettings` + `settingsLines`, then the tty driver `runSettings`. Rows are
  a **function** on `settingsEnv`, re-read after every change rather than
  mutated, so the panel can't disagree with what it controls. Three things are
  load-bearing: (1) the state is sampled when `?` is pressed, not at startup —
  `t`/`T`/`c`/`w` move it; (2) `setHooks`/`setTap` are `Confirm` rows because
  they write OUTSIDE the process (`~/.claude/settings.json`, a launchd agent), so
  `⏎` arms and a second `⏎` acts, and any other key disarms; (3) the transcript
  re-render happens when the panel CLOSES (`settingsDirty` in main.go) — under an
  alt-screen nobody can see it, and an expanded paste forces the full re-render
  for the reason `c` does. The theme row also carries `themeSwatch` (theme.go):
  eight two-cell colour blocks, the USER/AGENT/dim header colours first and then
  `document`/`heading`/`code`/`strong`/`link` read from the glamour JSON, so `←→`
  previews the palette. It travels as `settingRow.Swatch`, not `Value`, because
  it carries its own ANSI and must not be put through the value colour, and it
  is drawn BEFORE the name (fixed width first, so it doesn't jump as names of
  different lengths cycle past); a colour the style doesn't set leaves no block
  rather than a default-coloured one
- `prefs.go` — the **persisted settings layer** (`~/.claude/entire-tail/settings.json`),
  written by the panel and read by `defaultConfig`. It sits BELOW flags and env
  and above the built-in defaults: a preference is what you want when you haven't
  said otherwise. The bools are `*bool` because "saved as off" and "never saved"
  have to be different answers — collapse them and a preference file pins every
  default it never meant to. `negBool` keeps that tri-state while inverting the
  positive pref (`statusBar`) onto the negative Config field (`NoStatus`).
  Wrap has NO field here on purpose; see the panel note under "load-bearing"
  below. Load is best-effort and silent (a viewer must start
  even when its own preference file is nonsense); writes are temp+rename, and
  `rememberPref` is read-modify-write so a second entire-tail changing a
  different setting isn't clobbered
- `mrkdwn.go` / `yank.go` — **getting text out into Slack.** `y` copies the last
  agent turn as Slack mrkdwn (repeat within `yankExtendWindow` extends backwards
  a turn at a time); `m` renders agent bodies as mrkdwn source on screen so a
  mouse drag-select is already mrkdwn. Both convert from the transcript's RAW
  markdown, which is the whole point — the screen text has glamour's wrapping,
  indentation and ANSI baked in, so a screen scrape can never be as clean.
  The yank buffer lives on the `Renderer` (`yankTurns`, one entry per agent turn,
  closed by a user message) and is touched ONLY on the render goroutine — the
  keyboard signals `yankCh`, which is buffered rather than coalesced because a
  second `y` MEANS "one more turn" and a dropped press would copy the wrong
  thing. `reset()` clears it: a reload/theme-swap/rollover re-emits the whole
  transcript, which would otherwise buffer every turn twice
- `mdtable.go` — **wide markdown tables → sectioned blocks**, for the mrkdwn
  conversion only; see the load-bearing note below
- `termtable.go` — **the terminal's version: a table wider than the pane
  becomes Claude Code's `Name: value` records** with `───` rules between rows,
  rewritten in the markdown source before glamour parses it. The width is
  `Renderer.tableCols`, set whenever stdout is a tty **regardless of wrap** (a
  too-wide box table is unreadable wrap on or off) and refreshed on resize;
  a pipe gets 0, so the goldens never flatten
- **There is no status bar, on purpose.** A pinned bottom row (`status.go`,
  `DECSTBM` shrinking the scrolling region) shipped and was removed on
  2026-10-17. A terminal resets the region on resize and on some redraws, and
  every time it did, the old bar row scrolled up into the transcript as a stale
  copy. Two rounds of fixes (erase on give-up, debounced resize) did not stop it
  in real use. Everything it showed is in the `?` panel; keypress results go to
  stderr via `note`. `--no-status` is still accepted and does nothing, so old
  launch lines keep working, and an old `statusBar` key in settings.json is
  ignored and dropped on the next write. Don't re-add a pinned row
- `theme.go` / `config.go` / `main.go` — themes, flags+env, wiring
- `keyboard.go` — live single-key controls via cbreak. **The keyboard only ever
  signals; the render goroutine does all of it.** Every display key
  (`t`/`T`/`c`/`m`/`w`/`r`/`y`) goes to `actionCh` and the live loop applies it, then
  re-renders — the keyboard used to flip the atomic toggles itself, which
  stopped working the moment those keys had to re-render (a theme swap rebuilds
  the non-atomic glamour fn + header strings; only one goroutine may touch the
  screen). `actionCh`
  is buffered but NEVER coalesced: two `t` presses are two steps through the
  cycle and a second `y` means one more message, so a dropped press lands on the
  wrong state. The two alt-screen overlays (`→` focus, `?` help) go to
  `overlayCh` and the goroutine parks on `resumeCh` (single tty reader), and
  `Ctrl-X` (0x18) signals `treeCh` and STOPS reading so `tailSession` returns and
  `run`'s picker↔tail loop re-enters the tree (Claude/Amp only, gated by
  `treeEnabled`; a no-op on codex/agy). `Ctrl-R` then `y` (`restart.go`)
  re-execs the tail on the binary installed NOW: the keyboard stops reading
  like Ctrl-X does, and the render goroutine restores the tty and
  `syscall.Exec`s. The new argv is built by `restartArgs`, not copied from the
  old one, because a bare launch went through a picker and must come back to
  the session it was on, which may be a lineage child argv never named.
  `restartBinary` looks argv0 up again rather than using `os.Executable`, so a
  replaced file is picked up. Any key other than `y` after Ctrl-R cancels and
  is swallowed.
- `jqutil.go` — tiny JSON-value-to-string helpers (replaces shelling out to `jq`)
- `handover.go` — the `entire-tail handover` subcommand: `todaysSessions`
  enumerates Claude sessions and Amp threads active since local midnight
  (`flattenToday` over merged 2-day inventories), the user groups them,
  then it writes a JSON manifest (`buildManifest`, group-oriented so the skill
  does zero grouping judgement — link seeds come from `extractLinks`) and launches
  Claude by default, or Amp under `--agent amp`, preloaded to invoke the
  **`handover-sessions` skill** at the manifest path. The skill (installed
  at `~/.claude/skills/handover-sessions/`, vendored copy in `docs/`) reads the
  Claude files or exports Amp threads, live-fetches Linear (MCP) / GitHub (`gh`)
  / Entire (`entire trail show`) state, reconciles mismatches, and writes one Obsidian doc per group to
  `$ENTIRE_TAIL_HANDOVER_VAULT/Entire/Handover/YYYY-MM-DD/` (default: the iCloud vault).
  Pure parts (`localMidnight`, `flattenToday`, `manifestSessionFrom`,
  `buildManifest`, `handoverVaultDir`) are unit-tested.
- `handover_picker.go` — the grouping-picker: a flat list of today's sessions the
  user tags into groups (`1`-`9` merge, `x` separate/default, `-` skip, ⏎ write,
  `q` abort). Pure `updateHandoverPick` reducer + `renderHandoverPick` + the
  `buildGroups` collapse, split from the tty driver `runHandoverPicker` — same
  reduce/render/driver split as `tree.go`.
- `trails.go` / `trails_scan.go` / `trails_view.go` / `trailsdaemon.go`: the independent `entire trails` command, limited to Right now and Today. Canonical URLs retain forge identity; sessions are agent-qualified. Link mentions never establish active ownership: that requires matching repository and branch. Source cursors and associations persist together so failed saves do not skip events. Amp dedupes complete message IDs across exports and the live feed. One persistent `flock` file serializes foreground and daemon writers; never unlink it. `r` writes a unique request token acknowledged only after persistence. LaunchAgent `io.entire.entire-tail.trails` is opt-in and all launchctl operations have test seams. Tests must never load a real agent. It reuses inventory helpers but never invokes WTF scans or notifications.
- `trailref.go` / `trailstate.go` / `trailevents.go` / `trailtrack.go` / `trailnote.go` / `trailview.go`: **trail status lines in the tail, and the `g` modal.** Design: `docs/superpowers/specs/2026-11-11-trail-status-design.md`. A tracker goroutine (`trailtrack.go`) watches the change on the session's branch plus trails the transcript names (`trailMentionsInLine`: URLs and `entire trail <sub> <sel>` commands, never tool results, only from the last 24h, at most 10), refetches them through `entire` when something happens (see `trailwatch.go` below; without a stream, 10s while running), every 60s regardless, and at once on a new HEAD, diffs each fetch (`trailEvents`) and sends an update only when something changed. The render goroutine prints it as a full-width band (`trailBand`). Four things are load-bearing. (1) Project trails and changes never share a key (`P32` is `forge/project/-/32`, a change `forge/project/repo/n`), and a change is only ever looked up as `entire trail show <repo>/<n> --project <p>`, never `<n> --repo` (that returns project trail `<n>`, see `threads_check.go`); every lookup checks the identity it got back. (2) Lines are not in the transcript, so `rerender` would wipe them: each is kept as a `trailNoteRec` keyed by the transcript byte offset it was printed at, and `rerender` reinserts it after the line ending at or past that offset (`notesUpTo`). A note is tied to its file, so a lineage rollover doesn't replay the old file's notes. (3) `entire` errors never print to the tail, only to the modal (`trailTracker.Errors`): a logged-out tail must stay quiet. (4) Gate outcomes are carried across a rerun (`settleGates`, `trailGate.Last`), or failed → running → passed would never print "green again". The fetched state is cached per change under `~/.claude/entire-tail/trailstatus/` and shared by every tail. The modal runs on the render goroutine, so it drains `trailCh` itself while open and prints those lines after it closes. Its keys go through the pure `updateTrailModal`; `⏎` opens through the `trailOpenURL` package var (tests never launch a browser), and `x` calls `trailTracker.Untrack` plus main's `trailRemoved`, which also drops an update for that change already queued on `trailCh`. The panel opens on `traillist.go`'s one-line-per-trail list (selected row a reverse-video bar with no colour inside it, since an inner reset would end the reverse); `⏎` shows `trailModalLines` for that one trail. Ignores are per session (`trailignore.go`): `<id>.ignored.json` written by `x` and `entire-tail trails ignore` (session from `$CLAUDE_CODE_SESSION_ID`), `<id>.tracked.json` written by the tracker for `trails tracked`; one writer kind per file so they never clobber each other. The tracker re-reads the ignore files of every session id it has followed this run (`Follow` keeps them), so an ignore survives a restart and a `/clear` rollover, and an ignore from the CLI reaches the panel as a quiet `Dropped` update. Each trail FYI ends with the exact `ignore` command so Claude can drop a trail it isn't working on. Off on pipes (no golden moves), without `entire`, and with `--no-trails` / `ENTIRE_TAIL_NO_TRAILS=1`. The modal is laid out like the change page on entire.com: header chips, change card, agent tiles with six history squares (tick = good reading by polarity, not the raw boolean; the API lists history newest first, so it is sorted by `updated_at`), the merge box with one row per gate in the page's order, findings, sessions, activity. Sessions and activity are `trailpage.go`: fetched only by the modal, in the background (`trailExtrasCache`, 30s), from `/api/v1/repos/{repo_id}/trails/{n}/sessions`, `…/timeline` and the project trail's `/api/v1/{forge}/{project}/trails/{id}/timeline`, so the tracker's poll costs nothing more. The page's +/- stats (`/files`), memories and tokens-by-activity come from routes `entire api` answers 404 for, so they are left out.
- `trailwatch.go`: **`entire trail watch` as the tracker's wake signal.** Each tracked change gets one `entire trail watch <repo>/<n> --project <p> --json` subprocess (the CLI owns the SSE connection, its ~50s reconnects, login and cell). Any event on it (gate, agent, finding, push, review) pokes the tracker to refetch that change now, and a change with a live stream is never polled fast. Three things are load-bearing. (1) **The stream replays the change's whole history first**, so `trailWatchCursor` counts as news only ids past the FIRST `ready` frame's `latest_event_id` (or past the highest id since); a reconnect's `ready` is ignored, because its latest id can be past events not yet sent. (2) **The stream never says merged or closed** (nor approvals as such, nor project-trail membership), so the 60s poll stays as the backstop: don't drop it. (3) **A poke keeps the shared cache shared**: `fetch` drops the cache only if it was fetched before the event arrived (`trailCacheNewer`), so N tails hearing one event cost one set of calls. Going live pokes once, to cover the gap between the first fetch and the stream. A watch that fails (old CLI, logged out, offline) falls back to polling and is retried after 60s; nothing is printed. `deps.Watch` is the seam: nil means poll only, and tests use `fakeWatch`, never a real `entire`.
- `trailfyi.go`: **trail FYIs to the tailed Claude or Antigravity (`agy`) session.** Each trail update with events is also sent to the session being followed, from a worker goroutine. Claude uses `sendClaudeWarning` (the wtf peer-message path). Antigravity (`agy`) uses hybrid delivery: busy sessions enqueue into `~/.claude/entire-tail/trailfyi-queue/<id>.jsonl` drained atomically as `systemMessage` by `PreInvocation`/`PostInvocation` hooks in `~/.gemini/config/hooks.json` (zero keystroke collision); idle sessions in iTerm receive the text via `typeScript` into their exact pane (waking them on CI flips), falling back to the hook queue off-iTerm or on error. `trailignore.go` reads `$CLAUDE_CODE_SESSION_ID` or `$ANTIGRAVITY_CONVERSATION_ID`, so `entire-tail trails ignore` works from both agents. Three things are load-bearing. (1) **Busy and idle both get it, on purpose.** A busy agent reads the FYI between tool calls; an idle one starts a new turn on it. Busy-only was the first version and was dropped: an agent that ended its turn "waiting on CI" is idle, and that's the one the FYI is for. (2) **The baseline is never sent** (`trailUpdate.Baseline`, the first fetch in this process), or every tail start would message the agent. (3) **One send per FYI across tails**: every tail runs its own tracker, so `claimTrailFYI` takes an O_EXCL file under `~/.claude/entire-tail/trailfyi/` per session+text for `trailFYIDedupWindow`. `--no-trail-fyi` / `ENTIRE_TAIL_NO_TRAIL_FYI=1` turns it off.
- `deploys.go` / `deploys_cmd.go` / `deploywatch.go`: **`entire-tail deploys`, where a commit is pinned in fleet.** Reads `fleet.entire.io/source-revision` from every `apps/<app>/overlays/eks-<env>-<region>/kustomization.yaml` on fleet's `origin/main` (local clone, `~/src/entirehq/fleet` or `$ENTIRE_TAIL_FLEET`) and runs `merge-base --is-ancestor` in the source repo. Four things are load-bearing. (1) **Apps are found by their pins, never by name**: entire-core, entire-ci-webhooks and entire-backup are all built from entiredb (a separate `entire-ci-webhooks` clone exists and is NOT their source), so a pin belongs to the repo when `cat-file --batch-check` finds its commit there. (2) **`GIT_NO_LAZY_FETCH=1` on every git call**: entiredb is a partial clone, and asking about a pin from another repo made git lazy-fetch it from the promisor remote and die with "not our ref". Only an explicit `git fetch` fetches, once, when a matched app's pin is missing locally (shown as "pin not fetched yet", never "no"). (3) **Pinned, not running**: the promote PR's merge is what's read; pods follow minutes later, and the text says so. Promote trails (`promote: fleet/…`) stay open after their fleet commit merges, so they can't stand in for the pin. (4) `deploys watch` is run by the AGENT and returns at once: it writes `~/.claude/entire-tail/deploys/<session>.json` with the counts it printed (`Seen`, the baseline, so a change between the CLI and the tail's first check isn't lost). The tail's `deployWatcher` (Claude/agy, tty, off with `--no-trails`) re-checks when fleet's or the repo's line in `~/.cache/repo-fetch/status.tsv` changes, or every 5 minutes, prints a `trailSevDeploy` (teal) band kept in `trailNotes` so re-renders keep it, and sends the text through `startFYISender` (the trail FYI path, same claim dedup). A finished or 48h-old watch is removed by the tail. `deployGit` is the seam; tests build real temp repos. `deployfilters.go` handles entiredb's path-filtered deploys (only repo that has them; entire-api, entire-search and mirror-pipeline deploy every app every build): it reads `.github/deploy-path-filters.yml` at the watched commit, maps each filter to an app by its `cmd/<app>/**` entry, and for each missing region asks whether `pin..commit` touched the app's paths. None → `deployNotNeeded` (counts as done, or a docs-only commit would wait for an unrelated later commit to carry it; seen with 57f151f). Some → "stuck" once a later run visibly finished (another app's pin contains the change) and 20m passed, or after 60m regardless (`deployNow` is the clock seam). Globs follow dorny's picomatch: `**` crosses dirs, a slash-less pattern is root-only, `!` excludes. Apps without a filter get only a "behind <siblings>" hint, never "stuck".
- `wtf.go` / `wtf_scan.go` / `wtf_summary.go` / `wtf_view.go` — the foreground
  `entire wtf` / `entire-tail wtf` dashboard. It loads the durable registry,
  reconciles exact Claude/Amp sessions, trail claims, worktrees and findings,
  and never writes state. Without monitoring, opening it and each consumed `r`
  run one read-only fallback scan; repeated ticks do not. Degraded sources stay
  visible in the footer without blanking the in-memory result. Sections are Badness, Now,
  WIP trails, and Recently stopped. Only session rows are selectable. WIP means
  any active associated session, dirty files, or commits absent from the local
  remote-default ref; clean merged history is hidden. Findings are sorted by
  severity descending then first-seen ascending and delivery remains
  `not attempted` until monitoring exists. The timed tty reader publishes
  dimension changes even on zero-byte timeout reads, and the refresh worker
  selects on shutdown while idle.
- `wtfdaemon.go` / `wtf_notify.go` — the opt-in monitoring daemon installed by
  `entire wtf install` as LaunchAgent `io.entire.entire-tail.wtf`. It scans every
  two seconds; the dashboard's `r` key writes a manual scan request. Durable
  files live under `~/Library/Application Support/entire-tail/wtf/`:
  `state.json`, `health.json`, and `daemon.log`. The plist lives at
  `~/Library/LaunchAgents/io.entire.entire-tail.wtf.plist`. One daemon owns
  registry writes, including conservative partial state from degraded scans;
  health records the scan error. Unavailable or errored worktree facts remain
  unknown and cannot trigger unsafe claims or findings. Each finding occurrence
  gets at most one successful or unknown delivery per channel. Failed attempts
  retry independently per channel with backoff. Claude records `held`, `sent`,
  or `refused`; a complete socket write without a receipt is sent. Amp timeout
  after process start is `unknown` and is never retried. Restart
  converts an interrupted `sending` state to `unknown`, preventing duplicate
  delivery. `uninstall` removes the agent and health file but preserves registry
  history in `state.json`. Monitoring only warns the challenger to stop and
  check with Daniel. It never cleans worktrees, reassigns trails, switches
  branches, mutates trails, or performs automatic cleanup.
- `pending.go` — the marker protocol and model (Claude-only): when Claude blocks
  on a question or permission prompt, the opt-in hooks write a per-session marker
  file to `~/.claude/entire-tail/pending/<session_id>.json` the instant it appears,
  before Claude's deferred transcript flush. The live tail loop stats that marker
  each tick and renders the prompt early via `claudeParseQuestions`; a `contentKey`
  dedup suppresses the duplicate card when the real JSONL record finally arrives.
  Marker payload is the hook's tool_input verbatim — either a `{questions:[...]}` 
  object (for `AskUserQuestion`) or a `{tool_name, tool_input}` pair (for 
  `PermissionRequest`).
- `hookinstall.go` — opt-in installation of the pending-prompt hooks in
  `~/.claude/settings.json`, idempotent merge/unmerge, and the first-run offer
  gate. `shouldOfferHookInstall` predicts whether to ask (Claude-only, fresh
  session, interactive, no explicit flag/session id). The offer is remembered in
  `~/.claude/entire-tail/hook-choice` so it fires exactly once per user.
- `hooks/entire-tail-pending.sh` — the vendored hook script (embedded in the
  binary). Wired via `PreToolUse` / `PostToolUse` matchers on `AskUserQuestion`,
  plus bare `PermissionRequest` / `PermissionDenied` hooks. Writes/removes marker
  files atomically; safely handles half-written files and missing session ids.
- `tap.go` / `tapdaemon.go` — the **API tap**: an opt-in local reverse proxy
  (`entire-tail tap start`, fixed `127.0.0.1:47391`) that agents launched from
  the tree are pointed at via `ANTHROPIC_BASE_URL`, so the assistant stream is
  visible as it streams. `tapdaemon.go` is the IO half (httputil.ReverseProxy,
  `FlushInterval:-1` so SSE chunks forward immediately; the tee sits in the
  response body's `Read` path — `tapTeeBody` — so the proxy stays
  byte-transparent). `tap.go` is the pure half: `tapParser` turns SSE frames into
  block-complete `tapEvent`s (text/thinking accumulated from deltas, tool_use
  input reassembled from `input_json_delta` fragments and dropped unless it
  parses), appended as NDJSON to
  `~/.claude/entire-tail/tap/sessions/<session-id>.ndjson`. Sessions need **no
  correlation heuristics** — every Claude Code request carries
  `x-claude-code-session-id` (and `metadata.user_id` repeats it), verified live.
  `tapWatcher` follows a sidecar with a byte offset like the transcript
  follower, starting at EOF (never replays history) and rebinding across a
  lineage flip. See the tap notes below for what it deliberately does NOT do.
- `panelink.go` / `panelinkd.go` / `panelink.py` — the **pane link** (opt-in,
  macOS/iTerm2): select a claude tab and the OTHER window switches to the tab
  holding its tail, and back the other way. For the layout the workspace never
  produces — agents as tabs of one window, tails as tabs of another — where the
  pair otherwise has to be re-aligned by hand on every switch. `panelink.go` is
  pure (registry, `linkPartners`, `linkScript`), `panelinkd.go` the daemon +
  `entire-tail link <start|install|uninstall|stop|status>`, `panelink.py` the
  embedded ~15-line watcher on iTerm2's `FocusMonitor` — the only event-driven
  route, since `it2api monitor-focus` awaits exactly ONE update and exits.
  Pairing is half-registered, half-discovered on purpose: each tail publishes
  the session it follows NOW to `link/panes/<iterm-uuid>.json` (its argv names
  an ancestor after a lineage fork, so only it can know), while claudes are
  re-resolved by the daemon every 5s with `nearby.go`'s join, so restarting
  claude in another tab re-pairs with no action from the tail. The daemon
  starts from the first tail and exits 60s after the last, so unlike the tap
  there's no LaunchAgent — a focus watcher is worthless without a tail
- `osarelay.go`: **every AppleScript call goes through `osaExec`, which hands it to the `serve` daemon over `~/.claude/entire-tail/serve/osa/osa.sock`.** macOS grants "control iTerm" per responsible process, and iTerm disclaims responsibility for what it launches, so `osascript` run from inside a Claude Code session is checked against the `claude` binary. Claude Code installs each update under a new versioned path, and macOS refuses it with -1743 without prompting or listing it under Automation (seen 2026-11-24: no toggle exists, `tccutil reset` fails). The daemon is the signed, stable `io.entire.entire-tail` launched by launchd, so its grant is asked for once and sticks. A daemon that can't be reached falls back to a local run; a daemon that took the script never does, since the script may already have typed into a pane. The relay is a Unix socket (dir 0700, socket 0600), never the HTTP port, because serve listens on every interface and AppleScript can `do shell script`. The daemon sets `osaLocalOnly` so it never relays to itself. `osaLocal`/`osaRelayDial` are seams.
- `serve.go` / `serve_api.go`: **`entire-tail serve`, the HTTP API for the phone app.** Spec: `docs/superpowers/specs/2026-11-13-phone-companion-design.md`. The phone reaches it as `tail.drjelly.org` (Traefik + Pocket ID, then Caddy adds `X-Entire-Tail-Secret`), so the server only checks that shared secret (`~/.claude/entire-tail/serve/secret`, 0600, constant-time compare); it never sees the user's login. Port 47392, the one after the tap's. It sends `Record`s as JSON (`apiRecord`, plus the source line's byte span and Slack mrkdwn on agent turns), not rendered text. `testdata/serve_contract.json` pins that JSON and the Swift app reads the same file, so regenerating it means changing both sides. Five things are load-bearing. (1) An API error line has `stop_reason: stop_sequence`, which the adapter reads as Done, so `recordsFromBytes` flags `isApiErrorMessage` lines itself and error outranks done. (2) Records from one transcript line share a span, and `pageRecords` never splits a line across pages. (3) `recordCache` parses each transcript once and extends it as the file grows; a truncated file resets it and the stream sends `reset`. (4) `keepAwake` holds `caffeinate -i -w <our pid>` only while a Claude session is live: the display still sleeps and the screen still locks, and a crash releases it. `serve awake [on|off]` (bare flips it) writes `serve/no-keep-awake`, and `serve awake home` adds the current router's MAC to `serve/home-gateways`; once that file exists, any other network means off. The daemon re-reads both every 5s tick, so neither needs a restart. The router MAC comes from configd's `NetworkSignature` (`scutil`), not `arp`: macOS Local Network privacy gives an unapproved binary an empty ARP table (measured: `arp -n` from a Go child said `no entry` while the shell saw the router), and SSIDs come back `<redacted>`. An unknown network (no signature) counts as away. (5) Install, load, unload and caffeinate are package vars (`serveAgentLoad`/`Unload`/`Wait`, `serveCaffeinate`), so tests never load a real agent or keep the Mac awake. Running sessions carry `tabColor` for the widget's badge (`serve_tabcolor.go`): AppleScript can't read a tab colour (the `tab.*` colour variables come back `missing value`), so the embedded `tabcolor.py` asks iTerm's Python API through `uv`, about a second, in the background with a 20s cache, never on a request. Only `newServer` gives it a runner, so tests never talk to iTerm. White and grey count as no colour, since the default profile has tab colour on and white. The write side is `serve_write.go`: send, answer and interrupt type into the session's own pane (its claude pid's `ITERM_SESSION_ID`, so never a pane we guessed), and new, resume and thread-open add a 3-pane tab to one "phone" window whose id is kept in `serve/phone-window` (gone → a new window). Verified live on 2026-11-13 against Claude Code: text then Enter after `delay 0.2` submits (in one burst Enter can read as part of a paste); a multi-line message goes as one bracketed paste; a digit answers a single-question card AND other numbered dialogs (the `/exit` "background work is running" menu took `1`); Esc stops a turn mid-reply. Control bytes are stripped from messages so the phone can't type Esc or Ctrl-C through `send`. The LaunchAgent's plist carries the installing shell's PATH, because launchd's default has no `~/.local/bin` and launched panes resolve `claude` through it. The daemon state file is keyed by port (`daemon-<port>.json`), so a second server on a test port can't clobber or delete the installed one's. `serveOsa` and `servePaneOf` are seams: a test must never type into a real pane
- `layout.go` / `layoutsnap.go` / `restore.go`: **`entire-tail restore`, rebuilding the tabs a reboot left idle.** iTerm restores every tab after a reboot but gives each restored pane a NEW session UUID (measured 2026-10-13: 298 pre-reboot pane-link files, 0 matching a live pane), so nothing keyed on the UUID survives, the pane-link registry included. Every running tail therefore saves the layout (`startLayoutSaver`, every 30s, one writer via a never-unlinked `flock`, plus a freshness check on the file mtime) to `layout/<boot-sec>/snapshot.json`: windows, tabs in order, each tab's agent + session id + cwd. Keyed by boot because iTerm reuses small window ids across boots. Pane roles come from `ps -A -o pid=,tty=,comm=` grouped by tty; sessions from `runningAgentPanes` (agent pane) or the pane-link registry (tail-only tab). Four things are load-bearing. (1) `layoutListScript` checks `application "iTerm2" is running` BEFORE `tell application "iTerm2"`, because the tell launches iTerm. (2) It uses `character id 9`, because inside the iTerm tell block `tab` is iTerm's tab class, not the tab character. (3) An empty listing or any IO failure writes nothing: on shutdown iTerm can quit before the tails, and an empty snapshot must never replace a good one. (4) Restore never types into a pane and never reuses a restored one: each saved window becomes a NEW window started with `command`s from `resumeWorkspaceLaunch`/`ampWorkspaceLaunch`, and it closes only windows where every pane is an idle shell, its own last, after a `y`. A `restored` marker stops a second run (`--force` overrides); `--dry-run` runs no osascript at all. Every IO step (`layoutOsa`, `layoutPS`, `layoutCwd`, `layoutAgents`, `layoutBoot`, `restoreOsa`, `restorePS`, `restoreOwnTTY`) is a package var so `go test` never touches iTerm
- `ios/`: **the phone app (Tail), SwiftUI.** See `ios/README.md`. `EntireTailKit` is a Swift package holding everything that isn't a view (wire models, API client, SSE, PKCE, transcript window, markdown blocks); its `swift test` decodes `testdata/serve_contract.json`, so the contract is checked from both sides. The Xcode project is generated (`xcodegen generate` from `ios/project.yml`) and not committed. Two things are load-bearing. (1) The SSE reader splits bytes itself (`LineSplitter`) instead of `URLSession.bytes.lines`, which drops blank lines, and a blank line is what ends an SSE event: with `.lines` every event waited for the next one. (2) The client never follows redirects (`NoRedirects`): oauth2-proxy answers an unauthenticated request with a 302 to its login page, which must surface as `.unauthorized`, not as HTML handed to the JSON decoder. DEBUG builds read `TAIL_DEV_URL`/`TAIL_DEV_SECRET` to talk to `serve` directly from the simulator

A complete agent source owns normalization, inventory and stable identity,
transcript files or snapshots, search, live activity, resume/fresh launch,
cache/offline behavior, and capability flags. Rendering remains shared.

## Things that are load-bearing (don't "clean up" without care)

- **The committed goldens are the rendering contract** (`testdata/*.golden`, via
  `TestGolden`). The box-header dash counts (`render.go`
  `userHdrBody`/`claudeHdrBody`), blank-line squeezing, and dot coloring are all
  load-bearing. Changing rendered bytes changes the goldens — regenerate them
  deliberately (`UPDATE_GOLDEN=1 go test -run TestGolden ./...`) and eyeball the
  diff, never blindly. (Bash byte-parity is no longer the contract — dots ride the
  agent turn, so the Go output intentionally diverges; see the divergence note.)
- **Tool rendering is a tristate** (`toolStyleKind`: `full`/`dots`/`hidden`),
  stored as an `atomic.Int32` so the keyboard goroutine can flip it live without
  racing the render goroutine. Same for the collapse threshold. The live loop is
  a single `select` on the render goroutine — keyboard only *signals*; it never
  renders (that's what keeps `-race` clean). Keep it that way.
- **`full` mode flattens Bash commands** to one line (newlines→spaces) and
  truncates to 120 runes — that's deliberate: long/badly-indented commands stay
  one predictable line instead of wrapping into scrollback garbage. Command
  output under `⎿` is shown in **full** (no truncation — "full means full").
- **Dots ride the agent turn (intentional divergence).** In `dots` mode the tool
  dots attach to the end of the agent's text line as a bracketed group (` [.]`
  growing to ` [.....]`) rather than a standalone line below it — short streaks no
  longer cost a whole extra row before the `⋯` marker. Mechanism: `body()` defers
  its final newline (`lineOpen`); the first dot of a streak opens a dim `[` (with a
  one-space join to an open body line; a fresh streak on an empty body starts the
  line, no leading space); `endLine()` writes the dim closing `]` + the owed newline
  before the next header/marker/block. The `*_dots` goldens were regenerated for
  this. Buffered renderers that `TrimRight` their output (`preview.go`, `focus.go`)
  must call `endLine()` after their emit loop or the trailing `]` is lost.
- **Subagent spawns + questions render for Claude and Amp, and intentionally diverge
  from the bash oracle.** `AskUserQuestion` renders as a bold bordered card (+ a
  one-shot bell, live only, deduped per question id via `seenQuestions`) and
  `Agent`/`Task` as a `⏺ ▸ agent:` marker — replacing the old markdown question
  the oracle emits. Both are always shown regardless of tool style — they're
  orchestration, not routine tool calls. Together with the dots divergence above,
  the Go renderer no longer matches the bash oracle in any mode, so
  `TestEquivalenceVsBash` (`RUN_ORACLE=1`) is retired to skips; the goldens +
  units are the gate.
- **The "done" signal is read, never inferred.** Claude's assistant records carry
  `message.stop_reason` on EVERY jsonl line of a message — `tool_use` while the
  agent keeps going, `end_turn` (rarely `stop_sequence`/`max_tokens`/`refusal`)
  when it hands control back. `claudeTurnDone` maps that to `Record.Done`, and
  `doneBanner` leads the closing message with a bright-green `✔ DONE — over to
  you`. Two traps the shape of the data sets: a **sidechain** record's `end_turn`
  is a *subagent* finishing (skipped via `isSidechain`), and a single message
  occasionally spans two text records that BOTH say `end_turn` — deduped by
  `message.id` in the adapter (within one line) and by `Renderer.lastDoneMsgID`
  (across lines, cleared in `reset()`). Do NOT reimplement this as "no tool call
  followed" — that isn't knowable until the next event lands, which is exactly
  the latency the marker exists to remove. Other agents never set `Done`, so the
  goldens for claude/codex/agy are untouched.
- **Not every `type:"user"` record is the user** (`tasknote.go`). Claude Code
  injects a background task's progress — a `Monitor` tick, a task ending — as a
  `user` record it wrote itself. Rendered as a USER turn that is worse than
  noise: a box header attributing to the human a task id, a temp output-file
  path, a pile of CI statuses, and an instruction addressed to the AGENT ("send a
  PushNotification if…"). The `<task-notification>` wrapper doesn't even survive
  to hint at what it is — **glamour eats it as an HTML tag**, so the guts spill
  out bare. `isTaskNote` classifies on `promptSource`/`origin.kind` (the payload
  tag is only a fallback for transcripts predating `origin`) → `KindTaskNote` →
  one dim `⧗` line. **`promptSource` is what decides, not the tag**: a human who
  pastes a notification is still a human (`TestIsTaskNote`). Two things in
  `taskNoteLine` are deliberate. (1) It keeps ONLY `<summary>` + `<event>` — ids,
  paths and the agent-directed instruction are plumbing, and the tests assert
  they never leak. (2) The **summary is budgeted separately** from the line
  (`taskNoteSummaryMaxRunes` vs `taskNoteMaxRunes`), because the summary is the
  Monitor's title repeated verbatim on every tick while the event is the only
  part that changed — budgeting the line as one string spends it on the title and
  elides the news (seen live: a title long enough to leave exactly one check
  visible). An empty result renders NOTHING rather than a bare marker.
- **Instant pending-prompt alert dedup** — the marker-file render path and the
  eventual JSONL card both compute the SAME `contentKey` (questions via
  `claudeParseQuestions`→`questionsContentKey`, permissions via sha256) so the
  JSONL card suppresses itself once the marker already showed it. Both derive the
  key independently from their respective payloads, which differ slightly (marker
  lacks `tool_use_id`, JSONL may have it), so a raw-byte hash would never match.
- **The tap renders exactly one thing, on purpose.** Measured, don't re-derive:
  Claude Code appends an assistant message's transcript records at
  `message_stop` — **~200ms** after the wire (proven with a `sleep 20` tool: text
  + tool_use hit disk 194ms after the wire while the tool still had 20s to run).
  So for ordinary turns the JSONL is already fast enough and the tap would only
  duplicate/race it. The ONE case it can't cover is `AskUserQuestion`: Claude
  Code withholds the **whole message** — preamble text included — until the user
  answers (verified on a real session: 35+ minutes, zero bytes written). Hence
  `tapPending` only fires for a message whose `stop_reason` is `tool_use` AND
  whose last block is `AskUserQuestion`, and `Renderer.tapPreamble` is the only
  tap render path. Do NOT "finish the job" by rendering all tap events — that
  turns the tap into a second competing transcript with no latency win.
- **Tap→JSONL dedup is exact, not fuzzy.** Both sides carry the provider ids, so
  `earlyTextKey` = message id + the block's exact text (`earlyShown`, consumed
  one-shot, cleared by `reset()`), and the question reuses the existing
  `questionsContentKey`. Don't swap either for a similarity/hash-of-nearby-content
  scheme: the wire text and the transcript text are byte-identical, and message
  ids keep two identical short texts in different messages from colliding.
- **…and it runs BOTH ways, because the tap doesn't always win the race.** The
  tick polls the transcript before the sidecar (`main.go`), so a message whose
  JSONL and tap bytes land together renders from the FILE and the tap event
  arrives second — and a suppression that only pointed tap→JSONL let it reprint.
  Seen live as one question card three deep (hook marker, then the transcript's
  redraw-under-its-preamble in `question()`, then the tap) with the preamble
  printed twice, a second apart — the tap's own wire timestamp is the tell,
  since it renders BELOW a header stamped later than itself. So `shownText`
  mirrors `earlyShown`: `rememberShownText` records the transcript's assistant
  bodies (scoped to one message id — the tap never lags further behind than the
  message it reports, so remembering more would grow with the session), and
  `tapPreamble` skips a block already on screen and returns early when
  `seenQuestions` already holds its `QID`. Both `question()` paths set that id,
  including the one that suppresses the card, which is what makes the guard
  cover "the marker drew it and the transcript confirmed it" too. Fixing this by
  reordering the tick instead would only narrow the window — the tap can lag by
  more than a tick — and the dedup has to hold either way.
- **The tap is opt-in AND fail-open, and that's a safety property.** A launched
  agent gets `ANTHROPIC_BASE_URL` only when `tapBaseURL` health-checks the daemon
  *and* the reply's pid matches the state file (so a stranger squatting the port
  is never trusted). No daemon → empty string → the launch command is
  byte-identical to the pre-tap one (`TestWorkspaceScriptsTapEnv`). The port is
  **fixed** because a session bakes the URL in at launch: restarting on a
  different port would break every live session, which is also why `tap install`
  writes a `KeepAlive` LaunchAgent. A daemon that dies mid-session still takes
  that session's API endpoint with it — the known, documented cost of routing.
- **happy DOES inherit the tap's `ANTHROPIC_BASE_URL`** — verified live (`happy -p`
  through the daemon produced a routed session). Worth stating because happy
  advertises `--claude-env ANTHROPIC_BASE_URL=…` for custom endpoints, which
  reads like ambient env gets scrubbed the way `--session-id` is (see the
  `--session-id` trap above). It isn't: a plain env assignment reaches the claude
  happy spawns, so `tapEnvPrefix` needs no happy-specific branch. If a future
  happy sandbox starts filtering env, `--claude-env` is the escape hatch — but
  don't add it speculatively.
- **Routing through the tap CHANGES how Claude Code composes requests, and one
  env var undoes it.** Setting `ANTHROPIC_BASE_URL` to anything that isn't a
  first-party Anthropic host makes Claude Code **disable tool search** — it stops
  deferring MCP tool schemas behind `tool_reference` blocks and ships every schema
  inline, because it can't know a gateway forwards those blocks. On a machine with
  a large MCP fleet that is the difference between a normal prompt and **"Prompt is
  too long" on the second turn of a fresh session** (hit live, twice). Claude
  Code's own `--debug api` log states it: `[ToolSearch:optimistic] disabled:
  ANTHROPIC_BASE_URL=… is not a first-party Anthropic host. Set
  ENABLE_TOOL_SEARCH=true …`. Hence `tapEnvPrefix` always emits
  `ENABLE_TOOL_SEARCH=true` beside the base URL (verified to restore the
  first-party decision exactly: `mode=tst, ENABLE_TOOL_SEARCH=true, result=true`).
  Do NOT drop it, and when debugging anything context-shaped under the tap, diff
  `--debug api` logs with and without the base URL before suspecting the proxy
  itself — the proxy is byte-transparent; the CLIENT behaves differently.
- **`install-tap.sh` / `disable-tap.sh` + `tap install|uninstall` own the launchd
  lifecycle**, and two things there are load-bearing. (1) The plist must be pinned
  to a STABLE binary: it outlives the shell that wrote it, so a path under
  `.claude/worktrees/` or `/tmp` yields a daemon that silently stops returning
  once that path goes (`looksEphemeralBinary` warns, `tapAgentBinary` prefers the
  installed `entire-tail` on PATH, `--binary` overrides). (2) `tap install` loads
  the agent and then **waits for a real health check** before claiming success —
  reporting "installed" for a dead agent is worse than failing. The three
  side-effecting steps go through `tapAgentLoad`/`tapAgentUnload`/`tapAgentWait`
  package vars ONLY so tests can stub them: an earlier version bootstrapped a real
  KeepAlive agent pointing at the test binary during `go test`, i.e. a respawn
  loop in the developer's launchd. Never call `launchctl*` directly from a test path.
- **The tap daemon must never log or persist headers** — they carry the auth
  token. Only method/path/status and the assistant stream (which the transcript
  already stores in plaintext) are recorded; `TestTapHandlerTeesStreamAndPreservesBytes`
  asserts a token never reaches the sidecar.
- **The activity table describes ONE daemon's lifetime.** `runTapDaemon` clears
  `active.json` at start, because the tracker's in-memory map begins empty: a
  leftover file would have the tree reporting activity this daemon never saw
  (caught live — a 43-minute-old entry surviving a restart, still inside the
  15-minute live window when it was written). If the daemon is up, the table is a
  fact; if it's down, the table is simply absent. Don't "preserve history" across
  restarts here — the whole value of this signal is that it's observed, not
  remembered.
- **`applyTapActivity` is strictly additive.** The tap knows *which* session is
  generating (`in_flight`), which `liveCwds` (pgrep+lsof) fundamentally cannot —
  it sees a claude process in a folder but not which transcript it's writing, so
  `buildClaudeTree` guesses "the newest N". The overlay promotes what the tap
  confirms (and adds the `◉` glyph) but never clears a marker for a session it
  hasn't heard from: no recent API traffic means the agent is waiting on its
  human, not that the pane is gone.
- **The pane link never takes focus, and that is the only reason it can run by
  itself.** Measured on iTerm2 3.6.11: selecting a tab in a window that is NOT
  the current one leaves `current window` and `current session` untouched. So
  there is no way for the two windows to bounce focus off each other and no
  suppression window is needed — but it also means a `select tab` cannot stand
  in for a click when TESTING (it fires no focus event; focus the window first,
  which cost one wrong "the reverse direction is broken" reading). Nothing here
  may ever activate an app, raise a window, or move focus. The same-window skip
  is load-bearing too: two panes of one window can't both be shown, so
  switching would drag the user off the tab they just picked — which is exactly
  what makes the 3-pane workspace a no-op rather than a special case. Placement
  comes from the LIVE tree, never from `ITERM_SESSION_ID`'s `wNtN` prefix: a
  process's env can't be rewritten, so that prefix names the window/tab the
  session was BORN in. Confirmed on real data — a claude reporting `w0t4p0` was
  sitting in tab 3, another reporting `w0t3p0` in tab 4.
- **Two things about the pane link's setup, both learned by shipping them
  wrong.** (1) **A daemon that is RUNNING is not one that is CONNECTED.** With
  iTerm's API off the watcher child starts, fails to connect and dies, every 2s
  — and the first `link install` cheerfully printed `watching (pid 26120)` at
  it. The child now announces `!ready` on a live connection and install waits
  for THAT, not for a pid (`paneLinkLabel`, `TestPaneLinkLabel`). Same lesson as
  `tap install`, re-learned because "the process exists" is such an easy thing
  to check. (2) **iTerm's Python API is OFF by default** (`EnableAPIServer`
  absent = off; the `iterm2-daemon-1.socket` in the support dir is iTermServer's
  session-restore socket, NOT the API's — don't read it as evidence the API is
  up). It's checked before anything is built and reported with the exact
  setting to tick, and deliberately never flipped for the user: the preference
  is read at launch, so applying it means restarting iTerm and taking every
  running session with it.
- **A finished worktree's sessions still group under their repo.** `repoForCwd`
  asks git for the cwd's `origin`, and git cannot answer for a directory that no
  longer exists — which is the NORMAL end state of a worktree (its dir is deleted
  once the work merges). Every finished worktree therefore used to fall through to
  the `tildify(cwd)` fallback and show as its own orphan group right beside the
  repo group its sessions belong in. `worktreeParent` recovers the checkout from
  the path instead of from git (`<checkout>/.claude/worktrees/<name>`, stripped at
  the FIRST marker so a session run in a *subdirectory* of a worktree also
  resolves), and `repoForCwd` retries the origin lookup there. Pure string work on
  purpose: it has to keep working for a path that's gone, which is exactly when
  it's needed. The knock-on is in `mergeEntire`'s `add` — a group's newest session
  is now often one whose dir was deleted, so `g.Dir` (the `n` target) only accepts
  a cwd that `isDir()`, or `n` would cd into nothing. `TestWorktreeParent`,
  `TestMergeEntireSkipsDeadDirsForNewSessions`. Note this is the DEFAULT
  repo-grouped tree only; `--local` groups by folder path by design and still
  shows worktree paths as their own rows.
- **The pending hooks and the tap are already account-agnostic — verified, not
  assumed.** The hook script writes `$HOME/.claude/entire-tail/pending`
  (`hooks/entire-tail-pending.sh`), keyed on HOME rather than
  `$CLAUDE_CONFIG_DIR`, and `~/.claude-personal/settings.json` is a symlink to
  the work one, so a personal session's prompts already produce markers with no
  profile-specific code. Same for `tapDir`. One thing that could have broken
  this and doesn't: `hookinstall.go` writes settings with `os.WriteFile`, an
  in-place truncate that follows the symlink — a temp-file+rename would replace
  the symlink with a real file and silently fork the two accounts' configs (the
  exact hazard `setup-claude-personal.sh`'s README warns about). Don't
  "modernize" that write to an atomic rename without handling the symlink.
- **Two settings the panel shows aren't remembered, and that's deliberate.**
  `bodies` (the `m` mrkdwn view) is a mode you flip to copy something out, not a
  preference: persisting it would mean opening tomorrow's session to raw mrkdwn,
  which reads as a broken renderer rather than a setting you chose. `wrap`
  joined it after a spell of being saved: a wrap turned on from the panel to
  read one session came back pinned on the next, and with the default
  documented as off that read as "wrap won't turn off" (2026-10-15, a
  `"wrap": true` written by the panel two hours earlier). `savedPrefs` has no
  field for it, so an old file's `wrap` key is ignored on load and dropped by
  the next `rememberPref` rewrite (`TestWrapIsNeverASavedPreference`); `--wrap`
  and `ENTIRE_TAIL_NO_WRAP` still work for a run. Both rows say so
  (`· this session only`). Everything else the panel changes goes through
  `rememberPref`.
- **This is the first feature that writes global config** (`~/.claude/settings.json`),
  opt-in and reversible. `shouldOfferHookInstall` gates the offer so it fires
  only on a fresh interactive Claude run with no explicit flags; `--no-hook-install`
  suppresses it, and the choice is remembered in `~/.claude/entire-tail/hook-choice`
  so the user is never nagged again. The hook script itself is embedded in the
  binary and installed atomically.
- **The mrkdwn conversion targets the Slack COMPOSER, not the Web API**, and
  that inverts two rules the Slack docs state. (1) **No HTML escaping** —
  `&amp;`/`&lt;` are how the API accepts `&`/`<`; pasted into the message box
  they show as the literal five characters. (2) **Never `<url|text>`** — that
  form is parsed for API-posted messages, but a user-typed `<` is escaped
  server-side, so it renders literally; markdown's own `[text](url)` is passed
  through instead, which the composer understands (the URL is held out of the
  emphasis passes so a path with `__` isn't eaten; the label still converts).
  `TestToSlackMrkdwnAvoidsAPIOnlyForms` pins both.
  **Code is passed through byte-for-byte** (fences keep their fence, minus the
  language tag mrkdwn ignores): the reason to copy a command is that it still
  runs when pasted, so nothing inside a fence or backticks may be rewritten.
  **Every ``` gets its own line** — Slack renders a one-line ```` ```code````
  ```` as literal backticks, so a one-line fence is split into three
  (`TestToSlackMrkdwnSplitsOneLineFence`; an earlier version dropped the body).
- **A table that FITS is padded and fenced; a wider one collapses into blocks**
  (`mdtable.go`). Slack renders no tables, so the fallback is a code fence —
  monospaced, so the columns line up — but that only pays off if they're aligned,
  and a source table almost never is (`|---|---|` with cells of whatever width
  the content happened to be). So `formatMDTable` re-pads the cells, keeping the
  `:` alignment markers and measuring in DISPLAY columns (`runewidth`, not rune
  count — a CJK glyph or an emoji is two cells in that box and counting it as one
  puts everything after it out by one). Only the whitespace BETWEEN cells is
  touched; cell content is copied byte-for-byte, so a command in a cell still
  runs when it's pasted out, and the fence is one entire-tail opened rather than
  one the author wrote, so there's no authored formatting to preserve.
  Because the layout is now measured rather than guessed, the switch to blocks is
  the laid-out width (`tableMaxWidth`, 80) rather than Claude's own "seven
  columns or a twenty-character cell" — that rule of thumb is a proxy for width
  used by something that hasn't laid the table out yet, and it explodes a
  three-column table with a long path in it that pads to 70 columns and reads
  fine. Past the budget `tableBlocks` transposes the table into one block per row.
  A row with MORE cells than the header makes BOTH decline (`parseMDTable`
  returns not-ok) and the rows go through exactly as they came: GFM says to
  ignore the extras, but these two paths rewrite the table on its way to
  someone's clipboard, and silently dropping their data there is not the same
  thing as not rendering it. Three of the five rules are exact (first
  column is the heading; column names restated inline in the body; a column
  constant across every row hoisted above the blocks and dropped from them) and
  two are approximations of a judgement a converter can't make. **Rule 2** ("the
  columns you'd filter on join the heading, unlabelled") is `headingExtras`:
  short, REPEATING (strictly fewer distinct values than rows — with two or three
  rows every column trivially has few, so a small table gets a bare heading
  rather than a guessed one) and starting with a LETTER, because a bare `6` or
  `500m` in a heading is a riddle where `prod` and `us-east-1` read fine.
  **Rule 3** ("related columns share a line") is genuinely semantic — nothing
  here knows CPU belongs with memory — so `packFields` fills lines to a width
  budget instead: different grouping, same effect of three lines rather than
  seven. The heading uses `boldCell`, which does NOT re-bold a key that already
  carries emphasis: `**a**` converts to `*a*`, and another pair around that is
  `**a**` again, which mrkdwn shows as literal asterisks. This is **mrkdwn-only**
  — the terminal keeps glamour's box-drawn table, which is what a monospaced
  pane is for, so no golden moves.
- **`clipboardWrite` is a package var so tests can stub it.** The real path runs
  `pbcopy`; a test that exercised it would silently replace whatever the
  developer had on their clipboard. Same rule as the `launchctl` stubs — a
  `go test` must not touch the machine's real state.
- **Every re-render prints the WHOLE transcript.** `rerender(banner)` renders the
  transcript into a buffer — the renderer's state (turn boundaries, dot streaks,
  the yank buffer) must see every record either way — and prints all of it.
  A toggle and `r` differ only in that the toggle changes a setting first.
  This has been round the houses twice, so don't re-derive it:
  it originally capped a toggle at one screenful (`keep`, terminal height minus
  two) on the theory that dumping a session on every keypress buries the screen.
  That produced two complaints in a row. First, uncollapsing showed nothing —
  what `c` reveals is text that was HIDDEN, and the big paste is usually the
  message that opened the session, hundreds of lines above the fold, so the key
  read as dead; that was patched with a `collapseKeep` special case. Then the
  partial copies themselves: scroll up out of a screenful-sized re-render and
  you are back in the stale copy with no seam to tell you where the boundary
  was. The verdict was "just make it re-render the whole history, it's not that
  slow" — so the cap, `collapseKeep`, `screenful()`, the
  `· showing the last N lines (r for all)` suffix and `tailLinesOf` are all
  gone. The cost is real (a long session reprints in full on every keypress) and
  it was accepted knowingly; the win is that scrollback always holds one
  complete transcript in the settings you just chose.
  **That last sentence only became TRUE once `rerenderPrefix` wiped the old copy
  first** (round three). A complete copy appended below an equally complete copy
  is not a re-render, it is a duplicate: every `c`/`t`/`T`/`w`/`r` press stacked
  another full transcript underneath the last, and scrolling up walked back
  through every stale variant of the session — reported as "I expect collapse to
  rerender not duplicate". So a re-render now sends `ESC [ H`, `ESC [ 2 J` and
  `ESC [ 3 J` before reprinting. All three are load-bearing: without the
  scrollback erase (`3J`) the stale copies are simply one screen up, which is the
  whole complaint. Wiping is safe **precisely because the copy is complete** —
  the only thing a clear can destroy is output this very call is about to
  reprint, so the cap that was removed above is also what makes this possible.
  Two more: it is a **tty-only** prefix (a pipe gets "", so the goldens and every
  `--no-pick` run are byte-identical — the `wrapWidth` rule again).
  The collapse marker's wording is `Renderer.collapseHint`, chosen in `run`
  before backfill (so the whole screen agrees): `press c to expand` on a
  terminal, and the flag on a pipe — which is what the goldens pin.
- **Word wrap is OFF by default, and when turned on (`--wrap`, `w`, the `?`
  panel; never a saved pref) it applies only to a tty.** It was on by default
  from #60 until the default was flipped back: drag-select copying whole
  paragraphs won over
  word-boundary breaks. `wrapOff` in the live loop starts from `cfg.NoWrap` and
  is the ONLY thing the `w`/panel/resize paths read; it used to be ORed with
  `cfg.NoWrap`, which meant `w` could never turn wrap on once config said off.
  The tty-only half is load-bearing. `wrapWidth` (main.go) returns 0 unless stdout is a char
  device, so piped runs and the whole golden suite render exactly as they did
  before wrap existed; that's the only reason turning wrap on didn't rewrite
  every `testdata/*.golden`. On a tty it's `wrapWidthFor` = terminal width **minus
  one**: a line that fills the final column makes the terminal wrap the cursor
  itself, which reads as a phantom blank line after every full paragraph.
  Wrap was off entirely until #60, for a reason that's now paid for rather than
  gone: with `WithWordWrap(0)` a paragraph is ONE logical line, so the terminal
  reflows it free on resize *and* rejoins its own soft wraps on copy — a mouse
  drag-select gets an unbroken paragraph. Wrapping gives both of those up. The
  reflow is bought back by `setWrap` + a re-render on SIGWINCH (below); the copy
  is not buyable at all — a terminal has no "display but don't select" attribute,
  so any break we emit is a real newline in the clipboard. `y`/`m` are unaffected
  (they convert from raw markdown, never the screen), and `--no-wrap` restores
  the old behaviour for a session where drag-select matters more than legibility.
  The reason wrap went on: the terminal's own soft wrap breaks at the column
  edge, splitting words in half.
- **We wrap, glamour doesn't** (`wraptext.go`). Glamour is ALWAYS built with
  `WithWordWrap(0)` and `newGlamour` runs `wrapANSI` over its output when
  `wrap > 0`. Glamour wraps through muesli/reflow v0.3.0, whose `wordwrap` writes
  a breakpoint rune (`-`) straight to the buffer **without counting it**
  (`inGroup(w.Breakpoints, c)`), so every hyphen on a line buys a free column,
  the line overshoots the limit, and a later stage snaps the overshoot off as a
  stub. On screen that was a full line, then a ONE-WORD line, then the rest of
  the paragraph — constantly, because hyphens are everywhere in this text (flag
  names, repo names, `op://` paths). Don't "simplify" back to `WithWordWrap(wrap)`
  without checking `wordwrap.String("a-b …", n)` still overshoots `n`.
  Three things fall out of owning the wrap, and each is deliberate:
  **(1) no padding.** Glamour right-pads every line out to the width only when a
  width is set; at 0 it pads nothing, so the pad-trimming pass this replaced
  (`trimWrapPad` + its `setsBackground` guard) is gone. That guard was documented
  as inert and wasn't: the theme's inline-code style sets a background
  (`48;2;22;22;30`), so any line with a code span kept its pad — trailing spaces
  into the clipboard, and the dot streak riding the turn pushed off the edge.
  **(2) breaks land between words only.** A token wider than the column overflows
  and the terminal soft-wraps it, so a URL or a shell command still pastes as one
  piece; reflow broke at hyphens, which cut `op://…/agent-token-elastic-ci-stack-`
  in half. **(3) continuations get the right prefix** (`splitLinePrefix`): a block
  quote repeats its `│ ` bar, a list item indents under its own text, and a line
  carrying box-drawing runes (a table row, a rule) is passed through untouched
  because it's laid out by column and a re-wrap would shred it.
  `wrapANSI` is pure and unit-tested; it runs only when `wrap > 0`, which is what
  keeps every golden byte-identical.
- **The resize re-render is debounced, and only on a width change.** SIGWINCH
  fires continuously while a window edge is dragged, and printed lines can't be
  rewrapped in place — the only way to apply a new width is to re-render, which
  costs a full transcript walk. So the winch case just records the time, and the ticker performs the
  re-wrap once the signals have been quiet for `winchSettle` (300ms — longer than
  `pollInterval`, so a drag still in flight always pushes it out another tick).
  `setWrap` returns whether the WIDTH actually moved, so dragging the bottom edge
  costs nothing. A glamour rebuild failure leaves the old width in place: a
  resize must never be able to break rendering.
- **The alt-screen overlays (`focus.go`, `preview.go`) stay at wrap 0** on
  purpose. They clip lines to the pane with `truncVisible` at draw time and
  re-measure every frame, so a width baked into the rendered buffer would go
  stale the moment the window resized mid-view. Making them wrap means moving the
  re-render inside their key loops too — a separate change.
- **The box headers don't wrap.** `userHdrBody`/`claudeHdrBody` are fixed-width
  strings whose dash counts the goldens pin, so they stay 51 columns regardless
  of the wrap width (and overflow a terminal narrower than that, as they always
  have). Wrapping applies to bodies, not chrome.
- Themes are pairs under `themes/<name>.{json,sh}`, embedded via `go:embed`. The
  `.json` is the glamour style; the `.sh` holds `THEME_*_ANSI` box/timestamp
  colors (parsed directly — we do **not** shell out to bash). Chroma is strict:
  every 6-char hex in the JSON must be `#`-prefixed.

## Conventions

- Tests are non-negotiable: golden files for render output + unit tests for pure
  functions. Run the full suite (and `-race`) before presenting.
- **No runtime dependencies** beyond the binary. The picker *optionally* uses
  `pgrep`+`lsof` if present; never make them required.
- Reasoning/"thinking" blocks lower to `KindThinking` for every agent (agy
  `PLANNER_RESPONSE.thinking`, Claude/Amp `thinking` blocks, Codex `reasoning`
  summaries). Rendered dimmed by default, toggled live with `h` ("hmm"),
  `--thinking`/`--no-thinking`, `ENTIRE_TAIL_THINKING`, or the `?` panel;
  excluded from yank, DONE, search, and trail-mention scans.
- Per the global workflow: fresh branch per change, PR with thorough description,
  code review + security review before merge. Don't push straight to `main`.

## Pointers

- `README.md` — the user-facing manual (flags, themes, picker, tool styles).
- `entire-tail.bash` — the original; the oracle for parity tests, not shipped.
- `testdata/` — synthetic fixtures + `*.golden` expected output.
- agent-planner plan **CT-2** ("Investigate rewriting from bash to golang") —
  the rewrite investigation, the GO decision, and per-PR notes.
