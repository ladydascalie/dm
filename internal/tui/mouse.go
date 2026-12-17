package tui

// The mouse path: an optional half of the view contract, the two screen
// transitions that turn the terminal's reports on and off, and the decoder for
// the reports the loop delivers. A view that does not implement MouseView is
// never asked for a report, so its terminal bytes are the ones it always wrote.
//
// A wheel notch, a button press and a button release are decoded. A motion and
// a drag have nowhere to go in these views: no view here selects text or drags
// a split, so the loop consumes them whole instead of inventing an event nobody
// binds.

import (
	"io"
	"strconv"
	"strings"
)

// Mouse is one mouse report. Wheel is the notch count: positive scrolls up,
// toward the head of a conversation, negative scrolls down, and 0 for a button
// report. Col and Row are the cell the pointer was over, 1-based as the report
// carried them, so a view can decide which surface it clicked. Button is 0 for
// left, 1 for middle and 2 for right, and -1 for a wheel report, which names no
// button. Release is true on a release and false on a press.
type Mouse struct {
	Wheel    int
	Col, Row int
	Button   int
	Release  bool
}

// noButton is the Button of a report that names no button, which is every
// wheel report.
const noButton = -1

// MouseView is the optional half of the Live contract. A view that wants the
// mouse implements it; the loop turns the terminal's reports on for that view
// alone and off again before it gives the screen back.
type MouseView interface {
	Mouse(m Mouse) []Cmd
}

// The screen transitions the loop writes for a MouseView. SGR encoding (?1006)
// is what every terminal dm runs in sends; the button report (?1000) carries
// the wheel, the press and the release. They are separate from enterScreen and
// leaveScreen, so the bytes a view without the mouse sees do not change.
const (
	enterMouse = "\x1b[?1000h\x1b[?1006h"
	leaveMouse = "\x1b[?1006l\x1b[?1000l"
)

// EnterMouse asks the terminal for button reports in SGR encoding.
func EnterMouse(w io.Writer) error {
	_, err := io.WriteString(w, enterMouse)
	return err
}

// LeaveMouse stops the button reports, in the reverse order of EnterMouse.
func LeaveMouse(w io.Writer) error {
	_, err := io.WriteString(w, leaveMouse)
	return err
}

// mouseMods is the modifier mask a report carries: shift 4, meta 8, ctrl 16.
// The bits ride along on a report without changing which event it is, so the
// decoder drops them before it reads the code.
const mouseMods = 0x1c

// reportCap is the longest SGR mouse report the decoder will measure. A report
// is a dozen bytes at most; the cap keeps a stray ESC [ < from swallowing a
// whole read while it waits for a terminator that never comes.
const reportCap = 64

// reportLen measures one SGR mouse report at the head of buf: ESC [ < then its
// fields then M or m. A report is measured by its own grammar, not by the CSI
// final-byte rule, because a field that is not a number holds a letter that
// rule would read as the end of the sequence, and the digits after it would
// then be typed into a prompt.
//
// ok is false when buf does not open a report at all, so the caller reads the
// sequence its own way. n is 0 while the terminator is still arriving, and the
// caller keeps every byte.
func reportLen(buf []byte) (n int, ok bool) {
	if len(buf) < 3 || buf[0] != 0x1b || buf[1] != '[' || buf[2] != '<' {
		return 0, false
	}
	limit := min(len(buf), reportCap)
	for i := 3; i < limit; i++ {
		if buf[i] == 'M' || buf[i] == 'm' {
			return i + 1, true
		}
	}
	if len(buf) >= reportCap {
		// No terminator in a report's worth of bytes: this is not one.
		return 0, false
	}
	return 0, true
}

// mouseReport reads one SGR mouse report: ESC [ < Cb ; Cx ; Cy, then M for a
// press or m for a release. The code decides the event: the wheel bit picks a
// notch, the motion bit is an event no view here binds, and the rest is a
// button number. A report whose code names none of those is consumed and
// dropped, so its digits never reach a prompt.
func mouseReport(seq []byte) (Mouse, bool) {
	if len(seq) < 4 || seq[0] != 0x1b || seq[1] != '[' || seq[2] != '<' {
		return Mouse{}, false
	}
	fields := strings.Split(string(seq[3:len(seq)-1]), ";")
	if len(fields) != 3 {
		return Mouse{}, false
	}
	cb, err := strconv.Atoi(fields[0])
	if err != nil || cb < 0 {
		return Mouse{}, false
	}
	col, err := strconv.Atoi(fields[1])
	if err != nil {
		return Mouse{}, false
	}
	row, err := strconv.Atoi(fields[2])
	if err != nil {
		return Mouse{}, false
	}
	base := cb &^ mouseMods
	switch {
	case base&32 != 0:
		// The motion bit is a moved pointer, a dragged wheel or a drag. No view
		// here binds it, so it is consumed with no event.
		return Mouse{}, false
	case base >= 128:
		// A code with bit 128 set names an extended button, which is not one of
		// the three this package names.
		return Mouse{}, false
	case base&64 != 0:
		// 64 is wheel up and 65 is wheel down. 66 and 67 are the horizontal
		// wheel, which is not a notch a view here scrolls on.
		switch base & 3 {
		case 0:
			return Mouse{Wheel: 1, Col: col, Row: row, Button: noButton}, true
		case 1:
			return Mouse{Wheel: -1, Col: col, Row: row, Button: noButton}, true
		}
		return Mouse{}, false
	}
	button := base & 3
	if button > 2 {
		// Three is the release code the older report format used, and it names
		// no button. SGR marks a release with the final byte instead.
		return Mouse{}, false
	}
	return Mouse{Col: col, Row: row, Button: button, Release: seq[len(seq)-1] == 'm'}, true
}
