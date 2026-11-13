package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestServeThreadDetail(t *testing.T) {
	s, ts := testServer(t, "")
	s.threads = func() ([]thread, map[string]string) {
		return []thread{
			{Meta: threadMeta{Slug: "phone", Name: "Phone", Status: threadOpen, NeedsYou: true, WaitingOn: "Daniel"},
				Sections: map[string]string{"What it is": "An app.", "Where it got to": "\n**M4** shipped.\n\n- a\n- b\n", "Recent": "- today"}},
			{Meta: threadMeta{Slug: "gone", Name: "Gone", Status: threadClosed}},
		}, nil
	}
	resp := get(t, ts.URL+"/v1/threads/phone", testSecret)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var d apiThreadDetail
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		t.Fatal(err)
	}
	if d.Name != "Phone" || d.WaitingOn != "Daniel" || !d.NeedsYou || d.Status != threadOpen {
		t.Errorf("detail = %+v", d)
	}
	// Sections in thread.md order, empty ones left out, bodies whole (trimmed).
	var titles []string
	for _, sec := range d.Sections {
		titles = append(titles, sec.Title)
	}
	if strings.Join(titles, "|") != "What it is|Where it got to|Recent" {
		t.Errorf("sections = %v", titles)
	}
	if len(d.Sections) > 1 && d.Sections[1].Body != "**M4** shipped.\n\n- a\n- b" {
		t.Errorf("body = %q", d.Sections[1].Body)
	}
	for _, path := range []string{"/v1/threads/nope", "/v1/threads/gone"} {
		if r := get(t, ts.URL+path, testSecret); r.StatusCode != 404 {
			t.Errorf("%s: %d, want 404", path, r.StatusCode)
		}
	}
}
