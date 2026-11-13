package main

import (
	"sort"
	"strconv"
)

// traillist.go — the g panel's first screen: one line per tracked trail, so a
// session that named a dozen trails can be pruned in a few keys. ⏎ opens the
// full card (trailModalLines) for the selected one; x ignores it for this
// session (trailignore.go). Ignored trails are listed under the tracked ones,
// dim, and x on one tracks it again.

type trailListRow struct {
	Key, URL string
	Ignored  bool
	Line     int
}

type trailListState struct {
	Sel, Top int
	Detail   string // the key whose full card is open; "" is the list
}

type trailListAction int

const (
	trailListNone trailListAction = iota
	trailListClose
	trailListRefresh
	trailListIgnore  // x on a tracked trail
	trailListRestore // x or u on an ignored one
	trailListOpen    // o: the page in the browser
	trailListDetail  // ⏎: the full card
)

// sortTrailStates orders changes by project trail, then by key: the order both
// screens of the panel use.
func sortTrailStates(states []changeState) []changeState {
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
	return sorted
}

// trailListLines lays out the list. The selected row is drawn in reverse video
// with no other colour inside it, so it reads as one solid bar.
func trailListLines(states []changeState, ignored []string, errs map[string]string, branch string, theme Theme, w, sel int) (L []string, rows []trailListRow) {
	W := trailModalWidth(w)
	dim := func(s string) string { return theme.DimANSI + s + reset }
	bold := func(s string) string { return "\x1b[1m" + s + reset }
	col := func(s trailSev, text string) string { return trailSevANSI(s, theme) + text + reset }
	bar := func(plain string) string {
		return "\x1b[7;1m" + padVisible(truncVisible(plain, W), W) + reset
	}

	sorted := sortTrailStates(states)
	labelW := 0
	for _, s := range sorted {
		labelW = max(labelW, visWidth(s.Ref.Label()))
	}
	for _, k := range ignored {
		labelW = max(labelW, visWidth(trailKeyLabel(k)))
	}
	labelW = min(labelW, 28)

	L = append(L, bold("Tracked trails")+dim("  ·  this session"))
	L = append(L, "")
	if len(sorted) == 0 {
		L = append(L, "  "+dim("nothing tracked"))
		if branch != "" {
			L = append(L, "  "+dim("branch "+branch+" checked, and no trail named in the last 24h"))
		}
	}
	for _, s := range sorted {
		title, _, msev := trailMergeHeadline(s)
		proj := ""
		if s.ProjectNumber > 0 {
			proj = "P" + strconv.Itoa(s.ProjectNumber)
		}
		name := s.Title
		if name == "" {
			name = s.Branch
		}
		label := padVisible(truncVisible(s.Ref.Label(), labelW), labelW)
		rightW := 20
		nameW := max(W-2-labelW-2-rightW-2, 8)
		name = truncVisible(name, nameW)
		var line string
		if len(rows) == sel {
			left := "▸ " + label + "  " + padVisible(name, nameW)
			line = bar(left + "  " + padVisible(title, 14) + " " + proj)
		} else {
			left := "  " + label + "  " + padVisible(name, nameW)
			line = truncVisible(left+"  "+col(msev, padVisible(title, 14))+" "+dim(proj), W)
		}
		rows = append(rows, trailListRow{Key: s.Ref.Key(), URL: s.URL, Line: len(L)})
		L = append(L, line)
		if e := errs[s.Ref.Key()]; e != "" {
			L = append(L, "    "+col(trailSevBad, "! "+lastLine(e)))
		}
	}

	if len(ignored) > 0 {
		L = append(L, "")
		L = append(L, dim("ignored  ·  x to track again"))
		for _, k := range ignored {
			label := trailKeyLabel(k)
			if len(rows) == sel {
				rows = append(rows, trailListRow{Key: k, Ignored: true, Line: len(L)})
				L = append(L, bar("▸ "+padVisible(label, labelW)+"  "+k))
				continue
			}
			rows = append(rows, trailListRow{Key: k, Ignored: true, Line: len(L)})
			L = append(L, dim("  "+padVisible(label, labelW)+"  "+k))
		}
	}
	return L, rows
}

// updateTrailList is the list screen's reducer.
func updateTrailList(st trailListState, rows []trailListRow, nLines, body int, k treeKey, r rune) (trailListState, trailListAction) {
	st.Sel = min(max(st.Sel, 0), max(len(rows)-1, 0))
	move := func(d int) {
		if len(rows) == 0 {
			return
		}
		st.Sel = min(max(st.Sel+d, 0), len(rows)-1)
		line := rows[st.Sel].Line
		if st.Sel == 0 {
			line = 0 // keep the heading in view at the top
		}
		st.Top = scrollTo(st.Top, line, body, nLines)
	}
	switch {
	case k == kEsc || k == kCtrlC || (k == kRune && (r == 'q' || r == 'Q' || r == 'g')):
		return st, trailListClose
	case k == kDown || (k == kRune && r == 'j'):
		move(1)
	case k == kUp || (k == kRune && r == 'k'):
		move(-1)
	case k == kPageDown:
		move(body)
	case k == kPageUp:
		move(-body)
	case k == kHome:
		move(-len(rows))
	case k == kEnd:
		move(len(rows))
	case k == kRune && (r == 'r' || r == 'R'):
		return st, trailListRefresh
	case len(rows) == 0:
	case rows[st.Sel].Ignored && k == kRune && (r == 'x' || r == 'X' || r == 'u' || r == 'U'):
		return st, trailListRestore
	case rows[st.Sel].Ignored:
	case k == kRune && (r == 'x' || r == 'X'):
		return st, trailListIgnore
	case k == kRune && (r == 'o' || r == 'O'):
		return st, trailListOpen
	case k == kEnter || k == kRight:
		st.Detail = rows[st.Sel].Key
		return st, trailListDetail
	}
	return st, trailListNone
}

// trailListHint is the bottom border's key legend for what's selected.
func trailListHint(rows []trailListRow, sel int) string {
	switch {
	case len(rows) == 0:
		return " r refresh · q close "
	case rows[min(max(sel, 0), len(rows)-1)].Ignored:
		return " ↑↓ select · x track again · q close "
	}
	return " ↑↓ select · x ignore · ⏎ details · o open · q close "
}

// trailIgnoredSorted is the ignore set as a sorted list, minus anything still
// tracked (a state already on screen wins).
func trailIgnoredSorted(ignored map[string]bool, states []changeState) []string {
	shown := map[string]bool{}
	for _, s := range states {
		shown[s.Ref.Key()] = true
	}
	out := make([]string, 0, len(ignored))
	for k := range ignored {
		if !shown[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
