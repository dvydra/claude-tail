package main

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestTrailWatchCursor(t *testing.T) {
	var c trailWatchCursor
	step := func(line string) (bool, bool) {
		ready, fresh := c.line([]byte(line))
		return ready, fresh
	}
	// History before the first ready frame can't be told apart from news.
	if r, f := step(`{"event":"gate.updated","data":{"id":"1"}}`); r || f {
		t.Fatalf("event before ready: ready=%v fresh=%v", r, f)
	}
	if r, f := step(`{"event":"ready","data":{"cursor":0,"latest_event_id":3}}`); !r || f {
		t.Fatalf("first ready: ready=%v fresh=%v", r, f)
	}
	for _, id := range []string{"1", "2", "3"} {
		if _, f := step(`{"event":"gate.updated","data":{"id":"` + id + `"}}`); f {
			t.Fatalf("replayed id %s read as fresh", id)
		}
	}
	if _, f := step(`{"event":"agent.updated","data":{"id":"4"}}`); !f {
		t.Fatal("id 4 should be fresh")
	}
	// A reconnect's ready frame carries the server's latest id, which can be
	// past events we haven't been sent yet: it must not move the cursor.
	if r, f := step(`{"event":"ready","data":{"cursor":4,"latest_event_id":9}}`); r || f {
		t.Fatalf("second ready: ready=%v fresh=%v", r, f)
	}
	if _, f := step(`{"event":"comment.created","data":{"id":"5"}}`); !f {
		t.Fatal("id 5 after a reconnect should be fresh")
	}
	if _, f := step(`{"event":"comment.created","data":{"id":"5"}}`); f {
		t.Fatal("a repeated id is not news")
	}
	for _, line := range []string{``, `not json`, `{"event":"reconnect","data":{}}`, `{"event":"error","data":{}}`, `{"event":"gate.updated","data":{"id":"x"}}`} {
		if r, f := step(line); r || f {
			t.Fatalf("%q: ready=%v fresh=%v", line, r, f)
		}
	}
}

func TestTrailWatchStream(t *testing.T) {
	in := bytes.NewBufferString(`Watching trail #71 — Ctrl+C to stop
{"data":{"cursor":0,"latest_event_id":1},"event":"ready"}
{"data":{"id":"1","event_type":"gate.updated"},"event":"gate.updated"}
{"data":{"id":"2","event_type":"gate.updated"},"event":"gate.updated"}
`)
	readies, events := 0, 0
	if err := readTrailWatch(in, func() { readies++ }, func() { events++ }); err != nil {
		t.Fatal(err)
	}
	if readies != 1 || events != 1 {
		t.Fatalf("readies=%d events=%d", readies, events)
	}
}

// fakeWatch stands in for `entire trail watch`: each started watch blocks
// until its ctx ends or the test ends it.
type fakeWatch struct {
	mu      sync.Mutex
	started []trailRef
	live    map[string]*fakeWatchRun
}

type fakeWatchRun struct {
	ready, event func()
	end          chan error
	ctx          context.Context
}

func newFakeWatch() *fakeWatch { return &fakeWatch{live: map[string]*fakeWatchRun{}} }

func (f *fakeWatch) watch(ctx context.Context, ref trailRef, ready, event func()) error {
	r := &fakeWatchRun{ready: ready, event: event, end: make(chan error, 1), ctx: ctx}
	f.mu.Lock()
	f.started = append(f.started, ref)
	f.live[ref.Key()] = r
	f.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-r.end:
		return err
	}
}

func (f *fakeWatch) run(t *testing.T, k string) *fakeWatchRun {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		r := f.live[k]
		f.mu.Unlock()
		if r != nil {
			return r
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("no watch started for %s", k)
	return nil
}

func (f *fakeWatch) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.started) }

func newWatchHarness(t *testing.T) (*trackHarness, *fakeWatch) {
	h := newTrackHarness(t)
	fw := newFakeWatch()
	h.tr.deps.Watch = fw.watch
	t.Cleanup(h.tr.stopWatches)
	return h, fw
}

