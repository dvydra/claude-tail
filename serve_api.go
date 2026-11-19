package main

// serve_api.go is the pure half of `entire-tail serve`: the JSON the phone app
// reads. Sessions are grouped by thread, and transcripts are sent as Records
// rather than rendered text, so the app renders them itself. Nothing here does
// network or tty IO; serve.go wires it to HTTP.

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type sessionState string

const (
	stateThinking sessionState = "thinking"
	stateNeedsYou sessionState = "needs_you"
	stateDone     sessionState = "done"
	stateError    sessionState = "error"
	stateIdle     sessionState = "idle"
	stateExited   sessionState = "exited"
)

// serveRecentWindow is how far back exited sessions are listed.
const serveRecentWindow = 24 * 3600

type apiSession struct {
	ID      string       `json:"id"`
	Agent   Agent        `json:"agent"`
	Title   string       `json:"title,omitempty"`
	Cwd     string       `json:"cwd,omitempty"`
	Branch  string       `json:"branch,omitempty"`
	Profile string       `json:"profile,omitempty"`
	Running bool         `json:"running"`
	PID     int          `json:"pid,omitempty"`
	State   sessionState `json:"state"`
	Updated int64        `json:"updated"` // unix seconds
	Thread  string       `json:"thread,omitempty"`
	// TabColor is the iTerm tab colour of a running session's pane, by the
	// name in iTerm's menu ("red", "blue", …); empty when unset or not known yet.
	TabColor string `json:"tabColor,omitempty"`
	// Prompt is what a running session waiting on the user is blocked on.
	Prompt *apiPrompt `json:"prompt,omitempty"`
}

type apiThread struct {
	Slug     string       `json:"slug"`
	Name     string       `json:"name"`
	Status   threadStatus `json:"status"`
	NeedsYou bool         `json:"needsYou,omitempty"`
	Next     string       `json:"next,omitempty"`
}

// apiGroup is one thread and its sessions; Thread is nil for the sessions that
// belong to no thread.
type apiGroup struct {
	Thread   *apiThread   `json:"thread"`
	Sessions []apiSession `json:"sessions"`
}

type apiQuestion struct {
	Header   string   `json:"header,omitempty"`
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

type apiDiffLine struct {
	Sign string `json:"sign"`
	Num  int    `json:"num"`
	Text string `json:"text"`
}

type apiToolResult struct {
	Summary string        `json:"summary,omitempty"`
	Diff    []apiDiffLine `json:"diff,omitempty"`
	Output  []string      `json:"output,omitempty"`
}

// apiRecord is a Record on the wire, plus the byte span of the transcript line
// it came from (several records can share one line) and, for agent turns, the
// Slack mrkdwn the app offers under "Copy for Slack".
type apiRecord struct {
	Kind      Kind           `json:"kind"`
	Ts        string         `json:"ts,omitempty"`
	Body      string         `json:"body,omitempty"`
	Slack     string         `json:"slack,omitempty"`
	Name      string         `json:"name,omitempty"`
	Summary   string         `json:"summary,omitempty"`
	N         int            `json:"n,omitempty"`
	Result    *apiToolResult `json:"result,omitempty"`
	Done      bool           `json:"done,omitempty"`
	APIError  bool           `json:"apiError,omitempty"`
	MsgID     string         `json:"msgId,omitempty"`
	AgentDesc string         `json:"agentDesc,omitempty"`
	AgentType string         `json:"agentType,omitempty"`
	QID       string         `json:"qid,omitempty"`
	Questions []apiQuestion  `json:"questions,omitempty"`
	Start     int64          `json:"start"`
	End       int64          `json:"end"`
}

func toAPIRecord(r Record, start, end int64, apiErr bool) apiRecord {
	a := apiRecord{
		Kind: r.Kind, Ts: r.Ts, Body: r.Body, Name: r.Name, Summary: r.Summary, N: r.N,
		Done: r.Done, MsgID: r.MsgID, AgentDesc: r.AgentDesc, AgentType: r.AgentType, QID: r.QID,
		Start: start, End: end,
	}
	if r.Kind == KindAssistant {
		a.APIError = apiErr
		if r.Body != "" {
			a.Slack = toSlackMrkdwn(r.Body)
		}
	}
	if r.Result != nil {
		tr := &apiToolResult{Summary: r.Result.Summary, Output: r.Result.Output}
		for _, d := range r.Result.Diff {
			tr.Diff = append(tr.Diff, apiDiffLine{Sign: string(d.Sign), Num: d.Num, Text: d.Text})
		}
		a.Result = tr
	}
	for _, q := range r.Questions {
		a.Questions = append(a.Questions, apiQuestion{Header: q.Header, Question: q.Question, Options: q.Options})
	}
	return a
}

var apiErrorMarker = []byte(`"isApiErrorMessage":true`)

// recordsFromBytes turns the complete lines of a Claude transcript chunk that
// starts at file offset base into records. It returns the offset just past the
// last complete line; a trailing partial line is left for the next read.
func recordsFromBytes(data []byte, base int64, loc *time.Location) ([]apiRecord, int64) {
	return recordsFromBytesFor(AgentClaude, data, base, loc)
}

func recordsFromBytesFor(agent Agent, data []byte, base int64, loc *time.Location) ([]apiRecord, int64) {
	var out []apiRecord
	pos := base
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		line := data[:i]
		end := pos + int64(i) + 1
		apiErr := agent == AgentClaude && bytes.Contains(line, apiErrorMarker)
		for _, r := range normalize(agent, line, loc) {
			out = append(out, toAPIRecord(r, pos, end, apiErr))
		}
		data = data[i+1:]
		pos = end
	}
	return out, pos
}

