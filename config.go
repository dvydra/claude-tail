package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Config holds the resolved (env + flags) settings as raw strings; typed
// validation happens in main once the session is known.
type Config struct {
	Positional       []string // bare args: one session file to tail, else (joined) a search query
	Agent            string   // auto|claude|amp|codex|agy
	Theme            string
	Backfill         string
	GlowStyle        string
	ToolStyle        string // none|dots|lines
	Collapse         string
	Thinking         bool   // default true; --no-thinking clears it. Render model thinking/reasoning blocks
	Pick             string // auto|always|never
	Days             string // window for the session tree (empty = per-mode default)
	List             bool   // --list: static ls-style dump instead of the TUI
	Live             bool   // --live: running Claude and Amp sessions from their activity sources
	Local            bool   // --local: local Claude plus cached Amp, folder-grouped (no network)
	Cloud            bool   // --cloud: refresh entire's cloud metadata (slow) then enrich
	Search           string // --search: content-search sessions, ranked by relevance
	WaitNew          bool   // --wait-new: block until a new Claude session, Amp thread or Codex rollout appears in $PWD
	FollowSession    string // --follow-session <id>: follow a Claude UUID or Amp T- id
	MarkContinuation bool   // --mark-continuation: at a Claude lineage flip, write a forward-pointer record into the stopped file
	NoHookInstall    bool   // --no-hook-install: suppress the first-run pending-hook offer
	ClaudeBin        string // --claude-bin: the binary the workspace panes + handover launch
	ClaudeBinSet     bool   // ClaudeBin came from a flag/env, not the built-in default
	NoTap            bool   // --no-tap: ignore the API-stream tap even when its daemon is up
	NoTrails         bool   // --no-trails / ENTIRE_TAIL_NO_TRAILS: no trail status lines
	NoTrailFYI       bool   // --no-trail-fyi / ENTIRE_TAIL_NO_TRAIL_FYI: don't tell the busy Claude about trail changes
	NoPaneLink       bool   // --no-pane-link: never register this pane, never offer the iTerm tab link
	NoWrap           bool   // default; --wrap clears it. Don't wrap bodies; let the terminal soft-wrap (clean drag-select copy)
	TapArgs          []string
	LinkArgs         []string
	ServeArgs        []string
	WTFArgs          []string
	TrailsArgs       []string
	ThreadsArgs      []string
	DeploysArgs      []string
	RestoreArgs      []string
}

// The workspace panes and `handover` launch an agent; which binary that is is a
// preference. **Plain `claude` is the default.**
//
// happy was the default (PR #47) and lost the job: on a fresh `n` workspace it
// gave you a session that was already at its context limit. It drops
// `--session-id` (see pinsSessionID) and its spawn only ever pushes `--resume`,
// so "start a new session here" became "resume something", and the very first
// turn died with "Context limit reached · /compact or /clear to continue".
//
// Defaulting to `claude` also restores the pinned-id contract the fresh
// workspace wants: both panes agree on one `--session-id` up front instead of
// falling back to the racy `--wait-new` newest-file heuristic.
//
// happy stays available via `--claude-bin happy` / ENTIRE_TAIL_CLAUDE_BIN — it
// still writes the same ~/.claude transcripts, so everything downstream (tail,
// lineage, tap, goldens) works either way.
const (
	defaultClaudeBin  = "claude"
	fallbackClaudeBin = "claude"
)

// Action is what the parsed CLI asks for beyond a normal run.
type Action int

const (
	ActionRun Action = iota
	ActionHelp
	ActionVersion
	ActionListThemes
	ActionList           // static session-tree dump (--list)
	ActionHandover       // `entire-tail handover`: generate session handover docs
	ActionInstallHooks   // `entire-tail install-hooks`
	ActionUninstallHooks // `entire-tail uninstall-hooks`
	ActionTap            // `entire-tail tap <start|status|stop|install|uninstall>`
	ActionLink           // `entire-tail link <start|install|uninstall|stop|status>`
	ActionServe          // `entire-tail serve <start|status|secret|install|uninstall>`
	ActionWTF            // `entire-tail wtf`: today's session dashboard
	ActionTrails         // `entire-tail trails`: trail-first today view
	ActionThreads        // `entire-tail threads`: agent-facing thread commands
	ActionDeploys        // `entire-tail deploys`: where a commit is pinned in fleet
	ActionRestore        // `entire-tail restore`: rebuild pre-reboot iTerm tabs
)

