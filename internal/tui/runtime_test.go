package tui

// The runtime's tests: the key table, the frame's bytes, and a bring-up that
// fails. They are tests of the runtime alone: no view, no terminal, no clock.

import (
	"bytes"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"dm/internal/segment"
	"dm/internal/theme"

	"golang.org/x/term"
)

// TestKeyDecode is the key table. Every sequence is quoted from dm's own
// client: internal/keymap/config_model.go's KeySequences and
// internal/client/client_form.go's formEscapeSeqs. The expected names are the
// ones the three views bind.
func TestKeyDecode(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		want  string
		bytes int
		ok    bool
	}{
		// Printable runes: one key each, named by the rune.
		{"letter", "j", "j", 1, true},
		{"upper", "G", "G", 1, true},
		{"digit", "1", "1", 1, true},
		{"punct", "/", "/", 1, true},
		{"multi-byte", "é", "é", 2, true},
		{"multi-byte wide", "→", "→", 3, true},

		// KeySequences: enter is CR, backspace is DEL and BS. LF is not an
		// enter alias: the client sends CR for the return key, so LF is ctrl+j.
		{"space", " ", " ", 1, true},
		{"enter cr", "\r", "enter", 1, true},
		{"ctrl+j lf", "\n", "ctrl+j", 1, true},
		{"tab", "\t", "tab", 1, true},
		{"backspace del", "\x7f", "backspace", 1, true},
		{"backspace bs", "\x08", "backspace", 1, true},
		{"esc", "\x1b", "esc", 1, true},

		// KeySequences: the arrows, shift-tab, page up and page down.
		{"up", "\x1b[A", "up", 3, true},
		{"down", "\x1b[B", "down", 3, true},
		{"right", "\x1b[C", "right", 3, true},
		{"left", "\x1b[D", "left", 3, true},
		{"shift-tab", "\x1b[Z", "shift+tab", 3, true},
		{"page up", "\x1b[5~", "pgup", 4, true},
		{"page down", "\x1b[6~", "pgdown", 4, true},
		// The same four arrows from a terminal in application cursor mode, which
		// escapeRun accepts as an esc, an O and a final byte.
		{"up ss3", "\x1bOA", "up", 3, true},
		{"down ss3", "\x1bOB", "down", 3, true},

		// formEscapeSeqs: home, end and delete, in both of their encodings.
		{"home", "\x1b[H", "home", 3, true},
		{"home alt", "\x1b[1~", "home", 4, true},
		{"end", "\x1b[F", "end", 3, true},
		{"end alt", "\x1b[4~", "end", 4, true},
		{"delete", "\x1b[3~", "delete", 4, true},

		// The kitty keyboard protocol's CSI u form: code ; mods u, with mods
		// one plus a mask. Only shift and ctrl name a key.
		{"enter csi u", "\x1b[13u", "enter", 5, true},
		{"shift+enter csi u", "\x1b[13;2u", "shift+enter", 7, true},
		{"ctrl+enter csi u", "\x1b[13;5u", "ctrl+enter", 7, true},
		{"ctrl+j csi u", "\x1b[106;5u", "ctrl+j", 8, true},
		// A code this vocabulary has no name for is consumed whole.
		{"unknown code csi u", "\x1b[57441u", "", 8, true},
		// The kitty form and the CSI modifier form share one naming rule, so
		// alt names a key in both: 3u is alt, and 3A is the same mask on an
		// arrow. Before that rule was shared this case was unnamed, which is
		// the asymmetry the arrow fix removed.
		{"alt code csi u", "\x1b[106;3u", "alt+j", 8, true},

		// KeySequences: ctrl+a to ctrl+z are the control bytes 0x01 to 0x1a.
		{"ctrl+a", "\x01", "ctrl+a", 1, true},
		{"ctrl+b", "\x02", "ctrl+b", 1, true},
		{"ctrl+c", "\x03", "ctrl+c", 1, true},
		{"ctrl+d", "\x04", "ctrl+d", 1, true},
		{"ctrl+e", "\x05", "ctrl+e", 1, true},
		{"ctrl+f", "\x06", "ctrl+f", 1, true},
		{"ctrl+g", "\x07", "ctrl+g", 1, true},
		{"ctrl+p", "\x10", "ctrl+p", 1, true},
		{"ctrl+k", "\x0b", "ctrl+k", 1, true},
		{"ctrl+l", "\x0c", "ctrl+l", 1, true},
		{"ctrl+n", "\x0e", "ctrl+n", 1, true},
		{"ctrl+o", "\x0f", "ctrl+o", 1, true},
		{"ctrl+q", "\x11", "ctrl+q", 1, true},
		{"ctrl+r", "\x12", "ctrl+r", 1, true},
		{"ctrl+s", "\x13", "ctrl+s", 1, true},
		{"ctrl+t", "\x14", "ctrl+t", 1, true},
		{"ctrl+u", "\x15", "ctrl+u", 1, true},
		{"ctrl+v", "\x16", "ctrl+v", 1, true},
		{"ctrl+w", "\x17", "ctrl+w", 1, true},
		{"ctrl+x", "\x18", "ctrl+x", 1, true},
		{"ctrl+y", "\x19", "ctrl+y", 1, true},
		{"ctrl+z", "\x1a", "ctrl+z", 1, true},
		{"ctrl+backslash", "\x1c", "ctrl+\\", 1, true},
		{"ctrl+bracket", "\x1d", "ctrl+]", 1, true},
		{"ctrl+caret", "\x1e", "ctrl+^", 1, true},
		{"ctrl+underscore", "\x1f", "ctrl+_", 1, true},

		// Alt+key is one event, the way escapeRun reads it.
		{"alt+letter", "\x1bx", "alt+x", 2, true},

		// A sequence nothing binds is consumed whole, so its tail is not text.
		{"f5", "\x1b[15~", "", 5, true},

		// An unfinished sequence waits for the next read.
		{"partial csi", "\x1b[", "", 0, false},
		{"partial arrow", "\x1b[1", "", 0, false},
		{"partial rune", "\xc3", "", 0, false},
		{"nothing", "", "", 0, false},
	}
	for _, c := range cases {
		k, n, ok := Decode([]byte(c.in))
		if k.Name != c.want || n != c.bytes || ok != c.ok {
			t.Errorf("%s: Decode(%q) = %q, %d, %v; want %q, %d, %v",
				c.name, c.in, k.Name, n, ok, c.want, c.bytes, c.ok)
		}
	}
}

