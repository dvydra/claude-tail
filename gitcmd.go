package main

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// gitTimeout bounds the small per-folder git reads. Seen live: the serve
// daemon's `git -C ~/Downloads/… config` sat for 51 minutes (macOS blocks a
// daemon reading ~/Downloads without a grant), holding the folder list's lock,
// so every "pick a folder" on the phone timed out. A var so tests can shorten it.
var gitTimeout = 2 * time.Second

// gitOutput runs git and returns its trimmed stdout, or "" on any error or
// once gitTimeout passes. WaitDelay makes Output return even if the killed
// process can't be reaped promptly.
func gitOutput(args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
