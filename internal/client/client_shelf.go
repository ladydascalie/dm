package client

// The shelf float: the panes set aside, one chip each on a strip row with the
// active member's screen under it. The server owns the shelf and the active
// index; the client draws them and asks the server to move, pop or resize.

import (
	"fmt"

	"dm/internal/cells"
	"dm/internal/hintbar"
	"dm/internal/layout"
	"dm/internal/panel"
	"dm/internal/rail"
	"dm/internal/vt"
	"dm/internal/wire"
)

// shelfView is the shelf float: the panel the client draws, the member its
// screen shows, and the terminal size inside the box with the strip row taken
// off. A screen answer for any other member is dropped: it would land in a
// terminal nothing paints.
type shelfView struct {
	float  *panel.FloatingPane
	active string
	cols   int
	rows   int
}

// shelfChip is one chip on the strip row: the cell span it paints, counted from
// the strip's first cell, and what a press there names. A member chip carries
// the pane's id; a switch chip carries another group's name, and a press there
// moves the strip's scope rather than selecting a member. active records that
// the chip carries the focus ground, so a test can read the mark without the
// palette.
type shelfChip struct {
	id      string
	group   string
	isGroup bool
	active  bool
	lo, hi  int
}

// shelfBody is the cells the active member's screen fills: the box inside its
// border with the strip row taken off. A box too short for a row of screen
// answers an empty rect.
func (t *tui) shelfBody() layout.Rect {
	sv := t.shelf
	if sv == nil || sv.float == nil || sv.cols < 1 || sv.rows < 1 {
		return layout.Rect{}
	}
	return layout.Rect{X: sv.float.Rect.X, Y: sv.float.Rect.Y + 1, W: sv.cols, H: sv.rows}
}

// shelfActiveIndex is the index of the shelf's active member, clamped the way
// the server clamps the state so a stale snapshot cannot index past the slice.
func shelfActiveIndex(snap *wire.Snapshot, members []wire.PaneInfo) int {
	if len(members) == 0 {
		return 0
	}
	if snap == nil || snap.ShelfActive < 0 || snap.ShelfActive >= len(members) {
		return 0
	}
	return snap.ShelfActive
}

// shelfRect is where the shelf float sits. A centred shelf takes a share of
// the pane area and lands in the middle of it, so the rail, the tab bar and the
// status bar stay visible. The pane layout lays the box over the focused pane,
// inset one cell so its border lands on the pane's own frame. A focused pane
// too small for a strip and a row of screen falls back to the centred box.
func (t *tui) shelfRect() layout.Rect {
	return shelfRectFor(t.snap, t.km().ShelfCentered(), t.km().ShelfSize())
}

// shelfRectFor is the geometry under shelfRect, so a test can name a placement
// and a share without a config.
func shelfRectFor(snap *wire.Snapshot, centered bool, size int) layout.Rect {
	if snap == nil {
		return layout.Rect{}
	}
	if !centered {
		for i := range snap.Panes {
			p := &snap.Panes[i]
			if p.ID != snap.Focus || p.Shelf {
				continue
			}
			r := layout.Rect{X: p.Rect.X + 1, Y: p.Rect.Y + 1, W: p.Rect.W - 2, H: p.Rect.H - 2}
			if r.W >= minShelfWidth && r.H >= minShelfHeight {
				return r
			}
			break
		}
	}
	return centeredShelfRect(snap, size)
}

// The smallest shelf box worth drawing: enough width for a couple of chips and
// enough rows for the strip and three rows of screen. minShelfShare is the
// smallest share the geometry honours, matching the config's floor.
const (
	minShelfWidth  = 24
	minShelfHeight = 6
	minShelfShare  = 20
)

// centeredShelfRect centres the box over the pane area, at size percent of it.
// The panel draws its border one cell outside the rect, so the share is the
// whole box and the interior gives up two cells each way. A share too small for
// the strip grows to the minimum unless the area cannot hold it.
func centeredShelfRect(snap *wire.Snapshot, size int) layout.Rect {
	area := layout.PaneAreaForWithTabBar(snap.Cols, snap.Rows, snap.Rail)
	if area.W < 2 || area.H < 2 {
		return floatRect(snap)
	}
	if size < minShelfShare {
		size = minShelfShare
	}
	if size > 100 {
		size = 100
	}
	boxW := area.W * size / 100
	boxH := area.H * size / 100
	w, h := boxW-2, boxH-2
	if w < minShelfWidth {
		w = minShelfWidth
	}
	if h < minShelfHeight {
		h = minShelfHeight
	}
	if w > area.W-2 {
		w = area.W - 2
	}
	if h > area.H-2 {
		h = area.H - 2
	}
	x := area.X + (area.W-boxW)/2 + 1
	y := area.Y + (area.H-boxH)/2 + 1
	if x < area.X+1 {
		x = area.X + 1
	}
	if y < area.Y+1 {
		y = area.Y + 1
	}
	if x+w+1 > area.X+area.W {
		x = area.X + area.W - w - 1
	}
	if y+h+1 > area.Y+area.H {
		y = area.Y + area.H - h - 1
	}
	return layout.Rect{X: x, Y: y, W: w, H: h}
}

