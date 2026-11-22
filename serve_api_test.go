package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServeSessionState(t *testing.T) {
	cases := []struct {
		name    string
		running bool
		busy    bool
		facts   tailFacts
		pending bool
		want    sessionState
	}{
		{"exited", false, false, tailFacts{LastDone: true}, false, stateExited},
		{"error beats everything", true, true, tailFacts{APIError: true, LastDone: true}, true, stateError},
		{"pending marker needs you", true, true, tailFacts{}, true, stateNeedsYou},
		{"open question needs you", true, false, tailFacts{Question: true}, false, stateNeedsYou},
		{"busy is thinking", true, true, tailFacts{LastDone: true}, false, stateThinking},
		{"idle after done", true, false, tailFacts{LastDone: true}, false, stateDone},
		{"idle without done", true, false, tailFacts{}, false, stateIdle},
	}
	for _, c := range cases {
		if got := sessionStateFor(c.running, c.busy, c.facts, c.pending); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

// An API error line says stop_sequence, which the adapter reads as Done. The
// server must flag it as an error, and the next turn must clear it.
func TestServeRecordsFlagAPIError(t *testing.T) {
	errLine := `{"type":"assistant","isApiErrorMessage":true,"timestamp":"2026-11-13T09:00:00Z","message":{"id":"m1","model":"<synthetic>","stop_reason":"stop_sequence","content":[{"type":"text","text":"Prompt is too long"}]}}`
	user := `{"type":"user","timestamp":"2026-11-13T09:01:00Z","message":{"role":"user","content":"try again"}}`

	recs, end := recordsFromBytes([]byte(errLine+"\n"), 0, time.UTC)
	if end != int64(len(errLine)+1) {
		t.Fatalf("end = %d, want %d", end, len(errLine)+1)
	}
	f := tailFactsOf(recs)
	if !f.APIError {
		t.Fatalf("facts = %+v, want APIError", f)
	}

	recs2, _ := recordsFromBytes([]byte(errLine+"\n"+user+"\n"), 0, time.UTC)
	if f := tailFactsOf(recs2); f.APIError || f.LastDone {
		t.Fatalf("after a user turn facts = %+v, want cleared", f)
	}
}

func TestServeTailFactsWithThinking(t *testing.T) {
	if f := tailFactsOf([]apiRecord{{Kind: KindThinking, Body: "hmm"}}); f.LastDone || f.APIError || f.Question {
		t.Fatalf("thinking-only tail should not be done: %+v", f)
	}
	if f := tailFactsOf([]apiRecord{{Kind: KindThinking, Body: "hmm"}, {Kind: KindAssistant, Body: "done", Done: true}}); !f.LastDone {
		t.Fatalf("thinking followed by done reply should be done: %+v", f)
	}
}

func TestServeRecordsOffsetsAndPartialLine(t *testing.T) {
	a := `{"type":"user","timestamp":"2026-11-13T09:00:00Z","message":{"role":"user","content":"one"}}`
	b := `{"type":"user","timestamp":"2026-11-13T09:00:01Z","message":{"role":"user","content":"two"}}`
	data := []byte(a + "\n" + b + "\n" + `{"type":"us`)
	recs, end := recordsFromBytes(data, 100, time.UTC)
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2", len(recs))
	}
	if recs[0].Start != 100 || recs[0].End != int64(100+len(a)+1) {
		t.Errorf("rec0 span = %d..%d", recs[0].Start, recs[0].End)
	}
	if recs[1].Start != recs[0].End {
		t.Errorf("rec1 starts at %d, want %d", recs[1].Start, recs[0].End)
	}
	if end != recs[1].End {
		t.Errorf("end = %d, want %d (the partial line is not consumed)", end, recs[1].End)
	}
}

func TestServePageRecords(t *testing.T) {
	var recs []apiRecord
	// Five lines; line 3 produced two records.
	spans := [][2]int64{{0, 10}, {10, 20}, {20, 30}, {20, 30}, {30, 40}, {40, 50}}
	for _, s := range spans {
		recs = append(recs, apiRecord{Start: s[0], End: s[1]})
	}
	page, before := pageRecords(recs, 0, 2)
	if len(page) != 2 || page[0].Start != 30 || before != 30 {
		t.Fatalf("latest page = %+v before=%d", page, before)
	}
	// Asking for 1 record ending at line 3 must not split that line's two records.
	page, before = pageRecords(recs, 30, 1)
	if len(page) != 2 || page[0].Start != 20 || before != 20 {
		t.Fatalf("split line page = %+v before=%d", page, before)
	}
	page, before = pageRecords(recs, 20, 10)
	if len(page) != 2 || before != 0 {
		t.Fatalf("first page = %+v before=%d, want 2 records and before=0", page, before)
	}
}

func TestServeRecordCacheGrows(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s.jsonl")
	a := `{"type":"user","timestamp":"2026-11-13T09:00:00Z","message":{"role":"user","content":"one"}}` + "\n"
	if err := os.WriteFile(p, []byte(a), 0o600); err != nil {
		t.Fatal(err)
	}
	c := newRecordCache(time.UTC)
	recs, end := c.get(p)
	if len(recs) != 1 || end != int64(len(a)) {
		t.Fatalf("first read: %d records, end %d", len(recs), end)
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"user","timestamp":"2026-11-13T09:00:01Z","message":{"role":"user","content":"two"}}` + "\n")
	f.Close()
	recs, _ = c.get(p)
	if len(recs) != 2 || recs[1].Body != "two" {
		t.Fatalf("after append: %+v", recs)
	}
	// Truncation resets.
	os.WriteFile(p, []byte(a), 0o600)
	recs, _ = c.get(p)
	if len(recs) != 1 {
		t.Fatalf("after truncate: %d records", len(recs))
	}
}

func TestServeSlackOnAssistantOnly(t *testing.T) {
	asst := `{"type":"assistant","timestamp":"2026-11-13T09:00:00Z","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text","text":"**bold** thing"}]}}`
	user := `{"type":"user","timestamp":"2026-11-13T09:00:01Z","message":{"role":"user","content":"**hi**"}}`
	recs, _ := recordsFromBytes([]byte(asst+"\n"+user+"\n"), 0, time.UTC)
	if len(recs) != 2 {
		t.Fatalf("got %d records", len(recs))
	}
	if recs[0].Slack != "*bold* thing" || !recs[0].Done {
		t.Errorf("assistant = %+v", recs[0])
	}
	if recs[1].Slack != "" {
		t.Errorf("user record carries slack %q", recs[1].Slack)
	}
}

// Two claudes resumed on one session (a double tap) are one row: the app keys
// rows by session id, and two rows with one id open each other.
func TestServeBuildGroupsOneRowPerSession(t *testing.T) {
	now := int64(1_800_000_000)
	id := "aaaaaaaa-0000-0000-0000-000000000001"
	live := []liveSession{
		{SessionID: id, PID: 11, Cwd: "/r/a", Status: "busy"},
		{SessionID: id, PID: 12, Cwd: "/r/a", Status: "busy"},
	}
	groups := buildSessionGroups(live, nil, nil, nil, func(string) (tailFacts, int64) { return tailFacts{}, now },
		func(string) bool { return false }, now)
	n := 0
	for _, g := range groups {
		for _, s := range g.Sessions {
			if s.ID == id {
				n++
			}
		}
	}
	if n != 1 {
		t.Errorf("rows for %s = %d, want 1", id, n)
	}
}

func TestServeBuildGroups(t *testing.T) {
	now := int64(1_800_000_000)
	threads := []thread{
		{Meta: threadMeta{Slug: "phone", Name: "Phone companion", Status: threadOpen}, Sections: map[string]string{"Where it got to": "\nSpec written.\nMore."}},
		{Meta: threadMeta{Slug: "quiet", Name: "Quiet one", Status: threadOpen}},
		{Meta: threadMeta{Slug: "parked-empty", Name: "Parked", Status: threadParked}},
		{Meta: threadMeta{Slug: "parked-used", Name: "Parked used", Status: threadParked}},
	}
	reg := map[string]string{
		"claude:aaaaaaaa-0000-0000-0000-000000000001": "phone",
		"claude:aaaaaaaa-0000-0000-0000-000000000003": "parked-used",
	}
	live := []liveSession{
		{SessionID: "aaaaaaaa-0000-0000-0000-000000000001", PID: 11, Cwd: "/r/a", Status: "busy", Name: "a-1", Path: "/p/1.jsonl"},
		{SessionID: "aaaaaaaa-0000-0000-0000-000000000002", PID: 12, Cwd: "/r/b", Status: "idle", Name: "b-2", Path: "/p/2.jsonl", Profile: "personal"},
	}
	recent := []treeSession{
		// running already, must not appear twice; its tree title names the live row
		{Agent: AgentClaude, ID: "aaaaaaaa-0000-0000-0000-000000000001", Path: "/p/1.jsonl", Mtime: now - 10, Snippet: "wire the phone app"},
		{Agent: AgentClaude, ID: "aaaaaaaa-0000-0000-0000-000000000003", Path: "/p/3.jsonl", Mtime: now - 3600, Snippet: "old work", cwd: "/r/c"},
		// older than 24h: dropped
		{Agent: AgentClaude, ID: "aaaaaaaa-0000-0000-0000-000000000004", Path: "/p/4.jsonl", Mtime: now - 90000},
	}
	facts := func(path string) (tailFacts, int64) {
		if path == "/p/2.jsonl" {
			return tailFacts{LastDone: true}, now - 5
		}
		return tailFacts{}, now - 20
	}
	groups := buildSessionGroups(live, recent, threads, reg, facts, func(string) bool { return false }, now)

	got, _ := json.MarshalIndent(groups, "", "  ")
	s := string(got)
	for _, want := range []string{`"slug": "phone"`, `"next": "Spec written."`, `"slug": "quiet"`, `"slug": "parked-used"`, `"state": "thinking"`, `"state": "done"`, `"state": "exited"`, `"profile": "personal"`, `"title": "old work"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in\n%s", want, s)
		}
	}
	if strings.Contains(s, "parked-empty") {
		t.Errorf("a parked thread with no sessions must not be listed")
	}
	if strings.Contains(s, "000000000004") {
		t.Errorf("a session older than 24h must not be listed")
	}
	if strings.Count(s, "000000000001") != 1 {
		t.Errorf("a running session was listed twice")
	}
	// Threads first, the no-thread group last.
	last := groups[len(groups)-1]
	if last.Thread != nil || len(last.Sessions) != 1 || last.Sessions[0].ID != "aaaaaaaa-0000-0000-0000-000000000002" {
		t.Errorf("last group = %+v, want the no-thread group holding session 2", last)
	}
	// A running session is called what the tree calls it, not Claude's derived
	// registry name; with no tree title the registry name stays.
	if got := groups[0].Sessions[0]; got.Title != "wire the phone app" {
		t.Errorf("running session title = %q, want the tree's title", got.Title)
	}
	if got := last.Sessions[0]; got.Title != "b-2" {
		t.Errorf("running session without a tree title = %q, want the registry name", got.Title)
	}
	if groups[0].Thread == nil || groups[0].Thread.Slug != "phone" {
		t.Errorf("first group = %+v, want the thread with a running session", groups[0].Thread)
	}
}
