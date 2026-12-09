package rail

import (
	"dm/internal/layout"
	"dm/internal/wire"
)

// railItemRow resolves a screen row to the item row it shows, through the
// client's scroll offset. It reports -1 for a row outside the rail's own
// columns, a point off the rail, an empty row or a row past the last item.
func railItemRow(snap *wire.Snapshot, y, off int) int {
	if snap == nil || snap.Rail <= 0 || y < 0 || y >= snap.Rows-2 {
		return -1
	}
	row := y + off
	if row < 0 || row >= len(RailItems(snap)) {
		return -1
	}
	return row
}

// RailPaneAt returns the pane whose row is under x,y, or "" for any other row,
// an empty row, a point outside the rail, or the rail's bottom control row. off
// is the rail's scroll offset, the first item row painted.
func RailPaneAt(snap *wire.Snapshot, x, y, off int) string {
	if snap == nil || snap.Rail <= 0 || x < 0 || x >= snap.Rail {
		return ""
	}
	items := RailItems(snap)
	i := railItemRow(snap, y, off)
	if i < 0 || items[i].Kind != Pane {
		return ""
	}
	return items[i].Pane
}

// RailShelfAt returns the shelved pane whose row is under x,y, or "" for any
// other row. A click on the row focuses that member: the server moves the
// shelf's active index and leaves the window focus alone. A shelf row answers;
// a row above it does not.
func RailShelfAt(snap *wire.Snapshot, x, y, off int) string {
	if snap == nil || snap.Rail <= 0 || x < 0 || x >= snap.Rail {
		return ""
	}
	items := RailItems(snap)
	i := railItemRow(snap, y, off)
	if i < 0 || items[i].Kind != Shelf {
		return ""
	}
	return items[i].Pane
}

// RailShelfHeaderAt reports whether x,y is the body of the shelf section
// header, the part right of the fold caret. A press there summons the shelf
// float, the same answer the status bar's shelf chip gives, so the mark the
// header paints is a control and not decoration. The caret cell belongs to the
// fold, and no other row answers. The thin rail paints no section header, so
// it never answers.
func RailShelfHeaderAt(snap *wire.Snapshot, x, y, off int) bool {
	if snap == nil || snap.Rail <= 0 || x < 0 || x >= snap.Rail {
		return false
	}
	if layout.RailCompact(snap.Rail) {
		return false
	}
	// Cell 0 is the project bar and cell 1 the caret, so the body starts
	// at cell 2. The rest of the row, the name, the mark and the count,
	// belongs to the body.
	if x < 2 {
		return false
	}
	items := RailItems(snap)
	i := railItemRow(snap, y, off)
	return i >= 0 && items[i].Kind == ShelfHeader
}

// RailShelfGroupAt returns the shelf group whose subheader body is under x,y.
// The caret cell belongs to the fold, so it answers no group. The default
// group's name is the empty string, which the second value tells from no row at
// all. A press there folds that group alone.
func RailShelfGroupAt(snap *wire.Snapshot, x, y, off int) (string, bool) {
	if snap == nil || snap.Rail <= 0 || x < 0 || x >= snap.Rail {
		return "", false
	}
	if layout.RailCompact(snap.Rail) {
		return "", false
	}
	// The row indents two cells, so cell 3 is the caret and the body starts at
	// cell 4.
	if x < 4 {
		return "", false
	}
	items := RailItems(snap)
	i := railItemRow(snap, y, off)
	if i < 0 || items[i].Kind != ShelfGroupHeader {
		return "", false
	}
	return items[i].Group, true
}

// RailWindowAt returns the window whose row is under x,y, for a focus click. A
// window line and its note line both answer. The thin rail has no window row,
// so it never answers.
func RailWindowAt(snap *wire.Snapshot, x, y, off int) string {
	if snap == nil || snap.Rail <= 0 || x < 0 || x >= snap.Rail {
		return ""
	}
	if layout.RailCompact(snap.Rail) {
		return ""
	}
	items := RailItems(snap)
	i := railItemRow(snap, y, off)
	if i < 0 {
		return ""
	}
	if k := items[i].Kind; k != Window && k != WindowNote {
		return ""
	}
	return items[i].Window
}

// railWindowIndex returns the item row that draws a window's line, or -1 when
// no drawn row carries it. A folded window still draws its row; a folded
// project or workspace hides it.
func railWindowIndex(items []RailItem, window string) int {
	for i := range items {
		if items[i].Kind == Window && items[i].Window == window {
			return i
		}
	}
	return -1
}