// tailFacts is what the end of a transcript says about the session's state.
type tailFacts struct {
	LastDone bool // the last agent turn handed control back
	APIError bool // the last agent turn was an API error
	Question bool // the last thing is an unanswered question card
}

// tailFactsOf reads the facts off the last record that is a turn. Tool calls
// and task notes in between mean the agent is mid-turn, which says nothing.
func tailFactsOf(recs []apiRecord) tailFacts {
	for i := len(recs) - 1; i >= 0; i-- {
		switch recs[i].Kind {
		case KindTaskNote:
			continue
		case KindAssistant:
			return tailFacts{LastDone: recs[i].Done, APIError: recs[i].APIError}
		case KindQuestion:
			return tailFacts{Question: true}
		default:
			return tailFacts{}
		}
	}
	return tailFacts{}
}

// sessionStateFor picks one state, in the Stream Deck monitor's priority:
// error, needs you, thinking, done, idle.
func sessionStateFor(running, busy bool, f tailFacts, pending bool) sessionState {
	switch {
	case !running:
		return stateExited
	case f.APIError:
		return stateError
	case pending || f.Question:
		return stateNeedsYou
	case busy:
		return stateThinking
	case f.LastDone:
		return stateDone
	}
	return stateIdle
}

// apiThreadSection is one `## ` section of thread.md, its markdown body whole.
type apiThreadSection struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// apiThreadDetail is a whole thread for the app's thread page. The list only
// carries a one-line `next`; this is everything, for reading.
type apiThreadDetail struct {
	Slug      string             `json:"slug"`
	Name      string             `json:"name"`
	Status    threadStatus       `json:"status"`
	NeedsYou  bool               `json:"needsYou,omitempty"`
	WaitingOn string             `json:"waitingOn,omitempty"`
	Sections  []apiThreadSection `json:"sections"`
}

// threadDetail lays a thread out in thread.md's section order, leaving out
// sections with nothing in them.
func threadDetail(t thread) apiThreadDetail {
	d := apiThreadDetail{Slug: t.Meta.Slug, Name: threadDisplayName(t), Status: t.Meta.Status,
		NeedsYou: t.Meta.NeedsYou, WaitingOn: t.Meta.WaitingOn, Sections: []apiThreadSection{}}
	for _, title := range threadSections {
		if body := strings.TrimSpace(t.Sections[title]); body != "" {
			d.Sections = append(d.Sections, apiThreadSection{Title: title, Body: body})
		}
	}
	return d
}

// threadNext is the first non-empty line of where the thread got to.
func threadNext(t thread) string {
	for _, l := range strings.Split(t.Sections["Where it got to"], "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return truncateRunes(l, 200)
		}
	}
	return ""
}

