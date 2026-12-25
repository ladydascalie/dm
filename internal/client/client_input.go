package client

import (
	"bytes"
	"dm/internal/wire"
	"time"
)

var (
	pasteStart = []byte("\x1b[200~")
	pasteEnd   = []byte("\x1b[201~")
	oscFG      = []byte("\x1b]10;")
	oscBG      = []byte("\x1b]11;")
	oscClip    = []byte("\x1b]52;c;")
	// oscReplies lists the OSC sequences the input path lifts out of the
	// byte stream before it reads them as keystrokes: the two colour
	// replies and the OSC 52 clipboard probe reply.
	oscReplies = [][]byte{oscFG, oscBG, oscClip}
	osKinds    = []int{10, 11, 52}
)

// processInput reads the input buffer one step at a time until it is empty or a
// step needs more bytes from the terminal.
func (t *tui) processInput() {
	for len(t.inbuf) > 0 {
		switch t.inputStep() {
		case stepNext:
			continue
		case stepWait:
			return
		}
	}
}

// inputStep is what the input loop does after routing the bytes at the head of
// the buffer.
type inputStep int

const (
	// stepNext means the head was consumed: route the next one.
	stepNext inputStep = iota
	// stepWait means the head is incomplete: wait for the next read.
	stepWait
	// stepPass means no route claimed the head: try the next route.
	stepPass
)

// inputStep routes the bytes at the head of the buffer. The layer on top takes
// them first and the main keymap last.
func (t *tui) inputStep() inputStep {
	if s := t.kittyStep(); s != stepPass {
		return s
	}
	if t.dismissTop() {
		return stepNext
	}
	if s := t.replyStep(); s != stepPass {
		return s
	}
	if s := t.overlayStep(); s != stepPass {
		return s
	}
	return t.mainStep()
}

// dismissTop closes the box that sits on top of every layer, with the close key
// that box binds. The key is dropped here, so neither the pane nor the layer
// under the box sees it.
func (t *tui) dismissTop() bool {
	// The facts box sits on top of every layer, so esc reaches it first: it
	// closes the box and goes no further. The box binds no other escape.
	if t.git != nil && len(t.inbuf) == 1 && t.inbuf[0] == 0x1b {
		t.inbuf = nil
		t.pending = false
		t.closeGitFloat()
		return true
	}
	// The web URL box takes its two close keys the same way: esc and q close
	// it and go no further, so the pane under it never sees them. The key is
	// dropped here, the way the facts box drops its esc: a close from the desk
	// or from a snapshot keeps whatever the operator typed. The box's third
	// close key is the web-url action, which reaches it through the prefix and
	// the keymap.
	if t.webOpen() && len(t.inbuf) == 1 && (t.inbuf[0] == 0x1b || t.inbuf[0] == 'q') {
		t.inbuf = nil
		t.pending = false
		t.closeWebFloat()
		return true
	}
	return false
}

// replyStep takes an OSC colour or clipboard reply off the head of the buffer.
func (t *tui) replyStep() inputStep {
	if t.termOff {
		return stepPass
	}
	kind, value, n, started := takeOSCReply(t.inbuf)
	if !started {
		return stepPass
	}
	if n == 0 {
		// The reply is still arriving. Keep buffering; the ticker sends these
		// bytes down the normal path if they stall. The deadline is the expiry
		// instant, and every sighting re-arms it, so a reply that trickles in
		// pieces is never flushed mid-flight. The window is pasteTimeout, the
		// one a paste gets: the head already proves a machine-written reply is
		// being assembled, and it arrives in pieces with a long gap on a slow
		// link.
		t.termDeadline = time.Now().Add(pasteTimeout)
		return stepWait
	}
	t.inbuf = append([]byte(nil), t.inbuf[n:]...)
	t.termDeadline = time.Time{}
	t.noteOSCReply(kind, value)
	return stepNext
}

// overlayStep gives the bytes to the overlay that owns the keyboard, when one is
// open.
func (t *tui) overlayStep() inputStep {
	r, ok := t.overlayRoute()
	if !ok {
		return stepPass
	}
	if t.routeOverlay(r) {
		return stepNext
	}
	return stepWait
}

