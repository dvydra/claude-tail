package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// entire.go sources the session tree from the `entire` CLI's cloud inventory
// (`entire api /me/sessions`) instead of crawling ~/.claude. Entire returns rich
// per-session metadata — a generated title, repo, agent/model, checkpoint counts,
// last-activity — for every tracked session across every repo, so the listing
// needs no local file reads at all. A session's uuid still maps to its local
// jsonl (when present on this machine), which is resolved lazily for tailing and
// for `claude --resume`.

// entireSession is one row from /api/v1/me/sessions.
type entireSession struct {
	SessionID       string `json:"sessionId"`
	DisplayName     string `json:"displayName"`
	CustomName      string `json:"customName"`
	Prompt          string `json:"prompt"`
	Agent           string `json:"agent"`
	Model           string `json:"model"`
	Repo            string `json:"repo_full_name"`
	StartedAt       string `json:"startedAt"`
	LastActivityAt  string `json:"lastActivityAt"`
	CheckpointCount int    `json:"checkpointCount"`
	StepCount       int    `json:"stepCount"`

	InputTokens         int64 `json:"inputTokens"`
	OutputTokens        int64 `json:"outputTokens"`
	CacheCreationTokens int64 `json:"cacheCreationTokens"`
	CacheReadTokens     int64 `json:"cacheReadTokens"`
}

// spend is the session's headline token count: model input + output + cache
// writes. Cache reads (re-reading context) are excluded — they dwarf everything
// and don't reflect work done.
func (s entireSession) spend() int64 {
	return s.InputTokens + s.OutputTokens + s.CacheCreationTokens
}

// entireAvailable reports whether the `entire` CLI is on PATH.
func entireAvailable() bool {
	_, err := exec.LookPath("entire")
	return err == nil
}

const entireCacheTTL = 10 * time.Minute

// cachedEntireSessions returns the entire session inventory, preferring a fresh
// on-disk cache so repeat picker opens are instant (the live /me/sessions call
// can take several seconds). On a cold or stale cache it does the live fetch,
// prints a one-line note, and refreshes the cache; a stale cache is reused if the
// live fetch fails.
func cachedEntireSessions() ([]entireSession, error) {
	cp := entireCachePath()
	fi, statErr := os.Stat(cp)
	if statErr == nil && time.Since(fi.ModTime()) < entireCacheTTL {
		if s, err := readEntireCache(cp); err == nil && len(s) > 0 {
			return s, nil
		}
	}
	if !entireAvailable() { // no CLI to fetch with — use a stale cache if present
		return readEntireCache(cp)
	}
	fmt.Fprintln(os.Stderr, "entire-tail: fetching sessions from entire… (cached for a few minutes; --local skips it)")
	sessions, err := fetchEntireSessions()
	if err != nil || len(sessions) == 0 {
		if statErr == nil { // live fetch failed — fall back to a stale cache
			if s, cerr := readEntireCache(cp); cerr == nil && len(s) > 0 {
				return s, nil
			}
		}
		return sessions, err
	}
	writeEntireCache(cp, sessions)
	return sessions, nil
}

func entireCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "entire-tail", "sessions.json")
}

type entireCacheBody struct {
	Sessions []entireSession `json:"sessions"`
}

func readEntireCache(path string) ([]entireSession, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var body entireCacheBody
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, err
	}
	return body.Sessions, nil
}

func writeEntireCache(path string, sessions []entireSession) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if data, err := json.Marshal(entireCacheBody{Sessions: sessions}); err == nil {
		_ = os.WriteFile(path, data, 0o600)
	}
}

// localTimezone returns the IANA zone name (e.g. "Australia/Melbourne") from
// /etc/localtime, falling back to $TZ then UTC. The sessions API requires it.
func localTimezone() string {
	if p, err := os.Readlink("/etc/localtime"); err == nil {
		if i := strings.LastIndex(p, "zoneinfo/"); i >= 0 {
			return p[i+len("zoneinfo/"):]
		}
	}
	if tz := os.Getenv("TZ"); tz != "" {
		return tz
	}
	return "UTC"
}

