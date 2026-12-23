package client

import (
	"fmt"
	"math"
	"time"

	"dm/internal/layout"
	"dm/internal/wire"
)

// panEase is how long the drawn pan takes to walk to the target. A pan is one
// column at a time and the ease is the feel of it: 140ms is long enough to read
// as motion and short enough that a second keypress arrives mid flight.
const panEase = 140 * time.Millisecond

// panWindow is the wheel gesture window: the wheel pans at most one column in
// it, however many notches the terminal reports. A trackpad swipe or a fast
// wheel arrives as a burst of notches, sometimes all in one read, and a gesture
// is one move rather than one move per report. The window is panEase long, so
// at most one ease is ever in flight and the next notch lands on a camera at
// rest. Notches inside the window are dropped, not queued: the first notch of
// the window decides the direction and the column, so a jittery trackpad
// cannot cancel itself out and end still.
const panWindow = panEase

// easePan is the one piece of ease arithmetic: the drawn pan from -> to at t in
// 0..1, on a cubic ease out. t is clamped, 0 gives from and 1 gives to, and the
// curve is monotonic, so the pan never steps backwards. It is pure, so a test
// pins it without a clock.
func easePan(from, to int, t float64) int {
	if t <= 0 {
		return from
	}
	if t >= 1 {
		return to
	}
	u := 1 - t
	d := float64(to - from)
	return from + int(math.Round(d*(1-u*u*u)))
}

// viewArea is the rectangle the pane boxes live in: the one place the client
// asks for it, so the camera, the clamp and the focus rule all agree.
func viewArea(snap *wire.Snapshot) layout.Rect {
	return layout.PaneAreaForWithTabBar(snap.Cols, snap.Rows, snap.Rail)
}

// applyCamera records the raw strip rects a scroll mode snapshot carries, keeps
// the pan inside the strip's own range, follows the focus, and hands the
// translated rects to the rest of the client.
//
// t.strip holds the rects the server sent, before any translation. Every other
// reader in the client keeps reading snap.Panes[i].Rect, so the paint, the
// clipping, cellAt, paneAtBox, padZone, dragPress and the pane frame all
// translate for free.
func (t *tui) applyCamera(snap *wire.Snapshot) {
	if snap == nil || !snap.Scroll {
		// Leaving scroll mode forgets the camera: the rects the server sends
		// are the whole story again.
		t.pan, t.panTo, t.panFrom = 0, 0, 0
		t.panWheelAt = time.Time{}
		t.strip, t.stripOrder, t.stripTotal, t.stripGap, t.stripSnap = nil, nil, 0, 0, nil
		return
	}
	// A snapshot object applied twice keeps its first raw rects, so the
	// translation cannot be applied over itself and walk off the screen.
	if t.stripSnap != snap || t.strip == nil {
		t.recordStrip(snap)
	}
	area := viewArea(snap)
	// Focus follow: the pan that parks the focused column at the view's left
	// edge, the offset a pan step lands on, so the answering snapshot leaves
	// the camera where the pan put it. StripEnsureVisible takes the offset its
	// rects were laid out at, and the server lays them out at 0, so the target
	// depends on the focus alone and every snapshot answers the same one.
	target := layout.StripEnsureVisible(t.stripSpec(), t.strip, snap.Focus, area, 0)
	target = layout.StripPan(target, t.stripTotal, area.W)
	if target != t.panTo {
		t.panTo, t.panFrom, t.panAt = target, t.pan, t.panNow()
	}
	t.pan = layout.StripPan(t.pan, t.stripTotal, area.W)
	t.applyPan(snap)
}

// recordStrip keeps the rects a snapshot carried, in snapshot order, with the
// strip total and the gap the columns sit apart by. A shelved pane has no rect
// and is no column.
func (t *tui) recordStrip(snap *wire.Snapshot) {
	raw := make(map[string]layout.Rect, len(snap.Panes))
	order := make([]string, 0, len(snap.Panes))
	for _, p := range snap.Panes {
		if p.Shelf {
			continue
		}
		raw[p.ID] = p.Rect
		order = append(order, p.ID)
	}
	t.strip, t.stripOrder, t.stripSnap = raw, order, snap
	t.stripGap = stripGapOf(raw, order)
	t.stripTotal = layout.StripWidth(t.stripSpec(), t.stripGap)
}

// stripSpec is the strip shape the raw rects describe: one column per pane in
// snapshot order, its box width taken from the rect, and the gap between
// columns. The server sends content rects, so the box sits one border cell
// outside each, which BoxRect is the inverse of.
func (t *tui) stripSpec() layout.Strip {
	s := layout.Strip{Panes: t.stripOrder, Gap: t.stripGap}
	for _, id := range t.stripOrder {
		s.Widths = append(s.Widths, layout.BoxRect(t.strip[id], 1).W)
	}
	return s
}

