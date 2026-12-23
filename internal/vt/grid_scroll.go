package vt

// This file owns the grid's scrolling: whole rows, the margin columns, and the
// counters a caller reads to place its output.

// shiftColumns moves the retained columns from src to dst and blanks the cells
// they uncover. The offsets are grid columns, not offsets within the region.
func (g *Grid) shiftColumns(n, src, dst int) {
	r := g.scroll
	span := r.Right - r.Left + 1 - n
	blank := blankCell(DefaultStyle())
	for y := r.Top; y <= r.Bottom; y++ {
		line := g.lines[y]
		copy(line[dst:dst+span], line[src:src+span])
		for x := r.Left; x < dst; x++ {
			line[x] = blank
		}
		for x := dst + span; x <= r.Right; x++ {
			line[x] = blank
		}
		g.repairLine(y)
	}
}

// ScrollColumnsRight shifts the scroll region's columns right by n and blanks
// the columns that enter at the left. Used by DECBI.
func (g *Grid) ScrollColumnsRight(n int) {
	r := g.scroll
	width := r.Right - r.Left + 1
	if n <= 0 || width <= 0 {
		return
	}
	if n > width {
		n = width
	}
	g.shiftColumns(n, r.Left, r.Left+n)
}

// ScrollColumnsLeft shifts the scroll region's columns left by n and blanks the
// columns that enter at the right. Used by DECFI.
func (g *Grid) ScrollColumnsLeft(n int) {
	r := g.scroll
	width := r.Right - r.Left + 1
	if n <= 0 || width <= 0 {
		return
	}
	if n > width {
		n = width
	}
	g.shiftColumns(n, r.Left+n, r.Left)
}

// ScrollUp moves the scroll region's rows up by n and fills the rows that enter
// at the bottom with blanks. Only the columns between the left and right
// margins move; the cells outside them and the rows outside the region stay
// put.
func (g *Grid) ScrollUp(n int) {
	r := g.scroll
	height := r.Bottom - r.Top + 1
	if n <= 0 || height <= 0 {
		return
	}
	if n > height {
		n = height
	}
	if g.tap != nil {
		// Only a scroll of the whole width from the top row moves whole rows off
		// the screen. Any other scroll moves the cells of a region, which is not
		// a row leaving, so it is reported as content the log cannot place.
		if r.Top == 0 && r.Left == 0 && r.Right == g.cols-1 {
			rows := make([]OffRow, n)
			for i := range rows {
				rows[i] = g.rowOff(r.Top + i)
			}
			g.tap.RowsOff(rows)
		} else {
			g.tap.ContentLost("region", n)
		}
	}
	g.scrolls += n
	for y := r.Top; y <= r.Bottom-n; y++ {
		copy(g.lines[y][r.Left:r.Right+1], g.lines[y+n][r.Left:r.Right+1])
	}
	blank := blankCell(DefaultStyle())
	for y := r.Bottom - n + 1; y <= r.Bottom; y++ {
		for x := r.Left; x <= r.Right; x++ {
			g.lines[y][x] = blank
		}
	}
	copy(g.wrapped[r.Top:r.Bottom-n+1], g.wrapped[r.Top+n:r.Bottom+1])
	for y := r.Bottom - n + 1; y <= r.Bottom; y++ {
		g.wrapped[y] = false
	}
}

// ScrollDown moves the scroll region's rows down by n and fills the rows that
// enter at the top with blanks. Only the columns between the left and right
// margins move; the cells outside them and the rows outside the region stay
// put.
func (g *Grid) ScrollDown(n int) {
	r := g.scroll
	height := r.Bottom - r.Top + 1
	if n <= 0 || height <= 0 {
		return
	}
	if n > height {
		n = height
	}
	if g.tap != nil {
		if r.Top == 0 && r.Bottom == g.rows-1 && r.Left == 0 && r.Right == g.cols-1 {
			g.tap.RowsDown(n)
		} else {
			g.tap.ContentLost("region", n)
		}
	}
	g.scrolls -= n
	for y := r.Bottom; y >= r.Top+n; y-- {
		copy(g.lines[y][r.Left:r.Right+1], g.lines[y-n][r.Left:r.Right+1])
	}
	blank := blankCell(DefaultStyle())
	for y := r.Top; y < r.Top+n; y++ {
		for x := r.Left; x <= r.Right; x++ {
			g.lines[y][x] = blank
		}
	}
	copy(g.wrapped[r.Top+n:r.Bottom+1], g.wrapped[r.Top:r.Bottom-n+1])
	for y := r.Top; y < r.Top+n; y++ {
		g.wrapped[y] = false
	}
}

// Scrolls returns the rows the grid has scrolled up, less the rows it has
// scrolled down. Added to the cursor row it names the cursor's absolute output
// row.
func (g *Grid) Scrolls() int { return g.scrolls }

// AltTransitions returns the number of successful alternate-screen switches.
func (g *Grid) AltTransitions() int { return g.altTransitions }
