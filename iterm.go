package main

import (
	"bufio"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// iterm.go is the iTerm2 Terminal: AppleScript through osascript for layout and
// typing, and iTerm's Python API (run by uv, or the pane-link venv) for what
// AppleScript can't do: tab titles, tab colours, and focus events.

//go:embed tabtitle.py
var tabTitlePy string

//go:embed tabcolor.py
var tabColorPy string

//go:embed panelink.py
var paneLinkPy string

// Seams, so `go test` never drives iTerm.
var (
	layoutOsa   = osaOut
	restoreOsa  = osaOut
	threadsOsa  = osaRun
	serveOsa    = osaOutput
	sendRun     = osaRun
	paneLinkRun = func(script string) error { return osaRun(script) }
)

type itermTerminal struct{}

func (itermTerminal) Available() bool  { return itermAvailable() }
func (itermTerminal) SinglePane() bool { return itermSinglePane() }
func (itermTerminal) EnvKey() string   { return "ITERM_SESSION_ID" }

// PaneOf is the part of ITERM_SESSION_ID after the colon ("w0t2p0:UUID"), empty
// off iTerm. The pane link uses only the UUID. The wNtN prefix is NOT a
// placement: a running process's environment cannot be rewritten, so it still
// names the window and tab the session was BORN in, and goes stale the moment a
// tab is dragged elsewhere. Every window/tab question there is asked of the
// live tree instead.
func (itermTerminal) PaneOf(ref string) string { return paneUUIDFromSessionID(ref) }
func (itermTerminal) TabOf(ref string) string  { return itermTab(ref) }

func (itermTerminal) OpenWorkspace(w workspaceLaunch) error {
	return osaRun(splitScript(w.Agent, w.Tail, w.Shell, w.InPlace))
}

func (itermTerminal) SplitTailPane(pane, agent, shell string) error {
	return runTailWorkspace(tailWorkspaceScript(pane, agent, shell))
}

func (itermTerminal) OpenTabs(tabs []restoreTab, selectNew bool) error {
	if selectNew && len(tabs) == 1 {
		return threadsOsa(openTabScript(paneShell(), tabs[0]))
	}
	return threadsOsa(openAllScript(paneShell(), tabs))
}

func (itermTerminal) OpenTabInWindow(window string, t restoreTab) (string, error) {
	id, _ := strconv.Atoi(window)
	out, err := serveOsa(phoneTabScript(paneShell(), id, t.Agent, t.Tail, t.Shell))
	if err != nil {
		return "", err
	}
	if n, err := strconv.Atoi(out); err == nil && n > 0 {
		return strconv.Itoa(n), nil
	}
	return "", nil
}

func (itermTerminal) RestoreWindow(tabs []restoreTab) (bool, error) {
	script := restoreWindowScript(paneShell(), tabs)
	if script == "" {
		return false, nil
	}
	_, err := restoreOsa(script)
	return err == nil, err
}

func (itermTerminal) ListPanes() ([]termPane, error) {
	out, err := layoutOsa(layoutListScript())
	return parseItermPanes(out), err
}

func (itermTerminal) CloseWindows(ids []int) error {
	_, err := restoreOsa(closeWindowsScript(ids))
	return err
}

func (itermTerminal) Type(pane string, keys []byte, submit bool) (bool, error) {
	out, err := serveOsa(typeScript(pane, keys, submit))
	if err != nil {
		return false, err
	}
	return out == "ok", nil
}

func (itermTerminal) SendKeys(pane string, b []byte) error {
	return sendRun(sendKeysScript(pane, b))
}

func (itermTerminal) SetTabTitle(pane, title string) error {
	out, err := tabTitleRun(pane, title)
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		msg = err.Error() + " (is the iTerm Python API enabled?)"
	}
	return errors.New(msg)
}

func (itermTerminal) TabColors() (map[string]string, error) {
	raw, err := serveTabColorsRun()
	if err != nil {
		return nil, err
	}
	return parseTabColors(raw), nil
}

