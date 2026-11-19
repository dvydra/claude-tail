package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// apiTokens is a session's token use, summed over its assistant messages.
type apiTokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
}

type apiLink struct {
	Kind  string `json:"kind"` // "trail" | "PR"
	Label string `json:"label"`
	URL   string `json:"url"`
}

// apiSessionInfo is the phone's info card, the terminal's `i` minus the AI
// summary (that's /summary, since it takes a second or two).
type apiSessionInfo struct {
	ID       string    `json:"id"`
	Title    string    `json:"title,omitempty"`
	Cwd      string    `json:"cwd,omitempty"`
	Repo     string    `json:"repo,omitempty"`
	Branch   string    `json:"branch,omitempty"`
	Profile  string    `json:"profile,omitempty"`
	Path     string    `json:"path"`
	Started  int64     `json:"started,omitempty"` // unix seconds
	Updated  int64     `json:"updated"`
	Messages int       `json:"messages"`
	Model    string    `json:"model,omitempty"`
	Tokens   apiTokens `json:"tokens"`
	Links    []apiLink `json:"links"`
}

// transcriptUsage reads a transcript once for what the card needs that the
// head scan doesn't have: the first timestamp, the newest model, and token use.
// A message's usage repeats on every line of it, so it's counted once per id.
func transcriptUsage(path string) (started int64, model string, tok apiTokens) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", tok
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	seen := map[string]bool{}
	for sc.Scan() {
		line := sc.Bytes()
		if started == 0 {
			var head struct {
				Timestamp string `json:"timestamp"`
			}
			if json.Unmarshal(line, &head) == nil && head.Timestamp != "" {
				if t, err := time.Parse(time.RFC3339Nano, head.Timestamp); err == nil {
					started = t.Unix()
				}
			}
		}
		// Claude writes compact JSON, so this skips every other line unparsed.
		if !bytes.Contains(line, []byte(`"type":"assistant"`)) {
			continue
		}
		var ev struct {
			Type    string `json:"type"`
			Message struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage struct {
					Input      int64 `json:"input_tokens"`
					Output     int64 `json:"output_tokens"`
					CacheRead  int64 `json:"cache_read_input_tokens"`
					CacheWrite int64 `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &ev) != nil || ev.Type != "assistant" {
			continue
		}
		if ev.Message.Model != "" && ev.Message.Model != "<synthetic>" {
			model = ev.Message.Model
		}
		if ev.Message.ID == "" || seen[ev.Message.ID] {
			continue
		}
		seen[ev.Message.ID] = true
		u := ev.Message.Usage
		tok.Input += u.Input
		tok.Output += u.Output
		tok.CacheRead += u.CacheRead
		tok.CacheWrite += u.CacheWrite
	}
	return started, model, tok
}

func sessionInfo(home, id, path string, repoCache map[string]string) apiSessionInfo {
	meta := loadClaudeMeta(path)
	started, model, tok := transcriptUsage(path)
	info := apiSessionInfo{
		ID: id, Title: meta.Snippet, Cwd: meta.Cwd, Branch: meta.Branch, Profile: profileForPath(home, path),
		Path: path, Started: started, Updated: statMtime(path), Messages: meta.Msgs, Model: model, Tokens: tok,
		Links: []apiLink{},
	}
	if meta.Cwd != "" {
		info.Repo = repoForCwd(meta.Cwd, home, repoCache)
	}
	for _, l := range extractLinks(path) {
		label := l.Owner + "/" + l.Repo + " #" + l.ID
		if l.Kind == "trail" {
			label = l.Owner + "/" + l.Repo + " trail " + l.ID
		}
		info.Links = append(info.Links, apiLink{Kind: l.Kind, Label: label, URL: l.URL})
	}
	return info
}

func (s *server) info(w http.ResponseWriter, r *http.Request) {
	p, ok := s.transcript(w, r)
	if !ok {
		return
	}
	s.repoMu.Lock()
	if s.repoCache == nil {
		s.repoCache = map[string]string{}
	}
	info := sessionInfo(s.home, r.PathValue("id"), p, s.repoCache)
	s.repoMu.Unlock()
	writeJSON(w, info)
}

// summaryCache keeps one AI summary per transcript, until the transcript
// changes: fm takes a second or two, and the card is reopened often.
type summaryCache struct {
	mu sync.Mutex
	m  map[string]cachedSummary
}

type cachedSummary struct {
	mtime int64
	sum   aiSummary
}

func (s *server) summary(w http.ResponseWriter, r *http.Request) {
	p, ok := s.transcript(w, r)
	if !ok {
		return
	}
	mtime := statMtime(p)
	s.sums.mu.Lock()
	c, hit := s.sums.m[p]
	s.sums.mu.Unlock()
	if hit && c.mtime == mtime {
		writeJSON(w, c.sum)
		return
	}
	sum, err := s.summarize(p)
	if err != nil {
		// fm missing (pre-macOS 26) or the model declined: the card shows
		// the metadata without a summary.
		http.Error(w, "no summary: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	s.sums.mu.Lock()
	if s.sums.m == nil {
		s.sums.m = map[string]cachedSummary{}
	}
	s.sums.m[p] = cachedSummary{mtime: mtime, sum: sum}
	s.sums.mu.Unlock()
	writeJSON(w, sum)
}

// apiSearchHit is one search result: a Claude session the query matched, best
// first.
type apiSearchHit struct {
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Repo    string `json:"repo,omitempty"`
	Updated int64  `json:"updated"`
	Profile string `json:"profile,omitempty"`
	// Local is false for a session known only to Entire (another machine, or
	// pruned here): listed, but there's no transcript to open.
	Local bool `json:"local"`
}

// searchHits runs the tree's ranked search (local transcripts, plus Entire's
// semantic search unless localOnly) and keeps the Claude results.
func searchHits(home, query string, localOnly bool, now int64) []apiSearchHit {
	out := []apiSearchHit{}
	tree := buildSearchTree(home, home, query, localOnly, now)
	for _, f := range tree.Folders {
		for _, h := range f.Sessions {
			if (h.Agent != AgentClaude && h.Agent != AgentAgy) || !validSessionID(h.ID) {
				continue
			}
			out = append(out, apiSearchHit{ID: h.ID, Title: h.Snippet, Repo: h.Repo, Updated: h.Mtime,
				Profile: h.Profile, Local: h.Path != "" && isFile(h.Path)})
		}
	}
	return out
}

const searchMaxHits = 100

func (s *server) searchHandler(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 200 {
		http.Error(w, "q must be 1 to 200 bytes", http.StatusBadRequest)
		return
	}
	hits := s.search(q, r.URL.Query().Get("local") == "1")
	if len(hits) > searchMaxHits {
		hits = hits[:searchMaxHits]
	}
	writeJSON(w, map[string]any{"query": q, "hits": hits})
}
