package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// trailtrack.go — which trails a tail watches, and when it polls them.
//
// Two sources: the change on the session's current branch ("pushing"), and
// trails the transcript names ("reviewing", via trailMentionsInLine). The
// tracker runs on its own goroutine; it never touches the screen. Updates go
// out on a channel only when a fetch produced events, so the render goroutine
// prints a line exactly when something changed. Errors are kept for the modal
// and never sent: a tail must stay quiet when `entire` is logged out or offline.

const (
	trailMentionMaxAge = 24 * time.Hour
	trailMaxTracked    = 10
)

type trailUpdate struct {
	State   changeState
	Events  []trailEvent
	Dropped bool // merged or closed: this was its last line
	// Baseline is the first look at this change in this process: its state as
	// found, not a change. Shown in the tail, never sent as a trail FYI.
	Baseline bool
}

type trailTrackerDeps struct {
	Run  wtfCommandRunner
	Now  func() time.Time
	Home string
	// Watch streams a change's events (trailwatch.go). Nil: poll only.
	Watch trailWatchFunc
}

type trailExpansion struct {
	refs []trailRef
	at   time.Time
}

type trailTracker struct {
	deps trailTrackerDeps
	out  chan<- trailUpdate

	mu       sync.Mutex
	mentions map[string]trailMention // by ref key, or "?"+partial+"@"+cwd
	path     string
	refresh  bool
	errs     map[string]string
	branch   string               // the session's branch, for the modal's "nothing found" line
	ignored  map[string]bool      // removed in the g panel, also saved per session (trailignore.go)
	sessions []string             // every session id followed this run, newest last
	poked    map[string]time.Time // a stream event per key: refetch with state newer than this

	wake  chan struct{} // Refresh: step now rather than at the next tick
	steps atomic.Int64  // completed steps (tests)

	// Below: touched only by step, which runs on one goroutine.
	prev       map[string]*changeState
	due        map[string]time.Time
	dropped    map[string]bool
	pushing    trailRef
	pushKey    string    // cwd|branch the pushing lookup was made for
	pushAt     time.Time // when that lookup ran
	head       string
	remotes    map[string]string // cwd → forge/owner/repo
	expansions map[string]trailExpansion
	published  string // the tracked list last written, to skip identical writes
	watches    map[string]*trailWatch
}

// trailExecRun is the real command runner. Tests pass a fake instead.
func trailExecRun(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	return cmd.Output()
}

func newTrailTracker(deps trailTrackerDeps, out chan<- trailUpdate) *trailTracker {
	return &trailTracker{
		deps: deps, out: out,
		mentions: map[string]trailMention{}, errs: map[string]string{}, ignored: map[string]bool{},
		prev: map[string]*changeState{}, due: map[string]time.Time{}, dropped: map[string]bool{},
		remotes: map[string]string{}, expansions: map[string]trailExpansion{},
		poked: map[string]time.Time{}, watches: map[string]*trailWatch{},
		wake: make(chan struct{}, 1),
	}
}

// Untrack stops watching a change, whatever mentions it again (the `x` key in
// the g panel). It is saved to the session's ignore list, so a restart keeps it.
func (t *trailTracker) Untrack(key string) {
	t.mu.Lock()
	t.ignored[key] = true
	delete(t.errs, key)
	sid := ""
	if n := len(t.sessions); n > 0 {
		sid = t.sessions[n-1]
	}
	t.mu.Unlock()
	if sid != "" {
		_, _ = setTrailIgnored(t.deps.Home, sid, true, key)
	}
	// Step now, so the change's watch stops at once, not at the next tick.
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// Unignore undoes Untrack, and an ignore from the CLI, for every session this
// run has followed.
func (t *trailTracker) Unignore(key string) {
	t.mu.Lock()
	delete(t.ignored, key)
	sids := append([]string(nil), t.sessions...)
	t.mu.Unlock()
	for _, sid := range sids {
		_, _ = setTrailIgnored(t.deps.Home, sid, false, key)
	}
}

// Ignored is every key ignored for the sessions this run has followed.
func (t *trailTracker) Ignored() map[string]bool {
	t.mu.Lock()
	out := make(map[string]bool, len(t.ignored))
	for k := range t.ignored {
		out[k] = true
	}
	sids := append([]string(nil), t.sessions...)
	t.mu.Unlock()
	for _, sid := range sids {
		for _, k := range readTrailIgnored(t.deps.Home, sid) {
			out[k] = true
		}
	}
	return out
}

// Branch is the session's current branch, as last read.
func (t *trailTracker) Branch() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.branch
}