func (itermTerminal) PaneWindows(panes []string) map[string]string { return paneWindows(panes) }

func (itermTerminal) ShowPartners(focused string, partners []string) error {
	return paneLinkRun(linkScript(focused, partners))
}

// FocusWatchReady needs the pane-link venv (`entire-tail link install`) and
// iTerm's Python API switched on; without the API the child could only fail to
// connect, three times, per tail start.
func (itermTerminal) FocusWatchReady(home string) bool {
	return isFile(paneLinkVenvPython(home)) && itermAPIEnabled()
}

// WatchFocus runs panelink.py on iTerm2's FocusMonitor. The script is rewritten
// every start so a binary upgrade ships its own version rather than leaving
// whatever an older install left on disk.
func (itermTerminal) WatchFocus(home string) (func() (<-chan paneLinkEvent, func(), error), string, error) {
	python := paneLinkVenvPython(home)
	if !isFile(python) {
		return nil, "", fmt.Errorf("no watcher venv at %s — run `entire-tail link install`", paneLinkVenvDir(home))
	}
	if err := os.WriteFile(paneLinkScriptPath(home), []byte(paneLinkPy), 0o700); err != nil {
		return nil, "", fmt.Errorf("cannot write watcher script: %w", err)
	}
	start := func() (<-chan paneLinkEvent, func(), error) {
		cmd, events, err := startPaneLinkChild(python, paneLinkScriptPath(home))
		if err != nil {
			return nil, nil, err
		}
		return events, func() { _ = cmd.Process.Kill() }, nil
	}
	return start, python, nil
}

// itermSessionRe pulls the window+tab prefix out of an ITERM_SESSION_ID value
// ("w<win>t<tab>p<pane>:UUID"). Two panes share a tab iff their wNtN prefixes
// match; the pane number and the UUID are dropped.
var itermSessionRe = regexp.MustCompile(`^(w\d+t\d+)p\d+`)

func itermAvailable() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	if os.Getenv("TERM_PROGRAM") == "iTerm.app" {
		return true
	}
	_, err := os.Stat("/Applications/iTerm.app")
	return err == nil
}

// itermSinglePane reports whether the current iTerm tab has exactly one pane, so
// we can lay out the workspace here without disturbing an existing split. On any
// error (not iTerm, no window) it returns false — the caller then just tails.
func itermSinglePane() bool {
	r := osaExec(`tell application "iTerm2" to count of sessions of current tab of current window`)
	if r.failed() {
		return false
	}
	n, err := strconv.Atoi(strings.TrimSpace(r.Stdout))
	return err == nil && n == 1
}

// asEscape escapes a string for inclusion inside an AppleScript "..." literal.
func asEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

func osaRun(script string) error {
	if r := osaExec(script); r.failed() {
		return fmt.Errorf("osascript failed: %s", r.errorText())
	}
	return nil
}

// Expected refusals are returned as text; genuine automation failures retain
// their diagnostic output.
func runTailWorkspace(script string) error {
	r := osaExec(script)
	if r.failed() {
		return fmt.Errorf("osascript failed: %s", r.errorText())
	}
	if msg := strings.TrimSpace(r.Stdout + r.Stderr); msg != "" {
		return errors.New(msg)
	}
	return nil
}

func tailWorkspaceScript(pane, agent, shell string) string {
	cmd := func(s string) string { return asEscape(paneCommand(paneShell(), s)) }
	return fmt.Sprintf(`if application "iTerm2" is not running then error "iTerm is not running"
tell application "iTerm2"
	repeat with w in windows
		repeat with t in tabs of w
			repeat with b in sessions of t
				if unique ID of b is "%s" then
					if (count of sessions of t) is not 1 then return "This tab already has split panes. Open the session in an unsplit tab to use Ctrl-W."
					tell b to set a to (split vertically with default profile command "%s")
					tell a to split horizontally with default profile command "%s"
					select a
					return
				end if
			end repeat
		end repeat
	end repeat
	error "Tail pane not found"
end tell`, asEscape(pane), cmd(agent), cmd(shell))
}