// buildSessionGroups lists running Claude sessions and those that exited in
// the last 24h, grouped by the thread each is registered on. Open threads are
// listed even with no sessions; parked ones only when a session is listed
// under them. Thread groups come first, ordered by whether something is
// running and then by activity; the no-thread group is last.
//
// facts reads a transcript's tail state and mtime; pending says whether a
// pending-prompt marker exists for a session id.
func buildSessionGroups(live []liveSession, recent []treeSession, threads []thread, reg map[string]string,
	facts func(path string) (tailFacts, int64), pending func(id string) bool, now int64) []apiGroup {

	var sessions []apiSession
	seen := map[string]bool{}
	// A running session is named the way the tree names it (summary, AI title,
	// prompt). The registry's Name is Claude Code's derived "claude-tail-5b",
	// kept only for a session the tree hasn't titled.
	treeTitle := map[string]string{}
	for _, r := range recent {
		if (r.Agent == AgentClaude || r.Agent == AgentAgy) && r.Snippet != "" {
			treeTitle[r.ID] = r.Snippet
		}
	}
	for _, l := range live {
		ag := firstNonEmptyAgent(l.Agent, AgentClaude)
		// Two agents on one session (a double resume) are still one session:
		// the app keys rows by id, and duplicates open each other.
		if (ag != AgentClaude && ag != AgentAgy) || seen[l.SessionID] {
			continue
		}
		f, mtime := tailFacts{}, l.StatusUpdatedAt/1000
		if l.Path != "" {
			f, mtime = facts(l.Path)
		}
		seen[l.SessionID] = true
		sessions = append(sessions, apiSession{
			ID: l.SessionID, Agent: ag, Title: firstNonEmpty(treeTitle[l.SessionID], l.Name), Cwd: l.Cwd, Branch: l.Branch, Profile: l.Profile,
			Running: true, PID: l.PID, State: sessionStateFor(true, l.Busy(), f, pending(l.SessionID)),
			Updated: mtime, Thread: reg[registryKey(string(ag), l.SessionID)],
		})
	}
	for _, r := range recent {
		if (r.Agent != AgentClaude && r.Agent != AgentAgy) || seen[r.ID] || now-r.Mtime > serveRecentWindow {
			continue
		}
		seen[r.ID] = true
		sessions = append(sessions, apiSession{
			ID: r.ID, Agent: r.Agent, Title: r.Snippet, Cwd: r.cwd, Branch: r.Branch, Profile: r.Profile,
			State: stateExited, Updated: r.Mtime, Thread: reg[registryKey(string(r.Agent), r.ID)],
		})
	}
	// Running first, then newest.
	sort.SliceStable(sessions, func(i, j int) bool {
		if sessions[i].Running != sessions[j].Running {
			return sessions[i].Running
		}
		return sessions[i].Updated > sessions[j].Updated
	})

	bySlug := map[string]*apiGroup{}
	var order []string
	none := &apiGroup{Sessions: []apiSession{}}
	known := map[string]thread{}
	for _, t := range threads {
		known[t.Meta.Slug] = t
	}
	group := func(t thread) *apiGroup {
		if g, ok := bySlug[t.Meta.Slug]; ok {
			return g
		}
		g := &apiGroup{Thread: &apiThread{Slug: t.Meta.Slug, Name: threadDisplayName(t), Status: t.Meta.Status,
			NeedsYou: t.Meta.NeedsYou, Next: threadNext(t)}, Sessions: []apiSession{}}
		bySlug[t.Meta.Slug] = g
		order = append(order, t.Meta.Slug)
		return g
	}
	for _, t := range threads {
		if t.Meta.Status == threadOpen {
			group(t)
		}
	}
	for _, s := range sessions {
		t, ok := known[s.Thread]
		if s.Thread == "" || !ok || t.Meta.Status == threadClosed {
			none.Sessions = append(none.Sessions, s)
			continue
		}
		g := group(t)
		g.Sessions = append(g.Sessions, s)
	}

	rank := func(g *apiGroup) (bool, int64) {
		running, newest := false, int64(0)
		for _, s := range g.Sessions {
			running = running || s.Running
			if s.Updated > newest {
				newest = s.Updated
			}
		}
		return running, newest
	}
	sort.SliceStable(order, func(i, j int) bool {
		ri, ni := rank(bySlug[order[i]])
		rj, nj := rank(bySlug[order[j]])
		if ri != rj {
			return ri
		}
		return ni > nj
	})
	out := make([]apiGroup, 0, len(order)+1)
	for _, slug := range order {
		out = append(out, *bySlug[slug])
	}
	if len(none.Sessions) > 0 {
		out = append(out, *none)
	}
	return out
}

