package main

import (
	"strings"
	"testing"
)

// identityRender echoes the markdown unchanged, so tests exercise the layout
// state machine without glamour's color-dependent output.
func identityRender(s string) (string, error) { return s, nil }

func TestTableURLsRemainVisible(t *testing.T) {
	th, err := loadTheme("tokyo-night", "")
	if err != nil {
		t.Fatal(err)
	}
	local := "file:///Users/example/screenshots/dots-mode.png"
	remote := "https://example.com/results/full-mode.png?run=42"
	for _, width := range []int{0, 60} {
		render, err := newGlamour(th.StyleJSON, width)
		if err != nil {
			t.Fatal(err)
		}
		out, err := render("| Screenshot | Report |\n|---|---|\n| ![Dots](" + local + ") | [Full report](" + remote + ") |\n")
		if err != nil {
			t.Fatal(err)
		}
		plain := stripANSI(out)
		for _, ref := range []string{"Dots[1]", "Full report[1]", "[1]: Image: Dots →", "[1]: Full report"} {
			if !strings.Contains(plain, ref) {
				t.Errorf("width %d: missing table reference %q:\n%s", width, ref, plain)
			}
		}
		for _, url := range []string{local, remote} {
			if strings.Count(plain, url) != 1 {
				t.Errorf("width %d: full URL %q missing or duplicated:\n%s", width, url, plain)
			}
			for _, line := range strings.Split(plain, "\n") {
				if strings.Contains(line, url) && strings.Contains(line, "│") {
					t.Errorf("URL belongs below the table, not in a cell: %s", line)
				}
			}
		}
	}
}

func TestTableReferencesKeepDestinationsAndNumbering(t *testing.T) {
	th, err := loadTheme("tokyo-night", "")
	if err != nil {
		t.Fatal(err)
	}
	render, err := newGlamour(th.StyleJSON, 0)
	if err != nil {
		t.Fatal(err)
	}
	// A repeated reference shares a number, distinct destinations don't, and
	// numbering restarts at the next table. Fenced examples stay literal.
	source := "| Shots |\n|---|\n| ![Same][one] ![Same][one] ![Same][two] |\n\n" +
		"[one]: https://example.com/one.png\n[two]: https://example.com/two.png\n\n" +
		"| Next |\n|---|\n| [Report](https://example.com/report?a=1&b=2) |\n\n" +
		"```markdown\n| Example |\n|---|\n| ![Literal](https://example.com/literal.png) |\n```\n"
	out, err := render(source)
	if err != nil {
		t.Fatal(err)
	}
	plain := stripANSI(out)
	for expected, count := range map[string]int{
		"Same[1]": 2, "Same[2]": 1, "Report[1]": 1,
		"[1]: Image: Same → https://example.com/one.png": 1,
		"[2]: Image: Same → https://example.com/two.png": 1,
		"[1]: Report https://example.com/report?a=1&b=2": 1,
		"![Literal](https://example.com/literal.png)":    1,
	} {
		if strings.Count(plain, expected) != count {
			t.Errorf("want %d occurrences of %q:\n%s", count, expected, plain)
		}
	}
}

func testTheme() Theme {
	return Theme{Name: "t", UserANSI: "U:", ClaudeANSI: "C:", DimANSI: "D:"}
}

func renderRecords(toolStyle string, collapse int, live bool, recs ...Record) string {
	var b strings.Builder
	r := newRendererWith(&b, testTheme(), toolStyle, collapse, identityRender)
	r.live = live
	for _, rec := range recs {
		r.emit(rec)
	}
	r.endLine() // settle the deferred trailing newline (as backfill/quit do)
	return b.String()
}

