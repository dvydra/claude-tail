package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// trailignore.go — trails a session doesn't care about, saved per session.
//
// The tail tracks every trail the transcript names, which pulls in trails the
// session only looked at. `x` in the g panel, or `entire-tail trails ignore`
// (which Claude can run itself), adds a trail to the session's ignore list.
// The tracker reads the list every step, so an ignore takes effect within one
// poll, and it survives a tail restart. Two files per session, each with one
// writer kind, so the CLI and the tail never rewrite each other's data:
//   <id>.ignored.json  the ignore list (CLI and `x`)
//   <id>.tracked.json  what the tail is tracking now (the tail), for `trails tracked`

func trailIgnoreDir(home string) string {
	return filepath.Join(home, ".claude", "entire-tail", "trailignore")
}

var trailSessionIDSafe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func trailIgnorePath(home, sessionID, kind string) string {
	if !trailSessionIDSafe.MatchString(sessionID) {
		return ""
	}
	return filepath.Join(trailIgnoreDir(home), sessionID+"."+kind+".json")
}

type trailIgnoreFile struct {
	Ignored []string `json:"ignored"`
}

// readTrailIgnored returns the session's ignore list. A missing or broken file
// is an empty list: a tail must keep running on a bad file.
func readTrailIgnored(home, sessionID string) []string {
	p := trailIgnorePath(home, sessionID, "ignored")
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var f trailIgnoreFile
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	return f.Ignored
}

