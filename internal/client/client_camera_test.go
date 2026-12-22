package client

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"dm/internal/keymap"
	"dm/internal/layout"
	"dm/internal/testutil"
	"dm/internal/vt"
	"dm/internal/wire"
)

// scrollSnap builds the snapshot a server sends in scroll mode: one column per
// pane at absolute strip X, from the server's own geometry, so the client is
// tested against the shape it really receives. It is the default share, where
// one column fills the view.
func scrollSnap(cols, rows, rail int, ids ...string) *wire.Snapshot {
	return shareSnap(cols, rows, rail, layout.DefaultColShare, ids...)
}

// shareSnap is scrollSnap at a column share, the way the server's scroll-size
// config sizes the strip: the same geometry with each column at that share of
// the pane area. A share below 100 fits more than one column in the view.
func shareSnap(cols, rows, rail, share int, ids ...string) *wire.Snapshot {
	area := layout.PaneAreaForWithTabBar(cols, rows, rail)
	s := layout.NewStrip(ids, area.W, share)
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

// TestPanKeysMoveTheCameraAndFocusTheColumn: pan-left and pan-right are bound in
// the main keymap to H and J and move the camera one column. A pan focuses the
// column it lands on, so the one request it sends is that focus, and it sends
// no key frame to any pane.
func TestPanKeysMoveTheCameraAndFocusTheColumn(t *testing.T) {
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
	select {
	case m := <-got:
		if m.Type != "req" || m.Action != "focus" || m.Target != "w1p2" {
			t.Fatalf("pan-right sent %+v, want a focus request for w1p2", m)
		}
	case <-time.After(time.Second):
		t.Fatal("pan-right sent the session nothing, want a focus request for w1p2")
	}
	// The snapshot that answers the focus is the server's, so the test applies
	// one: the same column the camera already rests on, with no second ease.
	next := snap3(t)
	next.Focus = "w1p2"
	tui.apply(wire.Msg{Type: "snapshot", Snap: next})
	if tui.panTo != tui.pan {
		t.Fatalf("the answering snapshot restarted the ease: %d/%d", tui.pan, tui.panTo)
	}
	tui.runAction("pan-left")
	landPan(tui)
	if tui.pan != 0 {
		t.Fatalf("pan-left left the camera at %d, want 0", tui.pan)
	}
	select {
	case m := <-got:
		if m.Type != "req" || m.Action != "focus" || m.Target != "w1p1" {
			t.Fatalf("pan-left sent %+v, want a focus request for w1p1", m)
		}
	case <-time.After(time.Second):
		t.Fatal("pan-left sent the session nothing, want a focus request for w1p1")
	}
	// At the first column a pan leftward cannot move, so it asks for nothing.
	tui.runAction("pan-left")
	select {
	case m := <-got:
		t.Fatalf("a pan clamped at the first column sent %+v, want nothing", m)
	case <-time.After(50 * time.Millisecond):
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

// camIDs are the five columns the focus follow tests walk. The fixture sizes
// each column to the whole view, so a focus move of one column is one step of
// column width plus gap.
var camIDs = []string{"w1p1", "w1p2", "w1p3", "w1p4", "w1p5"}

// cameraSnap is a fresh five column scroll snapshot focused on foc, the way the
// server re-sends one on every resync.
func cameraSnap(foc string) *wire.Snapshot {
	snap := scrollSnap(100, 30, 0, camIDs...)
	snap.Focus = foc
	return snap
}

// cameraStep is one column of camera travel: that column's box width plus the
// gap. A focus move of k columns is k of these.
func cameraStep(tu *tui, id string) int {
	return layout.BoxRect(tu.strip[id], 1).W + tu.stripGap
}

// applyFocus applies n fresh snapshots naming the same focus and lands the
// ease, the way a stream of resyncs arrives with nothing changed in between.
func applyFocus(tu *tui, foc string, n int) {
	for i := 0; i < n; i++ {
		tu.apply(wire.Msg{Type: "snapshot", Snap: cameraSnap(foc)})
	}
	landPan(tu)
}

// TestFocusFollowIsStableAcrossSnapshots: a snapshot applied ten times with no
// change keeps the same target and the same drawn pan. The focus rule is asked
// from the offset the rects were laid out at, so a resync never ratchets the
// target past the column the focus names.
func TestFocusFollowIsStableAcrossSnapshots(t *testing.T) {
	t.Parallel()
	tu := cameraTUI(cameraSnap("w1p3"))
	want := 2 * cameraStep(tu, "w1p3")
	if tu.panTo != want {
		t.Fatalf("focus on the third column set the target to %d, want %d", tu.panTo, want)
	}
	for i := 0; i < 10; i++ {
		tu.apply(wire.Msg{Type: "snapshot", Snap: cameraSnap("w1p3")})
		if tu.panTo != want {
			t.Fatalf("snapshot %d moved the target to %d, want %d", i+1, tu.panTo, want)
		}
	}
	landPan(tu)
	if tu.pan != want {
		t.Fatalf("the drawn pan landed at %d, want %d", tu.pan, want)
	}
	// A resync after the ease landed leaves the drawn pan where it is.
	tu.apply(wire.Msg{Type: "snapshot", Snap: cameraSnap("w1p3")})
	if tu.pan != want || tu.panEasing() {
		t.Fatalf("a resync after the ease set the pan to %d, want %d at rest", tu.pan, want)
	}
}

// TestFocusFollowMovesOneStepPerColumn: focus moving from the first column to
// the third sets the target to exactly two steps, and focus back to the first
// returns it to zero. Each focus lands on its own column, not past it.
func TestFocusFollowMovesOneStepPerColumn(t *testing.T) {
	t.Parallel()
	tu := cameraTUI(cameraSnap("w1p1"))
	step := cameraStep(tu, "w1p1")
	applyFocus(tu, "w1p1", 2)
	if tu.panTo != 0 || tu.pan != 0 {
		t.Fatalf("focus on the first column rests at %d/%d, want 0", tu.panTo, tu.pan)
	}
	applyFocus(tu, "w1p3", 2)
	if tu.panTo != 2*step {
		t.Fatalf("focus on the third column set the target to %d, want two steps %d", tu.panTo, 2*step)
	}
	if tu.pan != 2*step {
		t.Fatalf("the drawn pan landed at %d, want %d", tu.pan, 2*step)
	}
	applyFocus(tu, "w1p1", 2)
	if tu.panTo != 0 || tu.pan != 0 {
		t.Fatalf("focus back on the first column rests at %d/%d, want 0", tu.panTo, tu.pan)
	}
	// Focus on the last column pins the strip to its clamp, and a resync there
	// leaves it on the clamp.
	applyFocus(tu, "w1p5", 2)
	hi := layout.StripPan(1<<30, tu.stripTotal, viewArea(tu.snap).W)
	if tu.panTo != hi || tu.pan != hi {
		t.Fatalf("focus on the last column rests at %d/%d, want the clamp %d",
			tu.panTo, tu.pan, hi)
	}
	if hi != 4*step {
		t.Fatalf("the fixture clamp is %d, want four steps %d", hi, 4*step)
	}
}

// TestRailClickFocusLandsOnTheClickedColumn: a rail click answers with a
// snapshot whose Focus names another column. The camera lands on that column's
// own offset, not past it, and stays there while the same snapshot resyncs.
func TestRailClickFocusLandsOnTheClickedColumn(t *testing.T) {
	t.Parallel()
	const rail = 20
	first := scrollSnap(100, 30, rail, camIDs...)
	first.Focus = "w1p1"
	tu := cameraTUI(first)
	step := cameraStep(tu, "w1p1")
	for _, tc := range []struct {
		id   string
		cols int
	}{{"w1p2", 1}, {"w1p4", 3}, {"w1p1", 0}} {
		for i := 0; i < 2; i++ {
			next := scrollSnap(100, 30, rail, camIDs...)
			next.Focus = tc.id
			tu.apply(wire.Msg{Type: "snapshot", Snap: next})
		}
		landPan(tu)
		want := tc.cols * step
		if tu.panTo != want || tu.pan != want {
			t.Fatalf("rail click on %s landed at %d/%d, want %d", tc.id, tu.panTo, tu.pan, want)
		}
		col := layout.BoxRect(tu.strip[tc.id], 1)
		if got := col.X - tu.pan; got != viewArea(tu.snap).X {
			t.Fatalf("rail click on %s left its column at %d, want the view's left edge %d",
				tc.id, got, viewArea(tu.snap).X)
		}
	}
}

// TestFocusDirLandsOnTheNextColumn: focus-dir right asks the session to move
// the focus, and the snapshot that answers names the next column. The camera
// lands one step on, on that column's own left edge, not past it.
func TestFocusDirLandsOnTheNextColumn(t *testing.T) {
	t.Parallel()
	tu, got := scrollPointerTUI(t)
	step := cameraStep(tu, "w1p1")
	tu.runAction("focus-right")
	select {
	case m := <-got:
		if m.Action != "focus-dir" || m.Dir != "right" {
			t.Fatalf("focus-right sent %+v, want a focus-dir right", m)
		}
	case <-time.After(time.Second):
		t.Fatal("focus-right sent the session nothing")
	}
	for i := 0; i < 2; i++ {
		next := scrollSnap(100, 30, 0, camIDs...)
		next.Focus = "w1p2"
		tu.apply(wire.Msg{Type: "snapshot", Snap: next})
	}
	landPan(tu)
	if tu.panTo != step || tu.pan != step {
		t.Fatalf("focus-dir right landed at %d/%d, want one step %d", tu.panTo, tu.pan, step)
	}
	col := layout.BoxRect(tu.strip["w1p2"], 1)
	if got := col.X - tu.pan; got != viewArea(tu.snap).X {
		t.Fatalf("the focused column sits at %d, want the view's left edge %d", got, viewArea(tu.snap).X)
	}
}

// panFocusTUI is a scroll mode five column client focused on the named column,
// over a real net.Pipe, so a test can name the focus request a pan sends. The
// snapshot is the server's own shape, applied once, and the camera is landed so
// the test starts at rest.
func panFocusTUI(t *testing.T, focus string) (*tui, chan wire.Msg) {
	t.Helper()
	tu, got := scrollPointerTUI(t)
	tu.apply(wire.Msg{Type: "snapshot", Snap: focusedSnap(focus)})
	landPan(tu)
	if tu.panEasing() {
		t.Fatalf("the fixture camera never came to rest: %d/%d", tu.pan, tu.panTo)
	}
	return tu, got
}

// oneFocus is the one focus request a pan sends, and no other message.
func oneFocus(t *testing.T, got chan wire.Msg, want string) {
	t.Helper()
	select {
	case m := <-got:
		if m.Type != "req" || m.Action != "focus" || m.Target != want {
			t.Fatalf("the pan sent %+v, want a focus request for %s", m, want)
		}
	case <-time.After(time.Second):
		t.Fatalf("the pan sent the session nothing, want a focus request for %s", want)
	}
	testutil.NoMsg(t, got)
}

// TestPanRightFocusesTheSecondColumn: a pan-right from the first column moves
// the camera one column and sends exactly one focus request, for the pane the
// camera lands on.
func TestPanRightFocusesTheSecondColumn(t *testing.T) {
	t.Parallel()
	tu, got := panFocusTUI(t, "w1p1")
	step := cameraStep(tu, "w1p2")
	tu.panColumn(1)
	landPan(tu)
	if tu.pan != step {
		t.Fatalf("pan-right landed at %d, want one step %d", tu.pan, step)
	}
	oneFocus(t, got, "w1p2")
}

// TestPanLeftFocusesTheSecondColumn: a pan-left from the third column sends one
// focus request, for the column it lands on, and the PAN row agrees.
func TestPanLeftFocusesTheSecondColumn(t *testing.T) {
	t.Parallel()
	tu, got := panFocusTUI(t, "w1p3")
	step := cameraStep(tu, "w1p3")
	tu.panColumn(-1)
	landPan(tu)
	if tu.pan != step {
		t.Fatalf("pan-left landed at %d, want one step %d", tu.pan, step)
	}
	if row := tu.panInfo(); row != "PAN 2/5" {
		t.Fatalf("the PAN row reads %q after a pan-left to the second column, want PAN 2/5", row)
	}
	oneFocus(t, got, "w1p2")
}

// TestPanAtTheEndsSendsNoFocus: a pan that cannot move sends nothing, at either
// end of the strip, and the focus stays where it was.
func TestPanAtTheEndsSendsNoFocus(t *testing.T) {
	t.Parallel()
	// The first column panned left.
	tu, got := panFocusTUI(t, "w1p1")
	tu.panColumn(-1)
	if tu.pan != 0 || tu.panTo != 0 {
		t.Fatalf("a pan-left at the first column moved the camera to %d/%d", tu.pan, tu.panTo)
	}
	testutil.NoMsg(t, got)
	// The last column panned right.
	tu, got = panFocusTUI(t, "w1p5")
	hi := layout.StripPan(1<<30, tu.stripTotal, viewArea(tu.snap).W)
	if tu.pan != hi {
		t.Fatalf("the fixture camera rests at %d, want the last column's clamp %d", tu.pan, hi)
	}
	tu.panColumn(1)
	if tu.pan != hi || tu.panTo != hi {
		t.Fatalf("a pan-right at the last column moved the camera to %d/%d, want the clamp %d",
			tu.pan, tu.panTo, hi)
	}
	testutil.NoMsg(t, got)
}

// TestPanFocusAgreesWithThePanRow: after a pan the PAN row and the focus name
// the same column, whether the focus was sent from the keyboard or the wheel.
func TestPanFocusAgreesWithThePanRow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		start string
		steps int
		row   string
		id    string
	}{
		{"right from the first", "w1p1", 1, "PAN 2/5", "w1p2"},
		{"right twice", "w1p1", 2, "PAN 3/5", "w1p3"},
		{"left from the third", "w1p3", -1, "PAN 2/5", "w1p2"},
	} {
		tu, got := panFocusTUI(t, tc.start)
		step := 1
		if tc.steps < 0 {
			step = -1
		}
		n := tc.steps * step
		if n < 0 {
			n = -n
		}
		for i := 0; i < n; i++ {
			tu.panColumn(step)
			landPan(tu)
			// Each step focuses the column it lands on, so the request walks
			// with the camera.
			want := tu.stripOrder[tu.panColumnIndex()]
			oneFocus(t, got, want)
		}
		if row := tu.panInfo(); row != tc.row {
			t.Fatalf("%s: the PAN row reads %q, want %q", tc.name, row, tc.row)
		}
		if id := tu.stripOrder[tu.panColumnIndex()]; id != tc.id {
			t.Fatalf("%s: the PAN row names %s, want %s", tc.name, id, tc.id)
		}
	}
}

// TestPanFocusFollowsTheWheelOurOwnRow: a wheel notch focuses the column it
// lands on, by the same path as the pan key, and sends no key frame to a pane.
func TestPanFocusFollowsTheWheelOurOwnRow(t *testing.T) {
	t.Parallel()
	tu, got := panFocusTUI(t, "w1p1")
	r := tu.snap.Panes[0].Rect
	// 67 is the horizontal wheel right.
	feed(tu, fmt.Sprintf("\x1b[<67;%d;%dM", r.X+2, r.Y+2))
	landPan(tu)
	if row := tu.panInfo(); row != "PAN 2/5" {
		t.Fatalf("the PAN row reads %q after a wheel notch right, want PAN 2/5", row)
	}
	oneFocus(t, got, "w1p2")
}

// TestPanFocusAnswerLandsWithoutASecondEase: the snapshot that answers a pan's
// focus request names the column the camera has already come to rest on, so
// focus follow sets the same target and the ease is not restarted. If the two
// rules disagreed the camera would ease a second time.
func TestPanFocusAnswerLandsWithoutASecondEase(t *testing.T) {
	t.Parallel()
	tu, got := panFocusTUI(t, "w1p1")
	step := cameraStep(tu, "w1p2")
	tu.panColumn(1)
	landPan(tu)
	oneFocus(t, got, "w1p2")
	if tu.pan != step || tu.panTo != step {
		t.Fatalf("the pan came to rest at %d/%d, want %d", tu.pan, tu.panTo, step)
	}
	from, at := tu.panFrom, tu.panAt
	// The server answers the focus request with a snapshot naming the pane the
	// camera landed on.
	tu.apply(wire.Msg{Type: "snapshot", Snap: focusedSnap("w1p2")})
	if tu.panTo != step {
		t.Fatalf("the answering snapshot moved the target to %d, want the %d the pan landed on",
			tu.panTo, step)
	}
	if tu.panEasing() {
		t.Fatalf("the answering snapshot started a second ease: %d/%d", tu.pan, tu.panTo)
	}
	if tu.panFrom != from || !tu.panAt.Equal(at) {
		t.Fatalf("the answering snapshot restarted the ease clock: %d/%v, want %d/%v",
			tu.panFrom, tu.panAt, from, at)
	}
	// The answering snapshot focuses the column the pan already landed on, so
	// the pan's own focus and the focus follow agree and nothing is re-sent.
	testutil.NoMsg(t, got)
}

// shareTUI is a scroll mode five column client at a column share, focused on
// the named pane, over a real net.Pipe so a test can read the focus requests a
// pan sends and answer them the way the server does.
func shareTUI(t *testing.T, share int, focus string) (*tui, chan wire.Msg) {
	t.Helper()
	tu, got := scrollPointerTUI(t)
	tu.apply(wire.Msg{Type: "snapshot", Snap: shareSnap(100, 30, 0, share, camIDs...)})
	// The focus the fixture opens on, landed before the test starts.
	answer := shareSnap(100, 30, 0, share, camIDs...)
	answer.Focus = focus
	tu.apply(wire.Msg{Type: "snapshot", Snap: answer})
	landPan(tu)
	return tu, got
}

// answerFocus is the server's answer to a pan's focus request: the snapshot
// naming the pane the pan focused, applied the way a live client sees it.
func answerFocus(tu *tui, share int, focus string) {
	snap := shareSnap(100, 30, 0, share, camIDs...)
	snap.Focus = focus
	tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
	landPan(tu)
}

// panPark is the offset a column parks at: its box left edge on the view's left
// edge, clamped so the strip does not open a blank column at either end.
func panPark(tu *tui, id string) int {
	area := viewArea(tu.snap)
	return layout.StripPan(layout.BoxRect(tu.strip[id], 1).X-area.X, tu.stripTotal, area.W)
}

// TestPanAtShare50ParksColumnAtTheLeftEdge: at scroll-size 50 two columns fit in
// the view. A pan-right from the first column parks the second column at the
// view's left edge, the answering snapshot does not move the camera back, and
// the PAN row reads the column the camera landed on.
func TestPanAtShare50ParksColumnAtTheLeftEdge(t *testing.T) {
	t.Parallel()
	for _, share := range []int{50, 33} {
		tu, got := shareTUI(t, share, "w1p1")
		area := viewArea(tu.snap)
		want := panPark(tu, "w1p2")
		if want <= 0 {
			t.Fatalf("share %d: the fixture does not pan at all: park %d", share, want)
		}
		tu.panColumn(1)
		oneFocus(t, got, "w1p2")
		landPan(tu)
		if tu.panTo != want || tu.pan != want {
			t.Fatalf("share %d: a pan-right parked the camera at %d/%d, want %d",
				share, tu.pan, tu.panTo, want)
		}
		col := layout.BoxRect(tu.strip["w1p2"], 1)
		if got := col.X - tu.pan; got != area.X {
			t.Fatalf("share %d: the column sits at %d, want the view's left edge %d",
				share, got, area.X)
		}
		// The server answers the focus request with the snapshot it sends. The
		// camera must not move: the pan and the focus rule park one place.
		answerFocus(tu, share, "w1p2")
		if tu.panTo != want || tu.pan != want || tu.panEasing() {
			t.Fatalf("share %d: the answering snapshot moved the camera to %d/%d, want %d at rest",
				share, tu.pan, tu.panTo, want)
		}
		if row := tu.panInfo(); row != "PAN 2/5" {
			t.Fatalf("share %d: the PAN row reads %q, want PAN 2/5", share, row)
		}
	}
}

// TestPanWalkAtShare50: five pan-rights at scroll-size 50 walk the columns 1 to
// 5, each press landing on the next column with the answering snapshot leaving
// the camera where it is, and five pan-lefts walk back to the first. A press
// past the last column at the strip clamp still advances the focus, so the walk
// reaches the last column even when two of them share one offset.
func TestPanWalkAtShare50(t *testing.T) {
	t.Parallel()
	tu, got := shareTUI(t, 50, "w1p1")
	walk := func(step int, want []string) {
		for _, id := range want {
			tu.panColumn(step)
			oneFocus(t, got, id)
			landPan(tu)
			answerFocus(tu, 50, id)
			if want := panPark(tu, id); tu.pan != want || tu.panTo != want {
				t.Fatalf("the walk rested at %d/%d on %s, want %d", tu.pan, tu.panTo, id, want)
			}
			if row := tu.panInfo(); row != "PAN "+fmt.Sprintf("%d/5", indexOf(camIDs, id)+1) {
				t.Fatalf("the PAN row reads %q on %s", row, id)
			}
		}
	}
	walk(1, []string{"w1p2", "w1p3", "w1p4", "w1p5"})
	// A fifth pan-right at the last column cannot move the column and asks for
	// nothing.
	tu.panColumn(1)
	if row := tu.panInfo(); row != "PAN 5/5" {
		t.Fatalf("a pan-right at the last column read %q, want PAN 5/5", row)
	}
	testutil.NoMsg(t, got)
	walk(-1, []string{"w1p4", "w1p3", "w1p2", "w1p1"})
	// At the first column a pan-left cannot move and asks for nothing.
	tu.panColumn(-1)
	if row := tu.panInfo(); row != "PAN 1/5" {
		t.Fatalf("a pan-left at the first column read %q, want PAN 1/5", row)
	}
	testutil.NoMsg(t, got)
}

// TestPanAtShare100Unchanged: at the default share nothing about the pan or the
// focus follow changes: one column fills the view and a step parks the next
// column at the left edge.
func TestPanAtShare100Unchanged(t *testing.T) {
	t.Parallel()
	tu, got := shareTUI(t, 100, "w1p1")
	step := cameraStep(tu, "w1p1")
	for i, id := range camIDs[1:4] {
		tu.panColumn(1)
		oneFocus(t, got, id)
		landPan(tu)
		answerFocus(tu, 100, id)
		want := (i + 1) * step
		if tu.pan != want || tu.panTo != want || tu.panEasing() {
			t.Fatalf("at share 100 the step to %s rested at %d/%d, want %d at rest",
				id, tu.pan, tu.panTo, want)
		}
		if row := tu.panInfo(); row != fmt.Sprintf("PAN %d/5", i+2) {
			t.Fatalf("at share 100 the PAN row reads %q on %s", row, id)
		}
	}
}

// TestNarrowStripNeverPans: a strip the view holds whole has nothing off screen
// to park, so a focus anywhere leaves the camera at 0 and a pan sends nothing.
func TestNarrowStripNeverPans(t *testing.T) {
	t.Parallel()
	area := layout.PaneAreaForWithTabBar(100, 30, 0)
	ids := []string{"w1p1", "w1p2"}
	s := layout.NewStrip(ids, area.W, 25)
	if layout.StripWidth(s, s.Gap) > area.W {
		t.Fatalf("the fixture strip is wider than the view, so it is not the narrow case")
	}
	mk := func(focus string) *wire.Snapshot {
		raw := map[string]layout.Rect{}
		layout.StripRects(s, area, s.Gap, 0, raw)
		snap := &wire.Snapshot{Cols: 100, Rows: 30, Rail: 0, Focus: focus, Scroll: true}
		for _, id := range ids {
			snap.Panes = append(snap.Panes, wire.PaneInfo{ID: id, Rect: raw[id]})
		}
		return snap
	}
	tu, got := scrollPointerTUI(t)
	tu.apply(wire.Msg{Type: "snapshot", Snap: mk("w1p1")})
	for _, id := range ids {
		tu.apply(wire.Msg{Type: "snapshot", Snap: mk(id)})
		landPan(tu)
		if tu.pan != 0 || tu.panTo != 0 {
			t.Fatalf("a strip inside the view parked the camera at %d/%d for %s",
				tu.pan, tu.panTo, id)
		}
	}
	// A pan on a strip the view holds whole moves nothing and asks the session
	// for nothing, in either direction.
	for _, step := range []int{1, -1} {
		tu.panColumn(step)
		landPan(tu)
		if tu.pan != 0 || tu.panTo != 0 {
			t.Fatalf("a pan %d on a strip inside the view moved the camera to %d/%d",
				step, tu.pan, tu.panTo)
		}
	}
	testutil.NoMsg(t, got)
}

// TestRailClickParksTheColumnAtShare50: at scroll-size 50 a rail click answers
// with a snapshot naming another column, and the focus rule parks that column at
// the view's left edge, the same place a pan would land it.
func TestRailClickParksTheColumnAtShare50(t *testing.T) {
	t.Parallel()
	tu, _ := shareTUI(t, 50, "w1p1")
	for _, id := range []string{"w1p3", "w1p2", "w1p5"} {
		answerFocus(tu, 50, id)
		want := panPark(tu, id)
		if tu.pan != want || tu.panTo != want {
			t.Fatalf("a rail click on %s parked the camera at %d/%d, want %d",
				id, tu.pan, tu.panTo, want)
		}
		col := layout.BoxRect(tu.strip[id], 1)
		area := viewArea(tu.snap)
		// The column is wholly inside the view, and sits on the left edge
		// unless the strip clamp stopped the park short, the way it does at the
		// far end where no blank column may show.
		if left, right := col.X-tu.pan, col.X-tu.pan+col.W; left < area.X || right > area.X+area.W {
			t.Fatalf("a rail click on %s left its column at %d..%d, outside the view %d..%d (pan %d)",
				id, left, right, area.X, area.X+area.W, tu.pan)
		}
		if want != layout.StripPan(1<<20, tu.stripTotal, area.W) {
			if got := col.X - tu.pan; got != area.X {
				t.Fatalf("a rail click on %s left its column at %d, want the view's left edge %d",
					id, got, area.X)
			}
		}
	}
}

// indexOf is a pane's place in a fixed list of ids, or -1.
func indexOf(ids []string, id string) int {
	for i, x := range ids {
		if x == id {
			return i
		}
	}
	return -1
}
