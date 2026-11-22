package main

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Antigravity (agy) CLI transcripts are line-per-step records. We render
// USER_INPUT, PLANNER_RESPONSE, ASK_QUESTION answers, ERROR_MESSAGE, relevant
// SYSTEM_MESSAGE task notifications, and tool-output steps (TOOLRESULT).
// Everything else (CONVERSATION_HISTORY, EPHEMERAL_MESSAGE, CHECKPOINT, …) is
// ignored.

type agyEvent struct {
	StepIndex       *int            `json:"step_index"`
	Type            string          `json:"type"`
	Source          string          `json:"source"`
	Status          string          `json:"status"`
	CreatedAt       string          `json:"created_at"`
	Content         json.RawMessage `json:"content"`
	Thinking        string          `json:"thinking"`
	Error           string          `json:"error"`
	ExitCode        *int            `json:"exit_code"`
	Model           string          `json:"model"`
	InputTokens     int             `json:"input_tokens"`
	CacheReadTokens int             `json:"cache_read_tokens"`
	OutputTokens    int             `json:"output_tokens"`
	ToolCalls       []agyToolCall   `json:"tool_calls"`
}

type agyToolCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

// agyResultTypes are the tool-output step types, each 1:1 with a tool_call in
// the preceding PLANNER_RESPONSE. ASK_QUESTION is handled separately so an
// answered question surfaces as a USER turn rather than a generic tool result.
var agyResultTypes = []string{
	"RUN_COMMAND", "VIEW_FILE", "LIST_DIRECTORY", "GREP_SEARCH", "VIEW_CODE_ITEM",
	"WRITE_TO_FILE", "REPLACE_FILE_CONTENT", "EDIT_FILE", "SEARCH_WEB",
	"READ_URL_CONTENT", "CODE_ACTION", "INVOKE_SUBAGENT", "GENERIC",
}

var (
	userEnvelopeRe    = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
	agyShowingLinesRe = regexp.MustCompile(`^Showing lines (\d+)-(\d+) of (\d+)`)
	agyExitCodeRe     = regexp.MustCompile(`(?m)^Command exited with code (\d+)\.?`)
	agySysMsgTaskRe   = regexp.MustCompile(`Task id "([^"]+)" finished with result:`)
	agySysMsgSenderRe = regexp.MustCompile(`\[Message\]\s+timestamp=\S+\s+sender=(\S+)`)
)

func normalizeAgy(line []byte, loc *time.Location) []Record {
	var ev agyEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		return nil
	}
	ts := formatTS(ev.CreatedAt, loc)
	content := rawAsString(ev.Content)
	msgID := ""
	if ev.StepIndex != nil {
		msgID = "agy-" + strconv.Itoa(*ev.StepIndex)
	}

	switch {
	case ev.Type == "USER_INPUT":
		// One USER record per <USER_REQUEST> envelope; none if absent (matches
		// jq's capture(...;"g") | .m, which yields nothing when there's no
		// match, dropping the record).
		var out []Record
		for _, m := range userEnvelopeRe.FindAllStringSubmatch(content, -1) {
			out = append(out, Record{Kind: KindUser, Ts: ts, Body: markPastes(m[1])})
		}
		return out

	case ev.Type == "PLANNER_RESPONSE":
		var out []Record
		if thinking := strings.TrimSpace(ev.Thinking); thinking != "" {
			out = append(out, Record{Kind: KindThinking, Ts: ts, Body: thinking})
		}
		done := ev.Status == "DONE" && len(ev.ToolCalls) == 0
		if content != "" {
			out = append(out, Record{Kind: KindAssistant, Ts: ts, Body: content, Done: done, MsgID: msgID})
		}
		for i, tc := range ev.ToolCalls {
			switch tc.Name {
			case "ask_question":
				qs := agyParseQuestions(tc.Args)
				qid := ""
				if msgID != "" {
					qid = msgID + ":q" + strconv.Itoa(i)
				} else {
					qid = questionsContentKey(qs)
				}
				out = append(out, Record{Kind: KindQuestion, Ts: ts, QID: qid, Questions: qs})
			case "invoke_subagent":
				spawns := agyParseSubagentSpawns(tc.Args, ts)
				if len(spawns) > 0 {
					out = append(out, spawns...)
				} else {
					out = append(out, Record{Kind: KindAgentSpawn, Ts: ts, AgentDesc: agyCallSummary(tc)})
				}
			default:
				out = append(out, Record{Kind: KindToolUse, Name: tc.Name, Summary: agyCallSummary(tc)})
			}
		}
		return out

	case ev.Type == "ASK_QUESTION":
		body := agyStripStepTimestamps(content)
		if body != "" {
			return []Record{{Kind: KindUser, Ts: ts, Body: body}}
		}
		return []Record{{Kind: KindToolResult, N: 1}}

	case ev.Type == "ERROR_MESSAGE":
		msg := strings.TrimSpace(firstNonEmptyLine(ev.Error))
		if msg == "" {
			msg = strings.TrimSpace(firstNonEmptyLine(agyStripStepTimestamps(content)))
		}
		if msg == "" {
			return nil
		}
		return []Record{{Kind: KindTaskNote, Ts: ts, Body: "error: " + truncateRunes(msg, taskNoteMaxRunes)}}

	case ev.Type == "SYSTEM_MESSAGE":
		if note := agySystemMessageNote(content); note != "" {
			return []Record{{Kind: KindTaskNote, Ts: ts, Body: note}}
		}
		return nil

	case slices.Contains(agyResultTypes, ev.Type):
		return []Record{{Kind: KindToolResult, N: 1, Result: parseAgyToolResult(ev.Type, content, ev.Error, ev.ExitCode)}}
	}
	return nil
}

