package client

// The shelf float's chip strip is scoped to the active member's group: the
// scope's name, one chip per member of it, then one switch chip per other group.
// A press on a switch chip moves the scope; the rail's group folds are the
// rail's fact and the strip reads none of them.

import (
	"reflect"
	"strings"
	"testing"

	"dm/internal/cells"
	"dm/internal/rail"
	"dm/internal/segment"
	"dm/internal/testutil"
	"dm/internal/wire"
)

// groupStripTUI is the switcher fixture with four panes set aside: two in the
// default group and two in sin, which starts folded in the rail.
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

// openScopedShelf opens the shelf float on the member at index active and takes
// the summon frames off the wire, so a later assertion sees only what the press
// under test sent.
func openScopedShelf(t *testing.T, active int) (*tui, chan wire.Msg) {
	t.Helper()
	tui, got := groupStripTUI(t)
	tui.snap.ShelfActive = active
	feed(tui, "\x02F")
	drainScopedSummon(t, got, tui.shelf.active)
	return tui, got
}

// drainScopedSummon takes the resize and the screen request a summon sends for
// one member, in that order.
func drainScopedSummon(t *testing.T, got chan wire.Msg, id string) {
	t.Helper()
	if m := nextMsg(t, got); m.Type != "resize" || m.Target != id {
		t.Fatalf("first summon frame = %+v, want a resize for %s", m, id)
	}
	if m := nextMsg(t, got); m.Type != "req" || m.Action != "screen" || m.Target != id {
		t.Fatalf("second summon frame = %+v, want a screen request for %s", m, id)
	}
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

// switchChip is the switch chip naming group, nil when the strip paints none.
func switchChip(chips []shelfChip, group string) *shelfChip {
	for i := range chips {
		if chips[i].isGroup && chips[i].group == group {
			return &chips[i]
		}
	}
	return nil
}

// memberIDs is the member chips' ids in paint order.
func memberIDs(chips []shelfChip) []string {
	var out []string
	for _, c := range chips {
		if !c.isGroup {
			out = append(out, c.id)
		}
	}
	return out
}

// TestShelfStripScopesToOneGroup proves dev-b active draws the default scope:
// its name first, one chip per default member, and one sin switch chip carrying
// sin's name and count. No sin member is a chip, and the header keeps all four.
func TestShelfStripScopesToOneGroup(t *testing.T) {
	t.Parallel()
	tui, _ := openScopedShelf(t, 1) // dev-b
	set := tui.glyphSet()
	segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)

	want := []string{"w1p7", "w1p8"}
	if got := memberIDs(chips); !reflect.DeepEqual(got, want) {
		t.Fatalf("member chips = %v, want the default group's two in shelf order", got)
	}
	mark := rail.ShelfMark(set)
	txt := stripText(segs)
	if !strings.HasPrefix(txt, mark+" default ") {
		t.Fatalf("strip = %q, want the scope's name %q first", txt, "default")
	}
	sin := switchChip(chips, "sin")
	if sin == nil {
		t.Fatalf("chips = %+v, want one switch chip for sin", chips)
	}
	if got, want := chipText(segs, *sin), "sin (2)"; got != want {
		t.Fatalf("the sin switch chip paints %q, want %q", got, want)
	}
	if len(chips) != 3 {
		t.Fatalf("chips = %+v, want two members and one switch", chips)
	}
	if strings.Contains(txt, "sin-a") || strings.Contains(txt, "sin-b") {
		t.Fatalf("strip = %q, want no member chip of another group", txt)
	}
	if got := stripBars(t, tui, segs); got != 1 {
		t.Fatalf("bars = %d, want one dividing the scope from the other groups: %q", got, txt)
	}
	if !strings.Contains(tui.shelf.float.Title, "4") {
		t.Fatalf("title = %q, want the member total", tui.shelf.float.Title)
	}
}

