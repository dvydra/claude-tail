package main

// serve.go is `entire-tail serve`: the HTTP API the phone app talks to. The
// phone reaches it through tail.drjelly.org (Traefik + Pocket ID), where Caddy
// adds the shared secret this server checks; it never sees the user's login.
// See docs/superpowers/specs/2026-11-13-phone-companion-design.md.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	serveDefaultPort = 47392
	serveSecretHdr   = "X-Entire-Tail-Secret"
	serveAgentLabel  = "io.entire.entire-tail.serve"
	servePageLimit   = 200
	serveMaxLimit    = 2000
)

func serveDir(home string) string        { return filepath.Join(home, ".claude", "entire-tail", "serve") }
func serveSecretPath(home string) string { return filepath.Join(serveDir(home), "secret") }
func serveStatePath(home string, port int) string {
	return filepath.Join(serveDir(home), "daemon-"+strconv.Itoa(port)+".json")
}
func serveLogPath(home string) string { return filepath.Join(serveDir(home), "daemon.log") }
func serveAgentPath(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", serveAgentLabel+".plist")
}

// loadOrCreateSecret returns the shared secret, minting it on first use. The
// file is 0600: anyone holding it can drive the agents on this Mac.
func loadOrCreateSecret(home string) (string, error) {
	if b, err := os.ReadFile(serveSecretPath(home)); err == nil {
		if s := strings.TrimSpace(string(b)); len(s) >= 32 {
			return s, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	s := hex.EncodeToString(buf)
	if err := os.MkdirAll(serveDir(home), 0o700); err != nil {
		return "", err
	}
	if err := atomicWrite(serveSecretPath(home), []byte(s+"\n")); err != nil {
		return "", err
	}
	if err := os.Chmod(serveSecretPath(home), 0o600); err != nil {
		return "", err
	}
	return s, nil
}

// server holds what the handlers share. The IO it does goes through the
// function fields, so tests run it against fixtures.
type server struct {
	home   string
	secret string
	cache  *recordCache
	loc    *time.Location
	now    func() time.Time

	live    func() []liveSession
	recent  func(now int64) []treeSession
	threads func() ([]thread, map[string]string)
	// prompt is what a session is blocked on (a permission or a question), or
	// nil. Its presence is also what makes a running session "needs you".
	prompt   func(id string) *apiPrompt
	folders  func(now int64) []apiFolder
	pathOf   func(id string) string
	poll     time.Duration
	foldMu   sync.Mutex
	foldAt   time.Time
	foldList []apiFolder
	foldBusy bool

	// finding (serve_info.go)
	search    func(query string, localOnly bool) []apiSearchHit
	summarize func(path string) (aiSummary, error)
	sums      summaryCache
	repoMu    sync.Mutex
	repoCache map[string]string

	// trails (serve_trails.go). trailRun is nil when `entire` isn't on PATH.
	trailMu        sync.Mutex
	trailBy        map[string]*sessionTrails
	trailRun       wtfCommandRunner
	trailWatch     trailWatchFunc // nil in tests: poll only
	loadTrails     func() (trailsCatalog, error)
	trailsCollect  func(ctx context.Context) error
	trailsScanning bool

	tabs tabColors // serve_tabcolor.go

	// write side (serve_write.go)
	launchMu sync.Mutex
	// resumedAt is when each session was last resumed from here. A resumed
	// claude takes seconds to appear in the registry, so the live check alone
	// let a double tap start two claudes on one transcript.
	resumeMu  sync.Mutex
	resumedAt map[string]time.Time
	paneOf    func(pid int) string
	newID     func() string
	self      func() string
	claudeBin func() string
	register  func(slug, id string) error
}

type apiFolder struct {
	Name    string `json:"name"`
	Dir     string `json:"dir"`
	Updated int64  `json:"updated"`
}

func newServer(home, secret string, getenv func(string) string) *server {
	s := &server{
		home: home, secret: secret, loc: time.Local, now: time.Now, poll: 500 * time.Millisecond,
	}
	s.cache = newRecordCache(s.loc)
	s.live = func() []liveSession {
		l, _ := buildLiveSessions(home)
		return append(l, collectLiveAgySessions(home)...)
	}
	s.recent = func(now int64) []treeSession {
		var out []treeSession
		for _, f := range buildClaudeTree(home, home, 2, now, nil).Folders {
			for _, ss := range f.Sessions {
				if ss.cwd == "" {
					ss.cwd = f.Cwd
				}
				out = append(out, ss)
			}
		}
		for _, f := range buildAgyTree(home, home, 2, now, false).Folders {
			for _, ss := range f.Sessions {
				if ss.cwd == "" {
					ss.cwd = f.Dir
				}
				out = append(out, ss)
			}
		}
		return out
	}
	s.threads = func() ([]thread, map[string]string) {
		root := threadsRoot(getenv)
		reg, _ := loadRegistry(root)
		return loadThreads(root), reg.Sessions
	}
	s.prompt = func(id string) *apiPrompt { return sessionPrompt(home, id, s.pathOf(id)) }
	s.folders = func(now int64) []apiFolder {
		var out []apiFolder
		for _, f := range buildSessionTree(home, home, 30, now, false, false).Folders {
			if f.Dir == "" {
				continue
			}
			out = append(out, apiFolder{Name: f.Cwd, Dir: f.Dir, Updated: f.Mtime})
		}
		return out
	}
	s.pathOf = func(id string) string { return serveTranscriptPath(home, id) }
	s.search = func(q string, local bool) []apiSearchHit { return searchHits(home, q, local, s.now().Unix()) }
	s.summarize = func(path string) (aiSummary, error) { return aiSummarize(transcriptText(path, home)) }
	if _, err := exec.LookPath("entire"); err == nil {
		s.trailRun = trailExecRun
		s.trailWatch = trailExecWatch
		s.trailsCollect = func(ctx context.Context) error { return runTrailsCollector(ctx, home, trailsScanDeps{}, "phone") }
	}
	s.loadTrails = func() (trailsCatalog, error) { return loadTrails(home) }
	s.paneOf = func(pid int) string { return servePaneOf(pid) }
	s.tabs.run = terminal.TabColors
	s.newID = newSessionID
	s.self = selfPath
	s.claudeBin = func() string {
		return paneBin(resolveClaudeBin(defaultConfig(getenv, loadPrefs(home)), exec.LookPath, io.Discard))
	}
	s.register = func(slug, id string) error { return registerSession(threadsRoot(getenv), slug, "claude", id) }
	return s
}

// serveTranscriptPath finds a Claude or Antigravity session's transcript.
func serveTranscriptPath(home, id string) string {
	if !validSessionID(id) {
		return ""
	}
	var patterns []string
	for _, projects := range claudeProjectsRoots(home) {
		patterns = append(patterns, filepath.Join(projects, "*", id+".jsonl"))
	}
	if p := newestAcross(patterns); p != "" {
		return p
	}
	if p := agyTranscriptPath(agyRoot(home), id); isFile(p) {
		return p
	}
	return ""
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", s.health)
	mux.HandleFunc("GET /v1/sessions", s.sessions)
	mux.HandleFunc("GET /v1/sessions/{id}/records", s.records)
	mux.HandleFunc("GET /v1/sessions/{id}/stream", s.stream)
	mux.HandleFunc("GET /v1/sessions/{id}/info", s.info)
	mux.HandleFunc("GET /v1/sessions/{id}/summary", s.summary)
	mux.HandleFunc("GET /v1/search", s.searchHandler)
	mux.HandleFunc("GET /v1/sessions/{id}/trails", s.sessionTrails)
	mux.HandleFunc("GET /v1/trails", s.trailsDashboard)
	mux.HandleFunc("GET /v1/folders", s.listFolders)
	mux.HandleFunc("GET /v1/threads/{slug}", s.threadDetail)
	mux.HandleFunc("POST /v1/sessions/{id}/send", s.send)
	mux.HandleFunc("POST /v1/sessions/{id}/answer", s.answer)
	mux.HandleFunc("POST /v1/sessions/{id}/interrupt", s.interrupt)
	mux.HandleFunc("POST /v1/sessions/{id}/resume", s.resume)
	mux.HandleFunc("POST /v1/sessions/{id}/upload", s.upload)
	mux.HandleFunc("POST /v1/sessions", s.newSession)
	mux.HandleFunc("POST /v1/threads/{slug}/open", s.openThread)
	return s.auth(mux)
}

// auth rejects anything without the shared secret. Caddy adds it after Pocket
// ID has let the request through, so a request without it came from somewhere
// other than that path.
func (s *server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get(serveSecretHdr)
		if s.secret == "" || subtle.ConstantTimeCompare([]byte(got), []byte(s.secret)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"ok": true, "pid": os.Getpid(), "version": version})
}

func (s *server) sessions(w http.ResponseWriter, _ *http.Request) {
	now := s.now().Unix()
	threads, reg := s.threads()
	facts := func(path string) (tailFacts, int64) { return transcriptTailFacts(path, s.loc) }
	// One read per session per request: the state and the prompt use the same answer.
	prompts := map[string]*apiPrompt{}
	prompt := func(id string) *apiPrompt {
		p, ok := prompts[id]
		if !ok {
			p = s.prompt(id)
			prompts[id] = p
		}
		return p
	}
	groups := buildSessionGroups(s.live(), s.recent(now), threads, reg, facts,
		func(id string) bool { return prompt(id) != nil }, now)
	attachPrompts(groups, prompt)
	s.attachTabColors(groups)
	writeJSON(w, map[string]any{"groups": groups, "generatedAt": now})
}

// folderList is the tree's repo groups, cached for a minute: building it runs
// git per folder. Only the first build makes a request wait; after that a
// stale list is served while one rebuild runs in the background, so a slow
// folder can't hold up the picker.
func (s *server) folderList() []apiFolder {
	s.foldMu.Lock()
	defer s.foldMu.Unlock()
	if s.foldList == nil {
		s.foldList, s.foldAt = s.folders(s.now().Unix()), s.now()
		if s.foldList == nil {
			s.foldList = []apiFolder{}
		}
	} else if s.now().Sub(s.foldAt) > time.Minute && !s.foldBusy {
		s.foldBusy = true
		go func() {
			list := s.folders(s.now().Unix())
			s.foldMu.Lock()
			defer s.foldMu.Unlock()
			if list != nil {
				s.foldList = list
			}
			s.foldAt, s.foldBusy = s.now(), false
		}()
	}
	return s.foldList
}

// threadDetail is one thread in full, for the app's thread page. Closed
// threads aren't served: the app never lists them.
func (s *server) threadDetail(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if validThreadSlug(slug) != nil {
		fail(w, httpError{http.StatusBadRequest, "bad thread slug"})
		return
	}
	threads, _ := s.threads()
	for _, t := range threads {
		if t.Meta.Slug == slug && t.Meta.Status != threadClosed {
			writeJSON(w, threadDetail(t))
			return
		}
	}
	fail(w, httpError{http.StatusNotFound, "no open thread by that name"})
}

func (s *server) listFolders(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"folders": s.folderList()})
}

