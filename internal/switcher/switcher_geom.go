package switcher

import (
	"dm/internal/layout"
	"dm/internal/wire"
)

// PaletteRect centres the float at 80% by 70%, clamped so its box always fits
// on screen. It moved here from pal.go with the same rule; a caller that does
// not own the whole screen asks for the rect it opens the switcher with.
func PaletteRect(cols, rows int) layout.Rect {
	w, h := cols*8/10, rows*7/10
	if w > 132 {
		w = 132
	}
	if h > 40 {
		h = 40
	}
	if w > cols-4 {
		w = cols - 4
	}
	if h > rows-3 {
		h = rows - 3
	}
	if w < 20 {
		w = 20
	}
	if h < 6 {
		h = 6
	}
	if w > cols {
		w = cols
	}
	if h > rows {
		h = rows
	}
	return layout.Rect{X: (cols - w) / 2, Y: (rows - h) / 2, W: w, H: h}
}

// switcherLayout is the cell geometry of one float: the box, the query row, the
// column header, the body, the footer hint row and, when the float is wide
// enough, the columns the preview takes on the right of the split.
type switcherLayout struct {
	r      layout.Rect // the float's outer rect, the box border included
	inner  layout.Rect // inside the border
	queryY int         // the query row
	headY  int         // the column names
	bodyY  int         // the first table row
	bodyH  int         // how many table rows fit
	footY  int         // the footer hint row, -1 when the float has no room
	listW  int         // the table's width

	preview bool // the band is shown
	down    bool // the band sits under the table rather than beside it
	ruleX   int  // the vertical rule between the table and the preview
	ruleY   int  // the horizontal rule above the band under the table
	prevX   int  // the preview band's first column
	prevY   int  // the preview band's first row
	prevW   int  // the preview band's width
	prevH   int  // the preview band's height
}

// hasRow reports whether a row falls inside the inner rect.
func (l switcherLayout) hasRow(y int) bool {
	return y >= l.inner.Y && y < l.inner.Y+l.inner.H
}

// switcherLayoutOf measures the float. A switcher opened without a rect takes
// PaletteRect, and the rect is clamped to the screen so no row writes off it.
func switcherLayoutOf(s *Switcher, snap *wire.Snapshot) switcherLayout {
	r := s.Rect
	if r.W <= 0 || r.H <= 0 {
		r = PaletteRect(snap.Cols, snap.Rows)
	}
	r = layout.ClampRect(r, snap.Cols, snap.Rows)
	s.Rect = r
	l := switcherLayout{
		r:      r,
		inner:  layout.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2},
		queryY: r.Y + 1,
		headY:  r.Y + 2,
		bodyY:  r.Y + 3,
		footY:  r.Y + r.H - 2,
		listW:  r.W - 2,
	}
	// A float too short for the footer gives its last inner row to the body.
	if l.inner.H < 3 || l.footY >= l.inner.Y+l.inner.H {
		l.footY = -1
	}
	if l.footY >= 0 {
		l.bodyH = l.footY - l.bodyY
		if l.bodyH < 0 {
			l.bodyH = 0
		}
	}
	if !s.PreviewOn() {
		return l
	}
	if s.peekDown {
		// The band takes its share of the body height, and the rule above it
		// is one row. A body with no room for the table floor, the rule and
		// the band floor keeps no band at all.
		avail := 0
		if l.footY >= 0 {
			avail = l.footY - l.bodyY
		}
		band := downBandRows(avail, s.ratio)
		if band <= 0 {
			return l
		}
		l.preview, l.down = true, true
		l.prevX, l.prevW, l.prevH = l.inner.X, l.inner.W, band
		l.ruleY = l.bodyY + avail - 1 - band
		l.prevY = l.ruleY + 1
		l.bodyH = l.ruleY - l.bodyY
		return l
	}
	prevW := l.inner.W * s.ratio / 100
	listW := l.inner.W - prevW - 1
	if listW < 12 {
		// A table narrower than this cannot name its columns, so the
		// preview gives way instead of eating it.
		listW = 12
		prevW = l.inner.W - listW - 1
	}
	if prevW >= 4 && listW >= 4 {
		l.preview = true
		l.listW = listW
		l.prevW, l.prevH = prevW, l.bodyH
		l.ruleX = l.inner.X + listW
		l.prevX = l.ruleX + 1
		l.prevY = l.bodyY
	}
	return l
}

// switcherHead names the columns, in the table's order.
var switcherHead = [7]string{"#", "proj", "agent", "git", "status", "time", "title"}

// switcherColumnFloor is the least width a column keeps while the table shrinks.
// switcherColumnFloor keeps the status word whole: a table that elides the
// state has lost the one thing the dashboard exists to show.
var switcherColumnFloor = [6]int{1, 4, 4, 4, 9, 4}

// switcherTitleFloor is the least room the title column keeps while the others
// shrink, so a narrow table still shows part of a name.
const switcherTitleFloor = 8

// switcherColumns returns the cell width of each column for a table w cells
// wide: the jump digit, project, agent, git, status, time and title. The title
// takes whatever the others leave; when they do not fit, the widest column
// gives a cell up until they do, and the title never drops under one mark.
func switcherColumns(w int) [7]int {
	out := [6]int{1, 10, 14, 8, 10, 4}
	for sum6(out)+len(out)+switcherTitleFloor > w {
		idx := -1
		for i := 0; i < len(out); i++ {
			if out[i] <= switcherColumnFloor[i] {
				continue
			}
			if idx < 0 || out[i]-switcherColumnFloor[i] >= out[idx]-switcherColumnFloor[idx] {
				idx = i
			}
		}
		if idx < 0 {
			for i := 0; i < len(out); i++ {
				if out[i] > 1 && (idx < 0 || out[i] > out[idx]) {
					idx = i
				}
			}
		}
		if idx < 0 {
			break
		}
		out[idx]--
	}
	title := w - sum6(out) - len(out)
	if title < 1 {
		title = 1
	}
	return [7]int{out[0], out[1], out[2], out[3], out[4], out[5], title}
}

// sum6 is the cell width of the six fixed columns.
func sum6(c [6]int) int {
	n := 0
	for _, v := range c {
		n += v
	}
	return n
}
