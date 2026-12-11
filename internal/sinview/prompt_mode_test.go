package sinview

// The prompt's mode: a line that starts with "!" is a shell command, and the
// block says so before enter is pressed. The test pins the ink, the glyph and
// the caret, because a mode the operator cannot see is not a mode.

import (
	"testing"

	"dm/internal/theme"
	"dm/internal/vt"
)

// promptCells is every cell of the prompt block's first row, from the margin to
// the end of the content.
func promptCells(t *testing.T, m *model) []vt.Cell {
	t.Helper()
	l := m.layoutOf()
	grid := testutilGrid(t, m)
	out := make([]vt.Cell, 0, l.width)
	for x := l.margin; x < l.margin+l.width; x++ {
		out = append(out, grid.Cell(x, l.prompt))
	}
	return out
}

// TestBangPromptPaintsInTheAccent pins the mode's colour: a message to the
// model paints in the body ink and a "!" line paints in the accent the
// transcript gives a cmd record, so the two surfaces agree on one colour.
func TestBangPromptPaintsInTheAccent(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12

	typeLine(m, "hello")
	for _, c := range promptCells(t, m)[2:] {
		if !sameRGB(c.Style.Fg, th.Palette.RailText) {
			t.Fatalf("a message row paints %v, want the body ink", c.Style.Fg)
		}
	}

	m.setInput("!ls", 3)
	cells := promptCells(t, m)
	if !sameRGB(cells[2].Style.Fg, th.Palette.BarAccent) {
		t.Fatalf("a command row paints %v, want the accent", cells[2].Style.Fg)
	}
	// The ground is unchanged: the mode is the ink, not a new surface.
	if !sameRGB(cells[2].Style.Bg, th.Palette.RailBG) {
		t.Errorf("the command row's ground is %v, want the rail ground", cells[2].Style.Bg)
	}
}

// TestBangPromptSwapsTheGlyph pins the second signal: the block opens with the
// rail bar for a message and the shell mark for a command, so the mode reads
// even where the colour does not.
func TestBangPromptSwapsTheGlyph(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12

	l := m.layoutOf()
	if got := testutilGrid(t, m).Cell(l.margin, l.prompt).Content; got != th.Glyphs.WorkspaceBar {
		t.Fatalf("the empty line opens with %q, want the rail bar", got)
	}

	typeLine(m, "!ls")
	grid := testutilGrid(t, m)
	if got := grid.Cell(l.margin, l.prompt).Content; got != th.States["shell"].Glyph {
		t.Fatalf("a command opens with %q, want the shell mark", got)
	}
	if got := grid.Cell(l.margin, l.prompt).Style.Fg; !sameRGB(got, th.Palette.BarAccent) {
		t.Errorf("the shell mark paints %v, want the accent the text uses", got)
	}
}

// TestBangPromptKeepsTheCaret proves the mode costs no caret: the reverse-video
// cell still sits where the caret is, inside the accented text.
func TestBangPromptKeepsTheCaret(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12

	typeLine(m, "!ls")
	row, col := caretInBlock(t, m)
	grid := testutilGrid(t, m)
	cell := grid.Cell(col, row)
	if cell.Style.Attrs&vt.Reverse == 0 {
		t.Fatalf("the caret cell in a command line is not reverse video: %+v", cell)
	}
	if !sameRGB(cell.Style.Fg, th.Palette.BarAccent) {
		t.Errorf("the caret's ink is %v, want the command ink", cell.Style.Fg)
	}
}

// TestBangPromptReadsAPastedLine pins the trim the mode shares with enter: a
// leading space does not hide the mode, because enter trims before it splits.
func TestBangPromptReadsAPastedLine(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{"!ls", true},
		{"  !ls", true},
		{"hello", false},
		{"", false},
		{"   ", false},
		{"! ", true},
	}
	for _, c := range cases {
		if got := isLocalLine([]rune(c.line)); got != c.want {
			t.Errorf("isLocalLine(%q) = %v, want %v", c.line, got, c.want)
		}
	}
}

// TestCommandInkMeetsContrast: the mode's colour is a colour, so it carries the
// same legibility bar every other one does. A theme is not validated, but the
// built-in one is.
func TestCommandInkMeetsContrast(t *testing.T) {
	if got := theme.Contrast(th.Palette.BarAccent, th.Palette.RailBG); got < 4.5 {
		t.Fatalf("the command ink contrasts %.2f:1 against the rail ground, want at least 4.5", got)
	}
}
