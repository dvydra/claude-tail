package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// deploys.go — "is this commit deployed?", read from the fleet repo.
//
// Every app overlay in fleet (apps/<app>/overlays/eks-<env>-<region>/
// kustomization.yaml) carries a `fleet.entire.io/source-revision` annotation:
// the commit of the source repo it runs, written by the auto-merged promote PR.
// A commit is in a region when it is an ancestor of that region's pin.
//
// The app name does not say which repo it is built from (entire-core,
// entire-ci-webhooks and entire-backup all come from entiredb), so the apps are
// found by the pins themselves: a pin belongs to the repo when the repo has that
// commit. The pin is what the promote PR wrote; pods pick it up a few minutes
// later, so this says "pinned", not "running".
//
// Everything reads local clones: fleet's origin/main and the source repo. The
// io.entire.repo-fetch LaunchAgent fetches both every 5 minutes.

const deployAnnotation = "fleet.entire.io/source-revision"

// deployGit runs git in dir with optional stdin. A var so tests never need real
// clones; the exit status matters (merge-base --is-ancestor answers with it).
var deployGit = func(dir, stdin string, args ...string) (string, error) {
	timeout := 20 * time.Second
	if len(args) > 0 && args[0] == "fetch" {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.WaitDelay = time.Second
	// entiredb is a partial clone: asking about a commit it doesn't have
	// would make git fetch it from the promisor remote, one object at a time
	// (and fail on a pin from another repo). Only an explicit fetch fetches.
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil && stderr.Len() > 0 {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return string(out), err
}

type deployPin struct {
	App, Env, Region, Rev string
}

// deployOverlay splits an overlay dir name: eks-prod-us-east-2 → prod,
// us-east-2; eks-prod-ap-south-1-indexer → prod, ap-south-1-indexer.
func deployOverlay(name string) (env, region string) {
	name = strings.TrimPrefix(name, "eks-")
	env, region, _ = strings.Cut(name, "-")
	if region == "" {
		region = env
	}
	return env, region
}

// parseDeployPins reads `git grep <annotation> origin/main -- apps` output.
// One pin per file: the first annotation wins.
func parseDeployPins(out string) []deployPin {
	var pins []deployPin
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		i := strings.Index(line, deployAnnotation+":")
		if i < 0 {
			continue
		}
		file, _, ok := strings.Cut(line[:i], ".yaml:")
		if !ok {
			continue
		}
		file = file[strings.Index(file, ":")+1:] // drop the "origin/main:" ref
		if seen[file] {
			continue
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(file, "apps/"), "/kustomization")
		app, overlay, ok := strings.Cut(rest, "/overlays/")
		if !ok || strings.Contains(overlay, "/") {
			continue
		}
		rev := strings.Trim(strings.TrimSpace(line[i+len(deployAnnotation)+1:]), `"'`)
		if rev == "" {
			continue
		}
		seen[file] = true
		env, region := deployOverlay(overlay)
		pins = append(pins, deployPin{App: app, Env: env, Region: region, Rev: rev})
	}
	return pins
}

const (
	deployHas = iota
	deployMissing
	deployUnknown   // the pin's commit isn't in the local clone yet
	deployNotNeeded // nothing between the pin and the commit is in the app's deploy paths
)

type deployCell struct {
	Region, Rev string
	State       int
	Need        string    // missing: the oldest commit since the pin in the app's deploy paths
	NeedAt      time.Time // its commit time
	NeedFile    string    // one of its files that matched
}

type deployEnv struct {
	Env   string
	Cells []deployCell
}

func (e deployEnv) count() (have, total int) {
	for _, c := range e.Cells {
		if c.State == deployHas || c.State == deployNotNeeded {
			have++
		}
	}
	return have, len(e.Cells)
}

type deployApp struct {
	App      string
	Envs     []deployEnv
	Filtered bool   // the repo's deploy path filters cover this app
	Stuck    string // why its deploy looks stuck, or ""
	Hint     string // a softer note for an app with no filter, or ""
}

// nothingToDeploy reports whether no region needs a new pin for the commit:
// nothing since any of its pins touched its deploy paths.
func (a deployApp) nothingToDeploy() bool {
	for _, e := range a.Envs {
		for _, c := range e.Cells {
			if c.State != deployNotNeeded {
				return false
			}
		}
	}
	return true
}

type deployStatus struct {
	Repo, Name string // the source repo's path and its dir name
	SHA, Short string
	Fleet      string // fleet origin/main, short
	Apps       []deployApp
}

// Done reports whether every region of every app has the commit.
func (s deployStatus) Done() bool {
	if len(s.Apps) == 0 {
		return false
	}
	for _, a := range s.Apps {
		for _, e := range a.Envs {
			if h, t := e.count(); h != t {
				return false
			}
		}
	}
	return true
}

// Counts is "app/env" → "have/total", the thing a watch compares.
func (s deployStatus) Counts() map[string]string {
	m := map[string]string{}
	for _, a := range s.Apps {
		for _, e := range a.Envs {
			h, t := e.count()
			m[a.App+"/"+e.Env] = fmt.Sprintf("%d/%d", h, t)
		}
		if a.Stuck != "" {
			m[a.App+"/stuck"] = a.Stuck
		}
	}
	return m
}

func deployEnvRank(env string) int {
	switch env {
	case "dev":
		return 0
	case "staging":
		return 1
	case "prod":
		return 2
	}
	return 3
}

// checkDeploys works out where sha (a commit of repo) is pinned in fleet.
// fetch allows one `git fetch` of repo when a matched app's pin is a commit
// the clone hasn't seen yet.
func checkDeploys(fleet, repo, sha string, fetch bool) (deployStatus, error) {
	st := deployStatus{Repo: repo, Name: deployRepoName(repo)}
	out, err := deployGit(repo, "", "rev-parse", "--verify", "--quiet", sha+"^{commit}")
	if err != nil {
		return st, fmt.Errorf("%s is not a commit in %s", sha, repo)
	}
	st.SHA = strings.TrimSpace(out)
	st.Short = st.SHA[:min(7, len(st.SHA))]
	if out, err := deployGit(fleet, "", "rev-parse", "--short", "origin/main"); err == nil {
		st.Fleet = strings.TrimSpace(out)
	} else {
		return st, fmt.Errorf("fleet clone at %s: %v", fleet, err)
	}
	out, err = deployGit(fleet, "", "grep", "-F", deployAnnotation+":", "origin/main", "--", "apps")
	if err != nil {
		return st, fmt.Errorf("reading fleet pins: %v", err)
	}
	pins := parseDeployPins(out)

	resolve := func() (map[string]string, error) {
		var revs []string
		seen := map[string]bool{}
		for _, p := range pins {
			if !seen[p.Rev] {
				seen[p.Rev] = true
				revs = append(revs, p.Rev)
			}
		}
		in := ""
		for _, r := range revs {
			in += r + "^{commit}\n"
		}
		out, err := deployGit(repo, in, "cat-file", "--batch-check=%(objectname)")
		if err != nil {
			return nil, err
		}
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		full := map[string]string{}
		for i, r := range revs {
			if i < len(lines) && !strings.Contains(lines[i], " ") && len(lines[i]) >= 40 {
				full[r] = lines[i]
			}
		}
		return full, nil
	}
	full, err := resolve()
	if err != nil {
		return st, fmt.Errorf("reading %s: %v", repo, err)
	}
	matched := func() map[string]bool {
		m := map[string]bool{}
		for _, p := range pins {
			if full[p.Rev] != "" {
				m[p.App] = true
			}
		}
		return m
	}
	apps := matched()
	if fetch {
		for _, p := range pins {
			if apps[p.App] && full[p.Rev] == "" {
				if _, err := deployGit(repo, "", "fetch", "--quiet", "origin"); err == nil {
					if f, err := resolve(); err == nil {
						full, apps = f, matched()
					}
				}
				break
			}
		}
	}

	// One ancestry check per distinct pinned commit.
	has := map[string]bool{}
	for _, f := range full {
		if _, done := has[f]; done {
			continue
		}
		_, err := deployGit(repo, "", "merge-base", "--is-ancestor", st.SHA, f)
		has[f] = err == nil
	}

	byApp := map[string]map[string][]deployCell{}
	for _, p := range pins {
		if !apps[p.App] {
			continue
		}
		c := deployCell{Region: p.Region, Rev: p.Rev, State: deployUnknown}
		if f := full[p.Rev]; f != "" {
			c.State = deployMissing
			if has[f] {
				c.State = deployHas
			}
		}
		if byApp[p.App] == nil {
			byApp[p.App] = map[string][]deployCell{}
		}
		byApp[p.App][p.Env] = append(byApp[p.App][p.Env], c)
	}
	for app, envs := range byApp {
		a := deployApp{App: app}
		for env, cells := range envs {
			sort.Slice(cells, func(i, j int) bool { return cells[i].Region < cells[j].Region })
			a.Envs = append(a.Envs, deployEnv{Env: env, Cells: cells})
		}
		sort.Slice(a.Envs, func(i, j int) bool {
			ri, rj := deployEnvRank(a.Envs[i].Env), deployEnvRank(a.Envs[j].Env)
			if ri != rj {
				return ri < rj
			}
			return a.Envs[i].Env < a.Envs[j].Env
		})
		st.Apps = append(st.Apps, a)
	}
	sort.Slice(st.Apps, func(i, j int) bool { return st.Apps[i].App < st.Apps[j].App })
	if len(st.Apps) == 0 {
		return st, fmt.Errorf("no fleet app is pinned to a commit of %s", repo)
	}
	analyseDeployGaps(&st, full)
	return st, nil
}

// deployEnvSummary is "prod 6/7" plus what isn't there yet.
func deployEnvSummary(e deployEnv, detail bool) string {
	h, t := e.count()
	s := fmt.Sprintf("%s %d/%d", e.Env, h, t)
	if !detail || h == t {
		return s
	}
	// Regions waiting on the same pin read as one group; when every region of
	// the env is on that one pin, "at c9cf38d" says it all.
	group := func(state int, label string) {
		var revs []string
		by := map[string][]string{}
		for _, c := range e.Cells {
			if c.State != state {
				continue
			}
			r := shortRev(c.Rev)
			if by[r] == nil {
				revs = append(revs, r)
			}
			by[r] = append(by[r], c.Region)
		}
		if len(revs) == 0 {
			return
		}
		var parts []string
		for _, r := range revs {
			if len(by[r]) == len(e.Cells) {
				parts = append(parts, "at "+r)
			} else {
				parts = append(parts, strings.Join(by[r], ", ")+" at "+r)
			}
		}
		s += " (" + label + strings.Join(parts, "; ") + ")"
	}
	group(deployMissing, "")
	group(deployUnknown, "pin not fetched yet: ")
	return s
}

func shortRev(r string) string { return r[:min(7, len(r))] }

// deployReport is the CLI's table: a header, then one row per app.
func deployReport(s deployStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s · fleet origin/main %s (pinned in fleet; pods follow a few minutes later)\n", s.Name, s.Short, s.Fleet)
	w := 0
	for _, a := range s.Apps {
		w = max(w, len(a.App))
	}
	for _, a := range s.Apps {
		fmt.Fprintf(&b, "  %-*s  %s\n", w, a.App, deployAppSummary(a, true, "  "))
	}
	if s.Done() {
		fmt.Fprintf(&b, "%s is %s.\n", s.Short, s.doneWords())
	}
	return b.String()
}

// deployAppSummary is one app's envs, or "nothing to deploy", plus whether it
// looks stuck.
func deployAppSummary(a deployApp, detail bool, sep string) string {
	var s string
	if a.nothingToDeploy() {
		s = "nothing to deploy (no change in its deploy paths)"
	} else {
		var parts []string
		for _, e := range a.Envs {
			parts = append(parts, deployEnvSummary(e, detail))
		}
		s = strings.Join(parts, sep)
	}
	if a.Stuck != "" {
		s += " · " + a.Stuck
	}
	if a.Hint != "" && detail {
		s += " · " + a.Hint
	}
	return s
}

// doneWords: "pinned in every region", or, when some apps didn't need it,
// "pinned everywhere it needs to be".
func (s deployStatus) doneWords() string {
	for _, a := range s.Apps {
		for _, e := range a.Envs {
			for _, c := range e.Cells {
				if c.State == deployNotNeeded {
					return "pinned everywhere it needs to be"
				}
			}
		}
	}
	return "pinned in every region"
}

// deployChangeText is the line a watch prints when counts move: the apps
// whose counts changed since prev, grouped when they read the same.
func deployChangeText(s deployStatus, prev map[string]string) string {
	cur := s.Counts()
	groups := map[string][]string{}
	var order []string
	for _, a := range s.Apps {
		changed := prev[a.App+"/stuck"] != cur[a.App+"/stuck"]
		for _, e := range a.Envs {
			k := a.App + "/" + e.Env
			if prev[k] != cur[k] {
				changed = true
			}
		}
		if !changed {
			continue
		}
		sig := deployAppSummary(a, false, ", ")
		if groups[sig] == nil {
			order = append(order, sig)
		}
		groups[sig] = append(groups[sig], a.App)
	}
	if len(order) == 0 {
		return ""
	}
	out := []string{"⇡ " + s.Name + " " + s.Short + " deploys"}
	for _, sig := range order {
		out = append(out, strings.Join(groups[sig], ", ")+" "+sig)
	}
	if s.Done() {
		out = append(out, strings.Replace(s.doneWords(), "in every region", "everywhere", 1))
	}
	return strings.Join(out, " · ")
}

func deployFleetDir(home string, getenv func(string) string) string {
	if d := getenv("ENTIRE_TAIL_FLEET"); d != "" {
		return d
	}
	return filepath.Join(home, "src", "entirehq", "fleet")
}

// deployRepoDir is the top of the repo at dir (default: the cwd).
func deployRepoDir(dir string) (string, error) {
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		dir = wd
	}
	out, err := deployGit(dir, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", errors.New(dir + " is not in a git repo (pass --repo)")
	}
	return strings.TrimSpace(out), nil
}

// deployRepoName names the repo, not the worktree: a worktree's toplevel is
// .claude/worktrees/<task>, but its common git dir is the repo's .git.
func deployRepoName(repo string) string {
	out, err := deployGit(repo, "", "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return filepath.Base(repo)
	}
	c := filepath.Clean(strings.TrimSpace(out))
	if filepath.Base(c) == ".git" {
		return filepath.Base(filepath.Dir(c))
	}
	return strings.TrimSuffix(filepath.Base(c), ".git")
}
