package tui

// The key decoder the three views bind against. It reads a byte stream, not a
// terminal: the loop hands it what stdin returned and it names the keys.
//
// The names are the ones the views already switch on, which came from the
// program this loop replaced: "j", " ", "enter", "tab", "backspace", "esc",
// "up", "home", "pgup", "ctrl+c". Keeping that vocabulary is what made the move
// onto the runtime a port and not a rewrite.
//
// Every sequence below is quoted from dm's own client, not invented:
// internal/keymap/config_model.go's KeySequences (arrows, shift-tab, pgup,
// pgdn, ctrl+a..ctrl+z, enter, backspace, esc, space) and
// internal/client/client_form.go's formEscapeSeqs (home, end, delete).
// internal/client/client_input.go's escapeRun decides how many bytes one
// sequence takes.
//
// The kitty keyboard protocol's CSI u form is read too: shift+enter has no byte
// of its own, and a terminal that speaks the protocol spells ctrl+j 106;5u even
// though LF already names it. Nothing here asks the terminal for that protocol:
// inside dm the client owns the real terminal, so a push from a pane reaches
// only dm's emulator.

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Key is one decoded input event. Name is the key's name in the views'
// vocabulary; a printable key's name is the rune itself, so a prompt that
// collects text appends it. An empty name is a sequence nothing binds: the
// caller drops it. Mouse is set instead of Name when the sequence was a mouse
// report: a wheel notch, a button press or a release. A mouse is not a key, so
// the loop hands it to a MouseView alone. Name is "paste" and Text carries the
// block when the sequence was a bracketed paste; the framing markers never
// reach Text, an empty paste is still one key, and the body is never re-parsed
// for escape sequences.
type Key struct {
	Name  string
	Text  string
	Mouse *Mouse
}

// Decode reads one key from the head of buf. It returns the key and the bytes
// it used, and false when buf holds only part of a sequence: the caller keeps
// the bytes and tries again after the next read. A lone esc is the esc key, at
// once, because esc is the dismiss key and waiting on it would stall the view.
func Decode(buf []byte) (Key, int, bool) {
	if len(buf) == 0 {
		return Key{}, 0, false
	}
	b := buf[0]
	if b == 0x1b {
		return decodeEscape(buf)
	}
	switch {
	case b == 0x0d:
		// KeySequences maps enter to CR and LF, but only CR is enter here: it
		// is what the client sends for the return key. An LF alias would hide
		// ctrl+j, which is the byte below and which ctrlName names.
		return Key{Name: "enter"}, 1, true
	case b == 0x09:
		return Key{Name: "tab"}, 1, true
	case b == 0x7f || b == 0x08:
		// KeySequences maps backspace to DEL and BS. Bubbletea calls BS ctrl+h,
		// but no view binds ctrl+h and every one binds backspace.
		return Key{Name: "backspace"}, 1, true
	case b == 0x20:
		// Bubbletea's name for space, which is the prefix key in the plan view.
		// The keymap config spells the same key "space".
		return Key{Name: " "}, 1, true
	case b < 0x20:
		return Key{Name: ctrlName(b)}, 1, true
	case b < 0x7f:
		return Key{Name: string(rune(b))}, 1, true
	}
	return decodeRune(buf)
}

// DecodeAll decodes every complete key in buf and returns them with the bytes
// of an unfinished sequence, which the caller keeps for the next read.
func DecodeAll(buf []byte) ([]Key, []byte) {
	var keys []Key
	for len(buf) > 0 {
		k, n, ok := Decode(buf)
		if !ok {
			break
		}
		keys = append(keys, k)
		buf = buf[n:]
	}
	return keys, buf
}