// shelfToggle opens the shelf float over the focused pane, or closes it when it
// is already up. An empty shelf has nothing to show, so it says so and opens
// nothing.
func (t *tui) shelfToggle() {
	if t.shelf != nil {
		t.closeShelfFloat()
		return
	}
	if t.snap == nil || t.conn == nil {
		t.disarm()
		return
	}
	members := rail.ShelfPanes(t.snap)
	if len(members) == 0 {
		t.notify("the shelf is empty")
		t.disarm()
		return
	}
	r := t.shelfRect()
	member := members[shelfActiveIndex(t.snap, members)].ID
	sv := &shelfView{active: member, cols: r.W, rows: r.H - 1}
	sv.float = &panel.FloatingPane{ID: "shelf", Rect: r, Active: true}
	sv.float.Paint = t.shelfPaint()
	t.shelf = sv
	t.AddFloatingPane(sv.float)
	t.mode = "shelf"
	t.armed = false
	t.inbuf = nil
	t.pending = false
	t.shelfBorders()
	t.summonShelf()
	t.dirty = true
}

// closeShelfFloat takes the shelf down and gives the keyboard back to the
// panes. The member keeps running: closing the shelf is not popping it.
func (t *tui) closeShelfFloat() {
	sv := t.shelf
	if sv == nil {
		return
	}
	t.RemoveFloatingPane(sv.float.ID)
	t.shelf = nil
	// A menu the shelf opened has nowhere to close back into.
	if t.menu != nil && t.menu.back == "shelf" {
		t.closeMenu()
	}
	t.mode = ""
	// The close key stays in the buffer while the pending timer waits. Drop
	// the whole buffer, so a later keypress cannot forward a stray byte to a
	// pane.
	t.inbuf = nil
	t.pending = false
	t.dirty = true
	t.dropShelfSelection(sv.active)
	t.openDeferredFloats()
}

// dropShelfSelection drops a selection the shelf body held. The body is gone
// or shows another member, so its cells no longer name the text.
func (t *tui) dropShelfSelection(member string) {
	if member != "" && t.selText != nil && t.selText.pane == member {
		t.clearSelection()
	}
}

// summonShelf readies the active member's terminal at the box's size and asks
// the pane for its own screen and the size its program must reflow to. A pane
// the client had on screen before it was shelved already holds its bytes; a
// pane the client has never seen, which is every member after a restart, is
// filled from this screen.
func (t *tui) summonShelf() {
	sv := t.shelf
	if sv == nil || sv.active == "" || sv.cols < 1 || sv.rows < 1 {
		return
	}
	term := t.vts[sv.active]
	if term == nil {
		term = vt.NewTerm(sv.cols, sv.rows)
		t.vts[sv.active] = term
	}
	if c, r := term.Grid().Size(); c != sv.cols || r != sv.rows {
		resizeTerm(term, sv.cols, sv.rows)
	}
	if t.conn == nil {
		return
	}
	// The pane's own PTY takes the box's size through the resize frame a float
	// uses, so its program reflows to the cells the shelf draws.
	_ = t.conn.Send(wire.Msg{Type: "resize", Target: sv.active, Cols: sv.cols, Rows: sv.rows})
	_ = t.conn.Send(wire.Msg{Type: "req", Action: "screen", Target: sv.active})
}

// syncShelf keeps the float on the active member, fit to the focused pane and
// titled with the count. A shelf that emptied closes; a member or a box that
// moved is summoned again at the new size.
func (t *tui) syncShelf(snap *wire.Snapshot) {
	sv := t.shelf
	if sv == nil {
		return
	}
	members := rail.ShelfPanes(snap)
	if len(members) == 0 {
		t.closeShelfFloat()
		return
	}
	at := shelfActiveIndex(snap, members)
	r := shelfRectFor(snap, t.km().ShelfCentered(), t.km().ShelfSize())
	moved := r != sv.float.Rect
	if moved {
		sv.float.Rect = r
		sv.cols, sv.rows = r.W, r.H-1
	}
	if id := members[at].ID; id != sv.active || moved {
		t.dropShelfSelection(sv.active)
		sv.active = id
		t.summonShelf()
	}
	t.shelfBorders()
	t.dirty = true
}

// shelfBorders writes the panel's title and hint: the title names how many
// panes are set aside, the hint names the chords the shelf answers.
func (t *tui) shelfBorders() {
	sv := t.shelf
	if sv == nil || sv.float == nil {
		return
	}
	n := 0
	if t.snap != nil {
		n = len(rail.ShelfPanes(t.snap))
	}
	title := fmt.Sprintf(" shelf · %d ", n)
	if n == 1 {
		title = " shelf · 1 "
	}
	sv.float.Title = cells.Clip(title, sv.float.Rect.W-2)
	prefix := t.km().PrefixName()
	sv.float.Hint = &hintbar.Bar{Hints: []hintbar.Hint{
		{Keys: []string{prefix + " F"}, Label: "closes"},
		{Keys: []string{prefix + " n/p"}, Label: "moves"},
		{Keys: []string{prefix + " G"}, Label: "pops"},
	}}
}

// applyShelfScreen restores a shelved pane's screen into the terminal the shelf
// float draws it in. A pane the shelf no longer shows drops the screen: it
// would land in a terminal nothing paints.
func (t *tui) applyShelfScreen(id string, snap *vt.Snapshot) {
	sv := t.shelf
	if sv == nil || snap == nil || id != sv.active || sv.cols < 1 || sv.rows < 1 {
		return
	}
	term := t.vts[id]
	if term == nil {
		term = vt.NewTerm(sv.cols, sv.rows)
		t.vts[id] = term
	}
	if err := term.Restore(snap); err != nil {
		return
	}
	if c, r := term.Grid().Size(); c != sv.cols || r != sv.rows {
		resizeTerm(term, sv.cols, sv.rows)
	}
	t.dirty = true
}