// fetchEntireSessions pulls the user's tracked sessions from their Entire cell,
// newest-first is not guaranteed (buildEntireTree sorts). It times out so a slow
// or offline network degrades to the local crawl rather than hanging.
func fetchEntireSessions() ([]entireSession, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	path := "/api/v1/me/sessions?timezone=" + localTimezone()
	out, err := exec.CommandContext(ctx, "entire", "api", "--to", "cell", path).Output()
	if err != nil {
		return nil, err
	}
	var body struct {
		Sessions []entireSession `json:"sessions"`
	}
	if err := json.Unmarshal(out, &body); err != nil {
		return nil, err
	}
	return body.Sessions, nil
}

// buildSessionTree builds the picker tree. The complete local ~/.claude crawl is
// the base (every session on this machine). Unless forceLocal, it's regrouped by
// repo and enriched with entire's cloud metadata — titles + cross-machine
// sessions. To stay instant, the default only uses a warm on-disk cache of that
// metadata (never a blocking fetch); pass cloud=true (--cloud) to refresh it.
//
//	--local   → pure folder-grouped crawl (no git, no cloud). Fastest / offline.
//	default   → repo-grouped local + entire titles from cache if warm.
//	--cloud   → refresh entire's metadata (slow once), then enrich.
func buildSessionTree(home, pwd string, days int, now int64, forceLocal, cloud bool) sessionTree {
	local := buildClaudeTree(home, pwd, days, now, claudeLiveCwds(home))
	// Exact per-session activity, when the tap daemon is running. Reads one
	// small cached file — no network, no process scanning, so the tree stays
	// instant whether or not the daemon is up.
	if act, ok := readTapActive(home); ok {
		applyTapActivity(&local, act, now*1000)
	}
	// Which of these is the agent one pane away (nearby.go). Applied to the
	// local crawl so it survives the regroup below — mergeEntire copies the
	// sessions across rather than rebuilding them.
	near := nearbySessions(home, os.Getenv)
	applyNearby(&local, near)
	if forceLocal {
		ensureCurrentDirFolder(&local, pwd, now)
		amp, _ := buildAmpTree(home, pwd, days, now, true)
		merged := mergeAgentTrees(mergeAgentTrees(mergeAgentTrees(local, amp), buildCodexTree(home, pwd, days, now, true)), buildAgyTree(home, pwd, days, now, true))
		applyNearby(&merged, near)
		return merged
	}
	var sessions []entireSession
	if cloud {
		sessions, _ = cachedEntireSessions() // may fetch (slow), warms the cache
	} else {
		sessions, _ = readEntireCache(entireCachePath()) // warm cache only — no network
	}
	// mergeEntire with no cloud data still regroups the complete local set by repo
	// (via each cwd's git remote), so the default is repo-grouped and fast.
	tree := mergeEntire(local, sessions, home, days, now)
	amp, _ := buildAmpTree(home, pwd, days, now, false)
	merged := mergeAgentTrees(mergeAgentTrees(mergeAgentTrees(tree, amp), buildCodexTree(home, pwd, days, now, false)), buildAgyTree(home, pwd, days, now, false))
	applyNearby(&merged, near)
	return merged
}

// ensureCurrentDirFolder guarantees the folder-grouped local tree contains the
// current directory (even with zero sessions), so it's always visible and can be
// `n`-ed from the picker. Mtime=now floats the empty group to the top of the
// non-live folders, where the cursor lands.
func ensureCurrentDirFolder(t *sessionTree, pwd string, now int64) {
	slug := claudeSlug(pwd)
	for i := range t.Folders {
		if t.Folders[i].Slug == slug {
			return
		}
	}
	t.Folders = append(t.Folders, treeFolder{Slug: slug, Cwd: pwd, Dir: pwd, Mtime: now})
	sortFolders(t.Folders)
}

