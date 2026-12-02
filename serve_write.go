package main

// serve_write.go is the write half of `entire-tail serve`: typing into a
// session's iTerm pane (send, answer, interrupt) and opening new workspace
// tabs (new session, resume, open a thread fresh) in one dedicated "phone"
// iTerm window. Nothing types into a pane we didn't find through the session's
// own claude process, and nothing launches outside a folder the tree knows.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	serveMaxText = 32 * 1024
	// bracketed paste, so a multi-line message arrives as one message rather
	// than one submitted line per newline
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// Seams: tests must never type into a real pane or open real tabs.
var (
	servePaneOf = func(pid int) string { return terminal.PaneOf(psPaneRef(pid)) }
)

// messageKeys is what typing text into Claude's prompt takes. Control bytes
// other than newline and tab are dropped, so a message can't smuggle in an
// Esc or a Ctrl-C.
func messageKeys(text string) []byte {
	var clean strings.Builder
	for _, r := range text {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
			continue
		}
		clean.WriteRune(r)
	}
	s := strings.TrimRight(clean.String(), "\n")
	if strings.ContainsRune(s, '\n') {
		return []byte(pasteStart + s + pasteEnd)
	}
	return []byte(s)
}

func phoneWindowPath(home string) string { return serveDir(home) + "/phone-window" }

func readPhoneWindow(home string) string {
	b, err := os.ReadFile(phoneWindowPath(home))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// openPhoneTab runs the launch and remembers the window it landed in.
func (s *server) openPhoneTab(w workspaceLaunch) error {
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	id, err := terminal.OpenTabInWindow(readPhoneWindow(s.home), restoreTab{Agent: w.Agent, Tail: w.Tail, Shell: w.Shell})
	if err != nil {
		return err
	}
	if id != "" {
		_ = atomicWrite(phoneWindowPath(s.home), []byte(id+"\n"))
	}
	return nil
}

// --- request plumbing ---

type httpError struct {
	code int
	msg  string
}

func (e httpError) Error() string { return e.msg }

func fail(w http.ResponseWriter, err error) {
	var he httpError
	if errors.As(err, &he) {
		http.Error(w, he.msg, he.code)
		return
	}
	http.Error(w, err.Error(), http.StatusBadGateway)
}

func decodeBody(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, serveMaxText+4096))
	if err := dec.Decode(v); err != nil {
		return httpError{http.StatusBadRequest, "bad JSON body"}
	}
	return nil
}

// runningPane finds the iTerm pane of a running session, by its claude
// process. A session not running, or running outside iTerm, has none.
func (s *server) runningPane(id string) (string, error) {
	if !validSessionID(id) {
		return "", httpError{http.StatusBadRequest, "bad session id"}
	}
	for _, l := range s.live() {
		if l.SessionID != id {
			continue
		}
		if pane := s.paneOf(l.PID); pane != "" {
			return pane, nil
		}
		return "", httpError{http.StatusConflict, "that session is not running in iTerm"}
	}
	return "", httpError{http.StatusNotFound, "that session is not running"}
}

func (s *server) typeInto(id string, keys []byte, submit bool) error {
	pane, err := s.runningPane(id)
	if err != nil {
		return err
	}
	ok, err := terminal.Type(pane, keys, submit)
	if err != nil {
		return err
	}
	if !ok {
		return httpError{http.StatusConflict, "that session's pane has closed"}
	}
	return nil
}

func (s *server) send(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeBody(r, &body); err != nil {
		fail(w, err)
		return
	}
	keys := messageKeys(body.Text)
	if len(keys) == 0 || len(keys) > serveMaxText {
		fail(w, httpError{http.StatusBadRequest, "text must be 1 to 32768 bytes"})
		return
	}
	if err := s.typeInto(r.PathValue("id"), keys, true); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// answer picks an option in a question card or permission prompt. Both are
// numbered menus in Claude Code, so the option's digit is the key.
func (s *server) answer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Option int `json:"option"`
	}
	if err := decodeBody(r, &body); err != nil {
		fail(w, err)
		return
	}
	if body.Option < 1 || body.Option > 9 {
		fail(w, httpError{http.StatusBadRequest, "option must be 1 to 9"})
		return
	}
	if err := s.typeInto(r.PathValue("id"), []byte{byte('0' + body.Option)}, false); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *server) interrupt(w http.ResponseWriter, r *http.Request) {
	if err := s.typeInto(r.PathValue("id"), []byte{0x1b}, false); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// launchEnv is the account and tap prefixes for an existing session id.
func (s *server) launchEnv(agent, id string) (acct, tap, cwd string) {
	if agent == "amp" {
		return "", "", ""
	}
	if agent == "agy" {
		return "", "", agyCwdForID(agyRoot(s.home), id)
	}
	p := s.pathOf(id)
	if agySessionIDFromPath(p) != "" {
		return "", "", agyCwdForID(agyRoot(s.home), id)
	}
	prof := profileByName(s.home, profileForPath(s.home, p))
	if p != "" {
		cwd = workspaceCwd(p)
	}
	return accountEnvPrefix(prof), tapEnvPrefix(tapBaseURL(s.home)), cwd
}

// newSession starts a fresh session in a folder from the tree's list. A free
// path is refused: the phone picks from what the Mac already knows.
func (s *server) newSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Folder  string `json:"folder"`
		Account string `json:"account"`
		Agent   string `json:"agent"`
		Prompt  string `json:"prompt"`
	}
	if err := decodeBody(r, &body); err != nil {
		fail(w, err)
		return
	}
	known := false
	for _, f := range s.folderList() {
		if f.Dir == body.Folder {
			known = true
			break
		}
	}
	if !known || !isDir(body.Folder) {
		fail(w, httpError{http.StatusBadRequest, "folder is not one of /v1/folders"})
		return
	}
	if len(body.Prompt) > serveMaxText {
		fail(w, httpError{http.StatusBadRequest, "prompt too long"})
		return
	}
	if body.Agent == string(AgentAgy) {
		ws := agyWorkspaceLaunch(body.Folder, "", s.self(), paneBin("agy"), false)
		if err := s.openPhoneTab(ws); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "id": ""})
		return
	}
	var prof claudeProfile
	switch body.Account {
	case "", "work":
		prof = profileByName(s.home, "")
	case personalProfile:
		prof = profileByName(s.home, personalProfile)
	default:
		fail(w, httpError{http.StatusBadRequest, "account must be work or personal"})
		return
	}
	id := s.newID()
	bin := s.claudeBin()
	ws := newWorkspaceLaunch(body.Folder, s.self(), id, bin, accountEnvPrefix(prof), tapEnvPrefix(tapBaseURL(s.home)), false, strings.TrimSpace(body.Prompt))
	if err := s.openPhoneTab(ws); err != nil {
		fail(w, err)
		return
	}
	if !pinsSessionID(bin) {
		id = "" // a wrapper drops --session-id, so the minted id is not the real one
	}
	writeJSON(w, map[string]any{"ok": true, "id": id})
}

