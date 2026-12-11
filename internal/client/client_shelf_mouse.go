package client

// The shelf's pointer: the menu the float opens and the press that selects a
// chip, starts a selection or puts the float away.

import (
	"dm/internal/layout"
	"dm/internal/rail"
	"dm/internal/wire"
)

// shelfMenuItems is the item list for the shelf float's menu: the shelf's own
// actions. A shelved pane has no rect, so the pane menu's split, scrollback and
// layout moves cannot act on it.
func (t *tui) shelfMenuItems() []menuItem {
	items := make([]menuItem, 0, 4)
	if t.snap != nil && len(rail.ShelfPanes(t.snap)) > 1 {
		items = append(items,
			menuItem{label: "Next pane", action: "next-pane", run: func() { t.moveShelf(1) }},
			menuItem{label: "Previous pane", action: "prev-pane", run: func() { t.moveShelf(-1) }},
		)
	}
	return append(items,
		menuItem{label: "Rename pane", action: "rename-pane", run: func() {
			if t.shelf == nil {
				return
			}
			member := t.shelf.active
			t.closeMenu()
			t.renameShelfMember(member)
		}},
		menuItem{label: "Pop pane", action: "pop-pane", run: func() { t.popShelf() }},
		menuItem{label: "Close shelf", action: "toggle-shelf", run: func() { t.closeShelfFloat() }},
	)
}

// openShelfMenu builds the shelf's own menu at a zero-based point. It closes
// back into the shelf, so the float keeps the keyboard once the menu goes.
func (t *tui) openShelfMenu(x, y int) {
	if t.snap == nil || t.shelf == nil {
		return
	}
	t.openMenuAt("shelf", t.hintedItems(t.shelfMenuItems()), x, y)
	if t.menu != nil {
		t.menu.back = "shelf"
	}
}

// shelfMouse routes one pointer event to the shelf float: a chip selects the
// member it names, a left press inside the screen starts a selection, a right
// press opens the shelf menu, and an app that claims the mouse gets the rest. A
// press outside the box closes the shelf and is spent on it: closing the float
// is not popping its members, and the click that dismisses it must not also act
// on the pane it covers.
func (t *tui) shelfMouse(ev mouseEvent, x, y int) bool {
	sv := t.shelf
	if sv == nil {
		return false
	}
	motion := ev.btn&32 != 0
	wheel := ev.btn&64 != 0
	if t.shelfPressHeld(ev, x, y, motion) {
		return true
	}
	box := layout.BoxRect(sv.float.Rect, 1)
	if x < box.X || y < box.Y || x >= box.X+box.W || y >= box.Y+box.H {
		return t.shelfPressOutside(ev, x, y, motion, wheel)
	}
	if wheel {
		t.wheelShelf(ev)
		return true
	}
	if group, ok := t.shelfSwitchChipHit(x, y); ok {
		t.shelfSwitchPress(ev, group, motion)
		return true
	}
	if id := t.shelfChipHit(x, y); id != "" {
		t.shelfChipPress(ev, id, motion)
		return true
	}
	if y == sv.float.Rect.Y {
		return true // the strip's own ground
	}
	if ev.btn&3 == 2 && !motion && !ev.release {
		t.openShelfMenu(x, y)
		return true
	}
	t.shelfScreenPress(ev, x, y, motion, wheel)
	return true
}

// shelfPressHeld keeps a held left press: a drag out of the box still selects
// and its release still copies. Pointer motion with no button is dm's own, so an
// app that asked for button motion alone never sees it.
func (t *tui) shelfPressHeld(ev mouseEvent, x, y int, motion bool) bool {
	if t.press != nil {
		if ev.release && ev.btn&3 == 0 {
			t.finishPress(x, y, ev)
			return true
		}
		if motion && ev.btn&3 == 0 {
			t.press.evs = append(t.press.evs, ev)
			t.selFocus(x, y)
			return true
		}
	}
	return motion && ev.btn&3 == 3
}

