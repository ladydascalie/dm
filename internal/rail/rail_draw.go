package rail

import (
	"bytes"
	"fmt"
	"strings"

	"dm/internal/layout"
	"dm/internal/segment"
	"dm/internal/theme"
	"dm/internal/wire"
)

// RailControlSegs is the left run of the control row: the move a click makes.
// A rail wider than the thin one names the move and collapses. The thin rail
// shows the expand caret in the state glyph's column and leaves the rest
// blank, so a narrow rail loses no pane row to a label.
func RailControlSegs(th theme.Theme, compact bool, set theme.GlyphSet) []segment.Seg {
	if compact {
		caret := "▶"
		switch set {
		case theme.GlyphASCII:
			caret = ">"
		case theme.GlyphNerd:
			caret = "\uf0da"
		}
		return []segment.Seg{
			{Text: "  ", FG: th.Palette.RailDim},
			{Text: caret, FG: th.Palette.RailDim},
		}
	}
	mark := "◀ "
	switch set {
	case theme.GlyphASCII:
		mark = "< "
	case theme.GlyphNerd:
		mark = "\uf0d9 "
	}
	return []segment.Seg{
		{Text: mark, FG: th.Palette.RailDim},
		{Text: "collapse", FG: th.Palette.RailDim},
	}
}

// ClampOffset bounds a rail scroll offset to the rows the rail can show, so a
// list that just shrank never leaves the rail blank or a pane row out of
// reach. Every row above the control row carries an item, so one page is
// Rows-2 rows high.
func ClampOffset(snap *wire.Snapshot, off int) int {
	if snap == nil || snap.Rows < 3 || off <= 0 {
		return 0
	}
	max := len(RailItems(snap)) - (snap.Rows - 2)
	if max < 0 {
		max = 0
	}
	if off > max {
		return max
	}
	return off
}

// DrawRail paints the sidebar above the status bar. The rail paints its own
// background so contrast does not depend on the terminal theme. Rows past the
// screen are clipped, and every row is written into at most Rail columns. The
// last column above the control row is the grip strip, so no row paints there.
// A right run stands down whole before the left run elides, so the rail never
// paints half a field, and a window row's ladder gives up the field before the
// mark and the mark before the label. A Paint carries the frame's
// scroll offset, the row the pointer rests on (-1 when none), the live drag's
// hint (nil when none), and the window and the pane whose git marks a float has
// open (empty when none). The hovered row paints RailHoverBG, with the focused pane
// row keeping its stronger ground. A git mark rests in the quiet accent, takes
// the full accent under the pointer, and inverts while its float is up, so one
// mark at most ever says which box is open. The rows of a lifted window
// or workspace dim out of place, and the row the drop boundary rests above is
// replaced by an insertion line in the dragged project's accent, so the
// landing spot reads between the rows instead of lighting one.
func DrawRail(buf *bytes.Buffer, th theme.Theme, snap *wire.Snapshot, set theme.GlyphSet, paint Paint) {
	if snap == nil || snap.Rail <= 0 || snap.Cols < 1 || snap.Rows < 3 {
		return
	}
	f := &railFrame{
		th: th, snap: snap, set: set, paint: paint,
		items:     RailItems(snap),
		compact:   layout.RailCompact(snap.Rail),
		w:         snap.Rail,
		off:       ClampOffset(snap, paint.Off),
		hover:     paint.Hover,
		controlAt: snap.Rows - 2,
	}
	if f.hover < 0 || f.hover >= len(f.items) {
		f.hover = -1
	}
	f.gripAt = f.controlAt / 2
	// The status bar holds Rows-1 and the control holds Rows-2, so items draw
	// in rows 0..Rows-3 and clip there. Nothing overwrites the control row.
	for y := 0; y < snap.Rows-1; y++ {
		f.drawRow(buf, y)
	}
}

// railFrame is one frame of the rail while it is painted: the theme, the
// snapshot's rows, the rail's own switches and the pointer's state.
type railFrame struct {
	th        theme.Theme
	snap      *wire.Snapshot
	set       theme.GlyphSet
	paint     Paint
	items     []RailItem
	compact   bool
	w         int
	off       int
	hover     int
	controlAt int
	gripAt    int
}

// railRowPaint is the paint state of one drawn row: its ground and weight, the
// index of the run a git mark sits in, whether that run is the row's left one
// and whether the mark names a pane, and whether the mark is the one the open
// float belongs to.
type railRowPaint struct {
	bg       theme.RGB
	bold     bool
	markAt   int
	markLeft bool
	markPane bool
	markOpen bool
}

