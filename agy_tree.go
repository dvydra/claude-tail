package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// agyConvMeta is the normalized metadata entry for one Antigravity conversation
// read from ~/.gemini/antigravity-cli/cache/conversation_metadata.json.
type agyConvMeta struct {
	ID         string
	Title      string
	Preview    string
	Cwd        string
	NumSteps   int
	UpdatedAt  string
	AgentName  string
	IsInternal bool
}

// agySessionIDFromPath extracts the conversation UUID from an agy transcript
// path (`.../brain/<id>/.system_generated/logs/transcript.jsonl`). Returns ""
// when path doesn't follow that layout.
func agySessionIDFromPath(path string) string {
	clean := filepath.Clean(path)
	if filepath.Base(clean) != "transcript.jsonl" {
		return ""
	}
	logsDir := filepath.Dir(clean)
	if filepath.Base(logsDir) != "logs" {
		return ""
	}
	sysDir := filepath.Dir(logsDir)
	if filepath.Base(sysDir) != ".system_generated" {
		return ""
	}
	id := filepath.Base(filepath.Dir(sysDir))
	if id == "" || id == "." || id == string(os.PathSeparator) {
		return ""
	}
	return id
}

// agyWorkspaceCwd extracts the first local directory path from agy's
// WorkspaceURIs slice (typically `["file:///Users/..."]`).
func agyWorkspaceCwd(uris []string) string {
	for _, raw := range uris {
		if raw == "" {
			continue
		}
		if strings.HasPrefix(raw, "file://") {
			if u, err := url.Parse(raw); err == nil && u.Path != "" {
				return filepath.Clean(u.Path)
			}
			return filepath.Clean(strings.TrimPrefix(raw, "file://"))
		}
		if filepath.IsAbs(raw) {
			return filepath.Clean(raw)
		}
	}
	return ""
}

// loadAgyMetadata reads cache/conversation_metadata.json and folds in
// cache/last_conversations.json as a cwd fallback. Missing or unreadable files
// return an empty map (never an error).
func loadAgyMetadata(root string) map[string]agyConvMeta {
	out := map[string]agyConvMeta{}
	if b, err := os.ReadFile(filepath.Join(root, "cache", "conversation_metadata.json")); err == nil {
		var doc struct {
			Conversations map[string]struct {
				Summary struct {
					ID            string   `json:"ID"`
					Title         string   `json:"Title"`
					Preview       string   `json:"Preview"`
					NumSteps      int      `json:"NumSteps"`
					UpdatedAt     string   `json:"UpdatedAt"`
					WorkspaceURIs []string `json:"WorkspaceURIs"`
					AgentName     string   `json:"AgentName"`
					Internal      bool     `json:"Internal"`
				} `json:"summary"`
				IsInternal bool `json:"is_internal"`
			} `json:"conversations"`
		}
		if json.Unmarshal(b, &doc) == nil {
			for id, e := range doc.Conversations {
				if id == "" {
					id = e.Summary.ID
				}
				out[id] = agyConvMeta{
					ID:         id,
					Title:      strings.TrimSpace(e.Summary.Title),
					Preview:    strings.TrimSpace(e.Summary.Preview),
					Cwd:        agyWorkspaceCwd(e.Summary.WorkspaceURIs),
					NumSteps:   e.Summary.NumSteps,
					UpdatedAt:  e.Summary.UpdatedAt,
					AgentName:  e.Summary.AgentName,
					IsInternal: e.IsInternal || e.Summary.Internal || e.Summary.AgentName != "",
				}
			}
		}
	}
	// Supplement with last_conversations.json (cwd -> id) for older or synthetic
	// environments that don't have conversation_metadata.json.
	if b, err := os.ReadFile(filepath.Join(root, "cache", "last_conversations.json")); err == nil {
		var m map[string]string
		if json.Unmarshal(b, &m) == nil {
			for cwd, id := range m {
				if id == "" {
					continue
				}
				entry := out[id]
				entry.ID = id
				if entry.Cwd == "" {
					entry.Cwd = filepath.Clean(cwd)
				}
				out[id] = entry
			}
		}
	}
	return out
}