// TestShelfStripSwitchChipFocusesTheFirstMember proves a press on the sin switch
// chip asks the server to focus sin's first member, sends no fold, and leaves
// the float up on the member it already shows.
func TestShelfStripSwitchChipFocusesTheFirstMember(t *testing.T) {
	t.Parallel()
	tui, got := openScopedShelf(t, 1) // dev-b
	segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)
	sin := switchChip(chips, "sin")
	if sin == nil {
		t.Fatalf("strip = %q, chips = %+v, want a sin switch chip", stripText(segs), chips)
	}
	r := tui.shelf.float.Rect
	tui.handleMouse(mouseEvent{btn: 0, x: r.X + sin.lo + 1, y: r.Y + 1})
	m := nextMsg(t, got)
	if m.Type != "req" || m.Action != "focus" || m.Target != "w1p9" {
		t.Fatalf("a press on the sin switch chip sent %+v, want a focus request for w1p9", m)
	}
	tui.handleMouse(mouseEvent{btn: 0, release: true, x: r.X + sin.lo + 1, y: r.Y + 1})
	testutil.NoMsg(t, got)
	if tui.shelf == nil || tui.mode != "shelf" {
		t.Fatalf("the switch press left shelf %v in mode %q, want the float up", tui.shelf, tui.mode)
	}
	if tui.shelf.active != "w1p8" {
		t.Fatalf("the switch press moved the member to %q, want the server's snapshot to move it", tui.shelf.active)
	}
}

// TestShelfStripScopesToTheActiveGroupsName proves sin-a active draws the sin
// scope and one default switch chip carrying its name and count, and that a
// press there focuses the default group's first member.
func TestShelfStripScopesToTheActiveGroupsName(t *testing.T) {
	t.Parallel()
	tui, got := openScopedShelf(t, 2) // sin-a
	_, chips := tui.shelfStrip(tui.shelf.float.Rect.W)
	if want := []string{"w1p9", "w1p10"}; !reflect.DeepEqual(memberIDs(chips), want) {
		t.Fatalf("member chips = %v, want the sin group's two in shelf order", memberIDs(chips))
	}
	def := switchChip(chips, "")
	if def == nil {
		t.Fatalf("chips = %+v, want one switch chip for the default group", chips)
	}
	segs, _ := tui.shelfStrip(tui.shelf.float.Rect.W)
	if got, want := chipText(segs, *def), "default (2)"; got != want {
		t.Fatalf("the default switch chip paints %q, want %q", got, want)
	}
	txt := stripText(segs)
	if strings.Contains(txt, "dev-a") || strings.Contains(txt, "dev-b") {
		t.Fatalf("strip = %q, want no default member chip while sin is the scope", txt)
	}
	if !strings.HasPrefix(txt, rail.ShelfMark(tui.glyphSet())+" sin ") {
		t.Fatalf("strip = %q, want the sin scope named first", txt)
	}
	r := tui.shelf.float.Rect
	tui.handleMouse(mouseEvent{btn: 0, x: r.X + def.lo + 1, y: r.Y + 1})
	if m := nextMsg(t, got); m.Type != "req" || m.Action != "focus" || m.Target != "w1p7" {
		t.Fatalf("a press on the default switch chip sent %+v, want a focus request for w1p7", m)
	}
}

// TestShelfStripIgnoresTheRailGroupFold proves the rail's shelf group folds are
// not read by the float: folding or unfolding sin leaves the strip's runs and
// chips exactly as they were.
func TestShelfStripIgnoresTheRailGroupFold(t *testing.T) {
	t.Parallel()
	tui, _ := openScopedShelf(t, 2) // sin-a
	segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)
	for _, folds := range []map[string]bool{
		{"sin": true}, {"sin": false}, {}, nil, {"": true, "sin": true},
	} {
		tui.snap.ShelfGroupFolded = folds
		gotSegs, gotChips := tui.shelfStrip(tui.shelf.float.Rect.W)
		if !reflect.DeepEqual(gotSegs, segs) {
			t.Fatalf("folds %v changed the strip to %q, want %q", folds, stripText(gotSegs), stripText(segs))
		}
		if !reflect.DeepEqual(gotChips, chips) {
			t.Fatalf("folds %v changed the chips to %+v, want %+v", folds, gotChips, chips)
		}
	}
}