// railRowRuns is one composed row: its own run, the tail that follows it and
// yields first, and the run pinned to the right margin.
type railRowRuns struct {
	left  []segment.Seg
	right []segment.Seg
	tail  []segment.Seg
}

// drawRow paints row y: the control row when y is the bottom row, otherwise the
// item row the scroll offset puts there, or the row's own ground when the list
// is shorter than the screen. The grip strip owns the rail's last column above
// the control row, so no row paints there and the hover line never covers a
// label.
func (f *railFrame) drawRow(buf *bytes.Buffer, y int) {
	rowW := f.w
	if y < f.controlAt {
		rowW = f.w - 1
	}
	var runs railRowRuns
	r := railRowPaint{bg: f.th.Palette.RailBG, markAt: -1}
	if y == f.controlAt {
		runs.left = RailControlSegs(f.th, f.compact, f.set)
		if segment.SegCells(runs.left) > rowW {
			runs.left = segment.ElideSegs(f.th, runs.left, rowW)
		}
	} else if i := y + f.off; i < len(f.items) {
		runs, r = f.itemRuns(f.items[i], i, rowW)
	}
	// The drop boundary replaces its row with an insertion line in the
	// dragged project's accent, so the landing spot sits between the rows
	// it splits. A boundary past the list paints on the first empty row.
	if drop := f.paint.Drop; drop != nil && drop.Row >= 0 && y == drop.Row-f.off && y < f.controlAt &&
		!f.padRow(y+f.off) {
		runs = railRowRuns{left: railDropLine(f.th, drop, rowW, f.set)}
		r = railRowPaint{bg: f.th.Palette.RailBG, markAt: -1}
	}
	f.writeRow(buf, y, runs, r, rowW)
	if y < f.controlAt {
		f.writeGrip(buf, y, r.bg)
	}
	buf.WriteString("\x1b[0m")
}

// padRow reports whether item row i is a padding gap: a row that only pushes
// the shelf section down. A padding row answers no drop, so the insertion line
// never paints on it.
func (f *railFrame) padRow(i int) bool {
	return i >= 0 && i < len(f.items) && f.items[i].Pad
}

// itemRuns composes one item row and the paint state that goes with it: the
// project bar in the full rail, the row's own runs, the git mark the ladder
// kept and the ground the pointer and the folds give it.
func (f *railFrame) itemRuns(it RailItem, i, rowW int) (runs railRowRuns, r railRowPaint) {
	p := f.th.Palette
	r = railRowPaint{bg: p.RailBG, markAt: -1}
	// The full rail gives column 0 to the project bar. The thin rail paints no
	// project row and composes its own bar inside RailRow, so its rows keep
	// their width.
	itemW := rowW
	if !f.compact {
		runs.left = append(runs.left, RailBar(f.th, it))
		itemW = rowW - 1
	}
	l, right, tail := RailRow(f.th, it, itemW, f.compact, f.set)
	runs.left = append(runs.left, l...)
	runs.right, runs.tail = right, tail
	// A lifted row drops its fill and its emphasis: what the pointer carries is
	// in the air, so nothing under it answers.
	drop := f.paint.Drop
	lift := drop != nil && ((drop.Lift != "" && it.Window == drop.Lift) ||
		(drop.LiftWs != "" && it.Workspace == drop.LiftWs)) && it.Kind != Gap
	// A window row inside a repository carries the mark as the third run from
	// the end of its right run: the mark, one cell of air and the state. The
	// ladder may have dropped the mark whole, and the same rule decides both
	// here and in the hit test.
	if !f.compact && it.Kind == Window && it.InRepo && railGitMarkKept(it, itemW) &&
		len(runs.right) >= gitMarkCells+gitAirCells+1 {
		r.markAt = len(runs.right) - (gitMarkCells + gitAirCells + 1)
	}
	// A pane row in a repository of its own carries its own mark: the git cell
	// of a thin row, wherever the composition put it, and in the full rail the
	// cell before the state. The same rule decides it here and in the hit test.
	if it.Kind == Pane && it.PaneMark && it.InRepo {
		if f.compact {
			// The thin row answers the cell its composition painted, and a
			// rail too narrow to hold that cell carries no mark.
			if col := thinGitCol(itemW); col >= 0 && col < len(runs.left) {
				r.markAt, r.markLeft = col, true
			}
		} else if _, at := railPaneTail(f.th, it, itemW, f.set); at >= 0 && len(runs.right) > at {
			r.markAt = at
		}
		r.markPane = r.markAt >= 0
	}
	// A focused pane row paints its own background and every run bold. A
	// hovered row lights lightly; the gap row never lights, so a highlight
	// always means the row answers a click.
	switch {
	case lift:
		r.bg, r.bold = p.RailBG, false
	case (it.Kind == Pane || it.Kind == Shelf) && it.Focus:
		r.bg, r.bold = p.RailFocusBG, true
	case i == f.hover && it.Kind != Gap:
		r.bg = p.RailHoverBG
	}
	if r.markAt >= 0 && !lift {
		// One box at a time: a window mark says so on its own row and a
		// pane's own mark says so on its row.
		if r.markPane {
			r.markOpen = f.paint.OpenPane != "" && f.paint.OpenPane == it.Pane
		} else {
			r.markOpen = f.paint.Open != "" && f.paint.Open == it.Window
		}
	}
	if r.markAt >= 0 && (i == f.hover || r.markOpen) && !lift {
		// A clean row paints no mark until the pointer rests on it or its box
		// is open, so the facts box always has a cell to open from and keep.
		// The pointer takes the glyph to the full accent.
		marked := runs.right
		if r.markLeft {
			marked = runs.left
		}
		marked[r.markAt].Text = f.th.Glyphs.GitMark
		marked[r.markAt].FG = p.BarAccent
	}
	if lift {
		for j := range runs.left {
			runs.left[j].FG = p.RailDim
		}
		for j := range runs.right {
			runs.right[j].FG = p.RailDim
		}
		for j := range runs.tail {
			runs.tail[j].FG = p.RailDim
		}
	}
	return runs, r
}

