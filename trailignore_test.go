package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// quietDrops: every update is a Dropped with no events, i.e. the panel forgets
// the change and nothing prints.
func quietDrops(us []trailUpdate) bool {
	for _, u := range us {
		if !u.Dropped || len(u.Events) > 0 {
			return false
		}
	}
	return true
}

func TestTrailIgnoreStore(t *testing.T) {
	home := t.TempDir()
	if got := readTrailIgnored(home, "s1"); len(got) != 0 {
		t.Fatalf("empty: %v", got)
	}
	if ch, err := setTrailIgnored(home, "s1", true, "et/a/r/2", "et/a/r/1"); !ch || err != nil {
		t.Fatal(ch, err)
	}
	if ch, _ := setTrailIgnored(home, "s1", true, "et/a/r/1"); ch {
		t.Fatal("a second ignore of the same key changes nothing")
	}
	if got := strings.Join(readTrailIgnored(home, "s1"), ","); got != "et/a/r/1,et/a/r/2" {
		t.Fatalf("sorted list: %s", got)
	}
	setTrailIgnored(home, "s1", false, "et/a/r/1")
	if got := strings.Join(readTrailIgnored(home, "s1"), ","); got != "et/a/r/2" {
		t.Fatalf("unignore: %s", got)
	}
	if len(readTrailIgnored(home, "s2")) != 0 {
		t.Fatal("per session")
	}
	if _, err := setTrailIgnored(home, "../x", true, "k"); err == nil {
		t.Fatal("a session id with a path in it is refused")
	}
}

func TestResolveTrailSelector(t *testing.T) {
	known := []trailTrackedEntry{
		{Key: "et/dvydra/k3s-config/10", Label: "k3s-config/10"},
		{Key: "et/dvydra/-/32", Label: "P32"},
		{Key: "gh/a/web/3", Label: "web/3"},
		{Key: "gh/b/web/3", Label: "web/3"},
	}
	for sel, want := range map[string]string{
		"https://entire.com/et/dvydra/k3s-config/trails/10": "et/dvydra/k3s-config/10",
		"https://entire.io/et/dvydra/-/trails/32":           "et/dvydra/-/32",
		"et/x/y/4":      "et/x/y/4",
		"k3s-config/10": "et/dvydra/k3s-config/10",
		"p32":           "et/dvydra/-/32",
	} {
		if got, err := resolveTrailSelector(sel, known); err != nil || got != want {
			t.Errorf("%s: %q %v", sel, got, err)
		}
	}
	if _, err := resolveTrailSelector("web/3", known); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("ambiguous label: %v", err)
	}
	if _, err := resolveTrailSelector("nope/1", known); err == nil {
		t.Error("an unknown label is an error")
	}
}