func (t *trailTracker) Steps() int64 { return t.steps.Load() }

// Observe records mentions. Cheap and non-blocking: safe on the render goroutine.
func (t *trailTracker) Observe(ms []trailMention) {
	if len(ms) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, m := range ms {
		k := "?" + m.Partial + "@" + m.Cwd
		if !m.Ref.zero() {
			k = m.Ref.Key()
		}
		if old, ok := t.mentions[k]; !ok || m.At.After(old.At) {
			t.mentions[k] = m
		}
	}
}

// Follow names the transcript being tailed; its cwd decides the pushing branch.
// Each session id followed is remembered, so an ignore made before a /clear or
// a worktree fork still holds after the tail follows the next session.
func (t *trailTracker) Follow(path string) {
	t.mu.Lock()
	t.path = path
	if sid := sessionIDFromPath(path); sid != "" && !inList(sid, t.sessions) {
		t.sessions = append(t.sessions, sid)
	}
	t.mu.Unlock()
}

// Refresh makes the next step refetch everything, skipping the shared cache.
func (t *trailTracker) Refresh() {
	t.mu.Lock()
	t.refresh = true
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *trailTracker) Errors() map[string]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]string, len(t.errs))
	for k, v := range t.errs {
		out[k] = v
	}
	return out
}

func (t *trailTracker) setErr(key, msg string) {
	t.mu.Lock()
	if msg == "" {
		delete(t.errs, key)
	} else {
		t.errs[key] = msg
	}
	t.mu.Unlock()
}

// Run steps immediately, then every fast-poll interval or stream event, until
// ctx ends. Watches are children of ctx and end with it.
func (t *trailTracker) Run(ctx context.Context) {
	tick := time.NewTicker(trailFastPoll)
	defer tick.Stop()
	for {
		t.step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-t.wake:
		}
	}
}