// pageRecords returns up to limit records ending at or before byte offset
// before (0 means the end), never splitting the records of one line, and the
// offset to ask for the page before it (0 when this page starts the file).
func pageRecords(recs []apiRecord, before int64, limit int) ([]apiRecord, int64) {
	idx := len(recs)
	if before > 0 {
		idx = sort.Search(len(recs), func(i int) bool { return recs[i].End > before })
	}
	start := idx - limit
	if start < 0 {
		start = 0
	}
	for start > 0 && start < idx && recs[start-1].End == recs[start].End {
		start--
	}
	page := recs[start:idx]
	if start == 0 {
		return page, 0
	}
	return page, recs[start].Start
}

// recordCache keeps each transcript parsed and extends it as the file grows,
// so a page request or a stream tick only parses the new lines.
type recordCache struct {
	mu    sync.Mutex
	loc   *time.Location
	files map[string]*cachedTranscript
}

type cachedTranscript struct {
	end   int64 // offset just past the last complete line parsed
	mtime int64 // mtime nanos for rewrite-based agents (agy)
	recs  []apiRecord
}

func newRecordCache(loc *time.Location) *recordCache {
	return &recordCache{loc: loc, files: map[string]*cachedTranscript{}}
}

// get returns the transcript's records and the offset they run to. The slice
// is shared: callers must not modify it.
func (c *recordCache) get(path string) ([]apiRecord, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ct := c.files[path]
	if ct == nil {
		ct = &cachedTranscript{}
		c.files[path] = ct
	}
	fi, err := os.Stat(path)
	if err != nil {
		return ct.recs, ct.end
	}
	if agySessionIDFromPath(path) != "" {
		mt := fi.ModTime().UnixNano()
		if fi.Size() != ct.end || mt != ct.mtime {
			if data, err := os.ReadFile(path); err == nil {
				recs, end := recordsFromBytesFor(AgentAgy, data, 0, c.loc)
				ct.recs = recs
				ct.end = end
				ct.mtime = mt
			}
		}
		return ct.recs, ct.end
	}
	if fi.Size() < ct.end {
		*ct = cachedTranscript{} // truncated or replaced
	}
	if fi.Size() > ct.end {
		if data, err := readFrom(path, ct.end); err == nil {
			recs, end := recordsFromBytes(data, ct.end, c.loc)
			ct.recs = append(ct.recs[:len(ct.recs):len(ct.recs)], recs...)
			ct.end = end
		}
	}
	return ct.recs, ct.end
}

func readFrom(path string, off int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(bufio.NewReader(f))
}

// tailWindowBytes is how much of a transcript's end the session list reads to
// work out its state. A turn's last records fit easily.
const tailWindowBytes = 256 * 1024

// transcriptTailFacts reads the state facts and mtime of a transcript from its
// last tailWindowBytes, without parsing the whole file.
func transcriptTailFacts(path string, loc *time.Location) (tailFacts, int64) {
	f, err := os.Open(path)
	if err != nil {
		return tailFacts{}, 0
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return tailFacts{}, 0
	}
	off := fi.Size() - tailWindowBytes
	if off < 0 {
		off = 0
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return tailFacts{}, fi.ModTime().Unix()
	}
	data, _ := io.ReadAll(f)
	if off > 0 { // drop the partial first line
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	agent := AgentClaude
	if agySessionIDFromPath(path) != "" {
		agent = AgentAgy
	}
	recs, _ := recordsFromBytesFor(agent, data, off, loc)
	return tailFactsOf(recs), fi.ModTime().Unix()
}
