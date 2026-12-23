package client

import (
	"bytes"
	"math"
	"net"
	"strings"
	"testing"
	"time"

	"dm/internal/layout"
	"dm/internal/theme"
	"dm/internal/transport"
	"dm/internal/vt"
	"dm/internal/wire"
)

// gripScrollSnap is a two-pane window in a row, sent the way the server sends a
// scroll mode window: the root stays the split tree, and the rects come from the
// strip. A tree pad still exists geometrically, so only the scroll flag keeps a
// grip and a drag off it. That is what makes the pair of tests bite: the same
// point is a divider in one snapshot and not in the other.
func gripScrollSnap(cols, rows, rail int, scroll bool) *wire.Snapshot {
	root := &layout.Node{
		Dir: "row", Sizes: []float64{0.5, 0.5},
		Kids: []*layout.Node{{Pane: "w1p1"}, {Pane: "w1p2"}},
	}
	area := layout.PaneAreaForWithTabBar(cols, rows, rail)
	snap := &wire.Snapshot{
		Session: "x", Workspace: "main",
		Windows: []wire.WindowInfo{{ID: "w1", Name: "one", Scroll: scroll}},
		Cols:    cols, Rows: rows, Rail: rail, Root: root, Focus: "w1p1", Scroll: scroll,
	}
	rects := map[string]layout.Rect{}
	if scroll {
		s := layout.NewStrip([]string{"w1p1", "w1p2"}, area.W)
		layout.StripRects(s, area, s.Gap, 0, rects)
	} else {
		layout.Layout(root, area, 0, rects)
	}
	for _, id := range []string{"w1p1", "w1p2"} {
		snap.Panes = append(snap.Panes, wire.PaneInfo{ID: id, Rect: rects[id]})
	}
	snap.All = []wire.AllPane{
		{ID: "w1p1", Name: "alpha", Workspace: "s1", WorkspaceName: "main",
			Window: "w1", WindowName: "one", Focus: true, WorkspaceActive: true,
			WindowActive: true, WindowUnfolded: true, WorkspaceUnfolded: true},
		{ID: "w1p2", Name: "beta", Workspace: "s1", WorkspaceName: "main",
			Window: "w1", WindowName: "one", WorkspaceActive: true,
			WindowActive: true, WindowUnfolded: true, WorkspaceUnfolded: true},
	}
	return snap
}

// gripTestTUI is a frame fixture over a two-pane window plus the reader for
// every message the client sends, so a divider drag's ratio can be read back.
type gripTestTUI struct {
	*frameTUI
	sent chan wire.Msg
}

// drained reads every message the client sent until the wire goes quiet.
func (g *gripTestTUI) drained(t *testing.T) []wire.Msg {
	t.Helper()
	var out []wire.Msg
	for {
		select {
		case m, ok := <-g.sent:
			if !ok {
				return out
			}
			out = append(out, m)
		case <-time.After(50 * time.Millisecond):
			return out
		}
	}
}

// gripFrameTUI builds the fixture in scroll mode or in the split tree, with the
// camera applied the way a live snapshot apply does and a real conn so a
// divider drag has somewhere to send its ratio.
func gripFrameTUI(t *testing.T, scroll bool) *gripTestTUI {
	t.Helper()
	snap := gripScrollSnap(100, 30, 0, scroll)
	out := &bytes.Buffer{}
	tu := &tui{vts: map[string]*vt.Term{}, out: out, glyphs: theme.GlyphNerd}
	a, b := net.Pipe()
	t.Cleanup(func() {
		_ = a.Close()
		_ = b.Close()
	})
	tu.conn = &transport.Conn{Conn: a}
	sent := make(chan wire.Msg, 16)
	go func() {
		for {
			m, err := wire.ReadMsg(b)
			if err != nil {
				close(sent)
				return
			}
			sent <- m
		}
	}()
	tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
	for _, p := range snap.Panes {
		if p.Rect.W < 1 || p.Rect.H < 1 {
			continue
		}
		term := vt.NewTerm(p.Rect.W, p.Rect.H)
		term.Write([]byte("\x1b[?25l\x1b[1;1HPANE-" + p.ID))
		tu.vts[p.ID] = term
	}
	return &gripTestTUI{frameTUI: &frameTUI{tui: tu, snap: snap, out: out}, sent: sent}
}

// treePadPoint is a zero-based cell on the pad between the two panes of the
// split tree, the cell a grip and a divider drag live on.
func treePadPoint(t *testing.T, snap *wire.Snapshot) (int, int) {
	t.Helper()
	boxes := layout.ChildBoxRects(snap.Root, layout.PaneAreaForWithTabBar(snap.Cols, snap.Rows, snap.Rail))
	p := layout.PadRect(snap.Root, boxes, 0)
	if p.W <= 0 || p.H <= 0 {
		t.Fatalf("the fixture has no pad between its panes: %+v", p)
	}
	return p.X, p.Y + p.H/2
}

