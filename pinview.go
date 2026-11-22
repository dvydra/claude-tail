package main

// The `p` pin view: the tail itself, in an alt-screen view that entire-tail
// scrolls rather than the terminal. The main tail prints into iTerm's
// scrollback, and iTerm never tells us when the reader scrolls up, so "stay at
// the bottom until I scroll away" can't be done there. Here we own the
// viewport: the view opens pinned to the bottom and follows the transcript as it
// grows; scrolling up (wheel, ↑, PgUp, g) unpins it and holds still while new
// lines pile up below; End, G or p pins it again. p while pinned, q or Esc goes
// back to the normal tail, which catches up on whatever landed meanwhile.
//
// Split like tree.go: pinKeys + updatePin + drawPin are pure and unit-tested,
// pinSource renders the transcript, runPinView is the thin tty driver. It runs
// on the render goroutine with the keyboard goroutine parked, the same hand-off
// as the focus overlay.
//
// Mouse reporting is on while the view is open, so the wheel arrives as input
// we can act on. The cost is that a plain drag no longer selects text in here
// (Option-drag still does in iTerm); the normal tail, where copying happens,
// is untouched.

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

type pinInput int

const (
	pinNone pinInput = iota
	pinUp
	pinDown
	pinPageUp
	pinPageDown
	pinTop
	pinBottom // End / G: pin
	pinToggle // p: pin when paused, leave when pinned
	pinQuit
	pinWheelUp
	pinWheelDown
)

// pinWheelStep is how many lines one wheel notch scrolls.
const pinWheelStep = 3

// pinState is the viewport: the first visible line, and whether it sticks to
// the bottom as the transcript grows.
type pinState struct {
	Top    int
	Pinned bool
}

// pinBody is the number of transcript rows: the screen minus the footer.
func pinBody(h int) int { return max(h-1, 1) }

// pinKeys decodes one tty read into inputs. A read can hold several: a fast
// wheel spin delivers a run of SGR mouse reports in one chunk, and each of them
// is a notch.
func pinKeys(b []byte) []pinInput {
	var out []pinInput
	for len(b) > 0 {
		in, n := pinKey(b)
		if n <= 0 {
			n = 1
		}
		if in != pinNone {
			out = append(out, in)
		}
		b = b[n:]
	}
	return out
}

// pinKey decodes the input at the start of b and reports how many bytes it used.
func pinKey(b []byte) (pinInput, int) {
	if b[0] != 0x1b {
		switch b[0] {
		case 'q', 'Q', 0x03, 0x04:
			return pinQuit, 1
		case 'p', 'P':
			return pinToggle, 1
		case 'k':
			return pinUp, 1
		case 'j':
			return pinDown, 1
		case ' ', 0x06: // Space, Ctrl-F
			return pinPageDown, 1
		case 'b', 0x02: // Ctrl-B
			return pinPageUp, 1
		case 'g':
			return pinTop, 1
		case 'G':
			return pinBottom, 1
		}
		return pinNone, 1
	}
	if len(b) == 1 {
		return pinQuit, 1 // a bare Esc
	}
	if b[1] != '[' && b[1] != 'O' {
		return pinNone, 1
	}
	// SGR mouse: ESC [ < button ; x ; y (M|m)
	if b[1] == '[' && len(b) > 2 && b[2] == '<' {
		end := bytes.IndexAny(b[3:], "Mm")
		if end < 0 {
			return pinNone, len(b)
		}
		n := 3 + end + 1
		fields := strings.Split(string(b[3:3+end]), ";")
		btn, err := strconv.Atoi(fields[0])
		if err != nil || b[n-1] != 'M' {
			return pinNone, n
		}
		switch btn &^ (4 | 8 | 16) { // shift/meta/ctrl don't change the direction
		case 64:
			return pinWheelUp, n
		case 65:
			return pinWheelDown, n
		}
		return pinNone, n
	}
	// CSI / SS3: parameter bytes, then one final byte.
	i := 2
	for i < len(b) && b[i] >= 0x20 && b[i] <= 0x3f {
		i++
	}
	if i >= len(b) {
		return pinNone, len(b)
	}
	n := i + 1
	params := string(b[2:i])
	switch b[i] {
	case 'A':
		return pinUp, n
	case 'B':
		return pinDown, n
	case 'H':
		return pinTop, n
	case 'F':
		return pinBottom, n
	case '~':
		switch params {
		case "1", "7":
			return pinTop, n
		case "4", "8":
			return pinBottom, n
		case "5":
			return pinPageUp, n
		case "6":
			return pinPageDown, n
		}
	}
	return pinNone, n
}

