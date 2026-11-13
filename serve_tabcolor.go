package main

// serve_tabcolor.go: the iTerm tab colour of each running session's pane, for
// the phone widget's badge (the Stream Deck monitor's top-left dot).
//
// AppleScript can't read a tab colour (the tab.* colour variables come back
// `missing value`, verified on iTerm 3.6), so this goes through iTerm's Python
// API with the embedded tabcolor.py, run by `uv` the way tabtitle.py is. That
// costs most of a second, so it never runs on a request: /v1/sessions reads the
// last answer and, when that is older than tabColorTTL, starts one refresh in
// the background. A session's first listing has no colour; the next one does.
// Without uv, or with iTerm's API off, every session just has no badge.

import (
	_ "embed"
	"errors"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed tabcolor.py
var tabColorPy string

const tabColorTTL = 20 * time.Second

// serveTabColorsRun runs tabcolor.py. newServer wires it in; a server built
// any other way (every test) has no runner and never asks iTerm.
func serveTabColorsRun() (string, error) {
	uv, err := exec.LookPath("uv")
	if err != nil {
		return "", errors.New("uv not on PATH")
	}
	out, err := exec.Command(uv, "run", "-q", "--with", "iterm2", "python", "-I", "-c", tabColorPy).Output()
	return string(out), err
}

// tabColors caches pane colours by claude pid, and each pid's pane, since a
// process never changes pane and `ps eww` per session per refresh adds up.
type tabColors struct {
	run     func() (string, error) // nil: never ask iTerm
	mu      sync.Mutex
	byPID   map[int]string
	paneOf  map[int]string
	at      time.Time
	running bool
}

// colors returns the cached colours and, when they're stale, starts a refresh
// for the given pids in the background.
func (t *tabColors) colors(now time.Time, pids []int, pane func(pid int) string) map[int]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.run != nil && !t.running && now.Sub(t.at) > tabColorTTL && len(pids) > 0 {
		t.running = true
		go t.refresh(now, pids, pane)
	}
	return t.byPID
}

func (t *tabColors) refresh(now time.Time, pids []int, pane func(pid int) string) {
	t.mu.Lock()
	known := map[int]string{}
	for k, v := range t.paneOf {
		known[k] = v
	}
	t.mu.Unlock()

	panes := map[int]string{}
	for _, pid := range pids {
		p, ok := known[pid]
		if !ok {
			p = pane(pid)
		}
		panes[pid] = p
	}
	out := map[int]string{}
	if raw, err := t.run(); err == nil {
		byPane := parseTabColors(raw)
		for pid, p := range panes {
			if c := byPane[p]; c != "" && p != "" {
				out[pid] = c
			}
		}
	}

	t.mu.Lock()
	t.paneOf = panes // drops pids that are gone
	t.byPID = out
	t.at = now
	t.running = false
	t.mu.Unlock()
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

// attachTabColors fills each running session's TabColor from the cache.
func (s *server) attachTabColors(groups []apiGroup) {
	var pids []int
	for _, g := range groups {
		for _, ss := range g.Sessions {
			if ss.Running && ss.PID > 0 {
				pids = append(pids, ss.PID)
			}
		}
	}
	colors := s.tabs.colors(s.now(), pids, s.paneOf)
	for gi := range groups {
		for si := range groups[gi].Sessions {
			ss := &groups[gi].Sessions[si]
			if ss.Running {
				ss.TabColor = colors[ss.PID]
			}
		}
	}
}
