package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testSecret = "0123456789abcdef0123456789abcdef"
const testSID = "aaaaaaaa-0000-0000-0000-000000000001"

// testServer is a server over one transcript, with every IO seam stubbed.
func testServer(t *testing.T, transcript string) (*server, *httptest.Server) {
	t.Helper()
	s := &server{
		home: t.TempDir(), secret: testSecret, loc: time.UTC, poll: 20 * time.Millisecond,
		now:     func() time.Time { return time.Unix(1_800_000_000, 0) },
		live:    func() []liveSession { return []liveSession{{SessionID: testSID, PID: 1, Status: "idle", Path: transcript}} },
		recent:  func(int64) []treeSession { return nil },
		threads: func() ([]thread, map[string]string) { return nil, nil },
		prompt:  func(string) *apiPrompt { return nil },
		folders: func(int64) []apiFolder { return []apiFolder{{Name: "dvydra/claude-tail", Dir: "/r/ct", Updated: 1}} },
		pathOf: func(id string) string {
			if id == testSID {
				return transcript
			}
			return ""
		},
		paneOf:    func(int) string { return "PANE-UUID" },
		newID:     func() string { return "cccccccc-0000-0000-0000-000000000009" },
		self:      func() string { return "/bin/entire-tail" },
		claudeBin: func() string { return "/bin/claude" },
		register:  func(string, string) error { return nil },
	}
	s.cache = newRecordCache(s.loc)
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func get(t *testing.T, url string, secret string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if secret != "" {
		req.Header.Set(serveSecretHdr, secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func userLine(text string) string {
	return `{"type":"user","timestamp":"2026-11-13T09:00:00Z","message":{"role":"user","content":"` + text + `"}}` + "\n"
}

func TestServeRejectsMissingOrWrongSecret(t *testing.T) {
	_, ts := testServer(t, "")
	for _, sec := range []string{"", "nope", testSecret + "x"} {
		resp := get(t, ts.URL+"/v1/health", sec)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("secret %q: status %d, want 401", sec, resp.StatusCode)
		}
	}
	resp := get(t, ts.URL+"/v1/health", testSecret)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("right secret: status %d", resp.StatusCode)
	}
}

func TestServeSessionsAndFolders(t *testing.T) {
	p := filepath.Join(t.TempDir(), testSID+".jsonl")
	os.WriteFile(p, []byte(`{"type":"assistant","timestamp":"2026-11-13T09:00:00Z","message":{"id":"m","stop_reason":"end_turn","content":[{"type":"text","text":"ok"}]}}`+"\n"), 0o600)
	_, ts := testServer(t, p)

	resp := get(t, ts.URL+"/v1/sessions", testSecret)
	var body struct {
		Groups []apiGroup `json:"groups"`
	}
	json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if len(body.Groups) != 1 || body.Groups[0].Sessions[0].State != stateDone {
		t.Fatalf("sessions = %+v", body.Groups)
	}

	resp = get(t, ts.URL+"/v1/folders", testSecret)
	var f struct {
		Folders []apiFolder `json:"folders"`
	}
	json.NewDecoder(resp.Body).Decode(&f)
	resp.Body.Close()
	if len(f.Folders) != 1 || f.Folders[0].Dir != "/r/ct" {
		t.Fatalf("folders = %+v", f)
	}
}

func TestServeRecordsEndpoint(t *testing.T) {
	p := filepath.Join(t.TempDir(), testSID+".jsonl")
	var b strings.Builder
	for i := 0; i < 5; i++ {
		b.WriteString(userLine("m" + string(rune('0'+i))))
	}
	os.WriteFile(p, []byte(b.String()), 0o600)
	_, ts := testServer(t, p)

	for _, bad := range []string{"/v1/sessions/../etc/records", "/v1/sessions/not-a-uuid/records", "/v1/sessions/" + testSID + "/records?limit=0", "/v1/sessions/" + testSID + "/records?before=-1"} {
		resp := get(t, ts.URL+bad, testSecret)
		resp.Body.Close()
		if resp.StatusCode < 400 {
			t.Errorf("%s: status %d, want an error", bad, resp.StatusCode)
		}
	}
	resp := get(t, ts.URL+"/v1/sessions/bbbbbbbb-0000-0000-0000-000000000001/records", testSecret)
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("unknown session: status %d, want 404", resp.StatusCode)
	}

	resp = get(t, ts.URL+"/v1/sessions/"+testSID+"/records?limit=2", testSecret)
	var page struct {
		Records []apiRecord `json:"records"`
		Before  int64       `json:"before"`
		End     int64       `json:"end"`
	}
	json.NewDecoder(resp.Body).Decode(&page)
	resp.Body.Close()
	if len(page.Records) != 2 || page.Records[1].Body != "m4" || page.End != int64(b.Len()) || page.Before == 0 {
		t.Fatalf("page = %+v", page)
	}
}

func TestServeStreamSendsAppendedRecords(t *testing.T) {
	p := filepath.Join(t.TempDir(), testSID+".jsonl")
	first := userLine("first")
	os.WriteFile(p, []byte(first), 0o600)
	_, ts := testServer(t, p)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/v1/sessions/"+testSID+"/stream", nil)
	req.Header.Set(serveSecretHdr, testSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}

	// No offset: starts at the end, so "first" is never sent.
	go func() {
		time.Sleep(100 * time.Millisecond)
		f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
		f.WriteString(userLine("second"))
		f.Close()
	}()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	var id string
	for sc.Scan() {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "id: "); ok {
			id = v
		}
		if v, ok := strings.CutPrefix(line, "data: "); ok {
			var recs []apiRecord
			if err := json.Unmarshal([]byte(v), &recs); err != nil {
				t.Fatal(err)
			}
			if len(recs) != 1 || recs[0].Body != "second" {
				t.Fatalf("streamed %+v, want only the appended record", recs)
			}
			want := len(first) + len(userLine("second"))
			if id != strconvItoa(want) {
				t.Fatalf("event id %q, want %d", id, want)
			}
			return
		}
	}
	t.Fatal("stream ended without a records event")
}

func strconvItoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestKeepAwakeFollowsLiveSessions(t *testing.T) {
	var started atomic.Int32
	old := serveCaffeinate
	serveCaffeinate = func() (*exec.Cmd, error) {
		started.Add(1)
		cmd := exec.Command("sleep", "30")
		return cmd, cmd.Start()
	}
	defer func() { serveCaffeinate = old }()

	var live atomic.Bool
	live.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var log bytes.Buffer
	go func() {
		keepAwake(ctx, func() []liveSession {
			if live.Load() {
				return []liveSession{{}}
			}
			return nil
		}, func() bool { return true }, 10*time.Millisecond, &log)
		close(done)
	}()
	time.Sleep(60 * time.Millisecond)
	live.Store(false)
	time.Sleep(60 * time.Millisecond)
	live.Store(true)
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-done
	if n := started.Load(); n != 2 {
		t.Fatalf("started %d times, want 2 (hold, release, hold again)", n)
	}
}

func TestKeepAwakeOffReleasesWhileLive(t *testing.T) {
	var started, alive atomic.Int32
	old := serveCaffeinate
	serveCaffeinate = func() (*exec.Cmd, error) {
		started.Add(1)
		alive.Store(1)
		cmd := exec.Command("sleep", "30")
		return cmd, cmd.Start()
	}
	defer func() { serveCaffeinate = old }()

	var on atomic.Bool
	on.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var log bytes.Buffer
	go func() {
		keepAwake(ctx, func() []liveSession { return []liveSession{{}} }, on.Load, 10*time.Millisecond, &log)
		close(done)
	}()
	time.Sleep(60 * time.Millisecond)
	on.Store(false)
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-done
	if n := started.Load(); n != 1 {
		t.Fatalf("started %d times, want 1", n)
	}
	if !strings.Contains(log.String(), "released keep-awake") {
		t.Fatalf("turning it off did not release:\n%s", log.String())
	}
}

