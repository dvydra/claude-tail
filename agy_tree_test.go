package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeAgyTranscript(t *testing.T, home, id, content string, mtime time.Time) string {
	t.Helper()
	p := agyTranscriptPath(agyRoot(home), id)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mtime.IsZero() {
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func writeAgyMeta(t *testing.T, home string, convs map[string]any) {
	t.Helper()
	p := filepath.Join(agyRoot(home), "cache", "conversation_metadata.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(map[string]any{"conversations": convs})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func stubAgyProcs(t *testing.T, procs []agyProc) {
	t.Helper()
	prev := agyRunningProcs
	agyRunningProcs = func(string) []agyProc { return procs }
	t.Cleanup(func() { agyRunningProcs = prev })
}

func TestAgySessionIDFromPath(t *testing.T) {
	id := "435011e5-7b1f-4d38-a8c7-e50cb1e58b6a"
	p := "/Users/u/.gemini/antigravity-cli/brain/" + id + "/.system_generated/logs/transcript.jsonl"
	if got := agySessionIDFromPath(p); got != id {
		t.Fatalf("agySessionIDFromPath = %q, want %q", got, id)
	}
	if got := sessionIDFromPath(p); got != id {
		t.Fatalf("sessionIDFromPath = %q, want %q", got, id)
	}
	if got := agySessionIDFromPath("/x/y/session.jsonl"); got != "" {
		t.Fatalf("non-agy path should yield empty, got %q", got)
	}
}

func TestBuildAgyTreeAndFiltering(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)

	mainID := "11111111-1111-1111-1111-111111111111"
	subID := "22222222-2222-2222-2222-222222222222"
	intID := "33333333-3333-3333-3333-333333333333"

	mainLines := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-11-19T02:35:08Z","content":"<USER_REQUEST>\nfix neon parser\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-19T02:35:09Z","model":"gemini-4-neon-high","input_tokens":1000,"cache_read_tokens":500,"output_tokens":200,"content":"Checking parser.","tool_calls":[{"name":"invoke_subagent","args":{"Role":"\"Auditor\"","TypeName":"\"research\""}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-11-19T02:35:10Z","content":"Created the following subagent:\n{\"conversationId\": \"` + subID + `\"}"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-19T02:35:20Z","model":"gemini-4-neon-high","input_tokens":300,"output_tokens":50,"content":"All fixed with neon polish."}`,
	}, "\n") + "\n"

	writeAgyTranscript(t, home, mainID, mainLines, now)
	writeAgyTranscript(t, home, subID, `{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>audit</USER_REQUEST>"}`+"\n", now)
	writeAgyTranscript(t, home, intID, `{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>internal</USER_REQUEST>"}`+"\n", now)

	writeAgyMeta(t, home, map[string]any{
		mainID: map[string]any{
			"summary": map[string]any{
				"ID": mainID, "Title": "Fix Neon Parser", "WorkspaceURIs": []string{"file://" + proj},
			},
			"is_internal": false,
		},
		intID: map[string]any{
			"summary": map[string]any{
				"ID": intID, "Title": "Hidden Internal", "WorkspaceURIs": []string{"file://" + proj},
			},
			"is_internal": true,
		},
	})
	stubAgyProcs(t, []agyProc{{PID: 999, SessionID: mainID, Cwd: proj}})

	tree := buildAgyTree(home, proj, 7, now.Unix(), true)
	if len(tree.Folders) != 1 || len(tree.Folders[0].Sessions) != 1 {
		t.Fatalf("expected 1 folder with 1 top-level session (subagents excluded), got %+v", tree.Folders)
	}
	s := tree.Folders[0].Sessions[0]
	if s.Agent != AgentAgy || s.ID != mainID || !s.Live || s.Model != "gemini-4-neon-high" || s.Tokens != 2050 {
		t.Errorf("unexpected session metadata: %+v", s)
	}
	if s.Snippet != "Fix Neon Parser" {
		t.Errorf("snippet = %q, want Fix Neon Parser", s.Snippet)
	}
	if !strings.Contains(s.Content, "neon polish") {
		t.Errorf("tail content missing body text: %q", s.Content)
	}

	// Verify tree glyph and `y` hotkey.
	if got := agentMark(AgentAgy); got != "Y " {
		t.Errorf("agentMark(AgentAgy) = %q, want %q", got, "Y ")
	}
	ui := treeUI{Tree: tree, Height: 20}
	ui.Rows = flattenRows(ui.Tree, "")
	ui = updateTree(ui, kRune, 'y')
	if !ui.NewWorkspace || ui.NewWorkspaceAgent != AgentAgy {
		t.Errorf("y hotkey: new=%v agent=%v", ui.NewWorkspace, ui.NewWorkspaceAgent)
	}
	if !strings.Contains(composeHeader(), "y agy↗") {
		t.Errorf("header missing y agy↗: %s", composeHeader())
	}
}

