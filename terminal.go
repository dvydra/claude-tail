package main

// Terminal is the terminal app entire-tail lays panes out in, types into, and
// reads pane placement from. Code outside iterm.go reaches the terminal only
// through terminal; itermTerminal is the one implementation.
//
// A pane's processes carry an environment variable naming it (EnvKey). Its raw
// value is a "pane ref": PaneOf turns one into the pane id every other method
// takes, and TabOf into an id that every pane of one tab shares.
type Terminal interface {
	// Available reports whether this terminal can take new panes here.
	Available() bool
	// SinglePane reports whether the current tab holds exactly one pane.
	SinglePane() bool

	EnvKey() string
	PaneOf(ref string) string
	TabOf(ref string) string

	// OpenWorkspace lays out w beside this pane, or in a new window when
	// !w.InPlace.
	OpenWorkspace(w workspaceLaunch) error
	// SplitTailPane builds the workspace around pane, which keeps running the
	// tail. A refusal (the tab is already split) comes back as the error.
	SplitTailPane(pane, agent, shell string) error
	// OpenTabs adds a workspace tab per entry of tabs to the current window.
	// selectNew leaves the new tab selected; otherwise the tab we started in is.
	OpenTabs(tabs []restoreTab, selectNew bool) error
	// OpenTabInWindow adds a workspace tab to window, creating the window when
	// it is gone, and returns the window it landed in ("" if unknown).
	OpenTabInWindow(window string, t restoreTab) (string, error)
	// RestoreWindow opens one new window holding every tab that isn't skipped.
	// opened is false when there was nothing to open.
	RestoreWindow(tabs []restoreTab) (opened bool, err error)
	ListPanes() ([]termPane, error)
	CloseWindows(ids []int) error

	// Type types keys into pane, then Enter when submit. ok is false when the
	// pane has gone.
	Type(pane string, keys []byte, submit bool) (ok bool, err error)
	// SendKeys passes keystrokes to pane as if typed (send mode).
	SendKeys(pane string, b []byte) error

	SetTabTitle(pane, title string) error
	// TabColors maps pane ids to their tab's colour name.
	TabColors() (map[string]string, error)

	// PaneWindows maps each pane id to the window holding it. Panes not on
	// screen are absent.
	PaneWindows(panes []string) map[string]string
	// ShowPartners selects the tab of each partner pane that sits in a window
	// other than focused's.
	ShowPartners(focused string, partners []string) error
	// FocusWatchReady reports whether WatchFocus can work here.
	FocusWatchReady(home string) bool
	// WatchFocus prepares a focus watcher. start runs one and reports each
	// newly focused pane id on events, plus paneLinkReadyLine once it is
	// connected; the channel closes after an event carrying the error it ended
	// with. desc names the watcher for the log.
	WatchFocus(home string) (start func() (events <-chan paneLinkEvent, stop func(), err error), desc string, err error)
}

var terminal Terminal = itermTerminal{}

// termPane is one pane on screen. TTY is the bare name ("ttys003") that joins
// it to its processes, "" when the terminal reports none.
type termPane struct {
	Window, Tab int
	UUID, TTY   string
}

// ownPaneID is the pane this process runs in, "" when the terminal can't say.
func ownPaneID(getenv func(string) string) string {
	return terminal.PaneOf(getenv(terminal.EnvKey()))
}

// ownTabID is the tab this process runs in, "" when the terminal can't say.
func ownTabID(getenv func(string) string) string {
	return terminal.TabOf(getenv(terminal.EnvKey()))
}
