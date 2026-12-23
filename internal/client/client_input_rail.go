package client

import (
	"dm/internal/layout"
	"dm/internal/rail"
	"dm/internal/wire"
	"fmt"
	"time"
)

// railHoverRow resolves the rail item row the pointer lights, -1 when none. A
// row lights only after the pointer moved at least once, and only while it
// could act on the rail: no menu, modal, drag or selection press in flight,
// and never a gap row. The row is an item index, so the scroll offset is
// already added: the paint compares it against the item each line shows.
func (t *tui) railHoverRow() int {
	if !t.mouseSeen || t.mode != "" || t.dragging || t.railDragging ||
		t.press != nil || t.snap == nil || t.snap.Rail <= 0 {
		return -1
	}
	if it, ok := rail.RailItemAt(t.snap, t.mouseX, t.mouseY, t.railOff); ok && it.Kind != rail.Gap {
		return t.mouseY + t.railOff
	}
	return -1
}

// railWheelStep is the rows one wheel turn moves the rail list: the same
// three rows a wheel turn moves a pane's scrollback.
const railWheelStep = 3

// railWheel scrolls the rail by one wheel turn when the pointer rests on it,
// and reports whether the rail took the event. A drag in flight keeps the
// pointer: the list must not move under the row the drop boundary rests on.
func (t *tui) railWheel(ev mouseEvent, x, y int) bool {
	if t.snap == nil || t.snap.Rail <= 0 || t.winDrag != nil || t.wsDrag != nil {
		return false
	}
	if x < 0 || x >= t.snap.Rail || y < 0 || y >= t.snap.Rows-1 {
		return false
	}
	step := railWheelStep
	if ev.btn&1 == 0 {
		step = -step // the wheel turning up walks back up the list
	}
	t.railOff = rail.ClampOffset(t.snap, t.railOff+step)
	t.updateRailHover()
	// The facts box follows the row it describes. A scroll that takes the row
	// off the rail closes it.
	t.syncGit()
	t.dirty = true
	return true
}

// updateRailHover re-resolves the hover and marks the frame dirty when the
// lit row moved. The paint reads the pointer state directly, so a snapshot
// that relayouts the rail re-lights without a new pointer event.
func (t *tui) updateRailHover() {
	if h := t.railHoverRow(); h != t.railHover {
		t.railHover = h
		t.dirty = true
	}
}

// railPadAxis is the padAxis of a hover over the rail grip. It marks the zone
// as the rail's own, so the frame shows the hint without a split divider.
const railPadAxis = "rail"

// gitPadAxis is the padAxis of a hover over the facts box's grip. It shows the
// same resize hint and paints no divider through the box.
const gitPadAxis = "git"

// railGripAt reports whether x,y is the rail's grab strip: its last column,
// above the row the rail keeps free for its bottom control.
func railGripAt(snap *wire.Snapshot, x, y int) bool {
	if snap == nil || snap.Rail <= 0 {
		return false
	}
	return x == snap.Rail-1 && y >= 0 && y < snap.Rows-2
}

// dragStart is the split a mouse press resolved to.
type dragStart struct {
	first  string
	second string
	axis   string
	rect   layout.Rect
	zone   layout.Rect
}

// dragEvery is how often a drag applies the pointer's position. Motion arrives
// many times a cell, and neither a split, the rail nor the facts box needs each
// one.
const dragEvery = 30 * time.Millisecond

// dragPress decides whether a left press at x,y starts a divider drag. Scroll
// mode has no split to resize, so a press on a column edge is not a drag and
// falls through to the pane under the pointer as an ordinary click. The
// split's own rect is used for the ratio, so nested splits keep their full
// span. The divider always belongs to dm, even when a pane in the subtree
// claims the mouse: the app's PTY covers its content, not the border cells.
func dragPress(snap *wire.Snapshot, x, y int) (dragStart, bool) {
	if snap == nil || snap.Root == nil || snap.Zoom != "" || snap.Scroll {
		return dragStart{}, false
	}
	_, first, second, axis, r, zone, ok := padHit(snap.Root,
		layout.PaneAreaForWithTabBar(snap.Cols, snap.Rows, snap.Rail), x, y)
	if !ok {
		return dragStart{}, false
	}
	return dragStart{
		first: first, second: second, axis: axis, rect: r,
		zone: zone,
	}, true
}

// barInfo is the transient right side of the status bar: a scroll position, the
// camera's place in a scroll mode strip, or the divider hint while the pointer
// rests on one.
func (t *tui) barInfo() string {
	if t.snap != nil && t.snap.Scroll {
		if info := t.panInfo(); info != "" {
			return info
		}
	}
	if t.scroll != "" {
		info := fmt.Sprintf("SCROLL %s +%d/%d", t.scroll, t.offset, t.maxOff)
		if t.search != nil && t.search.model != nil {
			info += fmt.Sprintf(" SEARCH %s %d/%d", t.search.model.Query(), t.search.model.Current()+1, t.search.model.Count())
		}
		return info
	}
	if t.padZone != (layout.Rect{}) {
		return "drag to resize"
	}
	return ""
}

