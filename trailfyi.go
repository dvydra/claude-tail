package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Trail FYIs: when a trail this tail watches changes, tell the session being
// tailed so it doesn't have to poll or sleep on CI.
//
//   - Claude: goes over Claude Code's peer-message socket (wtf_notify.go).
//     Busy reads it between tool calls; idle starts a new turn.
//   - Antigravity (agy): hybrid delivery. Busy sessions enqueue into
//     ~/.claude/entire-tail/trailfyi-queue/<id>.jsonl, drained atomically by
//     the PreInvocation/PostInvocation hook as a native systemMessage (never
//     touching the user's typing buffer). Idle sessions in iTerm receive the
//     line via typeScript in their exact pane (waking them on CI flips), with
//     fallback to the hook queue off-iTerm or if the pane send fails.

// trailFYIDedupWindow is how long one FYI text is claimed for a session. Every
// tail on a session runs its own tracker, so without the claim each would send
// the same line.
const trailFYIDedupWindow = 10 * time.Minute

// Seams for agy idle-pane delivery: tests must never type into a real pane.
var (
	trailFYIOsa    = osaOutput
	trailFYIPaneOf = func(pid int) string { return servePaneOf(pid) }
)

type trailFYIDeps struct {
	Lookup   func(sessionID string) (liveSession, bool)
	Send     func(ctx context.Context, target wtfSession, text string) wtfDeliveryResult
	SendLive func(ctx context.Context, s liveSession, text string) wtfDeliveryResult
	Claim    func(sessionID, text string) bool
}

// trailFYIText is the message the session receives: plain text, no escapes,
// with the change's link so the agent can look closer if it cares.
func trailFYIText(u trailUpdate) string {
	text := "FYI from entire-tail, no action needed unless it changes your plan: " + trailLineText(u.State, u.Events, false)
	if u.State.URL != "" {
		text += " " + u.State.URL
	}
	// The tail tracks every trail the transcript names, so some are trails
	// the session only looked at. Let the agent drop those itself.
	sel := u.State.URL
	if sel == "" {
		sel = u.State.Ref.Key()
	}
	text += " (Not a trail you're working on? Run `entire-tail trails ignore " + sel + "` and these stop.)"
	return text
}

// deliverTrailFYI sends one update to the session if it should get it, and
// says what happened. The startup baseline is not news, so it is never sent.
func deliverTrailFYI(ctx context.Context, d trailFYIDeps, sessionID string, u trailUpdate) string {
	if u.Baseline {
		return "baseline"
	}
	if len(u.Events) == 0 {
		return "no events"
	}
	return deliverFYIText(ctx, d, sessionID, trailFYIText(u))
}

// deliverFYIText sends one line of text to the session, once across tails.
// Trail and deploy FYIs both go through it.
func deliverFYIText(ctx context.Context, d trailFYIDeps, sessionID, text string) string {
	s, ok := d.Lookup(sessionID)
	if !ok || (d.SendLive == nil && s.SocketPath == "") {
		return "no session"
	}
	if !d.Claim(sessionID, text) {
		return "duplicate"
	}
	if d.SendLive != nil {
		return d.SendLive(ctx, s, text).State
	}
	target := wtfSession{Agent: AgentClaude, ID: sessionID, Active: true, SocketPath: s.SocketPath}
	return d.Send(ctx, target, text).State
}

func trailFYIQueueDir(home string) string {
	return filepath.Join(home, ".claude", "entire-tail", "trailfyi-queue")
}

func trailFYIQueuePath(home, sessionID string) string {
	if !validSessionID(sessionID) {
		return ""
	}
	return filepath.Join(trailFYIQueueDir(home), sessionID+".jsonl")
}

// enqueueAgyTrailFYI appends one FYI to the session's hook queue file. The
// PreInvocation/PostInvocation hook atomically moves this file aside to drain
// it, so concurrent appends land in a fresh file and are never lost.
func enqueueAgyTrailFYI(home, sessionID, text string) error {
	p := trailFYIQueuePath(home, sessionID)
	if p == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: text})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// sendAgyTrailFYI delivers one FYI to a running agy session: busy sessions go
