package client

// The kitty keyboard protocol's CSI u form, translated back to the bytes a pane
// read before the client pushed the protocol. The translation runs at the input
// edge, so every route below it, the prefix, the keymap, an overlay and a pane,
// sees the legacy encodings it already binds.
//
// The push asks for the disambiguate flag alone, so only the keys that were
// ambiguous change: escape, enter, tab, backspace, ctrl+key, alt+key and
// shift+tab. The arrows, home, end, delete, the page keys and the function keys
// arrive in the legacy encodings they always had, and pass through
// byte-identical.

import (
	"bytes"
	"strconv"
	"time"
)

// shiftEnter is shift+enter as the kitty protocol reports it. It is the one key
// with no legacy encoding, so it is the one sequence forwarded to a pane whole.
const shiftEnter = "\x1b[13;2u"

// kittyStep rewrites a kitty sequence at the head of the buffer into the bytes
// the pane and the keymap read before the protocol. A known sequence is
// replaced, and the loop routes the legacy bytes. A sequence with no legacy
// form stays in the buffer so its route forwards it whole, and a sequence this
// table does not know stays the same way: the pane that understands it is the
// only one that can say. A sequence still arriving waits for its tail.
func (t *tui) kittyStep() inputStep {
	if t.kittyOff {
		return stepPass
	}
	legacy, n, started := takeKitty(t.inbuf)
	if !started {
		// A head that cannot become a kitty sequence disproves the hold a
		// previous read armed, so its deadline cannot fire on later input.
		t.kittyDeadline = time.Time{}
		t.kittyHeld = 0
		return stepPass
	}
	if n == 0 {
		t.holdKitty(time.Now())
		return stepWait
	}
	t.kittyDeadline = time.Time{}
	t.kittyHeld = 0
	if legacy == nil {
		return stepPass
	}
	rest := append([]byte(nil), t.inbuf[n:]...)
	t.inbuf = append(append([]byte(nil), legacy...), rest...)
	return stepNext
}

// takeKitty reads one kitty sequence at the head of buf: ESC [ params u. It
// returns the bytes the sequence stands for, its length, and whether the head
// is a kitty sequence. n == 0 with started true means the sequence is still
// arriving. legacy nil with n > 0 means the sequence has no legacy form and is
// forwarded whole. A bare escape head is not claimed: the paste route already
// waits on it.
func takeKitty(buf []byte) (legacy []byte, n int, started bool) {
	if len(buf) < 3 || buf[0] != 0x1b || buf[1] != '[' {
		return nil, 0, false
	}
	if c := buf[2]; c != ':' && (c < '0' || c > '9') {
		// A paste, the mouse, an arrow or a legacy key: not CSI u.
		return nil, 0, false
	}
	i := 2
	for i < len(buf) && kittyParam(buf[i]) {
		i++
	}
	if i == len(buf) {
		if bytes.HasPrefix(pasteStart, buf) {
			// The head is a paste marker still arriving. The paste route waits
			// on it with the paste window, which is longer than this one.
			return nil, 0, false
		}
		return nil, 0, true
	}
	if buf[i] != 'u' {
		// A complete sequence with another final byte is a legacy key, and a
		// paste marker's tail ends in '~'.
		return nil, 0, false
	}
	return kittyLegacy(buf[2:i]), i + 1, true
}

// kittyParam reports whether c is part of the parameter bytes of a kitty
// sequence: the key code, its alternate codes and the modifiers.
func kittyParam(c byte) bool {
	return c >= '0' && c <= '9' || c == ';' || c == ':'
}

// kittyAt is where the first kitty sequence starts in buf, or -1. A sequence
// still arriving at the end counts, so the bytes before it go to a pane now and
// the head waits for the rest. Scanning stops at a paste marker: a paste's
// content is text, never keys.
func kittyAt(buf []byte) int {
	for i := 0; i+2 < len(buf); i++ {
		if buf[i] != 0x1b || buf[i+1] != '[' {
			continue
		}
		if bytes.HasPrefix(pasteStart, buf[i:]) || bytes.HasPrefix(buf[i:], pasteStart) {
			return -1
		}
		if _, _, started := takeKitty(buf[i:]); started {
			return i
		}
	}
	return -1
}

