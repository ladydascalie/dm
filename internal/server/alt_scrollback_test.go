package server

import (
	"strings"
	"testing"
)

// TestAltScrollbackTakesNewestRows proves the alternate screen's history is read
// from its newest end: a short read never reaches back past what the program just
// showed, and what it does reach comes back in the order it was shown.
func TestAltScrollbackTakesNewestRows(t *testing.T) {
	t.Parallel()
	frames := [][]string{
		{"a1", "a2", "a3"},
		{"b1", "b2", "b3"},
	}
	got := strings.Join(altScrollback(frames, 4), "|")
	want := "a3|b1|b2|b3"
	if got != want {
		t.Fatalf("altScrollback(_, 4) = %q, want %q", got, want)
	}
	if got := altScrollback(frames, 10); strings.Join(got, "|") != "a1|a2|a3|b1|b2|b3" {
		t.Fatalf("a read with room for every frame = %v, want them all in order", got)
	}
	if got := altScrollback(frames, 1); len(got) != 1 || got[0] != "b3" {
		t.Fatalf("altScrollback(_, 1) = %v, want only the newest row", got)
	}
}

// TestAltScrollbackEmpty proves a pane whose program painted nothing answers an
// empty list, not an error and not a nil slice a reader has to tell from one.
func TestAltScrollbackEmpty(t *testing.T) {
	t.Parallel()
	got := altScrollback(nil, 40)
	if got == nil {
		t.Fatal("an empty alternate-screen history is nil, want an empty list")
	}
	if len(got) != 0 {
		t.Fatalf("an empty alternate-screen history = %v, want no rows", got)
	}
	if got := altScrollback([][]string{{}, {}}, 40); len(got) != 0 {
		t.Fatalf("frames with no rows gave %v, want no rows", got)
	}
}
