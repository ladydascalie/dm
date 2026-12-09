package tui

// The mouse path: an optional half of the view contract, the two screen
// transitions that turn the terminal's reports on and off, and the decoder for
// the one report the loop delivers. A view that does not implement MouseView is
// never asked for a report, so its terminal bytes are the ones it always wrote.
//
// Only the wheel is decoded. A click, a motion and a drag have nowhere to go in
// these views: no view here selects text or drags a split, so the loop consumes
// them whole instead of inventing an event nobody binds.

import (
	"io"
	"strconv"
	"strings"
)

// Mouse is one wheel report. Wheel is the notch count: positive scrolls up,
// toward the head of a conversation, negative scrolls down. Col and Row are the
// cell the pointer was over, so a view can decide which surface it scrolled.
type Mouse struct {
	Wheel int
	Col   int
	Row   int
}

// MouseView is the optional half of the Live contract. A view that wants the
// wheel implements it; the loop turns the terminal's reports on for that view
// alone and off again before it gives the screen back.
type MouseView interface {
	Mouse(m Mouse) []Cmd
}

// The screen transitions the loop writes for a MouseView. SGR encoding (?1006)
// is what every terminal dm runs in sends; the button report (?1000) carries the
// wheel. They are separate from enterScreen and leaveScreen, so the bytes a view
// without the mouse sees do not change.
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

// mouseReport reads one SGR mouse report: ESC [ < Cb ; Cx ; Cy, then M for a
// press or m for a release. A report that is not a wheel notch is not a mouse
// event this package has a name for, so it is consumed and dropped.
func mouseReport(seq []byte) (Mouse, bool) {
	if len(seq) < 7 || seq[0] != 0x1b || seq[1] != '[' || seq[2] != '<' {
		return Mouse{}, false
	}
	fields := strings.Split(string(seq[3:len(seq)-1]), ";")
	if len(fields) != 3 {
		return Mouse{}, false
	}
	cb, err := strconv.Atoi(fields[0])
	if err != nil {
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
	// 64 is wheel up and 65 is wheel down. The modifier bits (shift 4, meta 8,
	// ctrl 16) ride along without changing the notch, and the motion bit (32)
	// keeps a dragged wheel from reading as a notch.
	switch cb &^ 0x1c {
	case 64:
		return Mouse{Wheel: 1, Col: col, Row: row}, true
	case 65:
		return Mouse{Wheel: -1, Col: col, Row: row}, true
	}
	return Mouse{}, false
}