// TestScrollModeDrawsNoGrip pins the first rule: no midpoint glyph on any
// divider while scroll mode is on, and the grip comes back the moment the flag
// goes off.
func TestScrollModeDrawsNoGrip(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	grip := theme.DefaultTheme().Glyphs.Grip

	scroll := gripFrameTUI(t, true)
	if frame := scroll.frame(); strings.Contains(frame, grip) {
		t.Fatalf("scroll mode painted a grip glyph %q: %q", grip, frame)
	}
	tiled := gripFrameTUI(t, false)
	if frame := tiled.frame(); !strings.Contains(frame, grip) {
		t.Fatalf("tiled mode painted no grip glyph %q: %q", grip, frame)
	}

	// Leaving scroll mode on the live client puts the grip back: the same
	// snapshot, the flag flipped, one more frame.
	scroll.frame()
	back := gripScrollSnap(100, 30, 0, false)
	scroll.tui.apply(wire.Msg{Type: "snapshot", Snap: back})
	scroll.snap = back
	if frame := scroll.frame(); !strings.Contains(frame, grip) {
		t.Fatalf("leaving scroll mode painted no grip glyph %q: %q", grip, frame)
	}
}

// TestScrollModeRefusesDividerDrag pins the third rule: a left press on the
// tree pad is not a drag while scroll mode is on, so it falls through to the
// pane under the pointer, and the same point still drags in the split tree.
func TestScrollModeRefusesDividerDrag(t *testing.T) {
	t.Parallel()
	tiled := gripFrameTUI(t, false)
	x, y := treePadPoint(t, tiled.snap)
	if _, ok := dragPress(tiled.snap, x, y); !ok {
		t.Fatalf("the pad at %d,%d is not a drag target in the split tree", x, y)
	}

	scroll := gripFrameTUI(t, true)
	if ds, ok := dragPress(scroll.snap, x, y); ok {
		t.Fatalf("scroll mode took a divider drag at %d,%d: %+v", x, y, ds)
	}
	// The press is not swallowed: one-based cell on the pad, and it lands as an
	// ordinary click on the pane under the pointer instead of starting a drag.
	scroll.tui.handleMouse(mouseEvent{btn: 0, x: x + 1, y: y + 1})
	if scroll.tui.dragging {
		t.Fatal("a press on a former divider started a drag in scroll mode")
	}
	// The same press in the split tree does start a drag.
	tiled.tui.handleMouse(mouseEvent{btn: 0, x: x + 1, y: y + 1})
	if !tiled.tui.dragging {
		t.Fatal("a press on the pad in the split tree started no drag")
	}
}

// TestScrollModeSetsNoPadHover pins the second rule: no pad zone in scroll
// mode, so the resize hint never shows and no heavy divider is painted over a
// column border. The split tree lights the zone on the same point, and the
// zone and the hint come back when the flag goes off.
func TestScrollModeSetsNoPadHover(t *testing.T) {
	t.Setenv("DM_NERD", "0")
	tiled := gripFrameTUI(t, false)
	x, y := treePadPoint(t, tiled.snap)

	tiled.tui.handleMouse(mouseEvent{btn: 35, x: x + 1, y: y + 1})
	if tiled.tui.padZone == (layout.Rect{}) || tiled.tui.padAxis == "" {
		t.Fatal("the split tree lit no pad zone on the pad")
	}
	if got := tiled.tui.barInfo(); got != "drag to resize" {
		t.Fatalf("the split tree's pad hint = %q, want the resize hint", got)
	}

	scroll := gripFrameTUI(t, true)
	scroll.frame()
	scroll.tui.handleMouse(mouseEvent{btn: 35, x: x + 1, y: y + 1})
	if scroll.tui.padZone != (layout.Rect{}) || scroll.tui.padAxis != "" {
		t.Fatalf("scroll mode lit a pad zone %+v axis %q", scroll.tui.padZone, scroll.tui.padAxis)
	}
	if got := scroll.tui.barInfo(); strings.Contains(got, "drag to resize") {
		t.Fatalf("scroll mode showed the resize hint: %q", got)
	}
	// No heavy divider painted over the column border.
	frame := scroll.frame()
	for _, glyph := range []string{"━", "┃"} {
		if strings.Contains(frame, glyph) {
			t.Fatalf("scroll mode hover painted a heavy divider %q: %q", glyph, frame)
		}
	}

	// Leaving scroll mode, on the same pointer cell, lights the zone again.
	back := gripScrollSnap(100, 30, 0, false)
	scroll.tui.apply(wire.Msg{Type: "snapshot", Snap: back})
	scroll.snap = back
	scroll.tui.handleMouse(mouseEvent{btn: 35, x: x + 1, y: y + 1})
	if scroll.tui.padZone == (layout.Rect{}) {
		t.Fatal("leaving scroll mode lit no pad zone on the pad")
	}
	if got := scroll.tui.barInfo(); got != "drag to resize" {
		t.Fatalf("after leaving scroll mode the pad hint = %q, want the resize hint", got)
	}
}