// decodeEscape names the key an escape sequence spells. An esc that starts a
// CSI ([) or SS3 (O) sequence waits for the sequence's final byte; any other
// byte after an esc is Alt+key, which escapeRun treats as one key.
func decodeEscape(buf []byte) (Key, int, bool) {
	if len(buf) == 1 {
		return Key{Name: "esc"}, 1, true
	}
	// A bracketed paste has its own grammar: the text between the markers is
	// the key's body and nothing inside it is a sequence to decode. It is
	// measured before the mouse report and seqLen, because a paste body can
	// hold anything, including a byte seqLen would take for a final byte.
	if pn, isPaste := pasteLen(buf); isPaste {
		if pn == 0 {
			// The end marker is still arriving. The caller keeps every byte and
			// tries again after the next read.
			return Key{}, 0, false
		}
		return pasteKey(buf[:pn]), pn, true
	}
	// An SGR mouse report has its own grammar, ESC [ < then fields then M or m.
	// It is measured before seqLen's, because a report with a field that is not
	// a number holds a letter that would otherwise end the CSI sequence there
	// and free its digits to be typed into a prompt.
	if rn, isReport := reportLen(buf); isReport {
		if rn == 0 {
			// The terminator is still arriving.
			return Key{}, 0, false
		}
		if m, ok := mouseReport(buf[:rn]); ok {
			return Key{Mouse: &m}, rn, true
		}
		return Key{}, rn, true
	}
	n, done := seqLen(buf)
	if !done {
		return Key{}, 0, false
	}
	if name, ok := escapeNames[string(buf[:n])]; ok {
		return Key{Name: name}, n, true
	}
	// The CSI u form names keys the table cannot. A sequence of that shape the
	// vocabulary cannot name falls through and is consumed whole.
	if name, ok := decodeCSIu(buf[:n]); ok {
		return Key{Name: name}, n, true
	}
	// A modified arrow: ESC [ 1 ; mods A. decodeCSIu reads the u form, and the
	// arrows use a final byte of their own, so they are read here.
	if name, ok := decodeCSIMods(buf[:n]); ok {
		return Key{Name: name}, n, true
	}
	if buf[1] == 0x1b {
		// A terminal with no escape-sequence encoding for alt sends the escape
		// of the key after alt's own escape: ESC ESC [ A is alt+up, not esc
		// followed by up. seqLen cannot see this, because it reads one sequence
		// from the head, so the whole run is measured here and the name is
		// decoded from the run's tail.
		//
		// The consumed count is the run's, never one byte: a key that names
		// bytes it did not consume splits into two events, and the second one
		// is a plain arrow the view then acts on. That split is what made the
		// view's alt+up restore its field and then lose it again to recallUp.
		return decodeAltEsc(buf)
	}
	if buf[1] != '[' && buf[1] != 'O' {
		// Alt+key. The rest of a multi-byte key belongs to the same event, the
		// way escapeRun keeps it, so a stray byte never reaches a prompt.
		k, _, ok := Decode(buf[1:])
		if !ok {
			return Key{}, 0, false
		}
		return Key{Name: "alt+" + k.Name}, n, true
	}
	// A sequence no view binds, such as a function key. It is consumed whole so
	// its tail is not read as text.
	return Key{}, n, true
}

// decodeAltEsc reads the escape a terminal sends for alt when it has no
// encoding of its own: ESC ESC, then the sequence of the key alt was held for.
// ESC ESC [ A is alt+up, ESC ESC x is alt+alt+x, and a bare ESC ESC is alt+esc.
//
// The count it returns is the whole run, so DecodeAll moves past every byte the
// name used. That is the invariant the old path broke: it named alt+up from one
// byte and left ESC [ A for the next call, which decoded a plain up.
func decodeAltEsc(buf []byte) (Key, int, bool) {
	inner, n, ok := Decode(buf[1:])
	if !ok {
		// The inner sequence is still arriving. The caller keeps every byte and
		// tries again after the next read.
		return Key{}, 0, false
	}
	// A bare ESC ESC is a complete alt+esc, but it is also the head of every
	// escape-doubled arrow: a read that splits ESC ESC [ A across two chunks
	// would name alt+esc and leave "[A" to arrive as text. So a run that is
	// exactly two escapes waits for one byte more.
	//
	// That wait is the one every unfinished sequence already takes: the loop
	// keeps a partial ESC [ the same way, and the next byte resolves either.
	// No view binds alt+esc, so a bare pair nobody finished costs a head that
	// the next key completes.
	if n == 1 && len(buf) == 2 {
		return Key{}, 0, false
	}
	return Key{Name: "alt+" + inner.Name}, n + 1, true
}