func (t *trailTracker) git(ctx context.Context, dir string, args ...string) string {
	b, err := trailCall(ctx, t.deps.Run, dir, "git", args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// remote is the forge/owner/repo of cwd's origin, cached per cwd.
func (t *trailTracker) remote(ctx context.Context, cwd string) string {
	if r, ok := t.remotes[cwd]; ok {
		return r
	}
	r := trailsRepoRemote(t.git(ctx, cwd, "remote", "get-url", "origin"))
	t.remotes[cwd] = r
	return r
}

// updatePushing re-reads the session's branch and its change. It returns the
// pushing change's key when a new HEAD means it should be refetched now.
func (t *trailTracker) updatePushing(ctx context.Context, path string, now time.Time) (forced string) {
	if path == "" {
		return ""
	}
	cwd := sessionCwdNow(path)
	if cwd == "" {
		return ""
	}
	head := t.git(ctx, cwd, "rev-parse", "HEAD")
	branch := t.git(ctx, cwd, "branch", "--show-current")
	key := cwd + "|" + branch
	if branch != "" && (key != t.pushKey || (t.pushing.zero() && now.Sub(t.pushAt) >= trailSlowPoll)) {
		t.pushKey, t.pushAt, t.pushing = key, now, trailRef{}
		if repo := t.remote(ctx, cwd); repo != "" {
			if ref, ok, err := fetchBranchChange(ctx, t.deps.Run, repo, branch); err == nil && ok {
				t.pushing = ref
			}
		}
	}
	if branch == "" {
		t.pushing, t.pushKey = trailRef{}, ""
	}
	t.mu.Lock()
	t.branch = branch
	t.mu.Unlock()
	if head != "" && t.head != "" && head != t.head && !t.pushing.zero() {
		forced = t.pushing.Key()
	}
	if head != "" {
		t.head = head
	}
	return forced
}

// resolve turns a mention into a ref, using cwd's origin for a bare selector.
func (t *trailTracker) resolve(ctx context.Context, m trailMention) (trailRef, bool) {
	if !m.Ref.zero() {
		return m.Ref, true
	}
	if m.Cwd == "" {
		return trailRef{}, false
	}
	parts := strings.Split(t.remote(ctx, m.Cwd), "/")
	if len(parts) != 3 {
		return trailRef{}, false
	}
	if i := strings.LastIndexByte(m.Partial, '/'); i >= 0 {
		n, err := strconv.Atoi(m.Partial[i+1:])
		if err != nil || n <= 0 {
			return trailRef{}, false
		}
		return trailRef{trailRefChange, parts[0], parts[1], strings.ToLower(m.Partial[:i]), n}, true
	}
	n, err := strconv.Atoi(m.Partial)
	if err != nil || n <= 0 {
		return trailRef{}, false
	}
	return trailRef{Kind: trailRefProject, Forge: parts[0], Project: parts[1], Number: n}, true
}

func (t *trailTracker) expand(ctx context.Context, p trailRef, now time.Time) []trailRef {
	k := p.Key()
	if e, ok := t.expansions[k]; ok && now.Sub(e.at) < trailSlowPoll {
		return e.refs
	}
	refs, err := fetchProjectChanges(ctx, t.deps.Run, p)
	if err != nil {
		t.setErr(k, err.Error())
		refs = t.expansions[k].refs
	} else {
		t.setErr(k, "")
	}
	t.expansions[k] = trailExpansion{refs, now}
	return refs
}

// step is one tick: work out what to track, and fetch whatever is due.
func (t *trailTracker) step(ctx context.Context) {
	defer t.steps.Add(1)
	now := t.deps.Now()
	t.mu.Lock()
	path, refresh := t.path, t.refresh
	t.refresh = false
	mentions := make([]trailMention, 0, len(t.mentions))
	for _, m := range t.mentions {
		mentions = append(mentions, m)
	}
	sid := ""
	if n := len(t.sessions); n > 0 {
		sid = t.sessions[n-1]
	}
	t.mu.Unlock()
	ignored := t.Ignored()
	skip := func(k string) bool { return t.dropped[k] || ignored[k] }

	forced := map[string]bool{}
	if k := t.updatePushing(ctx, path, now); k != "" {
		forced[k] = true
	}
	poked := t.takePokes()

	type cand struct {
		ref trailRef
		at  time.Time
	}
	cands := map[string]cand{}
	consider := func(r trailRef, at time.Time) {
		k := r.Key()
		if skip(k) {
			return
		}
		if c, ok := cands[k]; !ok || at.After(c.at) {
			cands[k] = cand{r, at}
		}
	}
	for _, m := range mentions {
		if m.At.IsZero() || now.Sub(m.At) > trailMentionMaxAge {
			continue
		}
		r, ok := t.resolve(ctx, m)
		if !ok {
			continue
		}
		if r.Kind == trailRefProject {
			if skip(r.Key()) {
				continue
			}
			for _, c := range t.expand(ctx, r, now) {
				consider(c, m.At)
			}
			continue
		}
		consider(r, m.At)
	}
	list := make([]cand, 0, len(cands))
	for _, c := range cands {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].at.After(list[j].at) })
	if !t.pushing.zero() && !skip(t.pushing.Key()) {
		pk := t.pushing.Key()
		out := []cand{{t.pushing, now}}
		for _, c := range list {
			if c.ref.Key() != pk {
				out = append(out, c)
			}
		}
		list = out
	}
	if len(list) > trailMaxTracked {
		list = list[:trailMaxTracked]
	}

	send := func(u trailUpdate) bool {
		select {
		case t.out <- u:
			return true
		case <-ctx.Done():
			return false
		}
	}
	tracked := map[string]bool{}
	trackedRefs := map[string]trailRef{}
	for _, c := range list {
		k := c.ref.Key()
		tracked[k] = true
		trackedRefs[k] = c.ref
		after, pokedK := poked[k]
		if d, ok := t.due[k]; ok && now.Before(d) && !forced[k] && !refresh && !pokedK {
			continue
		}
		u, ok := t.fetch(ctx, c.ref, now, forced[k] || refresh, after)
		if ok && !send(u) {
			return
		}
	}
	t.reconcileWatches(ctx, trackedRefs, now)
	// A change that left the list (its project trail no longer lists it once
	// merged, its mention aged out, the cap or a branch switch pushed it off)
	// gets one last fetch, so a merge still prints. Otherwise it leaves the
	// modal quietly: Dropped with no events.
	for k, p := range t.prev {
		if tracked[k] || t.dropped[k] {
			continue
		}
		// Ignored: no last fetch, and no line. The update only tells the
		// panel to forget it (an ignore from the CLI never went through it).
		if ignored[k] {
			u := trailUpdate{State: *p, Dropped: true}
			delete(t.prev, k)
			delete(t.due, k)
			t.setErr(k, "")
			if !send(u) {
				return
			}
			continue
		}
		u, ok := t.fetch(ctx, p.Ref, now, true, time.Time{})
		if !ok || !u.Dropped {
			u = trailUpdate{State: *p, Dropped: true}
		}
		delete(t.prev, k)
		delete(t.due, k)
		t.setErr(k, "")
		if !send(u) {
			return
		}
	}
	t.publishTracked(sid, tracked)
}