// agyCwdForID returns the workspace directory for an agy conversation id, or "".
func agyCwdForID(root, id string) string {
	if id == "" {
		return ""
	}
	meta := loadAgyMetadata(root)
	if m, ok := meta[id]; ok {
		return m.Cwd
	}
	return ""
}

// agySubagentInfo holds metadata for one subagent spawned by an agy parent.
type agySubagentInfo struct {
	ID    string
	Role  string
	Type  string
	Path  string
	Start time.Time
}

// agyTranscriptInfo is the single-pass summary of an agy transcript.jsonl.
type agyTranscriptInfo struct {
	Model       string
	Tokens      int
	FirstPrompt string
	TailContent string
	Busy        bool
	LastTime    time.Time
	Subagents   []agySubagentInfo
}

// agyInspectTranscript scans an agy transcript.jsonl in one pass to extract
// model, token totals, first user prompt, tail content for `/` filtering,
// busy/idle status, and spawned subagent ids.
func agyInspectTranscript(path string, budget int) agyTranscriptInfo {
	var info agyTranscriptInfo
	f, err := os.Open(path)
	if err != nil {
		return info
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	type pendingSpawn struct {
		role  string
		atype string
		ts    time.Time
	}
	var pendingSpawns []pendingSpawn
	var textParts []string
	var lastType, lastStatus string
	var lastHadTools bool

	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		// Fast path: only unmarshal lines we need metadata from, OR track last step
		// status/type cleanly.
		var ev agyEvent
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		lastType = ev.Type
		lastStatus = ev.Status
		lastHadTools = len(ev.ToolCalls) > 0
		if ev.CreatedAt != "" {
			if t, err := time.Parse(time.RFC3339, ev.CreatedAt); err == nil {
				info.LastTime = t
			}
		}

		switch ev.Type {
		case "USER_INPUT":
			content := rawAsString(ev.Content)
			for _, m := range userEnvelopeRe.FindAllStringSubmatch(content, -1) {
				body := strings.TrimSpace(m[1])
				if body == "" {
					continue
				}
				if info.FirstPrompt == "" {
					info.FirstPrompt = body
				}
				if budget > 0 {
					textParts = append(textParts, body)
				}
			}
		case "PLANNER_RESPONSE":
			if ev.Model != "" {
				info.Model = ev.Model
			}
			info.Tokens += ev.InputTokens + ev.CacheReadTokens + ev.OutputTokens
			if content := strings.TrimSpace(rawAsString(ev.Content)); content != "" && budget > 0 {
				textParts = append(textParts, content)
			}
			for _, tc := range ev.ToolCalls {
				if tc.Name == "invoke_subagent" {
					ts, _ := time.Parse(time.RFC3339, ev.CreatedAt)
					for _, sp := range agyParseSubagentSpawns(tc.Args, "") {
						pendingSpawns = append(pendingSpawns, pendingSpawn{role: sp.AgentDesc, atype: sp.AgentType, ts: ts})
					}
				}
			}
		case "INVOKE_SUBAGENT", "GENERIC":
			content := rawAsString(ev.Content)
			if strings.Contains(content, `"conversationId"`) {
				for _, m := range agySubagentIDRe.FindAllStringSubmatch(content, -1) {
					cid := m[1]
					sub := agySubagentInfo{ID: cid}
					if len(pendingSpawns) > 0 {
						sub.Role = pendingSpawns[0].role
						sub.Type = pendingSpawns[0].atype
						sub.Start = pendingSpawns[0].ts
						pendingSpawns = pendingSpawns[1:]
					}
					if sub.Start.IsZero() && ev.CreatedAt != "" {
						sub.Start, _ = time.Parse(time.RFC3339, ev.CreatedAt)
					}
					info.Subagents = append(info.Subagents, sub)
				}
			}
		}
	}

	// Busy when the last step is still RUNNING, or the turn hasn't reached a
	// completed tool-less PLANNER_RESPONSE / ERROR_MESSAGE.
	switch {
	case lastStatus == "RUNNING":
		info.Busy = true
	case lastType == "PLANNER_RESPONSE":
		info.Busy = lastHadTools
	case lastType == "USER_INPUT" || slices.Contains(agyResultTypes, lastType) || lastType == "ASK_QUESTION":
		info.Busy = true
	default:
		info.Busy = false
	}

	if budget > 0 && len(textParts) > 0 {
		var kept []string
		total := 0
		for i := len(textParts) - 1; i >= 0 && total < budget; i-- {
			kept = append(kept, textParts[i])
			total += len(textParts[i]) + 1
		}
		slices.Reverse(kept)
		joined := strings.ToLower(strings.Join(kept, "\n"))
		if len(joined) > budget {
			joined = joined[len(joined)-budget:]
		}
		info.TailContent = joined
	}
	return info
}