// mergeEntire regroups the complete local tree by repo and folds in entire's
// cloud metadata: a tracked session gets entire's canonical repo + generated
// title; an untracked local session is grouped by its cwd's git remote (else its
// folder path). Cloud-only sessions (tracked elsewhere, not on this machine) are
// appended with no local path so they list but can't be tailed here.
func mergeEntire(local sessionTree, sessions []entireSession, home string, days int, now int64) sessionTree {
	byID := make(map[string]entireSession, len(sessions))
	for _, es := range sessions {
		byID[es.SessionID] = es
	}

	repoCache := map[string]string{}
	groups := map[string]*treeFolder{}
	var order []string
	add := func(repo string, s treeSession) {
		g, ok := groups[repo]
		if !ok {
			g = &treeFolder{Cwd: repo, Slug: repo}
			groups[repo] = g
			order = append(order, repo)
		}
		g.Sessions = append(g.Sessions, s)
		if s.Mtime > g.Mtime {
			g.Mtime = s.Mtime
		}
		// A real local dir for the repo group, for `n` — the checkout, not one
		// task's worktree, and one that still EXISTS (see newSessionDir).
		if g.Dir == "" && s.cwd != "" {
			g.Dir = newSessionDir(s.cwd)
		}
		if s.Live {
			g.Live++
		}
	}

	seen := map[string]bool{}
	for fi := range local.Folders {
		f := local.Folders[fi]
		for _, s := range f.Sessions {
			seen[s.ID] = true
			repo := ""
			if es, ok := byID[s.ID]; ok {
				repo = es.Repo
				if es.DisplayName != "" {
					s.Snippet = es.DisplayName // entire's title beats the raw snippet
				}
				s.Tokens, s.Model, s.Prompt, s.Msgs = es.spend(), es.Model, es.Prompt, es.CheckpointCount
			}
			if repo == "" {
				repo = repoForCwd(f.Cwd, home, repoCache)
			}
			add(repo, s)
		}
	}

	// Cloud-only sessions (tracked, but their jsonl isn't on this machine).
	var cutoff int64
	if days > 0 {
		cutoff = now - int64(days)*86400
	}
	for _, es := range sessions {
		if es.SessionID == "" || seen[es.SessionID] {
			continue
		}
		mt := parseEntireTime(es.LastActivityAt)
		if cutoff > 0 && mt > 0 && mt < cutoff {
			continue
		}
		repo := es.Repo
		if repo == "" {
			repo = "(unknown repo)"
		}
		add(repo, treeSession{
			Agent:   AgentClaude,
			ID:      es.SessionID,
			Snippet: collapsePreview(firstNonEmpty(es.CustomName, es.DisplayName, es.Prompt)),
			Mtime:   mt,
			Msgs:    es.CheckpointCount,
			Tokens:  es.spend(),
			Model:   es.Model,
			Prompt:  es.Prompt,
			Live:    now-mt < recentLiveWindow,
		})
	}

	curRepo := repoForCwd(local.Pwd, home, repoCache)
	// Always surface the current directory's group, even with zero sessions, so it
	// can be `n`-ed straight from the picker. Dir points at the real cwd for `n`.
	if _, ok := groups[curRepo]; !ok {
		groups[curRepo] = &treeFolder{Cwd: curRepo, Slug: curRepo, Dir: local.Pwd, Mtime: now}
		order = append(order, curRepo)
	}
	tree := sessionTree{Now: now, Home: home, Pwd: local.Pwd, CurrentGroup: curRepo}
	for _, repo := range order {
		g := groups[repo]
		sort.SliceStable(g.Sessions, func(i, j int) bool { return g.Sessions[i].Mtime > g.Sessions[j].Mtime })
		tree.Folders = append(tree.Folders, *g)
	}
	sortFolders(tree.Folders)
	// Open on the current repo's group when it's present, else the most recent.
	expanded := false
	for i := range tree.Folders {
		if tree.Folders[i].Cwd == curRepo {
			tree.Folders[i].Expanded = true
			expanded = true
			break
		}
	}
	if !expanded && len(tree.Folders) > 0 {
		tree.Folders[0].Expanded = true
	}
	// …but if an agent is running beside this pane, that's the group to open —
	// it's the one the user is coming back to, and its row has to be RENDERED
	// before initialCursor can put the cursor on it.
	if fi, _, prox := nearbyCursor(tree); prox > paneFar {
		tree.Folders[fi].Expanded = true
	}
	return tree
}

