package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Codex CLI rollouts wrap everything in {timestamp, type, payload}. Only
// response_item entries are rendered; event_msg (UI state), turn_context
// (boundary marker), and session_meta (used during discovery) are ignored.

type codexEvent struct {
	Type      string        `json:"type"`
	Timestamp string        `json:"timestamp"`
	Payload   *codexPayload `json:"payload"`
}

type codexPayload struct {
	Type      string         `json:"type"`
	Role      string         `json:"role"`
	Content   []codexContent `json:"content"`
	Summary   []codexContent `json:"summary"` // reasoning summary blocks
	Name      string         `json:"name"`
	Arguments string         `json:"arguments"` // JSON string for function_call
	Input     string         `json:"input"`     // custom_tool_call: freeform input (code mode: JavaScript)
	Phase     string         `json:"phase"`     // assistant message: "commentary" or "final_answer"
	Cwd       string         `json:"cwd"`       // session_meta only
	Message   string         `json:"message"`   // event_msg/agent_message (preview only)
	// ThreadSource is "user" for a thread the human started and "subagent" for
	// one Codex spawned (session_meta only).
	ThreadSource string `json:"thread_source"`
}

type codexContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func normalizeCodex(line []byte, loc *time.Location) []Record {
	var ev codexEvent
	if err := json.Unmarshal(line, &ev); err != nil || ev.Payload == nil {
		return nil
	}
	if ev.Type != "response_item" {
		return nil
	}
	ts := formatTS(ev.Timestamp, loc)
	p := ev.Payload

	switch p.Type {
	case "message":
		switch p.Role {
		case "user":
			// role=developer entries are the system prefill at session start —
			// not user input — and are intentionally dropped.
			return codexUserRecords(p.Content, ts)
		case "assistant":
			// phase is Codex's own label for the message that ends the turn,
			// so DONE is read, not inferred (the claude stop_reason rule).
			return []Record{{Kind: KindAssistant, Ts: ts, Body: codexJoinText(p.Content, "output_text", "text"), Done: p.Phase == "final_answer"}}
		}
		return nil
	case "reasoning":
		if t := strings.TrimSpace(codexJoinText(p.Summary, "summary_text", "text")); t != "" {
			return []Record{{Kind: KindThinking, Ts: ts, Body: t}}
		}
		return nil
	case "custom_tool_call":
		if p.Name == "exec" {
			name, summary := codexCodeModeCall(p.Input)
			return []Record{{Kind: KindToolUse, Name: name, Summary: summary}}
		}
		name := p.Name
		if name == "" {
			name = "tool"
		}
		return []Record{{Kind: KindToolUse, Name: name, Summary: firstNonEmptyLine(p.Input)}}
	case "function_call", "local_shell_call":
		name := p.Name
		if name == "" {
			name = "tool"
		}
		if name == "spawn_agent" {
			var args struct {
				TaskName string `json:"task_name"`
			}
			_ = json.Unmarshal([]byte(p.Arguments), &args)
			return []Record{{Kind: KindAgentSpawn, Ts: ts, AgentDesc: args.TaskName}}
		}
		return []Record{{Kind: KindToolUse, Name: name, Summary: codexToolSummary(p)}}
	case "function_call_output", "custom_tool_call_output", "local_shell_call_output":
		return []Record{{Kind: KindToolResult, N: 1}}
	}
	return nil
}

// codexInjected are the blocks Codex prepends to a user message itself. Each
// arrives as its own input_text item, so an item is dropped whole or kept whole.
var codexInjected = []string{"<environment_context>", "<recommended_plugins>", "<user_instructions>", "<turn_aborted>"}

var (
	codexImageOpenRe = regexp.MustCompile(`^<image name=(\[[^\]]*\])[^>]*>$`)
	codexActionRe    = regexp.MustCompile(`<action>([^<]*)</action>`)
)