// TestTiledSplitDragStillResizes keeps the mux's own resize path intact: the
// same press that scroll mode refuses still sends the share a pointer asks for
// in the split tree.
func TestTiledSplitDragStillResizes(t *testing.T) {
	t.Parallel()
	tiled := gripFrameTUI(t, false)
	x, y := treePadPoint(t, tiled.snap)
	tiled.tui.handleMouse(mouseEvent{btn: 0, x: x + 1, y: y + 1})
	if !tiled.tui.dragging {
		t.Fatal("a press on the pad started no drag in the split tree")
	}
	ds, ok := dragPress(tiled.snap, x, y)
	if !ok {
		t.Fatal("the pad is no drag target")
	}
	if ds.first == "" || ds.second == "" || ds.axis != "row" {
		t.Fatalf("the drag resolved to %+v, want the row split of the two panes", ds)
	}
	// The release ends the drag and forces the final ratio through, so the
	// resize still lands on the wire exactly as it did before scroll mode.
	rel := x + 9
	tiled.tui.handleMouse(mouseEvent{btn: 0, release: true, x: rel + 1, y: y + 1})
	if tiled.tui.dragging {
		t.Fatal("the release did not end the drag")
	}
	want := float64(rel-ds.rect.X) / float64(ds.rect.W)
	var resized bool
	for _, m := range tiled.drained(t) {
		if m.Action != "resize-split" {
			t.Fatalf("the split drag sent %+v, want only resize-split", m)
		}
		if m.Target != ds.first || m.Other != ds.second {
			t.Fatalf("the split drag sent %+v, want the drag's own pair %s/%s", m, ds.first, ds.second)
		}
		if math.Abs(m.Ratio-want) < 1e-9 {
			resized = true
		}
	}
	if !resized {
		t.Fatalf("no resize-split carried the ratio %v the pointer asked for", want)
	}
}

// TestScrollModeSteadyFrameWritesNothing pins the damage path in the mode that
// changed: an unchanged scroll mode picture costs one whole repaint and then
// nothing.
func TestScrollModeSteadyFrameWritesNothing(t *testing.T) {
	t.Parallel()
	f := gripFrameTUI(t, true)
	first := f.frame()
	if first == "" {
		t.Fatal("the first scroll mode frame wrote nothing")
	}
	if !strings.Contains(first, "\x1b[2J") {
		t.Fatalf("the first scroll mode frame is not a whole repaint: %q", first)
	}
	if got := f.frame(); got != "" {
		t.Fatalf("a steady scroll mode frame wrote %d bytes: %q", len(got), got)
	}
	// A hover over a former divider changes nothing either: no zone lights, so
	// no frame.
	x, y := treePadPoint(t, f.snap)
	f.tui.handleMouse(mouseEvent{btn: 35, x: x + 1, y: y + 1})
	if got := f.frame(); got != "" {
		t.Fatalf("a hover over a former divider wrote %d bytes: %q", len(got), got)
	}
}

// TestScrollModeKeepsRailGrip pins rule four for the one grip that is not a
// pane divider: the rail's own grab strip still lights its zone and still
// starts a rail drag while scroll mode is on. Only a split divider is gone.
func TestScrollModeKeepsRailGrip(t *testing.T) {
	t.Parallel()
	snap := gripScrollSnap(100, 30, 20, true)
	out := &bytes.Buffer{}
	tu := &tui{vts: map[string]*vt.Term{}, out: out, glyphs: theme.GlyphNerd}
	a, b := net.Pipe()
	t.Cleanup(func() {
		_ = a.Close()
		_ = b.Close()
	})
	tu.conn = &transport.Conn{Conn: a}
	go func() {
		for {
			if _, err := wire.ReadMsg(b); err != nil {
				return
			}
		}
	}()
	tu.apply(wire.Msg{Type: "snapshot", Snap: snap})
	if !snap.Scroll {
		t.Fatal("the fixture is not in scroll mode")
	}
	// Zero-based the rail's grab strip is column 19; one-based the pointer
	// cell is 20.
	tu.handleMouse(mouseEvent{btn: 35, x: 20, y: 5})
	if tu.padAxis != railPadAxis {
		t.Fatalf("scroll mode took the rail grip for axis %q, want %q", tu.padAxis, railPadAxis)
	}
	// The status bar keeps showing the pan position in scroll mode, so the hint
	// word is not what proves the zone: the zone rect is. The rail's grab strip
	// still lights, and the heavy rail line it paints still paints.
	if tu.padZone == (layout.Rect{}) {
		t.Fatal("the rail grip lit no zone in scroll mode")
	}
	// Off the grip the zone clears again.
	tu.handleMouse(mouseEvent{btn: 35, x: 40, y: 5})
	if tu.padZone != (layout.Rect{}) {
		t.Fatalf("the rail grip zone survived leaving it: %+v", tu.padZone)
	}
	tu.handleMouse(mouseEvent{btn: 0, x: 20, y: 5})
	if !tu.railDragging {
		t.Fatal("scroll mode refused the rail grip drag")
	}
	if tu.dragging {
		t.Fatal("the rail grip drag borrowed the split drag in scroll mode")
	}
}
