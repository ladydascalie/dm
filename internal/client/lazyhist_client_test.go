package client

import (
	"strings"
	"testing"

	"dm/internal/layout"
	"dm/internal/testutil"
	"dm/internal/vt"
	"dm/internal/wire"
)

// The client keeps no history until scrollback is opened: the ring is asked
// for once, cached per pane, and dropped when the pane's rect moves.

// TestBytesDoNotGrowHistory pins the lazy side: live output reaches the VT and
// nothing else.
func TestBytesDoNotGrowHistory(t *testing.T) {
	t.Parallel()
	tui, _ := clientTUI(t, nil)
	tui.vts["a"] = vt.NewTerm(20, 5)
	tui.apply(wire.Msg{Type: "bytes", Target: "a", Data: []byte("live output")})
	if got := tui.hist["a"]; len(got) != 0 {
		t.Fatalf("live bytes filled the ring: %q", got)
	}
}

// TestScrollAsksForHistoryOnce checks the first entry sends exactly one
// request and a second entry sends none.
func TestScrollAsksForHistoryOnce(t *testing.T) {
	t.Parallel()
	tui, sent := clientTUI(t, nil)
	tui.startScrollOnFocus()

	m := testutil.NextMsg(t, sent)
	if m.Type != "req" || m.Action != "replay" || m.Target != "a" {
		t.Fatalf("first entry sent %+v, want a replay request for a", m)
	}
	testutil.NoMsg(t, sent)
	if tui.mode != "scroll" || tui.scroll != "a" {
		t.Fatalf("awaiting the ring: mode=%q scroll=%q", tui.mode, tui.scroll)
	}
	if tui.scrollVT != nil {
		t.Fatal("scrollback was built before the ring arrived")
	}

	tui.exitScroll()
	tui.startScrollOnFocus()
	testutil.NoMsg(t, sent)
	if tui.scroll != "a" || tui.mode != "scroll" {
		t.Fatalf("second entry: mode=%q scroll=%q", tui.mode, tui.scroll)
	}
}

// TestReplayFillsScrollback checks a reply fills the history and the scroll
// then works.
func TestReplayFillsScrollback(t *testing.T) {
	t.Parallel()
	tui, sent := clientTUI(t, nil)
	tui.startScrollOnFocus()
	if m := testutil.NextMsg(t, sent); m.Action != "replay" {
		t.Fatalf("first entry sent %+v", m)
	}

	ring := []byte(strings.Repeat("HIST-ROW\r\n", 200))
	tui.apply(wire.Msg{Type: "replay", Target: "a", Data: ring})
	if got := string(tui.hist["a"]); got != string(ring) {
		t.Fatalf("history holds %d bytes, want %d", len(got), len(ring))
	}
	if tui.scrollVT == nil {
		t.Fatal("replay did not fill the scrollback")
	}
	if tui.maxOff == 0 {
		t.Fatal("replay left no scroll range")
	}
	if tui.offset != 1 {
		t.Fatalf("scrollback offset = %d, want 1", tui.offset)
	}

	tui.inbuf = []byte("k")
	tui.processInput()
	if tui.offset != 2 {
		t.Fatalf("a scroll after the replay moved to %d, want 2", tui.offset)
	}
}

// TestScrollUnknownPaneIsQuiet checks an unknown pane id sends nothing and
// leaves the client working.
func TestScrollUnknownPaneIsQuiet(t *testing.T) {
	t.Parallel()
	tui, sent := clientTUI(t, nil)
	tui.snap.Focus = "ghost"
	tui.startScrollOnFocus()
	testutil.NoMsg(t, sent)
	if tui.mode != "" || tui.scroll != "" {
		t.Fatalf("unknown pane entered scrollback: mode=%q scroll=%q", tui.mode, tui.scroll)
	}

	// A replay for a pane that is not in the picture is dropped, not cached.
	tui.apply(wire.Msg{Type: "replay", Target: "ghost", Data: []byte("stale")})
	if got, ok := tui.hist["ghost"]; ok {
		t.Fatalf("cached a ring for an unknown pane: %q", got)
	}
	if _, ok := tui.histMeta["ghost"]; ok {
		t.Fatal("kept a cache key for an unknown pane")
	}

	// The UI still answers: a real pane asks and opens as usual.
	tui.snap.Focus = "a"
	tui.startScrollOnFocus()
	if m := testutil.NextMsg(t, sent); m.Action != "replay" || m.Target != "a" {
		t.Fatalf("after the unknown id the client sent %+v", m)
	}
	if tui.mode != "scroll" {
		t.Fatalf("after the unknown id mode = %q", tui.mode)
	}
}

