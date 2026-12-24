package tui

// The alt+arrow decoder fixes. Two defects lived here, both proven by probing
// Decode: an ESC ESC run named alt+up from one byte, so DecodeAll read the tail
// as a second plain up, and the CSI modifier form of a modified arrow named
// nothing at all. The first is what made sinview's alt+up restore its field and
// then lose it to recallUp; the second meant alt+up never arrived from the
// terminal that sends it that way.

import "testing"

// TestAltArrowEncodings pins both encodings a terminal sends for alt+arrow. The
// whole sequence is one key, and the byte count is the whole sequence: a key
// that names bytes it did not consume splits into two events, and the second is
// a plain arrow with a meaning of its own.
func TestAltArrowEncodings(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		want  string
		bytes int
	}{
		// The escape-doubling encoding: ESC ESC, then the arrow's own sequence.
		{"alt+up by escape", "\x1b\x1b[A", "alt+up", 4},
		{"alt+down by escape", "\x1b\x1b[B", "alt+down", 4},
		{"alt+right by escape", "\x1b\x1b[C", "alt+right", 4},
		{"alt+left by escape", "\x1b\x1b[D", "alt+left", 4},

		// The CSI modifier encoding: ESC [ 1 ; mods A, mods one plus a mask.
		{"alt+up by modifier", "\x1b[1;3A", "alt+up", 6},
		{"alt+down by modifier", "\x1b[1;3B", "alt+down", 6},
		{"alt+right by modifier", "\x1b[1;3C", "alt+right", 6},
		{"alt+left by modifier", "\x1b[1;3D", "alt+left", 6},

		// The same form carries the other modifiers the views bind.
		{"shift+up", "\x1b[1;2A", "shift+up", 6},
		{"ctrl+up", "\x1b[1;5A", "ctrl+up", 6},
		{"shift+alt+up", "\x1b[1;4A", "shift+alt+up", 6},
		{"ctrl+shift+up", "\x1b[1;6A", "ctrl+shift+up", 6},
		{"alt+ctrl+up", "\x1b[1;7A", "alt+ctrl+up", 6},
		{"all three", "\x1b[1;8A", "ctrl+shift+alt+up", 6},

		// The escape-doubled form of a plain key still nests, which is what a
		// terminal without an alt encoding sends for alt+enter.
		{"alt+enter by escape", "\x1b\r", "alt+enter", 2},

		// The same modifier form names the other keys a terminal spells this way:
		// a modified home, end, delete or page key. Without these the sequence
		// is consumed whole and the key does nothing.
		{"ctrl+end", "\x1b[1;5F", "ctrl+end", 6},
		{"ctrl+home", "\x1b[1;5H", "ctrl+home", 6},
		{"ctrl+pgup", "\x1b[5;5~", "ctrl+pgup", 6},
		{"ctrl+delete", "\x1b[3;5~", "ctrl+delete", 6},
	}
	for _, c := range cases {
		k, n, ok := Decode([]byte(c.in))
		if k.Name != c.want || n != c.bytes || !ok {
			t.Errorf("%s: Decode(%q) = %q, %d, %v; want %q, %d, true",
				c.name, c.in, k.Name, n, ok, c.want, c.bytes)
		}
	}
}

// TestAltArrowIsOneEvent proves the split is gone. DecodeAll over both
// encodings returns exactly one key, and it is named alt+up: no trailing up
// follows it. That second event is what ran recallUp in the view and clobbered
// the field the restore had just made.
func TestAltArrowIsOneEvent(t *testing.T) {
	for _, in := range []string{"\x1b\x1b[A", "\x1b[1;3A"} {
		keys, rest := DecodeAll([]byte(in))
		if len(keys) != 1 {
			t.Errorf("DecodeAll(%q) = %d keys (%s), want exactly one",
				in, len(keys), names(keys))
			continue
		}
		if keys[0].Name != "alt+up" {
			t.Errorf("DecodeAll(%q) named %q, want alt+up", in, keys[0].Name)
		}
		if len(rest) != 0 {
			t.Errorf("DecodeAll(%q) left %q unread", in, rest)
		}
	}
}