// splitScript is the AppleScript for the layout. B and C are started with their
// command lines. A is either this pane (inPlace — the caller execs a once the
// script has run) or a new window started with a.
func splitScript(a, b, c string, inPlace bool) string {
	sh := paneShell()
	cmd := func(s string) string { return asEscape(paneCommand(sh, s)) }
	open := "\ttell current window"
	if !inPlace {
		open = "\tcreate window with default profile command \"" + cmd(a) + "\"\n" + open
	}
	return fmt.Sprintf(`tell application "iTerm2"
%s
		set a to current session
		tell a
			set b to (split vertically with default profile command "%s")
			set c to (split horizontally with default profile command "%s")
		end tell
		select a
	end tell
end tell`, open, cmd(b), cmd(c))
}

// layoutListScript lists every pane as "window<TAB>tab<TAB>uuid<TAB>tty". The
// running check comes first because `tell application "iTerm2"` LAUNCHES iTerm,
// and a snapshot must never do that. `character id 9` rather than `tab`: inside
// the iTerm tell block `tab` is iTerm's tab class, not the tab character.
func layoutListScript() string {
	return `if application "iTerm2" is not running then return ""
tell application "iTerm2"
	set sep to character id 9
	set out to ""
	repeat with w in windows
		set ti to 0
		repeat with t in tabs of w
			set ti to ti + 1
			repeat with s in sessions of t
				set out to out & (id of w) & sep & ti & sep & (unique id of s) & sep & (tty of s) & linefeed
			end repeat
		end repeat
	end repeat
	return out
end tell`
}

func parseItermPanes(out string) []termPane {
	var panes []termPane
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			continue
		}
		w, err1 := strconv.Atoi(strings.TrimSpace(f[0]))
		t, err2 := strconv.Atoi(strings.TrimSpace(f[1]))
		if err1 != nil || err2 != nil || f[2] == "" {
			continue
		}
		panes = append(panes, termPane{Window: w, Tab: t, UUID: f[2], TTY: strings.TrimPrefix(strings.TrimSpace(f[3]), "/dev/")})
	}
	return panes
}

// restoreWindowScript opens one window holding every tab that isn't skipped, in
// order, and returns the new window's id (so restore can tell it apart from the
// windows it offers to close). A workspace tab gets splitScript's layout: B to
// the right of A at full height, C under A.
func restoreWindowScript(sh string, tabs []restoreTab) string {
	cmd := func(s string) string { return asEscape(paneCommand(sh, s)) }
	var b strings.Builder
	first := true
	for _, t := range tabs {
		if t.Skip != "" {
			continue
		}
		a := t.Agent
		if a == "" {
			a = t.Shell
		}
		if first {
			b.WriteString("\tset w to (create window with default profile command \"" + cmd(a) + "\")\n")
			b.WriteString("\tset a to current session of w\n")
			first = false
		} else {
			b.WriteString("\ttell w to set nt to (create tab with default profile command \"" + cmd(a) + "\")\n")
			b.WriteString("\tset a to current session of nt\n")
		}
		if t.Agent != "" {
			b.WriteString("\ttell a\n")
			b.WriteString("\t\tsplit vertically with default profile command \"" + cmd(t.Tail) + "\"\n")
			b.WriteString("\t\tsplit horizontally with default profile command \"" + cmd(t.Shell) + "\"\n")
			b.WriteString("\tend tell\n")
		}
	}
	if first {
		return ""
	}
	return "tell application \"iTerm2\"\n" + b.String() + "\treturn id of w\nend tell"
}

func closeWindowsScript(ids []int) string {
	var b strings.Builder
	b.WriteString("tell application \"iTerm2\"\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "\tclose (windows whose id is %d)\n", id)
	}
	b.WriteString("end tell")
	return b.String()
}

