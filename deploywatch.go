package main

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// deploywatch.go — the tail's half of `entire-tail deploys watch`. It reads
// the watches registered on the sessions it follows, re-checks them when
// fleet (or the source repo) moves, and hands the render goroutine a line
// whenever a region count changes. The render goroutine prints it as a band
// and sends the same text to the session as an FYI.

// deployUpdate is one change to print and send.
type deployUpdate struct {
	Line string // the band's text
	FYI  string // what the session is sent
}

type deployWatcherDeps struct {
	Home   string
	Fleet  string
	Now    func() time.Time
	Check  func(fleet, repo, sha string) (deployStatus, error)
	Status func() map[string]string // repo-fetch status: path → its line; nil if unreadable
}

type deployWatcher struct {
	d   deployWatcherDeps
	out chan<- deployUpdate

	mu       sync.Mutex
	sessions []string

	last  map[string]map[string]string // watch key → counts we last reported
	stamp map[string]string            // watch key → repo-fetch lines it was checked at
	at    map[string]time.Time         // watch key → when it was last checked
}

func newDeployWatcher(d deployWatcherDeps, out chan<- deployUpdate) *deployWatcher {
	return &deployWatcher{d: d, out: out, last: map[string]map[string]string{}, stamp: map[string]string{}, at: map[string]time.Time{}}
}

// Follow adds the session at path; earlier ones stay, so a watch registered
// before a /clear is still carried out after it.
func (w *deployWatcher) Follow(path string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if sid := sessionIDFromPath(path); sid != "" && !inList(sid, w.sessions) {
		w.sessions = append(w.sessions, sid)
	}
}

// deployRecheck is how often a watch is checked even when the fetch status
// says nothing moved (status file missing, or a fetch it didn't record).
const deployRecheck = 5 * time.Minute

func (w *deployWatcher) Run(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		w.step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func deployWatchKey(sid string, dw deployWatch) string {
	return sid + "\x00" + dw.Repo + "\x00" + dw.SHA
}

func (w *deployWatcher) step(ctx context.Context) {
	w.mu.Lock()
	sessions := append([]string(nil), w.sessions...)
	w.mu.Unlock()
	now := w.d.Now()
	var status map[string]string
	for _, sid := range sessions {
		for _, dw := range readDeployWatches(w.d.Home, sid) {
			if ctx.Err() != nil {
				return
			}
			key := deployWatchKey(sid, dw)
			if now.Sub(dw.Added) > deployWatchTTL {
				w.drop(sid, dw)
				continue
			}
			if status == nil {
				status = w.d.Status()
				if status == nil {
					status = map[string]string{}
				}
			}
			stamp := status[w.d.Fleet] + "\n" + status[dw.Repo]
			if at, ok := w.at[key]; ok && stamp == w.stamp[key] && now.Sub(at) < deployRecheck {
				continue
			}
			w.stamp[key], w.at[key] = stamp, now
			st, err := w.d.Check(w.d.Fleet, dw.Repo, dw.SHA)
			if err != nil {
				continue // a missing clone or a bad fetch stays quiet; the CLI shows errors
			}
			prev := w.last[key]
			if prev == nil {
				prev = dw.Seen
			}
			if line := deployChangeText(st, prev); line != "" {
				select {
				case w.out <- deployUpdate{Line: line, FYI: deployFYIText(st, line)}:
				case <-ctx.Done():
					return
				}
			}
			w.last[key] = st.Counts()
			if st.Done() {
				w.drop(sid, dw)
			}
		}
	}
}

func (w *deployWatcher) drop(sid string, dw deployWatch) {
	key := deployWatchKey(sid, dw)
	delete(w.last, key)
	delete(w.stamp, key)
	delete(w.at, key)
	_ = updateDeployWatches(w.d.Home, sid, func(ws []deployWatch) []deployWatch {
		var keep []deployWatch
		for _, o := range ws {
			if o.SHA != dw.SHA || o.Repo != dw.Repo {
				keep = append(keep, o)
			}
		}
		return keep
	})
}

func deployFYIText(st deployStatus, line string) string {
	text := "FYI from entire-tail, no action needed unless it changes your plan: " + strings.TrimPrefix(line, "⇡ ") + " (fleet pins; pods pick a pin up a few minutes after it lands)."
	if st.Done() {
		return text + " Watch finished."
	}
	return text + " Stop with `entire-tail deploys unwatch " + st.Short + "`."
}

// repoFetchStatus reads io.entire.repo-fetch's status file: one line per clone,
// path first. A line changes whenever that clone is fetched.
func repoFetchStatus(home string) map[string]string {
	f, err := os.Open(filepath.Join(home, ".cache", "repo-fetch", "status.tsv"))
	if err != nil {
		return nil
	}
	defer f.Close()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		path, _, _ := strings.Cut(sc.Text(), "\t")
		m[path] = sc.Text()
	}
	return m
}

func defaultDeployWatcherDeps(home string) deployWatcherDeps {
	return deployWatcherDeps{
		Home:  home,
		Fleet: deployFleetDir(home, os.Getenv),
		Now:   time.Now,
		Check: func(fleet, repo, sha string) (deployStatus, error) {
			return checkDeploys(fleet, repo, sha, true)
		},
		Status: func() map[string]string { return repoFetchStatus(home) },
	}
}