// stubRunningChange is the fixture with an agent still running, which polls
// fast when there's no stream.
func stubRunningChange(t *testing.T, f *fakeTrailRun) {
	stubFixtureChange(t, f)
	f.set(trailRunKey("", "entire", "api", "-j", "au", "/api/v1/repos/REPO1/trails/10"),
		bytes.Replace(readTrailFixture(t, "change.json"), []byte(`"status": "succeeded"`), []byte(`"status": "running"`), 1))
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTrackerWatchReplacesFastPoll(t *testing.T) {
	h, fw := newWatchHarness(t)
	stubRunningChange(t, h.f)
	h.tr.Observe([]trailMention{mentionAt(fixtureChangeRef, 0)})
	k := fixtureChangeRef.Key()
	show := showKey("k3s-config/10")

	h.stepAt(0)
	r := fw.run(t, k)
	if got := fw.started[0]; got != fixtureChangeRef {
		t.Fatalf("watched %+v", got)
	}
	r.ready()
	waitUntil(t, "stream live", func() bool { return h.tr.streaming(k) })
	// Going live pokes once, to cover the gap between the first fetch and
	// the stream's start.
	h.stepAt(time.Second)
	if n := h.f.calls[show]; n != 2 {
		t.Fatalf("fetches after going live: %d", n)
	}
	// Running, but streaming: no fast poll.
	h.stepAt(15 * time.Second)
	h.stepAt(30 * time.Second)
	if n := h.f.calls[show]; n != 2 {
		t.Fatalf("polled fast while streaming: %d fetches", n)
	}
	// An event refetches on the next step.
	r.event()
	h.stepAt(31 * time.Second)
	if n := h.f.calls[show]; n != 3 {
		t.Fatalf("event did not refetch: %d fetches", n)
	}
	// The slow poll still runs, for merges the stream doesn't carry.
	h.stepAt(92 * time.Second)
	if n := h.f.calls[show]; n != 4 {
		t.Fatalf("slow backstop: %d fetches", n)
	}
	if fw.count() != 1 {
		t.Fatalf("watch restarted: %d starts", fw.count())
	}
}

func TestTrackerWatchFailureFallsBackToPolling(t *testing.T) {
	h, fw := newWatchHarness(t)
	stubRunningChange(t, h.f)
	h.tr.Observe([]trailMention{mentionAt(fixtureChangeRef, 0)})
	k := fixtureChangeRef.Key()
	show := showKey("k3s-config/10")

	h.stepAt(0)
	fw.run(t, k).end <- errors.New("unknown command \"watch\"")
	waitUntil(t, "watch ended", func() bool { return h.tr.watchEnded(k) })
	h.stepAt(11 * time.Second)
	if n := h.f.calls[show]; n != 2 {
		t.Fatalf("no fast poll after the watch failed: %d fetches", n)
	}
	if fw.count() != 1 {
		t.Fatalf("restarted too soon: %d starts", fw.count())
	}
	h.stepAt(61 * time.Second)
	waitUntil(t, "watch restarted", func() bool { return fw.count() == 2 })
}

func TestTrackerWatchStopsWhenUntracked(t *testing.T) {
	h, fw := newWatchHarness(t)
	stubFixtureChange(t, h.f)
	h.tr.Observe([]trailMention{mentionAt(fixtureChangeRef, 0)})
	h.stepAt(0)
	r := fw.run(t, fixtureChangeRef.Key())
	h.tr.Untrack(fixtureChangeRef.Key())
	// Untrack wakes Run, so the watch stops now rather than at the next tick.
	select {
	case <-h.tr.wake:
	default:
		t.Fatal("Untrack left no wake pending")
	}
	h.stepAt(time.Second)
	waitUntil(t, "watch cancelled", func() bool { return r.ctx.Err() != nil })
}

func TestTrackerWatchEventKeepsSharedCache(t *testing.T) {
	// Another tail fetched after our event arrived: its cached state already
	// includes the event, so this tail reuses it rather than calling again.
	h, fw := newWatchHarness(t)
	stubFixtureChange(t, h.f)
	h.tr.Observe([]trailMention{mentionAt(fixtureChangeRef, 0)})
	k := fixtureChangeRef.Key()
	show := showKey("k3s-config/10")
	h.stepAt(0)
	r := fw.run(t, k)
	r.ready()
	waitUntil(t, "stream live", func() bool { return h.tr.streaming(k) })
	h.stepAt(time.Second) // the going-live refetch
	h.now = trackT0.Add(2 * time.Second)
	r.event()
	other := newTrailTracker(trailTrackerDeps{Run: h.f.run, Now: func() time.Time { return trackT0.Add(3 * time.Second) }, Home: h.tr.deps.Home}, make(chan trailUpdate, 8))
	if _, ok := other.fetch(context.Background(), fixtureChangeRef, trackT0.Add(3*time.Second), true, time.Time{}); !ok {
		t.Fatal("other tail fetch failed")
	}
	before := h.f.calls[show]
	h.stepAt(4 * time.Second)
	if n := h.f.calls[show]; n != before {
		t.Fatalf("refetched a cache newer than the event: %d → %d", before, n)
	}
}