// TestKeyCtrlBytes walks every control byte, so ctrl+a to ctrl+z are covered
// byte for byte: 0x08, 0x09 and 0x0d are named backspace, tab and enter, because
// those are the keys they are on a keyboard and the views bind those names. 0x0a
// is ctrl+j, not a second enter: CR is the enter byte every terminal sends.
func TestKeyCtrlBytes(t *testing.T) {
	want := []string{
		"ctrl+@", "ctrl+a", "ctrl+b", "ctrl+c", "ctrl+d", "ctrl+e", "ctrl+f",
		"ctrl+g", "backspace", "tab", "ctrl+j", "ctrl+k", "ctrl+l", "enter",
		"ctrl+n", "ctrl+o", "ctrl+p", "ctrl+q", "ctrl+r", "ctrl+s", "ctrl+t",
		"ctrl+u", "ctrl+v", "ctrl+w", "ctrl+x", "ctrl+y", "ctrl+z",
		"esc", "ctrl+\\", "ctrl+]", "ctrl+^", "ctrl+_",
	}
	for b, name := range want {
		k, n, ok := Decode([]byte{byte(b)})
		if !ok || n != 1 || k.Name != name {
			t.Errorf("Decode(0x%02x) = %q, %d, %v; want %q, 1, true", b, k.Name, n, ok, name)
		}
	}
}

// TestKeyDecodeMalformedCSIu: a CSI u body the grammar cannot read is consumed
// whole and unnamed, so the key after it is still a key. A body still arriving
// waits instead, and the next read finishes it.
func TestKeyDecodeMalformedCSIu(t *testing.T) {
	keys, rest := DecodeAll([]byte("\x1b[13;uj"))
	if len(rest) != 0 {
		t.Fatalf("rest = %q, want none", rest)
	}
	if len(keys) != 2 || keys[0].Name != "" || keys[1].Name != "j" {
		t.Fatalf("keys = %q, want an unnamed sequence then j", names(keys))
	}

	k, n, ok := Decode([]byte("\x1b[13;2"))
	if ok || n != 0 {
		t.Fatalf("Decode(truncated csi u) = %q, %d, %v; want a wait", k.Name, n, ok)
	}
}

