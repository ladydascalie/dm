package client

// The shelf's group subheaders in the rail: a press on one folds that group
// alone, and the section's own fold stays independent of every group fold.

import (
	"testing"

	"dm/internal/rail"
	"dm/internal/testutil"
	"dm/internal/wire"
)

// groupShelfTUI is the switcher fixture with five panes set aside: two in the
// default group and three in sin, which starts folded.
func groupShelfTUI(t *testing.T) (*tui, chan wire.Msg) {
	t.Helper()
	tui, got := switcherTUI(t)
	tui.snap.Panes = append(tui.snap.Panes,
		wire.PaneInfo{ID: "w1p7", Name: "held", Status: "blocked", Shelf: true},
		wire.PaneInfo{ID: "w1p8", Name: "waiting", Status: "working", Shelf: true},
		wire.PaneInfo{ID: "w1p9", Name: "bash", Status: "working", Shelf: true, Group: "sin"},
		wire.PaneInfo{ID: "w1p10", Name: "bridge", Status: "idle", Shelf: true, Group: "sin"},
		wire.PaneInfo{ID: "w1p11", Name: "quick", Status: "done", Shelf: true, Group: "sin"},
	)
	tui.snap.ShelfActive = 0
	tui.snap.ShelfGroupFolded = map[string]bool{"sin": true}
	return tui, got
}

// groupRow is the zero-based rail row of a shelf group's subheader.
func groupRow(t *testing.T, tui *tui, group string) int {
	t.Helper()
	for i, it := range rail.RailItems(tui.snap) {
		if it.Kind == rail.ShelfGroupHeader && it.Group == group {
			return i
		}
	}
	t.Fatalf("the rail has no subheader for group %q: %+v", group, rail.RailItems(tui.snap))
	return -1
}

// TestRailShelfGroupBodyFoldsOnlyThatGroup proves a press on the sin subheader
// sends the one fold target that names sin, and the shelf section's own caret
// still folds the section, so the two folds stay independent.
func TestRailShelfGroupBodyFoldsOnlyThatGroup(t *testing.T) {
	t.Parallel()
	tui, got := groupShelfTUI(t)
	row := groupRow(t, tui, "sin")
	// The row indents two cells and the caret owns column 3, so the name starts
	// at zero-based column 5 and the mouse column is 6.
	tui.handleMouse(mouseEvent{btn: 0, x: 6, y: row + 1})
	m := testutil.NextMsg(t, got)
	if m.Type != "req" || m.Action != "toggle-fold" || m.Target != wire.ShelfGroupTarget("sin") {
		t.Fatalf("a press on the sin subheader sent %+v, want toggle-fold shelfgroup:sin", m)
	}
	tui.handleMouse(mouseEvent{btn: 0, release: true, x: 6, y: row + 1})
	// The press folds one group: it sends no focus and opens no float.
	testutil.NoMsg(t, got)
	if tui.shelf != nil {
		t.Fatal("a group subheader press opened the shelf float")
	}

	// The caret sends the same target, so a press on either cell folds sin.
	tui.handleMouse(mouseEvent{btn: 0, x: 4, y: row + 1})
	m = testutil.NextMsg(t, got)
	if m.Action != "toggle-fold" || m.Target != wire.ShelfGroupTarget("sin") {
		t.Fatalf("a press on the sin caret sent %+v, want toggle-fold shelfgroup:sin", m)
	}
	tui.handleMouse(mouseEvent{btn: 0, release: true, x: 4, y: row + 1})
	testutil.NoMsg(t, got)

	// The section header above it keeps folding the whole section.
	section := -1
	for i, it := range rail.RailItems(tui.snap) {
		if it.Kind == rail.ShelfHeader {
			section = i
		}
	}
	if section < 0 {
		t.Fatal("the rail has no shelf section header")
	}
	tui.handleMouse(mouseEvent{btn: 0, x: 2, y: section + 1})
	m = testutil.NextMsg(t, got)
	if m.Action != "toggle-fold" || m.Target != wire.ShelfFoldTarget {
		t.Fatalf("a press on the section caret sent %+v, want toggle-fold shelf", m)
	}
}

// TestRailShelfGroupDefaultFoldsOnItsOwn proves the default group's subheader
// carries the empty group name and folds on its own, not the section's.
func TestRailShelfGroupDefaultFoldsOnItsOwn(t *testing.T) {
	t.Parallel()
	tui, got := groupShelfTUI(t)
	row := groupRow(t, tui, "")
	tui.handleMouse(mouseEvent{btn: 0, x: 6, y: row + 1})
	m := testutil.NextMsg(t, got)
	if m.Action != "toggle-fold" || m.Target != wire.ShelfGroupTargetPrefix {
		t.Fatalf("a press on the default subheader sent %+v, want the bare group prefix", m)
	}
}
