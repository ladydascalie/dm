package client

import (
	"dm/internal/rail"
	"dm/internal/wire"
)

func (t *tui) handleMouse(ev mouseEvent) {
	if t.sw != nil {
		return // the float owns the pointer while it is open
	}
	if t.pet != nil {
		return // the pet screen swallows every pointer event while it is open
	}
	if t.snap == nil {
		return
	}
	if ev.release && ev.btn&3 == 0 && t.swallowRelease {
		// The menu already ran this click; its release is not the app's.
		t.swallowRelease = false
		return
	}
	if !ev.release && ev.btn&32 == 0 {
		t.swallowRelease = false
	}
	x, y := ev.x-1, ev.y-1
	t.mouseX, t.mouseY = x, y
	t.mouseSeen = true
	t.updateLinkHover(x, y, ev.btn&16 != 0)
	t.updatePadHover(x, y)
	t.updateRailHover()
	// The facts box owns the pointer over the cells it covers. Its grip resizes
	// it, and a press anywhere else on it does nothing, so a click on the box
	// never lands on the pane or the rail standing under it.
	if t.gitMouse(ev, x, y) {
		return
	}
	// A left press anywhere but a git mark closes the facts box. The press
	// itself is not swallowed: one click both dismisses the box and does what
	// it always did.
	t.closeGitUnderPress(ev, x, y)
	if t.mode == "layout" {
		t.layoutMouse(ev, x, y)
		return
	}
	if t.mode == "menu" {
		if t.menuMouse(ev, x, y) {
			return
		}
	}
	// The shelf owns the pointer over its box: a chip selects a member, a
	// press on the screen selects text, a right press opens the shelf menu, and
	// a press outside closes the float and is spent on it. The check sits after
	// the menu's own, because a menu the shelf opened closes back into the
	// float, and the press that dismissed it is the shelf's.
	if t.mode == "shelf" && t.shelfMouse(ev, x, y) {
		return
	}
	if t.chromeMouse(ev, x, y) {
		return
	}
	t.paneMouse(ev, x, y)
}

// closeGitUnderPress closes the facts box on a left press that is not on a git
// mark. A press on a mark is the mark's business: railClick opens, moves or
// closes the box for it, so this must not take the press first.
func (t *tui) closeGitUnderPress(ev mouseEvent, x, y int) {
	if t.git == nil || ev.btn&3 != 0 || ev.btn&32 != 0 || ev.btn&64 != 0 || ev.release {
		return
	}
	if rail.RailGitMarkAt(t.snap, x, y, t.railOff) != "" ||
		rail.RailPaneGitMarkAt(t.snap, x, y, t.railOff) != "" {
		return
	}
	t.closeGitFloat()
}

// menuMouse runs the open menu with one pointer event. A row under the pointer
// lights on motion, a left press runs it, and a press outside closes the menu
// and reports false, so the caller goes on with the click. A press on a git mark
// puts the menu away and opens nothing: the mark's box waits for the next press
// rather than toggling on the click that dismissed the menu.
func (t *tui) menuMouse(ev mouseEvent, x, y int) bool {
	if t.menu == nil {
		t.closeMenu()
		return true
	}
	if t.menuPress {
		if ev.release {
			t.menuPress = false
			return true
		}
		if ev.btn&32 == 0 {
			t.menuPress = false
		}
	}
	m := t.menu
	inside := x >= m.x && x < m.x+m.w && y >= m.y && y < m.y+len(m.items)+2
	row := m.itemAt(x, y)
	if ev.btn&64 != 0 {
		return true // a wheel over the menu is not a click
	}
	if ev.btn&32 != 0 {
		// Hover or drag: light up the row under the pointer.
		if row >= 0 && row != m.sel {
			m.sel = row
			t.dirty = true
		}
		return true
	}
	if ev.btn&3 == 0 && ev.btn&64 == 0 && !ev.release {
		// Left press: a menu row runs. A press on a git mark belongs to the
		// menu, so it puts the menu away and opens nothing. Any other outside
		// point closes the menu and keeps going, so one click both dismisses
		// and focuses.
		if row >= 0 {
			t.menuPick(row)
			t.swallowRelease = true
			return true
		}
		if rail.RailGitMarkAt(t.snap, x, y, t.railOff) != "" ||
			rail.RailPaneGitMarkAt(t.snap, x, y, t.railOff) != "" {
			t.closeMenu()
			return true
		}
		if inside {
			return true
		}
		t.closeMenu()
		return false
	}
	switch ev.btn & 3 {
	case 0:
		if row >= 0 {
			t.menuPick(row)
		}
	case 2: // right: release picks, press elsewhere dismisses
		if ev.release {
			if row >= 0 {
				t.menuPick(row)
			} else if !inside {
				t.closeMenu()
			}
		} else if !inside {
			t.closeMenu()
		}
	}
	return true
}