// TestShelfStripNoActiveMemberScopesToTheFirstGroup proves a shelf with no
// active member scopes to the first group in the rail's order and marks no chip
// as active.
func TestShelfStripNoActiveMemberScopesToTheFirstGroup(t *testing.T) {
	t.Parallel()
	tui, _ := openScopedShelf(t, 1) // dev-b
	tui.snap.ShelfGroupFolded = map[string]bool{"sin": true}
	first := shelfScopeGroup(rail.ShelfGroups(rail.ShelfPanes(tui.snap)), "")
	if first.Name != "" {
		t.Fatalf("the empty scope named group %q, want the default group first", first.Name)
	}
	for _, gone := range []string{"", "w9p9"} {
		tui.shelf.active = gone
		segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)
		if want := []string{"w1p7", "w1p8"}; !reflect.DeepEqual(memberIDs(chips), want) {
			t.Fatalf("active %q gave member chips %v, want the first group's members", gone, memberIDs(chips))
		}
		for _, c := range chips {
			if c.active {
				t.Fatalf("active %q marked chip %+v active, want no active chip", gone, c)
			}
		}
		if !strings.HasPrefix(stripText(segs), rail.ShelfMark(tui.glyphSet())+" default ") {
			t.Fatalf("strip = %q, want the first group's name", stripText(segs))
		}
		if switchChip(chips, "sin") == nil {
			t.Fatalf("chips = %+v, want sin still one switch chip", chips)
		}
	}
}

// TestShelfStripScopeStaysOnTheRemainingGroup proves a group that empties leaves
// the scope on the group that is still there: sin-a active, then both sin
// members leave the shelf.
func TestShelfStripScopeStaysOnTheRemainingGroup(t *testing.T) {
	t.Parallel()
	tui, got := openScopedShelf(t, 2)   // sin-a
	tui.snap.Panes = tui.snap.Panes[:3] // the two sin members leave the shelf
	tui.syncShelf(tui.snap)
	drainScopedSummon(t, got, "w1p7")

	segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)
	if tui.shelf.active != "w1p7" {
		t.Fatalf("active member = %q, want the remaining group's first member", tui.shelf.active)
	}
	if want := []string{"w1p7", "w1p8"}; !reflect.DeepEqual(memberIDs(chips), want) {
		t.Fatalf("member chips = %v, want the remaining group's two", memberIDs(chips))
	}
	if len(chips) != 2 {
		t.Fatalf("chips = %+v, want no switch chip for a group that emptied", chips)
	}
	if !strings.HasPrefix(stripText(segs), rail.ShelfMark(tui.glyphSet())+" default ") {
		t.Fatalf("strip = %q, want the remaining group's name", stripText(segs))
	}
}

// TestShelfStripDropsSwitchChipsBeforeMembers proves elision drops the trailing
// switch chips before the scope's members: a box that fits the scope and the
// elision mark keeps every member chip and no switch chip.
func TestShelfStripDropsSwitchChipsBeforeMembers(t *testing.T) {
	t.Parallel()
	tui, _ := openScopedShelf(t, 1) // dev-b
	blocks := tui.shelfBlocks()
	if len(blocks) != 5 {
		t.Fatalf("blocks = %d, want mark, scope, two members and one switch", len(blocks))
	}
	scopeCells := blockCellsOf(blocks[:4]) // mark, scope name, dev-a, dev-b
	mark := cells.Cells(tui.theme().Glyphs.ElideMark())
	tui.shelf.float.Rect.W = scopeCells + mark
	segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)

	if want := []string{"w1p7", "w1p8"}; !reflect.DeepEqual(memberIDs(chips), want) {
		t.Fatalf("member chips = %v, want the whole scope kept", memberIDs(chips))
	}
	if switchChip(chips, "sin") != nil {
		t.Fatalf("chips = %+v, want the switch chips dropped before the members", chips)
	}
	txt := stripText(segs)
	if !strings.Contains(txt, tui.theme().Glyphs.ElideMark()) {
		t.Fatalf("strip = %q, want the elision mark for the chips the row dropped", txt)
	}
	if strings.Contains(txt, "sin") {
		t.Fatalf("strip = %q, want the dropped switch chip left out", txt)
	}
	if got := segment.SegCells(segs); got > tui.shelf.float.Rect.W {
		t.Fatalf("strip paints %d cells, want at most %d", got, tui.shelf.float.Rect.W)
	}
}

