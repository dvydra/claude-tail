package main

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubOsa records every script instead of running osascript, and answers
// with reply.
func stubOsa(t *testing.T, reply string) *[]string {
	t.Helper()
	var scripts []string
	old := serveOsa
	serveOsa = func(s string) (string, error) { scripts = append(scripts, s); return reply, nil }
	t.Cleanup(func() { serveOsa = old })
	return &scripts
}

func post(t *testing.T, url, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set(serveSecretHdr, testSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestMessageKeys(t *testing.T) {
	if got := string(messageKeys("hello\x1b[A\x03 world\n")); got != "hello[A world" {
		t.Errorf("single line = %q", got)
	}
	if got := string(messageKeys("a\nb")); got != pasteStart+"a\nb"+pasteEnd {
		t.Errorf("multi line = %q", got)
	}
}

func TestTypeScript(t *testing.T) {
	s := typeScript("P1", []byte("hi"), true)
	for _, want := range []string{`(id of s) is "P1"`, `write text ("hi") newline NO`, "delay 0.2", "(character id 13)"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	if s := typeScript("P1", []byte{0x1b}, false); strings.Contains(s, "character id 13") || !strings.Contains(s, "character id 27") {
		t.Errorf("interrupt script:\n%s", s)
	}
}

func TestServeSendAnswerInterrupt(t *testing.T) {
	_, ts := testServer(t, "")
	scripts := stubOsa(t, "ok")
	base := ts.URL + "/v1/sessions/" + testSID

	if code, _ := post(t, base+"/send", `{"text":"do the thing"}`); code != 200 {
		t.Fatalf("send: %d", code)
	}
	if code, _ := post(t, base+"/answer", `{"option":2}`); code != 200 {
		t.Fatalf("answer: %d", code)
	}
	if code, _ := post(t, base+"/interrupt", ``); code != 200 {
		t.Fatalf("interrupt: %d", code)
	}
	if len(*scripts) != 3 {
		t.Fatalf("ran %d scripts", len(*scripts))
	}
	if !strings.Contains((*scripts)[0], `"do the thing"`) || !strings.Contains((*scripts)[0], "PANE-UUID") {
		t.Errorf("send script:\n%s", (*scripts)[0])
	}
	if !strings.Contains((*scripts)[1], `write text ("2") newline NO`) || strings.Contains((*scripts)[1], "character id 13") {
		t.Errorf("answer script:\n%s", (*scripts)[1])
	}

	for body, want := range map[string]int{`{"text":""}`: 400, `{"text":"\u001b"}`: 400, `nope`: 400} {
		if code, _ := post(t, base+"/send", body); code != want {
			t.Errorf("send %s: %d, want %d", body, code, want)
		}
	}
	for _, body := range []string{`{"option":0}`, `{"option":10}`} {
		if code, _ := post(t, base+"/answer", body); code != 400 {
			t.Errorf("answer %s: %d, want 400", body, code)
		}
	}
	if code, _ := post(t, ts.URL+"/v1/sessions/bbbbbbbb-0000-0000-0000-000000000001/send", `{"text":"x"}`); code != 404 {
		t.Errorf("not running: %d, want 404", code)
	}
	if len(*scripts) != 3 {
		t.Errorf("a refused request ran osascript")
	}
}

func TestServeSendRefusesOutsideITermAndClosedPane(t *testing.T) {
	s, ts := testServer(t, "")
	stubOsa(t, "gone")
	if code, _ := post(t, ts.URL+"/v1/sessions/"+testSID+"/send", `{"text":"x"}`); code != 409 {
		t.Errorf("closed pane: %d, want 409", code)
	}
	s.paneOf = func(int) string { return "" }
	if code, _ := post(t, ts.URL+"/v1/sessions/"+testSID+"/send", `{"text":"x"}`); code != 409 {
		t.Errorf("not in iTerm: %d, want 409", code)
	}
}

func TestPhoneTabScript(t *testing.T) {
	s := phoneTabScript("/bin/zsh", 0, "A", "B", "C")
	if strings.Contains(s, "window id") || !strings.Contains(s, "create window with default profile") {
		t.Errorf("no window yet:\n%s", s)
	}
	s = phoneTabScript("/bin/zsh", 77, "A", "B", "C")
	for _, want := range []string{"set w to window id 77", "create tab with default profile", "split vertically", "split horizontally", "return id of w"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
}

func TestServeNewSession(t *testing.T) {
	s, ts := testServer(t, "")
	dir := t.TempDir()
	s.folders = func(int64) []apiFolder { return []apiFolder{{Name: "x/y", Dir: dir}} }
	scripts := stubOsa(t, "42")

	if code, _ := post(t, ts.URL+"/v1/sessions", `{"folder":"/etc"}`); code != 400 {
		t.Errorf("unknown folder: %d, want 400", code)
	}
	if code, _ := post(t, ts.URL+"/v1/sessions", `{"folder":"`+dir+`","account":"boss"}`); code != 400 {
		t.Errorf("bad account: %d, want 400", code)
	}
	code, body := post(t, ts.URL+"/v1/sessions", `{"folder":"`+dir+`","prompt":"it's here"}`)
	if code != 200 || !strings.Contains(body, "cccccccc-0000-0000-0000-000000000009") {
		t.Fatalf("new: %d %s", code, body)
	}
	if len(*scripts) != 1 {
		t.Fatalf("ran %d scripts", len(*scripts))
	}
	sc := (*scripts)[0]
	for _, want := range []string{"--session-id", "--follow-session", "it’s here"} {
		if !strings.Contains(sc, want) {
			t.Errorf("missing %q in\n%s", want, sc)
		}
	}
	if got := readPhoneWindow(s.home); got != "42" {
		t.Errorf("phone window = %q, want 42", got)
	}
	// The next launch reuses that window.
	post(t, ts.URL+"/v1/sessions", `{"folder":"`+dir+`"}`)
	if !strings.Contains((*scripts)[1], "window id 42") {
		t.Errorf("second launch did not target window 42")
	}
}

func TestServeResume(t *testing.T) {
	s, ts := testServer(t, "")
	stubOsa(t, "1")
	if code, _ := post(t, ts.URL+"/v1/sessions/"+testSID+"/resume", ``); code != 409 {
		t.Errorf("running session: %d, want 409", code)
	}
	s.live = func() []liveSession { return nil }
	if code, _ := post(t, ts.URL+"/v1/sessions/bbbbbbbb-0000-0000-0000-000000000001/resume", ``); code != 404 {
		t.Errorf("unknown session: %d, want 404", code)
	}
}

// A second resume of the same session before the first claude has registered
// (a double tap) must not launch a second claude on the same transcript.
func TestServeResumeTwiceLaunchesOnce(t *testing.T) {
	dir := t.TempDir()
	tr := filepath.Join(t.TempDir(), testSID+".jsonl")
	line := `{"type":"user","cwd":"` + dir + `","sessionId":"` + testSID + `","message":{"role":"user","content":"hi"}}` + "\n"
	if err := os.WriteFile(tr, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	s, ts := testServer(t, tr)
	s.live = func() []liveSession { return nil }
	scripts := stubOsa(t, "1")
	url := ts.URL + "/v1/sessions/" + testSID + "/resume"
	if code, body := post(t, url, ``); code != 200 {
		t.Fatalf("first resume: %d %s", code, body)
	}
	if code, _ := post(t, url, ``); code != 409 {
		t.Errorf("second resume: %d, want 409", code)
	}
	if len(*scripts) != 1 {
		t.Errorf("launches = %d, want 1", len(*scripts))
	}
}

func TestServeOpenThreadRegisters(t *testing.T) {
	s, ts := testServer(t, "")
	s.live = func() []liveSession { return nil }
	wt := t.TempDir()
	s.threads = func() ([]thread, map[string]string) {
		return []thread{{Meta: threadMeta{Slug: "phone", Name: "Phone", Status: threadOpen,
			Claims: []threadClaim{{Kind: "worktree", Path: wt}}}}}, nil
	}
	var registered []string
	s.register = func(slug, id string) error { registered = append(registered, slug+"="+id); return nil }
	scripts := stubOsa(t, "3")

	if code, _ := post(t, ts.URL+"/v1/threads/nope/open", ``); code != 404 {
		t.Errorf("unknown thread: %d", code)
	}
	if code, _ := post(t, ts.URL+"/v1/threads/..%2Fx/open", ``); code < 400 {
		t.Errorf("bad slug: %d", code)
	}
	code, body := post(t, ts.URL+"/v1/threads/phone/open", ``)
	if code != 200 {
		t.Fatalf("open: %d %s", code, body)
	}
	if len(registered) != 1 || registered[0] != "phone=cccccccc-0000-0000-0000-000000000009" {
		t.Errorf("registered %v", registered)
	}
	if !strings.Contains((*scripts)[len(*scripts)-1], wt) {
		t.Errorf("launch is not in the claimed worktree")
	}
}

func TestServePlistCarriesPath(t *testing.T) {
	p := serveAgentPlist("/b/entire-tail", 1, "/l", "/a&b:/usr/bin")
	if !strings.Contains(p, "<key>PATH</key><string>/a&amp;b:/usr/bin</string>") {
		t.Errorf("plist:\n%s", p)
	}
}

func TestPhoneWindowFileSurvivesBadContent(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(serveDir(home), 0o700)
	os.WriteFile(filepath.Join(serveDir(home), "phone-window"), []byte("junk"), 0o600)
	scripts := stubOsa(t, "")
	if _, err := terminal.OpenTabInWindow(readPhoneWindow(home), restoreTab{Agent: "a", Tail: "b", Shell: "c"}); err != nil {
		t.Fatal(err)
	}
	if len(*scripts) != 1 || strings.Contains((*scripts)[0], "window id") {
		t.Errorf("junk window id should read as none:\n%v", *scripts)
	}
	_ = bytes.MinRead
}