// updatePadHover tracks the divider under the pointer so the frame can show a
// grab affordance. It uses the same padHit path as the press, so hover and
// drag agree on the hit area.
func (t *tui) updatePadHover(x, y int) {
	var zone layout.Rect
	axis := ""
	// Scroll mode sets no pad zone: dragPress refuses every divider while the
	// flag is on, so no divider hint shows and no heavy divider is painted over
	// a column border. The rail's grip and the git box's grip above are not
	// dividers and stay live.
	if t.snap != nil && !t.dragging && !t.railDragging && t.mode == "" {
		switch {
		case t.git != nil && gitGripAt(t.git.float.Rect, x, y):
			// The box's grip is a grab strip too: same hint, and no divider
			// painted through the box.
			zone, axis = gitGripCell(t.git.float.Rect), gitPadAxis
		case t.git != nil && gitBoxAt(t.git.float.Rect, x, y):
			// The rest of the box is no divider and no rail either.
		default:
			if ds, ok := dragPress(t.snap, x, y); ok {
				zone, axis = ds.zone, ds.axis
			} else if railGripAt(t.snap, x, y) {
				zone, axis = layout.Rect{X: t.snap.Rail - 1, Y: 0, W: 1, H: t.snap.Rows - 2}, railPadAxis
			}
		}
	}
	if zone == t.padZone && axis == t.padAxis {
		return
	}
	t.padZone, t.padAxis = zone, axis
	t.dirty = true
}
func (t *tui) startDrag(d dragStart) {
	t.dragging = true
	t.padZone = layout.Rect{}
	t.dragFirst = d.first
	t.dragSecond = d.second
	t.dragAxis = d.axis
	t.dragStart = d.rect.X
	space := d.rect.W
	if d.axis == "col" {
		t.dragStart = d.rect.Y
		space = d.rect.H
	}
	t.dragSpace = space
	t.dragAt = time.Time{}
	t.dirty = true
}

// dragTo sends the split ratio the pointer asks for. Unless forced, it sends
// at most once every 30 ms; release forces the final position through.
func (t *tui) dragTo(x, y int, force bool) {
	// Two boxes of at least five cells need ten.
	if t.dragSpace < 10 {
		return
	}
	pos := x
	if t.dragAxis == "col" {
		pos = y
	}
	off := pos - t.dragStart
	if off < 5 {
		off = 5
	}
	if off > t.dragSpace-5 {
		off = t.dragSpace - 5
	}
	if !force && !t.dragAt.IsZero() && time.Since(t.dragAt) < dragEvery {
		return
	}
	t.dragAt = time.Now()
	ratio := float64(off) / float64(t.dragSpace)
	_ = t.conn.Send(wire.Msg{
		Type: "req", Action: "resize-split",
		Target: t.dragFirst, Other: t.dragSecond, Ratio: ratio,
	})
}

// startRailDrag begins a drag of the rail grip. It sends nothing: a click that
// never moves must not resize the rail.
func (t *tui) startRailDrag() {
	t.railDragging = true
	t.railDragAt = time.Time{}
	if t.snap != nil {
		t.railWidth = t.snap.Rail
	}
	t.padZone = layout.Rect{}
	t.padAxis = ""
	t.dirty = true
}

// railDragTo sends the rail width the pointer asks for. The thin rail is the
// narrowest a drag goes: hiding is the toggle's job, not a drag's. A width the
// drag already asked for is not sent again, so a press that never moved sends
// nothing. Unless forced, it sends at most once every 30 ms; a release forces
// the final width through.
func (t *tui) railDragTo(x int, force bool) {
	if t.snap == nil || t.conn == nil {
		return
	}
	w := x + 1
	if w < layout.CollapsedRail {
		w = layout.CollapsedRail
	}
	if m := layout.MaxRail(t.snap.Cols); w > m {
		w = m
	}
	if w == t.railWidth {
		return
	}
	if !force && !t.railDragAt.IsZero() && time.Since(t.railDragAt) < dragEvery {
		return
	}
	t.railDragAt = time.Now()
	t.railWidth = w
	_ = t.conn.Send(wire.Msg{Type: "req", Action: "set-rail", Index: w})
}

// tabBarClick consumes a mouse event over the tab bar. A left press on a tab
// sends select-window with the window index. A second press on the same tab
// within the double-click window opens the window rename prompt. A press
// elsewhere in the tab bar row is swallowed.
func (t *tui) tabBarClick(ev mouseEvent, x, y int) bool {
	if t.snap == nil {
		return false
	}
	bar := tabBarRect(t.snap)
	if bar.W < 1 || bar.H < 1 {
		return false
	}
	if y != bar.Y || x < bar.X || x >= bar.X+bar.W {
		return false
	}
	if ev.release {
		return true
	}
	// A right press over the tab bar opens no menu yet; the row belongs to the
	// window tabs. Swallow it so it never reaches a pane.
	if ev.btn&3 == 2 && ev.btn&32 == 0 && ev.btn&64 == 0 {
		return true
	}
	if ev.btn&3 != 0 || ev.btn&32 != 0 || ev.btn&64 != 0 {
		return true
	}
	it, ok := tabBarAt(t.snap, x, y, tabWidthFor(t.km()))
	if !ok {
		return true
	}
	now := time.Now()
	if now.Sub(t.lastTabClick) < 500*time.Millisecond &&
		t.lastTabClickPos.X == x && t.lastTabClickPos.Y == y {
		t.lastTabClick = time.Time{}
		seen := make(map[string]bool)
		var winID string
		idx := 0
		for _, p := range t.snap.All {
			if p.Workspace != t.snap.Workspace {
				continue
			}
			if !seen[p.Window] {
				seen[p.Window] = true
				if idx == it.Index {
					winID = p.Window
					break
				}
				idx++
			}
		}
		if winID != "" {
			t.openRenamePromptFor("window", winID, it.Name)
		}
		return true
	}
	t.lastTabClick = now
	t.lastTabClickPos = struct{ X, Y int }{x, y}
	if t.conn != nil {
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "select-window", Index: it.Index})
	}
	return true
}
