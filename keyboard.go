package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// keyAction is what a single keypress means during live follow.
type keyAction int

const (
	keyNone keyAction = iota
	keyCycleTools
	keyCycleTheme
	keyToggleCollapse
	keyReload
	keyQuit
	keyBackToTree
	keyHelp
	keyYank
	keyToggleMrkdwn
	keyToggleWrap
	keyToggleThinking // h: toggle thinking/reasoning blocks ("hmm")
	keyDrift
	keyTrails // g: the trail status modal (trailview.go)
	keyFocus  // not a keyActionFor result: the `→` escape sequence decodes to it
	keySend
	keySendOff // sent by the keyboard when send mode ends, so the render goroutine can say so
	keyWorkspace
	keyRestartArm    // Ctrl-R: ask whether to restart the tail
	keyRestart       // the `y` that confirms it; the keyboard stops reading
	keyRestartCancel // any other key after Ctrl-R
	keyPin           // p: the pinned, self-scrolling view (pinview.go)
)

// keyActionFor maps a raw input byte to an action. Ctrl-C is left to the signal
// handler (ISIG stays enabled in cbreak mode), so it isn't handled here; Ctrl-D
// (0x04) and Ctrl-X (0x18) arrive as bytes once canonical mode is off (neither is
// a signal-generating control char, so cbreak passes them straight through).
func keyActionFor(b byte) keyAction {
	switch b {
	case 't':
		return keyCycleTools
	case 'T':
		return keyCycleTheme
	case 'c', 'C':
		return keyToggleCollapse
	case 'r', 'R':
		return keyReload
	case 'q', 'Q', 0x04:
		return keyQuit
	case 0x18: // Ctrl-X
		return keyBackToTree
	case 0x17: // Ctrl-W
		return keyWorkspace
	case '?':
		return keyHelp
	case 'y', 'Y':
		return keyYank
	case 'm', 'M':
		return keyToggleMrkdwn
	case 'd', 'D':
		return keyDrift
	case 'g', 'G':
		return keyTrails
	case 'w', 'W':
		return keyToggleWrap
	case 'h', 'H':
		return keyToggleThinking
	case 'p', 'P':
		return keyPin
	case sendToggle:
		return keySend
	case restartToggle:
		return keyRestartArm
	}
	return keyNone
}

// liveKey turns one tty read into an action, and only a read holding exactly
// ONE keypress counts: a single byte, or a single complete escape sequence.
// Anything longer is a burst nobody typed key by key — a paste, or the arrow
// keys iTerm sends to move the cursor on a click — and acting on its first byte
// misfires. Measured live: ~14 KB of `ESC [ D`, read 16 bytes at a time, splits
// on a 3-byte stride, so every third read began with a bare `D` and the tail
// ran drift checks back to back for minutes. A human can't type two keys
// inside one blocking read, so dropping multi-key reads costs nothing.
func liveKey(b []byte) keyAction {
	switch {
	case len(b) == 1:
		return keyActionFor(b[0])
	case singleEscape(b):
		if k, _ := decodeKey(b); k == kRight {
			return keyFocus
		}
	}
	return keyNone
}

// singleEscape reports whether b is exactly one CSI/SS3 sequence: ESC, `[` or
// `O`, parameter bytes, and a final byte that is the last byte of b.
func singleEscape(b []byte) bool {
	if len(b) < 3 || b[0] != 0x1b || (b[1] != '[' && b[1] != 'O') {
		return false
	}
	for i, c := range b[2:] {
		if c >= 0x40 && c <= 0x7e {
			return i == len(b)-3
		}
		if c < 0x20 || c > 0x3f {
			return false
		}
	}
	return false
}

// openControlTTY opens the controlling terminal in cbreak mode (single-key, no
// echo, but output processing and signals left intact, so the stream doesn't
// staircase and Ctrl-C still signals). Returns ok=false when there's no usable
// tty.
func openControlTTY() (tty *os.File, saved string, ok bool) {
	if !isCharDevice(os.Stdin) {
		return nil, "", false
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, "", false
	}
	saved, ok = setCbreak(tty)
	if !ok {
		tty.Close()
		return nil, "", false
	}
	return tty, saved, true
}

