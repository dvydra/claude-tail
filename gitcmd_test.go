package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A git that never returns (seen live: blocked reading ~/Downloads from the
// serve daemon) must not hang its caller.
func TestGitOriginURLTimesOut(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	old := gitTimeout
	gitTimeout = 200 * time.Millisecond
	t.Cleanup(func() { gitTimeout = old })

	start := time.Now()
	if got := gitOriginURL(t.TempDir()); got != "" {
		t.Errorf("got %q", got)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %v", d)
	}
}
