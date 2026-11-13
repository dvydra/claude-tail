package main

import (
	"encoding/json"
	"testing"
	"time"
)

func trailTestState() changeState {
	return changeState{
		Ref:           trailRef{trailRefChange, "et", "dvydra", "claude-tail", 26},
		ProjectNumber: 52, ProjectTitle: "Tilde fix", URL: "https://entire.com/et/dvydra/-/trails/52/changes/claude-tail/26",
		Title: "fix(ios): tildes", Status: "open", Branch: "worktree-phone-tilde", Base: "main", Mergeable: true,
		Gates:    []trailGate{{Key: "buildkite", Outcome: "failed", Blocking: true, Detail: "build #26"}},
		Agents:   []trailAgent{{Name: "review", Verdict: "Pass", RunStatus: "completed", Sev: trailSevGood}},
		Findings: []trailFinding{{Severity: "high", File: "a.go", Line: 3, Body: "nil map"}},
	}
}

func TestToAPITrailChange(t *testing.T) {
	c := toAPITrailChange(trailTestState())
	if c.Label != "claude-tail/26" || c.Project != "P52" || c.Headline == "" {
		t.Errorf("change = %+v", c)
	}
	if len(c.Gates) != 1 || c.Gates[0].Outcome != "failed" || !c.Gates[0].Blocking {
		t.Errorf("gates = %+v", c.Gates)
	}
	if len(c.Agents) != 1 || c.Agents[0].Sev != "good" || len(c.Findings) != 1 {
		t.Errorf("agents %+v findings %+v", c.Agents, c.Findings)
	}
}

func TestSessionTrailsApply(t *testing.T) {
	st := &sessionTrails{tracker: newTrailTracker(trailTrackerDeps{}, nil), states: map[string]changeState{}, offset: 1200}
	now := time.Unix(1_800_000_000, 0)
	s := trailTestState()
	st.apply(trailUpdate{State: s, Events: []trailEvent{{Text: "build failed", Sev: trailSevBad}}}, now)
	// An update with no events changes the card but prints no line.
	st.apply(trailUpdate{State: s}, now)
	_, changes, lines, _ := st.snapshot()
	if len(changes) != 1 || len(lines) != 1 {
		t.Fatalf("changes %d lines %d", len(changes), len(lines))
	}
	l := lines[0]
	if l.Sev != "bad" || l.Offset != 1200 || l.At != now.Unix() || l.Text != "⛬ claude-tail/26 (P52) · build failed" {
		t.Errorf("line = %+v", l)
	}
	st.apply(trailUpdate{State: s, Events: []trailEvent{{Text: "merged", Sev: trailSevMerged}}, Dropped: true}, now)
	if _, changes, _, _ = st.snapshot(); len(changes) != 0 {
		t.Errorf("a merged change is still listed")
	}
}

func TestTrailsRows(t *testing.T) {
	now := time.Now()
	c := newTrailsCatalog()
	c.Sessions["claude:s1"] = wtfSession{Agent: AgentClaude, ID: "s1", Name: "phone", Repo: "et/dvydra/claude-tail", Branch: "b", Active: true}
	c.Trails["t1"] = trailsEntry{URL: "https://entire.com/x", Repo: "et/dvydra/claude-tail", Title: "Phone", Branch: "b",
		Associations: map[string]trailsAssociation{"claude:s1": {LastAt: now.Unix(), Branch: "b", BranchMatched: true}}}
	c.Trails["old"] = trailsEntry{URL: "https://entire.com/y", Repo: "r", Associations: map[string]trailsAssociation{
		"claude:s1": {LastAt: now.Add(-72 * time.Hour).Unix()}}}
	rows := trailsRows(c, now)
	if len(rows) != 1 || !rows[0].Active || rows[0].Sessions[0].ID != "s1" {
		t.Errorf("rows = %+v", rows)
	}
}

func TestServeTrailsWithoutEntire(t *testing.T) {
	s, ts := testServer(t, "/tmp/x.jsonl")
	s.trailRun = nil
	resp := get(t, ts.URL+"/v1/sessions/"+testSID+"/trails", testSecret)
	var out struct {
		Enabled bool `json:"enabled"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != 200 || out.Enabled {
		t.Errorf("status %d enabled %v", resp.StatusCode, out.Enabled)
	}

	s.loadTrails = func() (trailsCatalog, error) { return newTrailsCatalog(), nil }
	if r := get(t, ts.URL+"/v1/trails", testSecret); r.StatusCode != 200 {
		t.Errorf("dashboard: %d", r.StatusCode)
	}
}