// updatePin applies one input. maxTop is the last valid Top (the transcript's
// length minus the body height); body is the body height. quit asks the driver
// to leave the view.
func updatePin(st pinState, in pinInput, maxTop, body int) (next pinState, quit bool) {
	if st.Pinned {
		st.Top = maxTop
	}
	down := func(n int) {
		st.Top = min(st.Top+n, maxTop)
		st.Pinned = st.Top >= maxTop
	}
	up := func(n int) {
		st.Top = max(st.Top-n, 0)
		st.Pinned = false
	}
	switch in {
	case pinQuit:
		return st, true
	case pinToggle:
		if st.Pinned {
			return st, true
		}
		st.Top, st.Pinned = maxTop, true
	case pinBottom:
		st.Top, st.Pinned = maxTop, true
	case pinTop:
		st.Top, st.Pinned = 0, false
	case pinUp:
		up(1)
	case pinWheelUp:
		up(pinWheelStep)
	case pinPageUp:
		up(max(body-1, 1))
	case pinDown:
		down(1)
	case pinWheelDown:
		down(pinWheelStep)
	case pinPageDown:
		down(max(body-1, 1))
	}
	return st, false
}

// settlePin fits the viewport to the transcript after it grew or the screen
// changed: a pinned view goes to the new bottom, a paused one stays where it
// is, kept inside the transcript.
func settlePin(st pinState, maxTop int) pinState {
	if st.Pinned {
		st.Top = maxTop
	}
	st.Top = min(max(st.Top, 0), maxTop)
	return st
}

// drawPin renders one frame: the visible transcript rows, then a footer that
// says whether the view is following and, when it isn't, how much is below.
func drawPin(lines []string, st pinState, w, h int, theme Theme) string {
	body := pinBody(h)
	var b strings.Builder
	b.WriteString("\x1b[H")
	shown := 0
	for i := st.Top; i < st.Top+body && i < len(lines); i++ {
		b.WriteString(ansiClip(lines[i], w) + "\x1b[K\n")
		shown++
	}
	for ; shown < body; shown++ {
		b.WriteString("\x1b[K\n")
	}
	var foot string
	if st.Pinned {
		foot = theme.UserANSI + "● pinned to bottom" + reset + theme.DimANSI +
			" · scroll up to pause · p or q back to the tail" + reset
	} else {
		below := max(len(lines)-(st.Top+body), 0)
		foot = "\x1b[1m‖ paused" + reset + theme.DimANSI +
			fmt.Sprintf(" · %d lines below · p or End to pin · q back to the tail", below) + reset
	}
	b.WriteString(" " + ansiClip(foot, max(w-1, 1)) + "\x1b[K\x1b[J")
	return b.String()
}

// pinSource renders the followed transcript for the view and keeps it current.
// An append-only transcript is rendered incrementally — only lines added since
// the last look go through the renderer — because the view checks the file
// twice a second and a long session re-rendered from the top on every write is
// real work. Amp and agy rewrite their files rather than append, and a changed
// width changes every wrapped line, so those take a full render.
type pinSource struct {
	path    string
	rewrite bool // the file is rewritten, not appended to: always render it whole
	newR    func(io.Writer, int) (*Renderer, error)
	emit    func(*Renderer, []byte)

	buf    bytes.Buffer
	rr     *Renderer
	offset int64
	width  int
	sig    string
	lines  []string
}