// repoForCwd maps a working directory to an "owner/repo" group via its git
// origin remote, caching per cwd. Falls back to the tilde-abbreviated path when
// the dir isn't a git repo (so nothing is lost, just grouped by folder).
func repoForCwd(cwd, home string, cache map[string]string) string {
	if v, ok := cache[cwd]; ok {
		return v
	}
	repo := parseGitRemote(gitOriginURL(cwd))
	if repo == "" {
		// git can't answer for a directory that no longer exists, and a worktree's
		// directory is DELETED once its work merges — so every finished worktree
		// used to fall through to the path fallback below and become its own orphan
		// group, right next to the repo group its sessions belong in.
		//
		// The parent checkout is still recoverable from the path itself, without
		// asking git anything: worktrees live at `<checkout>/.claude/worktrees/<name>`
		// by convention, and that checkout is usually still on disk.
		if parent := worktreeParent(cwd); parent != "" {
			repo = parseGitRemote(gitOriginURL(parent))
		}
	}
	if repo == "" {
		repo = tildify(cwd, home)
	}
	cache[cwd] = repo
	return repo
}

// newSessionDir is where `n` on a group holding a session at cwd should cd.
//
// Worktree sessions collapse into their repo group (worktreeParent), and the
// newest of them is usually the one you were just working in — so the first
// cwd a group sees is, most days, some task's worktree, and `n` on
// ~/src/entiredb would land in .claude/worktrees/<whatever-was-last>. A repo
// group's `n` means the checkout. The worktree itself is the fallback when the
// checkout is gone, and "" when neither exists: a deleted worktree is not an
// `n` target either.
func newSessionDir(cwd string) string {
	if parent := worktreeParent(cwd); parent != "" && isDir(parent) {
		return parent
	}
	if isDir(cwd) {
		return cwd
	}
	return ""
}

// worktreeParent returns the checkout a worktree path was cut from, or "" when
// cwd isn't inside one. It strips at the FIRST `.claude/worktrees/` segment, so a
// session that ran in a subdirectory of a worktree
// (`<checkout>/.claude/worktrees/<name>/sub/dir`) still resolves to the checkout.
// Pure string work on purpose — it has to keep working for a path that's gone.
func worktreeParent(cwd string) string {
	const marker = "/.claude/worktrees/"
	if i := strings.Index(cwd, marker); i > 0 {
		return cwd[:i]
	}
	return ""
}

func gitOriginURL(cwd string) string {
	return gitOutput("-C", cwd, "config", "--get", "remote.origin.url")
}

// parseGitRemote reduces a git remote URL to "owner/repo". Handles scp-style
// (git@host:owner/repo.git), https/ssh URLs, and a trailing .git; returns "" for
// an empty/unrecognizable remote.
func parseGitRemote(u string) string {
	if u == "" {
		return ""
	}
	u = strings.TrimSuffix(u, ".git")
	if i := strings.Index(u, "://"); i >= 0 { // scheme://host/owner/repo
		if _, after, ok := strings.Cut(u[i+3:], "/"); ok {
			u = after
		}
	} else if i := strings.IndexByte(u, ':'); i >= 0 && !strings.Contains(u[:i], "/") {
		u = u[i+1:] // scp-style host:owner/repo
	}
	parts := strings.Split(strings.Trim(u, "/"), "/")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	return ""
}

func parseEntireTime(s string) int64 {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Unix()
	}
	return 0
}

// workspaceCwd is where a resumed session opens — the workspace's panes and the
// `?` panel's resume line: the cwd the session is in NOW (sessionCwdNow), when
// that still exists. A session that ran EnterWorktree keeps its id but moves
// its transcript under the worktree's project dir, so resuming it from the
// checkout it started in opened the agent, the tail and the shell all in the
// wrong tree. A worktree that has since been removed (the normal end state
// once its work merges) falls back to where the session started, rather than
// cd'ing into nothing.
func workspaceCwd(path string) string {
	if d := sessionCwdNow(path); d != "" && isDir(d) {
		return d
	}
	return sessionCwd(path)
}

// sessionCwd reads a Claude session's recorded working directory from the
// transcript's head (where it STARTED), falling back to the file's parent dir.
func sessionCwd(path string) string {
	if cwd := loadClaudeMeta(path).Cwd; cwd != "" {
		return cwd
	}
	return filepath.Dir(path)
}