func TestFindSessionAgyTreeFallbackAndWaitNew(t *testing.T) {
	home := t.TempDir()
	parent := filepath.Join(home, "src", "repo")
	child := filepath.Join(parent, "sub", "dir")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	id := "44444444-4444-4444-4444-444444444444"
	p := writeAgyTranscript(t, home, id, `{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>hi</USER_REQUEST>"}`+"\n", time.Now())
	writeAgyMeta(t, home, map[string]any{
		id: map[string]any{
			"summary": map[string]any{"ID": id, "WorkspaceURIs": []string{"file://" + parent}},
		},
	})

	if got := findSessionAgy(home, child); got != p {
		t.Fatalf("findSessionAgy ancestor fallback = %q, want %q", got, p)
	}
	if note := cwdMismatchNote(AgentAgy, p, home, child, nil); !strings.Contains(note, "same-tree dir") {
		t.Errorf("cwdMismatchNote = %q, want same-tree note", note)
	}

	// newAgySession skips pre-existing and picks a new session for parent.
	before := map[string]bool{p: true}
	if got := newAgySession(home, before, parent); got != "" {
		t.Fatalf("expected empty before new file, got %q", got)
	}
	id2 := "55555555-5555-5555-5555-555555555555"
	p2 := writeAgyTranscript(t, home, id2, `{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>fresh</USER_REQUEST>"}`+"\n", time.Now().Add(time.Second))
	writeAgyMeta(t, home, map[string]any{
		id:  map[string]any{"summary": map[string]any{"ID": id, "WorkspaceURIs": []string{"file://" + parent}}},
		id2: map[string]any{"summary": map[string]any{"ID": id2, "WorkspaceURIs": []string{"file://" + parent}}},
	})
	if got := newAgySession(home, before, parent); got != p2 {
		t.Fatalf("newAgySession = %q, want %q", got, p2)
	}
}

func TestAgyWorkspaceScriptsAndResume(t *testing.T) {
	id := "66666666-6666-6666-6666-666666666666"
	fresh := agyWorkspaceLaunch("/tmp/repo", "", "/usr/local/bin/entire-tail", "/Users/u/.local/bin/agy", true)
	if strings.Contains(fresh.Agent, "--model") {
		t.Errorf("fresh agy launch must respect settings.json (no --model): %s", fresh.Agent)
	}
	if !strings.Contains(fresh.Tail, "--agent agy --wait-new") {
		t.Errorf("fresh agy tail command wrong: %s", fresh.Tail)
	}

	res := agyWorkspaceLaunch("/tmp/repo", id, "/usr/local/bin/entire-tail", "/Users/u/.local/bin/agy", true)
	if !strings.Contains(res.Agent, "--conversation '"+id+"'") && !strings.Contains(res.Agent, "--conversation "+id) {
		t.Errorf("resume agy agent command wrong: %s", res.Agent)
	}
	if !strings.Contains(res.Tail, "--agent agy --follow-session ") {
		t.Errorf("resume agy tail command wrong: %s", res.Tail)
	}

	home := t.TempDir()
	writeAgyMeta(t, home, map[string]any{
		id: map[string]any{"summary": map[string]any{"ID": id, "WorkspaceURIs": []string{"file:///tmp/repo"}}},
	})
	p := agyTranscriptPath(agyRoot(home), id)
	if got := sessionResume(Config{}, AgentAgy, home, p); !strings.Contains(got, "agy --conversation ") || !strings.Contains(got, "/tmp/repo") {
		t.Errorf("sessionResume(AgentAgy) = %q", got)
	}
}

