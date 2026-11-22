package main

import (
	"testing"
)

func TestNormalizeAgyDoneAndMsgID(t *testing.T) {
	// Final reply (status=DONE, no tool_calls) sets Done=true and MsgID.
	final := []byte(`{"step_index":12,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-19T02:35:08Z","model":"gemini-4-neon-high","input_tokens":14032,"output_tokens":35,"content":"Hi! How can I help you today?"}`)
	got := normalize(AgentAgy, final, utc)
	if len(got) != 1 || got[0].Kind != KindAssistant || !got[0].Done || got[0].MsgID != "agy-12" {
		t.Fatalf("final reply: got %+v", got)
	}

	// Reply with tool_calls is NOT done.
	mid := []byte(`{"step_index":13,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-19T02:35:09Z","content":"Checking...","tool_calls":[{"name":"read_file","args":{"Path":"\"/a/main.go\""}}]}`)
	got = normalize(AgentAgy, mid, utc)
	if len(got) != 2 || got[0].Done || got[1].Kind != KindToolUse || got[1].Name != "read_file" || got[1].Summary != "/a/main.go" {
		t.Fatalf("mid-turn reply: got %+v", got)
	}

	// RUNNING status without tool calls is NOT done yet.
	running := []byte(`{"step_index":14,"source":"MODEL","type":"PLANNER_RESPONSE","status":"RUNNING","created_at":"2026-11-19T02:35:10Z","content":"Still thinking"}`)
	got = normalize(AgentAgy, running, utc)
	if len(got) != 1 || got[0].Done {
		t.Fatalf("running reply must not be Done: got %+v", got)
	}
}

func TestNormalizeAgyThinking(t *testing.T) {
	// Mid-turn PLANNER_RESPONSE with thinking + tool_calls and no content.
	mid := []byte(`{"step_index":506,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-22T01:05:25Z","thinking":"Center the TOP HUD label.\n\n\n","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"ls\""}}]}`)
	got := normalize(AgentAgy, mid, utc)
	if len(got) != 2 || got[0].Kind != KindThinking || got[0].Body != "Center the TOP HUD label." || got[0].Done || got[1].Kind != KindToolUse {
		t.Fatalf("mid-turn thinking: got %+v", got)
	}

	// Final reply with both thinking and content: thinking first (not Done), content Done.
	final := []byte(`{"step_index":450,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-22T00:45:48Z","thinking":"Checking style.","content":"All done."}`)
	got = normalize(AgentAgy, final, utc)
	if len(got) != 2 || got[0].Kind != KindThinking || got[0].Done || got[1].Kind != KindAssistant || !got[1].Done || got[1].Body != "All done." {
		t.Fatalf("final with thinking: got %+v", got)
	}
}

func TestNormalizeAgyAskQuestionAndAnswer(t *testing.T) {
	ask := []byte(`{"step_index":10,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-07-16T08:02:44Z","tool_calls":[{"name":"ask_question","args":{"questions":"[{\"is_multi_select\":false,\"options\":[\"VS Code\",\"Vim / Neovim\"],\"question\":\"Which editor?\"}]"}}]}`)
	got := normalize(AgentAgy, ask, utc)
	if len(got) != 1 || got[0].Kind != KindQuestion || got[0].QID != "agy-10:q0" {
		t.Fatalf("ask_question: got %+v", got)
	}
	if len(got[0].Questions) != 1 || got[0].Questions[0].Question != "Which editor?" || len(got[0].Questions[0].Options) != 2 {
		t.Fatalf("parsed questions = %+v", got[0].Questions)
	}

	ans := []byte(`{"step_index":11,"type":"ASK_QUESTION","status":"DONE","created_at":"2026-07-16T08:02:49Z","content":"Created At: 2026-07-16T18:02:44+10:00\nCompleted At: 2026-07-16T18:02:49+10:00\nA1: Vim / Neovim"}`)
	got = normalize(AgentAgy, ans, utc)
	if len(got) != 1 || got[0].Kind != KindUser || got[0].Body != "A1: Vim / Neovim" {
		t.Fatalf("ASK_QUESTION answer: got %+v", got)
	}
}

