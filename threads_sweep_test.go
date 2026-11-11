package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func sweepThread(slug, kind, reason string) thread {
	t := tvThread(slug, slug+"-name", threadParked)
	t.Meta.ParkKind, t.Meta.ParkReason = kind, reason
	return t
}

func TestPendingCloseIsAParkKind(t *testing.T) {
	pk, ok := parkKindByKey("pending-close")
	if !ok || pk.Label != "pending closure" || pk.Wakes {
		t.Fatalf("%+v %v", pk, ok)
	}
	if !strings.Contains(parkKindKeys(), "pending-close") {
		t.Fatalf("keys %q", parkKindKeys())
	}
}

func TestSweepableSkipsSomedayAndPendingClose(t *testing.T) {
	ts := []thread{
		tvThread("open", "open", threadOpen),
		sweepThread("rev", "review", "trail 12"),
		sweepThread("cust", "customer", ""),
		sweepThread("free", "", "free text reason"),
		sweepThread("later", "someday", ""),
		sweepThread("done", "pending_close", "merged"),
	}
	var got []string
	for _, t := range ts {
		if sweepable(t) {
			got = append(got, threadSlugOf(t))
		}
	}
	if fmt.Sprint(got) != "[rev cust free]" {
		t.Fatalf("got %v", got)
	}
}

func TestThreadSweepPromptNamesEveryThreadAndTheRules(t *testing.T) {
	ts := []thread{sweepThread("rev", "review", "trail 12"), sweepThread("free", "", "waiting for Q1")}
	p := threadSweepPrompt(ts)
	for _, want := range []string{
		"/v/rev/thread.md", "slug rev", "waiting on review: trail 12",
		"/v/free/thread.md", "waiting for Q1",
		"entire-tail threads begin", "entire-tail threads commit",
		"entire-tail threads unpark <slug>",
		"entire-tail threads park <slug> --kind pending-close",
		"Still waiting", "table",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "—") || strings.Contains(p, "\n") {
		t.Error("the prompt must be one line with no em dashes")
	}
}

func TestUpdateThreadsSweepConfirmsAndListsSweepable(t *testing.T) {
	ui := tvUI()
	ui.Threads = append(ui.Threads, sweepThread("d", "someday", ""), sweepThread("e", "review", "x"))
	ui, _ = press(ui, kRune, 'P')
	if ui.Mode != "sweep" || !strings.Contains(footerFor(ui), "sweep 2 parked threads") {
		t.Fatalf("mode %q footer %q", ui.Mode, footerFor(ui))
	}
	_, a := press(ui, kRune, 'n')
	if a.Kind != "" {
		t.Fatal("n must cancel")
	}
	_, a = press(ui, kRune, 'y')
	if a.Kind != "sweep" || fmt.Sprint(a.Slugs) != "[c e]" {
		t.Fatalf("%+v", a)
	}
}

func TestUpdateThreadsSweepWithNothingToSweep(t *testing.T) {
	ui := tvUI()
	ui.Threads = ui.Threads[:2]
	ui, a := press(ui, kRune, 'P')
	if ui.Mode != "list" || a.Kind != "" || ui.Note != "no parked threads to sweep" {
		t.Fatalf("mode %q note %q action %+v", ui.Mode, ui.Note, a)
	}
}

func TestPlanSweepSkipsRunningAndStartsInTheVault(t *testing.T) {
	running := sweepThread("run", "review", "")
	running.Meta.Sessions = []threadSessionRef{{Agent: "claude", ID: "live-1"}}
	ts := []thread{sweepThread("rev", "review", "trail 12"), running}
	live := []liveSession{{SessionID: "live-1", PID: 9}}
	tab, skipped, ok := planSweep(ts, live, "/vault/Threads", "/bin/et", "claude", "", "11111111-2222-4333-8444-555555555555")
	if !ok {
		t.Fatal("expected a tab")
	}
	if !strings.Contains(tab.Agent, "/vault/Threads") || !strings.Contains(tab.Agent, "--session-id") || !strings.Contains(tab.Agent, "/v/rev/thread.md") {
		t.Fatalf("agent %s", tab.Agent)
	}
	if strings.Contains(tab.Agent, "/v/run/thread.md") {
		t.Fatalf("running thread swept: %s", tab.Agent)
	}
	if fmt.Sprint(skipped) != "[run-name (already running)]" {
		t.Fatalf("skipped %v", skipped)
	}
	if _, _, ok := planSweep([]thread{running}, live, "/vault", "/bin/et", "claude", "", "x"); ok {
		t.Fatal("nothing left to sweep must not open a tab")
	}
}

func TestSweepWithOpensOneTab(t *testing.T) {
	var scripts []string
	prev := threadsOsa
	threadsOsa = func(s string) error { scripts = append(scripts, s); return nil }
	t.Cleanup(func() { threadsOsa = prev })
	tab, _, _ := planSweep([]thread{sweepThread("rev", "review", "")}, nil, "/vault", "/bin/et", "claude", "", "11111111-2222-4333-8444-555555555555")
	note := sweepWith(tab, 1, []string{"x (already running)"})
	if len(scripts) != 1 || strings.Count(scripts[0], "create tab") != 1 || !strings.Contains(scripts[0], "select home") {
		t.Fatalf("scripts %v", scripts)
	}
	if note != "sweeping 1 parked thread in a new tab · skipped x (already running)" {
		t.Fatalf("note %q", note)
	}
	threadsOsa = func(string) error { return errors.New("boom") }
	if note := sweepWith(tab, 1, nil); note != "could not open the tab: boom" {
		t.Fatalf("note %q", note)
	}
}