// buildAgyTree lists the human's Antigravity (agy) conversations as tree rows,
// grouped like Amp's and Codex's: by repo when the cwd exists, else by the cwd
// itself. Internal/subagent conversations are omitted.
func buildAgyTree(home, pwd string, days int, now int64, cacheOnly bool) sessionTree {
	root := agyRoot(home)
	brainDir := filepath.Join(root, "brain")
	if !isDir(brainDir) {
		return sessionTree{Now: now, Pwd: pwd, Home: home}
	}
	meta := loadAgyMetadata(root)
	cutoff := int64(0)
	if days > 0 {
		cutoff = now - int64(days)*86400
	}

	// Collect live agy session ids (exact PID -> presence lock join) so active
	// conversations show the live ● marker in the tree.
	liveIDs := map[string]bool{}
	for _, p := range agyRunningProcs(home) {
		if p.SessionID != "" {
			liveIDs[p.SessionID] = true
		}
	}

	// First pass: identify any spawned child subagent ids so even a live
	// subagent not yet marked is_internal in conversation_metadata.json is
	// excluded from top-level tree rows.
	paths := newestGlobAll(agyTranscriptPath(root, "*"))
	childIDs := map[string]bool{}
	infos := make(map[string]agyTranscriptInfo, len(paths))
	mtimes := make(map[string]int64, len(paths))
	var keptPaths []string

	for _, path := range paths {
		fi, err := os.Stat(path)
		if err != nil || fi.Size() == 0 {
			continue
		}
		mtime := fi.ModTime().Unix()
		if cutoff > 0 && mtime < cutoff {
			break // newest-first
		}
		id := agySessionIDFromPath(path)
		if id == "" {
			continue
		}
		if m, ok := meta[id]; ok && m.IsInternal {
			continue
		}
		info := agyInspectTranscript(path, contentBudget)
		for _, sub := range info.Subagents {
			childIDs[sub.ID] = true
		}
		infos[path] = info
		mtimes[path] = mtime
		keptPaths = append(keptPaths, path)
	}

	groups := map[string]*treeFolder{}
	repoCache := map[string]string{}
	var order []string

	for _, path := range keptPaths {
		id := agySessionIDFromPath(path)
		if childIDs[id] {
			continue
		}
		mtime := mtimes[path]
		info := infos[path]
		m := meta[id]
		cwd := m.Cwd
		label, dir := cwd, ""
		if cwd != "" && isDir(cwd) {
			dir = cwd
			if !cacheOnly {
				label = repoForCwd(cwd, home, repoCache)
			}
		}
		if label == "" {
			label = "Antigravity · unknown folder"
		}
		g := groups[label]
		if g == nil {
			g = &treeFolder{
				Cwd:      label,
				Dir:      dir,
				Slug:     claudeSlug(label),
				Expanded: cwd != "" && filepath.Clean(cwd) == filepath.Clean(pwd),
			}
			groups[label] = g
			order = append(order, label)
		}
		if g.Dir == "" {
			g.Dir = dir
		}
		title := firstNonEmpty(m.Title, m.Preview, info.FirstPrompt)
		live := liveIDs[id]
		g.Sessions = append(g.Sessions, treeSession{
			Agent:   AgentAgy,
			Path:    path,
			ID:      id,
			Mtime:   mtime,
			Live:    live,
			Snippet: collapsePreview(title),
			Model:   info.Model,
			Tokens:  int64(info.Tokens),
			cwd:     cwd,
			Repo:    label,
			Content: info.TailContent,
		})
		if live {
			g.Live++
		}
		if mtime > g.Mtime {
			g.Mtime = mtime
		}
	}

	tree := sessionTree{Now: now, Pwd: pwd, Home: home}
	for _, label := range order {
		g := groups[label]
		sortSessions(g.Sessions)
		tree.Folders = append(tree.Folders, *g)
	}
	sortFolders(tree.Folders)
	return tree
}