// openAllScript adds one tab per pick to the CURRENT window, each with
// splitScript's layout (B right of A at full height, C under A), then selects
// the tab the triage screen runs in again, so the note it prints is in view.
func openAllScript(sh string, tabs []restoreTab) string {
	cmd := func(s string) string { return asEscape(paneCommand(sh, s)) }
	var b strings.Builder
	b.WriteString("tell application \"iTerm2\"\n\tset w to current window\n\tset home to current tab of w\n")
	for _, t := range tabs {
		b.WriteString("\ttell w to set nt to (create tab with default profile command \"" + cmd(t.Agent) + "\")\n")
		b.WriteString("\ttell current session of nt\n")
		b.WriteString("\t\tsplit vertically with default profile command \"" + cmd(t.Tail) + "\"\n")
		b.WriteString("\t\tsplit horizontally with default profile command \"" + cmd(t.Shell) + "\"\n")
		b.WriteString("\tend tell\n")
	}
	b.WriteString("\tselect home\nend tell")
	return b.String()
}

// openTabScript adds one tab to the CURRENT window with splitScript's layout
// and leaves it selected, so ⏎ lands you in the thread you opened. The triage
// screen keeps running in the tab it was in.
func openTabScript(sh string, tab restoreTab) string {
	return strings.Replace(openAllScript(sh, []restoreTab{tab}), "\tselect home\n", "\tselect nt\n", 1)
}

func osaOutput(script string) (string, error) {
	r := osaExec(script)
	if r.failed() {
		return "", fmt.Errorf("osascript: %s", r.errorText())
	}
	return strings.TrimSpace(r.Stdout + r.Stderr), nil
}

// typeScript types keys into the iTerm session pane, then, after a pause,
// presses Enter when submit is set. The pause matters: text and Enter in one
// burst can read as a paste, where Enter is a newline instead of a submit.
func typeScript(pane string, keys []byte, submit bool) string {
	var b strings.Builder
	b.WriteString("tell application \"iTerm2\"\n")
	b.WriteString("\trepeat with w in windows\n\t\trepeat with t in tabs of w\n\t\t\trepeat with s in sessions of t\n")
	b.WriteString("\t\t\t\tif (id of s) is \"" + asEscape(pane) + "\" then\n")
	if len(keys) > 0 {
		b.WriteString("\t\t\t\t\ttell s to write text " + asKeysExpr(keys) + " newline NO\n")
	}
	if submit {
		if len(keys) > 0 {
			b.WriteString("\t\t\t\t\tdelay 0.2\n")
		}
		b.WriteString("\t\t\t\t\ttell s to write text (character id 13) newline NO\n")
	}
	b.WriteString("\t\t\t\t\treturn \"ok\"\n")
	b.WriteString("\t\t\t\tend if\n\t\t\tend repeat\n\t\tend repeat\n\tend repeat\n")
	b.WriteString("\treturn \"gone\"\nend tell\n")
	return b.String()
}

// phoneTabScript opens a 3-pane workspace (agent | tail, shell under the
// agent) as a new tab of the phone window, creating that window when it is
// gone. It returns the window's id so the next launch finds it again.
func phoneTabScript(sh string, windowID int, agent, tail, shell string) string {
	cmd := func(s string) string { return asEscape(paneCommand(sh, s)) }
	var b strings.Builder
	b.WriteString("tell application \"iTerm2\"\n\tset w to missing value\n")
	if windowID > 0 {
		b.WriteString("\ttry\n\t\tset w to window id " + strconv.Itoa(windowID) + "\n\tend try\n")
	}
	b.WriteString("\tif w is missing value then\n")
	b.WriteString("\t\tset w to (create window with default profile command \"" + cmd(agent) + "\")\n")
	b.WriteString("\t\tset nt to current tab of w\n")
	b.WriteString("\telse\n")
	b.WriteString("\t\ttell w to set nt to (create tab with default profile command \"" + cmd(agent) + "\")\n")
	b.WriteString("\tend if\n")
	b.WriteString("\ttell current session of nt\n")
	b.WriteString("\t\tsplit vertically with default profile command \"" + cmd(tail) + "\"\n")
	b.WriteString("\t\tsplit horizontally with default profile command \"" + cmd(shell) + "\"\n")
	b.WriteString("\tend tell\n")
	b.WriteString("\treturn id of w\nend tell\n")
	return b.String()
}