// publishTracked writes what this tail tracks for `entire-tail trails
// tracked`, only when it changed.
func (t *trailTracker) publishTracked(sid string, tracked map[string]bool) {
	if sid == "" {
		return
	}
	states := make([]changeState, 0, len(tracked))
	for k := range tracked {
		if p := t.prev[k]; p != nil {
			states = append(states, *p)
		}
	}
	pk := ""
	if !t.pushing.zero() {
		pk = t.pushing.Key()
	}
	f := trailTrackedFile{Tracked: trailTrackedEntries(states, pk)}
	b, _ := json.Marshal(f)
	if string(b) == t.published {
		return
	}
	if writeTrailJSON(trailIgnorePath(t.deps.Home, sid, "tracked"), f) == nil {
		t.published = string(b)
	}
}

// fetch reads one change and diffs it against the last fetch. Every success
// is sent, events or not, so the modal always shows the latest state; the
// render goroutine prints a line only when there are events.
//
// after is when a stream event arrived: the shared cache counts only if it
// was fetched after that, so every tail on the machine hearing the same event
// still costs one set of calls.
func (t *trailTracker) fetch(ctx context.Context, ref trailRef, now time.Time, force bool, after time.Time) (trailUpdate, bool) {
	k := ref.Key()
	if force || (!after.IsZero() && !trailCacheNewer(t.deps.Home, ref, after)) {
		_ = os.Remove(trailCachePath(t.deps.Home, ref))
	}
	s, err := fetchChangeState(ctx, t.deps.Run, ref, t.deps.Home, now)
	if err != nil {
		t.setErr(k, err.Error())
		t.due[k] = now.Add(trailSlowPoll)
		return trailUpdate{}, false
	}
	t.setErr(k, "")
	prev := t.prev[k]
	evs := trailEvents(prev, s)
	settled := settleGates(prev, s)
	t.prev[k] = &settled
	if s.Running() && !t.streaming(k) {
		t.due[k] = now.Add(trailFastPoll)
	} else {
		t.due[k] = now.Add(trailSlowPoll)
	}
	done := s.Status == "merged" || s.Status == "closed"
	if done {
		t.dropped[k] = true
		delete(t.prev, k)
		// Already finished the first time we look: old news, not an event.
		if prev == nil {
			evs = nil
		}
	}
	return trailUpdate{State: s, Events: evs, Dropped: done, Baseline: prev == nil}, true
}
