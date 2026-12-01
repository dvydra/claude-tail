package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// deployfilters.go — telling "not deployed yet" from "will never deploy on its
// own" from "nothing to deploy".
//
// Most repos deploy every app on every main build, so a later build always
// carries a commit along and plain yes/no is the whole answer. entiredb is
// different: its main workflow runs dorny/paths-filter against
// .github/deploy-path-filters.yml and deploys only the apps the run's OWN
// commit touched, and only one run waits in the queue. So a run that is
// replaced before it starts takes its deploys with it, and a later run that
// touched other paths never picks them up (seen on 2026-11-30: a
// ci-webhooks change skipped because the run that went only changed a
// runbook). The same rule also means a commit that touches nothing of an app
// never needs that app redeployed.
//
// Where the repo has that file, each missing region is checked against it: the
// commits between the region's pin and the watched commit either touch the
// app's paths (it needs a deploy) or don't (nothing to deploy). An app that
// needs one is called stuck once a later run has visibly finished (another app
// of the repo is pinned past the change) and the change is 20 minutes old, or
// once it is an hour old regardless. Filters map to apps through their
// `cmd/<app>/**` entry. A repo without the file keeps the plain answer, plus a
// hint when its other apps already have the commit.

const deployFiltersPath = ".github/deploy-path-filters.yml"

const (
	deployStuckAfter = 20 * time.Minute // a later run has finished
	deployStuckAlone = 60 * time.Minute // nothing visibly moved past it
)

// deployNow is the clock for "how old is the change". A var for tests.
var deployNow = time.Now

// parseDeployFilters reads the filters file: top-level `name:` keys, each with
// a list of quoted or bare glob patterns.
func parseDeployFilters(text string) map[string][]string {
	out := map[string][]string{}
	key := ""
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && strings.HasSuffix(t, ":") {
			key = strings.TrimSuffix(t, ":")
			continue
		}
		if key != "" && strings.HasPrefix(t, "- ") {
			out[key] = append(out[key], strings.Trim(strings.TrimSpace(t[2:]), `"'`))
		}
	}
	return out
}

