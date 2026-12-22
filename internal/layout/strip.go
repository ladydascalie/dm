package layout

// MinColWidth is the narrowest a strip column may be, in cells. A column the
// share rule would take below it keeps the floor, so a narrow screen still
// shows a box it can paint.
const MinColWidth = 24

// DefaultColShare is the share of the view width a scroll mode column takes
// when nothing names one: the whole view, so the column fills the pane area,
// border included, and one pane is on screen at a time. The operator sets
// another share with the scroll-size node.
const DefaultColShare = 100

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
	// Share is the column share of the view width, in percent. A strip saved or
	// sent carries it; zero, the value a strip with no share to name holds,
	// means DefaultColShare.
	Share int `json:"share,omitempty"`
}

// clampShare keeps a share inside 1 to 100 percent: a share past either end
// lands on the end, so a column is never asked for at zero percent or at more
// than the whole view.
func clampShare(share int) int {
	if share < 1 {
		return 1
	}
	if share > 100 {
		return 100
	}
	return share
}

// shareOf is the share a strip asks for: its own Share when it names one, else
// the default.
func shareOf(s Strip) int {
	if s.Share == 0 {
		return DefaultColShare
	}
	return clampShare(s.Share)
}

// ColWidth is the one width rule: the column's share of the view width, in
// percent, rounded down, and never under MinColWidth. The share is clamped to 1
// to 100, and an omitted share is the default, so a caller that reads its
// columns off the rects, as the client does, needs none. It never returns zero
// or a negative width, however narrow the view.
func ColWidth(viewWidth int, share ...int) int {
	pct := DefaultColShare
	if len(share) > 0 {
		pct = clampShare(share[0])
	}
	w := viewWidth * pct / 100
	if w < MinColWidth {
		w = MinColWidth
	}
	return w
}

// NewStrip builds a strip holding one column per pane at viewWidth and the
// given share of it. Every column takes ColWidth(viewWidth, share), the gap is
// StripGap, and the share lands on the strip so it travels with it. An omitted
// share is the default, which fills the view with one column. Only the server
// names a share; the client rebuilds a strip from rects, and a fixture with no
// share to set takes the default.
func NewStrip(panes []string, viewWidth int, share ...int) Strip {
	st := Strip{Panes: append([]string(nil), panes...), Gap: StripGap}
	if len(share) > 0 {
		st.Share = share[0]
	}
	w := ColWidth(viewWidth, shareOf(st))
	widths := make([]int, len(panes))
	for i := range widths {
		widths[i] = w
	}
	st.Widths = widths
	return st
}

// stripColWidth is column i's width: the width the strip holds, or the share
// rule's answer for areaW when the strip holds none.
func stripColWidth(s Strip, i, areaW int) int {
	if i < len(s.Widths) && s.Widths[i] > 0 {
		return s.Widths[i]
	}
	return ColWidth(areaW, shareOf(s))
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

// StripEnsureVisible is the focus rule: it returns the offset that parks the
// pane's column at the left edge of [area.X, area.X+area.W], the pan a step
// lands on, so a pan, a focus-dir, a rail click and a wheel notch all come to
// rest on the same place. A column wider than the view pins its left edge
// there too. A strip no wider than the view shows every column at once, so it
// keeps the offset 0 and nothing is parked. It returns off unchanged when the
// pane is not in the strip or has no rect. The result is clamped by StripPan
// with the strip's own Gap.
func StripEnsureVisible(s Strip, rects map[string]Rect, pane string, area Rect, off int) int {
	i := stripIndexOf(s, pane)
	if i < 0 {
		return off
	}
	r, ok := rects[pane]
	if !ok {
		return off
	}
	total := StripWidth(s, s.Gap)
	if total <= area.W {
		// Every column is in view: there is no column off screen to park.
		return StripPan(0, total, area.W)
	}
	// The rect is the column's content rect, so the column box sits one border
	// cell outside it: BoxRect is InsetBox's inverse.
	col := BoxRect(r, 1)
	// The rects were laid out at off, so the column's own start in strip
	// coordinates is its box X less the laid out origin, and the offset that
	// parks it is that start. It does not depend on off, so the same focus
	// answers the same offset every time.
	return StripPan(off+col.X-area.X, total, area.W)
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
