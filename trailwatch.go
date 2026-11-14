package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"time"
)

// trailwatch.go — `entire trail watch` streams as the tracker's wake signal.
//
// Each tracked change gets one `entire trail watch <repo>/<n> --json`
// subprocess: the CLI holds the SSE connection to the change's events feed,
// reconnects when the server ends it (every ~50s), and deals with login and
// cell. An event on the stream (gate, agent, finding, push, review) makes the
// tracker refetch that change at once, and while a stream is live the change
// isn't polled fast. The stream never says a change merged or closed, so the
// slow poll stays as the backstop for those. A watch that fails (an older CLI
// without `trail watch`, logged out, offline) falls back to polling and is
// retried after trailSlowPoll.

// trailWatchFunc runs one watch until ctx ends or the stream does. ready is
// called once, when the stream is live; event for each event newer than that.
type trailWatchFunc func(ctx context.Context, ref trailRef, ready, event func()) error

type trailWatchLine struct {
	Event string `json:"event"`
	Data  struct {
		ID     string `json:"id"`
		Latest *int64 `json:"latest_event_id"`
	} `json:"data"`
}

// trailWatchCursor tells news from history. The stream replays the change's
// whole history first; the first ready frame names the newest event at that
// point, and only events past it, or past the highest id since, are news. A
// reconnect's ready frame is ignored: its latest id can be past events we
// haven't been sent yet.
type trailWatchCursor struct {
	started bool
	seen    int64
}

func (c *trailWatchCursor) line(b []byte) (ready, fresh bool) {
	var l trailWatchLine
	if json.Unmarshal(b, &l) != nil {
		return false, false
	}
	switch l.Event {
	case "ready":
		if c.started || l.Data.Latest == nil {
			return false, false
		}
		c.started, c.seen = true, *l.Data.Latest
		return true, false
	case "", "reconnect", "error", "forbidden", "ping":
		return false, false
	}
	id, err := strconv.ParseInt(l.Data.ID, 10, 64)
	if err != nil || !c.started || id <= c.seen {
		return false, false
	}
	c.seen = id
	return false, true
}

// readTrailWatch feeds `trail watch --json` output through a cursor. The CLI
// prints a human banner before the JSON lines; it doesn't parse and is skipped.
func readTrailWatch(r io.Reader, ready, event func()) error {
	var c trailWatchCursor
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		switch r, f := c.line(sc.Bytes()); {
		case r:
			ready()
		case f:
			event()
		}
	}
	return sc.Err()
}

// trailExecWatch is the real watch. Tests pass a fake instead.
func trailExecWatch(ctx context.Context, ref trailRef, ready, event func()) error {
	cmd := exec.CommandContext(ctx, "entire", "trail", "watch", ref.Label(), "--project", ref.ProjectFlag(), "--json")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	rerr := readTrailWatch(out, ready, event)
	werr := cmd.Wait()
	if werr != nil {
		return werr
	}
	return rerr
}

// trailWatch is one running watch. cancel and the atomics are its only
// shared state: the watch goroutine sets them, step reads them.
type trailWatch struct {
	cancel context.CancelFunc
	live   atomic.Bool
	ended  atomic.Int64 // unix nanos of the step clock when it ended; 0 while running
}

// startWatch launches a watch for ref. Called from step only.
func (t *trailTracker) startWatch(ctx context.Context, ref trailRef) {
	k := ref.Key()
	wctx, cancel := context.WithCancel(ctx)
	w := &trailWatch{cancel: cancel}
	t.watches[k] = w
	go func() {
		defer cancel()
		_ = t.deps.Watch(wctx, ref,
			func() {
				w.live.Store(true)
				t.poke(k)
			},
			func() { t.poke(k) })
		w.live.Store(false)
		w.ended.Store(t.deps.Now().UnixNano())
	}()
}

// poke asks for a refetch of key, made after now. Safe from any goroutine.
func (t *trailTracker) poke(key string) {
	now := t.deps.Now()
	t.mu.Lock()
	if at, ok := t.poked[key]; !ok || now.After(at) {
		t.poked[key] = now
	}
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// takePokes returns and clears the pending pokes.
func (t *trailTracker) takePokes() map[string]time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.poked) == 0 {
		return nil
	}
	out := t.poked
	t.poked = map[string]time.Time{}
	return out
}

// reconcileWatches starts a watch for each tracked change that has none (or
// whose last one ended over trailSlowPoll ago) and stops the rest. Step only.
func (t *trailTracker) reconcileWatches(ctx context.Context, tracked map[string]trailRef, now time.Time) {
	if t.deps.Watch == nil {
		return
	}
	for k, w := range t.watches {
		if _, ok := tracked[k]; !ok {
			w.cancel()
			delete(t.watches, k)
		}
	}
	for k, ref := range tracked {
		if ref.Kind != trailRefChange {
			continue
		}
		w := t.watches[k]
		if w != nil {
			e := w.ended.Load()
			if e == 0 || now.Sub(time.Unix(0, e)) < trailSlowPoll {
				continue
			}
		}
		t.startWatch(ctx, ref)
	}
}

// streaming reports whether key has a live stream. Step (and tests) only.
func (t *trailTracker) streaming(key string) bool {
	w := t.watches[key]
	return w != nil && w.live.Load() && w.ended.Load() == 0
}

func (t *trailTracker) watchEnded(key string) bool {
	w := t.watches[key]
	return w != nil && w.ended.Load() != 0
}

// stopWatches ends every watch. The Run ctx ending does the same; this is for
// tests that drive step directly.
func (t *trailTracker) stopWatches() {
	for k, w := range t.watches {
		w.cancel()
		delete(t.watches, k)
	}
}

// trailCacheNewer reports whether the shared cache holds ref fetched after at.
func trailCacheNewer(home string, ref trailRef, at time.Time) bool {
	b, err := os.ReadFile(trailCachePath(home, ref))
	if err != nil {
		return false
	}
	var c changeState
	return json.Unmarshal(b, &c) == nil && c.Ref == ref && c.FetchedAt.After(at)
}
