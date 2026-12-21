package client

import (
	"bytes"
	"testing"

	"dm/internal/keymap"
	"dm/internal/layout"
	"dm/internal/vt"
	"dm/internal/wire"
)

// scrollSnap builds the snapshot a server sends in scroll mode: one column per
// pane at absolute strip X, from the server's own geometry, so the client is
// tested against the shape it really receives.
func scrollSnap(cols, rows, rail int, ids ...string) *wire.Snapshot {
	area := layout.PaneAreaForWithTabBar(cols, rows, rail)
	s := layout.NewStrip(ids, area.W)
	raw := map[string]layout.Rect{}
	layout.StripRects(s, area, s.Gap, 0, raw)
	snap := &wire.Snapshot{Cols: cols, Rows: rows, Rail: rail, Focus: ids[0], Scroll: true}
	for _, id := range ids {
		snap.Panes = append(snap.Panes, wire.PaneInfo{ID: id, Rect: raw[id]})
	}
	return snap
}

// cameraTUI is a tui holding a scroll mode snapshot that has been through the
// snapshot apply, the way a live client sees it.
func cameraTUI(snap *wire.Snapshot) *tui {
	tu := &tui{vts: map[string]*vt.Term{}, out: &bytes.Buffer{}}
	tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
	return tu
}

// landPan runs the ease to its target, the way a tick at or past panEase does.
// A camera test that cares about the destination calls this after a pan, so it
// asserts where the strip lands rather than where the ease passes through.
func landPan(tu *tui) {
	if !tu.panEasing() {
		return
	}
	at := tu.panAt.Add(panEase)
	if !tu.stepPan(at) {
		tu.pan = tu.panTo
		tu.applyPan(tu.snap)
	}
}

// rectX reads the current rect X of a pane in the snapshot.
func rectX(t *tui, id string) int {
	for _, p := range t.snap.Panes {
		if p.ID == id {
			return p.Rect.X
		}
	}
	return 0
}

// rawX reads the rect X the server sent, before translation.
func rawX(t *tui, id string) int { return t.strip[id].X }

// TestScrollSnapshotColumnsSitOneGapApart: the second column of a three column
// snapshot lands at the first column plus its box width plus the gap.
func TestScrollSnapshotColumnsSitOneGapApart(t *testing.T) {
	t.Parallel()
	snap := scrollSnap(100, 30, 0, "w1p1", "w1p2", "w1p3")
	tu := cameraTUI(snap)
	first := layout.BoxRect(snap.Panes[0].Rect, 1)
	if first.W != layout.ColWidth(100) {
		t.Fatalf("the first column box is %d wide, want %d", first.W, layout.ColWidth(100))
	}
	if got := snap.Panes[1].Rect.X; got != first.X+first.W+layout.StripGap+1 {
		t.Fatalf("the second column content rect X = %d, want the first column plus the gap %d",
			got, first.X+first.W+layout.StripGap+1)
	}
	// The pan starts at zero, so nothing moved yet.
	if tu.pan != 0 {
		t.Fatalf("the camera opened at pan %d, want 0", tu.pan)
	}
	// At offset zero every rect equals what the server sent.
	for i, p := range snap.Panes {
		if p.Rect != tu.strip[p.ID] {
			t.Fatalf("pane %d moved at pan 0: %+v, want %+v", i, p.Rect, tu.strip[p.ID])
		}
	}
}

// TestApplyPanMovesEveryRect: a pan shifts every pane rect by the same amount,
// and the raw strip keeps the server's own coordinates.
func TestApplyPanMovesEveryRect(t *testing.T) {
	t.Parallel()
	snap := scrollSnap(100, 30, 0, "w1p1", "w1p2", "w1p3")
	tu := cameraTUI(snap)
	raw := map[string]int{}
	for _, p := range snap.Panes {
		raw[p.ID] = p.Rect.X
	}
	area := viewArea(snap)
	hi := layout.StripPan(1<<30, tu.stripTotal, area.W)
	if hi < 20 {
		t.Fatalf("the fixture strip cannot pan far enough to prove the shift: clamp %d", hi)
	}
	pan := hi / 2
	if !tu.setPan(pan) {
		t.Fatalf("setPan(%d) reported no move", pan)
	}
	landPan(tu)
	for _, p := range snap.Panes {
		if p.Rect.X != raw[p.ID]-pan {
			t.Fatalf("pane %s rect X = %d, want its raw X %d minus the pan %d",
				p.ID, p.Rect.X, raw[p.ID], pan)
		}
		if tu.strip[p.ID].X != raw[p.ID] {
			t.Fatalf("the raw strip of %s moved to %d", p.ID, tu.strip[p.ID].X)
		}
	}
}

