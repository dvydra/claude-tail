//go:build itermlive

package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// go test -tags itermlive -run Live -v
// Drives the real iTerm. Every window it opens is closed again.

func livePaneContents(t *testing.T, pane string) string {
	t.Helper()
	out, _ := osaOut(`tell application "iTerm2"
	repeat with w in windows
		repeat with t in tabs of w
			repeat with s in sessions of t
				if (id of s) is "` + asEscape(pane) + `" then return contents of s
			end repeat
		end repeat
	end repeat
	return ""
end tell`)
	return out
}

func liveFrontWindow(t *testing.T) int {
	t.Helper()
	out, _ := osaOut(`tell application "iTerm2" to return id of current window`)
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

func liveWindows(t *testing.T) map[int][]termPane {
	t.Helper()
	var panes []termPane
	var err error
	for i := 0; i < 20; i++ {
		if panes, err = terminal.ListPanes(); err == nil {
			break
		}
		t.Logf("ListPanes retry: %v", err)
		time.Sleep(250 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("ListPanes: %v", err)
	}
	m := map[int][]termPane{}
	for _, p := range panes {
		m[p.Window] = append(m[p.Window], p)
	}
	return m
}

func liveNewWindows(before, after map[int][]termPane) []int {
	var ids []int
	for id := range after {
		if _, ok := before[id]; !ok {
			ids = append(ids, id)
		}
	}
	return ids
}

func liveWait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// liveExitWindows types `exit` into every pane of ids, so each window closes by
// itself. CloseWindows would go through iTerm's "Prompt before closing" dialog;
// it only runs for a window still open after that.
func liveExitWindows(t *testing.T, ids []int) {
	t.Helper()
	want := map[int]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for id, panes := range liveWindows(t) {
		if want[id] {
			for _, p := range panes {
				_, _ = terminal.Type(p.UUID, []byte("exit"), true)
			}
		}
	}
	var left []int
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		left = nil
		for id := range liveWindows(t) {
			if want[id] {
				left = append(left, id)
			}
		}
		if len(left) == 0 {
			return
		}
	}
	t.Errorf("windows still open after exit: %v; closing them", left)
	_ = terminal.CloseWindows(left)
}

func liveTabCount(panes []termPane) int {
	tabs := map[int]bool{}
	for _, p := range panes {
		tabs[p.Tab] = true
	}
	return len(tabs)
}

func TestLiveIdentity(t *testing.T) {
	if !terminal.Available() {
		t.Fatal("Available: false inside iTerm")
	}
	if terminal.EnvKey() != "ITERM_SESSION_ID" {
		t.Fatalf("EnvKey = %q", terminal.EnvKey())
	}
	pane, tab := ownPaneID(os.Getenv), ownTabID(os.Getenv)
	if pane == "" || tab == "" {
		t.Fatalf("own pane %q tab %q", pane, tab)
	}
	if got := psPaneRef(os.Getpid()); got != os.Getenv("ITERM_SESSION_ID") {
		t.Errorf("psPaneRef(self) = %q, want %q", got, os.Getenv("ITERM_SESSION_ID"))
	}
	panes, err := terminal.ListPanes()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range panes {
		if p.UUID == pane {
			found = true
			if p.TTY == "" {
				t.Error("own pane has no tty")
			}
		}
	}
	if !found {
		t.Errorf("own pane %s not in ListPanes (%d panes)", pane, len(panes))
	}
	if w := terminal.PaneWindows([]string{pane, "not-a-pane"}); w[pane] == "" || len(w) != 1 {
		t.Errorf("PaneWindows = %v", w)
	}
	t.Logf("SinglePane=%v panes=%d", terminal.SinglePane(), len(panes))

	colors, err := terminal.TabColors()
	if err != nil {
		t.Errorf("TabColors: %v", err)
	}
	t.Logf("TabColors: %d coloured panes", len(colors))
	if !terminal.FocusWatchReady(homeDir()) {
		t.Error("FocusWatchReady: false with venv + API on")
	}
}

func TestLiveScratchWindow(t *testing.T) {
	var opened []int
	t.Cleanup(func() {
		if len(opened) > 0 {
			liveExitWindows(t, opened)
		}
	})
	// RestoreWindow: one plain tab, one workspace tab.
	before := liveWindows(t)
	ok, err := terminal.RestoreWindow([]restoreTab{
		{Label: "plain", Shell: "echo live-plain"},
		{Label: "skipped", Skip: "test"},
		{Label: "ws", Agent: "echo live-agent", Tail: "echo live-tail", Shell: "echo live-shell"},
	})
	if err != nil || !ok {
		t.Fatalf("RestoreWindow: ok=%v err=%v", ok, err)
	}
	var after map[int][]termPane
	liveWait(t, "the restored window", func() bool {
		after = liveWindows(t)
		return len(liveNewWindows(before, after)) == 1
	})
	scratch := liveNewWindows(before, after)[0]
	opened = append(opened, scratch)
	liveWait(t, "the restored panes", func() bool {
		after = liveWindows(t)
		return len(after[scratch]) == 4
	})
	if n := liveTabCount(after[scratch]); n != 2 {
		t.Fatalf("restored window has %d tabs, want 2", n)
	}
	var plain string
	for _, p := range after[scratch] {
		if p.Tab == 1 {
			plain = p.UUID
		}
	}
	if ok, err := terminal.RestoreWindow([]restoreTab{{Skip: "all"}}); ok || err != nil {
		t.Errorf("RestoreWindow(all skipped) = %v, %v", ok, err)
	}

	// Type / SendKeys into the plain tab.
	liveWait(t, "the plain shell", func() bool { return strings.Contains(livePaneContents(t, plain), "live-plain") })
	time.Sleep(time.Second)
	if ok, err := terminal.Type(plain, messageKeys("echo typed-$((40+2))-ok"), true); err != nil || !ok {
		t.Fatalf("Type: ok=%v err=%v", ok, err)
	}
	liveWait(t, "typed output", func() bool { return strings.Contains(livePaneContents(t, plain), "typed-42-ok") })
	if err := terminal.SendKeys(plain, []byte("echo sent-$((400+56))-ok\r")); err != nil {
		t.Fatalf("SendKeys: %v", err)
	}
	liveWait(t, "sent output", func() bool { return strings.Contains(livePaneContents(t, plain), "sent-456-ok") })
	if ok, err := terminal.Type("00000000-0000-0000-0000-000000000000", []byte("x"), false); ok || err != nil {
		t.Errorf("Type(gone pane) = %v, %v; want false, nil", ok, err)
	}

	// SetTabTitle (Python API).
	if err := terminal.SetTabTitle(plain, "entire-tail live ✅"); err != nil {
		t.Errorf("SetTabTitle: %v", err)
	}

	// SplitTailPane: the plain tab is a single pane, so it splits; a second
	// call is refused.
	if err := terminal.SplitTailPane(plain, "echo split-agent", "echo split-shell"); err != nil {
		t.Fatalf("SplitTailPane: %v", err)
	}
	liveWait(t, "the split", func() bool {
		n := 0
		for _, p := range liveWindows(t)[scratch] {
			if p.Tab == 1 {
				n++
			}
		}
		return n == 3
	})
	if err := terminal.SplitTailPane(plain, "x", "y"); err == nil || !strings.Contains(err.Error(), "already has split panes") {
		t.Errorf("second SplitTailPane: %v", err)
	}
	if err := terminal.SplitTailPane("00000000-0000-0000-0000-000000000000", "x", "y"); err == nil {
		t.Error("SplitTailPane on a missing pane should fail")
	}

	// OpenTabInWindow: into the scratch window, then into a gone window.
	id, err := terminal.OpenTabInWindow(strconv.Itoa(scratch), restoreTab{Agent: "echo phone-a", Tail: "echo phone-b", Shell: "echo phone-c"})
	if err != nil || id != strconv.Itoa(scratch) {
		t.Fatalf("OpenTabInWindow(scratch) = %q, %v", id, err)
	}
	liveWait(t, "the phone tab", func() bool { return liveTabCount(liveWindows(t)[scratch]) == 3 })
	before = liveWindows(t)
	id, err = terminal.OpenTabInWindow("999999", restoreTab{Agent: "echo phone2", Tail: "echo t", Shell: "echo s"})
	if err != nil || id == "" {
		t.Fatalf("OpenTabInWindow(gone) = %q, %v", id, err)
	}
	n, _ := strconv.Atoi(id)
	opened = append(opened, n)
	liveWait(t, "the phone window", func() bool { return len(liveWindows(t)[n]) == 3 })

	// OpenWorkspace not in place: a new window started with the agent.
	before = liveWindows(t)
	if err := terminal.OpenWorkspace(workspaceLaunch{Agent: "echo ws-a", Tail: "echo ws-b", Shell: "echo ws-c"}); err != nil {
		t.Fatalf("OpenWorkspace: %v", err)
	}
	liveWait(t, "the workspace window", func() bool {
		after = liveWindows(t)
		return len(liveNewWindows(before, after)) == 1
	})
	ws := liveNewWindows(before, after)[0]
	opened = append(opened, ws)
	liveWait(t, "the workspace panes", func() bool { return len(liveWindows(t)[ws]) == 3 })

	// OpenTabs adds to the CURRENT window; only run it when that is ours.
	if front := liveFrontWindow(t); front == ws {
		if err := terminal.OpenTabs([]restoreTab{{Agent: "echo ot-a", Tail: "echo ot-b", Shell: "echo ot-c"}}, false); err != nil {
			t.Fatalf("OpenTabs: %v", err)
		}
		liveWait(t, "OpenTabs tab", func() bool { return liveTabCount(liveWindows(t)[ws]) == 2 })
		if err := terminal.OpenTabs([]restoreTab{{Agent: "echo ot2-a", Tail: "echo ot2-b", Shell: "echo ot2-c"}}, true); err != nil {
			t.Fatalf("OpenTabs(selectNew): %v", err)
		}
		liveWait(t, "OpenTabs selectNew tab", func() bool { return liveTabCount(liveWindows(t)[ws]) == 3 })
	} else {
		t.Errorf("front window is %d, not the scratch %d: skipped OpenTabs so it can't land in a real window", front, ws)
	}

	// ShowPartners from our own pane to the scratch window's plain pane.
	if err := terminal.ShowPartners(ownPaneID(os.Getenv), []string{plain}); err != nil {
		t.Errorf("ShowPartners: %v", err)
	}
	if w := terminal.PaneWindows([]string{plain}); w[plain] != strconv.Itoa(scratch) {
		t.Errorf("PaneWindows(plain) = %v, want %d", w, scratch)
	}
}

func TestLiveWatchFocus(t *testing.T) {
	start, desc, err := terminal.WatchFocus(homeDir())
	if err != nil {
		t.Fatal(err)
	}
	events, stop, err := start()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	t.Logf("watcher: %s", desc)
	timeout := time.After(15 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.err != nil {
				t.Fatalf("watcher died: %v", ev.err)
			}
			if ev.uuid == paneLinkReadyLine {
				t.Log("connected")
				return
			}
		case <-timeout:
			t.Fatal("no !ready from the watcher")
		}
	}
}