// codexUserRecords lowers a user message to what the human typed. Injected
// context is dropped, an attached image becomes its [Image #N] label, and a
// <user_action> (something done in Codex's UI, like resolving review comments)
// becomes one dim line naming the action.
func codexUserRecords(content []codexContent, ts string) []Record {
	var texts []string
	var notes []Record
	for _, c := range content {
		if c.Type != "input_text" && c.Type != "text" {
			continue
		}
		t := strings.TrimSpace(c.Text)
		switch {
		case strings.HasPrefix(t, "# AGENTS.md instructions"), t == "</image>":
			continue
		case slices.ContainsFunc(codexInjected, func(tag string) bool { return strings.HasPrefix(t, tag) }):
			continue
		case strings.HasPrefix(t, "<user_action>"):
			action := "unknown"
			if m := codexActionRe.FindStringSubmatch(t); m != nil {
				action = strings.TrimSpace(m[1])
			}
			notes = append(notes, Record{Kind: KindTaskNote, Ts: ts, Body: "user action: " + action})
			continue
		}
		if m := codexImageOpenRe.FindStringSubmatch(t); m != nil {
			texts = append(texts, m[1])
			continue
		}
		texts = append(texts, c.Text)
	}
	if len(texts) == 0 {
		return notes
	}
	return append([]Record{{Kind: KindUser, Ts: ts, Body: strings.Join(texts, "\n")}}, notes...)
}

var (
	codexCodeToolRe  = regexp.MustCompile(`tools\.([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	codexCmdRe       = regexp.MustCompile(`"?cmd"?\s*:\s*("(?:[^"\\]|\\.)*")`)
	codexPatchFileRe = regexp.MustCompile(`\*\*\* (?:Add|Update|Delete) File: [^\n\\"'` + "`" + `]+`)
)

// codexCodeModeCall summarises a code-mode exec: JavaScript that calls
// tools.<name>(...). The first tool call names the row; exec_command shows its
// command, apply_patch the first file it touches, anything else its arguments.
// Code with no tool call shows its first line under the name "exec".
func codexCodeModeCall(js string) (string, string) {
	loc := codexCodeToolRe.FindStringSubmatchIndex(js)
	if loc == nil {
		return "exec", strings.TrimSpace(firstNonEmptyLine(js))
	}
	name := js[loc[2]:loc[3]]
	rest := js[loc[1]:]
	switch name {
	case "exec_command":
		if m := codexCmdRe.FindStringSubmatch(rest); m != nil {
			if cmd, err := strconv.Unquote(m[1]); err == nil {
				return name, strings.ReplaceAll(cmd, "\n", " ")
			}
		}
	case "apply_patch":
		// The patch is a template literal (real newlines) or a quoted
		// string (escaped \n), so match the header rather than split lines.
		if m := codexPatchFileRe.FindString(rest); m != "" {
			return name, m
		}
	}
	return name, codexCallArgs(rest)
}

// codexCallArgs returns the text of a call's argument list up to its matching
// close paren, on one line. Parens inside string literals don't count.
func codexCallArgs(s string) string {
	depth, quote := 1, byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return strings.ReplaceAll(strings.TrimSpace(s[:i]), "\n", " ")
			}
		}
	}
	return strings.ReplaceAll(strings.TrimSpace(firstNonEmptyLine(s)), "\n", " ")
}

func codexJoinText(content []codexContent, types ...string) string {
	var texts []string
	for _, c := range content {
		if slices.Contains(types, c.Type) {
			texts = append(texts, c.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func codexToolSummary(p *codexPayload) string {
	var args map[string]json.RawMessage
	parsed := json.Unmarshal([]byte(p.Arguments), &args) == nil
	if !parsed {
		args = map[string]json.RawMessage{}
	}

	str := func(key string) string {
		if raw, ok := firstRaw(args, key); ok {
			return jqToStringRaw(raw)
		}
		return ""
	}

	var s string
	switch p.Name {
	case "exec_command":
		s = str("cmd")
	case "apply_patch":
		s = firstNonEmptyLine(str("input"))
	case "update_plan":
		var plan []json.RawMessage
		if raw, ok := args["plan"]; ok {
			_ = json.Unmarshal(raw, &plan)
		}
		s = strconv.Itoa(len(plan)) + " steps"
	case "view_image":
		s = str("path")
	case "send_message", "followup_task", "interrupt_agent":
		// The message is an encrypted blob; the target is the readable part.
		s = str("target")
	case "shell":
		var cmd []string
		if raw, ok := args["command"]; ok {
			_ = json.Unmarshal(raw, &cmd)
		}
		s = strings.Join(cmd, " ")
	default:
		if parsed {
			var buf bytes.Buffer
			if json.Compact(&buf, []byte(p.Arguments)) == nil {
				s = buf.String()
			} else {
				s = p.Arguments
			}
		} else {
			s = "{}"
		}
	}
	return strings.ReplaceAll(s, "\n", " ")
}

func firstNonEmptyLine(s string) string {
	for l := range strings.SplitSeq(s, "\n") {
		if len(l) > 0 {
			return l
		}
	}
	return ""
}