// TestPanClampsAtBothEnds: a pan past either end stops at the clamp and does
// not move, so neither end of the strip opens a blank column.
func TestPanClampsAtBothEnds(t *testing.T) {
	t.Parallel()
	snap := scrollSnap(100, 30, 0, "w1p1", "w1p2", "w1p3")
	tu := cameraTUI(snap)
	area := viewArea(snap)
	hi := layout.StripPan(1<<30, tu.stripTotal, area.W)
	if hi <= 0 {
		t.Fatalf("the strip does not pan at all: total %d, view %d", tu.stripTotal, area.W)
	}
	if !tu.setPan(hi + 500) {
		t.Fatal("a pan past the far end reported no move")
	}
	landPan(tu)
	if tu.pan != hi {
		t.Fatalf("a pan past the far end landed at %d, want the clamp %d", tu.pan, hi)
	}
	if tu.setPan(hi + 5000) {
		t.Fatal("a pan past the clamp moved the camera again")
	}
	if !tu.setPan(-40) {
		t.Fatal("a negative pan reported no move")
	}
	landPan(tu)
	if tu.pan != 0 {
		t.Fatalf("a negative pan landed at %d, want 0", tu.pan)
	}
	if tu.setPan(-5000) {
		t.Fatal("a second negative pan moved the camera again")
	}
	// At the clamp the last column sits whole inside the view: its right edge
	// is the view's right edge, so no blank column shows at the end.
	tu.setPan(hi)
	landPan(tu)
	last := snap.Panes[len(snap.Panes)-1].Rect
	box := layout.BoxRect(last, 1)
	if box.X+box.W != area.X+area.W {
		t.Fatalf("at the far clamp the last column ends at %d, want the view's right edge %d",
			box.X+box.W, area.X+area.W)
	}
}

// TestLeavingScrollModeResetsCamera: a snapshot without the scroll flag puts
// the camera back to zero and drops the raw strip, and the rects it carries are
// left exactly as the server sent them.
func TestLeavingScrollModeResetsCamera(t *testing.T) {
	t.Parallel()
	snap := scrollSnap(100, 30, 0, "w1p1", "w1p2")
	tu := cameraTUI(snap)
	hi := layout.StripPan(1<<30, tu.stripTotal, viewArea(snap).W)
	if hi <= 0 {
		t.Fatalf("the fixture strip does not pan: clamp %d", hi)
	}
	tu.setPan(hi)
	landPan(tu)
	if tu.pan != hi {
		t.Fatalf("the camera did not pan to the clamp: %d, want %d", tu.pan, hi)
	}
	// The server turns the flag off: the same panes come back as a tree.
	root := &layout.Node{Dir: "row", Kids: []*layout.Node{{Pane: "w1p1"}, {Pane: "w1p2"}}}
	tree := &wire.Snapshot{Cols: 100, Rows: 30, Rail: 0, Root: root, Focus: "w1p1"}
	rects := map[string]layout.Rect{}
	layout.Layout(root, layout.PaneAreaForWithTabBar(100, 30, 0), 0, rects)
	for _, id := range []string{"w1p1", "w1p2"} {
		tree.Panes = append(tree.Panes, wire.PaneInfo{ID: id, Rect: rects[id]})
	}
	tu.apply(wire.Msg{Type: "snapshot", Snap: tree})
	if tu.pan != 0 || tu.panTo != 0 {
		t.Fatalf("leaving scroll mode left the camera at %d/%d, want 0", tu.pan, tu.panTo)
	}
	if tu.strip != nil || tu.stripTotal != 0 || len(tu.stripOrder) != 0 {
		t.Fatalf("leaving scroll mode kept the strip: %v total %d", tu.strip, tu.stripTotal)
	}
	for _, p := range tree.Panes {
		if p.Rect != rects[p.ID] {
			t.Fatalf("pane %s rect %+v, want the server's %+v", p.ID, p.Rect, rects[p.ID])
		}
	}
}