// chromeMouse gives one pointer event to the desk's own furniture: the tab bar,
// the rail and its grip, the status bar and a divider. It reports whether the
// chrome took the event.
func (t *tui) chromeMouse(ev mouseEvent, x, y int) bool {
	// A tab bar click belongs to the tab bar before any rail or pane logic.
	// A tab selects its window; a double click opens the window rename prompt.
	if t.mode == "" && t.tabBarClick(ev, x, y) {
		return true
	}
	// The wheel over the rail scrolls the rail itself. The rail owns its own
	// columns, and a list taller than the sidebar would otherwise clip its
	// tail with no way to reach it.
	if ev.btn&64 != 0 && !ev.release && t.railWheel(ev, x, y) {
		return true
	}
	// In scroll mode the wheel over the pane area pans the strip: the
	// horizontal wheel with no modifier, and the vertical wheel with ctrl. The
	// mux claims it here, before the event reaches a pane, so a pane that
	// claims the mouse still loses the gesture. In tiled mode this is the
	// pane's scrollback, as it always was.
	if t.panWheel(ev, x, y) {
		return true
	}
	// The rail grip is the rail's last column. A drag of it adjusts the rail
	// width and swallows every event, motion and release alike, so nothing
	// reaches a pane even when the pointer leaves the rail.
	if t.railDragging {
		t.railGripDrag(ev, x, y)
		return true
	}
	// The status bar owns its own row. A left press on the shelf chip summons
	// the shelf; every other press there is chrome and goes nowhere, so a
	// click on the bar never reaches a pane or opens its menu.
	if y == t.snap.Rows-1 {
		if ev.btn&3 == 0 && ev.btn&32 == 0 && ev.btn&64 == 0 && !ev.release && t.shelfChipAt(x) {
			t.shelfToggle()
			t.disarm()
		}
		return true
	}
	// A left press on the grip starts that drag and sends nothing, so a stray
	// click on the last column does nothing.
	if t.press == nil && !t.dragging && ev.btn&3 == 0 && ev.btn&32 == 0 &&
		ev.btn&64 == 0 && !ev.release && railGripAt(t.snap, x, y) {
		t.startRailDrag()
		return true
	}
	// The rail owns every event inside its columns. A left press on a pane row
	// focuses that pane; headers and empty space do nothing. A press that began
	// in the rail keeps owning its drag and release, so nothing leaks to a pane.
	return t.press == nil && !t.dragging && t.railClick(ev, x, y)
}

// railGripDrag follows the pointer while a drag of the rail grip is in flight. A
// release forces the last width through, and a button that went away without its
// release keeps the width it reached.
func (t *tui) railGripDrag(ev mouseEvent, x, y int) {
	if ev.release {
		t.railDragTo(x, true)
		t.railDragging = false
		t.updatePadHover(x, y)
		t.dirty = true
		return
	}
	if ev.btn&32 == 0 {
		t.railDragging = false
		t.dirty = true
		return
	}
	t.railDragTo(x, false)
}

// paneMouse routes a pointer event that reached the panes: a ctrl+click on a
// URL, a right press, a drag in flight, a held press, or a click on a pane.
func (t *tui) paneMouse(ev mouseEvent, x, y int) {
	// Ctrl+click on a URL opens it. The click is consumed and its release is
	// swallowed, so the app never sees a press without its release. A ctrl+click
	// elsewhere falls through to the usual press.
	if u := t.linkURL(ev, x, y); u != "" {
		t.openURL(u)
		t.swallowRelease = true
		return
	}
	// Right press is the mux's context menu, even over an app that owns the
	// mouse. It is a window-manager gesture, not the app's.
	if ev.btn&3 == 2 && ev.btn&32 == 0 && !ev.release {
		p := t.paneAtBox(x, y)
		if p == nil {
			p = t.paneByID(t.snap.Focus)
		}
		if p != nil {
			t.clearSelection()
			t.openMenu(p, x, y)
		}
		return
	}
	left := ev.btn&3 == 0 && ev.btn&32 == 0 && ev.btn&64 == 0 && !ev.release
	if t.dragging {
		t.dragStep(ev, x, y)
		return
	}
	// A wheel while a selection drag is held scrolls the pane's scrollback and
	// moves the focus with the rows under the pointer. dm owns the gesture, so
	// the wheel does not reach the app even when the app claims the mouse.
	if t.press != nil && ev.btn&64 != 0 {
		t.pressWheel(ev)
		return
	}
	// A held left press is a selection drag until the button comes up.
	if t.press != nil && t.pressStep(ev, x, y) {
		return
	}
	// A divider belongs to the mux, unless its app claims the mouse.
	if left {
		if ds, ok := dragPress(t.snap, x, y); ok {
			t.clearSelection()
			t.startDrag(ds)
			return
		}
	}
	p := t.paneAtBox(x, y)
	if p == nil {
		return
	}
	if left {
		t.paneLeftPress(p, ev, x, y)
		return
	}
	t.paneRest(p, ev)
}

