package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Shapes copied from live responses (2026-11-13), with the text made up.
const testSessionsJSON = `{"trail_id":"T","sessions":[
 {"sessionId":"s1","displayName":"Emit Gate Status Change Events","customName":null,"agent":"Claude Code","model":"claude-opus-5-5","kind":null,"prompt":"go","stepCount":21,"inputTokens":100,"outputTokens":900,"cacheCreationTokens":1000,"cacheReadTokens":8000},
 {"sessionId":"s2","displayName":"","customName":"Mine","agent":"Codex","model":"gpt-5","kind":"agent_review","prompt":"x","stepCount":0,"inputTokens":0,"outputTokens":0,"cacheCreationTokens":0,"cacheReadTokens":0},
 {"sessionId":"s3","displayName":"","customName":null,"agent":"Claude Code","model":"","kind":null,"prompt":"","stepCount":3}
],"next_cursor":null}`

const testChangeTimelineJSON = `{"items":[
 {"id":"a","kind":"finding_resolved","actor":{"login":"dv","identity":{"kind":"account","display_name":"Daniel Vydra"}},"occurredAt":"2026-11-13T01:34:53Z"},
 {"id":"b","kind":"commit","actor":{"login":"dv","identity":{"display_name":"Daniel Vydra"}},"occurredAt":"2026-11-13T01:28:23Z","title":"Send no event","commitSha":"15b9b8c0123456","additions":32,"deletions":21},
 {"id":"c","kind":"review_posted","actor":{"login":null,"label":"Code review","identity":{"kind":"agent","display_name":"Code review"}},"occurredAt":"2026-11-13T01:21:56Z","findingCount":1},
 {"id":"d","kind":"trail_branch_pushed","actor":{"login":"dv","identity":{"display_name":""}},"occurredAt":"2026-11-12T01:00:00Z"}
],"commitCount":1,"incomplete":false}`

const testProjectTimelineJSON = `{"items":[
 {"id":"e","kind":"trail_updated","actor":{"login":"dv","identity":{"display_name":"Daniel Vydra"}},"occurred_at":"2026-11-13T00:45:46Z","fields":["body"]},
 {"id":"f","kind":"trail_created","actor":{"login":"dv","identity":{"display_name":"Daniel Vydra"}},"occurred_at":"2026-11-11T00:00:00Z"}
]}`

