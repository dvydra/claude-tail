package main

import (
	"strings"
	"testing"
)

func TestTrailListLines(t *testing.T) {
	s := fixtureState(t)
	other := s
	other.Ref = trailRef{trailRefChange, "et", "dvydra", "midnight-magic", 6}
	other.Title = "someone else's"
	ign := []string{"et/dvydra/web/3"}
	lines, rows := trailListLines([]changeState{other, s}, ign, nil, "", testTheme(), 100, 1)
	if len(rows) != 3 || rows[0].Key != s.Ref.Key() || rows[1].Key != other.Ref.Key() || !rows[2].Ignored {
		t.Fatalf("tracked in panel order, then ignored: %+v", rows)
	}
	for i, r := range rows {
		hasBar := strings.Contains(lines[r.Line], "\x1b[7;1m")
		if hasBar != (i == 1) {
			t.Fatalf("only row 1 is a reverse-video bar: row %d %q", i, lines[r.Line])
		}
	}
	if got := stripANSI(lines[rows[1].Line]); !strings.Contains(got, "▸ midnight-magic/6") || !strings.Contains(got, "someone else's") {
		t.Fatalf("one line per trail: %q", got)
	}
	if got := stripANSI(lines[rows[2].Line]); !strings.Contains(got, "web/3") {
		t.Fatalf("ignored row: %q", got)
	}
	for _, l := range lines {
		if visWidth(l) > trailModalWidth(100) {
			t.Fatalf("fits the panel: %d %q", visWidth(l), l)
		}
	}
}

func TestUpdateTrailList(t *testing.T) {
	rows := []trailListRow{{Key: "a", Line: 2}, {Key: "b", Line: 3}, {Key: "c", Ignored: true, Line: 6}}
	st, act := updateTrailList(trailListState{}, rows, 7, 5, kDown, 0)
	if st.Sel != 1 || act != trailListNone {
		t.Fatalf("down: %+v %v", st, act)
	}
	if _, act = updateTrailList(st, rows, 7, 5, kRune, 'x'); act != trailListIgnore {
		t.Fatalf("x ignores a tracked trail: %v", act)
	}
	if st2, act := updateTrailList(st, rows, 7, 5, kEnter, 0); act != trailListDetail || st2.Detail != "b" {
		t.Fatalf("enter opens the card: %+v %v", st2, act)
	}
	if _, act = updateTrailList(st, rows, 7, 5, kRune, 'o'); act != trailListOpen {
		t.Fatalf("o opens the page: %v", act)
	}
	st, _ = updateTrailList(st, rows, 7, 5, kRune, 'j')
	if st.Sel != 2 || st.Top != 2 {
		t.Fatalf("j moves down and scrolls the ignored row into view: %+v", st)
	}
	for _, r := range []rune{'x', 'u'} {
		if _, act = updateTrailList(st, rows, 7, 5, kRune, r); act != trailListRestore {
			t.Fatalf("%c on an ignored trail tracks it again: %v", r, act)
		}
	}
	if _, act = updateTrailList(st, rows, 7, 5, kEnter, 0); act != trailListNone {
		t.Fatalf("an ignored trail has no card: %v", act)
	}
	st, _ = updateTrailList(st, rows, 7, 5, kUp, 0)
	if st, _ = updateTrailList(st, rows, 7, 5, kRune, 'k'); st.Sel != 0 || st.Top != 0 {
		t.Fatalf("back at the top shows the heading: %+v", st)
	}
	if _, act = updateTrailList(trailListState{}, nil, 3, 5, kRune, 'x'); act != trailListNone {
		t.Fatalf("x with nothing listed: %v", act)
	}
	if _, act = updateTrailList(st, rows, 7, 5, kRune, 'g'); act != trailListClose {
		t.Fatalf("g closes: %v", act)
	}
	if got := trailListHint(rows, 2); !strings.Contains(got, "track again") {
		t.Fatalf("hint follows the selection: %q", got)
	}
}