func TestNormalizeAgyInvokeSubagentShapes(t *testing.T) {
	single := []byte(`{"step_index":32,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-19T02:43:36Z","tool_calls":[{"name":"invoke_subagent","args":{"Role":"\"Entire-Tail Feature Auditor\"","TypeName":"\"research\"","Prompt":"\"Audit repo\""}}]}`)
	got := normalize(AgentAgy, single, utc)
	if len(got) != 1 || got[0].Kind != KindAgentSpawn || got[0].AgentDesc != "Entire-Tail Feature Auditor" || got[0].AgentType != "research" {
		t.Fatalf("single invoke_subagent: got %+v", got)
	}

	batch := []byte(`{"step_index":16,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-07-16T08:03:00Z","tool_calls":[{"name":"invoke_subagent","args":{"Subagents":"[{\"Role\":\"Workspace Explorer\",\"TypeName\":\"research\",\"Prompt\":\"list\"},{\"Role\":\"Tester\",\"TypeName\":\"self\",\"Prompt\":\"test\"}]"}}]}`)
	got = normalize(AgentAgy, batch, utc)
	if len(got) != 2 || got[0].AgentDesc != "Workspace Explorer" || got[1].AgentDesc != "Tester" || got[1].AgentType != "self" {
		t.Fatalf("batch invoke_subagent: got %+v", got)
	}
}

func TestNormalizeAgyErrorAndSystemNotes(t *testing.T) {
	errStep := []byte(`{"step_index":154,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"DONE","created_at":"2026-05-23T22:12:57Z","error":"failed to read file: no such file"}`)
	got := normalize(AgentAgy, errStep, utc)
	if len(got) != 1 || got[0].Kind != KindTaskNote || got[0].Body != "error: failed to read file: no such file" {
		t.Fatalf("ERROR_MESSAGE: got %+v", got)
	}

	taskMsg := []byte(`{"step_index":55,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-11-19T02:47:31Z","content":"<SYSTEM_MESSAGE>\n[Message] timestamp=2026-11-19T02:47:31Z sender=435011e5/task-52 content=Task id \"435011e5/task-52\" finished with result:\nCommand exited with code 1."}`)
	got = normalize(AgentAgy, taskMsg, utc)
	if len(got) != 1 || got[0].Kind != KindTaskNote || got[0].Body != "task task-52 finished (exit 1)" {
		t.Fatalf("SYSTEM_MESSAGE task: got %+v", got)
	}
}

func TestAgyModernToolSummariesAndColors(t *testing.T) {
	cases := []struct {
		name  string
		args  string
		want  string
		color string
	}{
		{"read_file", `{"Path":"\"/a/b/main.go\""}`, "/a/b/main.go", dotColor("Read")},
		{"write_file", `{"Path":"\"/a/b/out.go\"","Content":"\"hi\""}`, "/a/b/out.go", dotColor("Write")},
		{"multi_replace_file_content", `{"TargetFile":"\"/a/b/c.go\""}`, "/a/b/c.go", dotColor("Edit")},
		{"search_web", `{"query":"\"golang sqlite\""}`, "golang sqlite", dotColor("WebSearch")},
		{"grep_search", `{"Query":"\"foo\"","SearchPath":"\"/src\""}`, "foo in /src", dotColor("Grep")},
		{"manage_task", `{"Action":"\"status\"","TaskId":"\"task-1\""}`, "status task-1", dotColor("TodoWrite")},
		{"send_message", `{"Recipient":"\"agent-1\""}`, "agent-1", dotColor("Agent")},
		{"swarm", `{"action":"\"add\"","name":"\"worker\""}`, "add", dotColor("Agent")},
	}
	for _, c := range cases {
		tc := agyToolCall{Name: c.name, Args: []byte(c.args)}
		if got := agyCallSummary(tc); got != c.want {
			t.Errorf("agyCallSummary(%s) = %q, want %q", c.name, got, c.want)
		}
		if got := dotColor(c.name); got != c.color {
			t.Errorf("dotColor(%s) = %q, want %q", c.name, got, c.color)
		}
	}
}

func TestParseAgyToolResultShapes(t *testing.T) {
	// File read summary
	r := parseAgyToolResult("GENERIC", "Created At: 2026-11-19\nCompleted At: 2026-11-19\nShowing lines 1-40 of 120\n1: package main", "", nil)
	if r == nil || r.Summary != "Read lines 1–40 of 120" {
		t.Fatalf("read summary: got %+v", r)
	}

	// Command output with non-zero exit
	r = parseAgyToolResult("GENERIC", "Created At: x\nCompleted At: y\nCommand exited with code 1.\n\nCommand output:\nFAIL test", "", nil)
	if r == nil || r.Summary != "exit 1" || len(r.Output) != 1 || r.Output[0] != "FAIL test" {
		t.Fatalf("command output: got %+v", r)
	}

	// Subagent spawn confirmation
	r = parseAgyToolResult("GENERIC", "Created At: x\nCreated the following subagent:\n{\n  \"conversationId\": \"dd2ebaca-b587-498e-9ace-4c4b6dc01b05\"\n}", "", nil)
	if r == nil || r.Summary != "subagent dd2ebaca" {
		t.Fatalf("subagent result: got %+v", r)
	}

	// Empty result returns nil
	if r := parseAgyToolResult("GENERIC", "", "", nil); r != nil {
		t.Fatalf("empty result should be nil, got %+v", r)
	}
}