// escapeNames is the escape sequence table. The sources are named at the top of
// the file; the SS3 forms are the same keys from a terminal in application
// cursor mode, which escapeRun already accepts.
var escapeNames = map[string]string{
	"\x1b[A":  "up",
	"\x1b[B":  "down",
	"\x1b[C":  "right",
	"\x1b[D":  "left",
	"\x1bOA":  "up",
	"\x1bOB":  "down",
	"\x1bOC":  "right",
	"\x1bOD":  "left",
	"\x1b[Z":  "shift+tab",
	"\x1b[5~": "pgup",
	"\x1b[6~": "pgdown",
	"\x1b[H":  "home",
	"\x1b[1~": "home",
	"\x1b[F":  "end",
	"\x1b[4~": "end",
	"\x1b[3~": "delete",
}

// decodeCSIu names a key from the kitty keyboard protocol's CSI u form,
// ESC [ code ; mods u, where mods is one plus a bit mask: 1 shift, 2 alt,
// 4 ctrl. The name composes with the table, so code 13 is enter, 13;2u is
// shift+enter, 13;5u is ctrl+enter, and 106;5u is ctrl+j. A bare code names the
// key it is, so 13u is enter.
//
// Only shift and ctrl name a key, because they are what the views bind. A mask
// with any other bit, a code the vocabulary cannot name, and a body that is not
// this grammar all come back false: the caller consumes them whole.
func decodeCSIu(seq []byte) (string, bool) {
	if len(seq) < 4 || seq[1] != '[' || seq[len(seq)-1] != 'u' {
		return "", false
	}
	codePart, modsPart, hasMods := strings.Cut(string(seq[2:len(seq)-1]), ";")
	code, err := strconv.Atoi(codePart)
	if err != nil {
		return "", false
	}
	mods := 1
	if hasMods {
		if mods, err = strconv.Atoi(modsPart); err != nil || mods < 1 {
			return "", false
		}
	}
	name, ok := csiUKeyName(code)
	if !ok {
		return "", false
	}
	return modName(name, mods-1)
}

// decodeCSIMods names a key from the CSI modifier form, ESC [ code ; mods final,
// where mods is one plus a bit mask: 1 shift, 2 alt, 4 ctrl. The final byte picks
// the key and the mask composes the name. 3 is alt, so ESC [ 1 ; 3 A is alt+up.
//
// The code is 1 for the keys with no parameter of their own, which is how a
// terminal spells a modified arrow, home or end: ESC [ 1 ; 5 F is ctrl+end. The
// codes 2 to 8 are the same modifier form for insert, delete, home, end, page up
// and page down, which is what xterm sends and what a terminal in application
// mode sends for them.
//
// This is the same grammar decodeCSIu reads: it shares modName, so a mask cannot
// mean one thing in one form and something else in the other.
func decodeCSIMods(seq []byte) (string, bool) {
	if len(seq) < 5 || seq[1] != '[' {
		return "", false
	}
	final := seq[len(seq)-1]
	keys := map[byte]map[string]string{
		'A': {"1": "up"},
		'B': {"1": "down"},
		'C': {"1": "right"},
		'D': {"1": "left"},
		'H': {"1": "home", "7": "home"},
		'F': {"1": "end", "8": "end"},
		'~': {"2": "insert", "3": "delete", "5": "pgup", "6": "pgdown"},
	}
	body := string(seq[2 : len(seq)-1])
	codePart, modsPart, hasMods := strings.Cut(body, ";")
	if !hasMods {
		return "", false
	}
	byCode, ok := keys[final]
	if !ok {
		return "", false
	}
	base, ok := byCode[codePart]
	if !ok {
		return "", false
	}
	mods, err := strconv.Atoi(modsPart)
	if err != nil || mods < 1 {
		return "", false
	}
	name, ok := modName(base, mods-1)
	if !ok {
		return "", false
	}
	return name, true
}

