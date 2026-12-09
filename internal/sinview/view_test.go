package sinview

// The model's tests: the frame's geometry and the keys that move it. No test
// here opens a terminal, so the model is the whole subject.

import (
	"bytes"
	"strings"
	"testing"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/tui"
	"dm/internal/vt"
)

// frameAt builds the frame at one size.
func frameAt(cols, rows int) model {
	m := newModel("main")
	m.cols, m.rows = cols, rows
	return m
}

// TestFrameFillsThePane pins the layout: every row of the pane is written, and
// every row is exactly cols wide.
func TestFrameFillsThePane(t *testing.T) {
	sizes := [][2]int{{100, 30}, {80, 24}, {40, 12}, {20, 8}, {8, 4}, {3, 8}, {2, 4}, {1, 4}}
	for _, size := range sizes {
		m := frameAt(size[0], size[1])
		rows := m.frame()
		if len(rows) != size[1] {
			t.Fatalf("%dx%d: %d rows, want %d", size[0], size[1], len(rows), size[1])
		}
		for y, r := range rows {
			if got := segment.SegCells(r.segs); got != size[0] {
				t.Errorf("%dx%d row %d: %d cells, want %d", size[0], size[1], y, got, size[0])
			}
		}
	}
}

// TestBandCoversTheContentWidth pins the accept: the human turn is a filled
// band that reaches the last content cell, not a highlight behind the text.
func TestBandCoversTheContentWidth(t *testing.T) {
	m := frameAt(100, 30)
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	band := 0
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		if !sameRGB(grid.Cell(l.margin, y).Style.Bg, th.Palette.RailFocusBG) {
			continue
		}
		band++
		for x := l.margin; x < l.margin+l.width; x++ {
			if !sameRGB(grid.Cell(x, y).Style.Bg, th.Palette.RailFocusBG) {
				t.Fatalf("band row %d: cell %d has ground %+v, want the focus ground", y, x, grid.Cell(x, y).Style.Bg)
			}
		}
		if sameRGB(grid.Cell(0, y).Style.Bg, th.Palette.RailFocusBG) {
			t.Errorf("band row %d paints the left margin", y)
		}
		if sameRGB(grid.Cell(99, y).Style.Bg, th.Palette.RailFocusBG) {
			t.Errorf("band row %d paints the right margin", y)
		}
	}
	if band == 0 {
		t.Fatal("no row carries the band")
	}
}

// bandText is the band's text rows, top to bottom, blank band rows dropped.
func bandText(t *testing.T, m model) []string {
	t.Helper()
	l := m.layoutOf()
	grid := testutilGrid(t, m)
	var lines []string
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		if !sameRGB(grid.Cell(l.margin, y).Style.Bg, th.Palette.RailFocusBG) {
			continue
		}
		var row strings.Builder
		for x := l.margin + 2; x < l.margin+l.width; x++ {
			row.WriteString(grid.Cell(x, y).Content)
		}
		if line := strings.TrimRight(row.String(), " "); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// TestBandWrapsTheTurn pins the band's width: a turn wider than the inset
// column wraps onto further band rows instead of being clipped, and a body with
// room for only one blank row keeps the whole turn. The 20x8 body holds three
// text rows and one blank, so the blank rows never crowd the text out.
func TestBandWrapsTheTurn(t *testing.T) {
	for _, size := range [][2]int{{30, 12}, {20, 8}} {
		m := frameAt(size[0], size[1])
		l := m.layoutOf()
		if cells.Cells(humanTurn) <= l.width-4 {
			t.Fatalf("%dx%d: the content is %d cells, too wide to prove a wrap", size[0], size[1], l.width-4)
		}
		lines := bandText(t, m)
		if len(lines) < 2 {
			t.Fatalf("%dx%d: the turn took %d band rows, want at least two:\n%s", size[0], size[1], len(lines), m.view())
		}
		if got := strings.Join(lines, " "); got != humanTurn {
			t.Errorf("%dx%d: the band reads %q, want %q", size[0], size[1], got, humanTurn)
		}
	}
}

// TestToolBlockBorderCloses pins the block: a top border with the title, body
// rows between verticals, and a bottom border that spans the content width.
func TestToolBlockBorderCloses(t *testing.T) {
	m := frameAt(100, 30)
	l := m.layoutOf()
	lines := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")
	content := func(y int) string { return strings.TrimSuffix(lines[y][l.margin:], " ") }

	top, bottom := -1, -1
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		line := content(y)
		if strings.HasPrefix(line, th.Glyphs.BorderTopLeft) {
			top = y
		}
		if strings.HasPrefix(line, th.Glyphs.BorderBottomLeft) {
			bottom = y
		}
	}
	if top < 0 || bottom < 0 {
		t.Fatalf("no bordered block in the body:\n%s", m.view())
	}
	if !strings.HasPrefix(content(top), th.Glyphs.BorderTopLeft+" ") {
		t.Errorf("top border does not open with the corner: %q", content(top))
	}
	if !strings.HasSuffix(content(top), th.Glyphs.BorderTopRight) {
		t.Errorf("top border does not close: %q", content(top))
	}
	if !strings.Contains(content(top), toolName) {
		t.Errorf("top border carries no title: %q", content(top))
	}
	wantBottom := th.Glyphs.BorderBottomLeft + strings.Repeat(th.Glyphs.BorderHorizontal, l.width-2) + th.Glyphs.BorderBottomRight
	if content(bottom) != wantBottom {
		t.Errorf("bottom border is %q, want %q", content(bottom), wantBottom)
	}
	for y := top + 1; y < bottom; y++ {
		line := content(y)
		if !strings.HasPrefix(line, th.Glyphs.BorderVertical) || !strings.HasSuffix(line, th.Glyphs.BorderVertical) {
			t.Errorf("block row %d does not sit between verticals: %q", y, line)
		}
	}
}