// shelfPressOutside spends a press outside the box. The rail's own shelf rows
// name the shelf, so a press there stays the rail's and a shelf row can select
// or rename a member without putting the float away. Every other outside point
// puts the float away and is spent on it: the click that dismisses the shelf
// must not also act on what it covers, and the wheel and hover outside move
// nothing under a shelf the operator still sees.
func (t *tui) shelfPressOutside(ev mouseEvent, x, y int, motion, wheel bool) bool {
	if t.snap != nil {
		_, onGroup := rail.RailShelfGroupAt(t.snap, x, y, t.railOff)
		if onGroup || rail.RailShelfAt(t.snap, x, y, t.railOff) != "" || rail.RailShelfHeaderAt(t.snap, x, y, t.railOff) {
			return false
		}
	}
	if !ev.release && ev.btn&3 != 3 && !motion && !wheel {
		t.closeShelfFloat()
	}
	return true
}

// wheelShelf gives the wheel to a member that claims the mouse. The shelf has no
// scrollback view to turn otherwise.
func (t *tui) wheelShelf(ev mouseEvent) {
	if p := t.paneByID(t.shelf.active); p != nil && p.Mouse && t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "keys", Target: t.shelf.active, Keys: paneMouseIn(t.shelfBody(), ev)})
	}
}

// shelfSwitchPress moves the strip's scope to the group a switch chip names. It
// asks the server to focus that group's first member, and the snapshot that
// comes back re-scopes the strip. A group's fold is the rail's fact, so a scope
// switch folds nothing and the rail's own folds stay as they were.
func (t *tui) shelfSwitchPress(ev mouseEvent, group string, motion bool) {
	if ev.btn&3 != 0 || motion || ev.release {
		return
	}
	// A switch is not a selection, so it breaks the double-click window: a chip
	// press after it never pairs with the chip pressed before it.
	t.shelfChipUnarm()
	if t.snap == nil {
		return
	}
	for _, gr := range rail.ShelfGroups(rail.ShelfPanes(t.snap)) {
		if gr.Name == group && len(gr.Panes) > 0 {
			t.focusShelfMember(gr.Panes[0].ID)
			return
		}
	}
}

// shelfChipPress selects the member a chip names, and renames it on the second
// press inside the double-click window.
func (t *tui) shelfChipPress(ev mouseEvent, id string, motion bool) {
	if ev.btn&3 != 0 || motion || ev.release {
		return
	}
	if t.shelfChipDoubleClick(id) {
		t.renameShelfMember(id)
		return
	}
	t.focusShelfMember(id)
}

// shelfScreenPress starts a selection on the active member's screen, or hands
// the press to an app that claims the mouse.
func (t *tui) shelfScreenPress(ev mouseEvent, x, y int, motion, wheel bool) {
	body := t.shelfBody()
	p := t.paneByID(t.shelf.active)
	if p == nil || body.W < 1 || body.H < 1 {
		return
	}
	inside := x >= body.X && y >= body.Y && x < body.X+body.W && y < body.Y+body.H
	if ev.btn&3 == 0 && !motion && !wheel && !ev.release && inside {
		// A press on the screen starts a selection on the active member. The
		// press is held: a drag copies on release, and a release in the same
		// cell forwards a click to an app that claims the mouse.
		t.clearSelection()
		t.press = &heldPress{pane: p.ID, mouse: p.Mouse, evs: []mouseEvent{ev}}
		s := &selection{pane: p.ID, w: body.W, h: body.H}
		s.anchor = (y-body.Y)*body.W + (x - body.X)
		s.focus = s.anchor
		t.selText = s
		t.dirty = true
		return
	}
	if p.Mouse && t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "keys", Target: p.ID, Keys: paneMouseIn(body, ev)})
	}
}

// paneRect is the rect a pane's pointer input and its selection are counted in:
// the pane's own, or the shelf body when the shelf float shows it. A shelved
// pane carries no rect of its own.
func (t *tui) paneRect(p *wire.PaneInfo) layout.Rect {
	if p == nil {
		return layout.Rect{}
	}
	if t.shelf != nil && p.Shelf && p.ID == t.shelf.active {
		return t.shelfBody()
	}
	return p.Rect
}