func TestTrailIgnoreCommand(t *testing.T) {
	home := t.TempDir()
	env := func(k string) string {
		if k == "CLAUDE_CODE_SESSION_ID" {
			return "s1"
		}
		return ""
	}
	writeTrailJSON(trailIgnorePath(home, "s1", "tracked"), trailTrackedFile{Tracked: []trailTrackedEntry{
		{Key: "et/dvydra/k3s-config/10", Label: "k3s-config/10", Title: "feat-x", Pushing: true},
		{Key: "et/dvydra/other/2", Label: "other/2", Title: "someone else's"},
	}})
	run := func(args ...string) string {
		var out bytes.Buffer
		if err := runTrailIgnoreCommand(args, home, env, &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}
	if got := run("tracked"); !strings.Contains(got, "k3s-config/10  (this branch)  feat-x") || !strings.Contains(got, "other/2") {
		t.Fatalf("tracked: %q", got)
	}
	if got := run("ignore", "other/2"); got != "ignored: other/2\n" {
		t.Fatalf("ignore: %q", got)
	}
	if got := run("ignored"); got != "other/2  et/dvydra/other/2\n" {
		t.Fatalf("ignored: %q", got)
	}
	// An ignored trail drops off the tracked list, but its label still resolves.
	writeTrailJSON(trailIgnorePath(home, "s1", "tracked"), trailTrackedFile{})
	if got := run("unignore", "other/2"); got != "tracking again: other/2\n" {
		t.Fatalf("unignore: %q", got)
	}
	if len(readTrailIgnored(home, "s1")) != 0 {
		t.Fatal("unignored")
	}
	var out bytes.Buffer
	if err := runTrailIgnoreCommand([]string{"ignore", "x/1"}, home, func(string) string { return "" }, &out); err == nil {
		t.Fatal("no session is an error")
	}
	if err := runTrailIgnoreCommand([]string{"ignore", "--session", "s9", "https://entire.com/et/a/r/trails/1"}, home, env, &out); err != nil {
		t.Fatal(err)
	}
	if got := readTrailIgnored(home, "s9"); len(got) != 1 || got[0] != "et/a/r/1" {
		t.Fatalf("--session wins over the env: %v", got)
	}
}

// An ignore written by the CLI, not the panel, stops the tracker within a
// step, survives a new tracker on the same session, and unignore brings it back.
func TestTrackerReadsIgnoreFile(t *testing.T) {
	h := newTrackHarness(t)
	stubFixtureChange(t, h.f)
	path := writeTranscript(t, "/nowhere")
	sid := sessionIDFromPath(path)
	h.tr.Follow(path)
	h.tr.Observe([]trailMention{mentionAt(fixtureChangeRef, 0)})
	if got := h.stepAt(0); len(got) != 1 {
		t.Fatalf("tracked: %+v", got)
	}
	if tr := readTrailTracked(h.tr.deps.Home, sid); len(tr) != 1 || tr[0].Label != "k3s-config/10" {
		t.Fatalf("published: %+v", tr)
	}
	setTrailIgnored(h.tr.deps.Home, sid, true, fixtureChangeRef.Key())
	if got := h.stepAt(time.Minute); len(got) != 1 || !quietDrops(got) {
		t.Fatalf("one quiet drop so the panel forgets it: %+v", got)
	}
	if tr := readTrailTracked(h.tr.deps.Home, sid); len(tr) != 0 {
		t.Fatalf("published list follows: %+v", tr)
	}
	before := entireCalls(h.f)
	if got := h.stepAt(5 * time.Minute); len(got) != 0 || entireCalls(h.f) != before {
		t.Fatalf("ignored: %+v", got)
	}

	// A restarted tail on the same session.
	h2 := &trackHarness{t: t, f: h.f, now: trackT0, out: make(chan trailUpdate, 64)}
	h2.tr = newTrailTracker(trailTrackerDeps{Run: h.f.run, Now: func() time.Time { return h2.now }, Home: h.tr.deps.Home}, h2.out)
	h2.tr.Follow(path)
	h2.tr.Observe([]trailMention{mentionAt(fixtureChangeRef, 6*time.Minute)})
	if got := h2.stepAt(7 * time.Minute); len(got) != 0 {
		t.Fatalf("still ignored after a restart: %+v", got)
	}
	h2.tr.Unignore(fixtureChangeRef.Key())
	if got := h2.stepAt(8 * time.Minute); len(got) != 1 || got[0].Dropped {
		t.Fatalf("unignore tracks it again: %+v", got)
	}
}

// Ignoring a project trail drops every change it would expand to.
func TestTrackerIgnoreProjectTrail(t *testing.T) {
	h := newTrackHarness(t)
	stubFixtureChange(t, h.f)
	path := writeTranscript(t, "/nowhere")
	h.tr.Follow(path)
	proj := trailRef{Kind: trailRefProject, Forge: "et", Project: "dvydra", Number: 32}
	setTrailIgnored(h.tr.deps.Home, sessionIDFromPath(path), true, proj.Key())
	h.tr.Observe([]trailMention{mentionAt(proj, 0)})
	if got := h.stepAt(0); len(got) != 0 || entireCalls(h.f) != 0 {
		t.Fatalf("an ignored project trail isn't even expanded: %+v, %d calls", got, entireCalls(h.f))
	}
}

// entireCalls counts `entire` runs, leaving out the git reads for the
// session's own branch.
func entireCalls(f *fakeTrailRun) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for k, c := range f.calls {
		if strings.Contains(k, "|entire ") {
			n += c
		}
	}
	return n
}

func TestTrailIgnoreUsesAntigravityEnv(t *testing.T) {
	home := t.TempDir()
	id := "435011e5-7b1f-4d38-a8c7-e50cb1e58b6a"
	getenv := func(k string) string {
		if k == "ANTIGRAVITY_CONVERSATION_ID" {
			return id
		}
		return ""
	}
	var out strings.Builder
	if err := runTrailIgnoreCommand([]string{"ignore", "https://entire.io/et/dvydra/k3s-config/trails/10"}, home, getenv, &out); err != nil {
		t.Fatalf("runTrailIgnoreCommand: %v", err)
	}
	got := readTrailIgnored(home, id)
	if len(got) != 1 || got[0] != "et/dvydra/k3s-config/10" {
		t.Fatalf("ignored = %v", got)
	}
}
