package main

import (
	"bufio"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	contOld = "aaaaaaaa-0000-0000-0000-0000000000a1"
	contNew = "aaaaaaaa-0000-0000-0000-0000000000b2"
)

func TestStreamFollowClear(t *testing.T) {
	f := &streamFollow{id: contOld}
	exists := func(id string) string {
		if id == contNew {
			return "/p/new.jsonl"
		}
		return ""
	}
	// While the session is ours, its pid is pinned and nothing is reported.
	if got := f.check("", []liveSession{{SessionID: contOld, PID: 42}}, exists); got != "" || f.hostPID != 42 {
		t.Fatalf("got %q pid %d", got, f.hostPID)
	}
	// Another claude flipping ids is not ours.
	if got := f.check("", []liveSession{{SessionID: contOld, PID: 42}, {SessionID: contNew, PID: 7}}, exists); got != "" {
		t.Errorf("adopted another process's session %q", got)
	}
	// A /clear: same pid, new id, but no transcript yet: wait.
	if got := f.check("", []liveSession{{SessionID: contNew, PID: 42}}, func(string) string { return "" }); got != "" {
		t.Errorf("continued before the new transcript exists")
	}
	if got := f.check("", []liveSession{{SessionID: contNew, PID: 42}}, exists); got != contNew {
		t.Errorf("got %q, want the cleared-into session", got)
	}
}

func TestStreamFollowFork(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, contOld+".jsonl")
	os.WriteFile(old, []byte(`{"type":"user"}`+"\n"), 0o644)
	child := `{"type":"worktree-state","worktreeSession":{"sessionId":"` + contOld + `"}}` + "\n"
	os.WriteFile(filepath.Join(dir, contNew+".jsonl"), []byte(child), 0o644)
	f := &streamFollow{id: contOld}
	if got := f.check(old, nil, func(string) string { return "" }); got != contNew {
		t.Errorf("fork child = %q", got)
	}
}

// The stream ends with a continued event once the session is cleared into a
// new one.
func TestServeStreamContinued(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, contOld+".jsonl")
	os.WriteFile(oldPath, []byte(`{"type":"user","message":{"role":"user","content":"hi"},"timestamp":"2026-01-02T15:04:05Z"}`+"\n"), 0o644)
	s, ts := testServer(t, oldPath)
	cleared := make(chan struct{})
	s.pathOf = func(id string) string {
		switch id {
		case contOld:
			return oldPath
		case contNew:
			return "/p/new.jsonl"
		}
		return ""
	}
	s.live = func() []liveSession {
		select {
		case <-cleared:
			return []liveSession{{SessionID: contNew, PID: 42}}
		default:
			return []liveSession{{SessionID: contOld, PID: 42}}
		}
	}
	req, _ := http.NewRequest("GET", ts.URL+"/v1/sessions/"+contOld+"/stream?offset=0", nil)
	req.Header.Set(serveSecretHdr, testSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	go func() { time.Sleep(300 * time.Millisecond); close(cleared) }()

	sc := bufio.NewScanner(resp.Body)
	deadline := time.After(5 * time.Second)
	lines := make(chan string)
	go func() {
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	var sawEvent bool
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				if !sawEvent {
					t.Fatal("stream ended without a continued event")
				}
				return
			}
			if l == "event: continued" {
				sawEvent = true
			}
			if sawEvent && strings.HasPrefix(l, "data: ") && !strings.Contains(l, contNew) {
				t.Errorf("continued data = %s", l)
			}
		case <-deadline:
			t.Fatal("timed out waiting for continued")
		}
	}
}
