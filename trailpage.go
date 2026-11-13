package main

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// trailpage.go — the parts of the change page the tracker doesn't need:
// sessions and activity. Only the g modal shows them, so only the modal
// fetches them, in the background while it is open (trailExtrasCache), and
// the tracker's poll stays at the calls it already makes.
//
// Endpoints, read from the entire.io frontend and checked live:
//   sessions  GET /api/v1/repos/{repo_id}/trails/{n}/sessions
//   activity  GET /api/v1/repos/{repo_id}/trails/{n}/timeline        (the change)
//             GET /api/v1/{forge}/{project}/trails/{trail_id}/timeline (the project trail)
// The page's +/- stats (/files), memories and tokens-by-activity metrics come
// from routes `entire api` answers 404 for, so the modal leaves them out.

type trailSession struct {
	Title, Agent, Model string
	Steps               int
	Tokens              int64
	Review              bool
}

type trailActivity struct {
	At              time.Time
	Text, By, Extra string
	Sev             trailSev
}

type trailExtras struct {
	Sessions  []trailSession
	Activity  []trailActivity
	Err       string
	FetchedAt time.Time
}

func (e trailExtras) Tokens() int64 {
	var n int64
	for _, s := range e.Sessions {
		n += s.Tokens
	}
	return n
}

// trailModelName turns a model id into the page's label:
// claude-opus-5-5 → Opus 5.5. Anything else is shown as given.
func trailModelName(id string) string {
	rest, ok := strings.CutPrefix(id, "claude-")
	if !ok {
		return id
	}
	parts := strings.Split(rest, "-")
	if len(parts) < 2 || parts[0] == "" {
		return id
	}
	var ver []string
	for _, p := range parts[1:] {
		if _, err := strconv.Atoi(p); err != nil || len(p) > 2 {
			break // a date suffix (20250514) or a tag ends the version
		}
		ver = append(ver, p)
	}
	name := strings.ToUpper(parts[0][:1]) + parts[0][1:]
	if len(ver) == 0 {
		return name
	}
	return name + " " + strings.Join(ver, ".")
}