// stripGapOf reads the gap between the first two columns off the rects, so the
// client never hardcodes what the server laid out. A strip of one column, or a
// pair with no room between them, falls back to the layout's own gap.
func stripGapOf(raw map[string]layout.Rect, order []string) int {
	if len(order) > 1 {
		a := layout.BoxRect(raw[order[0]], 1)
		b := layout.BoxRect(raw[order[1]], 1)
		if g := b.X - (a.X + a.W); g >= 0 {
			return g
		}
	}
	return layout.StripGap
}

// applyPan rewrites every pane rect from the raw strip at the current pan. It is
// the one place a pane rect is translated: a snapshot that is not in scroll mode
// is left exactly as the server sent it.
func (t *tui) applyPan(snap *wire.Snapshot) {
	if snap == nil || !snap.Scroll || t.strip == nil {
		return
	}
	for i := range snap.Panes {
		raw, ok := t.strip[snap.Panes[i].ID]
		if !ok {
			continue
		}
		snap.Panes[i].Rect = raw
		snap.Panes[i].Rect.X = raw.X - t.pan
	}
}

// setPan moves the camera, clamps it so neither end opens a blank column, and
// repaints from the raw strip. It reports whether the pan moved.
//
// The target is the authoritative value and the drawn pan walks to it: panAt is
// the start of the ease, panFrom where the drawn pan stood when it began. A
// target that arrives mid ease starts the new ease from wherever the drawn pan
// had reached, not from the old start, so a fast double key does not jump back.
func (t *tui) setPan(pan int) bool {
	if t.snap == nil || !t.snap.Scroll {
		return false
	}
	pan = layout.StripPan(pan, t.stripTotal, viewArea(t.snap).W)
	if pan == t.panTo {
		return false
	}
	t.panTo = pan
	t.panFrom = t.pan
	t.panAt = t.panNow()
	t.applyPan(t.snap)
	t.dirty = true
	return true
}

// panNow is the ease's clock: the test clock when one is set, time.Now otherwise.
func (t *tui) panNow() time.Time {
	if t.clock != nil {
		return t.clock()
	}
	return time.Now()
}

// panEasing reports whether the drawn pan is still walking to its target. The
// pacer asks it every tick: while it is true the ticker stays at the floor.
func (t *tui) panEasing() bool { return t.pan != t.panTo }

// stepPan advances the ease to now. One tick at or past the end snaps the pan to
// its target; a tick inside the ease draws the interpolated offset. It reports
// whether the drawn pan moved, so the tick marks the frame dirty only then and a
// tick inside the same 16ms step costs nothing.
func (t *tui) stepPan(now time.Time) bool {
	if !t.panEasing() {
		return false
	}
	elapsed := now.Sub(t.panAt)
	if elapsed >= panEase || elapsed < 0 {
		if t.pan == t.panTo {
			return false
		}
		t.pan = t.panTo
		t.applyPan(t.snap)
		return true
	}
	next := easePan(t.panFrom, t.panTo, float64(elapsed)/float64(panEase))
	if next == t.pan {
		return false
	}
	t.pan = next
	t.applyPan(t.snap)
	return true
}

// panColumn pans one column: right when step is positive, left when negative.
// It is the one place a pan step lands and it throttles nothing: the pan keys
// are discrete presses and take one column each, so three presses are three
// columns. The wheel gesture reaches it through panWheel, which drops the
// notches inside panWindow, so one gesture is one call.
// It lands on the next column along the strip and parks the camera at that
// column's own offset, the offset the focus rule answers for it, so a pan, a
// focus-dir, a rail click and a wheel notch all come to rest in one place.
//
// A pan that moves also focuses the column it lands on, so the row and the
// focus never disagree. A strip the view holds whole never pans: every column
// is already on screen. A pan that cannot move, at either end of the strip,
// sends nothing and leaves the focus where it was.
func (t *tui) panColumn(step int) {
	if t.snap == nil || !t.snap.Scroll || t.strip == nil || len(t.stripOrder) == 0 {
		return
	}
	if t.stripTotal <= viewArea(t.snap).W {
		// Every column is on screen, so there is no column to pan to.
		t.disarm()
		return
	}
	next := t.panColumnIndexAt(t.panTo) + step
	if next < 0 || next >= len(t.stripOrder) {
		t.disarm()
		return
	}
	// The camera may already rest at the offset the next column parks at: at a
	// share narrow enough that the strip clamp pins two columns to one offset,
	// the walk still advances the column and the focus goes with it.
	moved := t.setPan(t.parkPan(next))
	if id := t.stripOrder[next]; id != t.snap.Focus {
		t.focusPane(id)
		if !moved {
			t.dirty = true
		}
	}
	t.disarm()
}

