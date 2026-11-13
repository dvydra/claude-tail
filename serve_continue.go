package main

import "path/filepath"

// streamContinued is the payload of the stream's `continued` event: the session
// this one carries on in. The app switches to it.
type streamContinued struct {
	ID string `json:"id"`
}

// streamFollow is how a stream keeps up with a session that changes file or id
// under it, the same three shapes the tail follows (lineage.go):
//
//   - a /clear re-registers the same Claude process under a new id, so the pid
//     is pinned while the session is still ours and its registry entry is
//     watched for a new id;
//   - a worktree fork starts a new file in the same project dir whose
//     worktree-state record points back at us;
//   - a worktree cwd switch moves the same id's file to another project dir, so
//     the path is re-resolved and the stream carries on in the new file.
//
// The first two end this stream with a `continued` event naming the new id;
// the app follows it there. Only once the new transcript exists, since the id
// is minted before its first turn is written.
type streamFollow struct {
	id      string
	hostPID int
}

// check reports the new id this session continues in, or "". path is the file
// being streamed; live is the current registry read.
func (f *streamFollow) check(path string, live []liveSession, pathOf func(string) string) string {
	lineage := map[string]bool{f.id: true}
	if f.hostPID == 0 {
		for _, l := range live {
			if l.SessionID == f.id {
				f.hostPID = l.PID
			}
		}
	} else {
		for _, l := range live {
			if l.PID != f.hostPID || lineage[l.SessionID] || !validSessionID(l.SessionID) {
				continue
			}
			if pathOf(l.SessionID) != "" {
				return l.SessionID
			}
		}
	}
	if path != "" {
		if _, id := lineageChild(filepath.Dir(path), path, lineage); id != "" {
			return id
		}
	}
	return ""
}
