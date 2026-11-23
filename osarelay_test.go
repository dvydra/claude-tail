package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// shortHome gives a home short enough for a Unix socket path (104 bytes on
// macOS); t.TempDir() nests too deep.
func shortHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "osa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// stubOsaRelay replaces the local osascript run and the relay seams for one test.
func stubOsaRelay(t *testing.T, local func(string) osaResult) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	prevLocal, prevOnly, prevDial := osaLocal, osaLocalOnly, osaRelayDial
	osaLocal = func(s string) osaResult { calls.Add(1); return local(s) }
	t.Cleanup(func() { osaLocal, osaLocalOnly, osaRelayDial = prevLocal, prevOnly, prevDial })
	return &calls
}

func startRelay(t *testing.T, home string) {
	t.Helper()
	ln, err := listenOsaRelay(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go serveOsaRelay(ln, t.Logf)
}

func TestOsaRelayRoundTrip(t *testing.T) {
	home := shortHome(t)
	var got string
	stubOsaRelay(t, func(s string) osaResult { got = s; return osaResult{Stdout: "3\n"} })
	startRelay(t, home)

	r, ok := osaRelay(home, `tell application "iTerm2" to count windows`)
	if !ok {
		t.Fatal("relay not reached")
	}
	if r.failed() || r.Stdout != "3\n" {
		t.Fatalf("result = %+v", r)
	}
	if got != `tell application "iTerm2" to count windows` {
		t.Fatalf("daemon ran %q", got)
	}
}

func TestOsaRelayCarriesFailure(t *testing.T) {
	home := shortHome(t)
	stubOsaRelay(t, func(string) osaResult {
		return osaResult{Exit: 1, Stderr: "execution error: Not authorized (-1743)\n"}
	})
	startRelay(t, home)

	r, ok := osaRelay(home, "x")
	if !ok || !r.failed() {
		t.Fatalf("ok=%v result=%+v", ok, r)
	}
	if want := "exit status 1: execution error: Not authorized (-1743)"; r.errorText() != want {
		t.Fatalf("errorText = %q, want %q", r.errorText(), want)
	}
}

func TestOsaExecFallsBackWhenDaemonDown(t *testing.T) {
	calls := stubOsaRelay(t, func(string) osaResult { return osaResult{Stdout: "local"} })
	osaRelayDial = func(string) (net.Conn, error) { return nil, errors.New("no such file") }

	if r := osaExec("x"); r.Stdout != "local" {
		t.Fatalf("result = %+v", r)
	}
	if calls.Load() != 1 {
		t.Fatalf("local runs = %d, want 1", calls.Load())
	}
}

// A daemon that took the script must not be followed by a local run: the
// script may already have typed into a pane.
func TestOsaExecNeverRerunsAfterRelayFailure(t *testing.T) {
	calls := stubOsaRelay(t, func(string) osaResult { return osaResult{Stdout: "local"} })
	osaRelayDial = func(string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			buf := make([]byte, 16)
			_, _ = server.Read(buf)
			server.Close() // took the script, then died before answering
		}()
		return client, nil
	}

	r := osaExec("x")
	if !r.failed() || !strings.Contains(r.Err, "osa relay") {
		t.Fatalf("result = %+v, want a relay error", r)
	}
	if calls.Load() != 0 {
		t.Fatalf("local runs = %d, want 0", calls.Load())
	}
}

func TestOsaExecLocalOnlySkipsRelay(t *testing.T) {
	stubOsaRelay(t, func(string) osaResult { return osaResult{Stdout: "local"} })
	osaLocalOnly = true
	osaRelayDial = func(string) (net.Conn, error) {
		t.Fatal("daemon dialled its own relay")
		return nil, nil
	}
	if r := osaExec("x"); r.Stdout != "local" {
		t.Fatalf("result = %+v", r)
	}
}

func TestOsaRelaySocketIsPrivate(t *testing.T) {
	home := shortHome(t)
	// a stale socket from a crashed daemon must not block the next one
	if err := os.MkdirAll(osaRelayDir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(osaRelayPath(home), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := listenOsaRelay(home)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	for path, want := range map[string]os.FileMode{
		osaRelayDir(home):  0o700,
		osaRelayPath(home): 0o600,
	} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", filepath.Base(path), got, want)
		}
	}
}

func TestOsaRelayRejectsOversizedScript(t *testing.T) {
	home := shortHome(t)
	calls := stubOsaRelay(t, func(string) osaResult { return osaResult{} })
	startRelay(t, home)

	r, ok := osaRelay(home, strings.Repeat("a", osaRelayMaxScript+1))
	if !ok || !strings.Contains(r.Err, "too large") {
		t.Fatalf("ok=%v result=%+v", ok, r)
	}
	if calls.Load() != 0 {
		t.Fatalf("oversized script ran")
	}
}