func TestServeAwakeToggle(t *testing.T) {
	home := t.TempDir()
	run := func(args ...string) string {
		var out bytes.Buffer
		if err := runServe(append([]string{"awake"}, args...), home, os.Getenv, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if !serveKeepAwakeOn(home) {
		t.Fatal("keep-awake should default to on")
	}
	if got := run(); !strings.Contains(got, "off") || serveKeepAwakeOn(home) {
		t.Fatalf("bare toggle from on: %q on=%v", got, serveKeepAwakeOn(home))
	}
	if run(); !serveKeepAwakeOn(home) {
		t.Fatal("bare toggle from off should turn it on")
	}
	if run("off"); serveKeepAwakeOn(home) {
		t.Fatal("awake off")
	}
	if run("off"); serveKeepAwakeOn(home) {
		t.Fatal("awake off twice should stay off")
	}
	if run("on"); !serveKeepAwakeOn(home) {
		t.Fatal("awake on")
	}
	var out bytes.Buffer
	if err := runServe([]string{"awake", "maybe"}, home, os.Getenv, &out); err == nil {
		t.Fatal("want an error for an unknown value")
	}
}

func TestParseRouterMAC(t *testing.T) {
	global := "<dictionary> {\n  PrimaryInterface : en0\n  PrimaryService : 4BC1F41F-E485\n  Router : 192.168.1.1\n}\n"
	if svc := scutilField(global, "PrimaryService"); svc != "4BC1F41F-E485" {
		t.Fatalf("service %q", svc)
	}
	svc := "<dictionary> {\n  NetworkSignature : IPv4.Router=192.168.1.1;IPv4.RouterHardwareAddress=74:AC:b9:54:9b:ab\n  Router : 192.168.1.1\n}\n"
	if mac := parseRouterMAC(svc); mac != "74:ac:b9:54:9b:ab" {
		t.Fatalf("mac %q", mac)
	}
	if mac := parseRouterMAC("<dictionary> {\n  Router : 10.0.0.1\n}\n"); mac != "" {
		t.Fatalf("no signature gave %q", mac)
	}
}

func TestServeAwakeHomeNetwork(t *testing.T) {
	home := t.TempDir()
	mac := "74:ac:b9:54:9b:ab"
	old := serveGatewayMAC
	serveGatewayMAC = func() string { return mac }
	defer func() { serveGatewayMAC = old }()

	if !serveOnHomeNetwork(home) {
		t.Fatal("with no home recorded, every network counts")
	}
	var out bytes.Buffer
	if err := runServe([]string{"awake", "home"}, home, os.Getenv, &out); err != nil {
		t.Fatal(err)
	}
	if !serveOnHomeNetwork(home) {
		t.Fatal("the recorded network should be home")
	}
	mac = "aa:bb:cc:dd:ee:ff"
	if serveOnHomeNetwork(home) {
		t.Fatal("another network is not home")
	}
	mac = ""
	if serveOnHomeNetwork(home) {
		t.Fatal("no network (lookup failed) is not home")
	}
	mac = "74:AC:B9:54:9B:AB"
	if !serveOnHomeNetwork(home) {
		t.Fatal("MAC compare should ignore case")
	}
}

func TestServeInstallUsesSeams(t *testing.T) {
	home := t.TempDir()
	var loaded, unloaded int
	oldL, oldU, oldW := serveAgentLoad, serveAgentUnload, serveAgentWait
	serveAgentLoad = func(string) error { loaded++; return nil }
	serveAgentUnload = func(string) error { unloaded++; return nil }
	serveAgentWait = func(string, int, time.Duration) (serveState, bool) { return serveState{Pid: 42, Port: 47392}, true }
	defer func() { serveAgentLoad, serveAgentUnload, serveAgentWait = oldL, oldU, oldW }()

	var out bytes.Buffer
	if err := runServe([]string{"install", "--binary", "/usr/local/bin/entire-tail"}, home, os.Getenv, &out); err != nil {
		t.Fatal(err)
	}
	if loaded != 1 || unloaded != 1 {
		t.Fatalf("load=%d unload=%d", loaded, unloaded)
	}
	plist, _ := os.ReadFile(serveAgentPath(home))
	if !strings.Contains(string(plist), "<string>serve</string>") || !strings.Contains(string(plist), serveAgentLabel) {
		t.Fatalf("plist:\n%s", plist)
	}
	fi, err := os.Stat(serveSecretPath(home))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("secret file: %v %v", fi, err)
	}
}

func TestLoadOrCreateSecretIsStable(t *testing.T) {
	home := t.TempDir()
	a, err := loadOrCreateSecret(home)
	if err != nil || len(a) != 64 {
		t.Fatalf("secret %q err %v", a, err)
	}
	b, _ := loadOrCreateSecret(home)
	if a != b {
		t.Fatal("secret changed between calls")
	}
}

// TestServeContract pins the JSON the iOS app decodes. The same file is read
// by the Swift tests, so a change here must be made on both sides.
func TestServeContract(t *testing.T) {
	data, err := os.ReadFile("testdata/claude_session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	recs, end := recordsFromBytes(data, 0, time.UTC)
	page, before := pageRecords(recs, 0, servePageLimit)
	now := int64(1_800_000_000)
	groups := buildSessionGroups(
		[]liveSession{{SessionID: testSID, PID: 7, Cwd: "/Users/x/src/repo", Branch: "main", Name: "repo-1", Status: "busy", Path: "p"}},
		[]treeSession{{Agent: AgentClaude, ID: "aaaaaaaa-0000-0000-0000-000000000002", Mtime: now - 600, Snippet: "earlier", cwd: "/Users/x/src/repo", Profile: "personal"}},
		[]thread{{Meta: threadMeta{Slug: "phone", Name: "Phone companion", Status: threadOpen}, Sections: map[string]string{"Where it got to": "Spec done."}}},
		map[string]string{"claude:" + testSID: "phone"},
		func(string) (tailFacts, int64) { return tailFacts{}, now - 5 },
		func(string) bool { return false }, now)

	detail := threadDetail(thread{
		Meta: threadMeta{Slug: "phone", Name: "Phone companion", Status: threadOpen, NeedsYou: true, WaitingOn: "Daniel to try it"},
		Sections: map[string]string{
			"What it is":      "An iPhone app for Claude sessions.",
			"Where it got to": "**M4** shipped as `7eb067ed`.\n\n- list\n- session screen",
		},
	})

	got, _ := json.MarshalIndent(map[string]any{
		"sessions": map[string]any{"groups": groups, "generatedAt": now},
		"records":  map[string]any{"records": page, "before": before, "end": end},
		"thread":   detail,
		"prompts": []*apiPrompt{
			promptFromMarker(&pendingMarker{Kind: "permission", Payload: json.RawMessage(`{"tool_name":"Bash","tool_input":{"command":"go test ./..."}}`)}),
			{Kind: "question", Preamble: []string{"Tests pass. One thing first:"},
				Questions: []apiQuestion{{Header: "Ship", Question: "Merge now?", Options: []string{"Yes", "No"}}}},
		},
		"continued": streamContinued{ID: "aaaaaaaa-0000-0000-0000-000000000003"},
		"info": apiSessionInfo{ID: testSID, Title: "repo-1", Cwd: "/Users/x/src/repo", Repo: "x/repo", Branch: "main",
			Path: "/Users/x/.claude/projects/-Users-x-src-repo/" + testSID + ".jsonl", Started: now - 3600, Updated: now - 5,
			Messages: 42, Model: "claude-opus-5-5", Tokens: apiTokens{Input: 1200, Output: 3400, CacheRead: 560000, CacheWrite: 21000},
			Links: []apiLink{{Kind: "PR", Label: "x/repo #12", URL: "https://github.com/x/repo/pull/12"}}},
		"sessionTrails": map[string]any{"enabled": true, "branch": "worktree-phone-tilde",
			"changes": []apiTrailChange{toAPITrailChange(trailTestState())},
			"lines": []apiTrailLine{trailLineFor(trailUpdate{State: trailTestState(),
				Events: []trailEvent{{Text: "build failed", Sev: trailSevBad}}}, 1446, time.Unix(now, 0))},
			"errors": map[string]string{}},
		"trails": map[string]any{"updatedAt": now - 4, "trails": []apiTrailsRow{{Key: "t1", URL: "https://entire.com/et/dvydra/-/trails/52",
			Repo: "et/dvydra/claude-tail", Title: "Tilde fix", Status: "open", Branch: "worktree-phone-tilde", Active: true, LastAt: now - 60,
			Sessions: []apiTrailsSession{{Key: "claude:" + testSID, ID: testSID, Agent: AgentClaude, Name: "claude-tail-5b", Active: true}}}}},
		"summary": aiSummary{Headline: "Shipped the phone app", Summary: "Built it.", KeyPoints: []string{"read API", "write API"}, Outcome: "Merged."},
		"search": map[string]any{"query": "fire socks", "hits": []apiSearchHit{
			{ID: testSID, Title: "we said fire socks", Repo: "x/repo", Updated: now - 60, Local: true},
			{ID: "aaaaaaaa-0000-0000-0000-000000000004", Title: "elsewhere", Updated: now - 86400, Profile: "personal"},
		}},
	}, "", "  ")
	got = append(got, '\n')
	golden := "testdata/serve_contract.json"
	if os.Getenv("UPDATE_GOLDEN") != "" {
		os.WriteFile(golden, got, 0o644)
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run with UPDATE_GOLDEN=1)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("contract changed; if deliberate, UPDATE_GOLDEN=1 and update the Swift side too")
	}
}