func TestAgyProcParsersAndLiveSessions(t *testing.T) {
	psOut := []byte("  123 zsh\n 17028 agy\n 99999 /Users/u/.local/bin/agy\n 456 claude\n")
	pids := parseAgyPS(psOut)
	if len(pids) != 2 || pids[0] != 17028 || pids[1] != 99999 {
		t.Fatalf("parseAgyPS = %v", pids)
	}

	idLock := "435011e5-7b1f-4d38-a8c7-e50cb1e58b6a"
	idDB := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	lsofOut := []byte("p17028\nfcwd\nn/Users/u/repo\nf79\nn/Users/u/.gemini/antigravity-cli/conversations/" + idDB + ".db\nf145\nn/Users/u/.gemini/antigravity-cli/presence/" + idLock + ".lock\n")
	if got := agySessionIDFromLsof(lsofOut); got != idLock {
		t.Errorf("agySessionIDFromLsof = %q, want presence lock %q", got, idLock)
	}
	if got := agyCwdFromLsof(lsofOut); got != "/Users/u/repo" {
		t.Errorf("agyCwdFromLsof = %q, want /Users/u/repo", got)
	}
	if got := agyConversationIDFromArgv("agy --conversation=" + idDB); got != idDB {
		t.Errorf("agyConversationIDFromArgv = %q, want %q", got, idDB)
	}

	home := t.TempDir()
	writeAgyTranscript(t, home, idLock, `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-11-19T02:35:08Z","content":"<USER_REQUEST>go</USER_REQUEST>"}`+"\n", time.Now())
	writeAgyMeta(t, home, map[string]any{
		idLock: map[string]any{"summary": map[string]any{"ID": idLock, "Title": "Live Agy", "WorkspaceURIs": []string{"file://" + home}}},
	})
	stubAgyProcs(t, []agyProc{{PID: 17028, PaneRef: "w0t1p0:UUID-1", SessionID: idLock, Cwd: home}})

	live := collectLiveAgySessions(home)
	if len(live) != 1 || live[0].Agent != AgentAgy || live[0].Status != "busy" || live[0].Name != "Live Agy" {
		t.Fatalf("collectLiveAgySessions = %+v", live)
	}
}

