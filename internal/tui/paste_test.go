package tui

// The paste path's tests: the framed decoder, the split read a large paste
// arrives in, and the loop asking the terminal for bracketed paste only for a
// view that implements PasteView.

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// TestPasteDecodesAsOneKey is the frame table: a paste is one key, its body is
// Text, and the markers never reach Text.
func TestPasteDecodesAsOneKey(t *testing.T) {
	cases := []struct {
		name string
		in   string
		body string
	}{
		{"one line", pasteStart + "hello" + pasteEnd, "hello"},
		{"two lines", pasteStart + "one\ntwo\n" + pasteEnd, "one\ntwo\n"},
		// A body holding an arrow or a bare escape is text, not a sequence.
		{"escape inside the body", pasteStart + "a\x1b[Ab\x1b" + pasteEnd, "a\x1b[Ab\x1b"},
		{"empty paste", pasteStart + pasteEnd, ""},
	}
	for _, c := range cases {
		k, n, ok := Decode([]byte(c.in))
		if !ok || n != len(c.in) {
			t.Errorf("%s: Decode = %d, %v; want the whole frame", c.name, n, ok)
			continue
		}
		if k.Name != "paste" {
			t.Errorf("%s: name = %q, want paste", c.name, k.Name)
		}
		if k.Text != c.body {
			t.Errorf("%s: Text = %q, want %q", c.name, k.Text, c.body)
		}
		if strings.Contains(k.Text, pasteStart) || strings.Contains(k.Text, pasteEnd) {
			t.Errorf("%s: the markers reached Text: %q", c.name, k.Text)
		}
		if k.Mouse != nil {
			t.Errorf("%s: a paste emitted a mouse event", c.name)
		}
	}
	// A key beside the paste keeps its place, and DecodeAll moves past every
	// byte of the frame.
	keys, rest := DecodeAll([]byte("j" + pasteStart + "hi" + pasteEnd + "k"))
	if len(rest) != 0 {
		t.Fatalf("DecodeAll left %q", rest)
	}
	if got := names(keys); got != "j paste k" {
		t.Fatalf("DecodeAll = %s, want j, paste, k", got)
	}
	if keys[1].Text != "hi" {
		t.Fatalf("paste Text = %q, want hi", keys[1].Text)
	}
}

// TestPasteSplitAcrossReadsDecodesOnce proves a frame split over three reads
// waits for its end marker and then decodes one key: no byte of the frame is
// dropped, and no partial block is named a key.
func TestPasteSplitAcrossReadsDecodesOnce(t *testing.T) {
	chunks := []string{pasteStart + "he", "llo, wo", "rld" + pasteEnd}
	var pending []byte
	var keys []Key
	for i, c := range chunks {
		pending = append(pending, []byte(c)...)
		var got []Key
		got, pending = DecodeAll(pending)
		if i < len(chunks)-1 {
			if len(got) != 0 {
				t.Fatalf("chunk %d decoded %s before the end marker", i, names(got))
			}
			continue
		}
		keys = got
	}
	if len(pending) != 0 {
		t.Fatalf("the completed read left %q", pending)
	}
	if len(keys) != 1 || keys[0].Name != "paste" {
		t.Fatalf("keys = %s, want one paste", names(keys))
	}
	if keys[0].Text != "hello, world" {
		t.Fatalf("Text = %q, want hello, world", keys[0].Text)
	}
	// A head that is only part of the start marker also waits.
	if _, n, ok := Decode([]byte(pasteStart[:4])); ok || n != 0 {
		t.Fatalf("a partial start marker decoded as %d bytes, %v", n, ok)
	}
	// A head that is not the start marker is read the ordinary way.
	if k, n, ok := Decode([]byte("\x1b[Z")); !ok || n != 3 || k.Name != "shift+tab" {
		t.Fatalf("Decode(shift+tab) = %q, %d, %v", k.Name, n, ok)
	}
}

// TestPasteHasNoBodyCap proves a block of a megabyte decodes as one key: a
// paste is the operator's own text, so the body size is not bounded.
func TestPasteHasNoBodyCap(t *testing.T) {
	body := strings.Repeat("x", 1<<20)
	keys, rest := DecodeAll([]byte(pasteStart + body + pasteEnd))
	if len(rest) != 0 {
		t.Fatalf("DecodeAll left %d bytes", len(rest))
	}
	if len(keys) != 1 || keys[0].Name != "paste" {
		t.Fatalf("keys = %s, want one paste", names(keys))
	}
	if len(keys[0].Text) != 1<<20 {
		t.Fatalf("len(Text) = %d, want %d", len(keys[0].Text), 1<<20)
	}
}