// TestPromptRowHoldsTheCursor pins the caret: the prompt row carries a
// reverse-video cell at the caret column, and the typed text sits before it.
func TestPromptRowHoldsTheCursor(t *testing.T) {
	m := frameAt(40, 12)
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	cell := grid.Cell(l.margin+2, l.prompt)
	if cell.Style.Attrs&vt.Reverse == 0 {
		t.Fatalf("the empty prompt's caret cell is not reverse video: %+v", cell)
	}
	if !sameRGB(cell.Style.Bg, th.Palette.RailBG) {
		t.Errorf("the caret cell's ground is %+v, want the rail ground", cell.Style.Bg)
	}

	m, action := m.key(tui.Key{Name: "a"})
	if action != actionNone {
		t.Fatalf("a typed rune asked for action %v", action)
	}
	grid = testutilGrid(t, m)
	if got := grid.Cell(l.margin+2, l.prompt).Content; got != "a" {
		t.Errorf("the typed rune is %q, want a", got)
	}
	caret := grid.Cell(l.margin+2+m.caret, l.prompt)
	if caret.Style.Attrs&vt.Reverse == 0 {
		t.Fatalf("the caret did not move past the typed rune: %+v", caret)
	}
}

// TestBandAndBlockShareTheContentColumn pins the body's one column: the band
// and the tool block open on the first content cell and close on the last, so
// the turn and its tool call read as one column of text.
func TestBandAndBlockShareTheContentColumn(t *testing.T) {
	m := frameAt(100, 30)
	l := m.layoutOf()
	grid := testutilGrid(t, m)
	left, right := l.margin, l.margin+l.width-1

	leftEdges := th.Glyphs.BorderVertical + th.Glyphs.BorderTopLeft + th.Glyphs.BorderBottomLeft
	rightEdges := th.Glyphs.BorderVertical + th.Glyphs.BorderTopRight + th.Glyphs.BorderBottomRight
	band, block := 0, 0
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		lc, rc := grid.Cell(left, y), grid.Cell(right, y)
		if sameRGB(lc.Style.Bg, th.Palette.RailFocusBG) {
			band++
			if !sameRGB(rc.Style.Bg, th.Palette.RailFocusBG) {
				t.Fatalf("band row %d: the band opens on column %d and stops before %d", y, left, right)
			}
			continue
		}
		if strings.Contains(leftEdges, lc.Content) {
			block++
			if !strings.Contains(rightEdges, rc.Content) {
				t.Fatalf("block row %d: the left border is on %d and the right border is not on %d: %q", y, left, right, rc.Content)
			}
			continue
		}
		if lc.Content != " " {
			t.Errorf("body row %d starts on %q, which is neither band, block nor ground", y, lc.Content)
		}
	}
	if band == 0 {
		t.Fatalf("no band row in the body:\n%s", m.view())
	}
	if block == 0 {
		t.Fatalf("no block row in the body:\n%s", m.view())
	}
}

// TestPromptRowKeepsTheCaretOnWideRunes pins the caret in cells: a wide rune
// takes two columns, so the caret lands after both and never splits one.
func TestPromptRowKeepsTheCaretOnWideRunes(t *testing.T) {
	m := frameAt(40, 12)
	for _, name := range []string{"日", "本"} {
		m, _ = m.key(tui.Key{Name: name})
	}
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	for i, want := range []string{"日", "本"} {
		if got := grid.Cell(l.margin+2+i*2, l.prompt).Content; got != want {
			t.Fatalf("prompt cell %d carries %q, want %q", l.margin+2+i*2, got, want)
		}
	}
	// Two wide runes are four cells, so the caret sits on the fifth.
	caret := grid.Cell(l.margin+2+4, l.prompt)
	if caret.Style.Attrs&vt.Reverse == 0 {
		t.Fatalf("the caret did not follow the wide runes: %+v", caret)
	}
	if caret.Content != " " {
		t.Errorf("the caret cell paints %q, want a blank", caret.Content)
	}
	if last := grid.Cell(l.margin+l.width-1, l.prompt); last.Style.Attrs&vt.Reverse != 0 {
		t.Errorf("the caret also landed on the last content cell")
	}

	// A caret on a wide rune sits on its first cell: the cell is reverse video
	// and still paints the rune whole.
	m, _ = m.key(tui.Key{Name: "left"})
	grid = testutilGrid(t, m)
	onRune := grid.Cell(l.margin+2+2, l.prompt)
	if onRune.Style.Attrs&vt.Reverse == 0 {
		t.Fatalf("the caret on a wide rune is not reverse video: %+v", onRune)
	}
	if onRune.Content != "本" {
		t.Errorf("the caret cell paints %q, want the wide rune", onRune.Content)
	}
	if next := grid.Cell(l.margin+2+3, l.prompt); next.Content != "本" {
		t.Errorf("the wide rune lost its second cell: %q", next.Content)
	}
}

