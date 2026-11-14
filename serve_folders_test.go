package main

import (
	"testing"
	"time"
)

// Once there is a list, a stale one is served while a rebuild runs: one slow
// folder must not make the picker wait.
func TestFolderListServesStaleWhileRebuilding(t *testing.T) {
	s, _ := testServer(t, "")
	clock := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return clock }
	release := make(chan struct{})
	calls := 0
	s.folders = func(int64) []apiFolder {
		calls++
		if calls > 1 {
			<-release
			return []apiFolder{{Name: "new", Dir: "/new"}}
		}
		return []apiFolder{{Name: "old", Dir: "/old"}}
	}
	if got := s.folderList(); len(got) != 1 || got[0].Name != "old" {
		t.Fatalf("first = %+v", got)
	}
	clock = clock.Add(2 * time.Minute)

	done := make(chan []apiFolder)
	go func() { done <- s.folderList() }()
	select {
	case got := <-done:
		if got[0].Name != "old" {
			t.Errorf("stale call = %+v, want the old list", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("folderList waited for the rebuild")
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := s.folderList(); got[0].Name == "new" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("rebuilt list never replaced the stale one")
}
