package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// trailview.go — the `g` modal: every trail this tail watches, laid out like
// the change page on entire.com, in a scrollable alt-screen panel. The status
// lines in the tail say what changed; this says where everything stands.
// Pure lines builder + thin tty driver, like the settings panel.
//
// Top to bottom, per project trail: the header (title, status, type,
// priority, assignees, the start of the description), then per change the
// change card (repo #n, author, branch → base), the agent tiles with their
// history squares, the merge box (headline + one row per gate), findings,
// sessions and activity. Where the data comes from is in trailstate.go and
// trailpage.go.

const (
	trailGoodANSI   = "\x1b[38;2;154;230;0m"
	trailWarnANSI   = "\x1b[38;2;255;185;0m"
	trailBadANSI    = "\x1b[38;2;251;44;54m"
	trailMergedANSI = "\x1b[38;2;192;132;252m"
	trailDeployANSI = "\x1b[38;2;80;200;220m"

	// History squares: entire.com fills a good reading lime and anything
	// else amber, with a dark glyph on top.
	trailCellGood = "\x1b[48;2;110;200;0m\x1b[38;2;16;40;0m"
	trailCellWarn = "\x1b[48;2;255;145;0m\x1b[38;2;64;24;0m"
	trailCellIdle = "\x1b[48;2;70;70;80m\x1b[38;2;200;200;210m"

	trailClaudeANSI = "\x1b[38;2;255;120;40m"
	trailBlueANSI   = "\x1b[38;2;96;165;250m"
)

// trailHistoryCells is how many squares an agent tile shows, as on the page.
const trailHistoryCells = 6

func trailSevANSI(s trailSev, theme Theme) string {
	switch s {
	case trailSevGood:
		return trailGoodANSI
	case trailSevWarn:
		return trailWarnANSI
	case trailSevBad:
		return trailBadANSI
	case trailSevMerged:
		return trailMergedANSI
	case trailSevDeploy:
		return trailDeployANSI
	}
	return theme.DimANSI
}

func trailGateGlyph(g trailGate) (string, trailSev) {
	switch g.Outcome {
	case "passed":
		return "✔", trailSevGood
	case "failed":
		return "✗", trailSevBad
	}
	return "…", trailSevWarn
}

// trailHistory is the agent tile's row of squares, oldest left, padded on the
// left with empty ones so the latest is always in the last column. A run in
// flight takes the last square.
func trailHistory(a trailAgent, theme Theme) string {
	type cell struct {
		mark string
		sev  trailSev
		idle bool
	}
	var cells []cell
	for i, s := range a.History {
		m := ""
		if i < len(a.Marks) {
			m = a.Marks[i]
		}
		cells = append(cells, cell{mark: m, sev: s})
	}
	switch a.RunStatus {
	case "queued", "pending", "running", "in_progress":
		cells = append(cells, cell{mark: "…", idle: true})
	}
	if len(cells) > trailHistoryCells {
		cells = cells[len(cells)-trailHistoryCells:]
	}
	var b strings.Builder
	for range trailHistoryCells - len(cells) {
		b.WriteString(theme.DimANSI + " ┄┄ " + reset)
	}
	for _, c := range cells {
		bg := trailCellWarn
		switch {
		case c.idle:
			bg = trailCellIdle
		case c.sev == trailSevGood:
			bg = trailCellGood
		}
		m := c.mark
		if m == "" {
			m = "·"
		}
		// Every square is 3 columns plus a 1-column gap, whatever is in it.
		m = padVisible(m, 2)
		b.WriteString(bg + " " + m + reset + " ")
	}
	return strings.TrimRight(b.String(), " ")
}

var trailSeverityOrder = []string{"high", "medium", "low", ""}

func trailSeverityTitle(s string) string {
	if s == "" {
		return "Unspecified"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func trailTitleCase(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// trailAgo is the page's relative time: just now, 5m ago, 3h ago, 2d ago.
func trailAgo(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case t.IsZero():
		return ""
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + "m ago"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d.Hours())) + "h ago"
	}
	return strconv.Itoa(int(d.Hours()/24)) + "d ago"
}

