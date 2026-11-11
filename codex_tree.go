package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// codexHeadLines bounds how far into a rollout buildCodexTree looks for the
// first thing the human typed. The prompt sits after the session_meta and the
// developer prefill, so a few dozen lines is plenty.
const codexHeadLines = 64

// buildCodexTree lists the human's Codex sessions as tree rows, grouped like
// Amp's: by repo when the cwd still exists, else by the cwd itself. Subagent
// rollouts are left out (they belong to the thread that spawned them). The row
// title is Codex's own thread name from session_index.jsonl when it has one,
// else the first user message. Nothing here runs a subprocess except the git
// remote lookup repoForCwd does when cacheOnly is false.
func buildCodexTree(home, pwd string, days int, now int64, cacheOnly bool) sessionTree {
	names := codexThreadNames(home)
	cutoff := int64(0)
	if days > 0 {
		cutoff = now - int64(days)*86400
	}
	scanner := newCodexScanner(home)
	groups := map[string]*treeFolder{}
	repoCache := map[string]string{}
	var order []string
	for i, path := range scanner.list() {
		if i >= codexScanCap {
			break
		}
		fi, err := os.Stat(path)
		if err != nil {
			continue
		}
		mtime := fi.ModTime().Unix()
		if cutoff > 0 && mtime < cutoff {
			break // list() is newest-first
		}
		meta := scanner.meta(path)
		if meta.subagent {
			continue
		}
		id := codexRolloutID(path)
		cwd := meta.cwd
		label, dir := cwd, ""
		if cwd != "" && isDir(cwd) {
			dir = cwd
			if !cacheOnly {
				label = repoForCwd(cwd, home, repoCache)
			}
		}
		if label == "" {
			label = "Codex · unknown folder"
		}
		g := groups[label]
		if g == nil {
			g = &treeFolder{Cwd: label, Dir: dir, Slug: claudeSlug(label), Expanded: cwd != "" && filepath.Clean(cwd) == filepath.Clean(pwd)}
			groups[label] = g
			order = append(order, label)
		}
		if g.Dir == "" {
			g.Dir = dir
		}
		title := names[id]
		if title == "" {
			title = codexFirstPrompt(path)
		}
		g.Sessions = append(g.Sessions, treeSession{
			Agent: AgentCodex, Path: path, ID: id, Mtime: mtime,
			Snippet: collapsePreview(title), cwd: cwd, Repo: label, Content: codexTailContent(path, contentBudget),
		})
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

// codexRolloutID is the session id at the end of a rollout's file name:
// rollout-<date>T<time>-<uuid>.jsonl. That is the id `codex resume` takes.
func codexRolloutID(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if len(stem) >= 36 {
		return stem[len(stem)-36:]
	}
	return stem
}

// codexThreadNames reads ~/.codex/session_index.jsonl: one line per rename, so
// the last line for an id wins.
func codexThreadNames(home string) map[string]string {
	names := map[string]string{}
	f, err := os.Open(filepath.Join(home, ".codex", "session_index.jsonl"))
	if err != nil {
		return names
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var e struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
		}
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.ID != "" && e.ThreadName != "" {
			names[e.ID] = e.ThreadName
		}
	}
	return names
}

// codexFirstPrompt returns the first user turn in a rollout, with Codex's
// injected context already stripped by the adapter.
func codexFirstPrompt(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	// A rollout that only carries a review result has no typed prompt; its
	// "user action: review" line is the best title it has.
	note := ""
	for n := 0; n < codexHeadLines && sc.Scan(); n++ {
		for _, r := range normalizeCodex(sc.Bytes(), time.UTC) {
			if r.Kind == KindUser && strings.TrimSpace(r.Body) != "" {
				return r.Body
			}
			if r.Kind == KindTaskNote && note == "" {
				note = r.Body
			}
		}
	}
	return note
}

// codexTailContent is the newest message text in a rollout, lowercased, for
// the tree's `/` filter. It reads only the last 4×budget bytes of the file.
func codexTailContent(path string, budget int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	start := max(fi.Size()-int64(4*budget), 0)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	if start > 0 && len(lines) > 0 {
		lines = lines[1:] // the first line is cut mid-record
	}
	var parts []string
	total := 0
	for i := len(lines) - 1; i >= 0 && total < budget; i-- {
		for _, r := range normalizeCodex([]byte(lines[i]), time.UTC) {
			if (r.Kind == KindUser || r.Kind == KindAssistant) && r.Body != "" {
				parts = append(parts, r.Body)
				total += len(r.Body) + 1
			}
		}
	}
	slices.Reverse(parts)
	joined := strings.ToLower(strings.Join(parts, "\n"))
	if len(joined) > budget {
		joined = joined[len(joined)-budget:]
	}
	return joined
}