// TestPanRoundTripReturnsEveryRect: pan-right then pan-left puts every rect
// back on the X it started at.
func TestPanRoundTripReturnsEveryRect(t *testing.T) {
	t.Parallel()
	snap := snap3(t)
	tu := cameraTUI(snap)
	before := map[string]int{}
	for _, p := range snap.Panes {
		before[p.ID] = p.Rect.X
	}
	tu.panColumn(1)
	landPan(tu)
	if tu.pan == 0 {
		t.Fatal("pan-right moved nothing")
	}
	tu.panColumn(-1)
	landPan(tu)
	for _, p := range snap.Panes {
		if p.Rect.X != before[p.ID] {
			t.Fatalf("pane %s came back at X %d, want %d", p.ID, p.Rect.X, before[p.ID])
		}
	}
	if tu.pan != 0 {
		t.Fatalf("the round trip left the camera at %d, want 0", tu.pan)
	}
}

// TestFocusRightBringsTheNextColumnIn: focus moving right along the strip sets
// the pan that puts the new focused column inside the visible area.
func TestFocusRightBringsTheNextColumnIn(t *testing.T) {
	t.Parallel()
	snap := snap3(t)
	tu := cameraTUI(snap)
	area := viewArea(snap)
	// The server answers focus-dir right with a snapshot focused on the second
	// column: the client follows the focus on the snapshot apply.
	focused := scrollSnap(100, 30, 0, "w1p1", "w1p2", "w1p3")
	focused.Focus = "w1p2"
	tu.apply(wire.Msg{Type: "snapshot", Snap: focused})
	landPan(tu)
	col := layout.BoxRect(tu.strip["w1p2"], 1)
	if col.X-tu.pan < area.X || col.X-tu.pan+col.W > area.X+area.W {
		t.Fatalf("after focus right the second column sits at %d..%d, outside the view %d..%d (pan %d)",
			col.X-tu.pan, col.X-tu.pan+col.W, area.X, area.X+area.W, tu.pan)
	}
	if tu.pan == 0 {
		t.Fatalf("focus on the second column set no pan: the column reaches %d, past the view's %d",
			col.X+col.W, area.X+area.W)
	}
	// Focus right again from the last column pins the strip to its clamp.
	focused3 := scrollSnap(100, 30, 0, "w1p1", "w1p2", "w1p3")
	focused3.Focus = "w1p3"
	tu.apply(wire.Msg{Type: "snapshot", Snap: focused3})
	landPan(tu)
	col3 := layout.BoxRect(tu.strip["w1p3"], 1)
	if col3.X-tu.pan < area.X || col3.X-tu.pan+col3.W > area.X+area.W {
		t.Fatalf("after focus on the last column it sits at %d..%d, outside the view %d..%d (pan %d)",
			col3.X-tu.pan, col3.X-tu.pan+col3.W, area.X, area.X+area.W, tu.pan)
	}
}

// snap3 is a three column scroll snapshot at 100 columns with no rail.
func snap3(t *testing.T) *wire.Snapshot {
	t.Helper()
	return scrollSnap(100, 30, 0, "w1p1", "w1p2", "w1p3")
}