// After a live marker shows a question card (and rings the bell), a later full
// re-render (r / T keys → reset() then replay with live=true) must redraw the
// card but NOT re-ring the bell for a prompt that was already alerted/answered.
func TestReloadAfterMarkerDoesNotRebell(t *testing.T) {
	var buf strings.Builder
	r := newRendererWith(&buf, testTheme(), "dots", 5, identityRender)
	r.live = true
	qs := []QuestionItem{{Header: "Drink", Question: "Tea or coffee?", Options: []string{"Tea", "Coffee"}}}

	r.pendingQuestion(qs)                                        // marker: bell + card
	r.emit(Record{Kind: KindQuestion, QID: "q1", Questions: qs}) // JSONL: suppressed, records the QID
	r.reset()                                                    // simulate a reload (clears pendingShown, keeps seenQuestions)
	buf.Reset()
	r.emit(Record{Kind: KindQuestion, QID: "q1", Questions: qs}) // reload replay
	r.endLine()

	out := buf.String()
	if !strings.Contains(stripANSI(out), "WAITING FOR YOUR ANSWER") {
		t.Fatalf("reload should re-render the card, got:\n%s", out)
	}
	if strings.Contains(out, "\a") {
		t.Fatal("reload must NOT re-ring the bell for an already-alerted question")
	}
}

func TestAgentSpawnMarker(t *testing.T) {
	// Rendered in every tool style (it's orchestration, not a routine call).
	for _, style := range []string{"dots", "full", "hidden"} {
		out := renderRecords(style, 0, false,
			Record{Kind: KindAgentSpawn, Ts: "T1", AgentDesc: "Map the model", AgentType: "general-purpose"},
		)
		if !strings.Contains(out, "▸ agent:") || !strings.Contains(out, "Map the model") ||
			!strings.Contains(out, "(general-purpose)") {
			t.Errorf("style %s: marker missing in %q", style, out)
		}
	}
}

func TestQuestionCardLayout(t *testing.T) {
	longOpt := "Design for both, build CLI-shaped now — spec the endpoint shape (repoId, cursor) and ship exactly what the watch needs today, nothing wider"
	rec := Record{Kind: KindQuestion, Ts: "T1", QID: "q1", Questions: []QuestionItem{
		{Header: "Scope", Question: "Which approach?", Options: []string{longOpt, "Careful"}},
	}}
	out := renderRecords("dots", 0, false, rec)
	plain := stripANSI(out)
	// Title, head, and options render in full.
	for _, want := range []string{"⁉ WAITING FOR YOUR ANSWER", "Scope: Which approach?", "1. " + longOpt, "2. Careful"} {
		if !strings.Contains(plain, want) {
			t.Errorf("question block missing %q in:\n%s", want, plain)
		}
	}
	// No box drawing and no truncation ellipsis — plain, full-width text.
	for _, banned := range []string{"│", "╭", "╮", "╰", "╯", "…"} {
		if strings.Contains(plain, banned) {
			t.Errorf("question block should not contain %q:\n%s", banned, plain)
		}
	}
}

func TestPendingQuestionRingsBellAndShowsCard(t *testing.T) {
	var b strings.Builder
	r := newRendererWith(&b, testTheme(), "dots", 0, identityRender)
	r.live = true

	qs := []QuestionItem{{Header: "Drink", Question: "Tea or coffee?", Options: []string{"Tea", "Coffee"}}}
	r.pendingQuestion(qs)
	r.endLine()

	out := b.String()
	if !strings.Contains(out, "\a") {
		t.Fatal("pendingQuestion must ring the bell")
	}
	plain := stripANSI(out)
	for _, want := range []string{"⁉ WAITING FOR YOUR ANSWER", "Drink: Tea or coffee?", "1. Tea", "2. Coffee"} {
		if !strings.Contains(plain, want) {
			t.Errorf("pending question card missing %q in:\n%s", want, plain)
		}
	}
}