// asKeysExpr is b as an AppleScript string expression: printable runs quoted,
// control bytes (Esc, Backspace, Enter) as `character id N`, joined with &.
func asKeysExpr(b []byte) string {
	var parts []string
	var run []byte
	flush := func() {
		if len(run) > 0 {
			parts = append(parts, `"`+asEscape(string(run))+`"`)
			run = nil
		}
	}
	for _, c := range b {
		if c < 0x20 || c == 0x7f {
			flush()
			parts = append(parts, "(character id "+strconv.Itoa(int(c))+")")
			continue
		}
		run = append(run, c)
	}
	flush()
	return "(" + strings.Join(parts, " & ") + ")"
}

// sendKeysScript types b into the pane with session id pane, as keystrokes
// (newline NO: an Enter in b is the user's, not ours). Wrapped in try because
// the pane may close while send mode is on.
func sendKeysScript(pane string, b []byte) string {
	var s strings.Builder
	s.WriteString("tell application \"iTerm2\"\n")
	s.WriteString("\trepeat with w in windows\n")
	s.WriteString("\t\trepeat with t in tabs of w\n")
	s.WriteString("\t\t\trepeat with s in sessions of t\n")
	s.WriteString("\t\t\t\tif (id of s) is \"" + asEscape(pane) + "\" then\n")
	s.WriteString("\t\t\t\t\ttry\n")
	s.WriteString("\t\t\t\t\t\ttell s to write text " + asKeysExpr(b) + " newline NO\n")
	s.WriteString("\t\t\t\t\tend try\n")
	s.WriteString("\t\t\t\tend if\n")
	s.WriteString("\t\t\tend repeat\n")
	s.WriteString("\t\tend repeat\n")
	s.WriteString("\tend repeat\n")
	s.WriteString("end tell\n")
	return s.String()
}

// linkScript builds the one AppleScript pass that locates the focused session,
// locates the partners, and selects the partners' tabs.
//
// It is one pass on purpose. A tab is addressed by index, and indexes shift when
// tabs are opened, closed or reordered, so an index found in an earlier call
// could point at a different tab by the time it is used. Finding and selecting
// inside a single script removes the gap.
//
// The same-window guard is what makes the 3-pane workspace a no-op: two panes of
// one tab (or two tabs of one window) cannot both be shown, and selecting the
// partner's tab would drag the user off the tab they just chose.
//
// A select that fails — the tab closed a moment ago — is swallowed, so one dead
// partner cannot stop the others being switched.
func linkScript(focused string, partners []string) string {
	quoted := make([]string, 0, len(partners))
	for _, p := range partners {
		quoted = append(quoted, `"`+asEscape(p)+`"`)
	}
	var b strings.Builder
	b.WriteString("tell application \"iTerm2\"\n")
	b.WriteString("\tset focusedID to \"" + asEscape(focused) + "\"\n")
	b.WriteString("\tset wantIDs to {" + strings.Join(quoted, ", ") + "}\n")
	b.WriteString("\tset focusWinID to \"\"\n")
	b.WriteString("\trepeat with w in windows\n")
	b.WriteString("\t\trepeat with t in tabs of w\n")
	b.WriteString("\t\t\trepeat with s in sessions of t\n")
	b.WriteString("\t\t\t\tif (id of s) is focusedID then set focusWinID to (id of w as text)\n")
	b.WriteString("\t\t\tend repeat\n")
	b.WriteString("\t\tend repeat\n")
	b.WriteString("\tend repeat\n")
	b.WriteString("\tif focusWinID is \"\" then return \"no-focus\"\n")
	b.WriteString("\tset hits to {}\n")
	b.WriteString("\trepeat with w in windows\n")
	b.WriteString("\t\tif (id of w as text) is not focusWinID then\n")
	b.WriteString("\t\t\trepeat with t in tabs of w\n")
	b.WriteString("\t\t\t\trepeat with s in sessions of t\n")
	b.WriteString("\t\t\t\t\tif wantIDs contains (id of s) then set end of hits to t\n")
	b.WriteString("\t\t\t\tend repeat\n")
	b.WriteString("\t\t\tend repeat\n")
	b.WriteString("\t\tend if\n")
	b.WriteString("\tend repeat\n")
	b.WriteString("\trepeat with t in hits\n")
	b.WriteString("\t\ttry\n")
	b.WriteString("\t\t\tselect t\n")
	b.WriteString("\t\tend try\n")
	b.WriteString("\tend repeat\n")
	b.WriteString("\treturn (count of hits) as text\n")
	b.WriteString("end tell\n")
	return b.String()
}

