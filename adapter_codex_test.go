package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Codex 0.16x prepends context to the first user message as extra input_text
// items: AGENTS.md, <environment_context>, <recommended_plugins>. None of it is
// the human's words.
func TestNormalizeCodexDropsInjectedUserContext(t *testing.T) {
	line := []byte(`{"type":"response_item","timestamp":"2026-11-11T04:07:25Z","payload":{"type":"message","role":"user","content":[` +
		`{"type":"input_text","text":"# AGENTS.md instructions\n\n<INSTRUCTIONS>\nrules\n</INSTRUCTIONS>"},` +
		`{"type":"input_text","text":"<environment_context>\n  <cwd>/x</cwd>\n</environment_context>"},` +
		`{"type":"input_text","text":"<recommended_plugins>\nstuff\n</recommended_plugins>"}]}}`)
	if got := normalize(AgentCodex, line, utc); got != nil {
		t.Errorf("an all-injected user message must render nothing, got %+v", got)
	}
}

func TestNormalizeCodexUserImage(t *testing.T) {
	line := []byte(`{"type":"response_item","timestamp":"2026-11-11T04:07:25Z","payload":{"type":"message","role":"user","content":[` +
		`{"type":"input_text","text":"<image name=[Image #1] path=\"/var/folders/x.png\">"},` +
		`{"type":"input_image","image_url":"data:image/png;base64,AAAA"},` +
		`{"type":"input_text","text":"</image>"},` +
		`{"type":"input_text","text":"what is this?"}]}}`)
	got := normalize(AgentCodex, line, utc)
	want := []Record{{Kind: KindUser, Ts: "2026-11-11 04:07:25", Body: "[Image #1]\nwhat is this?"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v want %+v", got, want)
	}
}

// A <user_action> block is Codex reporting something the human did in its UI
// (picking review comments to resolve). One line says what, not the payload.
func TestNormalizeCodexUserAction(t *testing.T) {
	line := []byte(`{"type":"response_item","timestamp":"2026-11-11T04:07:25Z","payload":{"type":"message","role":"user","content":[` +
		`{"type":"input_text","text":"<user_action>\n  <context>User initiated a review task.</context>\n  <action>review</action>\n  <results>\n  long review output\n  </results>\n  </user_action>"}]}}`)
	got := normalize(AgentCodex, line, utc)
	want := []Record{{Kind: KindTaskNote, Ts: "2026-11-11 04:07:25", Body: "user action: review"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v want %+v", got, want)
	}
}

// A user prompt that happens to be wrapped in a tag (an agent-written <task>)
// is still the prompt.
func TestNormalizeCodexKeepsUnknownTags(t *testing.T) {
	line := []byte(`{"type":"response_item","timestamp":"2026-11-11T04:07:25Z","payload":{"type":"message","role":"user","content":[` +
		`{"type":"input_text","text":"<task>\nrebase it\n</task>"}]}}`)
	got := normalize(AgentCodex, line, utc)
	if len(got) != 1 || got[0].Kind != KindUser || got[0].Body != "<task>\nrebase it\n</task>" {
		t.Errorf("got %+v", got)
	}
}

func TestNormalizeCodexFinalAnswerIsDone(t *testing.T) {
	mk := func(phase string) []byte {
		return []byte(`{"type":"response_item","timestamp":"2026-11-11T04:07:25Z","payload":{"type":"message","role":"assistant","phase":"` + phase + `","content":[{"type":"output_text","text":"hi"}]}}`)
	}
	if got := normalize(AgentCodex, mk("final_answer"), utc); len(got) != 1 || !got[0].Done {
		t.Errorf("final_answer must set Done, got %+v", got)
	}
	if got := normalize(AgentCodex, mk("commentary"), utc); len(got) != 1 || got[0].Done {
		t.Errorf("commentary must not set Done, got %+v", got)
	}
}

func TestNormalizeCodexReasoning(t *testing.T) {
	line := []byte(`{"type":"response_item","timestamp":"2026-11-11T04:07:25Z","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"Checking tests first."}]}}`)
	got := normalize(AgentCodex, line, utc)
	want := []Record{{Kind: KindThinking, Ts: "2026-11-11 04:07:25", Body: "Checking tests first."}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v want %+v", got, want)
	}
	empty := []byte(`{"type":"response_item","timestamp":"2026-11-11T04:07:25Z","payload":{"type":"reasoning","summary":[]}}`)
	if got := normalize(AgentCodex, empty, utc); got != nil {
		t.Errorf("empty reasoning should be nil, got %+v", got)
	}
}

// Code mode: every tool call is one custom_tool_call named "exec" whose input
// is JavaScript calling tools.<name>(...). The summary is the call inside.
func TestCodexCodeModeSummary(t *testing.T) {
	cases := []struct {
		input    string
		wantName string
		want     string
	}{
		{`const r = await tools.exec_command({"cmd":"sed -n '1,240p' a.md","workdir":"/x"});\ntext(r.output)`, "exec_command", "sed -n '1,240p' a.md"},
		{`let{output}=await tools.exec_command({cmd:"python3 -c \"print(1)\"", yield_time_ms: 1000})`, "exec_command", `python3 -c "print(1)"`},
		{"await tools.apply_patch(`*** Begin Patch\n*** Update File: /x/a.go\n@@\n-a\n+b\n*** End Patch`)", "apply_patch", "*** Update File: /x/a.go"},
		{`await tools.apply_patch("*** Begin Patch\n*** Add File: /x/package.json\n+{\n*** End Patch")`, "apply_patch", "*** Add File: /x/package.json"},
		{`const r = await tools.web__run({search_query:[{q:"tomtom forever"}]})`, "web__run", `{search_query:[{q:"tomtom forever"}]}`},
		{"\n\nfor (const f of files) {\n  x(f)\n}", "exec", "for (const f of files) {"},
	}
	for _, c := range cases {
		name, got := codexCodeModeCall(c.input)
		if name != c.wantName || got != c.want {
			t.Errorf("codexCodeModeCall(%q) = %q, %q; want %q, %q", c.input, name, got, c.wantName, c.want)
		}
	}
}

func TestNormalizeCodexCustomToolCall(t *testing.T) {
	line := []byte(`{"type":"response_item","timestamp":"2026-11-11T04:07:25Z","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"const r = await tools.exec_command({\"cmd\":\"git status\"})"}}`)
	got := normalize(AgentCodex, line, utc)
	want := []Record{{Kind: KindToolUse, Name: "exec_command", Summary: "git status"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v want %+v", got, want)
	}
}

// Multi-agent mode. spawn_agent is a subagent launch; the message fields are
// encrypted blobs, so the other calls show only their target.
func TestNormalizeCodexMultiAgent(t *testing.T) {
	spawn := []byte(`{"type":"response_item","timestamp":"2026-11-11T04:07:25Z","payload":{"type":"function_call","name":"spawn_agent","arguments":"{\"task_name\":\"spec_review\",\"fork_turns\":\"all\",\"message\":\"gAAAAAB\"}"}}`)
	want := []Record{{Kind: KindAgentSpawn, Ts: "2026-11-11 04:07:25", AgentDesc: "spec_review"}}
	if got := normalize(AgentCodex, spawn, utc); !reflect.DeepEqual(got, want) {
		t.Errorf("spawn: got %+v want %+v", got, want)
	}
	send := []byte(`{"type":"response_item","timestamp":"2026-11-11T04:07:25Z","payload":{"type":"function_call","name":"send_message","arguments":"{\"target\":\"/root\",\"message\":\"gAAAAAB\"}"}}`)
	want = []Record{{Kind: KindToolUse, Name: "send_message", Summary: "/root"}}
	if got := normalize(AgentCodex, send, utc); !reflect.DeepEqual(got, want) {
		t.Errorf("send: got %+v want %+v", got, want)
	}
}

// The `x` workspace's tail waits for a rollout that wasn't there at launch, in
// its own folder, and never latches onto a subagent's.
func TestNewCodexRollout(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".codex", "sessions", "2026", "11", "11")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, meta string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(meta+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := write("rollout-a.jsonl", `{"type":"session_meta","payload":{"cwd":"/proj","thread_source":"user"}}`)
	before := map[string]bool{old: true}
	if got := newCodexRollout(newCodexScanner(home), before, "/proj"); got != "" {
		t.Fatalf("nothing new yet, got %q", got)
	}
	write("rollout-b.jsonl", `{"type":"session_meta","payload":{"cwd":"/elsewhere","thread_source":"user"}}`)
	write("rollout-c.jsonl", `{"type":"session_meta","payload":{"cwd":"/proj","thread_source":"subagent"}}`)
	if got := newCodexRollout(newCodexScanner(home), before, "/proj"); got != "" {
		t.Fatalf("other folder and subagent must not match, got %q", got)
	}
	want := write("rollout-d.jsonl", `{"type":"session_meta","payload":{"cwd":"/proj/","thread_source":"user"}}`)
	if got := newCodexRollout(newCodexScanner(home), before, "/proj"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestBuildCodexTree(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	dir := filepath.Join(home, ".codex", "sessions", "2026", "11", "11")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const named = "01a1c8c9-4afe-77b2-a758-5cf9f4aebcf6"
	const plain = "01a1c8c9-0000-77b2-a758-000000000001"
	const sub = "01a1c8c9-0000-77b2-a758-000000000002"
	const review = "01a1c8c9-0000-77b2-a758-000000000003"
	user := func(text string) string {
		return `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"` + text + `"}]}}`
	}
	write := func(id, threadSource string, lines ...string) {
		meta := `{"type":"session_meta","payload":{"id":"` + id + `","cwd":"` + proj + `","thread_source":"` + threadSource + `"}}`
		body := meta + "\n" + strings.Join(lines, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(dir, "rollout-2026-11-11T10-00-00-"+id+".jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(named, "user", user("<environment_context>x</environment_context>"), user("build the WoW helper"))
	write(plain, "user", user("fix the flaky test"), `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Found the Race"}]}}`)
	write(sub, "subagent", user("review this"))
	write(review, "user", user(`<user_action>\n<action>review</action>\n</user_action>`))
	index := `{"id":"` + named + `","thread_name":"old name"}` + "\n" + `{"id":"` + named + `","thread_name":"WoW helper MCP"}` + "\n"
	if err := os.WriteFile(filepath.Join(home, ".codex", "session_index.jsonl"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}

	tree := buildCodexTree(home, proj, 7, time.Now().Unix(), true)
	if len(tree.Folders) != 1 {
		t.Fatalf("folders = %+v", tree.Folders)
	}
	f := tree.Folders[0]
	if f.Dir != proj || !f.Expanded {
		t.Errorf("folder dir=%q expanded=%v", f.Dir, f.Expanded)
	}
	got := map[string]treeSession{}
	for _, s := range f.Sessions {
		got[s.ID] = s
	}
	if s := got[review]; s.Snippet != "user action: review" {
		t.Errorf("review-only row snippet = %q", s.Snippet)
	}
	if len(got) != 3 {
		t.Fatalf("want 3 sessions (subagent dropped), got %+v", f.Sessions)
	}
	if s := got[named]; s.Agent != AgentCodex || s.Snippet != "WoW helper MCP" {
		t.Errorf("named row = %+v, want the last thread_name", s)
	}
	if s := got[plain]; s.Snippet != "fix the flaky test" || !strings.Contains(s.Content, "found the race") {
		t.Errorf("plain row snippet=%q content=%q", s.Snippet, s.Content)
	}
}

// A review subagent writes its own rollout in the same cwd and is usually the
// newest file there. Tailing "codex in this folder" means the human's thread.
func TestCodexScannerSkipsSubagentRollouts(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".codex", "sessions", "2026", "11", "11")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(dir, "rollout-2026-11-11T10-00-00-a.jsonl")
	sub := filepath.Join(dir, "rollout-2026-11-11T10-05-00-b.jsonl")
	write := func(p, meta string) {
		if err := os.WriteFile(p, []byte(meta+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(main, `{"type":"session_meta","payload":{"cwd":"/proj","thread_source":"user"}}`)
	write(sub, `{"type":"session_meta","payload":{"cwd":"/proj","thread_source":"subagent","source":{"subagent":"review"}}}`)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(main, old, old); err != nil {
		t.Fatal(err)
	}
	if got := newCodexScanner(home).findForCwd("/proj"); got != main {
		t.Errorf("findForCwd = %q, want the user thread %q", got, main)
	}
}
