package client

// The shelf float's chip strip mirrors the rail's shelf groups: one chip per
// member of an unfolded group, one chip per folded group, and a dim bar opening
// every group.

import (
	"bytes"
	"strings"
	"testing"

	"dm/internal/cells"
	"dm/internal/layout"
	"dm/internal/rail"
	"dm/internal/segment"
	"dm/internal/testutil"
	"dm/internal/wire"
)

// groupStripTUI is the switcher fixture with four panes set aside: two in the
// default group and two in sin, which starts folded.
func groupStripTUI(t *testing.T) (*tui, chan wire.Msg) {
	t.Helper()
	tui, got := switcherTUI(t)
	tui.snap.Panes = append(tui.snap.Panes,
		wire.PaneInfo{ID: "w1p7", Name: "dev-a", Status: "working", Shelf: true},
		wire.PaneInfo{ID: "w1p8", Name: "dev-b", Status: "idle", Shelf: true},
		wire.PaneInfo{ID: "w1p9", Name: "sin-a", Status: "working", Shelf: true, Group: "sin"},
		wire.PaneInfo{ID: "w1p10", Name: "sin-b", Status: "idle", Shelf: true, Group: "sin"},
	)
	tui.snap.ShelfActive = 0
	tui.snap.ShelfGroupFolded = map[string]bool{"sin": true}
	return tui, got
}

// openGroupStrip opens the shelf float and takes the summon frames off the wire,
// so a later assertion sees only what the press under test sent.
func openGroupStrip(t *testing.T) (*tui, chan wire.Msg) {
	t.Helper()
	tui, got := groupStripTUI(t)
	feed(tui, "\x02F")
	drainSummon(t, tui, got)
	return tui, got
}

// stripText is a run set's text, escapes aside.
func stripText(segs []segment.Seg) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.Text)
	}
	return b.String()
}

// stripBars counts the group bars a run set paints.
func stripBars(t *testing.T, tui *tui, segs []segment.Seg) int {
	t.Helper()
	th, set := tui.theme(), tui.glyphSet()
	return strings.Count(stripText(segs), th.Glyphs.For(set).DividerCol)
}

// chipText is the text one chip paints. A chip is whole runs, so a run that
// reaches outside the span is never part of it.
func chipText(segs []segment.Seg, c shelfChip) string {
	var b strings.Builder
	col := 0
	for _, s := range segs {
		n := cells.Cells(s.Text)
		if col >= c.lo && col+n <= c.hi {
			b.WriteString(s.Text)
		}
		col += n
	}
	return b.String()
}

// chipRuns is the runs one chip paints, so a test can read its ground.
func chipRuns(segs []segment.Seg, c shelfChip) []segment.Seg {
	var out []segment.Seg
	col := 0
	for _, s := range segs {
		n := cells.Cells(s.Text)
		if col >= c.lo && col+n <= c.hi {
			out = append(out, s)
		}
		col += n
	}
	return out
}

// barCell is the zero-based cell of the n-th group bar a run set paints, and the
// bar's own colour.
func barCell(segs []segment.Seg, glyph string, n int) (int, segment.Seg, bool) {
	col, seen := 0, 0
	for _, s := range segs {
		if i := strings.Index(s.Text, glyph); i >= 0 {
			if seen == n {
				return col + cells.Cells(s.Text[:i]), s, true
			}
			seen++
		}
		col += cells.Cells(s.Text)
	}
	return 0, segment.Seg{}, false
}

// TestShelfStripFoldsAGroupToOneChip proves a shelf of four members in two groups
// with sin folded draws three chips and a bar per group: the two default members
// one chip each, and sin one chip carrying its caret, its name and its count the
// way the rail's subheader does.
func TestShelfStripFoldsAGroupToOneChip(t *testing.T) {
	t.Parallel()
	tui, _ := openGroupStrip(t)
	th, set := tui.theme(), tui.glyphSet()
	segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)

	if len(chips) != 3 {
		t.Fatalf("chips = %+v, want three: two default members and the folded sin group", chips)
	}
	if got := stripBars(t, tui, segs); got != 2 {
		t.Fatalf("bars = %d, want one opening each group: %q", got, stripText(segs))
	}
	if chips[0].isGroup || chips[0].id != "w1p7" {
		t.Fatalf("first chip = %+v, want dev-a", chips[0])
	}
	if chips[1].isGroup || chips[1].id != "w1p8" {
		t.Fatalf("second chip = %+v, want dev-b", chips[1])
	}
	if !chips[2].isGroup || chips[2].group != "sin" {
		t.Fatalf("third chip = %+v, want one chip for the folded sin group", chips[2])
	}
	want := th.Glyphs.For(set).FoldClosed + " sin (2)"
	if got := chipText(segs, chips[2]); got != want {
		t.Fatalf("the folded chip paints %q, want %q", got, want)
	}
	// The folded group keeps a member each: the strip names it once, and the
	// float's header still counts all four.
	if strings.Contains(stripText(segs), "sin-a") || strings.Contains(stripText(segs), "sin-b") {
		t.Fatalf("strip = %q, want no member chip for a folded group", stripText(segs))
	}
	if !strings.Contains(tui.shelf.float.Title, "4") {
		t.Fatalf("title = %q, want the member total", tui.shelf.float.Title)
	}
}