// trailDayLabel groups activity the way the page does, in local time.
func trailDayLabel(now, t time.Time) string {
	y1, m1, d1 := now.Local().Date()
	y2, m2, d2 := t.Local().Date()
	today := time.Date(y1, m1, d1, 0, 0, 0, 0, time.Local)
	day := time.Date(y2, m2, d2, 0, 0, 0, 0, time.Local)
	switch today.Sub(day) {
	case 0:
		return "Today"
	case 24 * time.Hour:
		return "Yesterday"
	}
	return t.Local().Format("Monday 2 January")
}

// trailMergeHeadline is the merge box's title and the sentence under it.
// The title is trailMergeSummary's (the status lines use the same words),
// except that a conflict outranks the gates, as on the page.
func trailMergeHeadline(s changeState) (string, string, trailSev) {
	if s.Status != "merged" && s.Status != "closed" && !s.Mergeable && (s.Conflict == "conflicting" || s.Conflict == "dirty") {
		return "Merge conflicts", "Resolve the conflicts with the base branch.", trailSevBad
	}
	title, sev := trailMergeSummary(s)
	sub := map[string]string{
		"Ready":            "All required gates are satisfied.",
		"Needs review":     "Waiting on an approval.",
		"Waiting on gates": "Required gates are still running.",
		"Merge blocked":    "A required gate is failing.",
		"Merged":           "This change has been merged.",
		"Closed":           "This change is closed.",
	}[title]
	return title, sub, sev
}

// trailGateRow is one row of the merge box.
type trailGateRow struct {
	Glyph  string
	Sev    trailSev
	Label  string
	Detail string
}

// trailGateRows orders the gates the way the page does (Branch, Approvals,
// Findings, Checks, Checks on <base>, then anything else) and words them.
// The Branch row is shown even when its gate is off: being behind is worth
// knowing whether or not it blocks.
func trailGateRows(s changeState) []trailGateRow {
	rank := func(g trailGate) int {
		switch {
		case g.Key == "up_to_date":
			return 0
		case g.Key == "approvals":
			return 1
		case g.Key == "findings":
			return 2
		case g.Key == "base_checks":
			return 4
		case g.Type == "checks" || g.Type == "plugin" || g.Key == "checks":
			return 3
		}
		return 5
	}
	gates := append([]trailGate(nil), s.Gates...)
	sort.SliceStable(gates, func(i, j int) bool { return rank(gates[i]) < rank(gates[j]) })

	var rows []trailGateRow
	if _, ok := s.Gate("up_to_date"); !ok && s.Status != "merged" && s.Status != "closed" {
		r := trailGateRow{Glyph: "✔", Sev: trailSevGood, Label: "Branch", Detail: "Up to date with the base branch"}
		if s.BehindBy > 0 {
			r = trailGateRow{Glyph: "⊖", Sev: trailSevNeutral, Label: "Branch", Detail: trailBehind(s.BehindBy)}
		}
		rows = append(rows, r)
	}
	for _, g := range gates {
		glyph, sev := trailGateGlyph(g)
		r := trailGateRow{Glyph: glyph, Sev: sev, Detail: g.Detail}
		switch {
		case g.Key == "up_to_date":
			r.Label = "Branch"
			if s.BehindBy > 0 {
				r.Detail = trailBehind(s.BehindBy)
			} else if g.Outcome == "passed" {
				r.Detail = "Up to date with the base branch"
			}
		case g.Key == "approvals":
			r.Label = "Approvals"
			if g.Outcome == "passed" {
				r.Detail = "Approved"
			}
		case g.Key == "findings":
			r.Label = "Findings"
			if g.Outcome == "passed" {
				r.Detail = "None blocking"
			}
		case g.Key == "base_checks":
			r.Label = "Checks on " + strings.TrimSuffix(strings.SplitN(g.Detail, ":", 2)[0], " ")
			if !strings.Contains(g.Detail, ":") {
				r.Label = "Checks on base"
			}
			if i := strings.Index(r.Detail, ": "); i >= 0 {
				r.Detail = r.Detail[i+2:]
			}
		case rank(g) == 3:
			r.Label = "Checks"
		default:
			r.Label = trailTitleCase(g.Key)
		}
		// A gate that isn't passing says why, in the server's words.
		if g.Outcome != "passed" && g.Rationale != "" {
			r.Detail = g.Rationale
		}
		if !g.Blocking && g.Outcome != "passed" {
			r.Sev = trailSevNeutral
			if g.Outcome == "failed" {
				r.Glyph = "⊖"
			}
		}
		rows = append(rows, r)
	}
	return rows
}