// TestAltArrowCountMatchesBytes proves the invariant the old path broke: a key's
// byte count is the whole run it was named from. Every alt+arrow here stands
// alone in its buffer, so a count that is short leaves the tail for a second
// key, and DecodeAll is what shows it.
func TestAltArrowCountMatchesBytes(t *testing.T) {
	for _, in := range []string{
		"\x1b\x1b[A", "\x1b\x1b[B", "\x1b\x1b[C", "\x1b\x1b[D",
		"\x1b[1;2A", "\x1b[1;3A", "\x1b[1;4A", "\x1b[1;5A", "\x1b[1;6A", "\x1b[1;7A", "\x1b[1;8A",
		"\x1b[1;5H", "\x1b[1;5F", "\x1b[5;5~", "\x1b[3;5~",
	} {
		_, n, ok := Decode([]byte(in))
		if !ok {
			t.Errorf("Decode(%q) waited, want one key", in)
			continue
		}
		if n != len(in) {
			t.Errorf("Decode(%q) consumed %d of %d bytes", in, n, len(in))
		}
	}
}

// TestDecoderKeepsTheKeysOtherViewsBind proves the change is contained: every
// sequence that worked before still decodes to the name and the count it did.
// The plan, dev and fleet views decode through this function, and sinview
// receives the same names.
func TestDecoderKeepsTheKeysOtherViewsBind(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		want  string
		bytes int
		ok    bool
	}{
		// A lone escape is still esc, and esc alone is what the dismiss key
		// needs: waiting on it would stall every view.
		{"lone esc", "\x1b", "esc", 1, true},
		// Alt and a plain byte is still alt+key, and still two bytes.
		{"alt+x", "\x1bx", "alt+x", 2, true},
		// The bare sequences keep their names.
		{"up", "\x1b[A", "up", 3, true},
		{"down", "\x1b[B", "down", 3, true},
		{"left", "\x1b[D", "left", 3, true},
		{"right", "\x1b[C", "right", 3, true},
		{"shift-tab", "\x1b[Z", "shift+tab", 3, true},
		{"page up", "\x1b[5~", "pgup", 4, true},
		{"page down", "\x1b[6~", "pgdown", 4, true},
		{"home", "\x1b[H", "home", 3, true},
		// A plain arrow with no modifier field is not the modifier form, so it
		// keeps the name the table gives it.
		{"bracket arrow", "\x1b[1A", "", 4, true},
		// A sequence no view binds is still consumed whole and named nothing.
		{"f5", "\x1b[15~", "", 5, true},
		{"unknown code", "\x1b[57441u", "", 8, true},
		// A sequence still arriving still waits, and consumes nothing.
		{"partial csi", "\x1b[", "", 0, false},
		{"partial modifier arrow", "\x1b[1;3", "", 0, false},
		// Two escapes alone could be alt+esc or the head of an alt+arrow, so
		// they wait for one byte more instead of splitting a read.
		{"two escapes", "\x1b\x1b", "", 0, false},
	}
	for _, c := range cases {
		k, n, ok := Decode([]byte(c.in))
		if k.Name != c.want || n != c.bytes || ok != c.ok {
			t.Errorf("%s: Decode(%q) = %q, %d, %v; want %q, %d, %v",
				c.name, c.in, k.Name, n, ok, c.want, c.bytes, c.ok)
		}
	}
}

// TestWheelIsStillAMouse proves a wheel register is still a mouse event and not
// a key: the alt-escape branch reads before the mouse filter would, so a report
// that starts with an escape must still reach it.
func TestWheelIsStillAMouse(t *testing.T) {
	k, n, ok := Decode([]byte("\x1b[<64;10;5M"))
	if !ok || n != 11 {
		t.Fatalf("Decode(wheel) = %d, %v; want the whole register", n, ok)
	}
	if k.Mouse == nil {
		t.Fatalf("Decode(wheel) named the key %q, want a mouse event", k.Name)
	}
	if k.Mouse.Wheel != 1 || k.Name != "" {
		t.Fatalf("wheel = %+v name %q, want one notch and no name", *k.Mouse, k.Name)
	}
}