// TestShelfStripElidesKeepingTheActiveChip proves a scope too wide for the row
// elides its tail and keeps the active member's chip whole, after the shelf mark
// and the scope's name.
func TestShelfStripElidesKeepingTheActiveChip(t *testing.T) {
	t.Parallel()
	tui, _ := openScopedShelf(t, 1) // dev-b, the second member of the scope
	blocks := tui.shelfBlocks()
	if len(blocks) != 5 {
		t.Fatalf("blocks = %d, want mark, scope, two members and one switch", len(blocks))
	}
	mark := cells.Cells(tui.theme().Glyphs.ElideMark())
	head := blockCells(blocks[0]) + blockCells(blocks[1]) + mark
	tui.shelf.float.Rect.W = head + blockCells(blocks[3])
	if tui.shelf.float.Rect.W >= blockCellsOf(blocks[:4]) {
		t.Fatalf("the fixture box %d fits the whole scope, want a box too narrow", tui.shelf.float.Rect.W)
	}
	segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)

	if len(chips) != 1 || chips[0].id != "w1p8" || !chips[0].active {
		t.Fatalf("chips = %+v, want the active chip alone", chips)
	}
	txt := stripText(segs)
	if !strings.Contains(txt, tui.theme().Glyphs.ElideMark()) {
		t.Fatalf("strip = %q, want the elision mark", txt)
	}
	if got := chipText(segs, chips[0]); !strings.Contains(got, "dev-b") {
		t.Fatalf("the kept chip paints %q, want the whole active chip", got)
	}
	if strings.Contains(txt, "dev-a") {
		t.Fatalf("strip = %q, want the chips the cut dropped left out", txt)
	}
	// The kept chip still answers the member it names.
	r := tui.shelf.float.Rect
	if id := tui.shelfChipHit(r.X+chips[0].lo, r.Y); id != "w1p8" {
		t.Fatalf("the kept chip answers %q, want w1p8", id)
	}
}

// TestShelfStripBarIsDimAndAnswersNoPress proves the bar dividing the scope from
// the other groups takes the row's own ground and no hit.
func TestShelfStripBarIsDimAndAnswersNoPress(t *testing.T) {
	t.Parallel()
	tui, got := openScopedShelf(t, 1) // dev-b
	th, set := tui.theme(), tui.glyphSet()
	glyph := th.Glyphs.For(set).DividerCol
	segs, _ := tui.shelfStrip(tui.shelf.float.Rect.W)
	col, bar, ok := barCell(segs, glyph, 0)
	if !ok {
		t.Fatalf("strip = %q, want a bar dividing the scope from sin", stripText(segs))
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
	if tui.shelf == nil || tui.shelf.active != "w1p8" {
		t.Fatalf("a press on the bar left shelf %v, want it up on the same member", tui.shelf)
	}
}

// TestShelfStripUnnamedShelfIsOneScope proves a shelf with no named group draws
// one scope named default, one chip per member and no switch chip, whatever the
// rail's fold for the default group says.
func TestShelfStripUnnamedShelfIsOneScope(t *testing.T) {
	t.Parallel()
	tui, got := shelfTUI(t)
	feed(tui, "\x02F")
	drainSummon(t, tui, got)
	th, set := tui.theme(), tui.glyphSet()
	held, _ := rail.RailGlyph(th, "blocked", set)
	waiting, _ := rail.RailGlyph(th, "working", set)
	want := rail.ShelfMark(set) + " default " + held + " held " + waiting + " waiting"

	for _, folds := range []map[string]bool{nil, {"": true}} {
		tui.snap.ShelfGroupFolded = folds
		segs, chips := tui.shelfStrip(tui.shelf.float.Rect.W)
		if got := stripText(segs); got != want {
			t.Fatalf("strip = %q, want %q", got, want)
		}
		if got := memberIDs(chips); !reflect.DeepEqual(got, []string{"w1p7", "w1p8"}) {
			t.Fatalf("chips = %+v, want one per member and no switch chip", chips)
		}
		if got := stripBars(t, tui, segs); got != 0 {
			t.Fatalf("bars = %d, want none with one group on the shelf", got)
		}
	}
}