// TestScrollDropsHistoryOnGeometry checks a snapshot that moves the pane drops
// the ring, so the next entry asks again.
func TestScrollDropsHistoryOnGeometry(t *testing.T) {
	t.Parallel()
	tui, sent := clientTUI(t, nil)
	tui.startScrollOnFocus()
	testutil.NextMsg(t, sent)
	tui.apply(wire.Msg{Type: "replay", Target: "a", Data: []byte(strings.Repeat("LINE\r\n", 60))})
	if tui.scrollVT == nil {
		t.Fatal("replay did not fill the scrollback")
	}

	small := testutil.TestSnapshot(&layout.Node{Pane: "a"}, 80, 24, nil)
	small.Focus = "a"
	tui.apply(wire.Msg{Type: "snapshot", Snap: small})
	if got, ok := tui.hist["a"]; ok {
		t.Fatalf("kept a ring the new rect cannot use: %q", got)
	}
	if _, ok := tui.histMeta["a"]; ok {
		t.Fatal("kept the cache key of a ring the new rect cannot use")
	}

	tui.startScrollOnFocus()
	if m := testutil.NextMsg(t, sent); m.Action != "replay" || m.Target != "a" {
		t.Fatalf("re-entry after the resize sent %+v", m)
	}
}

// TestScrollSurvivesSnapshotOfTheSameRect pins the click-to-focus fix. A focus
// change sends a snapshot whose layout is unchanged: the frozen scrollback must
// stay open at its offset, not jump back to the live screen.
func TestScrollSurvivesSnapshotOfTheSameRect(t *testing.T) {
	t.Parallel()
	tui, p := scrollbackTUI(t, 100)
	tui.startScrollOnFocus()
	tui.scrollBy(10)
	if tui.scroll != "a" || tui.offset != 11 {
		t.Fatalf("scrollback did not open: scroll=%q offset=%d", tui.scroll, tui.offset)
	}

	// The same panes, the same rects, the same size: a focus move and nothing
	// else.
	same := testutil.TestSnapshot(&layout.Node{Pane: "a"}, tui.snap.Cols, tui.snap.Rows, nil)
	same.Focus = "a"
	tui.apply(wire.Msg{Type: "snapshot", Snap: same})
	if got := tui.paneByID("a"); got == nil || got.Rect != p.Rect {
		t.Fatalf("the test snapshot moved the pane: %+v", got)
	}
	if tui.scroll != "a" || tui.scrollVT == nil {
		t.Fatalf("a snapshot of the same rect closed scrollback: scroll=%q vt=%v", tui.scroll, tui.scrollVT != nil)
	}
	if tui.offset != 11 {
		t.Fatalf("a snapshot of the same rect moved the offset to %d, want 11", tui.offset)
	}
}

// TestScrollExitsWhenTheRectMoves keeps the other half: a snapshot that does
// change the pane's rect ends the scrollback, because the tall terminal's rows
// were wrapped for the old width.
func TestScrollExitsWhenTheRectMoves(t *testing.T) {
	t.Parallel()
	tui, _ := scrollbackTUI(t, 100)
	tui.startScrollOnFocus()
	if tui.scroll != "a" || tui.scrollVT == nil {
		t.Fatalf("scrollback did not open: scroll=%q vt=%v", tui.scroll, tui.scrollVT != nil)
	}

	small := testutil.TestSnapshot(&layout.Node{Pane: "a"}, 80, 24, nil)
	small.Focus = "a"
	tui.apply(wire.Msg{Type: "snapshot", Snap: small})
	if tui.scroll != "" || tui.scrollVT != nil {
		t.Fatalf("a resized pane kept its scrollback: scroll=%q vt=%v", tui.scroll, tui.scrollVT != nil)
	}
}
