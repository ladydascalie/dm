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
	for _, size := range [][2]int{{100, 30}, {80, 24}, {40, 12}, {20, 8}, {8, 4}} {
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
