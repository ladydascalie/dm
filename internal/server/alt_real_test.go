package server

// The alternate screen's scrollback against a real pane: a real daemon, a real
// pty and a real shell. A fake pane answers alt-frames by script, so it proves the
// server's rendering and nothing about the pane's own frame history; this file
// proves the pair.

import (
	"strings"
	"testing"
	"time"
)

// paintAltCommand is the shell command that takes the alternate screen, clears it
// and writes one row, so a test can drive the pane through two distinct pictures.
func paintAltCommand(row string) string {
	return `printf '\033[2J\033[H` + row + `'`
}

// waitAltRows reads the pane's scrollback until a row carries want, and answers
// with the whole read and whether want arrived.
func waitAltRows(t *testing.T, s *server, id, want string) ([]string, bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var lines []string
	for time.Now().Before(deadline) {
		var err error
		lines, err = s.paneHistory(id, 40)
		if err != nil {
			t.Fatalf("history of the alternate screen: %v", err)
		}
		for _, l := range lines {
			if strings.Contains(l, want) {
				return lines, true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return lines, false
}

// rowIndex is the index of the first row carrying want, -1 when none does.
func rowIndex(lines []string, want string) int {
	for i, l := range lines {
		if strings.Contains(l, want) {
			return i
		}
	}
	return -1
}

// TestAltScrollbackAgainstARealPane proves a pane on the alternate screen is
// readable: a real program paints two pictures, and the scrollback answers with
// both in the order they were shown, within the count asked for.
func TestAltScrollbackAgainstARealPane(t *testing.T) {
	s, id := realPaneServer(t, "realalt", 60, 12)

	if err := s.writeTo(id, `printf '\033[?1049h\033[H\033[2Jtop 14:03'`, writeOpts{enter: true}); err != nil {
		t.Fatalf("enter the alternate screen: %v", err)
	}
	if _, ok := waitAltRows(t, s, id, "top 14:03"); !ok {
		t.Fatal("the scrollback never carried the first picture")
	}
	if err := s.writeTo(id, paintAltCommand("top 14:04"), writeOpts{enter: true}); err != nil {
		t.Fatalf("paint the second picture: %v", err)
	}
	lines, ok := waitAltRows(t, s, id, "top 14:04")
	// The read must have taken the alternate screen's path, not the ring's.
	if rp := readPaneReplay(s.st, id); !rp.alt {
		t.Fatal("the pane is not on the alternate screen: this read proves nothing")
	}
	if !ok {
		t.Fatalf("the scrollback never carried the second picture: %v", lines)
	}
	first, second := rowIndex(lines, "top 14:03"), rowIndex(lines, "top 14:04")
	if first < 0 || second < 0 {
		t.Fatalf("the scrollback lost a picture: %v", lines)
	}
	if first > second {
		t.Fatalf("the scrollback puts the newer picture first: %v", lines)
	}
	if len(lines) > 40 {
		t.Fatalf("the scrollback answered %d rows for a 40 row read", len(lines))
	}

	// A short read keeps the newest rows and no more.
	short, err := s.paneHistory(id, 1)
	if err != nil {
		t.Fatalf("one row of alternate-screen history: %v", err)
	}
	if len(short) != 1 {
		t.Fatalf("a one row read answered %d rows: %v", len(short), short)
	}
}