func writeTrailJSON(path string, v any) error {
	if path == "" {
		return fmt.Errorf("bad session id")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// setTrailIgnored adds (on) or removes (off) keys from the session's list.
// It reports whether anything changed.
func setTrailIgnored(home, sessionID string, on bool, keys ...string) (bool, error) {
	set := map[string]bool{}
	for _, k := range readTrailIgnored(home, sessionID) {
		set[k] = true
	}
	changed := false
	for _, k := range keys {
		if set[k] != on {
			changed = true
		}
		if on {
			set[k] = true
		} else {
			delete(set, k)
		}
	}
	if !changed {
		return false, nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return true, writeTrailJSON(trailIgnorePath(home, sessionID, "ignored"), trailIgnoreFile{Ignored: out})
}

// trailTrackedEntry is one change the tail is tracking, as `trails tracked`
// shows it.
type trailTrackedEntry struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Project string `json:"project,omitempty"` // "P32 · title"
	Title   string `json:"title,omitempty"`
	URL     string `json:"url,omitempty"`
	Pushing bool   `json:"pushing,omitempty"` // the session's own branch
}

type trailTrackedFile struct {
	Tracked []trailTrackedEntry `json:"tracked"`
}

func readTrailTracked(home, sessionID string) []trailTrackedEntry {
	p := trailIgnorePath(home, sessionID, "tracked")
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var f trailTrackedFile
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	return f.Tracked
}

var trailKeyForm = regexp.MustCompile(`^(gh|et)/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/[0-9]+$`)

// resolveTrailSelector turns what a person or agent typed into a key: a trail
// URL, a key (`et/dvydra/k3s-config/10`, `et/dvydra/-/32` for a project
// trail), or a label (`k3s-config/10`, `P32`) matched against what the
// session is tracking or has ignored.
func resolveTrailSelector(sel string, known []trailTrackedEntry) (string, error) {
	sel = strings.TrimSpace(sel)
	if r, ok := parseTrailRefURL(sel); ok {
		return r.Key(), nil
	}
	if trailKeyForm.MatchString(sel) {
		return sel, nil
	}
	var hits []string
	for _, e := range known {
		if strings.EqualFold(e.Label, sel) || strings.EqualFold(e.Key, sel) {
			hits = append(hits, e.Key)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return "", fmt.Errorf("%s: not tracked by this session; pass the trail's URL instead", sel)
	}
	return "", fmt.Errorf("%s is ambiguous (%s); pass the trail's URL instead", sel, strings.Join(hits, ", "))
}

// trailKeyLabel is a key as a person reads it: `k3s-config/10` or `P32`.
func trailKeyLabel(key string) string {
	p := strings.Split(key, "/")
	if len(p) != 4 {
		return key
	}
	if p[2] == "-" {
		return "P" + p[3]
	}
	return p[2] + "/" + p[3]
}

const trailIgnoreUsage = `entire-tail trails tracked|ignored [--session <id>]
entire-tail trails ignore|unignore <url|label|key>... [--session <id>]

The session defaults to $CLAUDE_CODE_SESSION_ID or $ANTIGRAVITY_CONVERSATION_ID,
so run from inside Claude or Antigravity it is that session. A label (k3s-config/10, P32)
must match a trail the session tracks; a URL always works. Ignoring a project trail drops all its changes.`

// runTrailIgnoreCommand handles `trails tracked|ignored|ignore|unignore`.
func runTrailIgnoreCommand(args []string, home string, getenv func(string) string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("trails: expected a subcommand")
	}
	sub := args[0]
	sid := firstNonEmpty(getenv("CLAUDE_CODE_SESSION_ID"), getenv("ANTIGRAVITY_CONVERSATION_ID"))
	var sels []string
	for i := 1; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--session" && i+1 < len(args):
			sid = args[i+1]
			i++
		case strings.HasPrefix(a, "--session="):
			sid = strings.TrimPrefix(a, "--session=")
		case a == "-h" || a == "--help":
			fmt.Fprintln(out, trailIgnoreUsage)
			return nil
		default:
			sels = append(sels, a)
		}
	}
	if sid == "" {
		return fmt.Errorf("trails %s: no session (run inside Claude/Antigravity, or pass --session <id>)", sub)
	}
	if !trailSessionIDSafe.MatchString(sid) {
		return fmt.Errorf("trails %s: bad session id %q", sub, sid)
	}
	tracked := readTrailTracked(home, sid)
	ignored := readTrailIgnored(home, sid)
	switch sub {
	case "tracked":
		if len(tracked) == 0 {
			fmt.Fprintln(out, "nothing tracked (no tail on this session, or no trails named)")
		}
		for _, e := range tracked {
			line := e.Label
			if e.Pushing {
				line += "  (this branch)"
			}
			if e.Title != "" {
				line += "  " + e.Title
			}
			if e.Project != "" {
				line += "  [" + e.Project + "]"
			}
			if e.URL != "" {
				line += "  " + e.URL
			}
			fmt.Fprintln(out, line)
		}
		if len(ignored) > 0 {
			fmt.Fprintf(out, "%d ignored (entire-tail trails ignored)\n", len(ignored))
		}
		return nil
	case "ignored":
		if len(ignored) == 0 {
			fmt.Fprintln(out, "nothing ignored")
		}
		for _, k := range ignored {
			fmt.Fprintln(out, trailKeyLabel(k)+"  "+k)
		}
		return nil
	case "ignore", "unignore":
		if len(sels) == 0 {
			return fmt.Errorf("trails %s: name at least one trail", sub)
		}
		known := append([]trailTrackedEntry(nil), tracked...)
		for _, k := range ignored {
			known = append(known, trailTrackedEntry{Key: k, Label: trailKeyLabel(k)})
		}
		keys := make([]string, 0, len(sels))
		for _, s := range sels {
			k, err := resolveTrailSelector(s, known)
			if err != nil {
				return err
			}
			keys = append(keys, k)
		}
		on := sub == "ignore"
		if _, err := setTrailIgnored(home, sid, on, keys...); err != nil {
			return err
		}
		verb := "ignored"
		if !on {
			verb = "tracking again"
		}
		labels := make([]string, len(keys))
		for i, k := range keys {
			labels[i] = trailKeyLabel(k)
		}
		fmt.Fprintln(out, verb+": "+strings.Join(labels, ", "))
		return nil
	}
	return fmt.Errorf("trails: unknown subcommand %q", sub)
}

// trailTrackedEntries is what the tracker publishes for `trails tracked`.
func trailTrackedEntries(states []changeState, pushingKey string) []trailTrackedEntry {
	out := make([]trailTrackedEntry, 0, len(states))
	for _, s := range states {
		e := trailTrackedEntry{Key: s.Ref.Key(), Label: s.Ref.Label(), Title: s.Title, URL: s.URL, Pushing: s.Ref.Key() == pushingKey}
		if s.ProjectNumber > 0 {
			e.Project = "P" + strconv.Itoa(s.ProjectNumber)
			if s.ProjectTitle != "" {
				e.Project += " · " + s.ProjectTitle
			}
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pushing != out[j].Pushing {
			return out[i].Pushing
		}
		return out[i].Key < out[j].Key
	})
	return out
}
