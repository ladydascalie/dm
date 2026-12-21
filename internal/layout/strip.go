package layout

import "math"

// MinColWidth is the narrowest a strip column may be, in cells. A column the
// share rule would take below it keeps the floor, so a narrow screen still
// shows a box it can paint.
const MinColWidth = 24

// ColShare is the share of the view width a column asks for. Half the view
// leaves the neighbouring column in sight while the focused one still reads.
const ColShare = 0.5

// StripGap is the blank cells between two strip columns: one, the same visible
// gap two adjacent boxes make, where each box brings its own border cell. See
// PadRect for the divider a split makes.
const StripGap = 1

// Strip is a pane strip: one pane per column, held in strip order with the
// width of each column and the gap between them. Column zero sits at the left
// end of the strip, and the camera offset is a caller's own: a strip rect is at
// absolute strip X, so the client can subtract its own offset at paint and hit
// test.
type Strip struct {
	Panes  []string `json:"panes,omitempty"`
	Widths []int    `json:"widths,omitempty"`
	Gap    int      `json:"gap,omitempty"`
}

// ColWidth is the one width rule: the column's share of the view, rounded
// down, and never under MinColWidth. It never returns zero or a negative
// width, however narrow the view.
func ColWidth(viewWidth int) int {
	w := int(math.Floor(float64(viewWidth) * ColShare))
	if w < MinColWidth {
		w = MinColWidth
	}
	return w
}

// NewStrip builds a strip holding one column per pane at viewWidth. Every
// column takes ColWidth(viewWidth), and the gap is StripGap.
func NewStrip(panes []string, viewWidth int) Strip {
	w := ColWidth(viewWidth)
	widths := make([]int, len(panes))
	for i := range widths {
		widths[i] = w
	}
	return Strip{
		Panes:  append([]string(nil), panes...),
		Widths: widths,
		Gap:    StripGap,
	}
}

// stripColWidth is column i's width: the width the strip holds, or the share
// rule's answer for areaW when the strip holds none.
func stripColWidth(s Strip, i, areaW int) int {
	if i < len(s.Widths) && s.Widths[i] > 0 {
		return s.Widths[i]
	}
	return ColWidth(areaW)
}

// StripRects assigns each pane of a strip its box. X starts at area.X minus
// the offset and then advances by the column's width plus gap; Y and H are the
// full area, so every column spans the whole view height. The rect written is
// the column's content rect from InsetBox, the way Layout writes a leaf, so a
// strip rect and a tree rect mean the same thing to a caller.
//
// A column wholly left of area.X or wholly right of area.X+area.W still gets
// its rect. The client clips; the server sizes each pane from its rect, so a
// column is sized before it scrolls in and nothing reflows on arrival.
func StripRects(s Strip, area Rect, gap, off int, out map[string]Rect) {
	if out == nil {
		return
	}
	if gap < 0 {
		gap = 0
	}
	x := area.X - off
	for i, id := range s.Panes {
		w := stripColWidth(s, i, area.W)
		box := Rect{X: x, Y: area.Y, W: w, H: area.H}
		out[id] = InsetBox(box, 0)
		x += w + gap
	}
}

// StripWidth is the whole strip width: every column plus the gap between each
// pair. An empty strip is zero wide. A strip that holds no width for a column
// counts it at MinColWidth.
func StripWidth(s Strip, gap int) int {
	if len(s.Panes) == 0 {
		return 0
	}
	if gap < 0 {
		gap = 0
	}
	total := gap * (len(s.Panes) - 1)
	for i := range s.Panes {
		total += stripColWidth(s, i, 0)
	}
	return total
}

// StripPan clamps a strip offset into [0, max(0, total-viewWidth)], so a pan
// never leaves a blank column at either end. An offset past the clamp returns
// the clamp; a negative one returns zero. A strip no wider than the view never
// pans.
func StripPan(off, total, viewWidth int) int {
	hi := total - viewWidth
	if hi < 0 {
		hi = 0
	}
	if off < 0 {
		return 0
	}
	if off > hi {
		return hi
	}
	return off
}

// StripEnsureVisible is the focus rule: it returns the offset that pans the
// least to put the pane's column inside [area.X, area.X+area.W]. A column
// wider than the view pins its left edge to the left edge of the view. It
// returns off unchanged when the pane is not in the strip, has no rect, or is
// already in view. The result is clamped by StripPan with the strip's own Gap.
func StripEnsureVisible(s Strip, rects map[string]Rect, pane string, area Rect, off int) int {
	i := stripIndexOf(s, pane)
	if i < 0 {
		return off
	}
	r, ok := rects[pane]
	if !ok {
		return off
	}
	// The rect is the column's content rect, so the column box sits one border
	// cell outside it: BoxRect is InsetBox's inverse.
	col := BoxRect(r, 1)
	left, right := col.X, col.X+col.W
	viewL, viewR := area.X, area.X+area.W
	switch {
	case col.W > area.W || left < viewL:
		// A column wider than the view pins its left edge to the view's left;
		// so does a column that starts left of the view.
		off += left - viewL
	case right > viewR:
		off += right - viewR
	default:
		return off
	}
	return StripPan(off, StripWidth(s, s.Gap), area.W)
}

// stripIndexOf is the pane's column, or -1 when the strip does not hold it.
func stripIndexOf(s Strip, pane string) int {
	for i, id := range s.Panes {
		if id == pane {
			return i
		}
	}
	return -1
}
