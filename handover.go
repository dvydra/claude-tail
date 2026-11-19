package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// handover.go implements `entire-tail handover`: enumerate today's Claude and Amp
// sessions, let the user group them (handover_picker.go), write a JSON manifest,
// and launch an interactive agent that enriches each group and writes one
// Obsidian handover doc per group (the handover-sessions skill). The pure parts
// (today-filter, manifest builder) are unit-tested; runHandover is the driver.

// handoverItem is one of today's sessions, distilled from the session tree.
type handoverItem struct {
	Agent        Agent
	SessionID    string
	Repo         string // owner/repo, else ~path
	Cwd          string
	Branch       string
	Title        string // cleaned snippet
	Live         bool
	LastActivity int64
	Tokens       int64
	Path         string // local transcript
}

// localMidnight returns the Unix time of the most recent local midnight at or
// before now.
func localMidnight(now int64, loc *time.Location) int64 {
	t := time.Unix(now, 0).In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).Unix()
}

// flattenToday collapses a session tree to sessions with activity at/after
// midnight and a transcript locator, sorted live-first then most-recent-first so
// the priority sessions lead.
func flattenToday(t sessionTree, midnight int64, home string) []handoverItem {
	cache := map[string]string{}
	var out []handoverItem
	for _, f := range t.Folders {
		for _, s := range f.Sessions {
			if s.Path == "" || s.Mtime < midnight {
				continue
			}
			cwd := firstNonEmpty(s.cwd, f.Dir, f.Cwd)
			out = append(out, handoverItem{
				Agent:        firstNonEmptyAgent(s.Agent, AgentClaude),
				SessionID:    s.ID,
				Repo:         repoForCwd(cwd, home, cache),
				Cwd:          cwd,
				Branch:       s.Branch,
				Title:        cleanTitle(s.Snippet),
				Live:         s.Live,
				LastActivity: s.Mtime,
				Tokens:       s.Tokens,
				Path:         s.Path,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Live != out[j].Live {
			return out[i].Live // live sessions first
		}
		return out[i].LastActivity > out[j].LastActivity
	})
	return out
}

var (
	reCmdName  = regexp.MustCompile(`<command-name>\s*/?([^<]+?)\s*</command-name>`)
	reAngleTag = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
)

const caveatBoilerplate = "Caveat: The messages below were generated"

// cleanTitle turns a raw session snippet into a human title for the picker:
// a slash-command session ("<command-name>progress</command-name> …") becomes
// "/progress"; command-output / resumed wrappers (local-command-caveat) have no
// real prompt, so they return "" (the picker shows a placeholder, `i` to preview);
// anything else is stripped of angle-bracket wrapper tags and whitespace-collapsed.
func cleanTitle(s string) string {
	s = strings.TrimSpace(s)
	if m := reCmdName.FindStringSubmatch(s); m != nil {
		return "/" + strings.TrimPrefix(strings.TrimSpace(m[1]), "/")
	}
	if strings.Contains(s, "local-command-caveat") || strings.Contains(s, caveatBoilerplate) {
		return ""
	}
	s = strings.Join(strings.Fields(reAngleTag.ReplaceAllString(s, " ")), " ")
	if len(s) < 4 {
		return ""
	}
	return s
}

// defaultTags selects live sessions by default (their own doc) and excludes ended
// ones — live work is the priority; opt ended sessions back in with x/1-9.
func defaultTags(items []handoverItem) []handoverTag {
	tags := make([]handoverTag, len(items))
	for i, it := range items {
		if !it.Live {
			tags[i] = tagExcluded
		}
	}
	return tags
}

// ── manifest ──────────────────────────────────────────────────────────────────

type manifestSession struct {
	SessionID        string   `json:"sessionId"`
	Agent            string   `json:"agent"`
	Cwd              string   `json:"cwd"`
	Repo             string   `json:"repo"`
	Title            string   `json:"title"`
	State            string   `json:"state"` // live|ended
	LastActivity     string   `json:"lastActivity"`
	Tokens           int64    `json:"tokens"`
	TranscriptPath   string   `json:"transcriptPath"`
	TrailUrls        []string `json:"trailUrls"`
	PrUrls           []string `json:"prUrls"`
	EntireSessionIds []string `json:"entireSessionIds"`
}

type manifestGroup struct {
	GroupID  string            `json:"groupId"`
	Thread   string            `json:"thread,omitempty"`
	Sessions []manifestSession `json:"sessions"`
}

type handoverManifest struct {
	Date             string          `json:"date"`
	GeneratedAt      string          `json:"generatedAt"`
	VaultHandoverDir string          `json:"vaultHandoverDir"`
	ThreadsEnabled   bool            `json:"threadsEnabled"`
	Groups           []manifestGroup `json:"groups"`
}

const defaultHandoverVault = "/Users/dvydra/Library/Mobile Documents/iCloud~md~obsidian/Documents"

// handoverVaultDir resolves the dated output directory:
// <root>/Entire/Handover/YYYY-MM-DD, where root is $ENTIRE_TAIL_HANDOVER_VAULT or
// the iCloud Obsidian default (docs live under the vault's Entire/ folder).
func handoverVaultDir(getenv func(string) string, now int64, loc *time.Location) string {
	root := firstNonEmpty(getenv("ENTIRE_TAIL_HANDOVER_VAULT"), defaultHandoverVault)
	date := time.Unix(now, 0).In(loc).Format("2006-01-02")
	return filepath.Join(root, "Entire", "Handover", date)
}

// Doc/example URLs use conventional placeholder atoms that the link regex can't
// tell from real ones, so a transcript quoting docs (e.g.
// https://entire.io/gh/org/repo/trails/N/) would otherwise leak into the manifest.
var (
	placeholderOwners = map[string]bool{"org": true, "owner": true, "o": true, "example": true, "acme": true, "myorg": true, "your-org": true}
	placeholderRepos  = map[string]bool{"repo": true, "r": true, "example": true, "name": true, "myrepo": true, "your-repo": true}
	placeholderIDs    = map[string]bool{"n": true, "id": true, "number": true, "x": true, "abc": true, "xxx": true}
)

// placeholderLink reports whether a scanned link is a documentation placeholder
// (org/repo/N and friends) rather than a real trail/PR reference.
func placeholderLink(ln sessionLink) bool {
	return placeholderOwners[strings.ToLower(ln.Owner)] ||
		placeholderRepos[strings.ToLower(ln.Repo)] ||
		placeholderIDs[strings.ToLower(ln.ID)]
}

// manifestSessionFrom builds a manifest session from an item + its extracted
// links (trails and PRs split by kind). Pure — links are injected.
func manifestSessionFrom(it handoverItem, links []sessionLink) manifestSession {
	state := "ended"
	if it.Live {
		state = "live"
	}
	trails, prs := []string{}, []string{}
	for _, ln := range links {
		if placeholderLink(ln) {
			continue // an example/doc URL like .../org/repo/trails/N/, not a real ref
		}
		if ln.Kind == "trail" {
			trails = append(trails, ln.URL)
		} else {
			prs = append(prs, ln.URL)
		}
	}
	return manifestSession{
		SessionID:        it.SessionID,
		Agent:            string(firstNonEmptyAgent(it.Agent, AgentClaude)),
		Cwd:              it.Cwd,
		Repo:             it.Repo,
		Title:            it.Title,
		State:            state,
		LastActivity:     time.Unix(it.LastActivity, 0).Format(time.RFC3339),
		Tokens:           it.Tokens,
		TranscriptPath:   handoverTranscript(it),
		TrailUrls:        trails,
		PrUrls:           prs,
		EntireSessionIds: []string{},
	}
}

func handoverTranscript(it handoverItem) string {
	if it.Agent == AgentAmp {
		return "https://ampcode.com/threads/" + it.SessionID
	}
	return it.Path
}

// buildManifest assembles the manifest; linksOf is injected so it's pure/testable
// (production passes extractLinks). With threads on, threadOf (a registry
// lookup) names each group's thread from the first of its sessions already
// registered to one; nil leaves Thread empty.
func buildManifest(groups []handoverGroup, vaultDir, date string, now int64, linksOf func(string) []sessionLink, threadsEnabled func() bool, threadOf func(agent, id string) (string, bool)) handoverManifest {
	m := handoverManifest{
		Date:             date,
		GeneratedAt:      time.Unix(now, 0).Format(time.RFC3339),
		VaultHandoverDir: vaultDir,
	}
	if threadsEnabled != nil {
		m.ThreadsEnabled = threadsEnabled()
	}
	for _, g := range groups {
		mg := manifestGroup{GroupID: g.GroupID}
		for _, it := range g.Sessions {
			ms := manifestSessionFrom(it, linksOf(it.Path))
			mg.Sessions = append(mg.Sessions, ms)
			if m.ThreadsEnabled && threadOf != nil && mg.Thread == "" {
				if slug, ok := threadOf(ms.Agent, ms.SessionID); ok {
					mg.Thread = slug
				}
			}
		}
		m.Groups = append(m.Groups, mg)
	}
	return m
}

func writeManifestTemp(m handoverManifest) (string, error) {
	f, err := os.CreateTemp("", "entire-tail-handover-*.json")
	if err != nil {
		return "", err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return "", err
	}
	return f.Name(), nil
}

// ── orchestration (driver) ────────────────────────────────────────────────────

// todaysSessions enumerates Claude, Amp, and Antigravity sessions with activity
// since local midnight (a 2-day crawl window is cheap and safely spans midnight).
func todaysSessions(home string, now int64, loc *time.Location) []handoverItem {
	tree := buildClaudeTree(home, "", 2, now, claudeLiveCwds(home))
	amp, _ := buildAmpTree(home, "", 2, now, false)
	tree = mergeAgentTrees(mergeAgentTrees(tree, amp), buildAgyTree(home, "", 2, now, false))
	return flattenToday(tree, localMidnight(now, loc), home)
}

func runHandover(cfg Config) {
	home := firstNonEmpty(os.Getenv("HOME"), mustHome())
	now := time.Now().Unix()
	loc := time.Local

	items := todaysSessions(home, now, loc)
	if len(items) == 0 {
		fmt.Fprintln(os.Stderr, "entire-tail: no Claude, Amp, or Antigravity sessions with activity today.")
		return
	}

	var groups []handoverGroup
	if ttyUsable() {
		theme := mustLoadTheme(cfg)
		g, ok := runHandoverPicker(items, home, theme, now)
		if !ok {
			fmt.Fprintln(os.Stderr, "entire-tail: handover aborted.")
			return
		}
		groups = g
	} else {
		printHandoverList(items)
		if !confirmYN(fmt.Sprintf("Write handover docs for these %d sessions (live only)?", len(items))) {
			return
		}
		groups = buildGroups(items, defaultTags(items))
	}
	if len(groups) == 0 {
		fmt.Fprintln(os.Stderr, "entire-tail: nothing selected.")
		return
	}

	date := time.Unix(now, 0).In(loc).Format("2006-01-02")
	vaultDir := handoverVaultDir(os.Getenv, now, loc)
	troot := threadsRoot(os.Getenv)
	manifest := buildManifest(groups, vaultDir, date, now, extractLinks, func() bool {
		_, err := os.Stat(filepath.Join(troot, ".enabled"))
		return err == nil
	}, func(agent, id string) (string, bool) { return lookupSession(troot, agent, id) })
	path, err := writeManifestTemp(manifest)
	if err != nil {
		die("cannot write manifest: " + err.Error())
	}

	total := 0
	for _, g := range groups {
		total += len(g.Sessions)
	}
	fmt.Fprintf(os.Stderr, "entire-tail: %d group(s), %d session(s) → %s\n", len(groups), total, vaultDir)

	// Hand off to the agent in-place (works in any terminal — zellij/tmux/iTerm).
	// Exec only returns on failure, in which case fall back to printing the command.
	if cfg.Agent == "amp" {
		if err := launchAmpHandover(path); err != nil {
			fmt.Fprintln(os.Stderr, "entire-tail: "+err.Error())
		}
		return
	}
	if cfg.Agent == "agy" {
		if err := launchAgyHandover(path); err != nil {
			fmt.Fprintln(os.Stderr, "entire-tail: "+err.Error())
		}
		return
	}
	agentBin := resolveClaudeBin(cfg, exec.LookPath, os.Stderr)
	if err := launchClaude(path, agentBin); err != nil {
		fmt.Fprintln(os.Stderr, "entire-tail: "+err.Error())
		printHandoverCmd(path, agentBin)
	}
}

func launchAmpHandover(manifestPath string) error {
	path, err := exec.LookPath("amp")
	if err != nil {
		return errors.New("amp not found on PATH")
	}
	fmt.Fprintln(os.Stderr, "entire-tail: launching amp to write the handover docs…")
	return syscall.Exec(path, []string{"amp", handoverPrompt(manifestPath)}, os.Environ())
}

func launchAgyHandover(manifestPath string) error {
	path, err := exec.LookPath("agy")
	if err != nil {
		return errors.New("agy not found on PATH")
	}
	fmt.Fprintln(os.Stderr, "entire-tail: launching agy to write the handover docs…")
	return syscall.Exec(path, []string{"agy", "-i", handoverPrompt(manifestPath)}, os.Environ())
}

func handoverPrompt(manifestPath string) string {
	return "Use the handover-sessions skill to write today's handover docs. Manifest JSON: " + manifestPath
}

// launchClaude replaces this process with an interactive agent (agentBin —
// `happy` by default, see resolveClaudeBin) seeded with the handover prompt, so
// the docs are written in the terminal the user ran the picker in. Both launchers
// take a positional prompt. syscall.Exec returns only on error.
func launchClaude(manifestPath, agentBin string) error {
	path, err := exec.LookPath(agentBin)
	if err != nil {
		return fmt.Errorf("%s not found on PATH", agentBin)
	}
	fmt.Fprintf(os.Stderr, "entire-tail: launching %s to write the handover docs…\n", agentBin)
	return syscall.Exec(path, []string{filepath.Base(agentBin), handoverPrompt(manifestPath)}, os.Environ())
}

func printHandoverCmd(manifestPath, agentBin string) {
	fmt.Fprintln(os.Stderr, "entire-tail: run this to generate the docs:")
	fmt.Fprintf(os.Stderr, "  %s %q\n", agentBin, handoverPrompt(manifestPath))
}

func printHandoverList(items []handoverItem) {
	fmt.Fprintf(os.Stderr, "Found %d Claude/Amp sessions from today:\n", len(items))
	for _, it := range items {
		state := "ended"
		if it.Live {
			state = "live"
		}
		fmt.Fprintf(os.Stderr, "  %-8s %-24s %-6s %s\n", shortID(it.SessionID), it.Repo, state, it.Title)
	}
}

func confirmYN(prompt string) bool {
	fmt.Fprintf(os.Stderr, "%s [y/N] ", prompt)
	sc := bufio.NewScanner(os.Stdin)
	if !sc.Scan() {
		return false
	}
	a := strings.ToLower(strings.TrimSpace(sc.Text()))
	return a == "y" || a == "yes"
}