// railGitMarkItem is the row under y, and whether it is a window row inside a
// repository: the one row kind that paints a git mark. Every mark rule reads
// this, so the hit test and the float anchor cannot disagree about which rows
// carry one.
func railGitMarkItem(snap *wire.Snapshot, y, off int) (RailItem, bool) {
	if snap == nil || snap.Rail <= 0 || layout.RailCompact(snap.Rail) {
		return RailItem{}, false
	}
	i := railItemRow(snap, y, off)
	if i < 0 {
		return RailItem{}, false
	}
	it := RailItems(snap)[i]
	if it.Kind != Window || !it.InRepo {
		return RailItem{}, false
	}
	return it, true
}

// railGitMarkKept reports whether the ladder keeps a window row's mark at item
// width itemW: the label fits beside the mark, one cell of air and the state, or
// keeps half the row when it has to elide.
func railGitMarkKept(it RailItem, itemW int) bool {
	return railMarginFits(it, itemW, gitMarkCells+gitAirCells+1)
}

// railGitMarkCol is the screen column of a window row's mark cell for a rail w
// cells wide. The grip strip owns the last column and the project bar the
// first, so the row composes w-2 cells, its right run ends on the state at the
// margin and the mark sits one cell of air and one cell of state before it. The
// second value reports whether the ladder kept the mark at all.
func railGitMarkCol(it RailItem, w int) (int, bool) {
	if !railGitMarkKept(it, w-2) {
		return 0, false
	}
	return w - 2 - gitAirCells - gitMarkCells, true
}

// RailGitMarkRow is the screen row the window's git mark is painted on, or -1
// when the mark is not on the visible rail: no drawn row carries the window, the
// window's directory is outside git, the rail is thin, the ladder dropped the
// mark, or the row is scrolled out of the item rows. The float anchors on this
// row and the hit test resolves its rows the same way, so the box and the mark
// cannot part.
func RailGitMarkRow(snap *wire.Snapshot, window string, off int) int {
	if snap == nil || snap.Rail <= 0 || window == "" || layout.RailCompact(snap.Rail) {
		return -1
	}
	items := RailItems(snap)
	i := railWindowIndex(items, window)
	if i < 0 || !items[i].InRepo {
		return -1
	}
	if _, ok := railGitMarkCol(items[i], snap.Rail); !ok {
		return -1
	}
	y := i - off
	if y < 0 || y >= snap.Rows-2 {
		return -1
	}
	return y
}

// RailGitMarkAt returns the window whose git mark is under x,y, or "" for any
// other cell, row or rail. The mark is one cell, the third from the row's right
// edge: one cell of air and the state sit after it. It is painted when the
// worktree is dirty or the branch is ahead of or behind its upstream, and also
// on a clean row under the pointer, so the cell is the click target at rest too.
// A directory outside git paints no mark, a pane row paints none, a row the fold
// hides is not drawn and a row too narrow to keep the mark beside its label has
// dropped it, so none of them answer. The thin rail has no window row, so it
// never answers.
func RailGitMarkAt(snap *wire.Snapshot, x, y, off int) string {
	if snap == nil || snap.Rail <= 0 || x < 0 || x >= snap.Rail {
		return ""
	}
	it, ok := railGitMarkItem(snap, y, off)
	if !ok {
		return ""
	}
	if col, kept := railGitMarkCol(it, snap.Rail); !kept || x != col {
		return ""
	}
	return it.Window
}

// RailWorkspaceAt returns the workspace whose row is under x,y. The thin rail
// has no workspace row, so it never answers.
func RailWorkspaceAt(snap *wire.Snapshot, x, y, off int) string {
	if snap == nil || snap.Rail <= 0 || x < 0 || x >= snap.Rail {
		return ""
	}
	if layout.RailCompact(snap.Rail) {
		return ""
	}
	items := RailItems(snap)
	i := railItemRow(snap, y, off)
	if i < 0 || items[i].Kind != Workspace {
		return ""
	}
	return items[i].Workspace
}

// RailFoldAt returns the project, workspace or window whose fold caret is
// under x,y. The project bar holds column 0, so a project or workspace caret
// sits in column 1 and a window caret in column 3. A project target carries
// wire.ProjectTargetPrefix. It only answers for the caret cell, so a click on
// the row's name still focuses the row's first pane.
func RailFoldAt(snap *wire.Snapshot, x, y, off int) string {
	if snap == nil || snap.Rail <= 0 || x < 0 || x >= snap.Rail {
		return ""
	}
	if layout.RailCompact(snap.Rail) {
		return ""
	}
	items := RailItems(snap)
	i := railItemRow(snap, y, off)
	if i < 0 {
		return ""
	}
	it := items[i]
	switch it.Kind {
	case Project:
		if x != 1 {
			return ""
		}
		return wire.ProjectTargetPrefix + it.Project
	case Workspace:
		if x != 1 {
			return ""
		}
		return it.Workspace
	case Window:
		if x != 3 {
			return ""
		}
		return it.Window
	case ShelfHeader:
		if x != 1 {
			return ""
		}
		return wire.ShelfFoldTarget
	case ShelfGroupHeader:
		// The subheader indents two cells, so its caret sits in column 3.
		if x != 3 {
			return ""
		}
		return wire.ShelfGroupTarget(it.Group)
	}
	return ""
}

