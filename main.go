package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// version is 1.YYYYMMDD.N, set at build time by install.sh from version.sh
// (-ldflags "-X main.version=..."). A plain `go build` is a dev build.
var version = "1.0.0-dev"

func main() {
	cfg, action, err := parseCLI(commandArgs(os.Args[0], os.Args[1:]), os.Getenv, loadPrefs(homeDir()))
	if err != nil {
		die(err.Error())
	}

	switch action {
	case ActionHelp:
		fmt.Print(helpText())
		return
	case ActionVersion:
		fmt.Println("entire-tail " + version)
		return
	case ActionListThemes:
		fmt.Print(listThemesText(cfg.Theme))
		return
	case ActionList:
		runList(cfg)
		return
	case ActionHandover:
		runHandover(cfg)
		return
	case ActionInstallHooks:
		home := firstNonEmpty(os.Getenv("HOME"), mustHome())
		if cfg.Agent == string(AgentAgy) {
			if err := installAgyHooks(home); err != nil {
				die("install-hooks: " + err.Error())
			}
			fmt.Println("entire-tail: Antigravity hooks installed in ~/.gemini/config/hooks.json.")
			return
		}
		if err := installHooks(home); err != nil {
			die("install-hooks: " + err.Error())
		}
		if isDir(agyRoot(home)) {
			_ = installAgyHooks(home)
		}
		fmt.Println("entire-tail: hooks installed. Restart Claude Code (or open /hooks once) to load them.")
		return
	case ActionTap:
		if err := runTap(cfg.TapArgs, firstNonEmpty(os.Getenv("HOME"), mustHome()), os.Getenv, os.Stdout); err != nil {
			die(err.Error())
		}
		return
	case ActionLink:
		if err := runPaneLink(cfg.LinkArgs, firstNonEmpty(os.Getenv("HOME"), mustHome()), os.Stdout); err != nil {
			die(err.Error())
		}
		return
	case ActionServe:
		if err := runServe(cfg.ServeArgs, firstNonEmpty(os.Getenv("HOME"), mustHome()), os.Getenv, os.Stdout); err != nil {
			die(err.Error())
		}
		return
	case ActionWTF:
		if err := runWTF(cfg); err != nil {
			die(err.Error())
		}
		return
	case ActionTrails:
		if err := runTrails(cfg); err != nil {
			die(err.Error())
		}
		return
	case ActionThreads:
		runThreads(cfg)
		return
	case ActionDeploys:
		code, err := runDeploys(cfg.DeploysArgs, firstNonEmpty(os.Getenv("HOME"), mustHome()), os.Getenv, os.Stdout)
		if err != nil {
			die(err.Error())
		}
		os.Exit(code)
	case ActionRestore:
		if err := runRestore(cfg.RestoreArgs, cfg, firstNonEmpty(os.Getenv("HOME"), mustHome()), os.Stdin, os.Stdout); err != nil {
			die("restore: " + err.Error())
		}
		return
	case ActionUninstallHooks:
		home := firstNonEmpty(os.Getenv("HOME"), mustHome())
		if cfg.Agent == string(AgentAgy) {
			if err := uninstallAgyHooks(home); err != nil {
				die("uninstall-hooks: " + err.Error())
			}
			fmt.Println("entire-tail: Antigravity hooks removed.")
			return
		}
		if err := uninstallHooks(home); err != nil {
			die("uninstall-hooks: " + err.Error())
		}
		if agyHookInstalledFor(home) {
			_ = uninstallAgyHooks(home)
		}
		fmt.Println("entire-tail: hooks removed.")
		return
	}

	run(cfg)
}

func commandArgs(argv0 string, args []string) []string {
	switch filepath.Base(argv0) {
	case "entire-wtf":
		return append([]string{"wtf"}, args...)
	case "entire-trails":
		return append([]string{"trails"}, args...)
	case "entire-threads":
		return append([]string{"threads"}, args...)
	}
	return args
}

func run(cfg Config) {
	home := firstNonEmpty(os.Getenv("HOME"), mustHome())
	pwd := firstNonEmpty(os.Getenv("PWD"), mustGetwd())

	agentStr, err := validateAgent(cfg.Agent)
	if err != nil {
		die(err.Error())
	}

	// Theme is loaded up front because the interactive picker (session tree) needs
	// it to color rows, and the picker runs before the session is resolved.
	theme := mustLoadTheme(cfg)

	// Which binary the workspace panes launch is a preference (plain `claude` by
	// default); resolved once here so an explicit-but-missing choice is reported at
	// startup rather than at the moment a pane silently runs the wrong thing.
	claudeBin := resolveClaudeBin(cfg, exec.LookPath, os.Stderr)

	scanner := newCodexScanner(home)
	resolved := false
	session := ""

	// The mode is picked from where we were started. A bare run in a pane beside
	// a claude in this iTerm tab opens --live with the cursor on that claude's
	// session; anything else gets the tree, whose ⏎ lays out the workspace when
	// this tab has no split (terminal.SinglePane) and tails in place when it does.
	var paneClaudes []int
	if bareStart(cfg, agentStr) && ttyUsable() {
		paneClaudes = paneAgentPIDs(os.Getenv)
	}
	autoLive := len(paneClaudes) > 0
	explicitFile := len(cfg.Positional) == 1 && isFile(cfg.Positional[0])
	if ampInventoryRequired(agentStr, cfg, explicitFile) {
		if err := checkAmpInventory(home, cfg.Local); err != nil {
			die(err.Error())
		}
	}

	if cfg.FollowSession != "" {
		// The workspace pins a session id (claude --session-id / agy --conversation)
		// and hands it to us, so we follow exactly that file — waiting for it to
		// appear, immune to any other agent running in the same repo.
		if validAmpThreadID(cfg.FollowSession) {
			session = cfg.FollowSession
			agentStr = string(AgentAmp)
		} else if !validSessionID(cfg.FollowSession) {
			die("invalid --follow-session id (want a session UUID or Amp T- id): " + cfg.FollowSession)
		} else if agentStr == "agy" || (agentStr == "auto" && isFile(agyTranscriptPath(agyRoot(home), cfg.FollowSession))) {
			session = waitForAgySessionFile(home, cfg.FollowSession)
			agentStr = string(AgentAgy)
		} else {
			session = waitForSessionFile(home, pwd, cfg.FollowSession)
			if agentStr == "auto" {
				agentStr = string(AgentClaude)
			}
		}
	} else if cfg.WaitNew {
		// The fresh-session workspace launches this alongside a fresh agent: block
		// until a session that didn't exist at launch appears in $PWD, then tail
		// exactly it (no racing the newest-file heuristic).
		switch agentStr {
		case "amp":
			session = waitForNewAmpThread(home, pwd)
		case "codex":
			session = waitForNewCodexRollout(home, pwd)
		case "agy":
			session = waitForNewAgySession(home, pwd)
		default:
			session = waitForNewSession(home, pwd)
			if agentStr == "auto" {
				agentStr = string(AgentClaude)
			}
		}
	} else if cfg.Live || autoLive {
		// --live: pick from the sessions that are actually running, read out of
		// Claude Code's registry and Amp's activity sources. Piped (ok=false) it
		// has already dumped the list, so there is nothing left to tail.
		filter := Agent("")
		if agentStr != "auto" {
			filter = Agent(agentStr)
		}
		c, ok := runLive(home, theme, paneClaudes, filter)
		if !ok {
			return
		}
		p, ok := resolveTreeChoice(home, claudeBin, c)
		if !ok {
			return
		}
		session = p
		agentStr = string(firstNonEmptyAgent(c.Agent, AgentClaude))
	} else {
		// Positional args are sugar: a single existing file is a session to tail;
		// anything else is a search query (so `entire-tail fire socks` just
		// searches). An explicit --search always wins.
		query := cfg.Search
		if len(cfg.Positional) == 1 && isFile(cfg.Positional[0]) {
			session = cfg.Positional[0]
		} else if query == "" && len(cfg.Positional) > 0 {
			query = strings.Join(cfg.Positional, " ")
		}
		// search: rank sessions by relevance to a content query, then let the user
		// pick one to tail/resume (or dump the ranking when non-interactive).
		if query != "" {
			tree := buildSearchTree(home, pwd, query, cfg.Local, time.Now().Unix())
			if agentStr != "auto" {
				filterTreeAgents(&tree, []Agent{Agent(agentStr)})
			}
			if len(tree.Folders) == 0 {
				die(fmt.Sprintf("no sessions matched %q", query))
			}
			if !ttyUsable() {
				out := bufio.NewWriter(os.Stdout)
				renderList(out, tree, isCharDevice(os.Stdout))
				out.Flush()
				return
			}
			p, ok := resolveTreeChoice(home, claudeBin, runTreeTUI(home, tree, theme))
			if !ok {
				return
			}
			session = p // fall through to tail it via the explicit-session path below
		}
	}

	if session == "" && shouldOfferHookInstall(hookOfferInputs{
		isTTY:            ttyUsable(),
		adopted:          autoLive,
		alreadyInstalled: hookInstalledFor(home),
		choiceRecorded:   hookChoiceRecorded(home),
		noHookInstall:    cfg.NoHookInstall,
		followSession:    cfg.FollowSession != "",
		noPick:           cfg.Pick == "never",
		isClaude:         agentStr == "auto" || agentStr == "claude",
	}) {
		offerHookInstall(home, bufio.NewReader(os.Stdin))
	}

	switch {
	case session != "":
		if !isFile(session) && !validAmpThreadID(session) {
			die("session file not found: " + session)
		}
		if agentStr == "auto" {
			if validAmpThreadID(session) {
				agentStr = string(AgentAmp)
			} else {
				agentStr = string(detectAgentForFile(home, session))
			}
		}
		resolved = true
	case cfg.Pick != "never":
		var agents []Agent
		if agentStr == "auto" {
			agents = []Agent{AgentClaude, AgentAmp, AgentCodex, AgentAgy}
		} else {
			agents = []Agent{Agent(agentStr)}
		}
		days, derr := resolveDays(cfg.Days, 7)
		if derr != nil {
			die(derr.Error())
		}
		if path, ag, ok := runPicker(agents, home, pwd, days, cfg.Local, cfg.Cloud, theme, claudeBin); ok {
			session, agentStr, resolved = path, string(ag), true
		}
	}

	if !resolved {
		session, agentStr = discoverSession(agentStr, home, pwd, scanner)
	}

	if session == "" || (!isFile(session) && !validAmpThreadID(session)) {
		die("no session found for agent=" + agentStr + " (tried $PWD and agent defaults).")
	}
	agent := Agent(agentStr)

	// One-time offer: link this pane to its claude. Asked only once the session
	// is known, because the question is only worth asking when there is actually
	// something to link — a claude writing THIS session, in another window. The
	// cheap disqualifiers are checked first so the osascript pair probe is never
	// paid by a run that could not ask anyway.
	if (agent == AgentClaude || agent == AgentAmp || agent == AgentAgy) && !cfg.NoPaneLink && ttyUsable() && !paneLinkChoiceRecorded(home) {
		if shouldOfferPaneLink(paneLinkOfferInputs{
			isTTY:       true,
			isSupported: true,
			hasPair:     paneLinkPairExists(home, agent, sessionIDFromPath(session), ownPaneID(os.Getenv)),
		}) {
			offerPaneLink(home, bufio.NewReader(os.Stdin), os.Stderr)
		}
	}

	loc := time.Local
	// One signal handler + code channel are shared across the whole picker↔tail
	// loop. tailSession follows one session and, on Ctrl-X, RETURNS so we re-enter
	// the tree picker to choose another (tailed in this same pane). Quit
	// (q/Ctrl-D/Ctrl-C) exits from inside tailSession. The tree supports Claude
	// and Amp, so Ctrl-X is a no-op on codex/agy sessions and runPicker below just
	// exits if neither tree source is in scope.
	codeCh := make(chan int, 3) // signal + keyboard quit; never block a sender
	installSignals(codeCh)      // SIGINT → 130, SIGTERM → 0
	for {
		tailPath := session
		tailPwd := pwd
		var stop chan struct{}
		var sourceErrors <-chan error
		cleanup := ""
		if agent == AgentAmp {
			if validAmpThreadID(session) {
				var prepErr error
				tailPath, stop, sourceErrors, prepErr = startAmpSnapshot(home, session, cfg.Local)
				if prepErr != nil && tailPath == "" {
					die("cannot read Amp thread: " + prepErr.Error())
				}
				if ex, err := ampExportThread(home, session, true); err == nil && isDir(ex.cwd()) {
					tailPwd = ex.cwd()
				}
			} else {
				var ex ampExport
				var prepErr error
				tailPath, ex, prepErr = materializeAmpExportFile(home, session)
				if prepErr != nil {
					die("cannot read Amp export: " + prepErr.Error())
				}
				cleanup = tailPath
				if isDir(ex.cwd()) {
					tailPwd = ex.cwd()
				}
			}
		}
		tailSession(cfg, agent, tailPath, home, tailPwd, scanner, theme, loc, codeCh, sourceErrors)
		if stop != nil {
			close(stop)
		}
		if cleanup != "" {
			_ = os.Remove(cleanup)
		}
		// tailSession only returns on Ctrl-X — pop back to the tree picker.
		days, derr := resolveDays(cfg.Days, 7)
		if derr != nil {
			die(derr.Error())
		}
		path, ag, ok := runPicker([]Agent{AgentClaude, AgentAmp, AgentCodex, AgentAgy}, home, pwd, days, cfg.Local, cfg.Cloud, theme, claudeBin)
		if !ok {
			os.Exit(0) // no tty / no Claude tree in scope — nothing to go back to
		}
		session, agent = path, ag
		// The picker's alt-screen has closed, restoring the primary cursor to the
		// end of the previous tail's deferred (unterminated) line. Terminate it now
		// so the next session's banner starts on a fresh row — the newline abortLine
		// withheld on Ctrl-X, moved here where the flip already happened.
		fmt.Fprintln(os.Stdout)
	}
}