// TestKeyDecodeAll reads the stream the loop reads: many keys in one read, and
// the bytes of a sequence that arrived only in part.
func TestKeyDecodeAll(t *testing.T) {
	keys, rest := DecodeAll([]byte("jjk\x1b[A\x1b[5"))
	if got := names(keys); got != "j j k up" {
		t.Fatalf("keys = %q, want %q", got, "j j k up")
	}
	if string(rest) != "\x1b[5" {
		t.Fatalf("rest = %q, want the half sequence", rest)
	}

	// The rest of the sequence completes on the next read.
	keys, rest = DecodeAll(append(rest, '~'))
	if got := names(keys); got != "pgup" {
		t.Fatalf("keys = %q, want pgup", got)
	}
	if len(rest) != 0 {
		t.Fatalf("rest = %q, want none", rest)
	}
}

// names joins the keys of a read for a comparison in a failure message.
func names(keys []Key) string {
	var b bytes.Buffer
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(k.Name)
	}
	return b.String()
}

// TestFrameBytes is the frame's contract: a known screen at a known size paints
// known bytes, in one write. The second row is left empty and must be erased,
// the third row's gap before its first run is filled with plain spaces, and both
// painted rows are padded to the frame's last column so they end the row.
func TestFrameBytes(t *testing.T) {
	old := theme.CurrentDepth()
	theme.SetDepth(theme.TrueColor)
	defer theme.SetDepth(old)

	f := NewScreen(10, 3)
	f.Row(0, 0, []segment.Seg{{Text: "hi"}})
	f.Row(2, 2, []segment.Seg{{Text: "x", FG: theme.RGB{R: 0, G: 175, B: 255}}})

	// segment.Write always writes the foreground and the ground, because black
	// is a colour a theme may set: an uncoloured run paints as black on black.
	const plain = "\x1b[0;38;2;0;0;0;48;2;0;0;0m"
	want := "\x1b[1;1H" + plain + "hi        " +
		"\x1b[2;1H\x1b[2K" +
		"\x1b[3;1H" + plain + "  " +
		"\x1b[0;38;2;0;175;255;48;2;0;0;0mx       " +
		"\x1b[0m"
	if got := string(f.Bytes()); got != want {
		t.Fatalf("frame bytes:\n got %q\nwant %q", got, want)
	}

	var w counter
	if err := f.Paint(&w); err != nil {
		t.Fatal(err)
	}
	if w.n != len(want) || w.writes != 1 {
		t.Fatalf("Paint wrote %d bytes in %d writes, want %d in 1", w.n, w.writes, len(want))
	}
}

// TestPaintPadsEveryRow: a painted row ends at the frame's last column. A row
// that painted only its text would leave the tail of the row before it on a real
// terminal, so a full repaint overwrites the whole row.
func TestPaintPadsEveryRow(t *testing.T) {
	f := NewScreen(10, 2)
	f.Row(0, 0, []segment.Seg{{Text: "hi"}})
	f.Row(0, 1, []segment.Seg{{Text: "a much longer row"}})

	got := rowChunks(string(f.Bytes()))
	if len(got) != 2 {
		t.Fatalf("frame wrote %d rows, want 2", len(got))
	}
	for i, row := range got {
		if n := displayWidth(StripStyles(row)); n != 10 {
			t.Fatalf("row %d ends at %d cells, want 10: %q", i, n, StripStyles(row))
		}
	}
	// The long row is clipped to the frame, then padded to it: the pad is not a
	// hole the terminal can fill with what was there before.
	if text := StripStyles(got[1]); text != "a much lon" {
		t.Fatalf("clipped row = %q, want the first ten cells", text)
	}
}

// rowAddr is a row address, the frame's cursor move to the first column.
var rowAddr = regexp.MustCompile(`\x1b\[\d+;1H`)

// rowChunks splits painted frame bytes into the rows they address.
func rowChunks(frame string) []string {
	parts := rowAddr.Split(frame, -1)
	if len(parts) == 0 {
		return nil
	}
	return parts[1:]
}

// TestFrameKeepsItsBounds: a renderer that is wrong about its geometry cannot
// write past the frame's last column or its last row.
func TestFrameKeepsItsBounds(t *testing.T) {
	f := NewScreen(5, 2)
	f.Row(0, 0, []segment.Seg{{Text: "abcdefgh"}})
	f.Row(-3, 0, []segment.Seg{{Text: "no"}})
	f.Row(0, 5, []segment.Seg{{Text: "no"}})
	f.Row(9, 1, []segment.Seg{{Text: "no"}})

	got := string(f.Bytes())
	if !strings.Contains(got, "abcde") {
		t.Fatalf("first row = %q, want the first five cells", got)
	}
	for _, gone := range []string{"abcdef", "no"} {
		if strings.Contains(got, gone) {
			t.Fatalf("frame wrote %q: it is outside its bounds: %q", gone, got)
		}
	}
}

