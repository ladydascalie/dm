package client

import (
	"dm/internal/layout"
	"dm/internal/wire"
)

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
		t.pan, t.panTo = 0, 0
		t.strip, t.stripOrder, t.stripTotal, t.stripGap, t.stripSnap = nil, nil, 0, 0, nil
		return
	}
	// A snapshot object applied twice keeps its first raw rects, so the
	// translation cannot be applied over itself and walk off the screen.
	if t.stripSnap != snap || t.strip == nil {
		t.recordStrip(snap)
	}
	area := viewArea(snap)
	// Focus follow: the least pan that puts the focused column inside the
	// view. StripEnsureVisible answers the offset it was given when the column
	// already sits inside, so this runs on every snapshot and costs nothing.
	t.pan = layout.StripEnsureVisible(t.stripSpec(), t.strip, snap.Focus, area, t.pan)
	t.pan = layout.StripPan(t.pan, t.stripTotal, area.W)
	t.panTo = t.pan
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
func (t *tui) setPan(pan int) bool {
	if t.snap == nil || !t.snap.Scroll {
		return false
	}
	pan = layout.StripPan(pan, t.stripTotal, viewArea(t.snap).W)
	if pan == t.pan {
		return false
	}
	t.pan, t.panTo = pan, pan
	t.applyPan(t.snap)
	t.dirty = true
	return true
}

// panColumn pans one column: right when step is positive, left when negative.
// The column's width is the focused pane's own, plus the gap, so a pan lands on
// the next column's edge rather than a few cells into it.
func (t *tui) panColumn(step int) {
	if t.snap == nil || !t.snap.Scroll || t.strip == nil {
		return
	}
	w := 0
	if r, ok := t.strip[t.snap.Focus]; ok {
		w = layout.BoxRect(r, 1).W + t.stripGap
	}
	if w <= 0 {
		w = layout.ColWidth(viewArea(t.snap).W) + t.stripGap
	}
	if !t.setPan(t.pan + step*w) {
		t.disarm()
		return
	}
	t.disarm()
}
