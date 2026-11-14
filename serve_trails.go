package main

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"
)

// ── T1/T2: a session's trails, as the tail's status lines and `g` panel ──

// apiTrailLine is one status line: what the tail prints into the transcript
// when a watched change moves. Offset is the transcript byte offset it was
// printed at, so the app can put it in place among the records.
type apiTrailLine struct {
	Text   string `json:"text"`
	Sev    string `json:"sev"` // neutral | good | warn | bad | merged
	URL    string `json:"url,omitempty"`
	Offset int64  `json:"offset"`
	At     int64  `json:"at"` // unix seconds
}

type apiTrailGate struct {
	Key       string `json:"key"`
	Outcome   string `json:"outcome,omitempty"` // passed | failed | "" while running
	Last      string `json:"last,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Rationale string `json:"rationale,omitempty"`
	Blocking  bool   `json:"blocking,omitempty"`
}

type apiTrailAgent struct {
	Name      string `json:"name"`
	Verdict   string `json:"verdict,omitempty"`
	RunStatus string `json:"runStatus,omitempty"`
	Sev       string `json:"sev"`
}

type apiTrailFinding struct {
	Severity string `json:"severity"`
	Author   string `json:"author,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Body     string `json:"body"`
}

// apiTrailChange is one watched change, the `g` panel's card for it.
type apiTrailChange struct {
	Key          string            `json:"key"`
	Label        string            `json:"label"`   // claude-tail/26
	Project      string            `json:"project"` // P52
	ProjectTitle string            `json:"projectTitle,omitempty"`
	Title        string            `json:"title,omitempty"`
	URL          string            `json:"url,omitempty"`
	ProjectURL   string            `json:"projectUrl,omitempty"`
	Status       string            `json:"status,omitempty"`
	Branch       string            `json:"branch,omitempty"`
	Base         string            `json:"base,omitempty"`
	Headline     string            `json:"headline"` // the merge state in words
	HeadlineHint string            `json:"headlineHint,omitempty"`
	HeadlineSev  string            `json:"headlineSev"`
	Mergeable    bool              `json:"mergeable"`
	BehindBy     int               `json:"behindBy,omitempty"`
	Conflict     string            `json:"conflict,omitempty"`
	Gates        []apiTrailGate    `json:"gates"`
	Agents       []apiTrailAgent   `json:"agents"`
	Findings     []apiTrailFinding `json:"findings"`
	FetchedAt    int64             `json:"fetchedAt"`
}

func sevName(s trailSev) string {
	switch s {
	case trailSevGood:
		return "good"
	case trailSevWarn:
		return "warn"
	case trailSevBad:
		return "bad"
	case trailSevMerged:
		return "merged"
	}
	return "neutral"
}

func toAPITrailChange(s changeState) apiTrailChange {
	head, hint, hsev := trailMergeHeadline(s)
	c := apiTrailChange{
		Key: s.Ref.Key(), Label: s.Ref.Label(), Project: "P" + strconv.Itoa(s.ProjectNumber), ProjectTitle: s.ProjectTitle,
		Title: s.Title, URL: s.URL, ProjectURL: s.ProjectURL, Status: s.Status, Branch: s.Branch, Base: s.Base,
		Headline: head, HeadlineHint: hint, HeadlineSev: sevName(hsev), Mergeable: s.Mergeable, BehindBy: s.BehindBy, Conflict: s.Conflict,
		Gates: []apiTrailGate{}, Agents: []apiTrailAgent{}, Findings: []apiTrailFinding{}, FetchedAt: s.FetchedAt.Unix(),
	}
	for _, g := range s.Gates {
		c.Gates = append(c.Gates, apiTrailGate{Key: g.Key, Outcome: g.Outcome, Last: g.Last, Detail: g.Detail,
			Rationale: g.Rationale, Blocking: g.Blocking})
	}
	for _, a := range s.Agents {
		c.Agents = append(c.Agents, apiTrailAgent{Name: a.Name, Verdict: a.Verdict, RunStatus: a.RunStatus, Sev: sevName(a.Sev)})
	}
	for _, f := range s.Findings {
		c.Findings = append(c.Findings, apiTrailFinding{Severity: f.Severity, Author: f.Author, File: f.File, Line: f.Line, Body: f.Body})
	}
	return c
}

// trailLineFor is the status line an update prints, without terminal escapes.
func trailLineFor(u trailUpdate, offset int64, at time.Time) apiTrailLine {
	return apiTrailLine{Text: trailLineText(u.State, u.Events, false), Sev: sevName(trailLineSev(u.Events)),
		URL: u.State.URL, Offset: offset, At: at.Unix()}
}

// sessionTrails is one session's tracker, run for as long as the phone keeps
// looking at it.
type sessionTrails struct {
	tracker *trailTracker
	cancel  context.CancelFunc

	mu     sync.Mutex
	path   string
	offset int64 // transcript bytes already fed to the tracker
	states map[string]changeState
	lines  []apiTrailLine
	used   time.Time
}

// trailIdle is how long a tracker runs after the phone last asked about it.
const trailIdle = 10 * time.Minute

// observe feeds the tracker what was written since the last call.
func (st *sessionTrails) observe() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.offset = appendStep(st.path, st.offset, func(line []byte) {
		st.tracker.Observe(trailMentionsInLine(line))
	})
}