// TestShelfStripBarIsDimAndAnswersNoPress proves the bar opening a group takes
// the row's own ground and no hit: a press there folds nothing and selects
// nothing.
func TestShelfStripBarIsDimAndAnswersNoPress(t *testing.T) {
	t.Parallel()
	tui, got := openGroupStrip(t)
	th, set := tui.theme(), tui.glyphSet()
	glyph := th.Glyphs.For(set).DividerCol
	segs, _ := tui.shelfStrip(tui.shelf.float.Rect.W)
	col, bar, ok := barCell(segs, glyph, 1)
	if !ok {
		t.Fatalf("strip = %q, want a bar opening the sin group", stripText(segs))
	}
	if bar.BG != th.Palette.RailBG {
		t.Fatalf("bar ground = %v, want the strip's own ground %v", bar.BG, th.Palette.RailBG)
	}
	if bar.Bold {
		t.Fatal("the bar carries weight, want a dim run")
	}
	r := tui.shelf.float.Rect
	tui.handleMouse(mouseEvent{btn: 0, x: r.X + col + 1, y: r.Y + 1})
	tui.handleMouse(mouseEvent{btn: 0, release: true, x: r.X + col + 1, y: r.Y + 1})
	testutil.NoMsg(t, got)
	if tui.shelf == nil || tui.shelf.active != "w1p7" {
		t.Fatalf("a press on the bar left shelf %v, want it up on the same member", tui.shelf)
	}
}

// TestShelfStripGroupChipFoldsOnlyThatGroup proves a press on the sin chip sends
// one toggle-fold for shelfgroup:sin, moves no focus and leaves the float up.
func TestShelfStripGroupChipFoldsOnlyThatGroup(t *testing.T) {
	t.Parallel()
	tui, got := openGroupStrip(t)
	_, chips := tui.shelfStrip(tui.shelf.float.Rect.W)
	var sin *shelfChip
	for i := range chips {
		if chips[i].isGroup && chips[i].group == "sin" {
			sin = &chips[i]
		}
	}
	if sin == nil {
		t.Fatalf("chips = %+v, want one for the folded sin group", chips)
	}
	r := tui.shelf.float.Rect
	tui.handleMouse(mouseEvent{btn: 0, x: r.X + sin.lo + 1, y: r.Y + 1})
	m := nextMsg(t, got)
	if m.Type != "req" || m.Action != "toggle-fold" || m.Target != wire.ShelfGroupTarget("sin") {
		t.Fatalf("a press on the sin chip sent %+v, want toggle-fold shelfgroup:sin", m)
	}
	tui.handleMouse(mouseEvent{btn: 0, release: true, x: r.X + sin.lo + 1, y: r.Y + 1})
	testutil.NoMsg(t, got)
	if tui.shelf == nil || tui.mode != "shelf" {
		t.Fatalf("the group press left shelf %v in mode %q, want the float up", tui.shelf, tui.mode)
	}
	if tui.shelf.active != "w1p7" {
		t.Fatalf("the group press moved the member to %q, want the same one", tui.shelf.active)
	}
}

// TestShelfStripUnfoldedGroupDrawsItsMembers proves that unfolding sin draws all
// four members as chips, with a bar opening each group, in the rail's order.
func TestShelfStripUnfoldedGroupDrawsItsMembers(t *testing.T) {
	t.Parallel()
	tui, _ := openGroupStrip(t)
	tui.snap.ShelfGroupFolded = map[string]bool{"sin": false} // the operator opened sin
	segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)

	if len(chips) != 4 {
		t.Fatalf("chips = %+v, want one per member", chips)
	}
	want := []string{"w1p7", "w1p8", "w1p9", "w1p10"}
	for i, id := range want {
		if chips[i].isGroup || chips[i].id != id {
			t.Fatalf("chip %d = %+v, want member %s in the rail's order", i, chips[i], id)
		}
	}
	if got := stripBars(t, tui, segs); got != 2 {
		t.Fatalf("bars = %d, want one opening each group: %q", got, stripText(segs))
	}
	if txt := chipText(segs, chips[2]); !strings.Contains(txt, "sin-a") {
		t.Fatalf("the third chip paints %q, want sin-a", txt)
	}
}