// counter is a write sink that counts bytes and calls.
type counter struct {
	n      int
	writes int
}

func (c *counter) Write(p []byte) (int, error) {
	c.n += len(p)
	c.writes++
	return len(p), nil
}

// TestTermFailedBringUpRestores: the size probe fails after stdin is already
// raw. The terminal must be restored before the error returns, or the operator
// is left with a shell that does not echo.
func TestTermFailedBringUpRestores(t *testing.T) {
	restored := 0
	defer swapTerm(t,
		func(int) (*term.State, error) { return &term.State{}, nil },
		func(int) (int, int, error) { return 0, 0, errors.New("not a terminal") },
		func(int, *term.State) error { restored++; return nil },
		func(chan<- os.Signal, ...os.Signal) {},
		func(chan<- os.Signal) {},
	)()

	if _, err := OpenTerminal(os.Stdin); err == nil {
		t.Fatal("OpenTerminal succeeded with a failing size probe")
	}
	if restored != 1 {
		t.Fatalf("restore called %d times, want 1", restored)
	}
}

// TestTermRawFailureLeavesTheTerminalAlone: a raw-mode call that fails changed
// nothing, so restoring a state that was never taken would corrupt the terminal.
func TestTermRawFailureLeavesTheTerminalAlone(t *testing.T) {
	restored := 0
	defer swapTerm(t,
		func(int) (*term.State, error) { return nil, errors.New("not a terminal") },
		func(int) (int, int, error) { return 80, 24, nil },
		func(int, *term.State) error { restored++; return nil },
		func(chan<- os.Signal, ...os.Signal) {},
		func(chan<- os.Signal) {},
	)()

	if _, err := OpenTerminal(os.Stdin); err == nil {
		t.Fatal("OpenTerminal succeeded with a failing raw-mode call")
	}
	if restored != 0 {
		t.Fatalf("restore called %d times, want 0", restored)
	}
}

// TestTermCloseRestoresOnce: the loop defers Close on every path out, and a
// signal path may reach it first. The second call must change nothing, and the
// window channel must be running.
func TestTermCloseRestoresOnce(t *testing.T) {
	restored, stopped := 0, 0
	defer swapTerm(t,
		func(int) (*term.State, error) { return &term.State{}, nil },
		func(int) (int, int, error) { return 100, 40, nil },
		func(int, *term.State) error { restored++; return nil },
		func(chan<- os.Signal, ...os.Signal) {},
		func(chan<- os.Signal) { stopped++ },
	)()

	term, err := OpenTerminal(os.Stdin)
	if err != nil {
		t.Fatal(err)
	}
	if cols, rows := term.Size(); cols != 100 || rows != 40 {
		t.Fatalf("size = %dx%d, want 100x40", cols, rows)
	}
	if term.Resized() == nil {
		t.Fatal("no window channel")
	}
	if err := term.Close(); err != nil {
		t.Fatal(err)
	}
	if err := term.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if restored != 1 {
		t.Fatalf("restore called %d times, want 1", restored)
	}
	if stopped != 1 {
		t.Fatalf("signal stop called %d times, want 1", stopped)
	}

	// A Terminal that never opened is closeable, so a caller may defer Close
	// before it knows the bring-up worked.
	var none *Terminal
	if err := none.Close(); err != nil {
		t.Fatalf("close of a nil terminal: %v", err)
	}
}

// swapTerm replaces the terminal seams for one test and returns the function
// that puts them back.
func swapTerm(t *testing.T,
	raw func(int) (*term.State, error),
	size func(int) (int, int, error),
	restore func(int, *term.State) error,
	notify func(chan<- os.Signal, ...os.Signal),
	stop func(chan<- os.Signal),
) func() {
	t.Helper()
	oldRaw, oldSize, oldRestore, oldNotify, oldStop := ttyMakeRaw, ttySize, ttyRestore, ttyNotify, ttyStop
	ttyMakeRaw, ttySize, ttyRestore, ttyNotify, ttyStop = raw, size, restore, notify, stop
	return func() {
		ttyMakeRaw, ttySize, ttyRestore, ttyNotify, ttyStop = oldRaw, oldSize, oldRestore, oldNotify, oldStop
	}
}