// parkPan is the offset that parks column i at the view's left edge, clamped so
// neither end of the strip opens a blank column. It is the offset the focus
// rule answers for that column, so the place a pan comes to rest and the place
// the focus follow aims at are one number.
func (t *tui) parkPan(i int) int {
	if i < 0 || i >= len(t.stripOrder) {
		return 0
	}
	area := viewArea(t.snap)
	x := layout.BoxRect(t.strip[t.stripOrder[i]], 1).X
	return layout.StripPan(x-area.X, t.stripTotal, area.W)
}

// focusPane asks the session to focus a pane, the way a rail click does: the
// one focus request the pan, the wheel and the row all share.
func (t *tui) focusPane(id string) {
	if t.conn == nil || id == "" {
		return
	}
	_ = t.conn.Send(wire.Msg{Type: "req", Action: "focus", Target: id})
}

// panWheel claims the wheel over the pane area while scroll mode is on: the
// horizontal wheel with no modifier, and the vertical wheel with ctrl for a
// terminal that reports no horizontal wheel. One gesture pans one column, and
// the notches inside the gesture window are dropped. It reports whether the mux
// took the event, the way railWheel does, so a pane that claims the mouse still
// loses the gesture, and a dropped notch is claimed too: the pane must not see
// it as scrollback.
//
// The pan keys do not come through here: they are discrete presses and call
// panColumn directly, so three presses in a row are three columns.
//
// In tiled mode the wheel stays the pane's scrollback exactly as it was, and a
// wheel with no ctrl in scroll mode is still the pane's scrollback too.
func (t *tui) panWheel(ev mouseEvent, x, y int) bool {
	if t.snap == nil || !t.snap.Scroll || t.strip == nil || ev.release {
		return false
	}
	area := viewArea(t.snap)
	if x < area.X || x >= area.X+area.W || y < area.Y || y >= area.Y+area.H {
		return false
	}
	horiz := ev.btn&64 != 0 && ev.btn&3 >= 2
	ctrl := ev.btn&64 != 0 && ev.btn&16 != 0
	if !horiz && !ctrl {
		return false
	}
	step := 1
	if horiz {
		// 66 is the horizontal wheel left and 67 its right on the SGR encoding,
		// so the low bit says which way the notch turned.
		if ev.btn&1 == 0 {
			step = -1
		}
	} else if ev.btn&1 == 0 {
		// The vertical wheel turning up walks the strip back to the left.
		step = -1
	}
	now := t.panNow()
	if !t.panWheelAt.IsZero() && now.Sub(t.panWheelAt) < panWindow {
		// A notch inside the gesture window is dropped, whatever way it turns:
		// the first notch of the window already moved the camera.
		t.disarm()
		return true
	}
	t.panWheelAt = now
	t.panColumn(step)
	t.disarm()
	return true
}

// panInfo is the status bar's PAN row while scroll mode is on: which column the
// camera is on and how many there are, so the operator can tell one column from
// three at a glance. It reads the drawn pan, so the row walks with the ease.
func (t *tui) panInfo() string {
	if t.snap == nil || !t.snap.Scroll || len(t.stripOrder) == 0 {
		return ""
	}
	return fmt.Sprintf("PAN %d/%d", t.panColumnIndex()+1, len(t.stripOrder))
}

// panColumnIndex is the column the camera rests on: the column whose left edge
// sits nearest the view's left edge at the drawn pan.
func (t *tui) panColumnIndex() int { return t.panColumnIndexAt(t.pan) }

// panColumnIndexAt is the one column rule, read at an offset: the column whose
// parked offset sits nearest off, the first of them when two share one, because
// a narrow share clamps the last columns to the same offset. The PAN row reads
// it at the drawn pan, and a pan reads it at the target it lands on, so the row
// and the focus cannot disagree.
func (t *tui) panColumnIndexAt(off int) int {
	if len(t.stripOrder) == 0 {
		return 0
	}
	best, bestD := 0, math.MaxInt
	for i := range t.stripOrder {
		d := t.parkPan(i) - off
		if d < 0 {
			d = -d
		}
		// Two columns pinned to one offset by the clamp: the focused column of
		// the two is the one the camera rests on, so the row reads it and a pan
		// from it advances to the other.
		if d < bestD || (d == bestD && t.stripOrder[i] == t.snap.Focus) {
			best, bestD = i, d
		}
	}
	return best
}
