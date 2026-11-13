package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const infoTranscript = `{"type":"user","timestamp":"2026-01-02T15:04:05Z","cwd":"/r/app","gitBranch":"main","message":{"role":"user","content":"look at https://github.com/acme/app/pull/12"}}
{"type":"assistant","timestamp":"2026-01-02T15:04:06Z","message":{"id":"msg_1","model":"claude-opus-5-5","role":"assistant","content":[{"type":"text","text":"a"}],"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":20}}}
{"type":"assistant","timestamp":"2026-01-02T15:04:06Z","message":{"id":"msg_1","model":"claude-opus-5-5","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}],"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":20}}}
{"type":"assistant","timestamp":"2026-01-02T15:05:00Z","message":{"id":"msg_2","model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"b"}],"usage":{"input_tokens":1,"output_tokens":2}}}
`

func TestTranscriptUsage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(p, []byte(infoTranscript), 0o644)
	started, model, tok := transcriptUsage(p)
	if started != 1767366245 {
		t.Errorf("started = %d", started)
	}
	if model != "claude-opus-5-5" {
		t.Errorf("model = %q (a <synthetic> message must not replace the real model)", model)
	}
	// msg_1's usage repeats on both of its lines and counts once.
	if tok != (apiTokens{Input: 11, Output: 7, CacheRead: 100, CacheWrite: 20}) {
		t.Errorf("tokens = %+v", tok)
	}
}

func TestServeInfoAndSummary(t *testing.T) {
	p := filepath.Join(t.TempDir(), testSID+".jsonl")
	os.WriteFile(p, []byte(infoTranscript), 0o644)
	s, ts := testServer(t, p)
	calls := 0
	s.summarize = func(string) (aiSummary, error) {
		calls++
		return aiSummary{Headline: "Reviewed PR 12"}, nil
	}

	resp := get(t, ts.URL+"/v1/sessions/"+testSID+"/info", testSecret)
	var info apiSessionInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || resp.StatusCode != 200 {
		t.Fatalf("info: %d %v", resp.StatusCode, err)
	}
	if info.Cwd != "/r/app" || info.Model != "claude-opus-5-5" || info.Tokens.Output != 7 {
		t.Errorf("info = %+v", info)
	}
	if len(info.Links) != 1 || info.Links[0].Kind != "PR" || !strings.HasSuffix(info.Links[0].URL, "/pull/12") {
		t.Errorf("links = %+v", info.Links)
	}

	for i := 0; i < 2; i++ {
		resp = get(t, ts.URL+"/v1/sessions/"+testSID+"/summary", testSecret)
		var sum aiSummary
		json.NewDecoder(resp.Body).Decode(&sum)
		if sum.Headline != "Reviewed PR 12" {
			t.Errorf("summary = %+v", sum)
		}
	}
	if calls != 1 {
		t.Errorf("fm ran %d times for an unchanged transcript, want 1", calls)
	}

	s.sums.m = nil
	s.summarize = func(string) (aiSummary, error) { return aiSummary{}, errors.New("fm not found") }
	if r := get(t, ts.URL+"/v1/sessions/"+testSID+"/summary", testSecret); r.StatusCode != 503 {
		t.Errorf("no fm: %d, want 503", r.StatusCode)
	}
}

func TestServeSearch(t *testing.T) {
	s, ts := testServer(t, "")
	var gotQ string
	var gotLocal bool
	s.search = func(q string, local bool) []apiSearchHit {
		gotQ, gotLocal = q, local
		return []apiSearchHit{{ID: testSID, Title: "fire socks", Local: true}}
	}
	resp := get(t, ts.URL+"/v1/search?q=fire+socks&local=1", testSecret)
	var out struct {
		Hits []apiSearchHit `json:"hits"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	if gotQ != "fire socks" || !gotLocal || len(out.Hits) != 1 {
		t.Errorf("q=%q local=%v hits=%+v", gotQ, gotLocal, out.Hits)
	}
	if r := get(t, ts.URL+"/v1/search?q=", testSecret); r.StatusCode != 400 {
		t.Errorf("empty query: %d", r.StatusCode)
	}
}
