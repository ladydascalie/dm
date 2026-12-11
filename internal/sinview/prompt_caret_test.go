package sinview

// The prompt block's caret: the field is a plain block with no chrome of its
// own, and the caret is the only mark in it. A message opens on two cells of
// ground, so the empty line's first row and its wrapped rows indent alike. A "!"
// line keeps its shell mark, because the mode is the one thing the field must
// say before enter is pressed. mockups-sin/v3 is the accepted round.

import (
	"strings"
	"testing"

	"dm/internal/theme"
	"dm/internal/vt"
)

// TestEmptyPromptRowIsIndentCaretGround pins the empty field at 100 columns: the
// row is two cells of ground, then the caret in reverse video, then ground to
// the content width. It carries no bar glyph, so the field holds no rail chrome.
func TestEmptyPromptRowIsIndentCaretGround(t *testing.T) {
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

	// The empty line's row: the indent, the caret, then the ground.
	row, col := caretInBlock(t, m)
	if row != l.prompt {
		t.Fatalf("the caret is on row %d, want the block's only row %d", row, l.prompt)
	}
	if want := l.margin + 2; col != want {
		t.Fatalf("the caret is at column %d, want %d, just past the indent", col, want)
	}

	// The two cells of indent are ground, and the caret follows them.
	for x := l.margin; x < l.margin+2; x++ {
		if got := grid.Cell(x, l.prompt).Content; got != " " {
			t.Errorf("indent cell %d is %q, want ground", x-l.margin, got)
		}
	}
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
// glyph. A wrapped line indents its later rows the same two cells, so the text
// starts at one column on every row.
func TestPromptFieldHoldsNoBarWhenTyped(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 100, 20
	room := promptRoom(m.layoutOf().width)
	typeLine(m, strings.Repeat("x", room+5))
	l := m.layoutOf()
	if l.promptRows != 2 {
		t.Fatalf("the block is %d rows, want two", l.promptRows)
	}
	grid := testutilGrid(t, m)

	bar := th.Glyphs.WorkspaceBar
	for y := l.prompt; y < l.prompt+l.promptRows; y++ {
		for x := l.margin; x < l.margin+2; x++ {
			if got := grid.Cell(x, y).Content; got != " " {
				t.Errorf("row %d indent cell %d is %q, want ground", y-l.prompt, x-l.margin, got)
			}
		}
		if got := grid.Cell(l.margin+2, y).Content; got == bar {
			t.Fatalf("row %d opens on the bar glyph, want the line itself", y-l.prompt)
		}
		if got := grid.Cell(l.margin+2, y).Content; got != "x" {
			t.Errorf("row %d starts its text with %q, want the line", y-l.prompt, got)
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
	if got := grid.Cell(l.margin+2, l.prompt).Style.Fg; !sameRGB(got, theme.RGB(th.Palette.RailWorking)) {
		t.Errorf("the command text paints %v, want the same amber", got)
	}
}