// agyParseQuestions decodes agy's ask_question tool args into QuestionItems.
// agy pre-stringifies every arg value, so `questions` may arrive either as a
// JSON array or as a JSON-encoded string containing a JSON array.
func agyParseQuestions(argsRaw json.RawMessage) []QuestionItem {
	var a map[string]json.RawMessage
	if json.Unmarshal(argsRaw, &a) != nil {
		return nil
	}
	raw, ok := a["questions"]
	if !ok {
		return nil
	}
	// Unwrap one level of string encoding when agy pre-stringified the array.
	var asStr string
	if json.Unmarshal(raw, &asStr) == nil {
		raw = []byte(asStr)
	}
	var items []struct {
		Question string   `json:"question"`
		Header   string   `json:"header"`
		Options  []string `json:"options"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	out := make([]QuestionItem, 0, len(items))
	for _, q := range items {
		it := QuestionItem{
			Header:   q.Header,
			Question: strings.ReplaceAll(strings.TrimSpace(q.Question), "\n", " "),
		}
		for _, o := range q.Options {
			it.Options = append(it.Options, strings.ReplaceAll(strings.TrimSpace(o), "\n", " "))
		}
		out = append(out, it)
	}
	return out
}

// agyParseSubagentSpawns handles both agy's single-subagent invoke_subagent
// args ({Role, TypeName, Prompt}) and its batch shape ({Subagents: "[...]"}).
func agyParseSubagentSpawns(argsRaw json.RawMessage, ts string) []Record {
	var a map[string]json.RawMessage
	if json.Unmarshal(argsRaw, &a) != nil {
		return nil
	}
	if raw, ok := a["Subagents"]; ok {
		var asStr string
		if json.Unmarshal(raw, &asStr) == nil {
			raw = []byte(asStr)
		}
		var batch []struct {
			Role     string `json:"Role"`
			TypeName string `json:"TypeName"`
			Prompt   string `json:"Prompt"`
		}
		if json.Unmarshal(raw, &batch) == nil && len(batch) > 0 {
			out := make([]Record, 0, len(batch))
			for _, b := range batch {
				desc := b.Role
				if desc == "" {
					desc = firstNonEmptyLine(b.Prompt)
				}
				out = append(out, Record{
					Kind:      KindAgentSpawn,
					Ts:        ts,
					AgentDesc: strings.ReplaceAll(strings.TrimSpace(desc), "\n", " "),
					AgentType: b.TypeName,
				})
			}
			return out
		}
	}
	pick := func(keys ...string) string {
		if raw, ok := firstRaw(a, keys...); ok {
			return strings.TrimSpace(unqRaw(raw))
		}
		return ""
	}
	role := pick("Role", "role")
	typ := pick("TypeName", "type_name")
	if role == "" {
		role = firstNonEmptyLine(pick("Prompt", "prompt"))
	}
	if role == "" && typ == "" {
		return nil
	}
	return []Record{{
		Kind:      KindAgentSpawn,
		Ts:        ts,
		AgentDesc: strings.ReplaceAll(role, "\n", " "),
		AgentType: typ,
	}}
}

// agyStripStepTimestamps removes agy's leading "Created At: ..." / "Completed At: ..."
// metadata lines from tool step contents.
func agyStripStepTimestamps(content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	i := 0
	for i < len(lines) {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "Created At:") || strings.HasPrefix(t, "Completed At:") {
			i++
			continue
		}
		break
	}
	return strings.TrimSpace(strings.Join(lines[i:], "\n"))
}

// agySystemMessageNote reduces an agy SYSTEM_MESSAGE (background task
// completion or subagent message) to a compact one-line task note, returning ""
// for system scaffolding that isn't useful to render.
func agySystemMessageNote(content string) string {
	if content == "" {
		return ""
	}
	if m := agySysMsgTaskRe.FindStringSubmatch(content); m != nil {
		taskID := m[1]
		if idx := strings.LastIndexByte(taskID, '/'); idx >= 0 {
			taskID = taskID[idx+1:]
		}
		summary := "task " + taskID + " finished"
		if ec := agyExitCodeRe.FindStringSubmatch(content); ec != nil {
			summary += " (exit " + ec[1] + ")"
		}
		return truncateRunes(summary, taskNoteMaxRunes)
	}
	if m := agySysMsgSenderRe.FindStringSubmatch(content); m != nil {
		sender := m[1]
		if len(sender) > 8 {
			sender = sender[:8]
		}
		// Extract headline from content=... if present.
		if _, after, ok := strings.Cut(content, "content="); ok {
			line := strings.TrimSpace(firstNonEmptyLine(after))
			if line != "" {
				return truncateRunes("message from "+sender+": "+line, taskNoteMaxRunes)
			}
		}
		return "message from " + sender
	}
	return ""
}

// parseAgyToolResult builds rich full-mode tool result details from an agy
// tool-output step. Returns nil when the step carries no useful detail (keeping
// dots mode and empty test fixtures unchanged).
func parseAgyToolResult(stepType, content, errMsg string, exitCode *int) *ToolResult {
	if errMsg != "" {
		return &ToolResult{Summary: "error: " + strings.TrimSpace(firstNonEmptyLine(errMsg))}
	}
	body := agyStripStepTimestamps(content)
	if body == "" {
		if exitCode != nil {
			return &ToolResult{Summary: "exit " + strconv.Itoa(*exitCode)}
		}
		return nil
	}
	lines := strings.Split(body, "\n")

	// File reads ("Showing lines X-Y of Z" or "Partial read (lines X-Y of Z)"):
	// show a Claude-style one-line read summary instead of dumping the whole file.
	if m := agyShowingLinesRe.FindStringSubmatch(lines[0]); m != nil {
		return &ToolResult{Summary: "Read lines " + m[1] + "–" + m[2] + " of " + m[3]}
	}
	if strings.HasPrefix(lines[0], "Partial read (") {
		return &ToolResult{Summary: lines[0]}
	}
	if stepType == "VIEW_FILE" || stepType == "VIEW_CODE_ITEM" {
		return &ToolResult{Summary: "Read " + plural(len(lines), "line")}
	}

	// Code edits / file creations.
	if stepType == "CODE_ACTION" || stepType == "WRITE_TO_FILE" || stepType == "REPLACE_FILE_CONTENT" || stepType == "EDIT_FILE" {
		return &ToolResult{Summary: firstNonEmptyLine(body)}
	}
	if body == "Created file." || strings.HasPrefix(body, "Edited ") || strings.HasPrefix(body, "Wrote ") {
		return &ToolResult{Summary: firstNonEmptyLine(body)}
	}

	// Subagent spawn confirmation.
	if stepType == "INVOKE_SUBAGENT" || strings.HasPrefix(body, "Created the following subagent") {
		if cid := agyExtractSubagentID(body); cid != "" {
			return &ToolResult{Summary: "subagent " + shortID(cid)}
		}
		return &ToolResult{Summary: firstNonEmptyLine(body)}
	}

	// Command output: extract exit code + command output section when present.
	if stepType == "RUN_COMMAND" || strings.Contains(body, "Command exited with code ") || strings.Contains(body, "Command output:") {
		summary := ""
		var out []string
		inOutput := false
		for _, l := range lines {
			t := strings.TrimSpace(l)
			if m := agyExitCodeRe.FindStringSubmatch(t); m != nil {
				if m[1] != "0" {
					summary = "exit " + m[1]
				}
				continue
			}
			if t == "Command output:" {
				inOutput = true
				continue
			}
			if strings.HasPrefix(t, "The tool's output was truncated") || strings.HasPrefix(t, "Here is a preview") {
				continue
			}
			if inOutput {
				out = append(out, strings.TrimRight(l, "\r"))
			}
		}
		if !inOutput {
			out = outputLines(strings.ReplaceAll(body, "\r\n", "\n"))
		} else {
			out = outputLines(strings.Join(out, "\n"))
		}
		if exitCode != nil && *exitCode != 0 && summary == "" {
			summary = "exit " + strconv.Itoa(*exitCode)
		}
		if summary == "" && len(out) == 0 {
			return nil
		}
		return &ToolResult{Summary: summary, Output: out}
	}

	// Generic / search / list results: show output lines cleanly.
	return &ToolResult{Output: outputLines(strings.ReplaceAll(body, "\r\n", "\n"))}
}

var agySubagentIDRe = regexp.MustCompile(`"conversationId"\s*:\s*"([0-9a-fA-F-]{36})"`)

func agyExtractSubagentID(body string) string {
	if m := agySubagentIDRe.FindStringSubmatch(body); m != nil {
		return m[1]
	}
	return ""
}

func agyCallSummary(tc agyToolCall) string {
	// .args // {} — null/absent args become an empty object.
	argsRaw := tc.Args
	if len(argsRaw) == 0 || isJSONNull(argsRaw) {
		argsRaw = json.RawMessage("{}")
	}
	var a map[string]json.RawMessage
	_ = json.Unmarshal(argsRaw, &a)

	pick := func(keys ...string) string {
		if raw, ok := firstRaw(a, keys...); ok {
			return unqRaw(raw)
		}
		return ""
	}

	var s string
	switch tc.Name {
	case "run_command":
		s = pick("Command", "CommandLine", "cmd")
	case "view_file", "view_code_item", "read_file":
		s = pick("AbsolutePath", "Path", "file_path")
	case "list_dir":
		s = pick("DirectoryPath", "Path")
	case "grep_search":
		s = pick("SearchPattern", "Query", "Pattern")
		if p := pick("SearchPath", "Path"); p != "" && s != "" {
			s += " in " + p
		}
	case "write_to_file", "write_file", "replace_file_content", "multi_replace_file_content", "edit_file":
		s = pick("TargetFile", "AbsolutePath", "Path")
	case "search_web", "read_url_content":
		s = pick("Url", "URL", "query", "Query")
	case "manage_task":
		s = pick("Action", "toolSummary")
		if id := pick("TaskId"); id != "" && s != "" {
			s += " " + id
		}
	case "schedule":
		s = pick("Prompt", "CronExpression", "toolSummary")
	case "send_message":
		s = pick("Recipient", "toolSummary")
	case "ask_permission":
		s = pick("Action", "Target", "Reason")
	case "define_subagent", "manage_subagents", "swarm", "run_workflow":
		s = pick("Name", "Action", "Description", "action", "name", "toolSummary")
	default:
		if raw, ok := firstRaw(a, "toolSummary", "toolAction"); ok {
			s = unqRaw(raw)
		} else {
			// $a | tostring → compact JSON of the args object (order preserved).
			s = unqString(jqToStringRaw(argsRaw))
		}
	}
	return strings.ReplaceAll(s, "\n", " ")
}

// rawAsString decodes a JSON value as a string, returning "" for anything that
// isn't a JSON string (matching jq's `.content // ""` for the shapes agy emits).
func rawAsString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}
