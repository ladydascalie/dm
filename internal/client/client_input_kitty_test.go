package client

import (
	"strings"
	"testing"
	"time"

	"dm/internal/testutil"
	"dm/internal/vt"
)

// TestKittyTranslationTable proves every key that has a legacy encoding
// reaches a pane as the exact bytes it had before the protocol push, and the
// two kinds of sequence with no legacy form go through whole.
func TestKittyTranslationTable(t *testing.T) {
	t.Parallel()
	table := []struct {
		name string
		in   string
		want string
	}{
		{"ctrl+a", "\x1b[97;5u", "\x01"},
		{"ctrl+shift+a", "\x1b[97;6u", "\x01"},
		{"ctrl+[", "\x1b[91;5u", "\x1b"},
		{"alt+b", "\x1b[98;3u", "\x1bb"},
		{"shift+tab", "\x1b[9;2u", "\x1b[Z"},
		{"tab", "\x1b[9u", "\t"},
		{"enter", "\x1b[13u", "\r"},
		{"backspace", "\x1b[127u", "\x7f"},
		{"escape", "\x1b[27u", "\x1b"},
		{"up", "\x1b[A", "\x1b[A"},
		{"home", "\x1b[H", "\x1b[H"},
		{"delete", "\x1b[3~", "\x1b[3~"},
		{"page-up", "\x1b[5~", "\x1b[5~"},
		{"f1", "\x1bOP", "\x1bOP"},
		{"shift+enter", shiftEnter, shiftEnter},
		{"unknown code", "\x1b[57399u", "\x1b[57399u"},
		{"super+a", "\x1b[97;9u", "\x1b[97;9u"},
	}
	for _, tc := range table {
		t.Run(tc.name, func(t *testing.T) {
			tui, got := clientTUI(t, nil)
			feedKeys(tui, tc.in)
			m := <-got
			if m.Type != "keys" || m.Target != "" || string(m.Keys) != tc.want {
				t.Fatalf("%q sent %+v, want keys %q", tc.in, m, tc.want)
			}
			testutil.NoMsg(t, got)
		})
	}
}

// TestKittySequenceBetweenKeys: a kitty sequence that shares a read with the
// keys before it is translated before any of them reach the pane, so a
// sequence is never half-forwarded.
func TestKittySequenceBetweenKeys(t *testing.T) {
	t.Parallel()
	tui, got := clientTUI(t, nil)
	feedKeys(tui, "ab\x1b[97;5uc")
	var seen string
	for {
		select {
		case m := <-got:
			if m.Type != "keys" || m.Target != "" {
				t.Fatalf("sent %+v, want keys", m)
			}
			seen += string(m.Keys)
		case <-time.After(100 * time.Millisecond):
			// The read is drained; the bytes are what the pane got.
			if seen != "ab\x01c" {
				t.Fatalf("the pane got %q, want ab\\x01c", seen)
			}
			return
		}
	}
}

// TestKittyTranslationBeforePrefix: a translated key before the prefix still
// belongs to the pane, and the prefix after it still arms.
func TestKittyTranslationBeforePrefix(t *testing.T) {
	t.Parallel()
	tui, got := clientTUI(t, nil)
	feed(tui, "\x1b[97;5u\x02")
	m := <-got
	if m.Type != "keys" || string(m.Keys) != "\x01" {
		t.Fatalf("sent %+v, want the ctrl+a bytes for the pane", m)
	}
	if !tui.armed {
		t.Fatal("the prefix after a kitty sequence did not arm")
	}
	testutil.NoMsg(t, got)
}

// TestKittyTranslationFeedsTheKeymap: the translation runs before the keymap,
// so a binding on a legacy control byte still fires after the push.
func TestKittyTranslationFeedsTheKeymap(t *testing.T) {
	t.Parallel()
	tui, got := clientTUI(t, nil)
	tui.keymap = testutil.KeymapTestLoad(t, `
prefix "ctrl+b"

keymap "main" {
    "split-right" "ctrl+a"
}
`)
	feed(tui, "\x02")
	feed(tui, "\x1b[97;5u")
	m := <-got
	if m.Type != "req" || m.Action != "split" || m.Dir != "right" {
		t.Fatalf("sent %+v, want a split-right request", m)
	}
	testutil.NoMsg(t, got)
}