// pressWheel scrolls the pane's scrollback while a selection drag is held and
// moves the focus with the rows under the pointer.
func (t *tui) pressWheel(ev mouseEvent) {
	p := t.paneByID(t.press.pane)
	if p == nil {
		return
	}
	n := 3
	if ev.btn&1 != 0 {
		n = -3
	}
	t.wheelSelect(p, n)
}

// pressStep handles the pointer while a left press holds a selection. It reports
// false once the press is spent, so the caller goes on with the click.
func (t *tui) pressStep(ev mouseEvent, x, y int) bool {
	if ev.release && ev.btn&3 == 0 {
		t.finishPress(x, y, ev)
		return true
	}
	if ev.btn&32 != 0 && ev.btn&3 == 0 {
		t.press.evs = append(t.press.evs, ev)
		t.selFocus(x, y)
		return true
	}
	t.clearSelection()
	return false
}

// dragStep follows the pointer while a divider drag is in flight. A release
// forces the last ratio through, and a button that went away without its release
// ends the drag where it stood.
func (t *tui) dragStep(ev mouseEvent, x, y int) {
	if ev.release {
		t.dragTo(x, y, true)
		t.dragging = false
		t.updatePadHover(x, y)
		t.dirty = true
		return
	}
	if ev.btn&32 == 0 {
		t.dragging = false
		t.dirty = true
		return
	}
	t.dragTo(x, y, false)
}

// paneLeftPress starts a selection on a pane, or forwards the press to an app
// that claims the mouse when the point lands on the pane's frame.
func (t *tui) paneLeftPress(p *wire.PaneInfo, ev mouseEvent, x, y int) {
	// A press on a pane starts a selection. The press is held: a drag copies on
	// release, a release in the same cell forwards a click.
	t.clearSelection()
	if focus := focusForClick(p, t.snap.Focus, ev); focus != "" && t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "focus", Target: focus})
	}
	if c, ok := cellAt(p, x, y); ok {
		t.press = &heldPress{
			pane: p.ID, mouse: p.Mouse,
			evs: []mouseEvent{ev},
		}
		s := &selection{pane: p.ID, w: p.Rect.W, h: p.Rect.H}
		if t.scroll == p.ID && t.scrollVT != nil {
			// The pane shows scrollback: anchor the selection there, not on the
			// live screen hidden behind it.
			row0, _ := scrollStart(t.scrollVT, p.Rect.H, t.offset)
			s.src = selScroll
			s.anchor = (row0+c.y)*p.Rect.W + c.x
		} else {
			s.anchor = c.y*p.Rect.W + c.x
		}
		s.focus = s.anchor
		t.selText = s
		t.dirty = true
		return
	}
	// A press on the frame is not a selection: the app gets it as before.
	if p.Mouse && t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "keys", Target: p.ID, Keys: paneMouseIn(p.Rect, ev)})
	}
}

// paneRest handles an event on a pane that is not a left press: pointer motion,
// a mouse event for an app that claims the mouse, and the wheel.
func (t *tui) paneRest(p *wire.PaneInfo, ev mouseEvent) {
	if ev.btn&32 != 0 && ev.btn&3 == 3 {
		// Pointer motion with no button: dm uses it for hover affordances and
		// keeps it from apps that asked only for button motion.
		return
	}
	if p.Mouse {
		// The pane daemon owns the mode; the client's VT may have missed the
		// enable sequence if it scrolled out of the replay ring.
		if t.conn != nil {
			_ = t.conn.Send(wire.Msg{Type: "keys", Target: p.ID, Keys: paneMouseIn(p.Rect, ev)})
		}
		return
	}
	if ev.btn&64 == 0 {
		return
	}
	if t.scroll != p.ID {
		t.startScroll(p)
	}
	if ev.btn&1 == 0 {
		t.scrollBy(3)
	} else {
		t.scrollBy(-3)
	}
}
