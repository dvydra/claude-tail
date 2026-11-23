package main

// osarelay.go runs AppleScript through the `serve` LaunchAgent.
//
// macOS grants "control iTerm" per responsible process, and iTerm hands that
// responsibility to whatever it launches. So an osascript run from inside a
// Claude Code session is checked against the claude binary. Claude Code is a
// bare executable that installs every update under a new versioned path, and
// macOS refuses it without prompting (-1743) and without listing it under
// Automation, so there is no toggle to fix it.
//
// The serve daemon is launched by launchd as the signed, stable
// io.entire.entire-tail binary, so a grant to it is asked for once and sticks.
// Every AppleScript call goes through osaExec, which hands the script to the
// daemon over a Unix socket and only runs osascript itself when the daemon
// can't be reached.
//
// The relay is a Unix socket, never the HTTP port: serve listens on every
// interface for the phone, and AppleScript can `do shell script`. The socket
// sits in a 0700 directory with 0600 permissions, so only this user's
// processes can reach it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	osaRelayMaxScript = 1 << 20
	// osaRelayTimeout bounds one script. Workspace scripts carry delays, so
	// this is generous; it only stops a wedged osascript holding a client forever.
	osaRelayTimeout = 2 * time.Minute
)

func osaRelayDir(home string) string  { return filepath.Join(serveDir(home), "osa") }
func osaRelayPath(home string) string { return filepath.Join(osaRelayDir(home), "osa.sock") }

// osaResult is the outcome of one osascript run.
type osaResult struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Exit   int    `json:"exit"`
	Err    string `json:"err,omitempty"` // osascript could not run at all
}

func (r osaResult) failed() bool { return r.Exit != 0 || r.Err != "" }

// errorText is the error message, keeping the "exit status N: <stderr>" shape
// the direct exec.Command path produced.
func (r osaResult) errorText() string {
	if r.Err != "" {
		return r.Err
	}
	return fmt.Sprintf("exit status %d: %s", r.Exit, strings.TrimSpace(r.Stderr))
}

// Seams. The serve daemon sets osaLocalOnly so it never relays to itself.
var (
	osaLocalOnly = false
	osaRelayDial = func(home string) (net.Conn, error) {
		return net.DialTimeout("unix", osaRelayPath(home), time.Second)
	}
	osaLocal = runOsascriptLocal
)

// osaExec runs an AppleScript, through the serve daemon when it is up.
// A daemon that is down or unreachable falls back to a local run. A daemon
// that took the script never falls back: the script may already have typed
// into a pane, and running it twice would type it twice.
func osaExec(script string) osaResult {
	if !osaLocalOnly {
		if r, ok := osaRelay(homeDir(), script); ok {
			return r
		}
	}
	return osaLocal(script)
}

// osaRelay sends script to the daemon. ok is false only when the daemon was
// never reached, which is the one case where a local run is safe.
func osaRelay(home, script string) (osaResult, bool) {
	conn, err := osaRelayDial(home)
	if err != nil {
		return osaResult{}, false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(osaRelayTimeout + 10*time.Second))
	if _, err := io.WriteString(conn, script); err != nil {
		return osaResult{Err: "osa relay: " + err.Error()}, true
	}
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	var r osaResult
	if err := json.NewDecoder(io.LimitReader(conn, 4*osaRelayMaxScript)).Decode(&r); err != nil {
		return osaResult{Err: "osa relay: " + err.Error()}, true
	}
	return r, true
}

func runOsascriptLocal(script string) osaResult {
	cmd := exec.Command("osascript", "-")
	cmd.Stdin = strings.NewReader(script)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return osaResult{Err: err.Error()}
	}
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(osaRelayTimeout):
		_ = cmd.Process.Kill()
		<-done
		return osaResult{Stdout: stdout.String(), Stderr: stderr.String(), Err: "osascript timed out"}
	}
	r := osaResult{Stdout: stdout.String(), Stderr: stderr.String()}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		r.Exit = exit.ExitCode()
	case err != nil:
		r.Err = err.Error()
	}
	return r
}

// listenOsaRelay opens the daemon's relay socket, replacing a stale one.
func listenOsaRelay(home string) (net.Listener, error) {
	dir := osaRelayDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	path := osaRelayPath(home)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// serveOsaRelay answers relay requests until ln is closed.
func serveOsaRelay(ln net.Listener, logf func(string, ...any)) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				logf("serve: osa relay: %v", err)
			}
			return
		}
		go handleOsaRelay(conn, logf)
	}
}

func handleOsaRelay(conn net.Conn, logf func(string, ...any)) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	b, err := io.ReadAll(io.LimitReader(conn, osaRelayMaxScript+1))
	if err != nil {
		return
	}
	var r osaResult
	if len(b) > osaRelayMaxScript {
		r = osaResult{Err: "script too large"}
	} else {
		r = osaLocal(string(b))
	}
	if r.failed() {
		logf("serve: osa relay: %s", r.errorText())
	}
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = json.NewEncoder(conn).Encode(r)
}