func trailBehind(n int) string {
	if n == 1 {
		return "1 commit behind the base branch"
	}
	return strconv.Itoa(n) + " commits behind the base branch"
}

// trailStatusChip, trailTypeChip, trailPriorityChip and trailAssigneeChip are
// the header's row of chips, with the page's glyphs.
func trailStatusChip(status string, theme Theme) string {
	switch status {
	case "", "open", "building":
		return trailWarnANSI + "◉" + reset + " " + trailTitleCase(defaultStr(status, "open"))
	case "planning":
		return trailBlueANSI + "◌" + reset + " Planning"
	case "complete", "merged":
		return trailMergedANSI + "◉" + reset + " " + trailTitleCase(status)
	}
	return theme.DimANSI + "◉ " + trailTitleCase(status) + reset
}

func trailTypeChip(typ string, theme Theme) string {
	switch typ {
	case "":
		return ""
	case "bug":
		return trailBadANSI + "◢" + reset + " Bug"
	case "feature":
		return trailBlueANSI + "◆" + reset + " Feature"
	}
	return theme.DimANSI + "◇" + reset + " " + trailTitleCase(typ)
}

func trailPriorityChip(p string, theme Theme) string {
	switch p {
	case "urgent":
		return trailBadANSI + "‼" + reset + " Urgent"
	case "high":
		return trailWarnANSI + "▂▄▆" + reset + " High"
	case "medium":
		return trailWarnANSI + "▂▄" + theme.DimANSI + "▆" + reset + " Medium"
	case "low":
		return trailWarnANSI + "▂" + theme.DimANSI + "▄▆" + reset + " Low"
	}
	return theme.DimANSI + "┄┄ No priority" + reset
}

func trailAssigneeChip(n int, theme Theme) string {
	switch n {
	case 0:
		return theme.DimANSI + "◌ Unassigned" + reset
	case 1:
		return "◉ 1 assignee"
	}
	return "◉ " + strconv.Itoa(n) + " assignees"
}

func defaultStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// trailSplitRow puts right at the right edge of a w-column row, truncating
// left to make room.
func trailSplitRow(left, right string, w int) string {
	rw := visWidth(right)
	if rw == 0 {
		return truncVisible(left, w)
	}
	left = truncVisible(left, max(w-rw-2, 1))
	return left + strings.Repeat(" ", max(w-visWidth(left)-rw, 2)) + right
}

// trailModalRow is one selectable change in the panel: its key, its page, and
// the line its header is on.
type trailModalRow struct {
	Key, URL string
	Line     int
}

// trailModalWidth is the content width the modal will be drawn at: drawPanel
// opens at helpMinBox and only grows for a longer line, and this builder
// truncates to fit, so the box is exactly this wide.
func trailModalWidth(w int) int {
	return max(min(helpMinBox-helpBorders, w-2-helpBorders), 20)
}