// refresh brings lines up to date for a screen width and reports whether they
// changed.
func (s *pinSource) refresh(width int) bool {
	sig := fileSig(s.path)
	if s.rr != nil && width == s.width && sig == s.sig {
		return false
	}
	d, err := os.ReadFile(s.path)
	if err != nil {
		if s.rr == nil {
			s.lines = []string{"  (cannot read " + s.path + ")"}
			s.width, s.sig = width, sig
			return true
		}
		return false
	}
	full := s.rr == nil || width != s.width || s.rewrite || int64(len(d)) < s.offset
	if full {
		rr, err := s.newR(&s.buf, width)
		if err != nil {
			return false
		}
		s.rr, s.offset = rr, 0
		s.buf.Reset()
	}
	end := liveOffset(d)
	for _, l := range splitLines(d[s.offset:end]) {
		s.emit(s.rr, l)
	}
	s.offset = end
	s.width, s.sig = width, sig
	s.lines = strings.Split(strings.TrimRight(s.buf.String(), "\n"), "\n")
	return true
}

// runPinView runs the pin view on the shared tty until the reader leaves it.
func runPinView(tty *os.File, theme Theme, src *pinSource) {
	saved, ok := setRawTimed(tty)
	if !ok {
		return
	}
	defer restoreCbreak(tty, saved)
	// Alt-screen, hidden cursor, and wheel reporting (1000 = buttons, which
	// carries the wheel; 1006 = SGR encoding, so large coordinates survive).
	if _, err := io.WriteString(tty, "\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h"); err != nil {
		return
	}
	defer io.WriteString(tty, "\x1b[?1006l\x1b[?1000l\x1b[?25h\x1b[?1049l")

	st := pinState{Pinned: true}
	buf := make([]byte, 512)
	lastFrame := ""
	for {
		w, h := termSize(tty)
		src.refresh(max(w-1, 1))
		body := pinBody(h)
		maxTop := max(len(src.lines)-body, 0)
		st = settlePin(st, maxTop)
		if frame := drawPin(src.lines, st, w, h, theme); frame != lastFrame {
			io.WriteString(tty, frame)
			lastFrame = frame
		}

		n, err := tty.Read(buf)
		// The raw timed read reports a quiet half-second as (0, io.EOF): that's
		// the follow tick, not the end of input (see focus.go).
		if err != nil && err != io.EOF {
			return
		}
		if n == 0 {
			continue
		}
		// A lone ESC may be the first byte of a sequence whose rest is still
		// in flight; give it one more read before calling it the Esc key.
		if n == 1 && buf[0] == 0x1b {
			if m, _ := tty.Read(buf[1:]); m > 0 {
				n += m
			}
		}
		for _, in := range pinKeys(buf[:n]) {
			var quit bool
			if st, quit = updatePin(st, in, maxTop, body); quit {
				return
			}
		}
	}
}

// pinRenderer builds the view's renderer with the tail's current settings: the
// same theme, tool style, collapse and mrkdwn mode the reader has chosen, wrapped
// to the view's width.
func pinRenderer(r *Renderer) func(io.Writer, int) (*Renderer, error) {
	return func(w io.Writer, width int) (*Renderer, error) {
		pr, err := newRenderer(w, r.theme, "full", 0, width)
		if err != nil {
			return nil, err
		}
		pr.setTableCols(width)
		pr.toolStyle.Store(r.toolStyle.Load())
		pr.showThinking.Store(r.showThinking.Load())
		pr.collapse.Store(r.collapse.Load())
		pr.collapseDefault = r.collapseDefault
		pr.mrkdwn.Store(r.mrkdwn.Load())
		pr.collapseHint = "leave with q and press c to expand"
		return pr, nil
	}
}
