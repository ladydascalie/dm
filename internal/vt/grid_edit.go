package vt

// This file owns the grid's edits: the insert, delete and erase operations the
// CSI handlers call, and the repair that keeps a wide cluster whole.

// InsertCells shifts row y right from column x by n and blanks the n slots that
// open. The shift stops at column right, so the cells outside the left and
// right margins do not move. Cells pushed past right are dropped, and a wide
// cell split by the shift is blanked.
func (g *Grid) InsertCells(x, y, right, n int) {
	if x < 0 || x >= g.cols || y < 0 || y >= g.rows || n <= 0 {
		return
	}
	if right >= g.cols {
		right = g.cols - 1
	}
	if x > right {
		return
	}
	if n > right-x+1 {
		n = right - x + 1
	}
	line := g.lines[y]
	shiftAndBlankCells(line[x+n:right+1], line[x:right+1-n], line[x:x+n])
	g.repairLine(y)
}

// DeleteCells shifts row y left from column x, dropping n cells, and blanks the
// n slots that open at column right. The shift stops at right, so the cells
// outside the left and right margins do not move. A wide cell split by the
// shift is blanked.
func (g *Grid) DeleteCells(x, y, right, n int) {
	if x < 0 || x >= g.cols || y < 0 || y >= g.rows || n <= 0 {
		return
	}
	if right >= g.cols {
		right = g.cols - 1
	}
	if x > right {
		return
	}
	if n > right-x+1 {
		n = right - x + 1
	}
	line := g.lines[y]
	shiftAndBlankCells(line[x:right+1-n], line[x+n:right+1], line[right-n+1:right+1])
	g.repairLine(y)
}

// shiftAndBlankCells copies dst from src and blanks the slots the shift opened.
func shiftAndBlankCells(dst, src, opened []Cell) {
	copy(dst, src)
	blank := blankCell(DefaultStyle())
	for i := range opened {
		opened[i] = blank
	}
}

// InsertColumns inserts n blank columns at column x on every row from top to
// bottom, between the left and right margins. The cells to the left and right
// of the margins and the rows outside top to bottom do not move.
func (g *Grid) InsertColumns(x, top, bottom, left, right, n int) {
	if x < 0 || x >= g.cols || n <= 0 {
		return
	}
	top = clamp(top, 0, g.rows-1)
	bottom = clamp(bottom, 0, g.rows-1)
	left = clamp(left, 0, g.cols-1)
	right = clamp(right, 0, g.cols-1)
	if top > bottom || left > right || x < left || x > right {
		return
	}
	if n > right-x+1 {
		n = right - x + 1
	}
	blank := blankCell(DefaultStyle())
	for y := top; y <= bottom; y++ {
		line := g.lines[y]
		copy(line[x+n:right+1], line[x:right+1-n])
		for i := x; i < x+n; i++ {
			line[i] = blank
		}
		g.repairLine(y)
	}
}

// DeleteColumns deletes n columns at column x on every row from top to bottom,
// between the left and right margins. The cells to the left and right of the
// margins and the rows outside top to bottom do not move.
func (g *Grid) DeleteColumns(x, top, bottom, left, right, n int) {
	if x < 0 || x >= g.cols || n <= 0 {
		return
	}
	top = clamp(top, 0, g.rows-1)
	bottom = clamp(bottom, 0, g.rows-1)
	left = clamp(left, 0, g.cols-1)
	right = clamp(right, 0, g.cols-1)
	if top > bottom || left > right || x < left || x > right {
		return
	}
	if n > right-x+1 {
		n = right - x + 1
	}
	blank := blankCell(DefaultStyle())
	for y := top; y <= bottom; y++ {
		line := g.lines[y]
		copy(line[x:right+1-n], line[x+n:right+1])
		for i := right - n + 1; i <= right; i++ {
			line[i] = blank
		}
		g.repairLine(y)
	}
}

// InsertLines opens n blank rows at row y inside the scroll region, pushing the
// rows below down and dropping the ones that leave the bottom. Only the columns
// between the left and right margins move; the cells outside them stay put. A
// row outside the region does nothing.
func (g *Grid) InsertLines(y, n int) {
	r := g.scroll
	if y < r.Top || y > r.Bottom || n <= 0 {
		return
	}
	if n > r.Bottom-y+1 {
		n = r.Bottom - y + 1
	}
	for row := r.Bottom; row >= y+n; row-- {
		copy(g.lines[row][r.Left:r.Right+1], g.lines[row-n][r.Left:r.Right+1])
	}
	blank := blankCell(DefaultStyle())
	for row := y; row < y+n; row++ {
		for x := r.Left; x <= r.Right; x++ {
			g.lines[row][x] = blank
		}
	}
	copy(g.wrapped[y+n:r.Bottom+1], g.wrapped[y:r.Bottom-n+1])
	for row := y; row < y+n; row++ {
		g.wrapped[row] = false
	}
}

// DeleteLines removes n rows at row y inside the scroll region, pulling the
// rows below up and blanking the ones that enter at the bottom. Only the
// columns between the left and right margins move; the cells outside them stay
// put. A row outside the region does nothing.
func (g *Grid) DeleteLines(y, n int) {
	r := g.scroll
	if y < r.Top || y > r.Bottom || n <= 0 {
		return
	}
	if n > r.Bottom-y+1 {
		n = r.Bottom - y + 1
	}
	for row := y; row <= r.Bottom-n; row++ {
		copy(g.lines[row][r.Left:r.Right+1], g.lines[row+n][r.Left:r.Right+1])
	}
	blank := blankCell(DefaultStyle())
	for row := r.Bottom - n + 1; row <= r.Bottom; row++ {
		for x := r.Left; x <= r.Right; x++ {
			g.lines[row][x] = blank
		}
	}
	copy(g.wrapped[y:r.Bottom-n+1], g.wrapped[y+n:r.Bottom+1])
	for row := r.Bottom - n + 1; row <= r.Bottom; row++ {
		g.wrapped[row] = false
	}
}

// Clear blanks every cell. Cursor, modes and tab stops are untouched.
func (g *Grid) Clear() {
	g.lost("clear")
	for y := range g.lines {
		g.lines[y] = newLine(g.cols, DefaultStyle())
	}
	g.wrapped = make([]bool, g.rows)
}

// Fill stores one cluster in every cell, as DECALN does with the letter E. The
// cursor moves home and the margins return to the whole grid.
func (g *Grid) Fill(content string) {
	g.lost("fill")
	c := NewCell(content, DefaultStyle())
	for y := range g.lines {
		for x := range g.lines[y] {
			g.lines[y][x] = c
		}
	}
	g.resetScrollRegion()
	g.cursor = Cursor{Visible: true}
	g.wrapped = make([]bool, g.rows)
}