// modName composes a key's name from a modifier mask, which is one bit per
// modifier: 1 shift, 2 alt, 4 ctrl. It is the one place the mask becomes a name,
// so the CSI u form and the CSI modifier form cannot disagree. Any other bit is
// a modifier no view binds, and the caller consumes the sequence whole.
func modName(base string, mask int) (string, bool) {
	var prefix string
	switch {
	case mask == 0:
		return base, true
	case mask&^(1|2|4) != 0:
		return "", false
	case mask == 1:
		prefix = "shift+"
	case mask == 2:
		prefix = "alt+"
	case mask == 4:
		prefix = "ctrl+"
	case mask == 1|2:
		prefix = "shift+alt+"
	case mask == 1|4:
		prefix = "ctrl+shift+"
	case mask == 2|4:
		prefix = "alt+ctrl+"
	default:
		prefix = "ctrl+shift+alt+"
	}
	return prefix + base, true
}

// csiUKeyName names one kitty key code in the table's vocabulary. An ASCII code
// goes through Decode, so a bare code names the key it is. A code above ASCII
// is the key's own rune.
func csiUKeyName(code int) (string, bool) {
	if code >= 0x80 {
		r := rune(code)
		if !utf8.ValidRune(r) || privateUse(r) {
			return "", false
		}
		return string(r), true
	}
	k, n, ok := Decode([]byte{byte(code)})
	if !ok || n != 1 || k.Name == "" {
		return "", false
	}
	return k.Name, true
}

// privateUse reports whether r is one of the private use areas. The kitty
// protocol names its functional keys there, so such a code is not text and has
// no name here.
func privateUse(r rune) bool {
	return (r >= 0xe000 && r <= 0xf8ff) ||
		(r >= 0xf0000 && r <= 0xffffd) ||
		(r >= 0x100000 && r <= 0x10fffd)
}

// seqLen reports how many leading bytes belong to the escape sequence at the
// head of buf, and whether the sequence is finished. It is escapeRun from
// internal/client/client_input.go: an esc, then '[' or 'O', then bytes until a
// final byte in 0x40..0x7e. A lone esc is one byte and finished; an esc and any
// other byte is one Alt+key pair.
func seqLen(buf []byte) (n int, done bool) {
	if len(buf) == 0 || buf[0] != 0x1b {
		return 0, false
	}
	i := 1
	if i < len(buf) && (buf[i] == '[' || buf[i] == 'O') {
		i++
		for i < len(buf) {
			c := buf[i]
			i++
			if c >= 0x40 && c <= 0x7e {
				return i, true
			}
		}
		return i, false
	}
	if i < len(buf) && buf[i] != 0x1b {
		i++
		for i < len(buf) && buf[i]&0xc0 == 0x80 {
			i++
		}
	}
	return i, true
}

// ctrlName names a control byte the way the old program did: 0x01 to 0x1a are
// ctrl+a to ctrl+z, and the five bytes above them have their own names.
func ctrlName(b byte) string {
	switch {
	case b == 0:
		return "ctrl+@"
	case b < 0x1b:
		return "ctrl+" + string(rune('a'+b-1))
	}
	return map[byte]string{
		0x1c: "ctrl+\\",
		0x1d: "ctrl+]",
		0x1e: "ctrl+^",
		0x1f: "ctrl+_",
	}[b]
}

// decodeRune reads one multi-byte rune. A lead byte with too few bytes yet is
// still arriving; any other stray byte is dropped one byte wide, the way
// textRune in internal/client/client_input.go drops one.
func decodeRune(buf []byte) (Key, int, bool) {
	lead := 0
	switch {
	case buf[0] >= 0xc2 && buf[0] <= 0xdf:
		lead = 2
	case buf[0] >= 0xe0 && buf[0] <= 0xef:
		lead = 3
	case buf[0] >= 0xf0 && buf[0] <= 0xf4:
		lead = 4
	default:
		return Key{}, 1, true
	}
	if len(buf) < lead {
		return Key{}, 0, false
	}
	r, size := utf8.DecodeRune(buf)
	if r == utf8.RuneError {
		return Key{}, size, true
	}
	return Key{Name: string(r)}, size, true
}