// TestMixedStreamKeepsItsKeys proves a run of input still decodes key by key:
// the arrows, a plain byte and enter arrive as three events, which is what the
// loop's reader does with one read.
func TestMixedStreamKeepsItsKeys(t *testing.T) {
	keys, rest := DecodeAll([]byte("j\x1b[B\r"))
	if len(rest) != 0 {
		t.Fatalf("DecodeAll left %q unread", rest)
	}
	if got := names(keys); got != "j down enter" {
		t.Fatalf("DecodeAll(j ESC[B CR) = %s, want j, down, enter", got)
	}

	// An alt+arrow in the middle of a run is one event, so the keys around it
	// keep their places.
	keys, rest = DecodeAll([]byte("j\x1b[1;3A\r"))
	if len(rest) != 0 {
		t.Fatalf("DecodeAll left %q unread", rest)
	}
	if got := names(keys); got != "j alt+up enter" {
		t.Fatalf("DecodeAll(j alt+up CR) = %s, want j, alt+up, enter", got)
	}
}

// TestAltArrowAcrossASplitRead proves the decoder does not guess. A read can
// split ESC ESC [ A in two, and a decoder that named alt+esc from the first
// chunk would leave "[A" to arrive as text. The head waits instead, and the
// second chunk completes it as one alt+up.
func TestAltArrowAcrossASplitRead(t *testing.T) {
	var pending []byte
	pending = append(pending, []byte("\x1b\x1b")...)
	keys, pending := DecodeAll(pending)
	if len(keys) != 0 {
		t.Fatalf("the first chunk named %s, want a wait", names(keys))
	}
	if string(pending) != "\x1b\x1b" {
		t.Fatalf("the first chunk kept %q, want both escapes", pending)
	}

	pending = append(pending, []byte("[A")...)
	keys, pending = DecodeAll(pending)
	if got := names(keys); got != "alt+up" {
		t.Fatalf("the completed read named %s, want alt+up", got)
	}
	if len(pending) != 0 {
		t.Fatalf("the completed read left %q", pending)
	}
}

// TestTwoEscapesThenAKeyComplete proves the wait is bounded by the next byte: a
// run of two escapes and then a plain key is alt+alt+x, not an endless wait.
func TestTwoEscapesThenAKeyComplete(t *testing.T) {
	keys, rest := DecodeAll([]byte("\x1b\x1bx"))
	if len(rest) != 0 {
		t.Fatalf("DecodeAll left %q unread", rest)
	}
	if got := names(keys); got != "alt+alt+x" {
		t.Fatalf("DecodeAll(ESC ESC x) = %s, want alt+alt+x", got)
	}
}

// TestPasteDoesNotDisturbTheKeysAroundIt proves the paste case in the decoder
// is added beside the rest and not in front of them: a buffer that is not a
// paste start, and a buffer that is only part of one, take the ordinary path,
// and a key beside a framed block keeps its name and its place.
func TestPasteDoesNotDisturbTheKeysAroundIt(t *testing.T) {
	// A plain key and an escape sequence decode as they always did.
	if k, n, ok := Decode([]byte("\x1b[A")); !ok || n != 3 || k.Name != "up" {
		t.Fatalf("Decode(up) = %q, %d, %v", k.Name, n, ok)
	}
	// A paste decodes as one key whose body is Text and never the markers.
	k, n, ok := Decode([]byte(pasteStart + "body" + pasteEnd))
	if !ok || n != len(pasteStart)+len("body")+len(pasteEnd) {
		t.Fatalf("Decode(paste) = %d, %v; want the whole frame", n, ok)
	}
	if k.Name != "paste" || k.Text != "body" {
		t.Fatalf("Decode(paste) = %q %q, want paste body", k.Name, k.Text)
	}
	// A read that stops before the end marker waits and keeps every byte.
	head := []byte(pasteStart + "half")
	keys, pending := DecodeAll(head)
	if len(keys) != 0 {
		t.Fatalf("an unfinished paste decoded %s", names(keys))
	}
	if string(pending) != string(head) {
		t.Fatalf("an unfinished paste kept %q, want every byte", pending)
	}
}
