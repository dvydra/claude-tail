package main

// serve_tabcolor.go: the tab colour of each running session's pane, for the
// phone widget's badge (the Stream Deck monitor's top-left dot).
//
// Reading colours costs most of a second on iTerm (see serveTabColorsRun), so
// it never runs on a request: /v1/sessions reads the last answer and, when that
// is older than tabColorTTL, starts one refresh in the background. A session's
// first listing has no colour; the next one does. When the terminal can't say,
// every session just has no badge.

import (
	"sync"
	"time"
)

const tabColorTTL = 20 * time.Second

// tabColors caches pane colours by claude pid, and each pid's pane, since a
// process never changes pane and `ps eww` per session per refresh adds up.
type tabColors struct {
	run     func() (map[string]string, error) // pane id → colour; nil: never ask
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
	if byPane, err := t.run(); err == nil {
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