// through the hook queue (no terminal typing collision); idle sessions in iTerm
// get typed into their exact pane to wake them on CI flips, falling back to the
// hook queue off-iTerm or if the pane send fails.
func sendAgyTrailFYI(home string, s liveSession, text string) wtfDeliveryResult {
	if !s.Busy() && s.PID > 0 {
		if pane := trailFYIPaneOf(s.PID); pane != "" {
			if out, err := trailFYIOsa(typeScript(pane, messageKeys(text), true)); err == nil && out == "ok" {
				return wtfDeliveryResult{State: "sent"}
			}
		}
	}
	if err := enqueueAgyTrailFYI(home, s.SessionID, text); err != nil {
		return wtfDeliveryResult{State: "failed", Error: err.Error()}
	}
	return wtfDeliveryResult{State: "queued"}
}

func trailFYIDir(home string) string {
	return filepath.Join(home, ".claude", "entire-tail", "trailfyi")
}

// claimTrailFYI reports whether this process should send text to the session:
// true unless another tail claimed the same text within the window. The claim
// is a file whose mtime is the claim time.
func claimTrailFYI(dir, sessionID, text string, now time.Time) bool {
	sum := sha256.Sum256([]byte(sessionID + "\x00" + text))
	path := filepath.Join(dir, hex.EncodeToString(sum[:12]))
	if fi, err := os.Stat(path); err == nil {
		if now.Sub(fi.ModTime()) < trailFYIDedupWindow {
			return false
		}
		_ = os.Remove(path)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false // another tail got there first
	}
	f.Close()
	_ = os.Chtimes(path, now, now)
	pruneTrailFYIClaims(dir, now)
	return true
}

func pruneTrailFYIClaims(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > 24*time.Hour {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// startTrailFYI runs trail deliveries off the render goroutine. The baseline
// and an update without events are not news and are never queued.
func startTrailFYI(ctx context.Context, d trailFYIDeps) func(sessionID string, u trailUpdate) {
	send := startFYISender(ctx, d)
	return func(sessionID string, u trailUpdate) {
		if u.Baseline || len(u.Events) == 0 {
			return
		}
		send(sessionID, trailFYIText(u))
	}
}

// startFYISender runs deliveries off the render goroutine: a send waits up to
// two seconds for Claude's receipt. A full queue drops the FYI rather than block.
func startFYISender(ctx context.Context, d trailFYIDeps) func(sessionID, text string) {
	type job struct{ id, text string }
	jobs := make(chan job, 16)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case j := <-jobs:
				sendCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				deliverFYIText(sendCtx, d, j.id, j.text)
				cancel()
			}
		}
	}()
	return func(sessionID, text string) {
		select {
		case jobs <- job{sessionID, text}:
		default:
		}
	}
}

func defaultTrailFYIDepsFor(home string, agent Agent) trailFYIDeps {
	if agent == AgentAgy {
		return defaultAgyTrailFYIDeps(home)
	}
	return defaultTrailFYIDeps(home)
}

func defaultAgyTrailFYIDeps(home string) trailFYIDeps {
	return trailFYIDeps{
		Lookup: func(id string) (liveSession, bool) {
			for _, s := range collectLiveAgySessions(home) {
				if s.SessionID == id {
					return s, true
				}
			}
			return liveSession{}, false
		},
		SendLive: func(_ context.Context, s liveSession, text string) wtfDeliveryResult {
			return sendAgyTrailFYI(home, s, text)
		},
		Claim: func(id, text string) bool {
			return claimTrailFYI(trailFYIDir(home), id, text, time.Now())
		},
	}
}

func defaultTrailFYIDeps(home string) trailFYIDeps {
	return trailFYIDeps{
		Lookup: func(id string) (liveSession, bool) {
			for _, s := range collectLiveSessions(liveRoots(home), liveAlive) {
				if s.SessionID == id {
					return s, true
				}
			}
			return liveSession{}, false
		},
		Send: sendClaudeWarning,
		Claim: func(id, text string) bool {
			return claimTrailFYI(trailFYIDir(home), id, text, time.Now())
		},
	}
}
