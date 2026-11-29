package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// sweepable is a parked thread `P` checks. "someday" is left for Daniel to
// look at himself, and "pending closure" has already been through a sweep.
func sweepable(t thread) bool {
	if t.Meta.Status != threadParked {
		return false
	}
	switch t.Meta.ParkKind {
	case "someday", "pending_close":
		return false
	}
	return true
}

// sweepableInView is the parked threads in the (filtered) list that `P` covers.
func sweepableInView(ui threadsUI) []thread {
	_, _, parked := visibleThreads(ui)
	var out []thread
	for _, t := range parked {
		if sweepable(t) {
			out = append(out, t)
		}
	}
	return out
}

// threadParkText is what a parked thread says it is waiting on.
func threadParkText(t thread) string {
	label := ""
	if pk, ok := parkKindByKey(t.Meta.ParkKind); ok && t.Meta.ParkKind != "" {
		label = pk.Label
	}
	s := parkSummary(label, t.Meta.ParkReason)
	if s == "" {
		s = "no reason given"
	}
	if t.Meta.ParkedAt != "" {
		s += " (parked " + t.Meta.ParkedAt + ")"
	}
	return s
}

// threadSweepPrompt primes one fresh Claude to check every parked thread in ts
// against what it waits on. It may unpark a thread whose next action is
// Daniel's, mark a finished one pending closure, and must leave the rest
// alone. It only reads from the outside world.
func threadSweepPrompt(ts []thread) string {
	var b strings.Builder
	b.WriteString("Sweep my parked threads. Each one below is parked waiting on something. For each, find out whether that has happened. ")
	b.WriteString("Read its thread.md (and knowledge.md if there is one), then check what it names and waits on: `entire trail show` for trails, Linear for issues, Slack and Plain for people and customers, git for branches and worktrees. ")
	b.WriteString("The thread files are a claim about the past, not the truth.\n\n")
	for i, t := range ts {
		fmt.Fprintf(&b, "%d. %s (slug %s): %s. %s\n", i+1, threadDisplayName(t), threadSlugOf(t), threadParkText(t), filepath.Join(t.Dir, "thread.md"))
	}
	b.WriteString("\nEnd each thread in exactly one of three ways:\n")
	b.WriteString("- Something meaningful changed and the next action is mine: update the thread, then run `entire-tail threads unpark <slug>`.\n")
	b.WriteString("- The work looks finished (merged, shipped, the customer confirmed): update the thread, then run `entire-tail threads park <slug> --kind pending-close <one line on why>`. Never close a thread yourself.\n")
	b.WriteString("- Still waiting, or nothing worth acting on: change nothing.\n\n")
	b.WriteString("To update a thread, follow the thread-handover skill: `entire-tail threads begin <slug>`, write the new thread.md and a log entry to mktemp files outside the vault, then `entire-tail threads commit <slug> --base <hash> --file <new thread.md> --log <entry>`. ")
	b.WriteString("Say in thread.md what changed, when, and what I need to do next. Commit before you unpark or park, and never write into the vault folder directly.\n\n")
	b.WriteString("Only read from Slack, Linear, Plain and trails: do not post, comment, or change any code, branch, trail or issue. ")
	b.WriteString("Run `entire-tail threads title sweep` first to name this iTerm tab. ")
	b.WriteString("Finish with a table of every thread above: thread, verdict (unparked, pending closure, still waiting), and a one-line reason.")
	// One line, like threadReassessPrompt: the prompt rides iTerm's `command`
	// splitter, which has only been verified with single-line messages.
	return strings.Join(strings.Fields(strings.ReplaceAll(b.String(), "\n", " ")), " ")
}

// planSweep builds the one tab `P` opens: a fresh Claude in the vault primed
// with threadSweepPrompt over ts, minus any thread with a session running now
// (the live list read at the keypress, never the facts snapshot; see
// openThreadWith). ok is false when nothing is left to sweep. The session is
// recorded on no thread: it works across all of them.
func planSweep(ts []thread, live []liveSession, root, self, bin, tap, id string) (tab restoreTab, skipped []string, ok bool) {
	var picks []thread
	for _, t := range ts {
		if runningFor(t, live) != nil {
			skipped = append(skipped, threadDisplayName(t)+" (already running)")
			continue
		}
		picks = append(picks, t)
	}
	if len(picks) == 0 {
		return restoreTab{}, skipped, false
	}
	w := newWorkspaceScript(root, self, id, bin, "", tap, false, threadSweepPrompt(picks))
	return restoreTab{Label: "sweep", Agent: w.Agent, Tail: w.Tail, Shell: w.Shell}, skipped, true
}

// sweepParkedThreads opens the sweep for the threads named in slugs. Like `O`
// it needs iTerm but no unsplit tab, and the triage screen stays put. The
// session runs as the default account: the vault is shared, and a sweep
// belongs to no one thread's account.
func sweepParkedThreads(cfg Config, home, root string, ui threadsUI, slugs []string) string {
	if !itermAvailable() {
		return "the sweep needs iTerm"
	}
	want := map[string]bool{}
	for _, s := range slugs {
		want[s] = true
	}
	var ts []thread
	for _, t := range ui.Threads {
		if want[threadSlugOf(t)] {
			ts = append(ts, t)
		}
	}
	var warn bytes.Buffer
	bin := paneBin(resolveClaudeBin(cfg, exec.LookPath, &warn))
	tab, skipped, ok := planSweep(ts, threadsLiveNow(home), root, selfPath(), bin, tapEnvPrefix(tapBaseURL(home)), newSessionID())
	note := "nothing to sweep · skipped " + strings.Join(skipped, ", ")
	if ok {
		note = sweepWith(tab, len(ts)-len(skipped), skipped)
	}
	return strings.TrimSpace(warn.String() + " " + note)
}

// sweepWith opens tab as a new tab of the current window. It returns the note
// for the footer.
func sweepWith(tab restoreTab, n int, skipped []string) string {
	if err := threadsOsa(openAllScript(paneShell(), []restoreTab{tab})); err != nil {
		return "could not open the tab: " + err.Error()
	}
	note := "sweeping " + plural(n, "parked thread") + " in a new tab"
	if len(skipped) > 0 {
		note += " · skipped " + strings.Join(skipped, ", ")
	}
	return note
}