// deployGlob turns one picomatch-style glob into a regexp: ** crosses
// directories, * and ? stay inside one. A pattern with no slash matches only
// at the root, as dorny's picomatch does without matchBase.
func deployGlob(pat string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pat); i++ {
		switch c := pat[i]; {
		case strings.HasPrefix(pat[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(pat[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return regexp.MustCompile(`^\b$`) // matches nothing
	}
	return re
}

type deployFilter struct {
	pos, neg []*regexp.Regexp
}

func newDeployFilter(pats []string) deployFilter {
	var f deployFilter
	for _, p := range pats {
		if strings.HasPrefix(p, "!") {
			f.neg = append(f.neg, deployGlob(p[1:]))
		} else {
			f.pos = append(f.pos, deployGlob(p))
		}
	}
	return f
}

// match: any positive pattern, and no negative one.
func (f deployFilter) match(path string) bool {
	hit := false
	for _, re := range f.pos {
		if re.MatchString(path) {
			hit = true
			break
		}
	}
	if !hit {
		return false
	}
	for _, re := range f.neg {
		if re.MatchString(path) {
			return false
		}
	}
	return true
}

// deployAppFilters maps fleet apps to their filter, by the `cmd/<app>/**`
// entry each app's filter carries. Filters naming no fleet app are ignored.
func deployAppFilters(filters map[string][]string, apps []string) map[string]deployFilter {
	out := map[string]deployFilter{}
	for _, pats := range filters {
		for _, p := range pats {
			for _, app := range apps {
				if p == "cmd/"+app+"/**" {
					out[app] = newDeployFilter(pats)
				}
			}
		}
	}
	return out
}

type deployTouch struct {
	Commit string
	At     time.Time
	File   string
}

// deployFirstTouch finds the oldest commit in from..to that changed a path the
// filter covers. ok is false when git couldn't say.
func deployFirstTouch(repo, from, to string, f deployFilter) (deployTouch, bool) {
	out, err := deployGit(repo, "", "log", "--no-renames", "--format=%x01%h %ct", "--name-only", from+".."+to)
	if err != nil {
		return deployTouch{}, false
	}
	var found, cur deployTouch
	matched := false
	flush := func() {
		if matched {
			found = cur // log is newest first, so the last one kept is the oldest
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "\x01") {
			flush()
			h, ts, _ := strings.Cut(line[1:], " ")
			sec, _ := strconv.ParseInt(ts, 10, 64)
			cur, matched = deployTouch{Commit: h, At: time.Unix(sec, 0)}, false
			continue
		}
		if line != "" && !matched && f.match(line) {
			cur.File, matched = line, true
		}
	}
	flush()
	return found, true
}

func deployAge(d time.Duration) string {
	d = d.Round(time.Minute)
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// analyseDeployGaps fills in NotNeeded, Need, Stuck and Hint. full maps each
// pin to its full commit.
func analyseDeployGaps(st *deployStatus, full map[string]string) {
	var names []string
	for _, a := range st.Apps {
		names = append(names, a.App)
	}
	var filters map[string]deployFilter
	if text, err := deployGit(st.Repo, "", "show", st.SHA+":"+deployFiltersPath); err == nil {
		filters = deployAppFilters(parseDeployFilters(text), names)
	}
	// contains reports whether pin (full) has commit c, memoised.
	memo := map[string]bool{}
	contains := func(c, pin string) bool {
		k := c + " " + pin
		if v, ok := memo[k]; ok {
			return v
		}
		_, err := deployGit(st.Repo, "", "merge-base", "--is-ancestor", c, pin)
		memo[k] = err == nil
		return memo[k]
	}
	now := deployNow()

	for i := range st.Apps {
		a := &st.Apps[i]
		f, ok := filters[a.App]
		a.Filtered = ok
		if !ok {
			continue
		}
		gaps := map[string]deployTouch{}
		gapOK := map[string]bool{}
		var oldest *deployCell
		for ei := range a.Envs {
			for ci := range a.Envs[ei].Cells {
				c := &a.Envs[ei].Cells[ci]
				if c.State != deployMissing {
					continue
				}
				pin := full[c.Rev]
				if _, done := gapOK[pin]; !done {
					gaps[pin], gapOK[pin] = deployFirstTouch(st.Repo, pin, st.SHA, f)
				}
				if !gapOK[pin] {
					continue
				}
				g := gaps[pin]
				if g.Commit == "" {
					c.State = deployNotNeeded
					continue
				}
				c.Need, c.NeedAt, c.NeedFile = g.Commit, g.At, g.File
				if oldest == nil || c.NeedAt.Before(oldest.NeedAt) {
					oldest = c
				}
			}
		}
		if oldest == nil {
			continue
		}
		age := now.Sub(oldest.NeedAt)
		// Has a run after the change visibly finished? Then a pin of this app
		// or another one from the repo already contains it.
		self, other := false, false
		for _, b := range st.Apps {
			for _, e := range b.Envs {
				for _, c := range e.Cells {
					if pin := full[c.Rev]; pin != "" && contains(oldest.Need, pin) {
						if b.App == a.App {
							self = true
						} else {
							other = true
						}
					}
				}
			}
		}
		switch {
		case self && age >= deployStuckAlone:
			// It deployed somewhere (staging), so the run happened; the rest
			// is a promote that hasn't landed.
			a.Stuck = fmt.Sprintf("stuck: %s is pinned in some regions but not promoted to the rest after %s", oldest.Need, deployAge(age))
		case !self && ((other && age >= deployStuckAfter) || age >= deployStuckAlone):
			a.Stuck = fmt.Sprintf("stuck: %s changed %s %s ago and no deploy of %s has run since", oldest.Need, oldest.NeedFile, deployAge(age), a.App)
		}
	}

	// No filter: every build deploys every app, so an app lagging the repo's
	// other apps by an hour is worth a look, but it can't be called stuck.
	var at time.Time
	for i := range st.Apps {
		a := &st.Apps[i]
		if a.Filtered {
			continue
		}
		missing := false
		for _, e := range a.Envs {
			if h, t := e.count(); h != t {
				missing = true
			}
		}
		if !missing {
			continue
		}
		var ahead []string
		for _, b := range st.Apps {
			if b.App == a.App {
				continue
			}
			all := true
			for _, e := range b.Envs {
				if h, t := e.count(); h != t {
					all = false
				}
			}
			if all {
				ahead = append(ahead, b.App)
			}
		}
		if len(ahead) == 0 {
			continue
		}
		if at.IsZero() {
			if out, err := deployGit(st.Repo, "", "log", "-1", "--format=%ct", st.SHA); err == nil {
				if sec, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64); err == nil {
					at = time.Unix(sec, 0)
				}
			}
		}
		if !at.IsZero() && now.Sub(at) >= deployStuckAlone {
			verb := "have"
			if len(ahead) == 1 {
				verb = "has"
			}
			a.Hint = fmt.Sprintf("behind %s, which already %s it", strings.Join(ahead, ", "), verb)
		}
	}
}