// trailModalLines lays out every tracked change under its project trail, then
// fetch errors for things with no state, then the status-line history newest
// first. branch names what was checked when nothing is tracked; sel is the
// selected change's key, marked with ▸. extras returns a change's sessions and
// activity (false while they're still loading); nil leaves those sections out.
func trailModalLines(states []changeState, notes []trailNoteRec, errs map[string]string, branch string, theme Theme, w int, sel string, extras func(changeState) (trailExtras, bool), now time.Time) (L []string, rows []trailModalRow) {
	W := trailModalWidth(w)
	dim := func(s string) string { return theme.DimANSI + s + reset }
	bold := func(s string) string { return "\x1b[1m" + s + reset }
	col := func(s trailSev, text string) string { return trailSevANSI(s, theme) + text + reset }
	add := func(s string) { L = append(L, truncVisible(s, W)) }
	section := func(title, right string) {
		add("")
		L = append(L, trailSplitRow("  "+bold(title), dim(right), W))
	}

	sorted := append([]changeState(nil), states...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Ref.ProjectFlag() != b.Ref.ProjectFlag() {
			return a.Ref.ProjectFlag() < b.Ref.ProjectFlag()
		}
		if a.ProjectNumber != b.ProjectNumber {
			return a.ProjectNumber < b.ProjectNumber
		}
		return a.Ref.Key() < b.Ref.Key()
	})
	shown := map[string]bool{}
	lastProject := ""
	for _, s := range sorted {
		pk := s.Ref.ProjectFlag() + "#" + strconv.Itoa(s.ProjectNumber)
		if pk != lastProject {
			if lastProject != "" {
				add("")
				add(dim(strings.Repeat("─", W)))
			}
			// Header: the title with its number, a row of chips, then the
			// start of the description.
			L = append(L, trailSplitRow(bold(s.ProjectTitle)+"  "+dim("#"+strconv.Itoa(s.ProjectNumber)), dim(s.Ref.ProjectFlag()), W))
			chips := []string{trailStatusChip(s.ProjectStatus, theme)}
			if c := trailTypeChip(s.ProjectType, theme); c != "" {
				chips = append(chips, c)
			}
			chips = append(chips, trailPriorityChip(s.ProjectPriority, theme), trailAssigneeChip(s.ProjectAssignees, theme))
			add(strings.Join(chips, "    "))
			if s.ProjectBody != "" {
				add("")
				for _, l := range strings.Split(s.ProjectBody, "\n") {
					add(dim("│ ") + l)
				}
			}
			lastProject = pk
		}
		shown[s.Ref.Key()] = true

		// Change card.
		add("")
		mark := "  "
		if s.Ref.Key() == sel {
			mark = col(trailSevGood, "▸ ")
		}
		rows = append(rows, trailModalRow{Key: s.Ref.Key(), URL: s.URL, Line: len(L)})
		who := s.Author
		if ago := trailAgo(now, s.ActivityAt); ago != "" {
			who = strings.TrimPrefix(who+" · "+ago, " · ")
		}
		L = append(L, trailSplitRow(mark+bold(s.Ref.Repo)+" "+dim("#"+strconv.Itoa(s.Ref.Number)), dim(who), W))
		head := "  " + s.Branch
		if s.Base != "" {
			head += dim(" → ") + s.Base
		}
		add(head)
		if e := errs[s.Ref.Key()]; e != "" {
			add("  " + col(trailSevBad, "! "+lastLine(e)))
		}

		// Agent tiles: name, verdict, history squares.
		if len(s.Agents) > 0 {
			add("")
			nameW := 0
			for _, a := range s.Agents {
				nameW = max(nameW, visWidth(a.Name))
			}
			nameW = min(nameW, 20)
			for _, a := range s.Agents {
				v := a.Verdict
				if v == "" {
					v = "–"
				}
				vsev := a.Sev
				if vsev == trailSevBad {
					vsev = trailSevWarn // the page shows anything not good in amber
				}
				status := ""
				switch a.RunStatus {
				case "failed":
					status = "  " + col(trailSevBad, "run failed")
				}
				add("  " + padVisible(a.Name, nameW) + "  " + col(vsev, padVisible(v, 4)) + "  " + trailHistory(a, theme) + status)
			}
		}

		// Merge box.
		title, sub, msev := trailMergeHeadline(s)
		add("")
		boxW := W - 2
		add("  " + dim("╭"+strings.Repeat("─", boxW-2)+"╮"))
		boxLine := func(s string) {
			add("  " + dim("│") + " " + padVisible(s, boxW-4) + " " + dim("│"))
		}
		boxLine(col(msev, bold(title)) + "  " + dim(sub))
		if gr := trailGateRows(s); len(gr) > 0 {
			add("  " + dim("├"+strings.Repeat("─", boxW-2)+"┤"))
			labelW := 0
			for _, r := range gr {
				labelW = max(labelW, visWidth(r.Label))
			}
			for _, r := range gr {
				boxLine(col(r.Sev, r.Glyph) + " " + padVisible(r.Label, labelW) + "  " + dim(r.Detail))
			}
		}
		add("  " + dim("╰"+strings.Repeat("─", boxW-2)+"╯"))

		// Findings, grouped by severity.
		section("Findings", "")
		if len(s.Findings) == 0 {
			add("    " + dim("No open findings"))
		}
		for _, sevName := range trailSeverityOrder {
			var group []trailFinding
			for _, f := range s.Findings {
				if f.Severity == sevName || (sevName == "" && !inList(f.Severity, trailSeverityOrder[:3])) {
					group = append(group, f)
				}
			}
			if len(group) == 0 {
				continue
			}
			gsev := map[string]trailSev{"high": trailSevBad, "medium": trailSevWarn, "low": trailSevGood}[sevName]
			add("    " + col(gsev, trailSeverityTitle(sevName)) + dim(" · "+strconv.Itoa(len(group))))
			for _, f := range group {
				where := f.File
				if f.Line > 0 {
					where += ":" + strconv.Itoa(f.Line)
				}
				meta := f.Author
				if where != "" {
					meta += " · " + where
				}
				add("      " + dim(meta))
				add("      " + f.Body)
			}
		}

		if extras == nil {
			continue
		}
		ex, ok := extras(s)
		tokens := ""
		if t := ex.Tokens(); t > 0 {
			tokens = formatTokens(t) + " tokens"
		}

		// Sessions.
		section("Sessions", tokens)
		switch {
		case !ok:
			add("    " + dim("loading…"))
		case len(ex.Sessions) == 0:
			add("    " + dim("No sessions"))
		}
		for _, ss := range ex.Sessions {
			agent := ss.Agent
			if strings.HasPrefix(agent, "Claude") {
				agent = trailClaudeANSI + agent + reset
			}
			meta := []string{agent}
			if ss.Model != "" {
				meta = append(meta, dim(ss.Model))
			}
			if ss.Steps > 0 {
				meta = append(meta, dim(strconv.Itoa(ss.Steps)+" steps"))
			}
			if ss.Review {
				meta = append(meta, dim("review"))
			}
			L = append(L, trailSplitRow("    "+ss.Title, strings.Join(meta, dim(" · ")), W))
		}

		// Activity, newest first, grouped by day.
		section("Activity", "")
		switch {
		case !ok:
			add("    " + dim("loading…"))
		case len(ex.Activity) == 0:
			add("    " + dim("No activity"))
		}
		day := ""
		for _, a := range ex.Activity {
			if d := trailDayLabel(now, a.At); d != day {
				add("    " + dim(d))
				day = d
			}
			// The text gives way first, so a long commit title still
			// leaves room for who did it and the diff.
			rest := ""
			if a.By != "" {
				rest += dim("  by " + a.By)
			}
			if a.Extra != "" {
				rest += "  " + trailColorDiff(a.Extra, theme)
			}
			text := truncVisible(a.Text, max(W-6-visWidth(rest)-7, 16))
			if visWidth(text) < visWidth(a.Text) {
				text = truncVisible(text, max(visWidth(text)-1, 1)) + "…"
			}
			if a.Sev != trailSevNeutral {
				text = col(a.Sev, text)
			}
			left := "      " + text + rest
			L = append(L, trailSplitRow(left, dim(a.At.Local().Format("15:04")), W))
		}
		if ex.Err != "" {
			add("    " + col(trailSevBad, "! "+ex.Err))
		}
	}

	var orphan []string
	for k, e := range errs {
		if !shown[k] {
			orphan = append(orphan, k+": "+lastLine(e))
		}
	}
	sort.Strings(orphan)
	if len(sorted) == 0 {
		add(bold("No trail for this session"))
		if branch != "" {
			add(dim("branch " + branch + " checked, and no trail named in the last 24h"))
		}
	}
	if len(orphan) > 0 {
		add("")
		add(dim("couldn't read"))
		for _, o := range orphan {
			add("  " + col(trailSevBad, "! "+o))
		}
	}
	if len(notes) > 0 {
		add("")
		add(dim(strings.Repeat("─", W)))
		add(dim("status lines, newest first"))
		for i := len(notes) - 1; i >= 0; i-- {
			n := notes[i]
			add("  " + col(n.Sev, trailEscapes.ReplaceAllString(n.Text, "")))
		}
	}
	return L, rows
}

