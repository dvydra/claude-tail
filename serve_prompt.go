package main

import (
	"bytes"
	"encoding/json"
	"strings"
)

// apiPrompt is what a session is blocked on, for the phone: the permission
// request Claude is showing, or a question card. The transcript holds neither
// while it waits (Claude writes the question's whole message only after the
// answer, and a permission request never), so this comes from the pending-hook
// marker and the API tap's sidecar.
type apiPrompt struct {
	Kind string `json:"kind"` // "permission" | "question"
	// Tool and Summary say what a permission is for: "Bash", "go test ./...".
	Tool    string `json:"tool,omitempty"`
	Summary string `json:"summary,omitempty"`
	// Detail is the request in full: a Bash command, or the tool input as
	// indented JSON, capped so a huge Write doesn't ride every list poll.
	Detail    string        `json:"detail,omitempty"`
	Questions []apiQuestion `json:"questions,omitempty"`
	// Preamble is the text Claude wrote before asking, which the transcript
	// withholds until the answer. Only the tap has it.
	Preamble []string `json:"preamble,omitempty"`
}

const promptDetailMax = 4000

// promptFromMarker turns a pending-hook marker into a prompt.
func promptFromMarker(m *pendingMarker) *apiPrompt {
	if m == nil {
		return nil
	}
	if m.Kind == "question" {
		qs := parsePendingQuestions(m.Payload)
		if len(qs) == 0 {
			return nil
		}
		return &apiPrompt{Kind: "question", Questions: toAPIQuestions(qs)}
	}
	var p struct {
		ToolName  string          `json:"tool_name"`
		ToolInput json.RawMessage `json:"tool_input"`
	}
	_ = json.Unmarshal(m.Payload, &p)
	return &apiPrompt{
		Kind:    "permission",
		Tool:    p.ToolName,
		Summary: claudeToolSummary(p.ToolName, p.ToolInput),
		Detail:  permissionDetail(p.ToolName, p.ToolInput),
	}
}

// permissionDetail is the request in full: a Bash command as typed, anything
// else as indented JSON.
func permissionDetail(tool string, input json.RawMessage) string {
	if len(input) == 0 {
		return ""
	}
	if tool == "Bash" {
		var b struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(input, &b) == nil && b.Command != "" {
			return truncateRunes(b.Command, promptDetailMax)
		}
	}
	var out bytes.Buffer
	if json.Indent(&out, input, "", "  ") != nil {
		return truncateRunes(string(input), promptDetailMax)
	}
	return truncateRunes(out.String(), promptDetailMax)
}

func toAPIQuestions(qs []QuestionItem) []apiQuestion {
	out := make([]apiQuestion, 0, len(qs))
	for _, q := range qs {
		out = append(out, apiQuestion{Header: q.Header, Question: q.Question, Options: q.Options})
	}
	return out
}

// tapSidecarScan is how much of a sidecar's end is read for a pending
// question. A message with a long preamble fits easily.
const tapSidecarScan = 256 << 10

// tapOpenQuestion finds the newest question in a session's tap sidecar that
// the transcript doesn't have yet. Claude writes a question's message only
// once it's answered, so a question id absent from the transcript is a
// question still waiting.
func tapOpenQuestion(sidecar []byte, transcriptTail []byte) *apiPrompt {
	if len(sidecar) == 0 {
		return nil
	}
	// The scan window can start mid-line: drop the partial first line.
	if i := bytes.IndexByte(sidecar, '\n'); i >= 0 && sidecar[0] != '{' {
		sidecar = sidecar[i+1:]
	}
	var evs []tapEvent
	for _, line := range bytes.Split(sidecar, []byte("\n")) {
		var ev tapEvent
		if len(line) > 0 && json.Unmarshal(line, &ev) == nil {
			evs = append(evs, ev)
		}
	}
	// Only the newest complete message can be a waiting question: nothing
	// follows a question on the wire until it's answered. Looking further back
	// found questions answered long ago, whose ids had scrolled out of the
	// transcript window.
	groups := tapGroupMessages(evs)
	if len(groups) == 0 {
		return nil
	}
	p, ok := tapPending(groups[len(groups)-1])
	if !ok {
		return nil
	}
	if p.QID != "" && bytes.Contains(transcriptTail, []byte(p.QID)) {
		return nil // answered: the question's message is on disk
	}
	pre := make([]string, 0, len(p.Preamble))
	for _, t := range p.Preamble {
		if t = strings.TrimSpace(t); t != "" {
			pre = append(pre, t)
		}
	}
	return &apiPrompt{Kind: "question", Questions: toAPIQuestions(p.Questions), Preamble: pre}
}

// sessionPrompt is what a running session is blocked on, or nil. The tap's
// question wins over the marker's because it carries the preamble; a
// permission comes only from the marker.
func sessionPrompt(home, id, transcript string) *apiPrompt {
	var tail []byte
	if transcript != "" {
		tail = readTail(transcript, tapSidecarScan)
	}
	if p := tapOpenQuestion(readTail(tapSidecarPath(home, id), tapSidecarScan), tail); p != nil {
		return p
	}
	m, ok := readPendingMarker(home, id)
	if !ok {
		return nil
	}
	return promptFromMarker(m)
}

// attachPrompts fills in Prompt on running sessions that are waiting on the
// user. Only those: an exited session can't be answered.
func attachPrompts(groups []apiGroup, prompt func(id string) *apiPrompt) {
	for gi := range groups {
		for si := range groups[gi].Sessions {
			s := &groups[gi].Sessions[si]
			if s.Running && s.State == stateNeedsYou {
				s.Prompt = prompt(s.ID)
			}
		}
	}
}
