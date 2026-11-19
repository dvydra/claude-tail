package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fyiUpdate() trailUpdate {
	return trailUpdate{
		State: changeState{
			Ref:           trailRef{Kind: trailRefChange, Forge: "et", Project: "dvydra", Repo: "k3s-config", Number: 10},
			ProjectNumber: 32,
			URL:           "https://entire.io/et/dvydra/k3s-config/trails/10",
			ProjectURL:    "https://entire.io/et/dvydra/-/trails/32",
		},
		Events: []trailEvent{{Text: "CI failed", Sev: trailSevBad}},
	}
}

func TestTrailFYIText(t *testing.T) {
	got := trailFYIText(fyiUpdate())
	for _, want := range []string{"FYI from entire-tail", "no action needed", "k3s-config/10", "P32", "CI failed", "https://entire.io/et/dvydra/k3s-config/trails/10", "entire-tail trails ignore https://entire.io/et/dvydra/k3s-config/trails/10"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("escape sequence in %q", got)
	}
}

type fyiHarness struct {
	sessions map[string]liveSession
	sent     []string
	claimed  map[string]bool
}

func (h *fyiHarness) deps() trailFYIDeps {
	return trailFYIDeps{
		Lookup: func(id string) (liveSession, bool) { s, ok := h.sessions[id]; return s, ok },
		Send: func(_ context.Context, target wtfSession, text string) wtfDeliveryResult {
			h.sent = append(h.sent, target.ID+"|"+target.SocketPath+"|"+text)
			return wtfDeliveryResult{State: "sent"}
		},
		Claim: func(id, text string) bool {
			k := id + "|" + text
			if h.claimed[k] {
				return false
			}
			h.claimed[k] = true
			return true
		},
	}
}

func TestDeliverTrailFYI(t *testing.T) {
	h := &fyiHarness{
		sessions: map[string]liveSession{
			"busy": {SessionID: "busy", PID: 1, Status: "busy", SocketPath: "/s/busy.sock"},
			"idle": {SessionID: "idle", PID: 2, Status: "idle", SocketPath: "/s/idle.sock"},
		},
		claimed: map[string]bool{},
	}
	ctx := context.Background()
	base := fyiUpdate()
	base.Baseline = true
	cases := []struct {
		id   string
		u    trailUpdate
		want string
	}{
		{"busy", base, "baseline"},
		{"gone", fyiUpdate(), "no session"},
		{"busy", trailUpdate{State: fyiUpdate().State}, "no events"},
		{"busy", fyiUpdate(), "sent"},
		{"busy", fyiUpdate(), "duplicate"},
		{"idle", fyiUpdate(), "sent"},
	}
	for i, c := range cases {
		if got := deliverTrailFYI(ctx, h.deps(), c.id, c.u); got != c.want {
			t.Fatalf("case %d (%s): got %q want %q", i, c.id, got, c.want)
		}
	}
	if len(h.sent) != 2 || !strings.HasPrefix(h.sent[0], "busy|/s/busy.sock|FYI from entire-tail") || !strings.HasPrefix(h.sent[1], "idle|/s/idle.sock|") {
		t.Fatalf("sent: %q", h.sent)
	}
}

// Two tails on one session must not both send the same FYI; a later repeat of
// the same text (CI red again after going green) is news and goes through.
func TestTrailFYIClaim(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	claim := func(at time.Time, text string) bool { return claimTrailFYI(dir, "s1", text, at) }
	if !claim(now, "a") {
		t.Fatal("first claim refused")
	}
	if claim(now.Add(time.Minute), "a") {
		t.Fatal("second tail claimed the same FYI")
	}
	if !claim(now.Add(time.Minute), "b") {
		t.Fatal("different text refused")
	}
	if !claim(now.Add(trailFYIDedupWindow+time.Second), "a") {
		t.Fatal("repeat after the window refused")
	}
	if names, _ := os.ReadDir(dir); len(names) != 2 {
		t.Fatalf("claim files: %d", len(names))
	}
}

func TestSendAgyTrailFYIHybrid(t *testing.T) {
	home := t.TempDir()
	id := "435011e5-7b1f-4d38-a8c7-e50cb1e58b6a"

	var typed []string
	prevOsa, prevPane := trailFYIOsa, trailFYIPaneOf
	t.Cleanup(func() {
		trailFYIOsa = prevOsa
		trailFYIPaneOf = prevPane
	})
	trailFYIPaneOf = func(pid int) string {
		if pid == 42 {
			return "PANE-UUID-1"
		}
		return ""
	}
	trailFYIOsa = func(script string) (string, error) {
		typed = append(typed, script)
		return "ok", nil
	}

	// 1. Busy agy → queues for PreInvocation/PostInvocation hook; never types into pane.
	res := sendAgyTrailFYI(home, liveSession{Agent: AgentAgy, SessionID: id, PID: 42, Status: "busy"}, "FYI busy news")
	if res.State != "queued" || len(typed) != 0 {
		t.Fatalf("busy send: res=%+v typed=%d", res, len(typed))
	}
	q := trailFYIQueuePath(home, id)
	b, err := os.ReadFile(q)
	if err != nil || !strings.Contains(string(b), "FYI busy news") {
		t.Fatalf("queue file missing text: err=%v body=%q", err, string(b))
	}

	// 2. Idle agy in iTerm → types directly into its exact pane.
	res = sendAgyTrailFYI(home, liveSession{Agent: AgentAgy, SessionID: id, PID: 42, Status: "idle"}, "FYI idle news")
	if res.State != "sent" || len(typed) != 1 || !strings.Contains(typed[0], "PANE-UUID-1") || !strings.Contains(typed[0], "FYI idle news") {
		t.Fatalf("idle iTerm send: res=%+v typed=%v", res, typed)
	}

	// 3. Idle agy off iTerm (no pane) → falls back to hook queue.
	res = sendAgyTrailFYI(home, liveSession{Agent: AgentAgy, SessionID: id, PID: 99, Status: "idle"}, "FYI off-iterm")
	if res.State != "queued" {
		t.Fatalf("idle off-iterm send: res=%+v", res)
	}

	// 4. End-to-end hook drain script test (when jq is available).
	if _, err := exec.LookPath("jq"); err == nil {
		script := filepath.Join(home, "pending.sh")
		if err := os.WriteFile(script, pendingHookScript, 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", script, "agy-fyi-drain")
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader(`{"conversationId":"` + id + `"}`)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("agy-fyi-drain failed: %v", err)
		}
		var resp struct {
			InjectSteps []struct {
				SystemMessage struct {
					SystemMessage string `json:"systemMessage"`
				} `json:"systemMessage"`
			} `json:"injectSteps"`
		}
		if err := json.Unmarshal(out, &resp); err != nil {
			t.Fatalf("bad drain JSON %q: %v", string(out), err)
		}
		if len(resp.InjectSteps) != 2 || resp.InjectSteps[0].SystemMessage.SystemMessage != "FYI busy news" || resp.InjectSteps[1].SystemMessage.SystemMessage != "FYI off-iterm" {
			t.Fatalf("unexpected injectSteps: %+v", resp.InjectSteps)
		}
		// Queue must be drained; second invocation returns {}.
		cmd2 := exec.Command("bash", script, "agy-fyi-drain")
		cmd2.Env = append(os.Environ(), "HOME="+home)
		cmd2.Stdin = strings.NewReader(`{"conversationId":"` + id + `"}`)
		out2, err := cmd2.Output()
		if err != nil || strings.TrimSpace(string(out2)) != "{}" {
			t.Fatalf("second drain want {}, got %q err=%v", string(out2), err)
		}
	}
}