// TestShelfStripFoldedGroupKeepsTheActiveMember proves the member the body shows
// stays active when its group folds: its chip is gone, the group chip carries
// the active mark, and the body still paints it.
func TestShelfStripFoldedGroupKeepsTheActiveMember(t *testing.T) {
	t.Parallel()
	tui, got := groupStripTUI(t)
	tui.snap.ShelfActive = 2 // sin-a, the first member of the folded group
	feed(tui, "\x02F")
	// The summon names the active member, which is inside the folded group.
	if m := nextMsg(t, got); m.Type != "resize" || m.Target != "w1p9" {
		t.Fatalf("first summon frame = %+v, want a resize for w1p9", m)
	}
	if m := nextMsg(t, got); m.Type != "req" || m.Action != "screen" || m.Target != "w1p9" {
		t.Fatalf("second summon frame = %+v, want a screen request for w1p9", m)
	}
	if tui.shelf.active != "w1p9" {
		t.Fatalf("active member = %q, want sin-a", tui.shelf.active)
	}
	th := tui.theme()
	segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)
	var group *shelfChip
	for i := range chips {
		if chips[i].isGroup {
			group = &chips[i]
		}
		if chips[i].id == "w1p9" {
			t.Fatalf("chips = %+v, want no member chip inside the folded group", chips)
		}
	}
	if group == nil || group.group != "sin" || !group.active {
		t.Fatalf("group chip = %+v, want the sin chip carrying the active mark", group)
	}
	focus := false
	for _, s := range chipRuns(segs, *group) {
		if s.BG == th.Palette.RailFocusBG {
			focus = true
		}
	}
	if !focus {
		t.Fatalf("the sin chip = %+v, want the focus ground", chipRuns(segs, *group))
	}

	// The body still paints the member the group folded away.
	tui.vts["w1p9"] = testutil.TestVT(t, tui.shelf.cols, tui.shelf.rows, "sin-a on screen")
	var buf bytes.Buffer
	tui.shelfPaint()(&buf, layout.Rect{X: 2, Y: 3, W: tui.shelf.cols, H: tui.shelf.rows + 1})
	if !strings.Contains(buf.String(), "sin-a on screen") {
		t.Fatalf("the shelf painted %q, want the active member's screen", buf.String())
	}
}

// TestShelfStripElidesKeepingTheActiveChip proves a strip too wide for the box
// drops whole chips and ends with the elision mark, and that a cut which would
// drop the active chip paints the mark, the elision mark and the active chip
// alone instead.
func TestShelfStripElidesKeepingTheActiveChip(t *testing.T) {
	t.Parallel()
	tui, _ := openGroupStrip(t)
	tui.snap.ShelfGroupFolded = map[string]bool{"sin": false}
	tui.shelf.active = "w1p10" // sin-b, the last chip on the strip
	mark := tui.theme().Glyphs.ElideMark()

	wide, wideChips := tui.shelfStrip(tui.shelf.float.Rect.W)
	if len(wideChips) != 4 {
		t.Fatalf("chips at the box width = %d, want all four", len(wideChips))
	}
	if strings.Contains(stripText(wide), mark) {
		t.Fatalf("strip = %q, want no elision at the box width", stripText(wide))
	}

	// A box too narrow for the whole strip: the paint and the hit test read
	// the box's own width, so the box shrinks with them.
	const narrow = 24
	tui.shelf.float.Rect.W = narrow
	segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)
	if got := segment.SegCells(segs); got > narrow {
		t.Fatalf("strip paints %d cells, want at most %d", got, narrow)
	}
	if len(chips) != 1 || chips[0].id != "w1p10" || !chips[0].active {
		t.Fatalf("chips = %+v, want the active chip alone", chips)
	}
	txt := stripText(segs)
	if !strings.Contains(txt, mark) {
		t.Fatalf("strip = %q, want the elision mark", txt)
	}
	if got := chipText(segs, chips[0]); !strings.Contains(got, "sin-b") {
		t.Fatalf("the kept chip paints %q, want the whole active chip", got)
	}
	if strings.Contains(txt, "dev-a") {
		t.Fatalf("strip = %q, want the chips the cut dropped left out", txt)
	}

	// The kept chip still answers the member it names.
	r := tui.shelf.float.Rect
	if id := tui.shelfChipHit(r.X+chips[0].lo, r.Y); id != "w1p10" {
		t.Fatalf("the kept chip answers %q, want w1p10", id)
	}
}

// TestShelfStripUnnamedShelfIsUnchanged proves a shelf with no named group draws
// the strip it always drew: the mark, then one chip per member with a gap, and
// no bar and no group chip, whatever the default group's fold says.
func TestShelfStripUnnamedShelfIsUnchanged(t *testing.T) {
	t.Parallel()
	tui, got := shelfTUI(t)
	feed(tui, "\x02F")
	drainSummon(t, tui, got)
	th, set := tui.theme(), tui.glyphSet()
	held, _ := rail.RailGlyph(th, "blocked", set)
	waiting, _ := rail.RailGlyph(th, "working", set)
	want := rail.ShelfMark(set) + " " + held + " held" + " " + waiting + " waiting"

	for _, folds := range []map[string]bool{nil, {"": true}} {
		tui.snap.ShelfGroupFolded = folds
		segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)
		if got := stripText(segs); got != want {
			t.Fatalf("strip = %q, want %q", got, want)
		}
		if len(chips) != 2 || chips[0].isGroup || chips[1].isGroup {
			t.Fatalf("chips = %+v, want one per member and no group chip", chips)
		}
		if got := stripBars(t, tui, segs); got != 0 {
			t.Fatalf("bars = %d, want none on a shelf with no named group", got)
		}
	}
}