func TestPendingQuestionSuppressesLaterJSONLCard(t *testing.T) {
	var b strings.Builder
	r := newRendererWith(&b, testTheme(), "dots", 0, identityRender)
	r.live = true

	qs := []QuestionItem{{Header: "Drink", Question: "Tea or coffee?", Options: []string{"Tea", "Coffee"}}}

	// Marker fires first (pre-answer).
	r.pendingQuestion(qs)
	afterMarker := b.String()
	if !strings.Contains(afterMarker, "Tea or coffee?") {
		t.Fatal("marker must render the card")
	}
	if !strings.Contains(afterMarker, "\a") {
		t.Fatal("marker must ring the bell")
	}

	// The eventual JSONL record for the SAME question must NOT render a 2nd card.
	b.Reset()
	r.emit(Record{Kind: KindQuestion, QID: "toolu_x", Questions: qs})
	if strings.Contains(b.String(), "Tea or coffee?") {
		t.Fatal("JSONL card must be suppressed after the marker showed it")
	}
}

func TestPendingQuestionCardEqualsJSONLCard(t *testing.T) {
	qs := []QuestionItem{{Header: "Drink", Question: "Tea or coffee?", Options: []string{"Tea", "Coffee"}}}

	var b strings.Builder
	r := newRendererWith(&b, testTheme(), "dots", 0, identityRender)
	r.live = true
	r.pendingQuestion(qs)

	if !strings.Contains(b.String(), questionCard(qs)) {
		t.Fatal("pendingQuestion must emit the exact same card string as questionCard")
	}
}

func TestQuestionKeyMatchesMarkerAndJSONL(t *testing.T) {
	qs := []QuestionItem{{Header: "H", Question: "Q", Options: []string{"A — d"}}}
	m, ok := parsePendingMarker([]byte(`{"kind":"question","payload":{"questions":[{"question":"Q","header":"H","options":[{"label":"A","description":"d"}]}]}}`))
	if !ok {
		t.Fatal("expected marker to parse")
	}
	if contentKey(m) != "question:"+questionsContentKey(qs) {
		t.Fatal("marker key must equal the JSONL questions key")
	}
}

func TestPendingPermissionRendersWaitingLine(t *testing.T) {
	var b strings.Builder
	r := newRendererWith(&b, testTheme(), "dots", 0, identityRender)
	r.live = true

	r.pendingPermission("Bash(git push)")
	r.endLine()

	out := b.String()
	if !strings.Contains(out, "\a") {
		t.Fatal("pendingPermission must ring the bell")
	}
	if !strings.Contains(out, "⏳ waiting: Bash(git push)") {
		t.Errorf("missing waiting line in:\n%s", out)
	}
}

func TestQuestionBellFiresOncePerID(t *testing.T) {
	var b strings.Builder
	r := newRendererWith(&b, testTheme(), "dots", 0, identityRender)
	r.live = true
	q := Record{Kind: KindQuestion, QID: "q1", Questions: []QuestionItem{{Question: "?"}}}
	r.emit(q)
	r.emit(q) // same id re-rendered (e.g. a reload) → must not ring again
	r.emit(Record{Kind: KindQuestion, QID: "q2", Questions: []QuestionItem{{Question: "?"}}})
	if n := strings.Count(b.String(), "\a"); n != 2 {
		t.Errorf("bell count = %d, want 2 (one per distinct question id)", n)
	}
	// Backfill (not live) never rings.
	var b2 strings.Builder
	r2 := newRendererWith(&b2, testTheme(), "dots", 0, identityRender)
	r2.emit(q)
	if strings.Contains(b2.String(), "\a") {
		t.Error("backfill should not ring the bell")
	}
}

func TestHeaderDifferentKinds(t *testing.T) {
	out := renderRecords("dots", 0, false,
		Record{Kind: KindUser, Ts: "T1", Body: "hi"},
		Record{Kind: KindAssistant, Ts: "T2", Body: "yo"},
	)
	want := "U:" + userHdrBody + reset + " D:T1" + reset + "\n" +
		"hi\n" +
		"C:" + claudeHdrBody + reset + " D:T2" + reset + "\n" +
		"yo\n"
	if out != want {
		t.Errorf("got:\n%q\nwant:\n%q", out, want)
	}
}