// paneUUIDFromSessionID takes the UUID out of an ITERM_SESSION_ID value. It is
// the same id AppleScript reports as `id of session`, verified against a live
// window: a shell reporting w0t2p0:D2AAFDDB-… was found at that UUID.
func paneUUIDFromSessionID(id string) string {
	if i := strings.IndexByte(id, ':'); i >= 0 {
		return id[i+1:]
	}
	return ""
}

// osaOut runs an AppleScript and returns its output (osaRun discards it).
func osaOut(script string) (string, error) {
	r := osaExec(script)
	if r.failed() {
		return r.Stdout, errors.New(r.errorText())
	}
	return r.Stdout, nil
}

// paneWindows maps each of the given iTerm session ids to the id of the window
// holding it. Ids not on screen are simply absent.
var paneWindows = func(uuids []string) map[string]string {
	quoted := make([]string, 0, len(uuids))
	for _, u := range uuids {
		quoted = append(quoted, `"`+asEscape(u)+`"`)
	}
	script := "tell application \"iTerm2\"\n" +
		"\tset wantIDs to {" + strings.Join(quoted, ", ") + "}\n" +
		"\tset out to \"\"\n" +
		"\trepeat with w in windows\n" +
		"\t\trepeat with t in tabs of w\n" +
		"\t\t\trepeat with s in sessions of t\n" +
		"\t\t\t\tif wantIDs contains (id of s) then set out to out & (id of s) & \" \" & (id of w as text) & linefeed\n" +
		"\t\t\tend repeat\n" +
		"\t\tend repeat\n" +
		"\tend repeat\n" +
		"\treturn out\n" +
		"end tell\n"
	res := map[string]string{}
	out, err := osaOut(script)
	if err != nil {
		return res
	}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(strings.TrimSpace(line)); len(f) == 2 {
			res[f[0]] = f[1]
		}
	}
	return res
}

// startPaneLinkChild runs the watcher and streams focused session ids.
func startPaneLinkChild(python, script string) (*exec.Cmd, <-chan paneLinkEvent, error) {
	cmd := exec.Command(python, script)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	ch := make(chan paneLinkEvent, 8)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if line := strings.TrimSpace(sc.Text()); line != "" {
				ch <- paneLinkEvent{uuid: line}
			}
		}
		err := cmd.Wait()
		if err == nil {
			err = io.EOF
		}
		ch <- paneLinkEvent{err: err}
		close(ch)
	}()
	return cmd, ch, nil
}

// itermTab returns the "wNtN" window+tab prefix of an ITERM_SESSION_ID, or "" if
// it isn't shaped like one.
func itermTab(sessionID string) string {
	m := itermSessionRe.FindStringSubmatch(sessionID)
	if m == nil {
		return ""
	}
	return m[1]
}