// railDropLine is the insertion line a drop boundary paints: one glyph repeated
// across the row in the dragged project's accent.
func railDropLine(th theme.Theme, drop *Drop, rowW int, set theme.GlyphSet) []segment.Seg {
	line := th.Glyphs.BorderHorizontal
	if set == theme.GlyphASCII {
		line = "-"
	}
	return []segment.Seg{{
		Text: strings.Repeat(line, rowW),
		FG:   th.Accents[drop.Accent%len(th.Accents)],
	}}
}

// writeRow paints one composed row: its left run, its tail, the ground that
// fills the row's width and its right run at the margin. openAt inverts: the box
// fills with the accent and the glyph takes the rail's ground, and only the open
// mark is ever in that state.
func (f *railFrame) writeRow(buf *bytes.Buffer, y int, runs railRowRuns, r railRowPaint, rowW int) {
	p := f.th.Palette
	leftCells := segment.SegCells(runs.left) + segment.SegCells(runs.tail)
	rightCells := segment.SegCells(runs.right)
	openLeft, openRight := -1, -1
	if r.markOpen {
		if r.markLeft {
			openLeft = r.markAt
		} else {
			openRight = r.markAt
		}
	}
	writeRuns := func(runs []segment.Seg, openAt int) {
		for j, s := range runs {
			if r.markOpen && j == openAt {
				s.FG, s.BG = p.RailBG, p.BarAccent
				segment.Write(buf, s)
				continue
			}
			WriteRailSeg(buf, s, r.bg, r.bold)
		}
	}
	fmt.Fprintf(buf, "\x1b[%d;1H", y+1)
	buf.WriteString("\x1b[0m")
	buf.WriteString(r.bg.BG())
	writeRuns(runs.left, openLeft)
	writeRuns(runs.tail, -1)
	if n := rowW - leftCells - rightCells; n > 0 {
		buf.WriteString(strings.Repeat(" ", n))
	}
	writeRuns(runs.right, openRight)
}

// writeGrip paints the rail's grip strip: the grip glyph in the middle row
// above the control row and one column of ground on every other row.
func (f *railFrame) writeGrip(buf *bytes.Buffer, y int, bg theme.RGB) {
	fmt.Fprintf(buf, "\x1b[%d;%dH", y+1, f.w)
	buf.WriteString("\x1b[0m")
	buf.WriteString(bg.BG())
	if y == f.gripAt {
		buf.WriteString(f.th.Palette.RailDim.FG())
		buf.WriteString(f.th.Glyphs.Grip)
		return
	}
	buf.WriteString(" ")
}