// envTrue reports whether an env var holds a truthy value (1/true/yes/on),
// case-insensitively. Empty or anything else is false.
func envTrue(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// firstNonEmpty returns the first non-empty value (matching bash ${A:-${B:-c}},
// which treats an empty env var as unset).
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// defaultConfig applies the env-var defaults, with the panel's saved
// preferences (prefs.go) slotted in below env and above the built-ins — a
// preference is what you want when you haven't said otherwise, and an env var
// or a flag IS saying otherwise. Pass the zero savedPrefs for "none saved".
// ENTIRE_TAIL_* is canonical; CLAUDE_TAIL_* is honored as a back-compat
// fallback where the bash version did.
func defaultConfig(getenv func(string) string, prefs savedPrefs) Config {
	c := Config{
		Agent:            firstNonEmpty(getenv("ENTIRE_TAIL_AGENT"), "auto"),
		Theme:            firstNonEmpty(getenv("ENTIRE_TAIL_THEME"), getenv("CLAUDE_TAIL_THEME"), prefs.Theme, "tokyo-night"),
		Backfill:         firstNonEmpty(getenv("ENTIRE_TAIL_BACKFILL"), getenv("CLAUDE_TAIL_BACKFILL"), "all"),
		GlowStyle:        getenv("GLOW_STYLE"),
		ToolStyle:        firstNonEmpty(getenv("ENTIRE_TAIL_TOOL_STYLE"), getenv("CLAUDE_TAIL_TOOL_STYLE"), prefs.ToolStyle, "dots"),
		Collapse:         firstNonEmpty(getenv("ENTIRE_TAIL_COLLAPSE"), prefs.Collapse, "5"),
		Thinking:         prefBool(getenv("ENTIRE_TAIL_THINKING"), prefs.Thinking, true),
		Pick:             firstNonEmpty(getenv("ENTIRE_TAIL_PICK"), "auto"),
		Days:             getenv("ENTIRE_TAIL_DAYS"),
		MarkContinuation: envTrue(getenv("ENTIRE_TAIL_MARK_CONTINUATION")),
		NoTrails:         envTrue(getenv("ENTIRE_TAIL_NO_TRAILS")),
		NoTrailFYI:       envTrue(getenv("ENTIRE_TAIL_NO_TRAIL_FYI")),
		// Wrap has no saved preference (see savedPrefs): flag, env, or the
		// built-in default, which is OFF so a drag-select copies whole
		// paragraphs.
		NoWrap:       prefBool(getenv("ENTIRE_TAIL_NO_WRAP"), nil, true),
		ClaudeBin:    firstNonEmpty(getenv("ENTIRE_TAIL_CLAUDE_BIN"), defaultClaudeBin),
		ClaudeBinSet: getenv("ENTIRE_TAIL_CLAUDE_BIN") != "",
	}
	c.Collapse = normalizeCollapseWord(c.Collapse)
	c.Pick = normalizePickWord(c.Pick)
	return c
}

// resolveClaudeBin picks the binary the workspace panes (and handover) launch,
// falling back to `claude` when the preferred one isn't installed. An EXPLICIT
// choice that's missing warns — a typo'd preference must not silently launch
// something else — while the built-in default falling back is silent, since the
// user never asked for it.
func resolveClaudeBin(c Config, lookPath func(string) (string, error), warn io.Writer) string {
	bin := firstNonEmpty(c.ClaudeBin, defaultClaudeBin)
	if _, err := lookPath(bin); err == nil {
		return bin
	}
	if bin == fallbackClaudeBin {
		return bin // nothing better to fall back to
	}
	if _, err := lookPath(fallbackClaudeBin); err != nil {
		return bin // neither is installed — keep the ask and let the pane report it
	}
	if c.ClaudeBinSet {
		fmt.Fprintf(warn, "entire-tail: %q is not on PATH — launching %q instead\n", bin, fallbackClaudeBin)
	}
	return fallbackClaudeBin
}

// normalizeCollapseWord maps the off-synonyms to "0" (the bash COLLAPSE case).
func normalizeCollapseWord(s string) string {
	switch s {
	case "off", "none", "false", "no", "OFF", "NONE":
		return "0"
	}
	return s
}

// normalizePickWord maps pick synonyms to never/always (the bash PICK case).
func normalizePickWord(s string) string {
	switch s {
	case "off", "none", "false", "no", "OFF", "NONE", "never":
		return "never"
	case "on", "yes", "true", "always":
		return "always"
	}
	return s
}

// parseCLI applies the saved preferences and env defaults, then walks args, with
// flags overriding both.
func parseCLI(args []string, getenv func(string) string, prefs savedPrefs) (Config, Action, error) {
	c := defaultConfig(getenv, prefs)

	if len(args) > 0 && args[0] == "handover" {
		return c, ActionHandover, nil
	}
	if len(args) > 0 && args[0] == "tap" {
		c.TapArgs = args[1:]
		return c, ActionTap, nil
	}
	if len(args) > 0 && args[0] == "link" {
		c.LinkArgs = args[1:]
		return c, ActionLink, nil
	}
	if len(args) > 0 && args[0] == "serve" {
		c.ServeArgs = append([]string(nil), args[1:]...)
		return c, ActionServe, nil
	}
	if len(args) > 0 && args[0] == "wtf" {
		c.WTFArgs = append([]string(nil), args[1:]...)
		return c, ActionWTF, nil
	}
	if len(args) > 0 && args[0] == "trails" {
		c.TrailsArgs = append([]string(nil), args[1:]...)
		return c, ActionTrails, nil
	}
	if len(args) > 0 && args[0] == "threads" {
		c.ThreadsArgs = append([]string(nil), args[1:]...)
		return c, ActionThreads, nil
	}
	if len(args) > 0 && args[0] == "deploys" {
		c.DeploysArgs = append([]string(nil), args[1:]...)
		return c, ActionDeploys, nil
	}
	if len(args) > 0 && args[0] == "restore" {
		c.RestoreArgs = append([]string(nil), args[1:]...)
		return c, ActionRestore, nil
	}
	if len(args) > 0 && args[0] == "install-hooks" {
		return c, ActionInstallHooks, nil
	}
	if len(args) > 0 && args[0] == "uninstall-hooks" {
		return c, ActionUninstallHooks, nil
	}

	needValue := func(i int, flag string) (string, error) {
		if i+1 >= len(args) || args[i+1] == "" {
			return "", fmt.Errorf("option %s requires a value (try --help)", flag)
		}
		return args[i+1], nil
	}

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-a" || a == "--agent":
			v, err := needValue(i, a)
			if err != nil {
				return c, ActionRun, err
			}
			c.Agent = v
			i++
		case strings.HasPrefix(a, "--agent="):
			c.Agent = strings.TrimPrefix(a, "--agent=")
		case a == "-t" || a == "--theme":
			v, err := needValue(i, a)
			if err != nil {
				return c, ActionRun, err
			}
			c.Theme = v
			i++
		case strings.HasPrefix(a, "--theme="):
			c.Theme = strings.TrimPrefix(a, "--theme=")
		case a == "-b" || a == "--backfill":
			v, err := needValue(i, a)
			if err != nil {
				return c, ActionRun, err
			}
			c.Backfill = v
			i++
		case strings.HasPrefix(a, "--backfill="):
			c.Backfill = strings.TrimPrefix(a, "--backfill=")
		case a == "--no-backfill":
			c.Backfill = "0"
		case a == "-s" || a == "--style":
			v, err := needValue(i, a)
			if err != nil {
				return c, ActionRun, err
			}
			c.GlowStyle = v
			i++
		case strings.HasPrefix(a, "--style="):
			c.GlowStyle = strings.TrimPrefix(a, "--style=")
		case a == "--tool-style":
			v, err := needValue(i, a)
			if err != nil {
				return c, ActionRun, err
			}
			c.ToolStyle = v
			i++
		case strings.HasPrefix(a, "--tool-style="):
			c.ToolStyle = strings.TrimPrefix(a, "--tool-style=")
		case a == "--no-compact-tools":
			c.ToolStyle = "lines"
		case a == "-c" || a == "--collapse":
			v, err := needValue(i, a)
			if err != nil {
				return c, ActionRun, err
			}
			c.Collapse = v
			i++
		case strings.HasPrefix(a, "--collapse="):
			c.Collapse = strings.TrimPrefix(a, "--collapse=")
		case a == "--no-collapse":
			c.Collapse = "0"
		case a == "--thinking":
			c.Thinking = true
		case a == "--no-thinking":
			c.Thinking = false
		case a == "-p" || a == "--pick":
			c.Pick = "always"
		case a == "--no-pick":
			c.Pick = "never"
		case a == "--days":
			v, err := needValue(i, a)
			if err != nil {
				return c, ActionRun, err
			}
			c.Days = v
			i++
		case strings.HasPrefix(a, "--days="):
			c.Days = strings.TrimPrefix(a, "--days=")
		case a == "-L" || a == "--list":
			c.List = true
		case a == "--live":
			c.Live = true
		case a == "--local":
			c.Local = true
		case a == "--cloud":
			c.Cloud = true
		case a == "--wait-new":
			c.WaitNew = true
		case a == "--follow-session":
			v, err := needValue(i, a)
			if err != nil {
				return c, ActionRun, err
			}
			c.FollowSession = v
			i++
		case strings.HasPrefix(a, "--follow-session="):
			c.FollowSession = strings.TrimPrefix(a, "--follow-session=")
		case a == "--mark-continuation":
			c.MarkContinuation = true
		case a == "--no-mark-continuation":
			c.MarkContinuation = false
		case a == "--no-hook-install":
			c.NoHookInstall = true
		case a == "--no-tap":
			c.NoTap = true
		case a == "--no-trails":
			c.NoTrails = true
		case a == "--no-trail-fyi":
			c.NoTrailFYI = true
		case a == "--no-pane-link":
			c.NoPaneLink = true
		case a == "--no-status":
			// The status bar is gone; the flag is still accepted so scripts
			// and launch lines that pass it keep working.
		case a == "--no-wrap":
			c.NoWrap = true
		case a == "--wrap":
			c.NoWrap = false
		case a == "--claude-bin":
			v, err := needValue(i, a)
			if err != nil {
				return c, ActionRun, err
			}
			c.ClaudeBin, c.ClaudeBinSet = v, true
			i++
		case strings.HasPrefix(a, "--claude-bin="):
			c.ClaudeBin, c.ClaudeBinSet = strings.TrimPrefix(a, "--claude-bin="), true
		case a == "-S" || a == "--search":
			v, err := needValue(i, a)
			if err != nil {
				return c, ActionRun, err
			}
			c.Search = v
			i++
		case strings.HasPrefix(a, "--search="):
			c.Search = strings.TrimPrefix(a, "--search=")
		case a == "-w" || a == "--workspace":
			// Workspace is the default; -w just forces the picker even when the
			// env default is 'never'.
			c.Pick = "always"
		case a == "-l" || a == "--list-themes":
			return c, ActionListThemes, nil
		case a == "-h" || a == "--help":
			return c, ActionHelp, nil
		case a == "-V" || a == "--version":
			return c, ActionVersion, nil
		case a == "--":
			// Everything after -- is positional (a session file, or search words).
			c.Positional = append(c.Positional, args[i+1:]...)
			i = len(args)
		case len(a) > 0 && a[0] == '-':
			return c, ActionRun, fmt.Errorf("unknown option: %s (try --help)", a)
		default:
			c.Positional = append(c.Positional, a)
		}
	}

	// Re-apply the off-synonym normalization for collapse provided via flag.
	c.Collapse = normalizeCollapseWord(c.Collapse)
	c.Pick = normalizePickWord(c.Pick)
	if c.List {
		return c, ActionList, nil
	}
	return c, ActionRun, nil
}