// newAgySession returns the newest non-internal agy transcript matching pwd
// that wasn't present in before. Used by `entire-tail --agent agy --wait-new`.
func newAgySession(home string, before map[string]bool, pwd string) string {
	root := agyRoot(home)
	meta := loadAgyMetadata(root)
	cleanPwd := filepath.Clean(pwd)
	for _, path := range newestGlobAll(agyTranscriptPath(root, "*")) {
		if before[path] {
			continue
		}
		fi, err := os.Stat(path)
		if err != nil || fi.Size() == 0 {
			continue
		}
		id := agySessionIDFromPath(path)
		if id == "" {
			continue
		}
		if m, ok := meta[id]; ok {
			if m.IsInternal {
				continue
			}
			if m.Cwd != "" && filepath.Clean(m.Cwd) != cleanPwd {
				continue
			}
			return path
		}
		// Metadata may lag behind the first step write; check last_conversations.json
		// or wait if another cwd owns it.
		if agyConversationID(root, cleanPwd) == id {
			return path
		}
	}
	return ""
}

// localSearchAgy searches all non-internal local Antigravity transcripts for
// query (case-insensitive substring match against user/assistant text and
// metadata title/preview), using the same scoring signals as localSearchClaude.
func localSearchAgy(home, query string) []*searchHit {
	root := agyRoot(home)
	if !isDir(filepath.Join(root, "brain")) || query == "" {
		return nil
	}
	meta := loadAgyMetadata(root)
	qLow := strings.ToLower(query)
	repoCache := map[string]string{}
	var out []*searchHit

	for _, path := range newestGlobAll(agyTranscriptPath(root, "*")) {
		id := agySessionIDFromPath(path)
		if id == "" {
			continue
		}
		m := meta[id]
		if m.IsInternal {
			continue
		}
		count, words, snippet := agySearchFile(path, m, qLow)
		if count == 0 {
			continue
		}
		repo := m.Cwd
		if m.Cwd != "" {
			repo = repoForCwd(m.Cwd, home, repoCache)
		}
		out = append(out, &searchHit{
			agent:       AgentAgy,
			id:          id,
			path:        path,
			localCount:  count,
			wordCount:   words,
			snippet:     snippet,
			displayName: firstNonEmpty(m.Title, m.Preview),
			cwd:         m.Cwd,
			repo:        repo,
			mtime:       statMtime(path),
		})
	}
	return out
}

func agySearchFile(path string, meta agyConvMeta, qLow string) (count, words int, snippet string) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	n := len(qLow)
	var wordSnip, subSnip string

	checkText := func(text string) {
		if text == "" {
			return
		}
		lt := strings.ToLower(text)
		for from := 0; ; {
			rel := strings.Index(lt[from:], qLow)
			if rel < 0 {
				break
			}
			idx := from + rel
			count++
			if standaloneAt(text, idx, n) {
				words++
				if wordSnip == "" {
					wordSnip = collapsePreview(cleanMatch(window(text, idx, n)))
				}
			} else if subSnip == "" {
				subSnip = collapsePreview(cleanMatch(window(text, idx, n)))
			}
			from = idx + n
		}
	}

	checkText(meta.Title)
	if meta.Preview != meta.Title {
		checkText(meta.Preview)
	}

	for sc.Scan() {
		for _, rec := range normalizeAgy(sc.Bytes(), time.UTC) {
			if (rec.Kind == KindUser || rec.Kind == KindAssistant) && rec.Body != "" {
				checkText(rec.Body)
			}
		}
	}
	return count, words, firstNonEmpty(wordSnip, subSnip)
}

// agyResumeCommand returns the shell command to resume an agy conversation by hand.
func agyResumeCommand(cwd, id string) string {
	if !validSessionID(id) {
		return ""
	}
	line := "agy --conversation " + shQuote(id)
	if cwd == "" {
		return line
	}
	return "cd " + shQuote(cwd) + " && " + line
}