func (s *server) resume(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validSessionID(id) {
		fail(w, httpError{http.StatusBadRequest, "bad session id"})
		return
	}
	for _, l := range s.live() {
		if l.SessionID == id {
			fail(w, httpError{http.StatusConflict, "that session is already running"})
			return
		}
	}
	p := s.pathOf(id)
	if p == "" {
		fail(w, httpError{http.StatusNotFound, "no transcript for that session"})
		return
	}
	isAgy := agySessionIDFromPath(p) != ""
	agent := "claude"
	if isAgy {
		agent = "agy"
	}
	acct, tap, cwd := s.launchEnv(agent, id)
	if cwd == "" || !isDir(cwd) {
		fail(w, httpError{http.StatusConflict, "that session's folder is gone"})
		return
	}
	if !s.claimResume(id) {
		fail(w, httpError{http.StatusConflict, "that session is already being resumed"})
		return
	}
	var ws workspaceLaunch
	if isAgy {
		ws = agyWorkspaceLaunch(cwd, id, s.self(), paneBin("agy"), false)
	} else {
		ws = resumeWorkspaceLaunch(cwd, id, s.self(), s.claudeBin(), acct, tap)
	}
	if err := s.openPhoneTab(ws); err != nil {
		s.releaseResume(id)
		fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "id": id})
}

// resumeHold is how long a resume blocks another of the same session: long
// enough for the new claude to show up in the registry.
const resumeHold = 30 * time.Second

func (s *server) claimResume(id string) bool {
	s.resumeMu.Lock()
	defer s.resumeMu.Unlock()
	now := s.now()
	if t, ok := s.resumedAt[id]; ok && now.Sub(t) < resumeHold {
		return false
	}
	if s.resumedAt == nil {
		s.resumedAt = map[string]time.Time{}
	}
	for k, t := range s.resumedAt {
		if now.Sub(t) >= resumeHold {
			delete(s.resumedAt, k)
		}
	}
	s.resumedAt[id] = now
	return true
}

func (s *server) releaseResume(id string) {
	s.resumeMu.Lock()
	defer s.resumeMu.Unlock()
	delete(s.resumedAt, id)
}

// openThread starts a fresh session on a thread, the same as ⏎ in the
// threads view: threadFreshTarget's folder and account, threadReassessPrompt,
// and the session registered on the thread once its tab exists.
func (s *server) openThread(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if validThreadSlug(slug) != nil {
		fail(w, httpError{http.StatusBadRequest, "bad thread slug"})
		return
	}
	threads, _ := s.threads()
	var t *thread
	for i := range threads {
		if threads[i].Meta.Slug == slug {
			t = &threads[i]
		}
	}
	if t == nil || t.Meta.Status == threadClosed {
		fail(w, httpError{http.StatusNotFound, "no open thread by that name"})
		return
	}
	live := s.live()
	if l := runningFor(*t, live); l != nil {
		fail(w, httpError{http.StatusConflict, "already running in " + l.Cwd})
		return
	}
	if l, _ := agentInWorktree(*t, live, isDir); l != nil {
		fail(w, httpError{http.StatusConflict, "an agent is already in its worktree"})
		return
	}
	id := s.newID()
	cwd, acct, tap := threadFreshTarget(*t, s.launchEnv, id)
	if cwd == "" {
		fail(w, httpError{http.StatusConflict, "no working directory recorded"})
		return
	}
	bin := s.claudeBin()
	ws := newWorkspaceLaunch(cwd, s.self(), id, bin, acct, tap, false, threadReassessPrompt(*t))
	if err := s.openPhoneTab(ws); err != nil {
		fail(w, err)
		return
	}
	if !pinsSessionID(bin) {
		writeJSON(w, map[string]any{"ok": true, "id": ""})
		return
	}
	if err := s.register(slug, id); err != nil {
		writeJSON(w, map[string]any{"ok": true, "id": id, "warning": "opened, but could not record the session on the thread: " + err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "id": id})
}