// resolveDays parses the --days window into a day count. Empty falls back to def;
// "all"/"0" mean uncapped (0). The tree defaults to 7; --list defaults to all.
func resolveDays(s string, def int) (int, error) {
	switch s {
	case "":
		return def, nil
	case "all", "ALL":
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid --days value: %s (want integer >= 0, or 'all')", s)
	}
	return n, nil
}

// validateAgent checks the --agent value and maps the antigravity alias.
func validateAgent(s string) (string, error) {
	switch s {
	case "auto", "claude", "amp", "codex", "agy":
		return s, nil
	case "antigravity":
		return "agy", nil
	}
	return "", fmt.Errorf("invalid --agent value: %s (want 'auto', 'claude', 'amp', 'codex', or 'agy')", s)
}

// validateToolStyle checks the --tool-style value. full/dots/hidden are the
// canonical names; lines (=full) and none (=hidden) are accepted as aliases.
func validateToolStyle(s string) error {
	switch s {
	case "full", "dots", "hidden", "lines", "none":
		return nil
	}
	return fmt.Errorf("invalid --tool-style value: %s (want 'full', 'dots', or 'hidden')", s)
}

// resolveCollapse parses the collapse setting into a non-negative integer.
func resolveCollapse(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid --collapse value: %s (want integer >= 0, or 'off')", s)
	}
	return n, nil
}

// resolveBackfill turns the backfill setting + total line count into a 1-based
// start line (0 = no backfill).
func resolveBackfill(s string, total int) (int, error) {
	switch s {
	case "all", "ALL", "full":
		return 1, nil
	case "0":
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid --backfill value: %s (want integer, 'all', or '0')", s)
	}
	return max(total-n+1, 1), nil
}
