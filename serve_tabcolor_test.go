package main

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestClassifyTabColor(t *testing.T) {
	for _, c := range []struct {
		r, g, b float64
		want    string
	}{
		{1, 0, 0, "red"},
		{1, 0.5, 0, "orange"},
		{1, 1, 0, "yellow"},
		{0, 0.8, 0, "green"},
		{0, 0.4, 1, "blue"},
		{0.6, 0, 1, "purple"},
		{0.1, 0.1, 0.1, "black"},
		{1, 1, 1, ""},       // the default profile's "on, white": no badge
		{0.8, 0.8, 0.8, ""}, // grey: iTerm's menu has none
	} {
		if got := classifyTabColor(c.r, c.g, c.b); got != c.want {
			t.Errorf("classifyTabColor(%v,%v,%v) = %q, want %q", c.r, c.g, c.b, got, c.want)
		}
	}
}

func TestParseTabColors(t *testing.T) {
	// Real tabcolor.py output: a tab set red by escape sequence, an uncoloured
	// (white) one, then junk.
	got := parseTabColors("AAA\t220.00000208616257\t40.00000141561031\t40.0\nBBB\t255.0\t255.0\t255.0\nCCC\tx\t0\t0\nshort\n")
	if len(got) != 1 || got["AAA"] != "red" {
		t.Fatalf("got %v", got)
	}
}

func TestTabColorsRefreshInBackground(t *testing.T) {
	var calls atomic.Int32
	tc := tabColors{run: func() (map[string]string, error) {
		calls.Add(1)
		return parseTabColors("P1\t0\t0\t255\nP3\t255\t0\t0\n"), nil
	}}
	panes := atomic.Int32{}
	pane := func(pid int) string { panes.Add(1); return map[int]string{10: "P1", 11: "P2"}[pid] }
	now := time.Unix(1000, 0)

	if got := tc.colors(now, []int{10, 11}, pane); len(got) != 0 {
		t.Fatalf("the first call has nothing cached yet, got %v", got)
	}
	waitFor(t, func() bool { tc.mu.Lock(); defer tc.mu.Unlock(); return !tc.running })
	got := tc.colors(now.Add(time.Second), []int{10, 11}, pane)
	if got[10] != "blue" || got[11] != "" || len(got) != 1 {
		t.Fatalf("got %v", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("a fresh cache must not ask iTerm again, asked %d times", calls.Load())
	}
	tc.colors(now.Add(tabColorTTL+2*time.Second), []int{10}, pane)
	waitFor(t, func() bool { return calls.Load() == 2 })
	waitFor(t, func() bool { tc.mu.Lock(); defer tc.mu.Unlock(); return !tc.running })
	if panes.Load() != 2 {
		t.Fatalf("a pid's pane is looked up once, looked up %d times", panes.Load())
	}
}

func TestTabColorsWithoutRunnerNeverAsk(t *testing.T) {
	var tc tabColors
	tc.colors(time.Unix(1000, 0), []int{1}, func(int) string { return "P" })
	if tc.running {
		t.Fatal("a cache with no runner must not start a refresh")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out")
}