// RailItemAt returns the rail row under x,y. A point outside the rail, on the
// bottom control row, or past the last item reports false. The gap row between
// workspace blocks is a row, so it answers true. off is the rail's scroll
// offset, the first item row painted.
func RailItemAt(snap *wire.Snapshot, x, y, off int) (RailItem, bool) {
	if snap == nil || snap.Rail <= 0 || x < 0 || x >= snap.Rail {
		return RailItem{}, false
	}
	items := RailItems(snap)
	i := railItemRow(snap, y, off)
	if i < 0 {
		return RailItem{}, false
	}
	return items[i], true
}

// RailControlAt reports whether x,y is the rail's bottom control row, whose
// click toggles the rail between full and thin. The whole row inside the rail
// is the target, so the row belongs to the control and to no item.
func RailControlAt(snap *wire.Snapshot, x, y int) bool {
	if snap == nil || snap.Rail <= 0 || snap.Rows < 2 {
		return false
	}
	return x >= 0 && x < snap.Rail && y == snap.Rows-2
}

// railPaneMarkCol is the screen column of a pane row's own git mark in a rail w
// cells wide: wherever the thin row painted its git cell, and in the full rail
// the cell before the state, measured from the rail's right edge past the grip
// strip. The second value reports whether the row carries the mark at all.
func railPaneMarkCol(it RailItem, w int, compact bool) (int, bool) {
	if compact {
		// The row composes the cells the strip leaves it, and the git cell is
		// only there while the composition has room for it.
		if col := thinGitCol(w - 1); col >= 0 {
			return col, true
		}
		return 0, false
	}
	// The grip strip owns the last column, so the row composes w-2 cells and
	// its right run ends on the state at the margin. The mark stands in the
	// cell before the state.
	if !it.PaneMark || !railPaneMarkFits(it, w-2) {
		return 0, false
	}
	return w - 2 - gitMarkCells, true
}

// railPaneMarkItem is the pane row under y that carries a git mark of its own:
// a pane in a repository of its own in the full rail, and any pane in a
// repository in the thin rail. Every pane mark rule reads this, so the hit test
// and the float anchor cannot disagree about which rows carry one.
func railPaneMarkItem(snap *wire.Snapshot, y, off int) (RailItem, bool) {
	if snap == nil || snap.Rail <= 0 {
		return RailItem{}, false
	}
	i := railItemRow(snap, y, off)
	if i < 0 {
		return RailItem{}, false
	}
	it := RailItems(snap)[i]
	if it.Kind != Pane || !it.PaneMark || !it.InRepo {
		return RailItem{}, false
	}
	return it, true
}

// RailPaneGitMarkAt returns the pane whose own git mark is under x,y, or "" for
// any other cell, row or rail. A pane row carries the mark when it sits in a
// repository the window line does not speak for, and in the thin rail in any
// repository, because that rail has no window row to hoist the facts to. The
// cell answers whether the glyph is painted or the row is clean, so the facts
// box is always reachable from the row it describes, and a row too narrow to
// keep the mark beside its whole label has dropped it and answers nothing.
func RailPaneGitMarkAt(snap *wire.Snapshot, x, y, off int) string {
	if snap == nil || snap.Rail <= 0 || x < 0 || x >= snap.Rail {
		return ""
	}
	it, ok := railPaneMarkItem(snap, y, off)
	if !ok {
		return ""
	}
	if col, kept := railPaneMarkCol(it, snap.Rail, layout.RailCompact(snap.Rail)); !kept || x != col {
		return ""
	}
	return it.Pane
}

// RailPaneGitMarkRow is the screen row the pane's own git mark is painted on, or
// -1 when the mark is not on the visible rail: the snapshot carries no such
// pane, the pane is outside a repository or in its window's own repository, the
// ladder dropped the mark or the row is scrolled out of the item rows. The float
// anchors on this row and the hit test resolves its rows the same way, so the
// box and the mark cannot part.
func RailPaneGitMarkRow(snap *wire.Snapshot, pane string, off int) int {
	if snap == nil || snap.Rail <= 0 || pane == "" {
		return -1
	}
	compact := layout.RailCompact(snap.Rail)
	for i, it := range RailItems(snap) {
		if it.Kind != Pane || it.Pane != pane {
			continue
		}
		if _, kept := railPaneMarkCol(it, snap.Rail, compact); !kept {
			return -1
		}
		y := i - off
		if y < 0 || y >= snap.Rows-2 {
			return -1
		}
		return y
	}
	return -1
}
