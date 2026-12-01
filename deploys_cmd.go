package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// deploys_cmd.go — `entire-tail deploys`, and the per-session watch list the
// tail reads (deploywatch.go).
//
// A watch is registered by the agent itself (`entire-tail deploys watch`, run
// from inside Claude, so $CLAUDE_CODE_SESSION_ID names the session) and
// carried out by the tail on that session, which prints a line and sends an
// FYI as regions pick the commit up. The CLI returns at once, so the agent
// never blocks on a deploy.

const deploysUsage = `entire-tail deploys [<sha>] [--repo <dir>] [--fleet <dir>]
    Where <sha> (default HEAD) of the repo at --repo (default: the current repo)
    is pinned in fleet, per app, env and region. Exit 0 when every region has it.
entire-tail deploys watch [<sha>] [--repo <dir>] [--session <id>]
    Same check, then the tail on this session prints a line and sends an FYI
    each time the region counts change, until every region has it (48h max).
entire-tail deploys unwatch [<sha>|--all] [--session <id>]
entire-tail deploys watching [--session <id>]
entire-tail deploys wait [<sha>] [--repo <dir>]
    Foreground: print each change until every region has it.

Apps are found by their pins: any fleet app whose source-revision is a commit
of this repo (entiredb gives entire-core, entire-ci-webhooks, entire-backup…).
Fleet is ~/src/entirehq/fleet or $ENTIRE_TAIL_FLEET; its origin/main is read
as fetched (io.entire.repo-fetch fetches every 5 minutes). "Pinned" means the
promote PR merged; pods pick it up a few minutes later.`

// deployWatchTTL drops a watch that never completes (a commit on a branch
// that is never promoted, a region frozen on an old pin).
const deployWatchTTL = 48 * time.Hour

type deployWatch struct {
	Repo  string            `json:"repo"`
	Name  string            `json:"name"`
	SHA   string            `json:"sha"`
	Added time.Time         `json:"added"`
	Seen  map[string]string `json:"seen"` // "app/env" → "have/total" as the CLI printed it
}

type deployWatchFile struct {
	Watches []deployWatch `json:"watches"`
}

func deployWatchDir(home string) string {
	return filepath.Join(home, ".claude", "entire-tail", "deploys")
}

func deployWatchPath(home, sessionID string) string {
	if !trailSessionIDSafe.MatchString(sessionID) {
		return ""
	}
	return filepath.Join(deployWatchDir(home), sessionID+".json")
}

// readDeployWatches returns the session's watches; a missing or broken file is
// none, since a tail must keep running on a bad file.
func readDeployWatches(home, sessionID string) []deployWatch {
	p := deployWatchPath(home, sessionID)
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var f deployWatchFile
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	return f.Watches
}