func TestAgySearchSubagentsHooksRestoreAndTrails(t *testing.T) {
	home := t.TempDir()
	mainID := "77777777-7777-7777-7777-777777777777"
	subID := "88888888-8888-8888-8888-888888888888"
	now := time.Now()

	mainLines := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-11-19T02:35:08Z","content":"<USER_REQUEST>check https://entire.io/gh/org/repo/trails/42 for fire socks</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-19T02:35:09Z","content":"Delegating.","tool_calls":[{"name":"invoke_subagent","args":{"Role":"\"Trail Checker\"","TypeName":"\"research\""}}]}`,
		`{"step_index":2,"type":"INVOKE_SUBAGENT","status":"DONE","created_at":"2026-11-19T02:35:10Z","content":"Created the following subagent:\n{\"conversationId\":\"` + subID + `\"}"}`,
	}, "\n") + "\n"
	mainPath := writeAgyTranscript(t, home, mainID, mainLines, now)
	writeAgyTranscript(t, home, subID, `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-19T02:35:11Z","content":"child reply"}`+"\n", now)
	writeAgyMeta(t, home, map[string]any{
		mainID: map[string]any{"summary": map[string]any{"ID": mainID, "Title": "Fire Socks", "WorkspaceURIs": []string{"file://" + home}}},
		subID:  map[string]any{"summary": map[string]any{"ID": subID}, "is_internal": true},
	})

	// Search finds main conversation, skips internal subagent.
	hits := localSearchAgy(home, "fire socks")
	if len(hits) != 1 || hits[0].id != mainID || hits[0].agent != AgentAgy {
		t.Fatalf("localSearchAgy = %+v", hits)
	}

	// Subagent discovery finds child channel.
	chans := discoverAgySubagents(home, mainPath)
	if len(chans) != 1 || chans[0].Agent != AgentAgy || chans[0].AgentID != subID || chans[0].Description != "Trail Checker" {
		t.Fatalf("discoverAgySubagents = %+v", chans)
	}

	// Agy hooks merge/unmerge + pending question dedup.
	if err := installAgyHooks(home); err != nil {
		t.Fatalf("installAgyHooks: %v", err)
	}
	if !agyHookInstalledFor(home) {
		t.Fatalf("expected agyHookInstalledFor=true")
	}
	if err := uninstallAgyHooks(home); err != nil {
		t.Fatalf("uninstallAgyHooks: %v", err)
	}
	if agyHookInstalledFor(home) {
		t.Fatalf("expected agyHookInstalledFor=false after uninstall")
	}

	// Pending marker question dedup matches adapter_agy.go's agyParseQuestions.
	payload := json.RawMessage(`{"questions":"[{\"question\":\"Pick?\",\"options\":[\"A\",\"B\"]}]"}`)
	m := &pendingMarker{Kind: "question", Payload: payload}
	if got, want := contentKey(m), "question:"+questionsContentKey(agyParseQuestions(payload)); got != want {
		t.Errorf("pending contentKey mismatch: got %q want %q", got, want)
	}

	// Layout role + restore planTab.
	if role := paneRole([]psProc{{PID: 1, Comm: "agy"}}); role != "agent" {
		t.Errorf("paneRole(agy) = %q, want agent", role)
	}
	tab := planTab(layoutTab{Agent: AgentAgy, Session: mainID, Cwd: home}, restoreEnv{
		Home: home, Self: "/usr/local/bin/entire-tail", AgyBin: "/Users/u/.local/bin/agy",
		DirExists: isDir,
	})
	if tab.Skip != "" || !strings.Contains(tab.Agent, "--conversation ") {
		t.Errorf("planTab(AgentAgy) = %+v", tab)
	}

	// Trails + WTF transcript extraction.
	evts, err := transcriptTrailEvents(wtfSession{Agent: AgentAgy, ID: mainID, Transcript: mainPath}, home, now.Unix())
	if err != nil || len(evts) == 0 || !strings.Contains(evts[0].Text, "trails/42") {
		t.Fatalf("transcriptTrailEvents(AgentAgy) = %+v, err=%v", evts, err)
	}
	c := &trailsCursor{Fallback: now.Unix()}
	obs := trailsLine(AgentAgy, []byte(strings.Split(mainLines, "\n")[0]), c)
	if len(obs) != 1 || !strings.Contains(obs[0].URL, "/trails/42") {
		t.Fatalf("trailsLine(AgentAgy) = %+v", obs)
	}

	// Serve recordCache + serveTranscriptPath + buildSessionGroups.
	if got := serveTranscriptPath(home, mainID); got != mainPath {
		t.Errorf("serveTranscriptPath = %q, want %q", got, mainPath)
	}
	rc := newRecordCache(time.UTC)
	recs, _ := rc.get(mainPath)
	if len(recs) < 2 || recs[0].Kind != KindUser {
		t.Fatalf("recordCache.get(agy) = %+v", recs)
	}
	groups := buildSessionGroups(nil, []treeSession{{Agent: AgentAgy, ID: mainID, Path: mainPath, Mtime: now.Unix(), Snippet: "Fire Socks", cwd: home}}, nil, nil, nil, func(string) bool { return false }, now.Unix())
	if len(groups) != 1 || len(groups[0].Sessions) != 1 || groups[0].Sessions[0].Agent != AgentAgy {
		t.Fatalf("buildSessionGroups(agy) = %+v", groups)
	}
}