func ampInventoryRequired(agent string, cfg Config, explicitFile bool) bool {
	return agent == string(AgentAmp) && cfg.FollowSession == "" && !explicitFile &&
		!cfg.Live && !cfg.WaitNew && cfg.Search == "" && len(cfg.Positional) == 0
}

// tailSession renders one session: a backfill of trailing history, then a live
// follow loop. One select loop on this goroutine owns ALL stdout writes — polling
// for new lines, reloading, and the final flush. The signal/keyboard goroutines
// only report on channels (a quit code, a reload/back-to-tree/focus request);
// they never touch the writer, so there's no data race and no torn output.
//
// It os.Exit()s on quit (q/Ctrl-D/Ctrl-C, via the shared codeCh) and RETURNS on
// Ctrl-X ("back to tree"), leaving run() to re-enter the picker.
func tailSession(cfg Config, agent Agent, session, home, pwd string, scanner *codexScanner, theme Theme, loc *time.Location, codeCh chan int, sourceErrors <-chan error) {
	if note := cwdMismatchNote(agent, session, home, pwd, scanner); note != "" {
		fmt.Fprintln(os.Stderr, "entire-tail: "+note)
	}

	// ── snapshot + ranges ──
	data, err := os.ReadFile(session)
	if err != nil {
		die("cannot read session: " + err.Error())
	}
	lines := splitLines(data)
	total := bytes.Count(data, []byte("\n"))

	backfillFrom, err := resolveBackfill(cfg.Backfill, total)
	if err != nil {
		die(err.Error())
	}
	if err := validateToolStyle(cfg.ToolStyle); err != nil {
		die(err.Error())
	}
	collapse, err := resolveCollapse(cfg.Collapse)
	if err != nil {
		die(err.Error())
	}

	printBanner(cfg, agent, session, backfillFrom, total, collapse)

	// compose keeps send mode's typed line below the transcript (sendecho.go);
	// a plain pass-through until Ctrl-T starts it.
	compose := &composeWriter{w: os.Stdout, width: func() int { w, _ := termSize(os.Stdout); return w }}
	out := bufio.NewWriter(compose)
	r, err := newRenderer(out, theme, cfg.ToolStyle, collapse, wrapWidth(os.Stdout, cfg.NoWrap))
	if err != nil {
		die("cannot init renderer: " + err.Error())
	}
	r.showThinking.Store(cfg.Thinking)
	r.setTableCols(wrapWidth(os.Stdout, false))
	// On a terminal the collapse marker names the key that expands it. Decided
	// here, before backfill, so every marker on screen says the same thing — the
	// control tty isn't opened until the live phase, and half a screen of stale
	// advice would be worse than none.
	if isCharDevice(os.Stdout) {
		r.collapseHint = "press c to expand"
	}

	// ── phase 1: backfill ──
	if backfillFrom > 0 {
		for i := backfillFrom - 1; i < total && i < len(lines); i++ {
			for _, rec := range normalize(agent, lines[i], loc) {
				r.emit(rec)
			}
		}
	}
	out.Flush()

	// ── phase 2: live follow until Ctrl-C / Ctrl-D / Ctrl-X ──
	r.live = true
	// Display toggles (t/T/c/m/r/y): applied on the render goroutine, never
	// coalesced — two `t` presses are two steps through the cycle and a second
	// `y` means one more message, so a dropped press lands on the wrong state.
	actionCh := make(chan keyAction, 8)
	overlayCh := make(chan keyAction, 1) // '→' focus / '?' help; both park the keyboard
	treeCh := make(chan struct{}, 1)     // keyboard Ctrl-X; back to the tree picker
	resumeCh := make(chan struct{})      // handed back to unpark the keyboard after the overlay
	sendPaneCh := make(chan string)      // Ctrl-T: the agent pane for send mode, "" for none
	echoCh := make(chan []byte, 64)      // send mode: the keys typed, for the compose line
	winchCh := installWinch()            // terminal resized → re-wrap once it settles
	treeEnabled := agent == AgentClaude || agent == AgentAmp || agent == AgentCodex || agent == AgentAgy

	kbTTY, ttySaved, haveTTY := openControlTTY()
	restoreTerm := func() {}
	if haveTTY {
		restoreTerm = startKeyboardOn(kbTTY, ttySaved, treeEnabled, codeCh, actionCh, overlayCh, treeCh, resumeCh, sendPaneCh, echoCh)
	}
	defer restoreTerm() // panic safety; the normal paths restore explicitly below

	emit := func(line []byte) {
		for _, rec := range normalize(agent, line, loc) {
			r.emit(rec)
		}
	}

	// Trail status (trailtrack.go): a Claude or Amp tail on a terminal watches
	// the trails this session pushes to or names, and prints a line when one
	// changes. Off on pipes, so no golden moves.
	var tracker *trailTracker
	trailCh := make(chan trailUpdate, 16)
	trailStates := map[string]changeState{}
	var trailNotes []trailNoteRec
	trailFYI := func(string, trailUpdate) {}
	if (agent == AgentClaude || agent == AgentAmp || agent == AgentAgy) && isCharDevice(os.Stdout) && !cfg.NoTrails {
		if _, err := exec.LookPath("entire"); err == nil {
			tracker = newTrailTracker(trailTrackerDeps{Run: trailExecRun, Now: time.Now, Home: home, Watch: trailExecWatch}, trailCh)
			tracker.Follow(session)
			for _, l := range lines {
				tracker.Observe(trailMentionsInLine(l))
			}
			trailCtx, trailStop := context.WithCancel(context.Background())
			defer trailStop()
			go tracker.Run(trailCtx)
			// Trail FYIs (trailfyi.go): a change is also sent to the Claude or
			// Antigravity session being tailed.
			if (agent == AgentClaude || agent == AgentAgy) && !cfg.NoTrailFYI {
				trailFYI = startTrailFYI(trailCtx, defaultTrailFYIDepsFor(home, agent))
			}
		}
	}
	// Deploy watches (deploywatch.go): `entire-tail deploys watch`, run by the
	// agent, registers a commit on this session; the tail prints a line and
	// sends an FYI as fleet pins it region by region. Needs only git.
	var deploys *deployWatcher
	deployCh := make(chan deployUpdate, 8)
	deployFYI := func(string, string) {}
	if (agent == AgentClaude || agent == AgentAgy) && isCharDevice(os.Stdout) && !cfg.NoTrails {
		deploys = newDeployWatcher(defaultDeployWatcherDeps(home), deployCh)
		deploys.Follow(session)
		deployCtx, deployStop := context.WithCancel(context.Background())
		defer deployStop()
		go deploys.Run(deployCtx)
		if !cfg.NoTrailFYI {
			deployFYI = startFYISender(deployCtx, defaultTrailFYIDepsFor(home, agent))
		}
	}
	// liveEmit is emit plus mention tracking, for lines read for the first
	// time. rerender re-reads lines already observed, so it uses plain emit.
	liveEmit := emit
	if tracker != nil {
		liveEmit = func(line []byte) {
			tracker.Observe(trailMentionsInLine(line))
			emit(line)
		}
	}
	trailBandFor := func(n trailNoteRec) string {
		return trailBand(n.Text, n.Sev, wrapWidth(os.Stdout, false))
	}
	// trailRemoved is what `x` removed in the g panel. An update already queued
	// on trailCh when it was removed must not bring it back.
	trailRemoved := map[string]bool{}
	applyTrailState := func(u trailUpdate) bool {
		k := u.State.Ref.Key()
		if trailRemoved[k] {
			return false
		}
		if u.Dropped {
			delete(trailStates, k)
		} else {
			trailStates[k] = u.State
		}
		return true
	}
	// pendingTrail holds updates that arrived while the g modal was up.
	var pendingTrail []trailUpdate
	// cur is the file currently being followed — it starts at `session` but rolls
	// over to a Claude worktree-fork child (see rollover below), so poll/reload
	// read cur, not the immutable `session` param. lineage is the set of session
	// ids we own; only a sibling forked from one of them is ever adopted.
	cur := session
	projectDir := filepath.Dir(cur)
	lineage := map[string]bool{sessionIDFromPath(cur): true}
	// hostPID is the running Claude that owns the session we follow, pinned from
	// the registry while the session is still current — a /clear rewrites that
	// entry in place, so the pid is the only thing left that links the two files
	// (see registryChild). 0 until an idle tick finds it, and re-pinned there
	// whenever it is lost.
	hostPID := 0
	offset := liveOffset(data)
	agyKeep := newAgyDedup(maxStepIndex(lines))
	ampPrior := append([]byte(nil), data...)
	var agyLastSize, agyLastMtime int64 = -1, -1
	var rerender func(string)
	poll := func() {
		if agent == AgentAmp {
			d, err := os.ReadFile(cur)
			if err != nil {
				return
			}
			switch classifyAmpSnapshot(ampPrior, d) {
			case ampSnapshotUnchanged:
				return
			case ampSnapshotAppend:
				offset = appendStep(cur, offset, liveEmit)
				ampPrior = d
				return
			}
			rerender("⟳ Amp snapshot updated")
		} else if agent == AgentAgy {
			// agy rewrites the whole file each step; only re-read (and re-scan
			// for new step_index) when it actually changes.
			fi, err := os.Stat(cur)
			if err != nil {
				return
			}
			sz, mt := fi.Size(), fi.ModTime().UnixNano()
			if sz == agyLastSize && mt == agyLastMtime {
				return
			}
			agyLastSize, agyLastMtime = sz, mt
			if d, err := os.ReadFile(cur); err == nil {
				for _, l := range splitLines(d) {
					if agyKeep(l) {
						emit(l)
					}
				}
			}
		} else {
			offset = appendStep(cur, offset, liveEmit)
		}
	}
	// rerender re-renders the current transcript with the live settings — the
	// streaming-native way to apply t/T/c/m retrospectively, since printed lines
	// can't be repainted in place. banner is the dim divider printed before the
	// fresh copy (it reads r.theme, so a theme swap must land BEFORE this runs to
	// colour the banner in the new theme).
	//
	// It prints the WHOLE transcript, every time. An earlier version capped a
	// toggle at one screenful, on the theory that dumping a session on every
	// keypress buries the screen — but a partial copy is its own kind of
	// confusing (scroll up out of the re-render and you're back in the stale one,
	// with no seam to tell you), and rendering a session turns out to be cheap
	// enough that the cap bought nothing. The full copy also leaves your
	// scrollback holding one complete transcript in the settings you just chose —
	// which is literally true only because rerenderPrefix wipes the old one
	// first. Without that, "re-render" reads as "duplicate": every c/t/T/w press
	// stacked another full copy underneath the last, and scrolling up walked back
	// through every stale variant. Wiping is safe precisely BECAUSE the copy is
	// complete — the only thing a clear can destroy is output this very call is
	// about to reprint.
	rerender = func(banner string) {
		d, err := os.ReadFile(cur)
		if err != nil {
			return
		}
		all := splitLines(d)
		r.endLine() // close any open dot-streak bracket before wiping state
		r.reset()
		// Render into a buffer so the tail can be taken; r.w is only ever touched
		// on this goroutine.
		var buf bytes.Buffer
		prevW := r.w
		r.w = &buf
		var at int64
		nextNote := 0
		for _, l := range all {
			emit(l)
			at += int64(len(l)) + 1
			var due []trailNoteRec
			due, nextNote = notesUpTo(trailNotes, cur, at, nextNote)
			for _, n := range due {
				r.trailNote(trailBandFor(n), false)
			}
		}
		due, _ := notesUpTo(trailNotes, cur, 1<<62, nextNote)
		for _, n := range due {
			r.trailNote(trailBandFor(n), false)
		}
		r.w = prevW

		io.WriteString(out, rerenderPrefix(isCharDevice(os.Stdout)))
		io.WriteString(out, "\n"+r.theme.DimANSI+banner+reset+"\n\n")
		io.WriteString(out, buf.String())
		offset = liveOffset(d)
		if agent == AgentAmp {
			ampPrior = append(ampPrior[:0], d...)
		}
		agyKeep = newAgyDedup(maxStepIndex(all))
		agyLastSize, agyLastMtime = -1, -1 // force a re-stat next tick
	}
	// reload is the `r` key: re-render with the settings unchanged.
	reload := func() { rerender("⟳ reloaded") }
	// stepThemeTo swaps to the theme `dir` along the list. `redraw` re-renders so
	// the whole visible transcript recolours at once (glamour body colours already
	// in scrollback can't be recoloured in place) — the settings panel passes
	// false, because it's sitting on an alt-screen and does its own redraw when it
	// closes. A rebuild failure is a no-op.
	stepThemeTo := func(dir int, redraw bool) string {
		next, err := stepTheme(theme.Name, dir)
		if err != nil {
			return "no other theme to switch to"
		}
		if err := r.applyTheme(next); err != nil {
			return "cannot load theme " + next.Name
		}
		theme = next // so a later focus overlay (runFocus) uses the new theme too
		if redraw {
			rerender("⟳ theme: " + next.Name)
		}
		return "theme: " + next.Name
	}
	// cycleTheme is the `T` key.
	cycleTheme := func() string { return stepThemeTo(+1, true) }
	// rollover follows the session when Claude Code rotates its id. Three shapes,
	// tried in that order: a worktree fork (a sibling in this project dir whose
	// worktree-state names one of our ids), a worktree cwd switch (the same file
	// under a different project dir) and a /clear (a new id under the same pid,
	// with nothing on disk linking the two). Claude-only: those are Claude
	// constructs, and agy/codex don't rotate session ids mid-run.
	rollover := func() bool {
		if agent != AgentClaude {
			return false
		}
		// Keep the host pid fresh while the session is still ours — after a /clear
		// the registry no longer names any id we know, so this cannot be deferred
		// to the moment it is needed. Idle ticks are the only ones that get here,
		// and any /clear is preceded by plenty of them.
		// A dead pid is re-pinned too, so quitting Claude and resuming the same
		// session under a new process doesn't leave us watching a corpse. pidAlive
		// is a bare signal-0, so the steady state costs one syscall per idle tick
		// rather than a registry scan.
		roots := liveRoots(home)
		if hostPID == 0 || !pidAlive(hostPID) {
			hostPID = registryHostPID(roots, lineage, liveAlive)
		}
		np, nid := lineageChild(projectDir, cur, lineage)
		if np == "" {
			// No NEW-id fork in this dir. Maybe a worktree cwd switch moved this
			// session's whole transcript to a different project dir (same id, new
			// dir). Follow it, KEEPING our byte offset — the moved file shares our
			// content prefix, so appendStep resumes from there (and self-heals if it
			// ever shrank). No r.reset(): it's the same session, stream it seamlessly.
			// The root is taken from the file we're following, not from home: a
			// personal-account session lives under ~/.claude-personal/projects, and
			// a worktree cwd switch relocates it within THAT root. Searching the
			// work root for it would silently never find the move.
			rp := relocatedSession(projectsRootOf(cur), sessionIDFromPath(cur), cur)
			if rp != "" {
				// Only adopt once the relocated file has caught up to at least our byte
				// offset. A candidate still mid-write (size < offset) would trip
				// appendStep's truncation reset and re-render the whole prefix; skip it
				// and re-check on the next idle tick instead.
				if fi, err := os.Stat(rp); err != nil || fi.Size() < offset {
					return false
				}
				r.endLine() // close any open dot-streak bracket before the note
				io.WriteString(out, "\n"+r.theme.DimANSI+"⟳ following session into "+filepath.Base(filepath.Dir(rp))+reset+"\n\n")
				// Same file, moved: its trail notes move with it, or the next
				// re-render (which reprints from rp) would drop them all.
				retargetNotes(trailNotes, cur, rp)
				cur = rp
				projectDir = filepath.Dir(rp)
				agyLastSize, agyLastMtime = -1, -1
				return true
			}
			// Nothing on disk points anywhere, which is exactly what a /clear leaves
			// behind. Ask the registry what our pid is running now; a new id there is
			// the continuation. Wait for its transcript to exist — the id is minted at
			// the clear, the file only when the first turn lands — and re-check on the
			// next idle tick until then.
			s, ok := registryChild(roots, hostPID, lineage, liveAlive)
			if !ok {
				return false
			}
			p := liveTranscriptPath(home, s)
			if p == "" || p == cur {
				return false
			}
			if fi, err := os.Stat(p); err != nil || fi.Size() == 0 {
				return false
			}
			np, nid = p, s.SessionID
			projectDir = filepath.Dir(p)
		}
		// Name both ends of the flip. On disk the old file just stops with no
		// forward pointer, so without the ids printed here the continuation is
		// impossible to locate. "continued in" is the tail of the old session;
		// "…continuing from" heads the new one. Both are <id>.jsonl basenames in
		// the same project dir.
		oldID := sessionIDFromPath(cur)
		oldPath := cur
		lineage[nid] = true
		cur = np
		// Opt-in: leave a forward pointer in the now-stopped file too, so the
		// continuation is findable when that session is reopened in Claude Code
		// (not just in this live window). cur has already moved on, so the tail
		// never re-reads the appended line.
		if cfg.MarkContinuation {
			markContinuation(oldPath, nid)
		}
		r.endLine() // close any open dot-streak bracket before wiping state
		io.WriteString(out, "\n"+r.theme.DimANSI+"⟳ continued in "+nid+reset+"\n")
		r.reset()
		io.WriteString(out, "\n"+r.theme.DimANSI+"⟳ …continuing from "+oldID+reset+"\n\n")
		offset = 0
		agyLastSize, agyLastMtime = -1, -1
		return true
	}

	// wrapOff is the live wrap state the `w` toggle flips: off, a mouse
	// drag-select copies whole paragraphs. It starts from cfg.NoWrap (off by
	// default) and is the only thing wrapWidth reads after startup, so `w` can
	// turn wrap on even when the config said off.
	wrapOff := cfg.NoWrap
	// settingsDirty is what the `?` panel changed while it was open, so the
	// transcript is re-rendered once on the way out rather than under an
	// alt-screen nobody can see.
	settingsDirty := false
	// applySetting performs one row of the `?` panel and returns its result for
	// the footer. It runs on the render goroutine (the panel holds the tty while
	// the keyboard is parked), which is what lets it touch the renderer's
	// non-atomic state directly.
	applySetting := func(id settingID, dir int) string {
		settingsDirty = true
		switch id {
		case setTheme:
			msg := stepThemeTo(dir, false)
			return msg + savedNote(rememberPref(home, func(p *savedPrefs) { p.Theme = theme.Name }))
		case setTools:
			msg := r.stepTools(dir)
			return msg + savedNote(rememberPref(home, func(p *savedPrefs) {
				p.ToolStyle = toolStyleKind(r.toolStyle.Load()).label()
			}))
		case setThinking:
			msg := r.toggleThinking()
			on := r.showThinking.Load()
			return msg + savedNote(rememberPref(home, func(p *savedPrefs) {
				p.Thinking = &on
			}))
		case setCollapse:
			msg := r.toggleCollapse()
			return msg + savedNote(rememberPref(home, func(p *savedPrefs) {
				p.Collapse = strconv.Itoa(int(r.collapse.Load()))
			}))
		case setBodies:
			// Not remembered: this is a mode you flip to copy something out, not
			// a preference. Coming back tomorrow to raw mrkdwn would read as a
			// broken renderer.
			return r.toggleMrkdwn()
		case setWrap:
			// Not remembered either, and it used to be: a wrap turned on here
			// to read one session came back pinned on the next, which read as
			// "wrap won't turn off". Like bodies, it's a mode for this run.
			wrapOff = !wrapOff
			r.setWrap(wrapWidth(os.Stdout, wrapOff))
			if wrapOff {
				return "wrap: off — drag-select copies whole paragraphs"
			}
			return "wrap: on"
		case setHooks:
			settingsDirty = false // nothing on screen changed
			if agent == AgentAgy {
				if agyHookInstalledFor(home) {
					if err := uninstallAgyHooks(home); err != nil {
						return "cannot remove agy hooks: " + err.Error()
					}
					return "agy pending-prompt hooks removed"
				}
				if err := installAgyHooks(home); err != nil {
					return "cannot install agy hooks: " + err.Error()
				}
				return "agy pending-prompt hooks installed"
			}
			if hookInstalledFor(home) {
				if err := uninstallHooks(home); err != nil {
					return "cannot remove hooks: " + err.Error()
				}
				return "pending-prompt hooks removed"
			}
			if err := installHooks(home); err != nil {
				return "cannot install hooks: " + err.Error()
			}
			return "pending-prompt hooks installed"
		case setTap:
			settingsDirty = false
			return toggleTapAgent(home)
		case setPaneLink:
			settingsDirty = false
			return togglePaneLink(home)
		}
		return ""
	}
	// note shows a keypress result on stderr. There used to be a status bar
	// for this; it was removed because a pinned bottom row kept leaving copies
	// of itself in the scrollback, and everything it showed is in the ? panel.
	//
	// The last body line is usually still open (render.go defers its newline),
	// so a note starts on a line of its own rather than being glued to it.
	note := func(msg string) {
		lead := ""
		if r.lineOpen {
			lead = "\n"
		}
		compose.around(func() { fmt.Fprintln(os.Stderr, lead+"entire-tail: "+msg) })
	}

	// printTrail prints a trail status line into the transcript and remembers
	// it by offset so a re-render puts it back in place.
	printTrail := func(u trailUpdate) {
		n := trailNoteRec{Path: cur, Offset: offset, Text: trailLineText(u.State, u.Events, true), Sev: trailLineSev(u.Events)}
		trailNotes = append(trailNotes, n)
		r.trailNote(trailBandFor(n), n.Sev == trailSevBad)
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	// Save the iTerm layout while we run, so `entire-tail restore` can rebuild
	// these tabs after a reboot (layoutsnap.go). One process writes per 30s.
	if terminal.Available() {
		defer startLayoutSaver(home)()
	}
	idle := 0 // consecutive ticks the current Claude file hasn't grown
	// winchAt is the last SIGWINCH; zero when there's no re-wrap owed.
	var winchAt time.Time
	// Live pending-prompt watch (Claude only, and only when the hook is
	// installed — i.e. the markers dir exists). lastMarkerKey dedups so a marker
	// lingering across ticks renders exactly once.
	pendingWatch := (agent == AgentClaude || agent == AgentAgy) && isDir(pendingDir(home))
	lastMarkerKey := ""
	// Live API-tap watch (Claude only) — what surfaces a blocked question's
	// preamble, which the transcript withholds until the user answers.
	//
	// Created unconditionally rather than gated on the sidecar existing: on a
	// fresh session the transcript file appears BEFORE the first tap event (~200ms
	// after the request starts vs. the first completed content block), so a
	// start-up existence check is always false for exactly the flow the tap is for
	// — and it would also miss a daemon started mid-session. A watcher whose
	// sidecar never appears polls a missing path and does nothing, the same cheap
	// per-tick stat as the pending-marker watch.
	var tap *tapWatcher
	if agent == AgentClaude && !cfg.NoTap {
		tap = newTapWatcher(home, sessionIDFromPath(cur))
	}
	// Pane link: publish which session this pane is following, so the watcher can
	// switch the other window to our claude (and back). Only the session we are
	// following NOW is knowable here — after a lineage fork our own argv names an
	// ancestor — so it is republished whenever it changes. Enabled only when the
	// user said yes; otherwise nothing is written and no daemon is spawned.
	linkUUID, linkFollow := "", ""
	if (agent == AgentClaude || agent == AgentAmp || agent == AgentAgy) && !cfg.NoPaneLink && paneLinkEnabled(home) {
		if linkUUID = ownPaneID(os.Getenv); linkUUID != "" {
			linkFollow = sessionIDFromPath(cur)
			_ = writePaneEntry(home, linkUUID, paneEntry{Follow: linkFollow, Agent: agent, Pid: os.Getpid()})
			ensurePaneLinkDaemon(home)
			defer removePaneEntry(home, linkUUID) // Ctrl-X back to the tree
		}
	}
	for {
		select {
		case sourceErr := <-sourceErrors:
			if sourceErr != nil {
				note("Amp refresh failed: " + sourceErr.Error())
			}
		case u := <-trailCh:
			// A trail this session watches changed (trailtrack.go). Printed into
			// the transcript as a point-in-time line, and remembered by offset so
			// a re-render puts it back where it was.
			if applyTrailState(u) && len(u.Events) > 0 {
				printTrail(u)
				out.Flush()
				trailFYI(sessionIDFromPath(cur), u)
			}
		case u := <-deployCh:
			// A watched commit reached more regions. Kept with the trail notes
			// so a re-render puts it back in place.
			n := trailNoteRec{Path: cur, Offset: offset, Text: u.Line, Sev: trailSevDeploy}
			trailNotes = append(trailNotes, n)
			r.trailNote(trailBandFor(n), false)
			out.Flush()
			deployFYI(sessionIDFromPath(cur), u.FYI)
		case code := <-codeCh:
			// Quit: restore the terminal and do the final flush here, on the
			// sole writer goroutine (130 for Ctrl-C/SIGINT, 0 for q/Ctrl-D/SIGTERM).
			restoreTerm()
			removePaneEntry(home, linkUUID) // os.Exit below skips the defer
			out.Flush()
			compose.stop()
			r.endLine() // terminate a deferred body/dots line so exit lands on a fresh row
			out.Flush()
			fmt.Fprintln(os.Stderr)
			os.Exit(code)
		case <-treeCh:
			// Ctrl-X: restore the tty so the tree picker (which opens its own
			// /dev/tty reader) is the sole reader, flush, and return to run() to
			// re-enter the picker. The keyboard goroutine has already stopped.
			// abortLine (not endLine) leaves the trailing newline unwritten so the
			// flip to the picker's alt-screen doesn't leave a blank line behind;
			// run() writes it before the next session's banner.
			restoreTerm()
			r.abortLine()
			out.Flush()
			return
		case act := <-actionCh:
			// Every display toggle lands here, on the one goroutine allowed to
			// render. Each applies its change, re-renders the history so the whole
			// transcript reflects it (this is a streaming view — already-printed
			// lines can't be repainted in place, so "apply" means "append a fresh
			// copy"), and reports on stderr.
			msg := ""
			switch act {
			case keyCycleTools:
				msg = r.cycleTools()
				rerender("⟳ " + msg)
			case keyCycleTheme:
				msg = cycleTheme()
			case keyToggleCollapse:
				msg = r.toggleCollapse()
				rerender("⟳ " + msg)
			case keyToggleMrkdwn:
				msg = r.toggleMrkdwn()
				rerender("⟳ " + msg)
			case keyToggleThinking:
				msg = r.toggleThinking()
				rerender("⟳ " + msg)
			case keyToggleWrap:
				// The copy escape hatch. Wrapped prose reads better but a mouse
				// drag-select copies the breaks with it; unwrapped, each paragraph
				// is one logical line the terminal soft-wraps and rejoins on copy.
				// So: press w, drag out the paragraph you want, press w again.
				wrapOff = !wrapOff
				r.setWrap(wrapWidth(os.Stdout, wrapOff))
				msg = "wrap: on"
				if wrapOff {
					msg = "wrap: off — drag-select now copies whole paragraphs"
				}
				rerender("⟳ " + msg)
			case keyReload:
				reload()
				msg = "re-rendered"
			case keyWorkspace:
				if err := launchTailWorkspace(cfg, agent, home, cur, pwd); err != nil {
					msg = err.Error()
				} else {
					msg = "workspace opened"
				}
			case keyRestartArm:
				msg = "restart this tail with the current entire-tail binary? y = restart, any other key = cancel"
			case keyRestartCancel:
				msg = "restart cancelled"
			case keyRestart:
				// Ctrl-R y: pick up a freshly installed binary without losing
				// the session. The keyboard goroutine has stopped reading, so
				// hand the tty back exactly as the quit path does, then exec.
				args := restartArgs(restartState{
					Agent:    agent,
					Cur:      cur,
					Theme:    theme.Name,
					Tools:    toolStyleKind(r.toolStyle.Load()),
					Thinking: r.showThinking.Load(),
					WrapOff:  wrapOff,
					Collapse: int(r.collapse.Load()),
					Cfg:      cfg,
				})
				restoreTerm()
				removePaneEntry(home, linkUUID)
				out.Flush()
				compose.stop()
				r.endLine()
				out.Flush()
				fmt.Fprintln(os.Stderr, "\n⟳ restarting entire-tail…")
				err := execRestart(args)
				die("restart failed: " + err.Error())
			case keyYank:
				// No re-render: a yank copies, it doesn't change the view. It runs
				// here rather than on the keyboard goroutine because it reads the
				// renderer's message buffer and may write OSC 52 to the tty.
				msg = r.yank(kbTTY, time.Now())
			case keySendOff:
				// No note: the compose area disappearing is the answer.
				out.Flush()
				compose.stop()
			}
			// Flush the transcript before the note: it goes to stderr, so a
			// buffered re-render still sitting in `out` would land after it.
			out.Flush()
			if msg != "" {
				note(msg)
			}
		case act := <-overlayCh:
			if act == keySend {
				// Not an overlay: the keyboard waits on sendPaneCh, not resumeCh,
				// and forwards keys itself while we keep rendering.
				pane := agentPaneFor(home, agent, sessionIDFromPath(cur), cur)
				out.Flush()
				// Only a refusal gets a note: when it starts, the compose area's
				// own divider says where the keys go and how to stop.
				if pane == "" {
					note(sendPaneMsg(agent))
				} else {
					compose.start(theme.DimANSI, theme.UserANSI)
				}
				sendPaneCh <- pane
				break
			}
			// The keyboard goroutine is parked on resumeCh; we're the sole tty
			// owner.
			out.Flush()
			overlayMsg := ""
			switch act {
			case keyFocus:
				// Claude sidecar subagents and Amp child threads share the focus
				// overlay. Other agents get its no-channels hint.
				runFocus(kbTTY, agent, cur, home, theme)
			case keyDrift:
				runDrift(kbTTY, cur, home, theme)
			case keyPin:
				// The view renders the transcript itself, with its own renderer,
				// so the tail's layout state (r) is untouched and the live loop
				// simply catches up on what landed while it was open.
				runPinView(kbTTY, theme, &pinSource{
					path:    cur,
					rewrite: agent == AgentAmp || agent == AgentAgy,
					newR:    pinRenderer(r),
					emit: func(pr *Renderer, line []byte) {
						for _, rec := range normalize(agent, line, loc) {
							pr.emit(rec)
						}
					},
				})
			case keyTrails:
				if tracker == nil {
					overlayMsg = "trail status is off (--no-trails, no entire on PATH, or not a Claude/Amp tail)"
					break
				}
				// The modal runs on this goroutine, so trailCh isn't drained by
				// the select while it's up. Drain it here instead: the state
				// shows in the modal at once, and the lines are printed into the
				// transcript once the alt-screen is gone.
				load := func() ([]changeState, []trailNoteRec, map[string]string, string) {
					for {
						select {
						case u := <-trailCh:
							if applyTrailState(u) && len(u.Events) > 0 {
								pendingTrail = append(pendingTrail, u)
								trailFYI(sessionIDFromPath(cur), u)
							}
							continue
						default:
						}
						break
					}
					states := make([]changeState, 0, len(trailStates))
					for _, s := range trailStates {
						states = append(states, s)
					}
					return states, trailNotes, tracker.Errors(), tracker.Branch()
				}
				remove := func(key string) {
					tracker.Untrack(key)
					trailRemoved[key] = true
					delete(trailStates, key)
				}
				restore := func(key string) {
					tracker.Unignore(key)
					delete(trailRemoved, key)
					tracker.Refresh()
				}
				runTrailModal(kbTTY, theme, load, tracker.Refresh, remove, restore, tracker.Ignored)
			case keyHelp:
				// The state shown is sampled HERE, not at startup: t/T/c/m/w may
				// all have moved since the banner was printed.
				info := func() helpInfo {
					return helpInfo{
						Agent:       agent,
						Session:     tildify(cur, home),
						Resume:      sessionResume(cfg, agent, home, cur),
						Theme:       theme.Name,
						ThemeSwatch: themeSwatch(theme),
						Backfill:    cfg.Backfill,
						From:        backfillFrom,
						Total:       total,
						Tools:       toolStyleKind(r.toolStyle.Load()),
						Thinking:    r.showThinking.Load(),
						Collapse:    int(r.collapse.Load()),
						Mrkdwn:      r.mrkdwn.Load(),
						Wrap:        r.wrap,
						TreeEnabled: treeEnabled,
					}
				}
				settingsDirty = false
				runSettings(kbTTY, settingsEnv{
					Context: settingsContext(info()),
					Keys:    settingsKeys(treeEnabled),
					Legend:  strings.TrimSpace(strings.TrimPrefix(bannerLegend(), "  legend:   ")),
					Resume:  info().Resume,
					Rows:    func() []settingRow { return settingsRowsFor(info(), home) },
					Apply:   applySetting,
				}, theme)
			}
			// A change made in the panel lands on the transcript only now: while
			// the panel was up it was covered by an alt-screen, and re-rendering
			// underneath it would have been work nobody could see.
			if settingsDirty {
				settingsDirty = false
				rerender("⟳ settings")
			}
			for _, u := range pendingTrail {
				printTrail(u)
			}
			pendingTrail = pendingTrail[:0]
			out.Flush()
			if overlayMsg != "" {
				note(overlayMsg)
			}
			resumeCh <- struct{}{}
		case b := <-echoCh:
			// Send mode: the keys just forwarded, drawn as the compose line.
			out.Flush()
			compose.line.apply(b)
			compose.redraw()
		case <-winchCh:
			// The re-wrap waits for the ticker: SIGWINCH fires continuously
			// while a window edge is dragged, and each re-wrap is a full
			// transcript re-render.
			winchAt = time.Now()
		case <-ticker.C:
			// A resize changes the wrap width, and printed lines can't be
			// rewrapped in place — so re-render once the resize has settled.
			// setWrap reports whether the WIDTH moved, so dragging the bottom
			// edge (height only) costs nothing.
			if winchSettled(winchAt, time.Now()) {
				winchAt = time.Time{}
				wrapMoved := r.setWrap(wrapWidth(os.Stdout, wrapOff))
				if r.setTableCols(wrapWidth(os.Stdout, false)) || wrapMoved {
					rerender("⟳ resized")
				}
			}
			before := offset
			poll()
			// A quiet Claude file may mean it forked. After rolloverIdleTicks with
			// no growth, look for a lineage child and, on adoption, immediately
			// stream its content. offset only advances for Claude (agy gates out).
			if agent == AgentClaude {
				if offset != before {
					idle = 0
				} else if idle++; idle >= rolloverIdleTicks {
					if rollover() {
						if deploys != nil {
							deploys.Follow(cur)
						}
						if tracker != nil {
							tracker.Follow(cur)
						}
						poll()
					}
					idle = 0
				}
			}
			if linkUUID != "" {
				// Same flip the tap rebinds for. Written only on a change, so the
				// steady state costs a string compare rather than a file write.
				if id := sessionIDFromPath(cur); id != linkFollow {
					linkFollow = id
					_ = writePaneEntry(home, linkUUID, paneEntry{Follow: id, Agent: agent, Pid: os.Getpid()})
				}
			}
			if tap != nil {
				// Follow the tap across a lineage flip/relocation, same as the
				// transcript follower does.
				tap.rebind(home, sessionIDFromPath(cur))
				for _, p := range tap.poll() {
					r.tapPreamble(p, formatTapTS(p.Ts, loc))
				}
			}
			if pendingWatch {
				m, ok := readPendingMarker(home, sessionIDFromPath(cur))
				render, key := pendingAction(lastMarkerKey, m, ok)
				if render {
					switch m.Kind {
					case "question":
						r.pendingQuestion(parsePendingQuestions(m.Payload))
					case "permission":
						r.pendingPermission(permissionSummary(m))
					}
				}
				lastMarkerKey = key
			}
			out.Flush()
		}
	}
}

// winchSettle is how long the SIGWINCH stream must be quiet before the re-wrap
// re-renders. Longer than pollInterval, so a drag that's still in flight always
// pushes the re-render out by another tick instead of firing mid-drag.
const winchSettle = 300 * time.Millisecond

// winchSettled reports whether a resize is owed and its SIGWINCH stream has gone
// quiet. A zero winchAt means nothing is owed.
func winchSettled(winchAt, now time.Time) bool {
	return !winchAt.IsZero() && now.Sub(winchAt) >= winchSettle
}

// wrapWidth is the column limit for the live renderer: the terminal's width when
// stdout is one, and 0 (no wrap) otherwise — piped output has no width to wrap
// to, which is also how the goldens are generated. Wrap off (the default, or
// `--no-wrap`) forces 0 as well:
// unwrapped, each paragraph is a single logical line the terminal soft-wraps, so
// the terminal rejoins it on copy and a mouse drag-select yields one unbroken
// paragraph. Wrapping trades that for breaks that land between words.
// rerenderPrefix is what a re-render sends before reprinting the transcript:
// cursor home, erase the screen, erase the SCROLLBACK (`ESC [ 3 J`). All three
// matter — without the scrollback erase the stale copies are still there, one
// screen up, which is the whole complaint.
//
// A pipe gets nothing, so the goldens and every `--no-pick` run are byte-identical
// to before.
func rerenderPrefix(tty bool) string {
	if !tty {
		return ""
	}
	return "\x1b[H\x1b[2J\x1b[3J"
}

func wrapWidth(f *os.File, noWrap bool) int {
	if noWrap || !isCharDevice(f) {
		return 0
	}
	w, _ := termSize(f)
	return wrapWidthFor(w, true)
}

// installWinch reports terminal resizes. SIGWINCH is delivered to the process,
// but the scrolling region and the bar's row both have to be recomputed on the
// render goroutine, so it arrives as a channel the live loop selects on.
func installWinch() <-chan os.Signal {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	return ch
}

// waitForNewSession blocks until a Claude session file appears in pwd's project
// dir that wasn't there at launch (and has content), then returns its path. Used
// by the `n` workspace so entire-tail latches onto the session the freshly
// launched `claude` creates, not whatever was newest before.
// It watches every account's projects root, so the pane latches on whether the
// agent beside it was launched as the work or the personal account.
func waitForNewSession(home, pwd string) string {
	var patterns []string
	for _, root := range claudeProjectsRoots(home) {
		patterns = append(patterns, filepath.Join(root, claudeSlug(pwd), "*.jsonl"))
	}
	before := map[string]bool{}
	for _, p := range patterns {
		for _, f := range globList(p) {
			before[f] = true
		}
	}
	fmt.Fprintf(os.Stderr, "entire-tail: waiting for a new Claude session in %s … (Ctrl-C to cancel)\n", pwd)
	for {
		for _, p := range patterns {
			for _, f := range globList(p) {
				if before[f] {
					continue
				}
				if fi, err := os.Stat(f); err == nil && fi.Size() > 0 {
					return f // the session the new `claude` just created
				}
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// waitForNewCodexRollout blocks until a rollout that didn't exist at launch is
// written for pwd. Codex writes it when the first message is sent, and the
// scanner already skips the rollouts Codex spawns for its own subagents.
func waitForNewCodexRollout(home, pwd string) string {
	before := map[string]bool{}
	for _, f := range newCodexScanner(home).list() {
		before[f] = true
	}
	fmt.Fprintf(os.Stderr, "entire-tail: waiting for a new Codex session in %s … (Ctrl-C to cancel)\n", pwd)
	for {
		if f := newCodexRollout(newCodexScanner(home), before, pwd); f != "" {
			return f
		}
		time.Sleep(time.Second)
	}
}

// newCodexRollout returns the newest rollout for pwd that isn't in before.
func newCodexRollout(s *codexScanner, before map[string]bool, pwd string) string {
	for i, f := range s.list() {
		if i >= codexScanCap {
			break
		}
		if before[f] {
			continue
		}
		if m := s.meta(f); !m.subagent && filepath.Clean(m.cwd) == filepath.Clean(pwd) {
			return f
		}
	}
	return ""
}

func waitForNewAmpThread(home, pwd string) string {
	before := map[string]bool{}
	if threads, err := ampList(home, false); err == nil {
		for _, thread := range threads {
			before[thread.ID] = true
		}
	}
	fmt.Fprintf(os.Stderr, "entire-tail: waiting for a new Amp thread in %s … (Ctrl-C to cancel)\n", pwd)
	for {
		if threads, err := ampList(home, false); err == nil {
			for _, thread := range threads {
				if !before[thread.ID] && filepath.Clean(thread.cwd()) == filepath.Clean(pwd) {
					return thread.ID
				}
			}
		}
		time.Sleep(time.Second)
	}
}

// waitForSessionFile blocks until pwd's project dir holds <id>.jsonl with
// content, then returns its path. Used by the pinned workspace: `claude
// --session-id <id>` and `entire-tail --follow-session <id>` share the id, so
// entire-tail latches onto exactly that file no matter how many other Claude
// sessions are live in the same repo.
// The id is watched under every account's projects root, so a pinned personal
// workspace needs no extra flag to say which account it launched — the file
// simply appears under whichever root its agent is writing to.
func waitForSessionFile(home, pwd, id string) string {
	var paths []string
	for _, root := range claudeProjectsRoots(home) {
		paths = append(paths, filepath.Join(root, claudeSlug(pwd), id+".jsonl"))
	}
	ready := func() string {
		for _, p := range paths {
			if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
				return p
			}
		}
		return ""
	}
	if p := ready(); p != "" {
		return p
	}
	fmt.Fprintf(os.Stderr, "entire-tail: waiting for Claude session %s in %s … (Ctrl-C to cancel)\n", id, pwd)
	for {
		if p := ready(); p != "" {
			return p
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// waitForNewAgySession blocks until a non-internal agy transcript that didn't
// exist at launch is written for pwd.
func waitForNewAgySession(home, pwd string) string {
	root := agyRoot(home)
	before := map[string]bool{}
	for _, f := range globList(agyTranscriptPath(root, "*")) {
		before[f] = true
	}
	fmt.Fprintf(os.Stderr, "entire-tail: waiting for a new Antigravity session in %s … (Ctrl-C to cancel)\n", pwd)
	for {
		if f := newAgySession(home, before, pwd); f != "" {
			return f
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// waitForAgySessionFile blocks until the agy transcript for conversation id
// exists and has content.
func waitForAgySessionFile(home, id string) string {
	p := agyTranscriptPath(agyRoot(home), id)
	ready := func() bool {
		fi, err := os.Stat(p)
		return err == nil && fi.Size() > 0
	}
	if ready() {
		return p
	}
	fmt.Fprintf(os.Stderr, "entire-tail: waiting for Antigravity session %s … (Ctrl-C to cancel)\n", id)
	for {
		if ready() {
			return p
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func globList(pattern string) []string {
	m, _ := filepath.Glob(pattern)
	return m
}

// discoverSession resolves a session path + concrete agent via per-agent
// discovery. For "auto" it picks the newest session across all agents.
func discoverSession(agentStr, home, pwd string, scanner *codexScanner) (string, string) {
	switch agentStr {
	case "claude":
		return findSessionClaude(home, pwd), "claude"
	case "amp":
		if th, ok := findAmpThread(home, pwd, false); ok {
			if filepath.Clean(th.cwd()) != filepath.Clean(pwd) {
				fmt.Fprintf(os.Stderr, "entire-tail: no Amp thread matches %s; using newest thread %s\n", pwd, th.ID)
			}
			return th.ID, "amp"
		}
		return "", "amp"
	case "codex":
		return scanner.findForCwd(pwd), "codex"
	case "agy":
		return findSessionAgy(home, pwd), "agy"
	default: // auto
		type cand struct {
			path  string
			agent string
		}
		var cands []cand
		if c := findSessionClaude(home, pwd); c != "" {
			cands = append(cands, cand{c, "claude"})
		}
		if x := scanner.findForCwd(pwd); x != "" {
			cands = append(cands, cand{x, "codex"})
		}
		if g := findSessionAgy(home, pwd); g != "" {
			cands = append(cands, cand{g, "agy"})
		}
		if a, ok := findAmpThreadExact(home, pwd, false); ok {
			cands = append(cands, cand{a.ID, "amp"})
		}
		best, bestAgent, bestMtime := "", "", int64(-1)
		for _, c := range cands {
			m := fileMtimeNano(c.path)
			if c.agent == "amp" {
				if a, ok := findAmpThreadExact(home, pwd, true); ok && a.ID == c.path {
					m = a.updatedUnix() * int64(time.Second)
				}
			}
			if best == "" || m > bestMtime {
				best, bestAgent, bestMtime = c.path, c.agent, m
			}
		}
		return best, bestAgent
	}
}

func fileMtimeNano(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return fi.ModTime().UnixNano()
}

// signalExit and signalQuitGrace are package vars so a test can observe the
// forced exit without the test binary exiting.
var (
	signalExit      = os.Exit
	signalQuitGrace = 2 * time.Second
)

// installSignals reports an exit code on codeCh for Ctrl-C (SIGINT → 130) and
// SIGTERM (→ 0). It never touches stdout, so the render goroutine stays the sole
// writer of the buffered output.
//
// The graceful quit runs on the render goroutine and flushes to the terminal,
// which blocks forever if that pty stops draining — seen live as a tail that
// ignored SIGTERM and Ctrl-C and only died to kill -9. So the first signal also
// hands later ones back to the default action (a second signal kills), and a
// quit that hasn't finished within signalQuitGrace exits without the flush.
func installSignals(codeCh chan<- int) {
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		code := 0
		if <-sigc == syscall.SIGINT {
			code = 130
		}
		signal.Reset(syscall.SIGINT, syscall.SIGTERM)
		select {
		case codeCh <- code:
		default: // a quit is already queued; the deadline below still applies
		}
		time.Sleep(signalQuitGrace)
		signalExit(code)
	}()
}

func isCharDevice(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func printBanner(cfg Config, agent Agent, session string, from, total, collapse int) {
	w := os.Stderr
	fmt.Fprintln(w, "entire-tail "+version)
	fmt.Fprintln(w, "  agent:    "+string(agent))
	fmt.Fprintln(w, "  session:  "+session)
	fmt.Fprintln(w, "  theme:    "+cfg.Theme)
	fmt.Fprintf(w, "  backfill: %s (%d..%d of %d)\n", cfg.Backfill, from, total, total)
	toolStyle := parseToolStyle(cfg.ToolStyle)
	fmt.Fprintln(w, "  tools:    "+toolStyle.label())
	fmt.Fprintln(w, "  thinking: "+onOff(cfg.Thinking))
	if collapse > 0 {
		fmt.Fprintf(w, "  collapse: user pastes > %d lines\n", collapse)
	} else {
		fmt.Fprintln(w, "  collapse: off")
	}
	if isCharDevice(os.Stdin) {
		back := ""
		if agent == AgentClaude || agent == AgentAmp || agent == AgentCodex || agent == AgentAgy {
			back = "Ctrl-X=back to tree  "
		}
		fmt.Fprintln(w, "  keys:     ?=settings  y=copy as slack mrkdwn  m=mrkdwn view  w=wrap  t=tools  h=hmm  T=theme  c=collapse  →=subagents  r=re-render  "+back+"q/Ctrl-D=quit")
	}
	if toolStyle == toolDots {
		fmt.Fprint(w, bannerLegend())
	}
	fmt.Fprintln(w, "---")
}

// bannerLegend mirrors the dot color key printed at startup; the colors match
// dotColor().
func bannerLegend() string {
	dot := func(sgr, label string) string {
		return sgr + "●" + reset + " " + label + "  "
	}
	return "  legend:   " +
		dot("\x1b[38;2;125;185;235m", "read") +
		dot("\x1b[38;2;125;215;145m", "edit") +
		dot("\x1b[38;2;240;200;110m", "bash/exec") +
		dot("\x1b[38;2;220;140;230m", "grep") +
		dot("\x1b[38;2;110;220;220m", "web") +
		dot("\x1b[38;2;205;155;255m", "task") +
		"\x1b[38;2;255;180;130m●" + reset + " mcp\n"
}

func die(msg string) {
	fmt.Fprintln(os.Stderr, "entire-tail: "+msg)
	os.Exit(2)
}

func mustHome() string {
	h, _ := os.UserHomeDir()
	return h
}

func mustGetwd() string {
	d, _ := os.Getwd()
	return d
}

// mustLoadTheme resolves the configured theme, printing the theme list and
// exiting on an unknown name (matching the prior inline handling).
func mustLoadTheme(cfg Config) Theme {
	if !themeExists(cfg.Theme) {
		fmt.Fprintf(os.Stderr, "entire-tail: unknown theme %q.\n\n", cfg.Theme)
		fmt.Fprint(os.Stderr, listThemesText(cfg.Theme))
		os.Exit(2)
	}
	theme, err := loadTheme(cfg.Theme, cfg.GlowStyle)
	if err != nil {
		die(err.Error())
	}
	return theme
}

// runList prints the static ls-style dump of Claude and Amp sessions (--list). It's
// uncapped by default (the full inventory); --days narrows the window. Color is
// used only when stdout is a terminal.
func runList(cfg Config) {
	home := firstNonEmpty(os.Getenv("HOME"), mustHome())
	pwd := firstNonEmpty(os.Getenv("PWD"), mustGetwd())
	now := time.Now().Unix()
	query := cfg.Search
	if query == "" && len(cfg.Positional) > 0 {
		query = strings.Join(cfg.Positional, " ")
	}
	if cfg.Agent == string(AgentAmp) {
		if err := checkAmpInventory(home, cfg.Local); err != nil {
			die(err.Error())
		}
	}
	var tree sessionTree
	if query != "" {
		tree = buildSearchTree(home, pwd, query, cfg.Local, now)
	} else {
		days, err := resolveDays(cfg.Days, 0)
		if err != nil {
			die(err.Error())
		}
		tree = buildSessionTree(home, pwd, days, now, cfg.Local, cfg.Cloud)
	}
	if cfg.Agent != "auto" {
		filterTreeAgents(&tree, []Agent{Agent(cfg.Agent)})
	}
	if len(tree.Folders) == 0 {
		fmt.Fprintln(os.Stderr, "entire-tail: no sessions found.")
		return
	}
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	renderList(out, tree, isCharDevice(os.Stdout))
}

// listThemesText renders the --list-themes output, marking the default.
func listThemesText(defaultTheme string) string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "Available themes:\n\n")
	for _, t := range listThemeInfos() {
		marker := ""
		if t.Name == defaultTheme {
			marker = " (default)"
		}
		fmt.Fprintf(&b, "  %-18s %s%s\n", t.Name, t.Desc, marker)
	}
	fmt.Fprintf(&b, "\nPick with --theme NAME or ENTIRE_TAIL_THEME=NAME.\n")
	return b.String()
}

func helpText() string {
	return fmt.Sprintf(`entire-tail %s — live-view of your current AI coding agent session.

Renders Claude Code, Amp, Codex CLI, and Antigravity sessions. Claude, Codex,
and Antigravity are file-backed; Amp threads are exported through the supported
Amp CLI and cached locally. Quit with Ctrl-D or Ctrl-C.

USAGE:
  entire-tail [OPTIONS] [SESSION_FILE | SEARCH WORDS...]
  entire tail [OPTIONS] [SESSION_FILE | SEARCH WORDS...]   # as an entire plugin
  entire-tail handover                                     # write today's handover docs
  entire-tail wtf                                          # active and today’s sessions
  entire-tail wtf install|status|uninstall                 # monitoring lifecycle
  entire wtf install|status|uninstall                      # plugin equivalent

SUBCOMMANDS:
  wtf                       Show active and today’s sessions in a dashboard.
                            Ended sessions are retained since local midnight.
                            Summaries use Apple Foundation Models when available
                            and fall back to deterministic session labels.
                            ↑/↓ select, Enter opens a session, r refreshes, and
                            q/Escape quits. Monitoring scans every 2s; r requests
                            its next scan. With monitoring off, r runs one read-only
                            fallback scan and writes no state or request marker.
                              entire wtf install            entire-tail wtf install
                              entire wtf status             entire-tail wtf status
                              entire wtf uninstall          entire-tail wtf uninstall
                            LaunchAgent: io.entire.entire-tail.wtf
                            plist: ~/Library/LaunchAgents/io.entire.entire-tail.wtf.plist
                            state: ~/Library/Application Support/entire-tail/wtf/state.json
                            health: ~/Library/Application Support/entire-tail/wtf/health.json
                            log: ~/Library/Application Support/entire-tail/wtf/daemon.log
                            Per occurrence and channel, delivery stops after one
                            success or unknown; failures retry with backoff. Restart
                            changes sending to unknown. Warnings say "stop and check with Daniel."
                            Monitoring never cleans worktrees, reassigns
                            trails, switches branches, mutates trails, or repairs state.
  handover                  Enumerate today's Claude and Amp sessions, group them in a
                            picker (1-9 group · x separate · - skip · ⏎ write),
                            then launch an interactive agent that enriches each
                            group with live Linear/GitHub/Entire state and writes
                            one Obsidian handover doc per group (via the
                            handover-sessions skill). Docs go to
                            $ENTIRE_TAIL_HANDOVER_VAULT/Entire/Handover/YYYY-MM-DD/
                            (default: the iCloud Obsidian vault).
  deploys [<sha>] [--repo <dir>]
                            Where a commit (default HEAD of the current repo) is
                            pinned in fleet, per app, env and region. Apps are
                            found by their pins, so entiredb gives entire-core,
                            entire-ci-webhooks and entire-backup. Exit 0 when
                            every region has it.
                              deploys watch [<sha>]     the tail on this session prints a
                                                        line and sends an FYI as counts change
                              deploys unwatch <sha>|--all
                              deploys watching
                              deploys wait [<sha>]      foreground, until every region has it
                            Fleet: ~/src/entirehq/fleet or $ENTIRE_TAIL_FLEET (origin/main).
                            Where the repo has .github/deploy-path-filters.yml
                            (entiredb), apps the commit didn't touch show "nothing to
                            deploy" and a skipped deploy shows "stuck".
  tap start|status|stop|install|uninstall
                            The API tap: a local reverse proxy (127.0.0.1:%d)
                            that agents launched from the tree are pointed at
                            with ANTHROPIC_BASE_URL, so entire-tail can see the
                            assistant stream as it happens. It exists for one
                            case the transcript can't cover: Claude Code
                            withholds the whole message containing an
                            AskUserQuestion — the preamble text included —
                            until you answer, so a blocked question otherwise
                            shows up with no sign of the reasoning behind it.
                            It also yields exact per-session activity (which
                            session is generating right now) for the picker.
                            Opt-in and fail-open: sessions are only routed when
                            the daemon answers a health check at launch, so with
                            no daemon everything behaves exactly as before.
                            'install' writes a KeepAlive LaunchAgent (a daemon
                            that dies mid-session takes that session's API
                            endpoint with it, so it should come back by itself).
                            Traffic other than POST /v1/messages is proxied
                            untouched, and headers are never logged or stored.

ARGUMENTS:
  [ARGS...]                 With no args, if a Claude or Amp agent is running in
                            this iTerm tab (i.e. you're in a pane beside it),
                            entire-tail adopts and tails THAT session — no flags,
                            no picking. It's matched by iTerm tab, so a claude in
                            another tab/window is never grabbed; off iTerm, or
                            with no nearby agent, it self-disables.
                            Failing that, an interactive terminal opens the
                            session tree picker (see --pick); non-interactively
                            or with --no-pick it auto-discovers + tails $PWD's
                            newest session. Force the tree over adoption with -p.
                            A single arg that's an existing file tails that file.
                            Otherwise the args are a search query (same as
                            --search) — so 'entire-tail fire socks' finds the
                            session where that was said.

OPTIONS:
  -a, --agent NAME          Which agent's session to tail:
                              auto    (default) pick the agent with the most
                                      recently modified session for $PWD,
                                      falling back to the global newest.
                              claude  Claude Code (~/.claude/projects/...).
                              amp     Amp threads (local, runner, and orb), via
                                      'amp threads' and a local cache.
                              codex   Codex CLI (~/.codex/sessions/...).
                              agy     Antigravity CLI
                                      (~/.gemini/antigravity-cli/brain/...).
  -t, --theme NAME          Bundled theme (default: tokyo-night).
                            See --list-themes for choices.
  -b, --backfill N          Trailing events to replay at startup. Integer,
                            'all', or '0' (default: all).
      --no-backfill         Alias for --backfill 0 — only follow new events.
  -s, --style PATH          Override the glamour style path entirely. Bypasses
                            the theme's style.json but still uses the theme's
                            ANSI box header colors.
      --tool-style STYLE    How to render tool-use events:
                              dots   (default) one colored dot per tool
                                     call — blue=read, green=edit,
                                     yellow=bash/exec, magenta=grep,
                                     cyan=web, lavender=task, orange=mcp.
                                     Tool results are dropped (1:1 with
                                     tool_use, so a dot would just
                                     double-count).
                              hidden drop tool events entirely; show only
                                     user + assistant text. (alias: none)
                              full   verbose '⚙ Tool  input-preview' line
                                     per call. (alias: lines)
      --no-compact-tools    Alias for --tool-style full.
  -c, --collapse N          Collapse user pastes longer than N lines down to
                            the first N lines plus a "… M more lines" marker,
                            so a big pasted blob (command output, logs) doesn't
                            overwhelm the view. Integer >= 1 (default: 5).
                            Re-run with --no-collapse to see the full text.
      --no-collapse         Never collapse — show every user message in full.
      --thinking            Show model thinking/reasoning blocks dimmed (default).
      --no-thinking         Hide model thinking/reasoning blocks.
  -p, --pick                Force the session tree (it's the DEFAULT already;
                            use this to override ENTIRE_TAIL_PICK=never). The
                            tree combines Claude and Amp sessions grouped by repo (from
                            each session's git remote), so you can find "which
                            one was that?" without remembering. Fast + offline by
                            default; --cloud adds 'entire' titles + sessions from
                            other machines. Arrow keys / hjkl
                            move, → expands a folder, / filters by path or
                            snippet, q/Esc quits. Rows are colored by recency:
                            bright green = live now, muted green = active in the
                            last 15m, white = today, grey = older. Scoped to the
                            last --days days (default 7). On a session:
                              Enter   open the iTerm workspace — split the
                                      current window into '<agent> --resume', a
                                      live tail, and a shell, all in the
                                      session's folder (macOS + iTerm2; falls
                                      back to tailing in place otherwise). The
                                      Claude uses --claude-bin; Amp uses 'amp'.
                              i       summary card: an on-device Apple
                                      Intelligence summary (headline, summary,
                                      key points, outcome — macOS 26+ with
                                      Apple Intelligence) plus entire's metadata
                                      (repo, model, tokens, checkpoints, prompt).
                              t       just tail the session in the current pane.
                              c       open a workspace for a NEW Claude session
                                      in the highlighted folder's directory
                                      (or $PWD) — fresh agent + tail + shell.
                              a       open a workspace for a NEW Amp thread.
                              x       open a workspace for a NEW Codex session.
                              y       open a workspace for a NEW Antigravity (agy) session.
                              @       open a personal-account Claude workspace.
      --no-pick             Skip the picker — auto-discover and tail $PWD's most
                            recent session in place (the pre-tree behavior).
      --days N              Window for the session tree, in days (default 7).
                            'all' or 0 = every session, no cap.
  -L, --list                Print the session tree as a static, greppable
                            ls-style dump instead of the TUI, then exit.
                            Uncapped by default; narrow with --days.
  -S, --search QUERY        Find sessions by what was *said* in them, not just
                            titles. Searches local and cached transcripts,
                            'entire' checkpoint search, and 'amp threads search',
                            merges by agent + session, and shows the tree
                            ranked by relevance — an exact local phrase match
                            first, then entire's semantic hits — with the
                            matching snippet on each row. Enter/t resume or tail
                            the hit. Add --local to search only local
                            transcripts (no network).
      --cloud               Enrich the tree from the 'entire' cloud: generated
                            titles and sessions tracked on other machines. The
                            fetch takes a few seconds; the result is cached for
                            ~10 min, so subsequent runs (without --cloud) stay
                            instant and still show the cached titles.
      --live                Show ONLY the sessions running right now, one
                            expanded block each: pid, status (busy/idle), cwd,
                            worktree, uptime and a transcript tail. Read from
                            Claude's registry, local Amp process logs, and
                            'amp top' for runner/orb activity, so it's fact rather than the
                            tree's process-and-folder guess. Refreshes every
                            second; 'j' shows the raw registry json, '+/-' resize
                            the tail, Enter/t open or tail the session. Piped, it
                            prints one line per live session and exits.
      --local               Build the tree from ~/.claude and cached Amp data,
                            grouped by folder — no git remote lookups or network.
                            The fastest / fully-offline view.
      --wait-new            Block until a NEW Claude session, Amp thread or Codex rollout for
                            $PWD appears, then follow exactly it.
      --follow-session ID   Follow exactly a Claude UUID (including lineage) or
                            Amp T- thread id (through refreshed export snapshots).
      --mark-continuation   At a Claude lineage flip (worktree fork or /clear),
                            also write a forward-pointer note into the now-stopped
                            session file, so the continuation is findable when
                            that session is reopened in Claude Code — not just in
                            this live window. Off by default (entire-tail is
                            otherwise read-only). Uses Claude Code's own
                            transcript-only 'informational' record, so it shows on
                            resume without steering Claude.
      --no-tap              Ignore the API tap even for a session routed
                            through it (see the 'tap' subcommand) — a blocked
                            question then shows the card alone, with its
                            preamble arriving after you answer.
      --no-trails           Don't watch this session's Entire trails. By default
                            a Claude or Amp tail on a terminal prints a coloured
                            status line when a trail it pushes to or names
                            changes (build, findings, agents, merge state), and
                            g shows the full state. Same as ENTIRE_TAIL_NO_TRAILS=1.
      --no-trail-fyi        Don't tell the tailed Claude about trail changes.
                            By default each change is also sent to the Claude
                            session as an FYI: a busy one reads it between tool
                            calls, an idle one starts a new turn on it.
                            Same as ENTIRE_TAIL_NO_TRAIL_FYI=1.
      --wrap               Wrap prose to the terminal width, breaking between
                            words. Off by default: each paragraph is one long
                            line the terminal soft-wraps (breaks land mid-word)
                            and rejoins on copy, so a mouse drag-select yields
                            unbroken paragraphs. (Piped output is never wrapped
                            either way.)
      --no-wrap             Don't wrap (the default); wins over an
                            ENTIRE_TAIL_NO_WRAP=0 in the environment. Wrap is
                            never saved as a preference.
      --claude-bin BIN      Which binary the workspace panes and 'handover'
                            launch. Default 'claude'. Pass any claude-compatible
                            wrapper instead ('happy' for mobile control, a shim
                            script, an absolute path) — a wrapper writes the same
                            ~/.claude transcripts, so the tail is unaffected, but
                            one that drops --session-id costs the fresh
                            workspace its pinned id (and happy resumes rather
                            than starting clean, which is why it isn't the
                            default). Falls back to 'claude' when the named
                            binary isn't on PATH.
  -w, --workspace           Alias for the default: force the session tree. Its
                            Enter opens the iTerm workspace (macOS + iTerm2).
  -l, --list-themes         List available themes (with descriptions) and exit.
  -h, --help                Show this help and exit.
  -V, --version             Show version and exit.

LIVE KEYS (while following, on an interactive terminal):
  ?                         Help: a modal with this session's settings, the key
                            map and the dot legend. Any key closes it.
  t                         Cycle tool-call rendering: full → dots → hidden.
  h                         Toggle model thinking/reasoning blocks ("hmm").
  c                         Toggle collapsing of long user pastes.
  T                         Cycle the colour theme.
  m                         Toggle agent text between rendered markdown and
                            Slack mrkdwn source (so a mouse-select copies
                            mrkdwn).
  w                         Toggle word wrap (off by default). Off, each
                            paragraph is one long logical line the terminal
                            soft-wraps and rejoins on copy, so a drag-select
                            gets whole paragraphs. The bar shows 'wrap' while
                            it's on.
  y                         Copy the last agent message to the clipboard as
                            Slack mrkdwn. Press again within 3s to add the
                            message before it.
  p                         Pin to bottom: open the tail in an alt-screen view
                            that sticks to the end as the transcript grows.
                            Scrolling up (wheel, ↑, PgUp) pauses it; End, G or
                            p pins it again. p while pinned, or q/Esc, goes
                            back to the normal tail.
  →                         Focus Claude subagents or Amp child threads in an
                            alt-screen view. ←/→ cycles between them, ↑↓ scrolls,
                            r reloads, q/Esc returns. No-op when none exist.
  r                         Reload: re-render the whole current transcript with
                            the current settings.
  Ctrl-X                    Back to the tree: pop out of the live tail and
                            re-open the session tree picker (Claude and Amp
                            only). Pick another session with t to tail it in
                            this same pane, or Enter/c/a for a workspace. q in the
                            tree quits entire-tail.
  q, Ctrl-D, Ctrl-C         Quit.

  t/T/h/c/m/w re-render the history themselves, so the whole transcript reflects
  the change. This is a streaming view, not an alt-screen TUI: re-rendering appends
  a fresh copy rather than repainting in place, and your terminal's own
  scrollback keeps working. r does the same on demand. ? shows the session and
  the current settings.

ENVIRONMENT (lower priority than flags):
  ENTIRE_TAIL_AGENT         Same as --agent.
  ENTIRE_TAIL_THEME         Same as --theme.
  ENTIRE_TAIL_BACKFILL      Same as --backfill.
  ENTIRE_TAIL_TOOL_STYLE    Same as --tool-style.
  ENTIRE_TAIL_THINKING      Truthy/falsy — same as --thinking / --no-thinking.
  ENTIRE_TAIL_COLLAPSE      Same as --collapse (or 'off' to disable).
  ENTIRE_TAIL_PICK          'always'/'never'/'auto' — same as --pick/--no-pick.
  ENTIRE_TAIL_DAYS          Same as --days (session-tree window).
  ENTIRE_TAIL_CLAUDE_BIN    Same as --claude-bin (default 'claude').
  ENTIRE_TAIL_MARK_CONTINUATION  Truthy (1/true/yes/on) = --mark-continuation.
  ENTIRE_TAIL_HANDOVER_VAULT  Obsidian vault root for handover docs (default:
                            the iCloud Obsidian Documents folder).
  GLOW_STYLE                Same as --style.

  CLAUDE_TAIL_* variants of the above are honored for back-compat.

EXAMPLES:
  entire-tail                                 # open the session tree picker
  entire-tail --no-pick                       # skip it: auto-detect + tail $PWD
  entire-tail --agent codex                   # follow the latest Codex session
  entire-tail --theme dracula
  entire-tail -t nord -b 50
  entire-tail --no-backfill
  entire-tail fire socks                      # bare words = search (no --search needed)
  entire-tail --search "fire socks"           # explicit flag, same thing
  entire-tail --list                          # static ls-style dump of all sessions
  entire-tail --list --days 3                 # ...only the last 3 days
  entire-tail ~/.codex/sessions/2026/05/.../rollout-...jsonl
`, version, tapDefaultPort)
}