func TestTrailModelName(t *testing.T) {
	for in, want := range map[string]string{
		"claude-opus-5-5":           "Opus 5.5",
		"claude-sonnet-4-20250514":  "Sonnet 4",
		"claude-haiku-4-5-20251001": "Haiku 4.5",
		"gpt-5":                     "gpt-5",
		"":                          "",
	} {
		if got := trailModelName(in); got != want {
			t.Errorf("trailModelName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseTrailSessions(t *testing.T) {
	ss, err := parseTrailSessions([]byte(testSessionsJSON))
	if err != nil || len(ss) != 3 {
		t.Fatalf("%v %+v", err, ss)
	}
	if s := ss[0]; s.Title != "Emit Gate Status Change Events" || s.Agent != "Claude Code" || s.Model != "Opus 5.5" || s.Steps != 21 || s.Tokens != 10000 || s.Review {
		t.Fatalf("first: %+v", s)
	}
	if s := ss[1]; s.Title != "Mine" || !s.Review {
		t.Fatalf("a custom name wins and agent_review is a review: %+v", s)
	}
	if ss[2].Title != "Untitled session" {
		t.Fatalf("no name or prompt: %+v", ss[2])
	}
	if (trailExtras{Sessions: ss}).Tokens() != 10000 {
		t.Fatal("tokens sum across sessions")
	}
}

func TestParseTrailTimeline(t *testing.T) {
	items, err := parseTrailTimeline([]byte(testChangeTimelineJSON))
	if err != nil || len(items) != 4 {
		t.Fatalf("%v %+v", err, items)
	}
	if a := items[0]; a.Text != "Resolved a finding" || a.By != "Daniel Vydra" || a.Sev != trailSevGood {
		t.Fatalf("resolved: %+v", a)
	}
	if a := items[1]; a.Text != "Send no event" || a.Extra != "+32 / -21 · 15b9b8c" {
		t.Fatalf("commit: %+v", a)
	}
	if a := items[2]; a.Text != "Review posted" || a.By != "Code review" || a.Extra != "1 finding" {
		t.Fatalf("review: %+v", a)
	}
	if a := items[3]; a.Text != "Trail branch pushed" || a.By != "dv" {
		t.Fatalf("unknown kinds are worded from the kind, the login stands in for a name: %+v", a)
	}
	p, err := parseTrailTimeline([]byte(testProjectTimelineJSON))
	if err != nil || len(p) != 2 || p[0].Text != "Updated description" || p[0].At.IsZero() || p[1].Text != "Trail created" {
		t.Fatalf("project timeline (occurred_at): %v %+v", err, p)
	}
}

func TestFetchTrailExtras(t *testing.T) {
	s := fixtureState(t)
	if s.RepoID != "REPO1" || s.Jurisdiction != "au" || s.ProjectID != "TRAIL32" {
		t.Fatalf("ids for the extra calls: %+v", s)
	}
	f := newFakeTrailRun()
	f.set(trailRunKey("", "entire", "api", "-j", "au", "/api/v1/repos/REPO1/trails/10/sessions"), []byte(testSessionsJSON))
	f.set(trailRunKey("", "entire", "api", "-j", "au", "/api/v1/repos/REPO1/trails/10/timeline"), []byte(testChangeTimelineJSON))
	f.set(trailRunKey("", "entire", "api", "-j", "au", "/api/v1/et/dvydra/trails/TRAIL32/timeline"), []byte(testProjectTimelineJSON))
	ex := fetchTrailExtras(context.Background(), f.run, s, time.Now())
	if ex.Err != "" || len(ex.Sessions) != 3 || len(ex.Activity) != 6 {
		t.Fatalf("%+v", ex)
	}
	for i := 1; i < len(ex.Activity); i++ {
		if ex.Activity[i].At.After(ex.Activity[i-1].At) {
			t.Fatalf("activity is newest first: %+v", ex.Activity)
		}
	}
	if ex.Activity[0].Text != "Resolved a finding" || ex.Activity[len(ex.Activity)-1].Text != "Trail created" {
		t.Fatalf("both timelines merged: %+v", ex.Activity)
	}
}

func TestFetchTrailExtrasKeepsWhatLoaded(t *testing.T) {
	s := fixtureState(t)
	f := newFakeTrailRun()
	f.set(trailRunKey("", "entire", "api", "-j", "au", "/api/v1/repos/REPO1/trails/10/timeline"), []byte(testChangeTimelineJSON))
	ex := fetchTrailExtras(context.Background(), f.run, s, time.Now())
	if ex.Err == "" || !strings.Contains(ex.Err, "sessions") || len(ex.Activity) != 4 {
		t.Fatalf("a failed call is reported and the rest kept: %+v", ex)
	}
}

func TestTrailExtrasCache(t *testing.T) {
	var calls atomic.Int32
	done := make(chan struct{}, 4)
	now := time.Unix(1000, 0)
	c := newTrailExtrasCache(func(s changeState) trailExtras {
		calls.Add(1)
		defer func() { done <- struct{}{} }()
		return trailExtras{Sessions: []trailSession{{Title: "x"}}, FetchedAt: now}
	}, func() time.Time { return now })
	s := fixtureState(t)
	if _, ok := c.Get(s); ok {
		t.Fatal("nothing yet")
	}
	<-done
	ex, ok := c.Get(s)
	if !ok || len(ex.Sessions) != 1 || calls.Load() != 1 {
		t.Fatalf("loaded once: %v %+v %d", ok, ex, calls.Load())
	}
	c.Expire()
	if _, ok := c.Get(s); !ok {
		t.Fatal("an expired entry is still shown while it refetches")
	}
	<-done
	if calls.Load() != 2 {
		t.Fatalf("expire refetches: %d", calls.Load())
	}
}

func TestTrailModalExtras(t *testing.T) {
	s := fixtureState(t)
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.Local)
	ss, _ := parseTrailSessions([]byte(testSessionsJSON))
	act := []trailActivity{
		{At: now.Add(-time.Hour), Text: "Resolved a finding", By: "Daniel Vydra", Sev: trailSevGood},
		{At: now.Add(-26 * time.Hour), Text: "Trail created", By: "Daniel Vydra"},
	}
	loaded := func(changeState) (trailExtras, bool) { return trailExtras{Sessions: ss, Activity: act}, true }
	got := modalText(func() []string {
		l, _ := trailModalLines([]changeState{s}, nil, nil, "", testTheme(), 120, "", loaded, now)
		return l
	}())
	order := []string{"Findings", "Sessions", "10k tokens", "Emit Gate Status", "Claude Code", "Opus 5.5", "21 steps", "Activity", "Today", "Resolved a finding", "by Daniel Vydra", "11:00", "Yesterday", "Trail created"}
	at := 0
	for _, w := range order {
		i := strings.Index(got[at:], w)
		if i < 0 {
			t.Fatalf("%q missing or out of order after offset %d:\n%s", w, at, got)
		}
		at += i + len(w)
	}
	loading := func(changeState) (trailExtras, bool) { return trailExtras{}, false }
	got = modalText(func() []string {
		l, _ := trailModalLines([]changeState{s}, nil, nil, "", testTheme(), 120, "", loading, now)
		return l
	}())
	if strings.Count(got, "loading…") != 2 {
		t.Fatalf("sessions and activity say they're loading:\n%s", got)
	}
}

func TestTrailGateRows(t *testing.T) {
	s := fixtureState(t)
	s.BehindBy = 33
	rows := trailGateRows(s)
	var labels []string
	for _, r := range rows {
		labels = append(labels, r.Label)
	}
	if strings.Join(labels, ",") != "Branch,Approvals,Findings,Checks,Checks on main" {
		t.Fatalf("page order: %v", labels)
	}
	if rows[0].Glyph != "⊖" || rows[0].Detail != "33 commits behind the base branch" {
		t.Fatalf("branch row from behind_by while its gate is off: %+v", rows[0])
	}
	if rows[2].Glyph != "✗" || rows[2].Detail != "1 blocking finding" {
		t.Fatalf("a failing gate gives its rationale: %+v", rows[2])
	}
	if rows[4].Detail != "1 of 1 passed" {
		t.Fatalf("base checks: %+v", rows[4])
	}
}

func TestTrailHistoryCells(t *testing.T) {
	a := trailAgent{History: []trailSev{trailSevGood, trailSevBad}, Marks: []string{"✓", "✗"}, RunStatus: "running"}
	got := trailEscapes.ReplaceAllString(trailHistory(a, testTheme()), "")
	if n := len([]rune(strings.ReplaceAll(got, "D:", ""))); n != trailHistoryCells*4-1 {
		t.Fatalf("six squares, 3 columns each plus gaps: %q", got)
	}
	if !strings.HasSuffix(strings.TrimSpace(got), "✓   ✗   …") {
		t.Fatalf("latest on the right, the run in flight last: %q", got)
	}
}

func TestAgentReadingMark(t *testing.T) {
	yes, no, pct := true, false, 66.6
	cases := []struct {
		typ, pol string
		r        trailReading
		want     string
	}{
		{"boolean", "higher_is_better", trailReading{Bool: &yes}, "✓"},
		{"boolean", "lower_is_better", trailReading{Bool: &yes}, "✗"},
		{"boolean", "lower_is_better", trailReading{Bool: &no}, "✓"},
		{"size", "lower_is_better", trailReading{Size: "small"}, "⌄"},
		{"size", "lower_is_better", trailReading{Size: "large"}, "⌃"},
		{"percent", "", trailReading{Pct: &pct}, "67"},
		{"boolean", "", trailReading{}, ""},
	}
	for _, c := range cases {
		if got := agentReadingMark(c.typ, c.pol, c.r); got != c.want {
			t.Errorf("%s %+v = %q, want %q", c.typ, c.r, got, c.want)
		}
	}
}

func TestTrailHeaderFields(t *testing.T) {
	s := fixtureState(t)
	got := modalText(func() []string {
		l, _ := trailModalLines([]changeState{s}, nil, nil, "", testTheme(), 120, "", nil, time.Now())
		return l
	}())
	for _, w := range []string{"Open", "No priority", "Unassigned"} {
		if !strings.Contains(got, w) {
			t.Fatalf("%q missing:\n%s", w, got)
		}
	}
	if trailAgo(time.Unix(7200, 0), time.Unix(0, 0)) != "2h ago" || trailAgo(time.Unix(10, 0), time.Unix(0, 0)) != "just now" {
		t.Fatal("relative times")
	}
	if trailBodyLines("## Why\n\nA murderbot kill\nthat starts\nbefore\nthe deploy") != "Why\nA murderbot kill\nthat starts" {
		t.Fatalf("body preview: %q", trailBodyLines("## Why\n\nA murderbot kill\nthat starts\nbefore"))
	}
}