// overlayRoute names the key, mouse and paste handlers of the overlay that owns
// the keyboard. Nothing reaches a pane while one is open.
func (t *tui) overlayRoute() (inputRoute, bool) {
	switch {
	case t.sw != nil:
		return inputRoute{key: t.switcherKey}, true
	case t.cp != nil:
		return inputRoute{key: t.commandPaletteKey}, true
	case t.pet != nil:
		return inputRoute{key: t.petKey, mouse: t.petMouse}, true
	case t.mode == "help":
		return inputRoute{key: t.keymapKey, mouse: t.keymapWheel}, true
	case t.mode == "box":
		return inputRoute{key: t.boxKey, mouse: t.boxWheel}, true
	case t.mode == "ask":
		return inputRoute{key: t.askKey}, true
	case t.mode == "form":
		return inputRoute{key: t.formKey, mouse: t.formMouse}, true
	case t.mode == "float":
		return inputRoute{key: t.floatKey, mouse: t.floatMouse, paste: t.floatPaste}, true
	case t.mode == "shelf":
		return inputRoute{key: t.shelfKey, mouse: t.handleMouse, paste: t.shelfPaste}, true
	}
	return inputRoute{}, false
}

// inputRoute is the set of handlers one overlay answers to. A nil handler
// swallows the event it would have taken, because the overlay takes keys alone.
type inputRoute struct {
	key   func() bool
	mouse func(mouseEvent)
	paste func([]byte)
}

// routeOverlay consumes the head of the buffer for one overlay. A lone esc is
// the overlay's close key, so it skips the mouse and paste checks. It reports
// false when the bytes are incomplete, so the caller waits for more.
func (t *tui) routeOverlay(r inputRoute) bool {
	if len(t.inbuf) == 1 && t.inbuf[0] == 0x1b {
		return r.key()
	}
	if ev, n, ok := parseMouse(t.inbuf); ok {
		t.inbuf = t.inbuf[n:]
		if r.mouse != nil {
			r.mouse(ev)
		}
		return true
	} else if n == 0 {
		return false // partial sequence, wait for the rest
	}
	if seq, n, started := t.takePaste(); started {
		if n == 0 {
			t.holdPaste(time.Now())
			return false
		}
		t.inbuf = append([]byte(nil), t.inbuf[n:]...)
		if r.paste != nil {
			r.paste(seq)
		}
		return true
	}
	return r.key()
}

// mainStep routes the bytes at the head of the buffer with no overlay open: a
// paste, the pointer, the mode prompt or the main keymap.
func (t *tui) mainStep() inputStep {
	if seq, n, started := t.takePaste(); started {
		if n == 0 {
			// The marker is still arriving. Keep buffering; the ticker sends
			// these bytes down the normal path if they stall.
			t.holdPaste(time.Now())
			return stepWait
		}
		rest := append([]byte(nil), t.inbuf[n:]...)
		t.forwardPaste(seq)
		t.inbuf = rest
		return stepNext
	}
	// These bytes cannot start a paste, so any earlier partial marker is
	// disproved and must not be flushed early.
	t.pasteDeadline = time.Time{}
	t.pasteHeld = 0
	if ev, n, ok := parseMouse(t.inbuf); ok {
		t.inbuf = t.inbuf[n:]
		// An input prompt or the session picker owns the keyboard and the
		// screen, not the pointer: a stray click must not move the draft, the
		// focus or a pane under a full-screen picker out from under it. The
		// picker paints over every rail and pane rect, so a click there acts on
		// UI the operator cannot see.
		if t.mode != "rename" && t.mode != "search" && t.mode != "sessions" {
			t.handleMouse(ev)
		}
		return stepNext
	} else if n == 0 {
		return stepWait // partial sequence, wait for the rest
	}
	return t.modeStep()
}

// modeStep routes the bytes to the prompt that owns the keyboard.
func (t *tui) modeStep() inputStep {
	key, ok := t.modeKey()
	if !ok {
		return t.keyStep()
	}
	if key() {
		return stepNext
	}
	return stepWait
}

