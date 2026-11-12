package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPinKeys(t *testing.T) {
	cases := []struct {
		in   string
		want []pinInput
	}{
		{"p", []pinInput{pinToggle}},
		{"q", []pinInput{pinQuit}},
		{"\x1b", []pinInput{pinQuit}},
		{"\x1b[A", []pinInput{pinUp}},
		{"\x1b[B", []pinInput{pinDown}},
		{"\x1b[5~", []pinInput{pinPageUp}},
		{"\x1b[6~", []pinInput{pinPageDown}},
		{"\x1b[F", []pinInput{pinBottom}},
		{"\x1b[4~", []pinInput{pinBottom}},
		{"\x1bOF", []pinInput{pinBottom}},
		{"G", []pinInput{pinBottom}},
		{"g", []pinInput{pinTop}},
		// A fast wheel spin arrives as several reports in one read.
		{"\x1b[<64;10;5M\x1b[<64;10;5M\x1b[<65;10;5M", []pinInput{pinWheelUp, pinWheelUp, pinWheelDown}},
		// Modifier bits don't change the direction.
		{"\x1b[<80;1;1M", []pinInput{pinWheelUp}},
		// A click (button 0, press and release) is not a scroll.
		{"\x1b[<0;3;4M\x1b[<0;3;4m", nil},
		{"x", nil},
	}
	for _, c := range cases {
		if got := pinKeys([]byte(c.in)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("pinKeys(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestUpdatePinScrollUpUnpins(t *testing.T) {
	st := pinState{Top: 50, Pinned: true}
	for _, in := range []pinInput{pinUp, pinWheelUp, pinPageUp, pinTop} {
		got, quit := updatePin(st, in, 50, 20)
		if quit || got.Pinned {
			t.Errorf("%v: got %+v quit=%v, want unpinned", in, got, quit)
		}
		if got.Top >= 50 {
			t.Errorf("%v: Top %d didn't move up", in, got.Top)
		}
	}
}

func TestUpdatePinScrollingBackToBottomRepins(t *testing.T) {
	st := pinState{Top: 45}
	st, _ = updatePin(st, pinDown, 50, 20)
	if st.Pinned || st.Top != 46 {
		t.Fatalf("one down: %+v", st)
	}
	st, _ = updatePin(st, pinWheelDown, 50, 20)
	st, _ = updatePin(st, pinWheelDown, 50, 20)
	if !st.Pinned || st.Top != 50 {
		t.Fatalf("wheel to the bottom should pin and clamp: %+v", st)
	}
}

func TestUpdatePinToggle(t *testing.T) {
	// Paused: p pins.
	st, quit := updatePin(pinState{Top: 3}, pinToggle, 50, 20)
	if quit || !st.Pinned || st.Top != 50 {
		t.Fatalf("p while paused: %+v quit=%v", st, quit)
	}
	// Pinned: p leaves.
	if _, quit := updatePin(st, pinToggle, 50, 20); !quit {
		t.Fatal("p while pinned should leave the view")
	}
	// End pins without leaving.
	st, quit = updatePin(pinState{Top: 3}, pinBottom, 50, 20)
	if quit || !st.Pinned || st.Top != 50 {
		t.Fatalf("End while paused: %+v quit=%v", st, quit)
	}
	if _, quit := updatePin(pinState{Top: 3}, pinQuit, 50, 20); !quit {
		t.Fatal("q should leave")
	}
}

func TestSettlePin(t *testing.T) {
	// Growth: a pinned view follows, a paused one holds still.
	if got := settlePin(pinState{Top: 10, Pinned: true}, 40); got.Top != 40 {
		t.Errorf("pinned: Top %d, want 40", got.Top)
	}
	if got := settlePin(pinState{Top: 10}, 40); got.Top != 10 || got.Pinned {
		t.Errorf("paused: %+v, want Top 10 unpinned", got)
	}
	// Shrink (a taller window, a rewritten Amp snapshot): clamp.
	if got := settlePin(pinState{Top: 10}, 4); got.Top != 4 {
		t.Errorf("clamp: Top %d, want 4", got.Top)
	}
}

func TestDrawPinFooter(t *testing.T) {
	lines := make([]string, 30)
	for i := range lines {
		lines[i] = "line"
	}
	pinned := stripANSI(drawPin(lines, pinState{Top: 21, Pinned: true}, 80, 10, Theme{}))
	if !strings.Contains(pinned, "pinned to bottom") {
		t.Errorf("pinned footer missing: %q", pinned)
	}
	paused := stripANSI(drawPin(lines, pinState{Top: 5}, 80, 10, Theme{}))
	// 30 lines, body of 9 from line 5: 16 below.
	if !strings.Contains(paused, "paused") || !strings.Contains(paused, "16 lines below") {
		t.Errorf("paused footer wrong: %q", paused)
	}
}

// pinTestSource renders with a plain markdown passthrough, so the test checks
// the incremental bookkeeping rather than glamour's styling.
func pinTestSource(path string, rewrite bool) *pinSource {
	return &pinSource{
		path:    path,
		rewrite: rewrite,
		newR: func(w io.Writer, _ int) (*Renderer, error) {
			return newRendererWith(w, Theme{}, "dots", 0, func(s string) (string, error) { return s + "\n", nil }), nil
		},
		emit: func(pr *Renderer, line []byte) {
			for _, rec := range normalize(AgentClaude, line, time.UTC) {
				pr.emit(rec)
			}
		},
	}
}

func TestPinSourceIncrementalMatchesFull(t *testing.T) {
	src, err := os.ReadFile("testdata/claude_session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	all := splitLines(src)
	half := len(all) / 2
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, append(bytes.Join(all[:half], []byte("\n")), '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	inc := pinTestSource(path, false)
	if !inc.refresh(80) {
		t.Fatal("first refresh should report a change")
	}
	if inc.refresh(80) {
		t.Fatal("an unchanged file should not re-render")
	}
	// The agent appends the rest. Bump the mtime so the signature moves even on
	// a coarse clock.
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Second)
	os.Chtimes(path, future, future)
	if !inc.refresh(80) {
		t.Fatal("growth should report a change")
	}

	full := pinTestSource(path, true)
	full.refresh(80)
	if !reflect.DeepEqual(inc.lines, full.lines) {
		t.Fatalf("incremental render differs from a full one:\n%s\n---\n%s",
			strings.Join(inc.lines, "\n"), strings.Join(full.lines, "\n"))
	}
	if len(inc.lines) < 3 {
		t.Fatalf("suspiciously short render: %q", inc.lines)
	}
}
