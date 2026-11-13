package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPromptFromMarkerPermission(t *testing.T) {
	m := &pendingMarker{Kind: "permission", Payload: json.RawMessage(`{"tool_name":"Bash","tool_input":{"command":"go test ./...\ngo vet ./...","description":"run tests"}}`)}
	p := promptFromMarker(m)
	if p == nil || p.Kind != "permission" || p.Tool != "Bash" {
		t.Fatalf("prompt = %+v", p)
	}
	if p.Detail != "go test ./...\ngo vet ./..." {
		t.Errorf("a Bash detail is the command as typed, got %q", p.Detail)
	}
	if p.Summary == "" {
		t.Errorf("summary empty")
	}

	m = &pendingMarker{Kind: "permission", Payload: json.RawMessage(`{"tool_name":"Write","tool_input":{"file_path":"/x/a.go","content":"package a"}}`)}
	p = promptFromMarker(m)
	if !strings.Contains(p.Detail, "\n  \"file_path\": \"/x/a.go\"") {
		t.Errorf("other tools show indented JSON, got %q", p.Detail)
	}
}

func TestPromptFromMarkerQuestion(t *testing.T) {
	m := &pendingMarker{Kind: "question", Payload: json.RawMessage(`{"questions":[{"question":"Which?","header":"Pick","options":[{"label":"A"},{"label":"B"}]}]}`)}
	p := promptFromMarker(m)
	if p == nil || p.Kind != "question" || len(p.Questions) != 1 || p.Questions[0].Question != "Which?" {
		t.Fatalf("prompt = %+v", p)
	}
	if promptFromMarker(&pendingMarker{Kind: "question", Payload: json.RawMessage(`{}`)}) != nil {
		t.Errorf("a question marker with no questions is no prompt")
	}
}

func tapLines(evs ...tapEvent) []byte {
	var b strings.Builder
	for _, e := range evs {
		j, _ := json.Marshal(e)
		b.Write(j)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

func TestTapOpenQuestion(t *testing.T) {
	q := json.RawMessage(`{"questions":[{"question":"Ship it?","options":[{"label":"Yes"},{"label":"No"}]}]}`)
	sidecar := tapLines(
		// an earlier ordinary turn
		tapEvent{Kind: "text", MsgID: "m1", Text: "earlier"},
		tapEvent{Kind: "message_stop", MsgID: "m1", StopReason: "end_turn"},
		// the question, with the preamble the transcript withholds
		tapEvent{Kind: "text", MsgID: "m2", Text: "Tests pass. One thing first:"},
		tapEvent{Kind: "tool_use", MsgID: "m2", Name: "AskUserQuestion", ToolID: "toolu_Q1", Input: q},
		tapEvent{Kind: "message_stop", MsgID: "m2", StopReason: "tool_use"},
	)
	// The scan window may start mid-line.
	window := append([]byte(`ial line"}`+"\n"), sidecar...)

	p := tapOpenQuestion(window, []byte(`{"type":"user"}`))
	if p == nil || p.Kind != "question" {
		t.Fatalf("prompt = %+v", p)
	}
	if len(p.Preamble) != 1 || p.Preamble[0] != "Tests pass. One thing first:" {
		t.Errorf("preamble = %q", p.Preamble)
	}
	if len(p.Questions) != 1 || p.Questions[0].Question != "Ship it?" {
		t.Errorf("questions = %+v", p.Questions)
	}

	// Once answered, Claude writes the message, and its tool id is on disk.
	if tapOpenQuestion(sidecar, []byte(`..."id":"toolu_Q1"...`)) != nil {
		t.Errorf("an answered question is still reported")
	}
	if tapOpenQuestion(nil, nil) != nil {
		t.Errorf("no sidecar, no prompt")
	}

	// A question answered long ago, its id scrolled out of the transcript
	// window, followed by more turns: not waiting. Nothing can follow a
	// question on the wire until it's answered, so only the newest message
	// counts.
	later := append(append([]byte{}, sidecar...), tapLines(
		tapEvent{Kind: "text", MsgID: "m3", Text: "carrying on"},
		tapEvent{Kind: "message_stop", MsgID: "m3", StopReason: "end_turn"},
	)...)
	if p := tapOpenQuestion(later, []byte(`{"type":"user"}`)); p != nil {
		t.Errorf("an old question followed by more turns is reported as waiting: %+v", p)
	}
}

func TestAttachPromptsOnlyRunningAndWaiting(t *testing.T) {
	groups := []apiGroup{{Sessions: []apiSession{
		{ID: "a", Running: true, State: stateNeedsYou},
		{ID: "b", Running: true, State: stateThinking},
		{ID: "c", Running: false, State: stateExited},
	}}}
	attachPrompts(groups, func(id string) *apiPrompt { return &apiPrompt{Kind: "permission", Tool: id} })
	got := groups[0].Sessions
	if got[0].Prompt == nil || got[1].Prompt != nil || got[2].Prompt != nil {
		t.Errorf("prompts = %+v %+v %+v", got[0].Prompt, got[1].Prompt, got[2].Prompt)
	}
}