// serveTabColorsRun runs tabcolor.py. AppleScript can't read a tab colour (the
// tab.* colour variables come back `missing value`, verified on iTerm 3.6), so
// this goes through iTerm's Python API, run by `uv` the way tabtitle.py is.
// Without uv, or with iTerm's API off, it fails.
func serveTabColorsRun() (string, error) {
	uv, err := exec.LookPath("uv")
	if err != nil {
		return "", errors.New("uv not on PATH")
	}
	out, err := exec.Command(uv, "run", "-q", "--with", "iterm2", "python", "-I", "-c", tabColorPy).Output()
	return string(out), err
}

// parseTabColors reads tabcolor.py's "uuid<TAB>r<TAB>g<TAB>b" lines (0-255)
// into pane uuid → colour name, leaving out panes with no usable colour.
func parseTabColors(raw string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) != 4 {
			continue
		}
		var c [3]float64
		ok := true
		for i := range c {
			v, err := strconv.ParseFloat(f[i+1], 64)
			c[i], ok = v/255, ok && err == nil
		}
		if !ok {
			continue
		}
		if name := classifyTabColor(c[0], c[1], c[2]); name != "" {
			out[f[0]] = name
		}
	}
	return out
}

// classifyTabColor names a tab colour (0-1 RGB) after the nearest entry in
// iTerm's tab-colour menu. Hue bands are streamdeck-agent-monitor's
// (iterm.ts) so both show the same badge, with one difference: a grey or white
// colour is "" rather than "black". The default profile has tab colour on and
// white, so every uncoloured tab reads as white.
func classifyTabColor(r, g, b float64) string {
	mx, mn := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	d := mx - mn
	if mx <= 0.18 {
		return "black"
	}
	if d/mx <= 0.15 {
		return ""
	}
	var h float64
	switch mx {
	case r:
		h = math.Mod((g-b)/d, 6)
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	switch {
	case h < 20 || h >= 335:
		return "red"
	case h < 45:
		return "orange"
	case h < 70:
		return "yellow"
	case h < 160:
		return "green"
	case h < 255:
		return "blue"
	}
	return "purple"
}

// tabTitleRun runs the iTerm API call. A seam so `go test` never touches iTerm.
var tabTitleRun = func(sessionUUID, title string) ([]byte, error) {
	uv, err := exec.LookPath("uv")
	if err != nil {
		return nil, fmt.Errorf("uv not on PATH")
	}
	return exec.Command(uv, "run", "-q", "--with", "iterm2", "python", "-I", "-c", tabTitlePy, sessionUUID, title).CombinedOutput()
}

// itermAPIEnabled reports whether iTerm2's Python API is switched on. It is OFF
// by default and there is no way around it: with it off nothing listens, the
// watcher's connect is refused, and the feature cannot work at all.
//
// Deliberately not flipped for the user. The preference is read by iTerm at
// launch, so writing it would need iTerm restarted — which would take every
// session they have running with it. A checkbox they tick costs them two
// seconds; a restart could cost them an afternoon.
func itermAPIEnabled() bool {
	out, err := exec.Command("defaults", "read", "com.googlecode.iterm2", "EnableAPIServer").Output()
	if err != nil {
		return false // key absent = the default, which is off
	}
	return strings.TrimSpace(string(out)) == "1"
}

func runPaneLinkPip(python, dir string) error {
	if out, err := exec.Command(python, "-m", "venv", dir).CombinedOutput(); err != nil {
		return fmt.Errorf("venv: %v: %s", err, strings.TrimSpace(string(out)))
	}
	pip := filepath.Join(dir, "bin", "pip")
	if out, err := exec.Command(pip, "install", "--quiet", "iterm2").CombinedOutput(); err != nil {
		return fmt.Errorf("pip install iterm2: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