// trailColorDiff colours a commit's "+a / -d · sha": additions green,
// deletions red, the rest dim. Anything else is just dim.
func trailColorDiff(s string, theme Theme) string {
	add, rest, ok := strings.Cut(s, " / ")
	if !ok || !strings.HasPrefix(add, "+") {
		return theme.DimANSI + s + reset
	}
	del, tail, _ := strings.Cut(rest, " · ")
	out := trailGoodANSI + add + reset + theme.DimANSI + " / " + reset + trailBadANSI + del + reset
	if tail != "" {
		out += theme.DimANSI + " · " + tail + reset
	}
	return out
}

func inList(s string, list []string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

type trailModalState struct{ Sel, Top int }

type trailModalAction int

const (
	trailModalNone trailModalAction = iota
	trailModalClose
	trailModalRefresh
	trailModalRemove // x: stop watching the selected change
	trailModalOpen   // ⏎: open the selected change's page
)

// updateTrailModal is the panel's reducer. ↑↓ move between changes and keep
// the selected one in view; past the first or last change they scroll, so the
// findings under the last one are still reachable.
func updateTrailModal(st trailModalState, rows []trailModalRow, nLines, body int, k treeKey, r rune) (trailModalState, trailModalAction) {
	clampTop := func(top int) int { return min(max(top, 0), max(nLines-body, 0)) }
	st.Sel = min(max(st.Sel, 0), max(len(rows)-1, 0))
	switch {
	case k == kEsc || k == kCtrlC || (k == kRune && (r == 'q' || r == 'Q' || r == 'g')):
		return st, trailModalClose
	case k == kDown && st.Sel < len(rows)-1:
		st.Sel++
		st.Top = scrollTo(st.Top, rows[st.Sel].Line, body, nLines)
	case k == kDown:
		st.Top = clampTop(st.Top + 1)
	case k == kUp && st.Sel > 0:
		st.Sel--
		st.Top = scrollTo(st.Top, rows[st.Sel].Line, body, nLines)
	case k == kUp:
		st.Top = clampTop(st.Top - 1)
	case k == kPageUp:
		st.Top = clampTop(st.Top - body)
	case k == kPageDown:
		st.Top = clampTop(st.Top + body)
	case k == kHome:
		st.Top = 0
	case k == kEnd:
		st.Top = clampTop(nLines)
	case k == kRune && (r == 'r' || r == 'R'):
		return st, trailModalRefresh
	case len(rows) == 0:
	case k == kRune && (r == 'x' || r == 'X'):
		return st, trailModalRemove
	case k == kEnter:
		return st, trailModalOpen
	}
	return st, trailModalNone
}

// trailOpenURL opens a page in the browser. A package var so tests never do.
var trailOpenURL = func(url string) error { return exec.Command("open", url).Start() }

// trailExtrasFetch reads a change's sessions and activity for the modal. A
// package var so tests never run `entire`.
var trailExtrasFetch = func(s changeState) trailExtras {
	return fetchTrailExtras(context.Background(), trailExecRun, s, time.Now())
}

// runTrailModal draws the panel until q/Esc. It opens on the list
// (traillist.go); ⏎ shows one trail's full card and Esc goes back to the list.
// load is called every frame (the read is timed, so new state shows up while
// it is open); refresh is `r`; remove ignores a trail for this session and
// restore tracks an ignored one again. Sessions and activity load in the
// background and appear when they land.
func runTrailModal(tty *os.File, theme Theme, load func() ([]changeState, []trailNoteRec, map[string]string, string), refresh func(), remove, restore func(key string), ignored func() map[string]bool) {
	if tty == nil {
		return
	}
	saved, ok := setRawTimed(tty)
	if !ok {
		return
	}
	defer restoreCbreak(tty, saved)
	if _, err := io.WriteString(tty, "\x1b[?1049h\x1b[?25l"); err != nil {
		return
	}
	defer io.WriteString(tty, "\x1b[?25h\x1b[?1049l")

	extras := newTrailExtrasCache(trailExtrasFetch, time.Now)
	list := trailListState{}
	card := trailModalState{}
	selKey := ""
	buf := make([]byte, 16)
	for {
		states, _, errs, branch := load()
		ign := trailIgnoredSorted(ignored(), states)
		w, h := termSize(tty)
		now := time.Now()

		// The card for a trail that has since gone (merged, ignored from the
		// CLI) falls back to the list.
		var one []changeState
		for _, s := range states {
			if s.Ref.Key() == list.Detail {
				one = append(one, s)
			}
		}
		if len(one) == 0 {
			list.Detail = ""
		}

		var lines []string
		var rows []trailListRow
		var cardRows []trailModalRow
		hint := ""
		if list.Detail == "" {
			_, rows = trailListLines(states, ign, errs, branch, theme, w, -1)
			// Keep the selection on the same trail when others come and go.
			for i, row := range rows {
				if row.Key == selKey {
					list.Sel = i
				}
			}
			list.Sel = min(max(list.Sel, 0), max(len(rows)-1, 0))
			if len(rows) > 0 {
				selKey = rows[list.Sel].Key
			}
			lines, rows = trailListLines(states, ign, errs, branch, theme, w, list.Sel)
			hint = trailListHint(rows, list.Sel)
		} else {
			lines, cardRows = trailModalLines(one, nil, errs, branch, theme, w, list.Detail, extras.Get, now)
			hint = " ↑↓ scroll · ⏎ open · x ignore · esc back · r refresh "
		}
		body := helpBodyRows(len(lines), h)
		top := &list.Top
		if list.Detail != "" {
			top = &card.Top
		}
		*top = min(max(*top, 0), max(len(lines)-body, 0))
		io.WriteString(tty, drawPanel(lines, *top, w, h, theme, hint))

		// A raw timed read reports a quiet interval as (0, io.EOF): a redraw
		// tick, not the end of input (focus.go's gotcha).
		n, err := tty.Read(buf)
		if err != nil && err != io.EOF {
			return
		}
		if n == 0 {
			continue
		}
		k, r := decodeKey(buf[:n])

		if list.Detail != "" {
			key := list.Detail
			switch {
			case k == kRune && r == 'g':
				return
			case k == kEsc || k == kLeft || k == kBackspace || (k == kRune && (r == 'q' || r == 'Q')):
				list.Detail = ""
				continue
			case k == kCtrlC:
				return
			}
			var act trailModalAction
			card, act = updateTrailModal(card, cardRows, len(lines), body, k, r)
			switch act {
			case trailModalRefresh:
				refresh()
				extras.Expire()
			case trailModalRemove:
				remove(key)
				list.Detail = ""
			case trailModalOpen:
				if len(one) > 0 && one[0].URL != "" {
					_ = trailOpenURL(one[0].URL)
				}
			}
			continue
		}

		var act trailListAction
		list, act = updateTrailList(list, rows, len(lines), body, k, r)
		if len(rows) > 0 {
			selKey = rows[list.Sel].Key
		}
		switch act {
		case trailListClose:
			return
		case trailListRefresh:
			refresh()
			extras.Expire()
		case trailListIgnore:
			remove(selKey)
		case trailListRestore:
			restore(selKey)
		case trailListOpen:
			if u := rows[list.Sel].URL; u != "" {
				_ = trailOpenURL(u)
			}
		case trailListDetail:
			card = trailModalState{}
		}
	}
}