func TestHeaderSameKindCollapses(t *testing.T) {
	out := renderRecords("dots", 0, false,
		Record{Kind: KindAssistant, Ts: "T1", Body: "a"},
		Record{Kind: KindAssistant, Ts: "T2", Body: "b"},
	)
	want := "C:" + claudeHdrBody + reset + " D:T1" + reset + "\n" +
		"a\n" +
		"D:  ⋯ T2" + reset + "\n" + // continuation marker, not a fresh box
		"b\n"
	if out != want {
		t.Errorf("got:\n%q\nwant:\n%q", out, want)
	}
}

func TestDotStreakThenHeaderBreaksWithNewline(t *testing.T) {
	out := renderRecords("dots", 0, false,
		Record{Kind: KindToolUse, Name: "Read"},
		Record{Kind: KindToolUse, Name: "Bash"},
		Record{Kind: KindUser, Ts: "T1", Body: "x"},
	)
	want := "D:[" + reset + // dim open bracket
		dotColor("Read") + "." + reset +
		dotColor("Bash") + "." + reset +
		"D:]" + reset + // dim close bracket
		"\n" + // newline breaks the streak before the header
		"U:" + userHdrBody + reset + " D:T1" + reset + "\n" +
		"x\n"
	if out != want {
		t.Errorf("got:\n%q\nwant:\n%q", out, want)
	}
}

func TestDotsRideAgentTurn(t *testing.T) {
	// In dots mode the tool dots ride the end of the agent's text line (one space
	// join), so short tool streaks don't cost a whole extra line before the marker.
	out := renderRecords("dots", 0, false,
		Record{Kind: KindAssistant, Ts: "T1", Body: "reading files"},
		Record{Kind: KindToolUse, Name: "Read"},
		Record{Kind: KindToolUse, Name: "Read"},
		Record{Kind: KindAssistant, Ts: "T2", Body: "done"},
	)
	want := "C:" + claudeHdrBody + reset + " D:T1" + reset + "\n" +
		"reading files " + "D:[" + reset +
		dotColor("Read") + "." + reset + dotColor("Read") + "." + reset +
		"D:]" + reset + "\n" +
		"D:  ⋯ T2" + reset + "\n" +
		"done\n"
	if out != want {
		t.Errorf("got:\n%q\nwant:\n%q", out, want)
	}
}

func TestDotsAfterEmptyBodyStartFresh(t *testing.T) {
	// No body text to ride → the bracketed streak begins the line, no leading space.
	out := renderRecords("dots", 0, false,
		Record{Kind: KindAssistant, Ts: "T1", Body: ""},
		Record{Kind: KindToolUse, Name: "Read"},
	)
	want := "C:" + claudeHdrBody + reset + " D:T1" + reset + "\n" +
		"D:[" + reset + dotColor("Read") + "." + reset + "D:]" + reset + "\n"
	if out != want {
		t.Errorf("got:\n%q\nwant:\n%q", out, want)
	}
}

func TestDotsDoNotRideUserTurn(t *testing.T) {
	// A tool call after a user turn (e.g. a text-less assistant turn emits no body)
	// must start on its own line — never ride/corrupt the user's text.
	out := renderRecords("dots", 0, false,
		Record{Kind: KindUser, Ts: "T1", Body: "install it"},
		Record{Kind: KindToolUse, Name: "Bash"},
	)
	want := "U:" + userHdrBody + reset + " D:T1" + reset + "\n" +
		"install it\n" +
		"D:[" + reset + dotColor("Bash") + "." + reset + "D:]" + reset + "\n"
	if out != want {
		t.Errorf("got:\n%q\nwant:\n%q", out, want)
	}
}

func TestToolStyleNoneDropsTools(t *testing.T) {
	out := renderRecords("none", 0, false,
		Record{Kind: KindToolUse, Name: "Read", Summary: "f"},
		Record{Kind: KindToolResult, N: 1},
		Record{Kind: KindUser, Ts: "T1", Body: "x"},
	)
	want := "U:" + userHdrBody + reset + " D:T1" + reset + "\n" + "x\n"
	if out != want {
		t.Errorf("got:\n%q\nwant:\n%q", out, want)
	}
}