func (st *sessionTrails) apply(u trailUpdate, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := u.State.Ref.Key()
	if u.Dropped {
		delete(st.states, k)
	} else {
		st.states[k] = u.State
	}
	if len(u.Events) > 0 {
		st.lines = append(st.lines, trailLineFor(u, st.offset, now))
	}
}

func (st *sessionTrails) snapshot() (branch string, changes []apiTrailChange, lines []apiTrailLine, errs map[string]string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	keys := make([]string, 0, len(st.states))
	for k := range st.states {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	changes = []apiTrailChange{}
	for _, k := range keys {
		changes = append(changes, toAPITrailChange(st.states[k]))
	}
	lines = append([]apiTrailLine{}, st.lines...)
	return st.tracker.Branch(), changes, lines, st.tracker.Errors()
}

// sessionTrailsFor returns the session's tracker, starting one the first time,
// and stops trackers nobody has asked about for trailIdle.
func (s *server) sessionTrailsFor(id, path string) *sessionTrails {
	s.trailMu.Lock()
	defer s.trailMu.Unlock()
	now := s.now()
	for k, st := range s.trailBy {
		st.mu.Lock()
		idle := now.Sub(st.used) > trailIdle
		st.mu.Unlock()
		if idle && k != id {
			st.cancel()
			delete(s.trailBy, k)
		}
	}
	if s.trailBy == nil {
		s.trailBy = map[string]*sessionTrails{}
	}
	st, ok := s.trailBy[id]
	if !ok || st.path != path {
		if ok {
			st.cancel()
		}
		ch := make(chan trailUpdate, 16)
		ctx, cancel := context.WithCancel(context.Background())
		st = &sessionTrails{
			tracker: newTrailTracker(trailTrackerDeps{Run: s.trailRun, Now: s.now, Home: s.home, Watch: s.trailWatch}, ch),
			cancel:  cancel, path: path, states: map[string]changeState{},
		}
		st.tracker.Follow(path)
		go st.tracker.Run(ctx)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case u := <-ch:
					st.apply(u, s.now())
				}
			}
		}()
		s.trailBy[id] = st
	}
	st.mu.Lock()
	st.used = now
	st.mu.Unlock()
	return st
}

func (s *server) sessionTrails(w http.ResponseWriter, r *http.Request) {
	p, ok := s.transcript(w, r)
	if !ok {
		return
	}
	if s.trailRun == nil {
		writeJSON(w, map[string]any{"enabled": false, "changes": []apiTrailChange{}, "lines": []apiTrailLine{}})
		return
	}
	st := s.sessionTrailsFor(r.PathValue("id"), p)
	st.observe()
	branch, changes, lines, errs := st.snapshot()
	writeJSON(w, map[string]any{"enabled": true, "branch": branch, "changes": changes, "lines": lines, "errors": errs})
}

// ── T4: the trails dashboard (`entire trails`) ──

type apiTrailsSession struct {
	Key    string `json:"key"`
	ID     string `json:"id"`
	Agent  Agent  `json:"agent"`
	Name   string `json:"name,omitempty"`
	Active bool   `json:"active"`
}

type apiTrailsRow struct {
	Key      string             `json:"key"`
	URL      string             `json:"url"`
	Repo     string             `json:"repo"`
	Title    string             `json:"title,omitempty"`
	Status   string             `json:"status,omitempty"`
	Branch   string             `json:"branch,omitempty"`
	Active   bool               `json:"active"` // "Right now": an active session on its branch
	LastAt   int64              `json:"lastAt"`
	Stale    bool               `json:"stale,omitempty"` // metadata fetch failing; title is the last known
	Sessions []apiTrailsSession `json:"sessions"`
}

func trailsRows(c trailsCatalog, now time.Time) []apiTrailsRow {
	out := []apiTrailsRow{}
	for _, r := range selectTrails(c, now, "") {
		row := apiTrailsRow{Key: r.Key, URL: r.Trail.URL, Repo: r.Trail.Repo, Title: r.Trail.Title, Status: r.Trail.Status,
			Branch: r.Trail.Branch, Active: r.Active, LastAt: r.LastAt, Stale: r.Trail.MetadataError != "",
			Sessions: []apiTrailsSession{}}
		for _, k := range r.SessionKeys {
			ss := c.Sessions[k]
			row.Sessions = append(row.Sessions, apiTrailsSession{Key: k, ID: ss.ID, Agent: ss.Agent, Name: ss.Name, Active: ss.Active})
		}
		out = append(out, row)
	}
	return out
}

// trailsScanFor is how long a phone request keeps the collector scanning,
// when the background daemon isn't installed.
const trailsScanFor = 90 * time.Second

func (s *server) trailsDashboard(w http.ResponseWriter, _ *http.Request) {
	c, err := s.loadTrails()
	if err != nil {
		http.Error(w, "trails catalog: "+err.Error(), http.StatusInternalServerError)
		return
	}
	now := s.now()
	// A stale catalog means nothing is collecting: run the foreground
	// collector for a while, as `entire trails` does while it's open.
	if s.trailsCollect != nil && now.Unix()-c.UpdatedAt > 30 {
		s.trailMu.Lock()
		if !s.trailsScanning {
			s.trailsScanning = true
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), trailsScanFor)
				defer cancel()
				_ = s.trailsCollect(ctx)
				s.trailMu.Lock()
				s.trailsScanning = false
				s.trailMu.Unlock()
			}()
		}
		s.trailMu.Unlock()
	}
	writeJSON(w, map[string]any{"updatedAt": c.UpdatedAt, "trails": trailsRows(c, now)})
}