func parseTrailSessions(b []byte) ([]trailSession, error) {
	var v struct {
		Sessions []struct {
			DisplayName, CustomName, Prompt, Agent, Model string
			Kind                                          *string
			StepCount                                     int   `json:"stepCount"`
			In                                            int64 `json:"inputTokens"`
			Out                                           int64 `json:"outputTokens"`
			CacheW                                        int64 `json:"cacheCreationTokens"`
			CacheR                                        int64 `json:"cacheReadTokens"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	var out []trailSession
	for _, s := range v.Sessions {
		title := s.CustomName
		if title == "" {
			title = s.DisplayName
		}
		if title == "" {
			title = firstParagraph(s.Prompt)
		}
		if title == "" {
			title = "Untitled session"
		}
		out = append(out, trailSession{
			Title: trailsSafe(title), Agent: trailsSafe(s.Agent), Model: trailsSafe(trailModelName(s.Model)),
			Steps: s.StepCount, Tokens: s.In + s.Out + s.CacheW + s.CacheR,
			Review: s.Kind != nil && *s.Kind == "agent_review",
		})
	}
	return out, nil
}

type trailTimelineItem struct {
	Kind  string `json:"kind"`
	Actor struct {
		Login    *string `json:"login"`
		Label    string  `json:"label"`
		Identity struct {
			DisplayName string `json:"display_name"`
		} `json:"identity"`
	} `json:"actor"`
	OccurredAt   time.Time `json:"occurredAt"`
	OccurredAtSn time.Time `json:"occurred_at"`
	Title        string    `json:"title"`
	CommitSha    string    `json:"commitSha"`
	Additions    int       `json:"additions"`
	Deletions    int       `json:"deletions"`
	FindingCount int       `json:"findingCount"`
	Fields       []string  `json:"fields"`
	Branch       string    `json:"branch"`
	State        string    `json:"state"`
}

// parseTrailTimeline lowers one timeline response (change or project trail;
// they differ only in the timestamp's spelling) to activity rows, using the
// page's wording.
func parseTrailTimeline(b []byte) ([]trailActivity, error) {
	var v struct {
		Items []trailTimelineItem `json:"items"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	var out []trailActivity
	for _, it := range v.Items {
		a := trailActivity{At: it.OccurredAt}
		if a.At.IsZero() {
			a.At = it.OccurredAtSn
		}
		a.By = it.Actor.Identity.DisplayName
		if a.By == "" {
			a.By = it.Actor.Label
		}
		if a.By == "" && it.Actor.Login != nil {
			a.By = *it.Actor.Login
		}
		switch it.Kind {
		case "commit":
			a.Text = it.Title
			sha := it.CommitSha
			if len(sha) > 7 {
				sha = sha[:7]
			}
			a.Extra = "+" + strconv.Itoa(it.Additions) + " / -" + strconv.Itoa(it.Deletions) + " · " + sha
		case "review_posted":
			a.Text, a.Sev = "Review posted", trailSevWarn
			switch it.FindingCount {
			case 0:
			case 1:
				a.Extra = "1 finding"
			default:
				a.Extra = strconv.Itoa(it.FindingCount) + " findings"
			}
		case "finding_resolved":
			a.Text, a.Sev = "Resolved a finding", trailSevGood
		case "finding_dismissed":
			a.Text = "Dismissed a finding"
		case "approval":
			a.Text, a.Sev = "Approved", trailSevGood
			if it.State == "changes_requested" {
				a.Text, a.Sev = "Changes requested", trailSevBad
			}
		case "trail_branch_merged":
			a.Text, a.Sev = "Merged", trailSevMerged
		case "gate_bypassed":
			a.Text, a.Sev = "Bypassed merge gate", trailSevWarn
		case "trail_created":
			a.Text = "Trail created"
		case "trail_updated":
			var f []string
			for _, x := range it.Fields {
				if x == "body" {
					x = "description"
				}
				f = append(f, x)
			}
			a.Text = "Updated " + strings.Join(f, ", ")
			if len(f) == 0 {
				a.Text = "Updated the trail"
			}
		case "change_added":
			a.Text = "Added change " + it.Branch
		case "change_removed":
			a.Text = "Removed change " + it.Branch
		case "comment":
			a.Text = "Commented"
		default:
			a.Text = strings.ToUpper(it.Kind[:min(1, len(it.Kind))]) + strings.ReplaceAll(it.Kind[min(1, len(it.Kind)):], "_", " ")
		}
		a.Text, a.By, a.Extra = trailsSafe(a.Text), trailsSafe(a.By), trailsSafe(a.Extra)
		out = append(out, a)
	}
	return out, nil
}

const trailActivityMax = 20

// fetchTrailExtras reads a change's sessions and both timelines. A failed
// call is reported in Err but doesn't drop what the other calls returned.
func fetchTrailExtras(ctx context.Context, run wtfCommandRunner, s changeState, now time.Time) trailExtras {
	ex := trailExtras{FetchedAt: now}
	if s.RepoID == "" || s.Jurisdiction == "" {
		ex.Err = "no repository id yet"
		return ex
	}
	n := strconv.Itoa(s.Ref.Number)
	base := "/api/v1/repos/" + s.RepoID + "/trails/" + n
	var errs []string
	if b, err := trailCall(ctx, run, "", "entire", "api", "-j", s.Jurisdiction, base+"/sessions"); err != nil {
		errs = append(errs, "sessions: "+lastLine(trailErrText(err)))
	} else if ss, err := parseTrailSessions(b); err != nil {
		errs = append(errs, "sessions: "+err.Error())
	} else {
		ex.Sessions = ss
	}
	paths := []string{base + "/timeline"}
	if s.ProjectID != "" {
		paths = append(paths, "/api/v1/"+s.Ref.Forge+"/"+s.Ref.Project+"/trails/"+s.ProjectID+"/timeline")
	}
	for _, p := range paths {
		b, err := trailCall(ctx, run, "", "entire", "api", "-j", s.Jurisdiction, p)
		if err != nil {
			errs = append(errs, "activity: "+lastLine(trailErrText(err)))
			continue
		}
		items, err := parseTrailTimeline(b)
		if err != nil {
			errs = append(errs, "activity: "+err.Error())
			continue
		}
		ex.Activity = append(ex.Activity, items...)
	}
	sort.SliceStable(ex.Activity, func(i, j int) bool { return ex.Activity[i].At.After(ex.Activity[j].At) })
	if len(ex.Activity) > trailActivityMax {
		ex.Activity = ex.Activity[:trailActivityMax]
	}
	ex.Err = trailsSafe(strings.Join(errs, "; "))
	return ex
}

const trailExtrasTTL = 30 * time.Second

// trailExtrasCache holds the modal's sessions/activity per change and fetches
// them in the background: Get never blocks the frame, it returns what it has
// and starts a fetch when that is missing or older than trailExtrasTTL.
type trailExtrasCache struct {
	mu       sync.Mutex
	items    map[string]trailExtras
	inflight map[string]bool
	fetch    func(changeState) trailExtras
	now      func() time.Time
}

func newTrailExtrasCache(fetch func(changeState) trailExtras, now func() time.Time) *trailExtrasCache {
	return &trailExtrasCache{items: map[string]trailExtras{}, inflight: map[string]bool{}, fetch: fetch, now: now}
}

func (c *trailExtrasCache) Get(s changeState) (trailExtras, bool) {
	if c == nil {
		return trailExtras{}, false
	}
	key := s.Ref.Key()
	c.mu.Lock()
	defer c.mu.Unlock()
	ex, ok := c.items[key]
	if (!ok || c.now().Sub(ex.FetchedAt) >= trailExtrasTTL) && !c.inflight[key] {
		c.inflight[key] = true
		go func() {
			got := c.fetch(s)
			c.mu.Lock()
			c.items[key] = got
			delete(c.inflight, key)
			c.mu.Unlock()
		}()
	}
	return ex, ok
}

// Expire makes every entry due, so the next Get refetches (the modal's r).
func (c *trailExtrasCache) Expire() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, ex := range c.items {
		ex.FetchedAt = time.Time{}
		c.items[k] = ex
	}
}