// updateDeployWatches rewrites the session's list through fn (temp+rename).
// The CLI adds and the tail removes finished ones; both read just before they
// write, so the window for losing a concurrent edit is one rename.
func updateDeployWatches(home, sessionID string, fn func([]deployWatch) []deployWatch) error {
	p := deployWatchPath(home, sessionID)
	if p == "" {
		return fmt.Errorf("bad session id %q", sessionID)
	}
	ws := fn(readDeployWatches(home, sessionID))
	if len(ws) == 0 {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeTrailJSON(p, deployWatchFile{Watches: ws})
}

func runDeploys(args []string, home string, getenv func(string) string, out io.Writer) (int, error) {
	sub := ""
	if len(args) > 0 {
		switch args[0] {
		case "watch", "unwatch", "watching", "wait", "check":
			sub, args = args[0], args[1:]
		}
	}
	var repoDir, sha string
	fleet := deployFleetDir(home, getenv)
	sid := firstNonEmpty(getenv("CLAUDE_CODE_SESSION_ID"), getenv("ANTIGRAVITY_CONVERSATION_ID"))
	all := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		val := func() (string, error) {
			if k, v, ok := strings.Cut(a, "="); ok && strings.HasPrefix(k, "--") {
				return v, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("deploys: %s needs a value", a)
			}
			i++
			return args[i], nil
		}
		var err error
		switch {
		case a == "-h" || a == "--help":
			fmt.Fprintln(out, deploysUsage)
			return 0, nil
		case a == "--repo" || strings.HasPrefix(a, "--repo="):
			repoDir, err = val()
		case a == "--fleet" || strings.HasPrefix(a, "--fleet="):
			fleet, err = val()
		case a == "--session" || strings.HasPrefix(a, "--session="):
			sid, err = val()
		case a == "--all":
			all = true
		case strings.HasPrefix(a, "-"):
			return 2, fmt.Errorf("deploys: unknown option %s (try --help)", a)
		case sha == "":
			sha = a
		default:
			return 2, fmt.Errorf("deploys: one commit at a time (got %s and %s)", sha, a)
		}
		if err != nil {
			return 2, err
		}
	}
	needSession := func() error {
		if sid == "" {
			return fmt.Errorf("deploys %s: no session (run inside Claude/Antigravity, or pass --session <id>)", sub)
		}
		if !trailSessionIDSafe.MatchString(sid) {
			return fmt.Errorf("deploys %s: bad session id %q", sub, sid)
		}
		return nil
	}

	switch sub {
	case "watching":
		if err := needSession(); err != nil {
			return 2, err
		}
		ws := readDeployWatches(home, sid)
		if len(ws) == 0 {
			fmt.Fprintln(out, "no deploy watches on this session")
		}
		for _, w := range ws {
			fmt.Fprintf(out, "%s %s  (since %s)\n", w.Name, shortRev(w.SHA), w.Added.Local().Format("Jan 2 15:04"))
		}
		return 0, nil
	case "unwatch":
		if err := needSession(); err != nil {
			return 2, err
		}
		if !all && sha == "" {
			return 2, errors.New("deploys unwatch: name a commit, or --all")
		}
		n := 0
		err := updateDeployWatches(home, sid, func(ws []deployWatch) []deployWatch {
			var keep []deployWatch
			for _, w := range ws {
				if all || strings.HasPrefix(w.SHA, sha) {
					n++
					continue
				}
				keep = append(keep, w)
			}
			return keep
		})
		if err != nil {
			return 2, err
		}
		fmt.Fprintf(out, "stopped %d deploy watch(es)\n", n)
		return 0, nil
	}

	if sha == "" {
		sha = "HEAD"
	}
	repo, err := deployRepoDir(repoDir)
	if err != nil {
		return 2, err
	}
	st, err := checkDeploys(fleet, repo, sha, true)
	if err != nil {
		return 2, err
	}
	fmt.Fprint(out, deployReport(st))

	switch sub {
	case "watch":
		if err := needSession(); err != nil {
			return 2, err
		}
		if st.Done() {
			fmt.Fprintln(out, "Nothing to watch.")
			return 0, nil
		}
		w := deployWatch{Repo: repo, Name: st.Name, SHA: st.SHA, Added: time.Now().UTC(), Seen: st.Counts()}
		if err := updateDeployWatches(home, sid, func(ws []deployWatch) []deployWatch {
			var keep []deployWatch
			for _, o := range ws {
				if o.SHA != w.SHA || o.Repo != w.Repo {
					keep = append(keep, o)
				}
			}
			return append(keep, w)
		}); err != nil {
			return 2, err
		}
		fmt.Fprintf(out, "Watching. The tail on this session prints a line and sends you an FYI each time these counts change, until every region has %s. Stop with `entire-tail deploys unwatch %s`.\n", st.Short, st.Short)
		return 0, nil
	case "wait":
		prev := st.Counts()
		for !st.Done() {
			time.Sleep(30 * time.Second)
			next, err := checkDeploys(fleet, repo, st.SHA, true)
			if err != nil {
				fmt.Fprintln(out, "entire-tail: "+err.Error())
				continue
			}
			if line := deployChangeText(next, prev); line != "" {
				fmt.Fprintf(out, "%s  %s\n", time.Now().Format("15:04:05"), line)
			}
			st, prev = next, next.Counts()
		}
		return 0, nil
	}
	if st.Done() {
		return 0, nil
	}
	return 1, nil
}
