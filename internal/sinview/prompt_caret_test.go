package sinview

// The prompt block's caret: the field is a plain block with no chrome of its
// own, and the caret is the only mark in it. A message opens on the content's
// first cell, so the line starts where everything above it starts and the caret
// sits one cell left of where an indented field put it. A "!" line keeps its
// shell mark, because the mode is the one thing the field must say before enter
// is pressed.

import (
	"strings"
	"testing"

	"dm/internal/segment"
	"dm/internal/theme"
	"dm/internal/vt"
)

// TestEmptyPromptRowStartsAtTheContent pins the empty field at 100 columns: the
// caret in reverse video sits on the content's first cell, then ground to the
// content width. It carries no bar glyph, so the field holds no rail chrome.
func TestEmptyPromptRowStartsAtTheContent(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 100, 20
	l := m.layoutOf()
	if l.prompt < 0 {
		t.Fatalf("%dx%d: the frame has no prompt row", m.cols, m.rows)
	}
	grid := testutilGrid(t, m)

	if l.promptRows != 1 {
		t.Fatalf("an empty line takes %d rows, want one", l.promptRows)
	}

	// The block holds no bar glyph on any row.
	bar := th.Glyphs.WorkspaceBar
	for y := l.prompt; y < l.prompt+l.promptRows; y++ {
		for x := l.margin; x < l.margin+l.width; x++ {
			if got := grid.Cell(x, y).Content; got == bar {
				t.Fatalf("row %d cell %d is the bar glyph %q, want the field free of it", y-l.prompt, x-l.margin, got)
			}
		}
	}

	// The empty line's row: the caret on the content's first cell, then ground.
	row, col := caretInBlock(t, m)
	if row != l.prompt {
		t.Fatalf("the caret is on row %d, want the block's only row %d", row, l.prompt)
	}
	if want := l.margin; col != want {
		t.Fatalf("the caret is at column %d, want %d, the content's first cell", col, want)
	}

	// The content's first cell is the caret's own, and it stands on ground.
	if got := grid.Cell(col, l.prompt); got.Content != " " {
		t.Errorf("the caret cell is %q, want the blank it stands on", got.Content)
	}

	// The caret paints reverse video in the line's own ink, so the field reads
	// as one mode. That is fill()'s rule and this pins it against the change.
	caret := grid.Cell(col, l.prompt)
	if caret.Style.Attrs&vt.Reverse == 0 {
		t.Fatalf("the caret cell is not reverse video: %+v", caret.Style)
	}
	if !sameRGB(caret.Style.Fg, th.Palette.RailText) {
		t.Errorf("the caret paints %v, want the body ink %v", caret.Style.Fg, th.Palette.RailText)
	}
	if !sameRGB(caret.Style.Bg, th.Palette.RailBG) {
		t.Errorf("the caret ground is %v, want the rail ground", caret.Style.Bg)
	}
}

// TestPromptFieldHoldsNoBarWhenTyped pins the same rule with text in the field:
// the typed line is the ink, the caret is reverse video, and no cell is the bar
// glyph. A wrapped line starts its later rows at the same cell, so the text
// starts at one column on every row.
func TestPromptFieldHoldsNoBarWhenTyped(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 100, 20
	room := m.promptRoom(m.layoutOf().width)
	typeLine(m, strings.Repeat("x", room+5))
	l := m.layoutOf()
	if l.promptRows != 2 {
		t.Fatalf("the block is %d rows, want two", l.promptRows)
	}
	grid := testutilGrid(t, m)

	bar := th.Glyphs.WorkspaceBar
	for y := l.prompt; y < l.prompt+l.promptRows; y++ {
		if got := grid.Cell(l.margin, y).Content; got == bar {
			t.Fatalf("row %d opens on the bar glyph, want the line itself", y-l.prompt)
		}
		if got := grid.Cell(l.margin, y).Content; got != "x" {
			t.Errorf("row %d starts its text with %q, want the line at the content's first cell", y-l.prompt, got)
		}
	}
}

// TestCommandLineKeepsTheShellMark pins the mode's second signal: a "!" line
// still opens with the shell mark, in the warn amber the line's text uses. The
// caret rule does not change the mode's mark.
func TestCommandLineKeepsTheShellMark(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 100, 20
	typeLine(m, "!ls")
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	mark := grid.Cell(l.margin, l.prompt)
	if got, want := mark.Content, th.States["shell"].Glyph; got != want {
		t.Fatalf("a command opens with %q, want the shell mark %q", got, want)
	}
	if !sameRGB(mark.Style.Fg, th.Palette.RailWorking) {
		t.Errorf("the shell mark paints %v, want the warn amber", mark.Style.Fg)
	}
	// And the cell after the mark is the line's own ink, so the two agree.
	if got := grid.Cell(l.margin+3, l.prompt).Style.Fg; !sameRGB(got, theme.RGB(th.Palette.RailWorking)) {
		t.Errorf("the command text paints %v, want the same amber", got)
	}
}

// TestPromptRowsNeverRunPastTheContent pins the width with both modes at once.
// A message spends no cell on an indent, and a command spends its mode mark out
// of the same budget, so every row of the block is exactly the content width and
// the row that carries a command's mark is no wider than a message's.
func TestPromptRowsNeverRunPastTheContent(t *testing.T) {
	for _, line := range []string{"hello", "!ls -A", strings.Repeat("x", 60), "!" + strings.Repeat("x", 60)} {
		for _, cols := range []int{12, 40, 80} {
			m := newModel("main")
			m.cols, m.rows = cols, 14
			m.setInput(line, len([]rune(line)))
			l := m.layoutOf()
			room := m.promptRoom(l.width)
			fit := promptFitOf(m.prompt, m.caret, room, m.pastes)
			for i := range fit.rows {
				row := m.promptBlockRow(l, fit, i, room)
				if got := segment.SegCells(row.segs); got != m.cols {
					t.Errorf("%d cols, line %q, row %d: %d cells, want the pane's %d", cols, line, i, got, m.cols)
				}
			}
		}
	}
}

// TestMessageStartsAtTheContent pins the field's first cell: a message opens on
// the content's first cell with no indent, so the caret sits where every other
// block's text starts. A command keeps its shell mark in that cell, so the mode
// still reads before enter is pressed.
func TestMessageStartsAtTheContent(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12
	l := m.layoutOf()

	typeLine(m, "hi")
	if got := testutilGrid(t, m).Cell(l.margin, l.prompt).Content; got != "h" {
		t.Fatalf("a message opens on %q, want its first rune at the content's first cell", got)
	}
	if _, col := caretInBlock(t, m); col != l.margin+2 {
		t.Errorf("the caret is at %d, want %d behind the two typed runes", col, l.margin+2)
	}

	m.setInput("!ls", 3)
	grid := testutilGrid(t, m)
	if got, want := grid.Cell(l.margin, l.prompt).Content, th.States["shell"].Glyph; got != want {
		t.Errorf("a command opens on %q, want the shell mark %q", got, want)
	}
	if got := grid.Cell(l.margin+2, l.prompt).Content; got != "!" {
		t.Errorf("the command's text starts with %q, want the line's own %q", got, "!")
	}
	if _, col := caretInBlock(t, m); col != l.margin+5 {
		t.Errorf("the caret is at %d, want %d behind the mark and the line", col, l.margin+5)
	}
}