func (s *server) transcript(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !validSessionID(id) {
		http.Error(w, "bad session id", http.StatusBadRequest)
		return "", false
	}
	p := s.pathOf(id)
	if p == "" {
		http.Error(w, "no transcript for that session yet", http.StatusNotFound)
		return "", false
	}
	return p, true
}

func queryInt(r *http.Request, key string, def int64) (int64, error) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("bad %s", key)
	}
	return n, nil
}

// records pages backward: before=0 is the newest page, and the reply's before
// asks for the one above it (0 when the page starts the transcript). end is the
// offset to stream from.
func (s *server) records(w http.ResponseWriter, r *http.Request) {
	p, ok := s.transcript(w, r)
	if !ok {
		return
	}
	before, err := queryInt(r, "before", 0)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	limit, err := queryInt(r, "limit", servePageLimit)
	if err != nil || limit == 0 || limit > serveMaxLimit {
		http.Error(w, "bad limit", http.StatusBadRequest)
		return
	}
	recs, end := s.cache.get(p)
	page, prev := pageRecords(recs, before, int(limit))
	if page == nil {
		page = []apiRecord{}
	}
	writeJSON(w, map[string]any{"records": page, "before": prev, "end": end})
}

// stream sends Server-Sent Events: one "records" event per batch of new lines
// after offset, with the new offset as the event id so a reconnect resumes
// there. A truncated transcript sends "reset", and the app reloads.
func (s *server) stream(w http.ResponseWriter, r *http.Request) {
	p, ok := s.transcript(w, r)
	if !ok {
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	offset, err := queryInt(r, "offset", -1)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if id := r.Header.Get("Last-Event-ID"); id != "" {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil && n >= 0 {
			offset = n
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fl.Flush()

	if offset < 0 {
		_, offset = s.cache.get(p)
	}
	tick := time.NewTicker(s.poll)
	defer tick.Stop()
	lastWrite := time.Now()
	follow := &streamFollow{id: r.PathValue("id")}
	quiet := 0
	for {
		recs, end := s.cache.get(p)
		if end == offset {
			quiet++
		} else {
			quiet = 0
		}
		// Every few quiet ticks, see whether the session moved: a relocated
		// file is streamed on from the same offset (same content prefix), a
		// /clear or fork ends this stream with the id to follow. A registry
		// read per tick would be wasted while records are flowing.
		if quiet > 0 && quiet%4 == 0 {
			if np := s.pathOf(follow.id); np != "" && np != p {
				p = np
				continue
			}
			if next := follow.check(p, s.live(), s.pathOf); next != "" {
				data, _ := json.Marshal(streamContinued{ID: next})
				fmt.Fprintf(w, "event: continued\ndata: %s\n\n", data)
				fl.Flush()
				return
			}
		}
		switch {
		case end < offset:
			fmt.Fprintf(w, "event: reset\ndata: {}\n\n")
			offset, lastWrite = end, time.Now()
			fl.Flush()
		case end > offset:
			i := len(recs)
			for i > 0 && recs[i-1].Start >= offset {
				i--
			}
			data, _ := json.Marshal(recs[i:])
			fmt.Fprintf(w, "event: records\nid: %d\ndata: %s\n\n", end, data)
			offset, lastWrite = end, time.Now()
			fl.Flush()
		case time.Since(lastWrite) > 15*time.Second:
			fmt.Fprintf(w, ": ping\n\n")
			lastWrite = time.Now()
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}

// --- keep the Mac awake while sessions are live ---

// serveCaffeinate starts the process that holds the power assertion. It's a
// package var so tests never start a real one.
var serveCaffeinate = func() (*exec.Cmd, error) {
	cmd := exec.Command("caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	return cmd, cmd.Start()
}

// serveNoAwakePath is the off switch for keep-awake. Its presence means off,
// so a missing file keeps the default (on). `serve awake` writes it and the
// running daemon reads it every tick, so a toggle needs no restart.
func serveNoAwakePath(home string) string { return filepath.Join(serveDir(home), "no-keep-awake") }

func serveKeepAwakeOn(home string) bool {
	_, err := os.Stat(serveNoAwakePath(home))
	return os.IsNotExist(err)
}

func setServeKeepAwake(home string, on bool) error {
	if on {
		if err := os.Remove(serveNoAwakePath(home)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(serveDir(home), 0o755); err != nil {
		return err
	}
	return os.WriteFile(serveNoAwakePath(home), nil, 0o644)
}

// serveHomePath lists the gateway MACs of the home network(s), one per line.
// No file means no network check. SSIDs aren't used: macOS redacts them
// without a location grant, and the router's MAC needs none.
func serveHomePath(home string) string { return filepath.Join(serveDir(home), "home-gateways") }

// scutilField is the value of "key : value" in scutil's show output.
func scutilField(out, key string) string {
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), " : "); ok && k == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// parseRouterMAC takes the router MAC from the service's NetworkSignature,
// "IPv4.Router=…;IPv4.RouterHardwareAddress=…".
func parseRouterMAC(out string) string {
	for _, part := range strings.Split(scutilField(out, "NetworkSignature"), ";") {
		if k, v, ok := strings.Cut(part, "="); ok && k == "IPv4.RouterHardwareAddress" {
			return strings.ToLower(v)
		}
	}
	return ""
}

func scutilShow(key string) string {
	cmd := exec.Command("/usr/sbin/scutil")
	cmd.Stdin = strings.NewReader("show " + key + "\n")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// serveGatewayMAC is the primary network's router MAC, or "" if there is none.
// It reads configd's NetworkSignature rather than the ARP table: macOS's Local
// Network privacy hands an unapproved binary an empty ARP table. A package var
// so tests never read the machine's network.
var serveGatewayMAC = func() string {
	svc := scutilField(scutilShow("State:/Network/Global/IPv4"), "PrimaryService")
	if svc == "" {
		return ""
	}
	return parseRouterMAC(scutilShow("State:/Network/Service/" + svc + "/IPv4"))
}

// serveOnHomeNetwork is true when no home is recorded, or the current router
// is one of the recorded ones. An unknown network counts as away.
func serveOnHomeNetwork(home string) bool {
	b, err := os.ReadFile(serveHomePath(home))
	if err != nil {
		return true
	}
	mac := strings.ToLower(serveGatewayMAC())
	if mac == "" {
		return false
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.ToLower(strings.TrimSpace(l)) == mac {
			return true
		}
	}
	return false
}

func addServeHomeNetwork(home string) (string, error) {
	mac := serveGatewayMAC()
	if mac == "" {
		return "", errors.New("serve awake home: no default router found (not on a network?)")
	}
	b, _ := os.ReadFile(serveHomePath(home))
	for _, l := range strings.Split(string(b), "\n") {
		if strings.EqualFold(strings.TrimSpace(l), mac) {
			return mac, nil
		}
	}
	if err := os.MkdirAll(serveDir(home), 0o755); err != nil {
		return "", err
	}
	return mac, atomicWrite(serveHomePath(home), []byte(strings.TrimRight(string(b), "\n")+"\n"+mac+"\n"))
}

// keepAwake holds `caffeinate -i` (no idle system sleep; the display may still
// sleep and the screen may still lock) while any Claude session is live and
// enabled() says so, and releases it otherwise. -w ties it to this process, so
// a crash releases it.
func keepAwake(ctx context.Context, live func() []liveSession, enabled func() bool, every time.Duration, log io.Writer) {
	var cmd *exec.Cmd
	release := func() {
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			fmt.Fprintln(log, "serve: released keep-awake")
		}
		cmd = nil
	}
	defer release()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		want := enabled() && len(live()) > 0
		switch {
		case want && cmd == nil:
			c, err := serveCaffeinate()
			if err != nil {
				fmt.Fprintf(log, "serve: keep-awake failed: %v\n", err)
			} else {
				cmd = c
				fmt.Fprintln(log, "serve: holding keep-awake (sessions live)")
			}
		case !want && cmd != nil:
			release()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// --- daemon + subcommands ---

type serveState struct {
	Pid     int    `json:"pid"`
	Port    int    `json:"port"`
	Started string `json:"started"`
}

func readServeState(home string, port int) (serveState, bool) {
	var st serveState
	b, err := os.ReadFile(serveStatePath(home, port))
	if err != nil || json.Unmarshal(b, &st) != nil || st.Pid == 0 {
		return serveState{}, false
	}
	return st, true
}

func serveProbe(home string, st serveState, timeout time.Duration) bool {
	secret, err := os.ReadFile(serveSecretPath(home))
	if err != nil || st.Port == 0 {
		return false
	}
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/v1/health", st.Port), nil)
	req.Header.Set(serveSecretHdr, strings.TrimSpace(string(secret)))
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var h struct {
		Pid int `json:"pid"`
	}
	return resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&h) == nil && h.Pid == st.Pid
}

func runServeDaemon(home string, port int, getenv func(string) string, out io.Writer) error {
	secret, err := loadOrCreateSecret(home)
	if err != nil {
		return fmt.Errorf("serve: secret: %w", err)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	st := serveState{Pid: os.Getpid(), Port: port, Started: time.Now().Format(time.RFC3339)}
	b, _ := json.Marshal(st)
	if err := atomicWrite(serveStatePath(home, port), b); err != nil {
		return err
	}
	defer func() {
		if cur, ok := readServeState(home, port); ok && cur.Pid == st.Pid {
			os.Remove(serveStatePath(home, port))
		}
	}()

	s := newServer(home, secret, getenv)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	// The daemon runs AppleScript itself, and runs it for other entire-tail
	// processes (see osarelay.go). A relay failure costs only the relay.
	osaLocalOnly = true
	if osaLn, err := listenOsaRelay(home); err != nil {
		fmt.Fprintf(out, "serve: osa relay disabled: %v\n", err)
	} else {
		defer func() {
			osaLn.Close()
			os.Remove(osaRelayPath(home))
		}()
		go serveOsaRelay(osaLn, func(f string, a ...any) { fmt.Fprintf(out, f+"\n", a...) })
	}
	go keepAwake(ctx, s.live, func() bool { return serveKeepAwakeOn(home) && serveOnHomeNetwork(home) }, 5*time.Second, out)

	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	fmt.Fprintf(out, "serve: listening on :%d (pid %d)\n", port, st.Pid)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// xmlEscape makes s safe inside a plist <string>.
func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Seams for install/uninstall, so a test never loads a real LaunchAgent.
var (
	serveAgentLoad   = launchctlLoad
	serveAgentUnload = func(path string) error { return launchctlUnloadLabel(path, serveAgentLabel) }
	serveAgentWait   = waitForServe
)

func waitForServe(home string, port int, d time.Duration) (serveState, bool) {
	deadline := time.Now().Add(d)
	for {
		if st, ok := readServeState(home, port); ok && serveProbe(home, st, 300*time.Millisecond) {
			return st, true
		}
		if time.Now().After(deadline) {
			return serveState{}, false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// serveAgentPlist is the LaunchAgent. It runs in the GUI session, which is
// what lets osascript reach iTerm. PATH is the installing shell's: launchd's
// default has no ~/.local/bin, so a launched pane would not find claude.
func serveAgentPlist(bin string, port int, logPath, pathEnv string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>serve</string>
    <string>start</string>
    <string>--port</string>
    <string>%d</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key><string>%s</string>
  </dict>
</dict>
</plist>
`, serveAgentLabel, bin, port, logPath, logPath, xmlEscape(pathEnv))
}

func runServe(args []string, home string, getenv func(string) string, out io.Writer) error {
	sub := "status"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	if sub == "awake" {
		return runServeAwake(args, home, out)
	}
	port, binary := serveDefaultPort, ""
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--port" && i+1 < len(args):
			n, err := strconv.Atoi(args[i+1])
			if err != nil {
				return fmt.Errorf("serve: invalid --port %q", args[i+1])
			}
			port, i = n, i+1
		case args[i] == "--binary" && i+1 < len(args):
			binary, i = args[i+1], i+1
		default:
			return fmt.Errorf("serve: unknown argument %q", args[i])
		}
	}

	switch sub {
	case "start":
		return runServeDaemon(home, port, getenv, out)
	case "status":
		st, ok := readServeState(home, port)
		if !ok {
			fmt.Fprintln(out, "entire-tail serve: not running")
			return nil
		}
		state := "NOT responding (stale state)"
		if serveProbe(home, st, 500*time.Millisecond) {
			state = "listening"
		}
		awake := "on"
		if !serveKeepAwakeOn(home) {
			awake = "off"
		} else if !serveOnHomeNetwork(home) {
			awake = "off (away from home)"
		}
		fmt.Fprintf(out, "entire-tail serve: pid %d, port %d, started %s, %s, keep-awake %s\n", st.Pid, st.Port, st.Started, state, awake)
		return nil
	case "secret":
		s, err := loadOrCreateSecret(home)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, s)
		return nil
	case "install":
		bin, err := tapAgentBinary(binary, exec.LookPath)
		if err != nil {
			return fmt.Errorf("serve install: cannot resolve the binary to run: %w", err)
		}
		if _, err := loadOrCreateSecret(home); err != nil {
			return err
		}
		path := serveAgentPath(home)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(serveAgentPlist(bin, port, serveLogPath(home), getenv("PATH"))), 0o644); err != nil {
			return err
		}
		if looksEphemeralBinary(bin) {
			fmt.Fprintf(out, "entire-tail serve: WARNING: the agent points at %s, which looks temporary. Install entire-tail (./install.sh) and re-run, or pass --binary.\n", bin)
		}
		fmt.Fprintf(out, "entire-tail serve: LaunchAgent written to %s\n", path)
		_ = serveAgentUnload(path)
		if err := serveAgentLoad(path); err != nil {
			return err
		}
		if st, ok := serveAgentWait(home, port, 8*time.Second); ok {
			fmt.Fprintf(out, "entire-tail serve: listening on :%d (pid %d)\n", st.Port, st.Pid)
			return nil
		}
		return fmt.Errorf("serve install: agent loaded but nothing answers on :%d; see %s", port, serveLogPath(home))
	case "uninstall":
		path := serveAgentPath(home)
		if err := serveAgentUnload(path); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		if st, ok := readServeState(home, port); ok && st.Pid > 0 {
			_ = syscall.Kill(st.Pid, syscall.SIGTERM)
		}
		fmt.Fprintf(out, "entire-tail serve: LaunchAgent removed and stopped (%s)\n", path)
		return nil
	}
	return fmt.Errorf("serve: unknown subcommand %q (want start|status|secret|awake|install|uninstall)", sub)
}

// runServeAwake is `serve awake [on|off|home]`; with no argument it flips the
// current setting, and `home` records the current router as home. The daemon
// picks a change up within one tick (5s).
func runServeAwake(args []string, home string, out io.Writer) error {
	on := !serveKeepAwakeOn(home)
	if len(args) > 0 {
		switch args[0] {
		case "home":
			mac, err := addServeHomeNetwork(home)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "entire-tail serve: home network recorded (router %s); keep-awake is off on any other network\n", mac)
			return nil
		case "on":
			on = true
		case "off":
			on = false
		default:
			return fmt.Errorf("serve awake: want on, off or home, got %q", args[0])
		}
	}
	if err := setServeKeepAwake(home, on); err != nil {
		return err
	}
	if on {
		fmt.Fprintln(out, "entire-tail serve: keep-awake on (the Mac stays awake while a Claude session is live)")
	} else {
		fmt.Fprintln(out, "entire-tail serve: keep-awake off (the Mac may sleep; serve keeps running)")
	}
	return nil
}
