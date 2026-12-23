package sinview

// The door between text the view did not write and the rows it paints: a tab
// must not move the cursor, and no control byte may reach the terminal.

import (
	"fmt"
	"strings"
	"testing"

	"dm/internal/markdown"
	"dm/internal/segment"
	"dm/internal/vt"
)

// dirtyAnswer is the fixture a real answer carried: a fenced block indented with
// tabs, then the bytes a terminal would act on.
const dirtyAnswer = "Here is the fixture.\n\n```go\n// pad is the gap around a human turn.\nfunc (m *model) pad(width int) {\n\tif turnGap <= 0 {\n\t\treturn\n\t}\n}\n```\n\x1b[2J\x00trimmed\x7f"

// controlByte reports whether r is a byte the terminal would act on: the C0
// controls, DEL, and the C1 block, which carries the eight-bit introducers.
// It is written out here rather than taken from the view, so a broken gate
// cannot pass its own test.
func controlByte(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

// rowFor finds the first painted row that carries want.
func rowFor(t *testing.T, g *vt.Grid, want string) int {
	t.Helper()
	_, rows := g.Size()
	for y := 0; y < rows; y++ {
		if strings.Contains(g.Text(y), want) {
			return y
		}
	}
	t.Fatalf("no row reads %q:\n%s", want, gridText(g))
	return -1
}

// gridText is every painted row, for a failure message.
func gridText(g *vt.Grid) string {
	var b strings.Builder
	_, rows := g.Size()
	for y := 0; y < rows; y++ {
		fmt.Fprintf(&b, "%2d|%s\n", y, g.Text(y))
	}
	return b.String()
}

// TestSanitizePinsTheStopAndDropsControls pins the helper the rows stand on: a
// tab expands to the next multiple of four cells from the column it starts at,
// and every control is dropped rather than measured.
func TestSanitizePinsTheStopAndDropsControls(t *testing.T) {
	cases := []struct {
		in   string
		col  int
		want string
	}{
		{"\tx", 0, "    x"},
		{"\tx", 2, "  x"},
		{"\tx", 4, "    x"},
		{"a\tb", 0, "a   b"},
		{"a\tb\tc", 0, "a   b   c"},
		{"a\x1b[2Jb", 0, "a[2Jb"},
		{"a\x00b\x7fc\u009bd", 0, "abcd"},
		{"\r\nx\ty", 0, "x   y"},
		{"plain", 0, "plain"},
	}
	for _, c := range cases {
		if got := markdown.Sanitize(c.in, c.col); got != c.want {
			t.Errorf("Sanitize(%q, %d) = %q, want %q", c.in, c.col, got, c.want)
		}
	}
}

// TestFrameCarriesNoControlByte paints the whole frame from a log whose answer
// holds tabs, ESC[2J, a NUL and a DEL. No run may hold a control byte, and no
// cell read back from the terminal may either.
func TestFrameCarriesNoControlByte(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", assistantRecord(dirtyAnswer)), 66, 60)

	for y, r := range m.frame() {
		for _, s := range r.segs {
			for _, c := range s.Text {
				if controlByte(c) {
					t.Fatalf("row %d holds control %q in %q", y, string(c), s.Text)
				}
			}
		}
	}

	grid := testutilGrid(t, m)
	for y := 0; y < m.rows; y++ {
		for x := 0; x < m.cols; x++ {
			for _, c := range grid.Cell(x, y).Content {
				if controlByte(c) {
					t.Fatalf("cell %d,%d holds control %q", x, y, string(c))
				}
			}
		}
	}

	// The printable text is kept: only the controls went.
	view := m.view()
	for _, want := range []string{"Here is the fixture.", "func (m *model) pad(width int) {", "trimmed"} {
		if !strings.Contains(view, want) {
			t.Errorf("the frame is missing %q:\n%s", want, view)
		}
	}
}

// TestTabbedLinesLandOnTheirStops pins the column a tab indents to: the rows of
// the fenced block start at the stop, and the closing brace sits alone on its
// row at the same column.
func TestTabbedLinesLandOnTheirStops(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", assistantRecord(dirtyAnswer)), 66, 60)
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	at := func(text, want string) {
		t.Helper()
		y := rowFor(t, grid, text)
		if got := grid.Cell(l.margin+4, y).Content; got != want {
			t.Fatalf("row %q: cell %d holds %q, want %q at the first stop", text, l.margin+4, got, want)
		}
	}
	at("if turnGap <= 0 {", "i")
	at("}", "}")
	if got := strings.TrimSpace(grid.Text(rowFor(t, grid, "}"))); got != "}" {
		t.Fatalf("the closing brace shares its row with %q", got)
	}
	if got := grid.Cell(l.margin+8, rowFor(t, grid, "return")).Content; got != "r" {
		t.Fatalf("the second level starts at %q, want the second stop", got)
	}
	// A tab never paints a cell of its own: nothing below 0x20 survives.
	y := rowFor(t, grid, "if turnGap <= 0 {")
	if got := grid.Cell(l.margin, y).Content; got != " " {
		t.Errorf("the row starts with %q, want the tab's spaces", got)
	}
}

// TestFrameIsTheSameTwice pins the flicker: one answer paints the same rows on
// every pass, so a tab cannot shift a row between frames.
func TestFrameIsTheSameTwice(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", assistantRecord(dirtyAnswer)), 66, 60)
	first := m.screen().Bytes()
	second := m.screen().Bytes()
	if string(first) != string(second) {
		t.Fatalf("two passes painted different bytes")
	}
	firstView, secondView := m.view(), m.view()
	if firstView != secondView {
		t.Fatalf("two passes laid different rows")
	}
}

// TestSanitizedWrapFitsThePane pins the geometry after the gate: at a narrow
// and a wide width every row is the pane wide, and the tabbed block still
// paints its text.
func TestSanitizedWrapFitsThePane(t *testing.T) {
	for _, cols := range []int{40, 80} {
		m := modelFor(t, fakeLog(t, "main", assistantRecord(dirtyAnswer)), cols, 40)
		for y, r := range m.frame() {
			if got := segment.SegCells(r.segs); got != cols {
				t.Fatalf("%d cols: row %d is %d cells, want %d", cols, y, got, cols)
			}
			for _, s := range r.segs {
				for _, c := range s.Text {
					if controlByte(c) {
						t.Fatalf("%d cols: row %d holds control %q", cols, y, string(c))
					}
				}
			}
		}
		if grid := testutilGrid(t, m); !strings.Contains(gridText(grid), "return") {
			t.Errorf("%d cols: the block's text is not painted:\n%s", cols, gridText(grid))
		}
	}
}

// TestInsetTabsMeasureFromThePaintedColumn pins the callers that wrap first and
// prefix later: the band's inset and the block's vertical are two cells, so a
// tab at the start of the line lands on the stop the painted row sees.
func TestInsetTabsMeasureFromThePaintedColumn(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main",
		userRecord("\ttyped with a tab"),
		assistantRecord("answer", call("c1", "Read", `{"path":"a.go"}`)),
		toolResult("c1", "Read", "\tbody with a tab"),
	), 66, 60)
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	bandY := rowFor(t, grid, "typed with a tab")
	if got := grid.Cell(l.margin+4, bandY).Content; got != "t" {
		t.Fatalf("band: cell %d holds %q, want the text at the stop", l.margin+4, got)
	}
	blockY := rowFor(t, grid, "body with a tab")
	if got := grid.Cell(l.margin+4, blockY).Content; got != "b" {
		t.Fatalf("block: cell %d holds %q, want the text at the stop", l.margin+4, got)
	}
}