func TestFullToolUseLabel(t *testing.T) {
	// full mode renders "⏺ Label(arg)"; Edit → Update, path → basename.
	out := renderRecords("full", 0, false,
		Record{Kind: KindToolUse, Name: "Edit", Summary: "/a/b/main.go"},
		Record{Kind: KindToolUse, Name: "Bash", Summary: "go test ./..."},
	)
	if !strings.Contains(out, "⏺"+reset+" Update(main.go)\n") {
		t.Errorf("expected ⏺ Update(main.go), got:\n%q", out)
	}
	if !strings.Contains(out, "⏺"+reset+" Bash(go test ./...)\n") {
		t.Errorf("expected ⏺ Bash(go test ./...), got:\n%q", out)
	}
}

func TestFullToolResultDiff(t *testing.T) {
	res := &ToolResult{
		Summary: "Added 1 line, removed 1 line",
		Diff: []DiffLine{
			{' ', 12, ""},
			{'-', 13, `const version = "0.7.0"`},
			{'+', 13, `const version = "0.7.1"`},
		},
	}
	out := stripANSI(renderRecords("full", 0, false, Record{Kind: KindToolResult, N: 1, Result: res}))
	for _, want := range []string{"⎿  Added 1 line, removed 1 line", "  13 - const version = \"0.7.0\"", "  13 + const version = \"0.7.1\""} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestFullToolResultNilOmitted(t *testing.T) {
	// No rich detail (e.g. codex/agy) → no ⎿ line in full mode.
	out := renderRecords("full", 0, false, Record{Kind: KindToolResult, N: 1, Result: nil})
	if out != "" {
		t.Errorf("expected no output for nil result, got %q", out)
	}
}

func TestToolResultDroppedInDotsMode(t *testing.T) {
	// In dots mode tool_result is not shown (it would double-count tool_use).
	out := renderRecords("dots", 0, false, Record{Kind: KindToolResult, N: 1})
	if out != "" {
		t.Errorf("expected no output for tool_result in dots mode, got %q", out)
	}
}

func TestUserBodyCollapses(t *testing.T) {
	body := "l1\nl2\nl3\nl4\nl5"
	out := renderRecords("dots", 2, false, Record{Kind: KindUser, Ts: "T", Body: body})
	if !strings.Contains(out, "3 more lines — re-run with --no-collapse to expand") {
		t.Errorf("expected collapse marker, got:\n%q", out)
	}
	if strings.Contains(out, "l3") {
		t.Errorf("expected lines beyond 2 to be collapsed, got:\n%q", out)
	}
}

func TestAssistantBodyNotCollapsed(t *testing.T) {
	body := "l1\nl2\nl3\nl4\nl5"
	out := renderRecords("dots", 2, false, Record{Kind: KindAssistant, Ts: "T", Body: body})
	if !strings.Contains(out, "l5") {
		t.Errorf("assistant bodies must not collapse, got:\n%q", out)
	}
}

func TestLiveBellOnAssistantOnly(t *testing.T) {
	live := renderRecords("dots", 0, true, Record{Kind: KindAssistant, Ts: "T", Body: "x"})
	if !strings.HasPrefix(live, "\a") {
		t.Errorf("expected BEL prefix on live assistant turn, got %q", live)
	}
	backfill := renderRecords("dots", 0, false, Record{Kind: KindAssistant, Ts: "T", Body: "x"})
	if strings.Contains(backfill, "\a") {
		t.Errorf("backfill must not ring the bell, got %q", backfill)
	}
	user := renderRecords("dots", 0, true, Record{Kind: KindUser, Ts: "T", Body: "x"})
	if strings.Contains(user, "\a") {
		t.Errorf("user turns must not ring the bell, got %q", user)
	}
}

func TestBodyStripsLeadingTrailingBlankLines(t *testing.T) {
	out := renderRecords("dots", 0, false, Record{Kind: KindUser, Ts: "T", Body: "\n\nhi\n\n"})
	want := "U:" + userHdrBody + reset + " D:T" + reset + "\n" + "hi\n"
	if out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

func TestBodySqueezesConsecutiveBlankLines(t *testing.T) {
	// Runs of blank lines inside a body collapse to a single blank (matching
	// the bash backfill awk's held_blank behavior).
	out := renderRecords("dots", 0, false, Record{Kind: KindUser, Ts: "T", Body: "a\n\n\n\nb"})
	want := "U:" + userHdrBody + reset + " D:T" + reset + "\n" + "a\n\nb\n"
	if out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

func TestCycleTools(t *testing.T) {
	var b strings.Builder
	r := newRendererWith(&b, testTheme(), "dots", 5, identityRender) // start: dots

	// dots → hidden → full → dots (cycle order full → dots → hidden).
	if got := r.cycleTools(); got != "tool calls hidden" {
		t.Errorf("from dots, cycle status = %q, want hidden", got)
	}
	at := b.Len()
	r.emit(Record{Kind: KindToolUse, Name: "Read"})
	if b.Len() != at {
		t.Error("tool use should produce no output while hidden")
	}

	if got := r.cycleTools(); got != "tool calls full" {
		t.Errorf("from hidden, cycle status = %q, want full", got)
	}
	at = b.Len()
	r.emit(Record{Kind: KindToolUse, Name: "Bash", Summary: "ls"})
	if !strings.Contains(b.String()[at:], "⏺"+reset+" Bash(ls)") {
		t.Errorf("full mode should render ⏺ Bash(ls), got:\n%q", b.String()[at:])
	}

	if got := r.cycleTools(); got != "tool calls dots" {
		t.Errorf("from full, cycle status = %q, want dots", got)
	}
	at = b.Len()
	r.emit(Record{Kind: KindToolUse, Name: "Read"})
	if b.Len() == at {
		t.Error("dots mode should render a dot again")
	}
}

func TestCycleToolsFromHidden(t *testing.T) {
	var b strings.Builder
	r := newRendererWith(&b, testTheme(), "hidden", 0, identityRender) // alias for none
	if got := r.cycleTools(); got != "tool calls full" {
		t.Errorf("from hidden, first cycle should go to full; got %q", got)
	}
}

func TestToggleCollapse(t *testing.T) {
	var b strings.Builder
	r := newRendererWith(&b, testTheme(), "dots", 2, identityRender)
	long := "l1\nl2\nl3\nl4\nl5"

	r.emit(Record{Kind: KindUser, Ts: "T1", Body: long})
	if !strings.Contains(b.String(), "more lines") {
		t.Error("should collapse initially")
	}

	if got := r.toggleCollapse(); got != "collapse off (full user pastes)" {
		t.Errorf("toggleCollapse status = %q", got)
	}
	b.Reset()
	r.emit(Record{Kind: KindUser, Ts: "T2", Body: long})
	if strings.Contains(b.String(), "more lines") || !strings.Contains(b.String(), "l5") {
		t.Errorf("should show full body when collapse off, got:\n%q", b.String())
	}

	if got := r.toggleCollapse(); got != "collapse on (user pastes > 2 lines)" {
		t.Errorf("toggleCollapse status = %q", got)
	}
	b.Reset()
	r.emit(Record{Kind: KindUser, Ts: "T3", Body: long})
	if !strings.Contains(b.String(), "more lines") {
		t.Error("should collapse again after re-enabling")
	}
}

func TestToggleCollapseFromOffUsesDefault(t *testing.T) {
	var b strings.Builder
	r := newRendererWith(&b, testTheme(), "dots", 0, identityRender) // started --no-collapse
	if got := r.toggleCollapse(); got != "collapse on (user pastes > 5 lines)" {
		t.Errorf("starting off, toggle should enable at the default threshold; got %q", got)
	}
}

func TestThinkingRenderAndToggle(t *testing.T) {
	var b strings.Builder
	r := newRendererWith(&b, testTheme(), "dots", 0, identityRender)
	r.live = true

	// On by default: renders dimmed with leading ◦, squeezes blank runs, never rings bell or yanks.
	r.emit(Record{Kind: KindThinking, Ts: "T1", Body: "\nFirst paragraph.\n\n\nSecond paragraph.\n"})
	got := b.String()
	if strings.Contains(got, "\a") {
		t.Errorf("thinking must not ring the bell: %q", got)
	}
	if !strings.Contains(got, testTheme().DimANSI+"  ◦ First paragraph."+reset+"\n\n"+testTheme().DimANSI+"    Second paragraph."+reset+"\n") {
		t.Errorf("unexpected thinking output:\n%q", got)
	}
	if text, _ := r.yankText(1); text != "" {
		t.Errorf("thinking must not enter yank buffer, got %q", text)
	}

	// Toggle off with h: suppresses thinking and preserves dot streak across silent thoughts.
	if msg := r.toggleThinking(); msg != "thinking off" {
		t.Errorf("toggleThinking off = %q", msg)
	}
	b.Reset()
	r.emit(Record{Kind: KindToolUse, Name: "Read"})
	r.emit(Record{Kind: KindThinking, Ts: "T2", Body: "hidden thought"})
	r.emit(Record{Kind: KindToolUse, Name: "Bash"})
	r.endLine()
	plain := strings.ReplaceAll(stripANSI(b.String()), testTheme().DimANSI, "")
	if strings.Contains(plain, "hidden thought") || plain != "[..]\n" {
		t.Errorf("hidden thinking disrupted output: %q", plain)
	}

	// Toggle back on.
	if msg := r.toggleThinking(); msg != "thinking on" {
		t.Errorf("toggleThinking on = %q", msg)
	}
	b.Reset()
	r.emit(Record{Kind: KindThinking, Ts: "T3", Body: "visible again"})
	if !strings.Contains(stripANSI(b.String()), "  ◦ visible again\n") {
		t.Errorf("re-enabled thinking missing: %q", b.String())
	}

	// Wrapped thinking keeps every line within r.wrap and indents continuations.
	b.Reset()
	r.wrap = 24
	r.emit(Record{Kind: KindThinking, Ts: "T4", Body: "one two three four five six seven"})
	wrapped := strings.ReplaceAll(stripANSI(b.String()), testTheme().DimANSI, "")
	lines := strings.Split(strings.TrimSuffix(wrapped, "\n"), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "  ◦ ") || !strings.HasPrefix(lines[1], "    ") {
		t.Errorf("wrapped thinking lines = %q", lines)
	}
	for _, l := range lines {
		if visWidth(l) > 24 {
			t.Errorf("wrapped thinking exceeded 24 cols: %q (%d)", l, visWidth(l))
		}
	}
}

func TestStripTerminalNoise(t *testing.T) {
	cases := map[string]string{
		"a\x1b]11;rgb:0000/0000/0000\x07b": "ab",
		"a\x1b]10;?\x1b\\b":                "ab",
		"x\x1b[12;34Ry":                    "xy",
		"plain":                            "plain",
	}
	for in, want := range cases {
		if got := stripTerminalNoise(in); got != want {
			t.Errorf("stripTerminalNoise(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDotColor(t *testing.T) {
	cases := map[string]string{
		"Read":         "\x1b[38;2;125;185;235m",
		"Bash":         "\x1b[38;2;240;200;110m",
		"Grep":         "\x1b[38;2;220;140;230m",
		"Edit":         "\x1b[38;2;125;215;145m",
		"mcp__foo_bar": "\x1b[38;2;255;180;130m",
		"unknown_tool": "\x1b[38;2;200;200;200m",
	}
	for name, want := range cases {
		if got := dotColor(name); got != want {
			t.Errorf("dotColor(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("hello", 3); got != "hel" {
		t.Errorf("got %q", got)
	}
	if got := truncateRunes("héllo", 2); got != "hé" { // rune-aware, not byte
		t.Errorf("got %q", got)
	}
	if got := truncateRunes("hi", 10); got != "hi" {
		t.Errorf("got %q", got)
	}
}

func TestApplyTheme(t *testing.T) {
	t1, err := loadTheme("tokyo-night", "")
	if err != nil {
		t.Fatal(err)
	}
	t2, err := loadTheme("dracula", "")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	r, err := newRenderer(&b, t1, "dots", 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	if r.theme.Name != "tokyo-night" || !strings.HasPrefix(r.userHdr, t1.UserANSI) {
		t.Fatalf("initial theme not applied: name=%q userHdr=%q", r.theme.Name, r.userHdr)
	}

	if err := r.applyTheme(t2); err != nil {
		t.Fatalf("applyTheme: %v", err)
	}
	if r.theme.Name != "dracula" {
		t.Errorf("theme.Name = %q, want dracula", r.theme.Name)
	}
	if !strings.HasPrefix(r.userHdr, t2.UserANSI) || !strings.HasPrefix(r.claudeHdr, t2.ClaudeANSI) {
		t.Errorf("headers not recomputed for new theme: userHdr=%q claudeHdr=%q", r.userHdr, r.claudeHdr)
	}
	// The rebuilt render function still produces styled output.
	if _, err := r.render("**bold**"); err != nil {
		t.Errorf("render after applyTheme: %v", err)
	}

	// A rebuild failure leaves the current theme untouched.
	bad := Theme{Name: "bad", StyleJSON: []byte("{not valid json")}
	if err := r.applyTheme(bad); err == nil {
		t.Error("applyTheme with invalid style JSON should error")
	}
	if r.theme.Name != "dracula" {
		t.Errorf("failed applyTheme mutated theme: got %q, want dracula", r.theme.Name)
	}
}

// The done banner leads the closing message: header, then the bright-green
// marker, then the body.
func TestDoneBannerLeadsClosingMessage(t *testing.T) {
	out := renderRecords("dots", 0, false,
		Record{Kind: KindAssistant, Ts: "T1", Body: "shipped it", Done: true, MsgID: "m1"},
	)
	plain := stripANSI(out)
	if !strings.Contains(plain, doneMark) {
		t.Fatalf("banner missing in %q", plain)
	}
	if !strings.Contains(out, doneANSI+doneMark) {
		t.Errorf("banner must be bright green + bold, got %q", out)
	}
	iHdr := strings.Index(plain, "AGENT")
	iMark := strings.Index(plain, doneMark)
	iBody := strings.Index(plain, "shipped it")
	if !(iHdr < iMark && iMark < iBody) {
		t.Errorf("want header < banner < body, got %d/%d/%d in %q", iHdr, iMark, iBody, plain)
	}
}

func TestNoDoneBannerMidTurn(t *testing.T) {
	out := renderRecords("dots", 0, false,
		Record{Kind: KindAssistant, Ts: "T1", Body: "working on it", MsgID: "m1"},
	)
	if strings.Contains(stripANSI(out), doneMark) {
		t.Errorf("mid-turn message must not be marked done: %q", out)
	}
}

// One message spanning two text records prints one banner, not two.
func TestDoneBannerDedupedByMessageID(t *testing.T) {
	out := renderRecords("dots", 0, false,
		Record{Kind: KindAssistant, Ts: "T1", Body: "part one", Done: true, MsgID: "m1"},
		Record{Kind: KindAssistant, Ts: "T1", Body: "part two", Done: true, MsgID: "m1"},
	)
	if n := strings.Count(stripANSI(out), doneMark); n != 1 {
		t.Errorf("want 1 banner for one message, got %d in %q", n, out)
	}
}

func TestDoneBannerPerMessageNotDeduped(t *testing.T) {
	out := renderRecords("dots", 0, false,
		Record{Kind: KindAssistant, Ts: "T1", Body: "turn one", Done: true, MsgID: "m1"},
		Record{Kind: KindUser, Ts: "T2", Body: "next"},
		Record{Kind: KindAssistant, Ts: "T3", Body: "turn two", Done: true, MsgID: "m2"},
	)
	if n := strings.Count(stripANSI(out), doneMark); n != 2 {
		t.Errorf("want a banner per finished turn, got %d in %q", n, out)
	}
}
