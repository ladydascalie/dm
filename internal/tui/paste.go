package tui

// The paste path: an optional half of the Live contract, the two screen
// transitions that ask the terminal for bracketed paste, and the decoder for
// the framed block it delivers. A view that does not implement PasteView is
// never asked for paste framing, so its terminal bytes are the ones it always
// wrote.
//
// A bracketed paste is one event, not a run of keys. The terminal wraps the
// pasted text in ESC [ 2 0 0 ~ and ESC [ 2 0 1 ~, and everything between them
// is text: the body is never re-parsed, so an arrow or a bare escape inside a
// block stays a character the view can put in a field.

import (
	"bytes"
	"io"
)

// PasteView is the optional half of the Live contract. A view that wants a
// bracketed paste as one key implements it; the loop asks the terminal for
// paste framing for that view alone and turns it off again before it gives the
// screen back.
type PasteView interface {
	PasteMode()
}

// The framing bytes, quoted from internal/client/client_input.go's pasteStart
// and pasteEnd, and the mode bytes the loop writes for a PasteView.
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"

	enterPaste = "\x1b[?2004h"
	leavePaste = "\x1b[?2004l"
)

// EnterPaste asks the terminal to wrap a paste in the bracketed markers.
func EnterPaste(w io.Writer) error {
	_, err := io.WriteString(w, enterPaste)
	return err
}

// LeavePaste stops the bracketed framing.
func LeavePaste(w io.Writer) error {
	_, err := io.WriteString(w, leavePaste)
	return err
}

// pasteLen measures one bracketed paste at the head of buf. ok is false when
// buf does not open a paste at all, so the caller reads the sequence its own
// way. n is 0 while the end marker is still arriving, and the caller keeps
// every byte for the next read, the way an unfinished CSI already waits.
//
// A buffer shorter than the start marker waits only when it is a proper prefix
// of it: the guard is on the head alone, so ESC [ Z is still shift+tab. There
// is no cap on the body. A paste is the operator's own text, so a block of
// megabytes must decode as one key; the reader chunking it across many reads is
// what makes the wait, not a size limit.
func pasteLen(buf []byte) (n int, ok bool) {
	if len(buf) < len(pasteStart) {
		return 0, bytes.HasPrefix([]byte(pasteStart), buf)
	}
	if !bytes.HasPrefix(buf, []byte(pasteStart)) {
		return 0, false
	}
	rest := buf[len(pasteStart):]
	i := bytes.Index(rest, []byte(pasteEnd))
	if i < 0 {
		return 0, true
	}
	return len(pasteStart) + i + len(pasteEnd), true
}

// pasteKey decodes one paste from seq, which pasteLen measured, into the one
// key the view takes. The markers are framing and never reach Text, so an
// empty paste still carries the name alone.
func pasteKey(seq []byte) Key {
	return Key{Name: "paste", Text: string(seq[len(pasteStart) : len(seq)-len(pasteEnd)])}
}