// TestKittyShiftEnterReachesThePane: shift+enter has no legacy form, so the
// sequence a pane receives is the one the terminal sent.
func TestKittyShiftEnterReachesThePane(t *testing.T) {
	t.Parallel()
	tui, got := clientTUI(t, nil)
	feedKeys(tui, shiftEnter)
	m := <-got
	if m.Type != "keys" || m.Target != "" || string(m.Keys) != shiftEnter {
		t.Fatalf("sent %+v, want shift+enter whole", m)
	}
	testutil.NoMsg(t, got)
}

// TestKittyStalledSequenceGoesThrough: a sequence that never finishes arrives
// at the pane as the plain bytes it always was.
func TestKittyStalledSequenceGoesThrough(t *testing.T) {
	t.Parallel()
	tui, got := clientTUI(t, nil)
	feed(tui, "\x1b[1")
	if tui.kittyDeadline.IsZero() {
		t.Fatal("a partial kitty sequence did not arm its deadline")
	}
	if !tui.expireKitty(time.Now().Add(pasteTimeout + time.Millisecond)) {
		t.Fatal("a stalled kitty sequence did not expire")
	}
	m := <-got
	if m.Type != "keys" || string(m.Keys) != "\x1b[1" {
		t.Fatalf("stalled sequence sent %+v, want the raw bytes", m)
	}
	testutil.NoMsg(t, got)
}

// TestKittyDisprovedPartialGoesThrough: a head that starts like a kitty
// sequence and turns out to be another one is forwarded as it always was, and
// the hold is cleared so a later read is not flushed against it.
func TestKittyDisprovedPartialGoesThrough(t *testing.T) {
	t.Parallel()
	tui, got := clientTUI(t, nil)
	feed(tui, "\x1b[1")
	if tui.kittyDeadline.IsZero() {
		t.Fatal("a partial kitty sequence did not arm its deadline")
	}
	feed(tui, "3~")
	m := <-got
	if m.Type != "keys" || string(m.Keys) != "\x1b[13~" {
		t.Fatalf("disproved head sent %+v, want the raw bytes", m)
	}
	if !tui.kittyDeadline.IsZero() {
		t.Fatal("a disproved head kept its deadline")
	}
	testutil.NoMsg(t, got)
}

// TestKittyPasteStaysAPaste: a paste's content is text, never keys, so a
// CSI u spelled inside it reaches the pane as the text it was.
func TestKittyPasteStaysAPaste(t *testing.T) {
	t.Parallel()
	tui, got := clientTUI(t, nil)
	// The pane asked for bracketed paste, so the framing reaches it whole.
	term := vt.NewTerm(40, 10)
	term.Write([]byte("\x1b[?2004h"))
	term.Flush()
	tui.vts["a"] = term
	block := "\x1b[200~a\x1b[97;5ub\x1b[201~"
	feedKeys(tui, block)
	m := <-got
	if m.Type != "keys" || string(m.Keys) != block {
		t.Fatalf("sent %+v, want the paste whole", m)
	}
	testutil.NoMsg(t, got)
}

// TestKeyboardProtocolPushAndPop: the client pushes the protocol once when it
// takes the terminal and pops it once when it gives it back.
func TestKeyboardProtocolPushAndPop(t *testing.T) {
	t.Parallel()
	if kittyPush != "\x1b[>1u" || kittyPop != "\x1b[<u" {
		t.Fatalf("frames = %q and %q, want the disambiguate push and the pop", kittyPush, kittyPop)
	}
	for _, resumed := range []bool{false, true} {
		enter := enterScreen(resumed)
		if n := strings.Count(enter, kittyPush); n != 1 {
			t.Fatalf("enterScreen(%v) pushes %d times, want 1", resumed, n)
		}
		if strings.Count(enter, kittyPop) != 0 {
			t.Fatalf("enterScreen(%v) already pops", resumed)
		}
	}
	leave := leaveScreenSequence()
	if n := strings.Count(leave, kittyPop); n != 1 {
		t.Fatalf("leaveScreenSequence pops %d times, want 1", n)
	}
	if strings.Count(leave, kittyPush) != 0 {
		t.Fatal("leaveScreenSequence pushes")
	}
}
