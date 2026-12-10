package sinview

// The alt+up restore, decoded. The decoder names alt+up from both encodings a
// terminal sends for it, and feeding that name through the model's key path
// with a line queued puts the line back in the field.

import (
	"strings"
	"testing"

	"dm/internal/tui"
)

// TestDecodedAltUpRestoresTheField proves the whole path the draft promises: a
// real alt+up byte sequence, decoded by the real decoder, restores the queued
// line into the field. Both encodings are checked, because a terminal sends one
// or the other and the restore must not depend on which.
func TestDecodedAltUpRestoresTheField(t *testing.T) {
	for _, enc := range []struct {
		name string
		raw  string
	}{
		{"escape doubled", "\x1b\x1b[A"},
		{"csi modifier", "\x1b[1;3A"},
	} {
		t.Run(enc.name, func(t *testing.T) {
			fake := &queueChat{}
			m := busyModel(t, fake)
			typeLine(m, "a queued line")
			m.key(tui.Key{Name: "enter"})
			// History that a stray plain up would recall, so a split shows up
			// as the wrong text rather than as no change at all.
			m.hist = []string{"OLD HISTORY"}

			keys, rest := tui.DecodeAll([]byte(enc.raw))
			if len(rest) != 0 {
				t.Fatalf("%q left %q unread", enc.raw, rest)
			}
			if len(keys) != 1 {
				t.Fatalf("%q decoded to %d keys, want one alt+up", enc.raw, len(keys))
			}
			for _, k := range keys {
				if k.Mouse != nil {
					continue
				}
				m.key(k)
			}

			if got, want := string(m.prompt), "a queued line"; got != want {
				t.Fatalf("the field holds %q, want %q", got, want)
			}
			if held := fake.Queued(); len(held) != 0 {
				t.Fatalf("the loop still holds %+v, want an empty queue", held)
			}
			if !strings.Contains(m.notice, "restored 1") {
				t.Fatalf("the notice is %q, want one restored", m.notice)
			}
		})
	}
}

// TestDecodedAltUpRestoresBothKinds proves the restore still joins a steer and a
// follow-up, oldest first, with the field's own text after them, now that the
// key arrives from the decoder rather than a literal name.
func TestDecodedAltUpRestoresBothKinds(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	typeLine(m, "first")
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "second")
	m.key(tui.Key{Name: "alt+enter"})
	typeLine(m, "half a thought")

	for _, k := range decodeKeys(t, "\x1b[1;3A") {
		m.key(k)
	}

	if got, want := string(m.prompt), "first\nsecond\nhalf a thought"; got != want {
		t.Fatalf("the field holds %q, want %q", got, want)
	}
}

// decodeKeys decodes one raw sequence into the keys the loop would apply.
func decodeKeys(t *testing.T, raw string) []tui.Key {
	t.Helper()
	keys, rest := tui.DecodeAll([]byte(raw))
	if len(rest) != 0 {
		t.Fatalf("%q left %q unread", raw, rest)
	}
	return keys
}

// TestDecodedPlainUpStillRecalls proves the fix did not cost the plain arrow: an
// up with no modifier still recalls history, which is what the split used to
// trigger by accident.
func TestDecodedPlainUpStillRecalls(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	m.hist = []string{"OLD HISTORY"}
	m.histIdx = -1

	for _, k := range decodeKeys(t, "\x1b[A") {
		m.key(k)
	}
	if got := string(m.prompt); got != "OLD HISTORY" {
		t.Fatalf("a plain up left the field holding %q, want the recalled line", got)
	}
}