// holdKitty arms the deadline for a kitty sequence that is still arriving, and
// slides it on every read that grows the held prefix, the way holdPaste does.
func (t *tui) holdKitty(now time.Time) {
	if len(t.inbuf) == t.kittyHeld && !t.kittyDeadline.IsZero() {
		return
	}
	t.kittyHeld = len(t.inbuf)
	t.kittyDeadline = now.Add(pasteTimeout)
}

// expireKitty flushes a kitty sequence that never finished arriving. The bytes
// take the normal input path once, so a stalled sequence reaches a pane or an
// overlay as the plain bytes it always was.
func (t *tui) expireKitty(now time.Time) bool {
	if t.kittyDeadline.IsZero() || now.Before(t.kittyDeadline) {
		return false
	}
	t.kittyDeadline = time.Time{}
	t.kittyHeld = 0
	t.kittyOff = true
	t.processInput()
	t.kittyOff = false
	return true
}

// kittyLegacy maps the parameters of a CSI u sequence, without the final u, to
// the bytes the pane read before the protocol. A nil result means the sequence
// has no legacy form and goes through whole.
func kittyLegacy(params []byte) []byte {
	code, shifted := kittyCode(params)
	if code < 0 {
		return nil
	}
	// Modifiers are one plus a bit mask: 1 shift, 2 alt, 4 ctrl, 8 super.
	m := kittyMods(params) - 1
	if m < 0 {
		m = 0
	}
	shift := m&1 != 0
	altDown := m&2 != 0
	ctrl := m&4 != 0
	if m&8 != 0 {
		// No legacy encoding carries super. A pane that understands the
		// protocol reads it, and nothing else can name it.
		return nil
	}
	var key byte
	switch {
	case code == 27:
		key = 0x1b
	case code == 9:
		if shift && !altDown && !ctrl {
			return []byte("\x1b[Z")
		}
		key = '\t'
	case code == 13:
		if shift && !altDown && !ctrl {
			// Shift+enter has no legacy form. It is the reason for the push.
			return nil
		}
		key = '\r'
	case code == 127:
		key = 0x7f
	case code >= 32 && code <= 126:
		if ctrl {
			key = controlByte(byte(code))
		} else {
			key = byte(code)
			if shift {
				if shifted >= 32 && shifted <= 126 {
					// The terminal reports the shifted key with the base one.
					key = byte(shifted)
				} else if key >= 'a' && key <= 'z' {
					key -= 'a' - 'A'
				}
			}
		}
	default:
		// A key with no legacy encoding this table knows, such as a media
		// key or an IME commit.
		return nil
	}
	if altDown {
		return []byte{0x1b, key}
	}
	return []byte{key}
}

// kittyCode reads the key code and the shifted alternate at the head of the
// parameters. The first field is code[:shifted[:base]]; a missing or broken
// field is -1, which no translation claims.
func kittyCode(params []byte) (code, shifted int) {
	field := params
	if i := bytes.IndexByte(field, ';'); i >= 0 {
		field = field[:i]
	}
	parts := bytes.SplitN(field, []byte(":"), 3)
	code = kittyInt(parts[0])
	if len(parts) > 1 {
		shifted = kittyInt(parts[1])
	}
	return code, shifted
}

// kittyMods reads the modifier field: the second parameter, before any event
// type. A sequence with no modifier field carries the default of one.
func kittyMods(params []byte) int {
	parts := bytes.SplitN(params, []byte(";"), 3)
	if len(parts) < 2 {
		return 1
	}
	field := parts[1]
	if i := bytes.IndexByte(field, ':'); i >= 0 {
		field = field[:i]
	}
	if n := kittyInt(field); n > 0 {
		return n
	}
	return 1
}

// kittyInt parses one decimal parameter, or -1 when it is empty or broken.
func kittyInt(b []byte) int {
	if len(b) == 0 {
		return -1
	}
	n, err := strconv.Atoi(string(b))
	if err != nil {
		return -1
	}
	return n
}

// controlByte is the byte ctrl plus key produces. A letter folds to 1..26, and
// the punctuation ctrl pairs fold through the same mask. Any other code is
// itself, so a broken sequence never invents a byte.
func controlByte(c byte) byte {
	switch {
	case c >= 'a' && c <= 'z':
		return c - 'a' + 1
	case c >= 'A' && c <= 'Z':
		return c - 'A' + 1
	case c == ' ':
		return 0
	case c >= '@' && c <= '_':
		return c & 0x1f
	}
	return c
}