// TestPromptLimitCountsCells pins the line cap in cells: two wide runes fill a
// four-cell prompt, and the next rune is refused.
func TestPromptLimitCountsCells(t *testing.T) {
	m := frameAt(8, 4)
	if got := m.promptLimit(); got != 4 {
		t.Fatalf("the prompt limit is %d cells, want 4", got)
	}
	for _, name := range []string{"日", "本"} {
		m, _ = m.key(tui.Key{Name: name})
	}
	if len(m.prompt) != 2 || m.caret != 2 {
		t.Fatalf("two wide runes left %q caret %d, want two runes and caret 2", string(m.prompt), m.caret)
	}
	m, _ = m.key(tui.Key{Name: "x"})
	if len(m.prompt) != 2 {
		t.Fatalf("a rune past the cell cap was inserted: %q", string(m.prompt))
	}
}

// TestHeaderAndFooterCarryTheBill pins the two facts every frame names.
func TestHeaderAndFooterCarryTheBill(t *testing.T) {
	m := frameAt(100, 30)
	l := m.layoutOf()
	view := m.view()
	header := strings.Split(view, "\n")[l.header]
	if !strings.Contains(header, "sin · main · "+modelName) {
		t.Errorf("header is %q", header)
	}
	if !strings.Contains(header, billText) {
		t.Errorf("header carries no bill: %q", header)
	}
	footer := strings.Split(view, "\n")[l.footer]
	if !strings.Contains(footer, billText) {
		t.Errorf("footer carries no bill: %q", footer)
	}
	if !strings.Contains(footer, "quit") || !strings.Contains(footer, "cancel") {
		t.Errorf("footer carries no keys: %q", footer)
	}
}

// TestKeys: q quits, esc cancels, and the line editor inserts, deletes and
// moves the caret.
func TestKeys(t *testing.T) {
	m := frameAt(40, 12)
	if _, action := m.key(tui.Key{Name: "q"}); action != actionQuit {
		t.Fatal("q did not quit")
	}
	if _, action := m.key(tui.Key{Name: "ctrl+c"}); action != actionQuit {
		t.Fatal("ctrl+c did not quit")
	}

	steps := []tui.Key{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	for _, k := range steps {
		m, _ = m.key(k)
	}
	if string(m.prompt) != "abc" || m.caret != 3 {
		t.Fatalf("typed %q caret %d, want abc and 3", string(m.prompt), m.caret)
	}
	m, _ = m.key(tui.Key{Name: "left"})
	m, _ = m.key(tui.Key{Name: "backspace"})
	if string(m.prompt) != "ac" || m.caret != 1 {
		t.Fatalf("after left and backspace: %q caret %d, want ac and 1", string(m.prompt), m.caret)
	}
	m, _ = m.key(tui.Key{Name: "ctrl+e"})
	if m.caret != 2 {
		t.Fatalf("ctrl+e left the caret at %d", m.caret)
	}
	m, _ = m.key(tui.Key{Name: "ctrl+a"})
	if m.caret != 0 {
		t.Fatalf("ctrl+a left the caret at %d", m.caret)
	}
	m, _ = m.key(tui.Key{Name: " "})
	if string(m.prompt) != " ac" || m.caret != 1 {
		t.Fatalf("space inserted at %q caret %d, want \" ac\" and 1", string(m.prompt), m.caret)
	}
	m, _ = m.key(tui.Key{Name: "esc"})
	if len(m.prompt) != 0 || m.caret != 0 {
		t.Fatalf("esc left %q caret %d, want an empty line", string(m.prompt), m.caret)
	}
}

// TestRunPrintsOneFrame pins the synchronous path: a pipe gets the plain frame
// at the requested size.
func TestRunPrintsOneFrame(t *testing.T) {
	var buf bytes.Buffer
	code := Run(t.Context(), Options{Once: true, Width: 60, Height: 20, Session: "work", Out: &buf})
	if code != 0 {
		t.Fatalf("Run returned %d", code)
	}
	view := buf.String()
	lines := strings.Split(strings.TrimSuffix(view, "\n"), "\n")
	if len(lines) != 20 {
		t.Fatalf("%d rows, want 20", len(lines))
	}
	for i, line := range lines {
		if got := cells.Cells(line); got != 60 {
			t.Errorf("row %d is %d cells, want 60", i, got)
		}
	}
	if !strings.Contains(view, "sin · work · ") {
		t.Errorf("frame does not name the session:\n%s", view)
	}
}