// startKeyboardOn reads keys off an already-cbreak tty and reports them to the
// render goroutine, which is the only thing that ever renders: display toggles
// go to actionCh, the two alt-screen overlays to overlayCh (and the goroutine
// parks on resumeCh until they return, so there is one tty reader at all times
// — two fds on one tty race for input), and a quit key reports exit code 0 on
// codeCh. Returns a restore func the caller must run before exit.
//
// When treeEnabled is true, Ctrl-X signals treeCh and the goroutine RETURNS
// (stops reading), so the tree picker that follows is the sole reader of the tty;
// the caller's live loop restores the tty and re-enters the picker. When false
// (non-Claude/Amp session or no tree in scope), Ctrl-X is ignored because
// there's nothing to go back to.
//
// Ctrl-T asks the render goroutine for the agent pane on overlayCh and waits for
// the answer on sendPaneCh. With a pane, this goroutine forwards keys to it
// (forwardKeys) until the next Ctrl-T, while rendering carries on.
func startKeyboardOn(tty *os.File, saved string, treeEnabled bool, codeCh chan<- int, actionCh chan<- keyAction, overlayCh chan<- keyAction, treeCh chan<- struct{}, resumeCh <-chan struct{}, sendPaneCh <-chan string, echoCh chan<- []byte) func() {
	var once sync.Once
	restore := func() {
		once.Do(func() {
			restoreCbreak(tty, saved)
			tty.Close()
		})
	}

	go func() {
		buf := make([]byte, 16)
		restartArmed := false
		for {
			n, err := tty.Read(buf)
			if err != nil {
				codeCh <- 0
				return
			}
			if n == 0 {
				continue
			}
			if restartArmed {
				// The key after Ctrl-R answers the question and nothing else:
				// `y` restarts, anything else cancels and is swallowed, so a
				// mistyped chord can't also toggle a display setting.
				restartArmed = false
				if n == 1 && (buf[0] == 'y' || buf[0] == 'Y') {
					// Stop reading, like Ctrl-X: the exec'd tail opens its
					// own tty reader, and this one must not race it.
					actionCh <- keyRestart
					return
				}
				actionCh <- keyRestartCancel
				continue
			}
			switch act := liveKey(buf[:n]); act {
			case keyFocus:
				// → enters the subagent focus overlay. We hand the tty to the
				// render goroutine (which runs the alt-screen overlay) and PARK
				// here until it signals done, so there's never two readers on
				// the tty.
				overlayCh <- keyFocus
				<-resumeCh
			case keyQuit:
				codeCh <- 0
				return
			case keyBackToTree:
				// Only meaningful for a Claude session on a tty (the tree is
				// Claude-only). Signal the live loop and STOP reading so the
				// picker's tty reader is the sole one, then return.
				if treeEnabled {
					treeCh <- struct{}{}
					return
				}
			case keyHelp:
				// Same hand-off as the focus overlay: the render goroutine draws
				// the modal on this fd while we park, so there's one tty reader.
				overlayCh <- keyHelp
				<-resumeCh
			case keyDrift:
				overlayCh <- keyDrift
				<-resumeCh
			case keyTrails:
				overlayCh <- keyTrails
				<-resumeCh
			case keyPin:
				overlayCh <- keyPin
				<-resumeCh
			case keySend:
				overlayCh <- keySend
				pane := <-sendPaneCh
				if pane == "" {
					continue // the render goroutine already said why
				}
				err := forwardKeys(tty, pane, func(b []byte) { echoCh <- b })
				actionCh <- keySendOff
				if err != nil {
					codeCh <- 0
					return
				}
			case keyRestartArm:
				restartArmed = true
				actionCh <- act
			case keyNone:
			default:
				// Every display toggle is applied by the RENDER goroutine: each one
				// now re-renders the history, and only
				// that goroutine may touch the screen. Never coalesced — a second
				// `y` means "one more message", and two `t` presses are two steps
				// through the cycle, so a dropped press would land on the wrong
				// state.
				actionCh <- act
			}
		}
	}()
	return restore
}

// setCbreak puts tty into cbreak mode via stty (which handles the BSD/Linux
// termios differences itself) and returns the prior settings for restore. Only
// canonical mode and echo are disabled — output post-processing and signal keys
// are left on. ok is false if stty isn't usable.
func setCbreak(tty *os.File) (saved string, ok bool) {
	var buf bytes.Buffer
	get := exec.Command("stty", "-g")
	get.Stdin = tty
	get.Stdout = &buf
	if get.Run() != nil {
		return "", false
	}
	saved = strings.TrimSpace(buf.String())

	set := exec.Command("stty", "-icanon", "-echo", "min", "1", "time", "0")
	set.Stdin = tty
	if set.Run() != nil {
		// Best-effort restore of whatever we read, then report failure.
		restoreCbreak(tty, saved)
		return "", false
	}
	return saved, true
}

// setRaw is like setCbreak but also disables signal keys (-isig), so Ctrl-C
// arrives as a byte (0x03) instead of a signal. The alt-screen tree uses this so
// a Ctrl-C is caught by the loop and the terminal is restored cleanly (alt-screen
// off, cursor back) rather than the process dying with the screen left raw.
// Restored with restoreCbreak.
func setRaw(tty *os.File) (saved string, ok bool) {
	var buf bytes.Buffer
	get := exec.Command("stty", "-g")
	get.Stdin = tty
	get.Stdout = &buf
	if get.Run() != nil {
		return "", false
	}
	saved = strings.TrimSpace(buf.String())

	set := exec.Command("stty", "-icanon", "-echo", "-isig", "min", "1", "time", "0")
	set.Stdin = tty
	if set.Run() != nil {
		restoreCbreak(tty, saved)
		return "", false
	}
	return saved, true
}

// setRawTimed is setRaw with a read timeout (min 0, time 5 = 0.5s): tty.Read
// returns n==0 after the timeout even with no keypress. The focus overlay uses
// this to poll the subagent file for new content between keystrokes (live
// follow) on a single goroutine. Restored with restoreCbreak.
func setRawTimed(tty *os.File) (saved string, ok bool) {
	var buf bytes.Buffer
	get := exec.Command("stty", "-g")
	get.Stdin = tty
	get.Stdout = &buf
	if get.Run() != nil {
		return "", false
	}
	saved = strings.TrimSpace(buf.String())

	set := exec.Command("stty", "-icanon", "-echo", "-isig", "min", "0", "time", "5")
	set.Stdin = tty
	if set.Run() != nil {
		restoreCbreak(tty, saved)
		return "", false
	}
	return saved, true
}

func restoreCbreak(tty *os.File, saved string) {
	if saved == "" {
		return
	}
	cmd := exec.Command("stty", saved)
	cmd.Stdin = tty
	_ = cmd.Run()
}