// TestNonScrollSnapshotNeverChangesARect: a snapshot without the scroll flag
// reaches the rects untouched, whatever the camera held before.
func TestNonScrollSnapshotNeverChangesARect(t *testing.T) {
	t.Parallel()
	root := &layout.Node{Dir: "row", Kids: []*layout.Node{{Pane: "w1p1"}, {Pane: "w1p2"}}}
	rects := map[string]layout.Rect{}
	layout.Layout(root, layout.PaneAreaForWithTabBar(100, 30, 0), 0, rects)
	snap := &wire.Snapshot{Cols: 100, Rows: 30, Rail: 0, Root: root, Focus: "w1p1"}
	for _, id := range []string{"w1p1", "w1p2"} {
		snap.Panes = append(snap.Panes, wire.PaneInfo{ID: id, Rect: rects[id]})
	}
	tu := cameraTUI(snap)
	for _, p := range snap.Panes {
		if p.Rect != rects[p.ID] {
			t.Fatalf("a non scroll snapshot changed pane %s to %+v, want %+v", p.ID, p.Rect, rects[p.ID])
		}
	}
	if tu.pan != 0 {
		t.Fatalf("a non scroll snapshot set pan %d", tu.pan)
	}
	// The pan actions on a tiled window do nothing at all.
	tu.panColumn(1)
	tu.panColumn(-1)
	for _, p := range snap.Panes {
		if p.Rect != rects[p.ID] {
			t.Fatalf("a pan action moved pane %s in a tiled window to %+v", p.ID, p.Rect)
		}
	}
}

// TestPanKeysAreClientOnly: pan-left and pan-right are bound in the main keymap
// to H and J, move the camera one column, and send the session nothing.
func TestPanKeysAreClientOnly(t *testing.T) {
	t.Parallel()
	km := builtinKeymap()
	bound := map[string]string{}
	for _, m := range km.Keymaps() {
		if m.Name != "main" {
			continue
		}
		for _, a := range m.Actions {
			bound[a.Action] = a.Key
		}
	}
	for _, want := range []struct{ key, action string }{
		{"H", "pan-left"},
		{"J", "pan-right"},
	} {
		if got := bound[want.action]; got != want.key {
			t.Fatalf("action %q is bound to %q, want %q", want.action, got, want.key)
		}
		seqs, err := keymap.KeySequences(want.key, nil)
		if err != nil {
			t.Fatalf("%q: %v", want.key, err)
		}
		if len(seqs) == 0 || len(seqs[0]) == 0 {
			t.Fatalf("%q resolves to no bytes", want.key)
		}
		if got := km.HelpSection("main", want.action); got != "View" {
			t.Fatalf("action %q sits in help section %q, want View", want.action, got)
		}
	}
	snap := snap3(t)
	tui, got := pointerTUI(t)
	tui.snap = snap
	tui.apply(wire.Msg{Type: "snapshot", Snap: snap})
	tui.runAction("pan-right")
	landPan(tui)
	if tui.pan == 0 {
		t.Fatal("pan-right moved no camera")
	}
	tui.runAction("pan-left")
	landPan(tui)
	if tui.pan != 0 {
		t.Fatalf("pan-left left the camera at %d, want 0", tui.pan)
	}
	select {
	case m := <-got:
		t.Fatalf("a pan sent the session %+v, want nothing", m)
	default:
	}
}

// TestApplyingTheSameSnapshotTwiceKeepsTheRawRects: the translation writes into
// the snapshot's own rects, so a snapshot applied a second time must keep its
// first raw rects instead of subtracting the pan again and walking off screen.
func TestApplyingTheSameSnapshotTwiceKeepsTheRawRects(t *testing.T) {
	t.Parallel()
	snap := snap3(t)
	tu := cameraTUI(snap)
	raw := map[string]layout.Rect{}
	for id, r := range tu.strip {
		raw[id] = r
	}
	tu.panColumn(1)
	landPan(tu)
	once := map[string]int{}
	for _, p := range snap.Panes {
		once[p.ID] = p.Rect.X
	}
	// The same object arrives again, the way a title push re-sends a snapshot
	// the client already holds.
	tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
	for _, p := range snap.Panes {
		if p.Rect.X != once[p.ID] {
			t.Fatalf("a second apply moved pane %s from X %d to %d", p.ID, once[p.ID], p.Rect.X)
		}
		if tu.strip[p.ID] != raw[p.ID] {
			t.Fatalf("a second apply rewrote the raw rect of %s: %+v, want %+v",
				p.ID, tu.strip[p.ID], raw[p.ID])
		}
	}
}