// pasteView is a view that asks for bracketed paste, so the loop writes the
// mode bytes for it and hands it every block as one key.
type pasteView struct {
	stubView
	pastes []string
}

func (v *pasteView) PasteMode() {}

func (v *pasteView) Key(k Key) []Cmd {
	if k.Name == "paste" {
		v.pastes = append(v.pastes, k.Text)
	}
	return v.stubView.Key(k)
}

// TestLoopEnablesPasteOnlyForAViewThatAsks: a view without PasteView sees no
// ?2004 bytes at all, which the mouse and exec tests also depend on.
func TestLoopEnablesPasteOnlyForAViewThatAsks(t *testing.T) {
	ptmx, tty := openPTY(t)
	v := &stubView{cols: 80, rows: 24}
	v.onKey = func(v *stubView) []Cmd { return []Cmd{{Quit: true}} }

	out := &sink{}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	if _, err := ptmx.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}
	for _, unwanted := range []string{enterPaste, leavePaste} {
		if strings.Contains(out.String(), unwanted) {
			t.Fatalf("a view without PasteView saw %q:\n%q", unwanted, out.String())
		}
	}
}

// TestLoopDeliversAPasteToAPasteView drives the pty with a bracketed paste and
// pins the transitions: the mode is on before the first frame and off before
// the screen goes back.
func TestLoopDeliversAPasteToAPasteView(t *testing.T) {
	ptmx, tty := openPTY(t)
	v := &pasteView{stubView: stubView{cols: 80, rows: 24}}
	v.onKey = func(v *stubView) []Cmd { return []Cmd{{Quit: true}} }

	out := &sink{}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	got := out.String()
	frame := strings.Index(got, "frame 80x24")
	if on := strings.Index(got, enterPaste); on < 0 || on > frame {
		t.Fatalf("bracketed paste was not asked for before the first frame:\n%q", got)
	}
	if _, err := ptmx.Write([]byte(pasteStart + "hello" + pasteEnd)); err != nil {
		t.Fatal(err)
	}
	if _, err := ptmx.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("the loop left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}
	if len(v.pastes) != 1 || v.pastes[0] != "hello" {
		t.Fatalf("the view got pastes %q, want one block, hello", v.pastes)
	}
	got = out.String()
	off := strings.LastIndex(got, leavePaste)
	if off < 0 {
		t.Fatalf("the paste mode was never stopped:\n%q", got)
	}
	if back := strings.Index(got[off:], leaveScreen); back < 0 {
		t.Fatalf("the screen went back before the paste mode stopped:\n%q", got)
	}
}

// TestLoopGivesAProgramAPlainPasteMode: the framing is stopped before a program
// takes the terminal and asked for again after the program gives it back.
func TestLoopGivesAProgramAPlainPasteMode(t *testing.T) {
	ptmx, tty := openPTY(t)
	v := &pasteView{stubView: stubView{cols: 80, rows: 24}}
	v.onKey = func(v *stubView) []Cmd {
		if v.keys == 1 {
			return []Cmd{{Exec: &Exec{Args: []string{"true"}, Done: "done"}}}
		}
		return []Cmd{{Quit: true}}
	}

	out := &sink{}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	if _, err := ptmx.Write([]byte("j")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for strings.Count(out.String(), enterPaste) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := ptmx.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}

	got := out.String()
	programAt := strings.Index(got, leaveScreen)
	if programAt < 0 {
		t.Fatalf("the program never took the screen:\n%q", got)
	}
	if off := strings.Index(got[:programAt], leavePaste); off < 0 {
		t.Fatalf("the program took the screen with paste framing on:\n%q", got)
	}
	if n := strings.Count(got, enterPaste); n != 2 {
		t.Fatalf("bracketed paste was asked for %d times, want before the frame and after the program:\n%q", n, got)
	}
	if n := strings.Count(got, leavePaste); n != 2 {
		t.Fatalf("bracketed paste was stopped %d times, want for the program and on the way out:\n%q", n, got)
	}
}