// modeKey names the key handler of the open prompt mode.
func (t *tui) modeKey() (func() bool, bool) {
	switch t.mode {
	case "rename":
		return t.renameKey, true
	case "search":
		return t.searchKey, true
	case "sessions":
		return t.pickerKey, true
	case "menu":
		return t.menuKey, true
	case "layout":
		return t.layoutKey, true
	case "scroll":
		return t.scrollKey, true
	}
	return nil, false
}

// keyStep reads the head as a key. An armed sequence takes the main keymap; a
// plain buffer goes to the pane, with the prefix and the paste markers lifted
// out of it.
func (t *tui) keyStep() inputStep {
	if t.armed {
		if !t.armedKey() {
			return stepWait
		}
		return stepNext
	}
	return t.bulkStep()
}

// bulkStep sends a buffer of plain keystrokes to the pane. The prefix arms where
// it stands, and the bytes before it belong to the pane. A paste marker heads
// the buffer on the next pass.
func (t *tui) bulkStep() inputStep {
	prefix := t.km().PrefixBytes()
	pi := -1
	if !t.pasteOff {
		pi = bytes.Index(t.inbuf, pasteStart)
	}
	ci := -1
	if len(prefix) > 0 {
		ci = bytes.Index(t.inbuf, prefix)
	}
	if ki := kittyAt(t.inbuf); ki > 0 && (ci < 0 || ki < ci) {
		// Plain bytes before a kitty sequence are keys. The sequence is
		// translated at the head on the next pass, where a split read can
		// complete it, so no pane ever sees half of one.
		_ = t.conn.Send(wire.Msg{Type: "keys", Keys: t.inbuf[:ki]})
		t.inbuf = append([]byte(nil), t.inbuf[ki:]...)
		return stepNext
	}
	if ci >= 0 && (pi < 0 || ci < pi) {
		// The prefix arms. Bytes before it belong to the pane.
		if ci > 0 {
			_ = t.conn.Send(wire.Msg{Type: "keys", Keys: t.inbuf[:ci]})
		}
		t.inbuf = append([]byte(nil), t.inbuf[ci+len(prefix):]...)
		t.arm()
		return stepNext
	}
	if pi > 0 {
		// Plain bytes before a paste are keys; the paste itself is handled at
		// the head of the buffer on the next pass.
		_ = t.conn.Send(wire.Msg{Type: "keys", Keys: t.inbuf[:pi]})
		t.inbuf = append([]byte(nil), t.inbuf[pi:]...)
		return stepNext
	}
	if pi < 0 && partialPrefix(t.inbuf, prefix) {
		// The buffer ends with the head of the prefix key. Wait for the rest;
		// the ticker forwards the bytes if they stall.
		if !t.pending {
			t.pending = true
			t.escAt = time.Now()
		}
		return stepWait
	}
	return t.bulkReplyStep()
}

// bulkReplyStep splits a plain buffer at an OSC reply: the keys before a reply go
// to the pane, and the reply is handled at the head on the next pass. A reply
// still arriving keeps its tail and waits, so a keystroke never carries half of
// it into a pane.
func (t *tui) bulkReplyStep() inputStep {
	if at := oscReplyAt(t.inbuf); at > 0 {
		// A colour reply shares this read with a keystroke. Send the keys
		// before it; the reply is handled at the head next pass.
		_ = t.conn.Send(wire.Msg{Type: "keys", Keys: t.inbuf[:at]})
		t.inbuf = append([]byte(nil), t.inbuf[at:]...)
		return stepNext
	}
	if at := oscReplyTail(t.inbuf); at > 0 {
		// A reply is still arriving after a keystroke. Send the keys before it
		// and keep the tail; the deadline flushes it as ordinary input if it
		// never completes.
		_ = t.conn.Send(wire.Msg{Type: "keys", Keys: t.inbuf[:at]})
		t.inbuf = append([]byte(nil), t.inbuf[at:]...)
		t.termDeadline = time.Now().Add(pasteTimeout)
		return stepWait
	}
	_ = t.conn.Send(wire.Msg{Type: "keys", Keys: t.inbuf})
	t.inbuf = nil
	return stepNext
}
