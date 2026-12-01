package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeployOverlay(t *testing.T) {
	for _, c := range []struct{ in, env, region string }{
		{"eks-prod-us-east-2", "prod", "us-east-2"},
		{"eks-staging-eu-west-1", "staging", "eu-west-1"},
		{"eks-prod-ap-south-1-indexer", "prod", "ap-south-1-indexer"},
		{"dev", "dev", "dev"},
	} {
		env, region := deployOverlay(c.in)
		if env != c.env || region != c.region {
			t.Errorf("deployOverlay(%q) = %q, %q; want %q, %q", c.in, env, region, c.env, c.region)
		}
	}
}

func TestParseDeployPins(t *testing.T) {
	out := strings.Join([]string{
		`origin/main:apps/entire-core/overlays/eks-prod-us-east-2/kustomization.yaml:  fleet.entire.io/source-revision: "c9cf38d"`,
		`origin/main:apps/entire-core/overlays/eks-prod-us-east-2/kustomization.yaml:  fleet.entire.io/source-revision: "ignored-second"`,
		`origin/main:apps/entire-core/overlays/eks-staging-us-west-2/kustomization.yaml:  fleet.entire.io/source-revision: c9cf38de4673652b2bea2854d5232271d6207dc8`,
		`origin/main:apps/mirror-pipeline/fanout/overlays/eks-prod-eu-west-2/kustomization.yaml:  fleet.entire.io/source-revision: '799bc83'`,
		`origin/main:apps/entire-core/base/kustomization.yaml:  fleet.entire.io/source-revision: abc`,
		`origin/main:apps/x/overlays/eks-prod-us-east-2/kustomization.yaml:  fleet.entire.io/source-revision: ""`,
		``,
	}, "\n")
	got := parseDeployPins(out)
	want := []deployPin{
		{"entire-core", "prod", "us-east-2", "c9cf38d"},
		{"entire-core", "staging", "us-west-2", "c9cf38de4673652b2bea2854d5232271d6207dc8"},
		{"mirror-pipeline/fanout", "prod", "eu-west-2", "799bc83"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d pins %+v, want %+v", len(got), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("pin %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// deployFixture is a source repo with commits c1 < c2 < c3 (c3 on top), a
// second unrelated repo, and a fleet clone whose origin/main pins apps to them.
type deployFixture struct {
	src, other, fleet string
	c1, c2, c3        string
	otherHead         string
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRepoT(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "init", "-q", "-b", "main")
}

func commitT(t *testing.T, dir, msg string) string {
	t.Helper()
	gitT(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
	return gitT(t, dir, "rev-parse", "HEAD")
}

func newDeployFixture(t *testing.T) *deployFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	f := &deployFixture{src: filepath.Join(root, "entiredb"), other: filepath.Join(root, "entire-api"), fleet: filepath.Join(root, "fleet")}
	newRepoT(t, f.src)
	f.c1 = commitT(t, f.src, "one")
	f.c2 = commitT(t, f.src, "two")
	f.c3 = commitT(t, f.src, "three")
	newRepoT(t, f.other)
	f.otherHead = commitT(t, f.other, "api")
	newRepoT(t, f.fleet)
	commitT(t, f.fleet, "init")
	return f
}

// pin writes the fleet's origin/main with these overlays: app/overlay → rev.
func (f *deployFixture) pin(t *testing.T, pins map[string]string) {
	t.Helper()
	gitT(t, f.fleet, "rm", "-rq", "--ignore-unmatch", "apps")
	for k, rev := range pins {
		app, overlay, _ := strings.Cut(k, "|")
		dir := filepath.Join(f.fleet, "apps", app, "overlays", overlay)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "commonAnnotations:\n  fleet.entire.io/source-tag: main-" + shortRev(rev) + "\n  fleet.entire.io/source-revision: \"" + rev + "\"\n"
		if err := os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitT(t, f.fleet, "add", "-A")
	gitT(t, f.fleet, "commit", "-q", "--allow-empty", "-m", "promote")
	gitT(t, f.fleet, "update-ref", "refs/remotes/origin/main", "HEAD")
}

func TestCheckDeploys(t *testing.T) {
	f := newDeployFixture(t)
	f.pin(t, map[string]string{
		"entire-core|eks-staging-us-west-2":         f.c3,
		"entire-core|eks-prod-us-east-2":            shortRev(f.c2),
		"entire-core|eks-prod-eu-west-2":            shortRev(f.c1),
		"entire-ci-webhooks|eks-prod-us-east-2":     shortRev(f.c3),
		"entire-api|eks-prod-us-east-2":             shortRev(f.otherHead),
		"entire-backup|eks-prod-sa-east-1":          "1234567", // not a commit anywhere
		"mirror-pipeline/fanout|eks-prod-eu-west-2": f.c3,
	})
	st, err := checkDeploys(f.fleet, f.src, f.c2, false)
	if err != nil {
		t.Fatal(err)
	}
	if st.Name != "entiredb" || st.SHA != f.c2 || st.Short != shortRev(f.c2) {
		t.Errorf("header = %q %q %q", st.Name, st.SHA, st.Short)
	}
	got := st.Counts()
	want := map[string]string{
		"entire-core/staging":         "1/1",
		"entire-core/prod":            "1/2",
		"entire-ci-webhooks/prod":     "1/1",
		"mirror-pipeline/fanout/prod": "1/1",
	}
	if len(got) != len(want) {
		t.Fatalf("counts = %v, want %v (entire-api and entire-backup are other repos' apps)", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %s, want %s", k, got[k], v)
		}
	}
	if st.Done() {
		t.Error("Done with eu-west-2 still on c1")
	}
	// Staging sorts before prod.
	for _, a := range st.Apps {
		if a.App == "entire-core" && (a.Envs[0].Env != "staging" || a.Envs[1].Env != "prod") {
			t.Errorf("env order = %v", a.Envs)
		}
	}
	rep := deployReport(st)
	if !strings.Contains(rep, "prod 1/2 (eu-west-2 at "+shortRev(f.c1)+")") {
		t.Errorf("report doesn't name the waiting region:\n%s", rep)
	}

	st, err = checkDeploys(f.fleet, f.src, f.c1, false)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Done() || !strings.Contains(deployReport(st), "pinned in every region") {
		t.Errorf("c1 should be everywhere:\n%s", deployReport(st))
	}

	if _, err := checkDeploys(f.fleet, f.src, "nope", false); err == nil {
		t.Error("a bad commit should error")
	}
	empty := filepath.Join(t.TempDir(), "lonely")
	newRepoT(t, empty)
	head := commitT(t, empty, "x")
	if _, err := checkDeploys(f.fleet, empty, head, false); err == nil || !strings.Contains(err.Error(), "no fleet app") {
		t.Errorf("a repo nothing is built from: err = %v", err)
	}
}

// A pin the source clone hasn't fetched yet is "unknown", not "no": the commit
// may well be in it.
func TestCheckDeploysUnfetchedPin(t *testing.T) {
	f := newDeployFixture(t)
	f.pin(t, map[string]string{
		"entire-core|eks-prod-us-east-2": f.c3,
		"entire-core|eks-prod-eu-west-2": "abcdef1234567890abcdef1234567890abcdef12",
	})
	st, err := checkDeploys(f.fleet, f.src, f.c3, false)
	if err != nil {
		t.Fatal(err)
	}
	e := st.Apps[0].Envs[0]
	if h, tot := e.count(); h != 1 || tot != 2 {
		t.Fatalf("count = %d/%d", h, tot)
	}
	if s := deployEnvSummary(e, true); !strings.Contains(s, "pin not fetched yet: eu-west-2 at abcdef1") {
		t.Errorf("summary = %q", s)
	}
}

func TestDeployChangeText(t *testing.T) {
	env := func(name string, have, total int) deployEnv {
		e := deployEnv{Env: name}
		for i := 0; i < total; i++ {
			s := deployMissing
			if i < have {
				s = deployHas
			}
			e.Cells = append(e.Cells, deployCell{Region: string(rune('a' + i)), Rev: "c1", State: s})
		}
		return e
	}
	st := deployStatus{Name: "entiredb", Short: "c9cf38d", Apps: []deployApp{
		{App: "entire-backup", Envs: []deployEnv{env("staging", 3, 3), env("prod", 2, 7)}},
		{App: "entire-ci-webhooks", Envs: []deployEnv{env("staging", 3, 3), env("prod", 2, 7)}},
		{App: "entire-core", Envs: []deployEnv{env("staging", 2, 2), env("prod", 2, 7)}},
	}}
	prev := map[string]string{
		"entire-backup/staging": "3/3", "entire-backup/prod": "0/7",
		"entire-ci-webhooks/staging": "3/3", "entire-ci-webhooks/prod": "0/7",
		"entire-core/staging": "2/2", "entire-core/prod": "2/7", // unchanged
	}
	got := deployChangeText(st, prev)
	want := "⇡ entiredb c9cf38d deploys · entire-backup, entire-ci-webhooks staging 3/3, prod 2/7"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if deployChangeText(st, st.Counts()) != "" {
		t.Error("no change should print nothing")
	}
	for i := range st.Apps {
		st.Apps[i].Envs[1] = env("prod", 7, 7)
	}
	if got := deployChangeText(st, prev); !strings.HasSuffix(got, " · pinned everywhere") {
		t.Errorf("done line = %q", got)
	}
}

func TestRunDeploysWatchRegistration(t *testing.T) {
	f := newDeployFixture(t)
	f.pin(t, map[string]string{
		"entire-core|eks-staging-us-west-2": f.c3,
		"entire-core|eks-prod-us-east-2":    f.c1,
	})
	home := t.TempDir()
	env := map[string]string{"ENTIRE_TAIL_FLEET": f.fleet, "CLAUDE_CODE_SESSION_ID": "sess-1"}
	getenv := func(k string) string { return env[k] }
	var out bytes.Buffer

	code, err := runDeploys([]string{f.c3, "--repo", f.src}, home, getenv, &out)
	if err != nil || code != 1 {
		t.Fatalf("check: code %d err %v\n%s", code, err, out.String())
	}

	out.Reset()
	if code, err := runDeploys([]string{"watch", shortRev(f.c3), "--repo", f.src}, home, getenv, &out); err != nil || code != 0 {
		t.Fatalf("watch: code %d err %v", code, err)
	}
	ws := readDeployWatches(home, "sess-1")
	if len(ws) != 1 || ws[0].SHA != f.c3 || ws[0].Seen["entire-core/prod"] != "0/1" || ws[0].Name != "entiredb" {
		t.Fatalf("registered %+v", ws)
	}
	if !strings.Contains(out.String(), "deploys unwatch "+shortRev(f.c3)) {
		t.Errorf("watch output doesn't say how to stop:\n%s", out.String())
	}
	// Watching again replaces, never duplicates.
	runDeploys([]string{"watch", f.c3, "--repo", f.src}, home, getenv, &out)
	if n := len(readDeployWatches(home, "sess-1")); n != 1 {
		t.Errorf("%d watches after a repeat", n)
	}

	out.Reset()
	runDeploys([]string{"watching"}, home, getenv, &out)
	if !strings.Contains(out.String(), "entiredb "+shortRev(f.c3)) {
		t.Errorf("watching = %q", out.String())
	}

	// An already-deployed commit isn't registered.
	out.Reset()
	runDeploys([]string{"watch", f.c1, "--repo", f.src}, home, getenv, &out)
	if n := len(readDeployWatches(home, "sess-1")); n != 1 {
		t.Errorf("a finished commit was registered (%d watches)", n)
	}

	out.Reset()
	if _, err := runDeploys([]string{"unwatch", shortRev(f.c3)}, home, getenv, &out); err != nil {
		t.Fatal(err)
	}
	if ws := readDeployWatches(home, "sess-1"); len(ws) != 0 {
		t.Errorf("unwatch left %+v", ws)
	}
	if _, err := os.Stat(deployWatchPath(home, "sess-1")); !os.IsNotExist(err) {
		t.Error("an empty watch list should remove its file")
	}

	noSession := func(string) string { return env["ENTIRE_TAIL_FLEET"] }
	if _, err := runDeploys([]string{"watch", f.c3, "--repo", f.src}, home, noSession, &out); err == nil {
		t.Error("watch without a session should error")
	}
	if _, err := runDeploys([]string{"watch", "--session", "../x", f.c3, "--repo", f.src}, home, getenv, &out); err == nil {
		t.Error("a path-like session id should be refused")
	}
}

func TestDeployWatcherStep(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	added := now.Add(-time.Hour)
	w0 := deployWatch{Repo: "/r/entiredb", Name: "entiredb", SHA: "c9cf38de4673652b2bea2854d5232271d6207dc8", Added: added,
		Seen: map[string]string{"entire-core/prod": "0/2"}}
	if err := updateDeployWatches(home, "sess-1", func([]deployWatch) []deployWatch { return []deployWatch{w0} }); err != nil {
		t.Fatal(err)
	}

	have := 0
	checks := 0
	status := map[string]string{"/fleet": "fleet a"}
	mk := func() deployStatus {
		e := deployEnv{Env: "prod"}
		for i := 0; i < 2; i++ {
			s := deployMissing
			if i < have {
				s = deployHas
			}
			e.Cells = append(e.Cells, deployCell{Region: []string{"eu-west-2", "us-east-2"}[i], Rev: "x", State: s})
		}
		return deployStatus{Name: "entiredb", SHA: w0.SHA, Short: "c9cf38d", Apps: []deployApp{{App: "entire-core", Envs: []deployEnv{e}}}}
	}
	ch := make(chan deployUpdate, 8)
	w := newDeployWatcher(deployWatcherDeps{
		Home: home, Fleet: "/fleet",
		Now:    func() time.Time { return now },
		Check:  func(fleet, repo, sha string) (deployStatus, error) { checks++; return mk(), nil },
		Status: func() map[string]string { return status },
	}, ch)
	w.Follow("/p/sess-1.jsonl")
	ctx := context.Background()
	drain := func() []deployUpdate {
		var us []deployUpdate
		for {
			select {
			case u := <-ch:
				us = append(us, u)
			default:
				return us
			}
		}
	}

	// First check matches what the CLI showed: nothing to say.
	w.step(ctx)
	if us := drain(); len(us) != 0 || checks != 1 {
		t.Fatalf("baseline: %d updates, %d checks", len(us), checks)
	}
	// Fleet didn't move: no recheck.
	have = 1
	w.step(ctx)
	if checks != 1 {
		t.Fatalf("rechecked without a fleet fetch (%d checks)", checks)
	}
	// Fleet moved: recheck, one update.
	status["/fleet"] = "fleet b"
	w.step(ctx)
	us := drain()
	if len(us) != 1 || us[0].Line != "⇡ entiredb c9cf38d deploys · entire-core prod 1/2" {
		t.Fatalf("updates = %+v", us)
	}
	if !strings.HasPrefix(us[0].FYI, "FYI from entire-tail, no action needed unless it changes your plan: entiredb c9cf38d deploys") ||
		!strings.Contains(us[0].FYI, "deploys unwatch c9cf38d") {
		t.Errorf("FYI = %q", us[0].FYI)
	}
	// After the recheck window, it checks again even without a fetch.
	have = 2
	now = now.Add(deployRecheck + time.Second)
	w.step(ctx)
	us = drain()
	if len(us) != 1 || !strings.HasSuffix(us[0].Line, "pinned everywhere") || !strings.HasSuffix(us[0].FYI, "Watch finished.") {
		t.Fatalf("done updates = %+v", us)
	}
	if ws := readDeployWatches(home, "sess-1"); len(ws) != 0 {
		t.Errorf("a finished watch stays registered: %+v", ws)
	}

	// A stale watch is dropped without a check.
	old := w0
	old.Added = now.Add(-deployWatchTTL - time.Minute)
	updateDeployWatches(home, "sess-1", func([]deployWatch) []deployWatch { return []deployWatch{old} })
	before := checks
	w.step(ctx)
	if checks != before || len(readDeployWatches(home, "sess-1")) != 0 {
		t.Errorf("expired watch: %d checks, %d left", checks-before, len(readDeployWatches(home, "sess-1")))
	}
}

func TestRepoFetchStatus(t *testing.T) {
	home := t.TempDir()
	if repoFetchStatus(home) != nil {
		t.Error("missing file should be nil")
	}
	dir := filepath.Join(home, ".cache", "repo-fetch")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "status.tsv"), []byte("/a/fleet\tok\t2026\tmain@abc\tfetched\n/a/x\tfail\n"), 0o644)
	m := repoFetchStatus(home)
	if m["/a/fleet"] != "/a/fleet\tok\t2026\tmain@abc\tfetched" || len(m) != 2 {
		t.Errorf("status = %q", m)
	}
}
