package main

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// agyProc describes one running `agy` CLI process and the conversation it owns.
type agyProc struct {
	PID       int
	ItermID   string
	SessionID string
	Cwd       string
}

var (
	agyPresenceLockRe = regexp.MustCompile(`/antigravity-cli/presence/([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})\.lock$`)
	agyConvDBRe       = regexp.MustCompile(`/antigravity-cli/conversations/([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})\.db$`)
)

// parseAgyPS extracts PIDs whose comm is "agy" from `ps -Ao pid=,comm=` output.
// Using `ps` rather than `pgrep` avoids macOS `pgrep` skipping its own
// ancestors when entire-tail is launched from inside an agy session.
func parseAgyPS(out []byte) []int {
	var pids []int
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if filepath.Base(fields[1]) != "agy" {
			continue
		}
		if pid, err := strconv.Atoi(fields[0]); err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids
}

// agySessionIDFromLsof extracts the active conversation UUID from `lsof -Fn`
// output for a running agy process. Prefers the open presence/<uuid>.lock file
// (verified live: agy holds only its active conversation's lock), falling back
// to an open conversations/<uuid>.db handle.
func agySessionIDFromLsof(out []byte) string {
	dbFallback := ""
	for line := range strings.SplitSeq(string(out), "\n") {
		if !strings.HasPrefix(line, "n") {
			continue
		}
		path := line[1:]
		if m := agyPresenceLockRe.FindStringSubmatch(path); m != nil {
			return m[1]
		}
		if dbFallback == "" {
			if m := agyConvDBRe.FindStringSubmatch(path); m != nil {
				dbFallback = m[1]
			}
		}
	}
	return dbFallback
}

// agyCwdFromLsof extracts the cwd path from a full `lsof -Fn` dump (which emits
// `fcwd` followed by `n<path>`).
func agyCwdFromLsof(out []byte) string {
	wantNext := false
	for line := range strings.SplitSeq(string(out), "\n") {
		if line == "fcwd" {
			wantNext = true
			continue
		}
		if wantNext {
			if strings.HasPrefix(line, "n") {
				return line[1:]
			}
			wantNext = false
		}
	}
	return ""
}

// agyConversationIDFromArgv extracts the conversation UUID from an agy command
// line (`--conversation <uuid>` or `--conversation=<uuid>`).
func agyConversationIDFromArgv(argv string) string {
	fields := strings.Fields(argv)
	for i, f := range fields {
		if f == "--conversation" && i+1 < len(fields) && validSessionID(fields[i+1]) {
			return fields[i+1]
		}
		if val, ok := strings.CutPrefix(f, "--conversation="); ok && validSessionID(val) {
			return val
		}
	}
	return ""
}

// agyProcs enumerates running `agy` processes paired with their
// ITERM_SESSION_ID, matching claudeProcs()/ampProcs().
func agyProcs() []claudeProc {
	out, err := exec.Command("ps", "-Ao", "pid=,comm=").Output()
	if err != nil {
		return nil
	}
	var procs []claudeProc
	for _, pid := range parseAgyPS(out) {
		procs = append(procs, claudeProc{pid: pid, itermID: psItermID(pid)})
	}
	return procs
}

// agySessionIDForPID resolves a running agy process's conversation UUID and cwd
// from its open files (exact), falling back to --conversation argv and the cwd
// cache.
func agySessionIDForPID(home string, pid int) (sessionID, cwd string) {
	if files, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-Fn").Output(); err == nil {
		sessionID = agySessionIDFromLsof(files)
		cwd = agyCwdFromLsof(files)
	}
	if cwd == "" {
		cwd = lsofCwd(pid)
	}
	if sessionID == "" {
		sessionID = agyConversationIDFromArgv(psCommand(pid))
	}
	if sessionID == "" && cwd != "" {
		sessionID = agyConversationID(agyRoot(home), cwd)
	}
	return sessionID, cwd
}

// agyRunningProcs is a package var so tests can stub live agy process discovery
// without shelling out to ps/lsof.
var agyRunningProcs = defaultAgyRunningProcs

func defaultAgyRunningProcs(home string) []agyProc {
	if !pickerToolsAvailable() {
		return nil
	}
	procs := agyProcs()
	if len(procs) == 0 {
		return nil
	}
	out := make([]agyProc, 0, len(procs))
	for _, p := range procs {
		sid, cwd := agySessionIDForPID(home, p.pid)
		out = append(out, agyProc{
			PID:       p.pid,
			ItermID:   p.itermID,
			SessionID: sid,
			Cwd:       cwd,
		})
	}
	return out
}
