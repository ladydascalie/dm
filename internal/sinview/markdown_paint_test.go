package sinview

// The answer's paint: a settled answer renders through the markdown renderer in
// sin's own palette, while the streaming tail stays plain and an answer the
// renderer refuses falls back to the plain rows.

import (
	"strings"
	"testing"

	"dm/internal/segment"
	"dm/internal/vt"
)

// styledAnswer carries one of every role: a heading, prose with bold, italic and
// inline code, a bullet list, a quote, a rule and a json fence.
const styledAnswer = "## Plan\n\nShip **bold** and _italic_ and `code` here.\n\n- one\n- two\n\n> quoted\n\n---\n\n```json\n{\"ok\":true}\n```\n"

// cellOfText finds want on the first painted row that holds it and returns the
// cell where it starts. The fixture holds only single-cell runes before the
// match, so the rune index is the cell column.
func cellOfText(t *testing.T, g *vt.Grid, want string) vt.Cell {
	t.Helper()
	y := rowFor(t, g, want)
	row := g.Text(y)
	i := strings.Index(row, want)
	if i < 0 {
		t.Fatalf("row %d does not hold %q", y, want)
	}
	return g.Cell(len([]rune(row[:i])), y)
}

// TestAnswerPaintsMarkdown pins the role map: prose in the rail text, weight and
// slant from the terminal, code and headings in the accent, and the quiet parts
// dim, every run on the rail ground.
func TestAnswerPaintsMarkdown(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("do it"), assistantRecord(styledAnswer)), 60, 40)
	grid := testutilGrid(t, m)

	bold := cellOfText(t, grid, "bold")
	if !sameRGB(bold.Style.Fg, th.Palette.RailText) || bold.Style.Attrs&vt.Bold == 0 {
		t.Errorf("bold = %+v, want the rail text in bold", bold)
	}
	italic := cellOfText(t, grid, "italic")
	if !sameRGB(italic.Style.Fg, th.Palette.RailText) || italic.Style.Attrs&vt.Italic == 0 {
		t.Errorf("italic = %+v, want the rail text in italic", italic)
	}
	if italic.Style.Attrs&vt.Bold != 0 {
		t.Errorf("italic carries bold too: %+v", italic)
	}
	code := cellOfText(t, grid, "code")
	if !sameRGB(code.Style.Fg, th.Palette.BarAccent) {
		t.Errorf("inline code = %+v, want the accent", code)
	}
	head := cellOfText(t, grid, "Plan")
	if !sameRGB(head.Style.Fg, th.Palette.BarAccent) || head.Style.Attrs&vt.Bold == 0 {
		t.Errorf("heading = %+v, want the accent in bold", head)
	}
	for _, want := range []struct {
		text string
		why  string
	}{
		{"•", "bullet"},
		{"│", "quote"},
		{"───", "rule"},
	} {
		if c := cellOfText(t, grid, want.text); !sameRGB(c.Style.Fg, th.Palette.RailDim) {
			t.Errorf("%s = %+v, want the rail dim", want.why, c)
		}
	}
	if c := cellOfText(t, grid, "json"); !sameRGB(c.Style.Fg, fenceLabelColour()) {
		t.Errorf("fence label = %+v, want the dim accent", c)
	}
	if c := cellOfText(t, grid, `{"ok":true}`); !sameRGB(c.Style.Fg, th.Palette.RailText) {
		t.Errorf("fence body = %+v, want the rail text", c)
	}

	// A heading opens a block: the row above it is ground.
	y := rowFor(t, grid, "Plan")
	l := m.layoutOf()
	for x := l.margin; x < l.margin+l.width; x++ {
		if c := grid.Cell(x, y-1); strings.TrimSpace(c.Content) != "" {
			t.Fatalf("the row above the heading holds %q at cell %d, want ground", c.Content, x)
		}
	}
}

// TestAnswerCarriesNoBackground proves the answer keeps the rail ground: no
// answer row paints a ground other than the rail background.
func TestAnswerCarriesNoBackground(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("do it"), assistantRecord(styledAnswer)), 60, 40)
	grid := testutilGrid(t, m)
	l := m.layoutOf()
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		if !strings.Contains(grid.Text(y), "Ship") {
			continue
		}
		for x := l.margin; x < l.margin+l.width; x++ {
			if c := grid.Cell(x, y); !sameRGB(c.Style.Bg, th.Palette.RailBG) {
				t.Fatalf("answer cell %d,%d has ground %+v, want the rail background", x, y, c.Style.Bg)
			}
		}
	}
}

// TestAnswerTailStaysPlainUntilItSettles pins the flicker: the live tail paints
// the same answer as plain text, punctuation and all, and the settled copy in
// the log paints it styled.
func TestAnswerTailStaysPlainUntilItSettles(t *testing.T) {
	live := modelFor(t, fakeLog(t, "main", userRecord("do it")), 60, 40)
	live.live = styledAnswer
	live.busy = true
	liveGrid := testutilGrid(t, live)
	if text := gridText(liveGrid); !strings.Contains(text, "**bold**") {
		t.Fatalf("the live tail is not plain markdown:\n%s", text)
	}
	l := live.layoutOf()
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		for x := 0; x < live.cols; x++ {
			if attrs := liveGrid.Cell(x, y).Style.Attrs; attrs&(vt.Bold|vt.Italic) != 0 {
				t.Fatalf("live cell %d,%d carries weight or slant: %+v", x, y, attrs)
			}
		}
	}

	settled := modelFor(t, fakeLog(t, "main", userRecord("do it"), assistantRecord(styledAnswer)), 60, 40)
	settledGrid := testutilGrid(t, settled)
	if text := gridText(settledGrid); strings.Contains(text, "**bold**") {
		t.Fatalf("the settled answer still holds its punctuation:\n%s", text)
	}
	if c := cellOfText(t, settledGrid, "bold"); c.Style.Attrs&vt.Bold == 0 {
		t.Fatalf("the settled answer is not styled: %+v", c)
	}
}

// TestAnswerFencePaintsNoControlByte pins the sanitizer at the markdown seam: an
// escape sequence in a fence reaches the grid as its printable tail and never as
// a byte the terminal acts on.
func TestAnswerFencePaintsNoControlByte(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", assistantRecord("```\n\x1b[2Jcode\n\x00\x7f\n```\n")), 60, 30)
	for y, row := range m.frame() {
		for _, s := range row.segs {
			for _, c := range s.Text {
				if controlByte(c) {
					t.Fatalf("row %d holds control %q in %q", y, string(c), s.Text)
				}
			}
		}
	}
	grid := testutilGrid(t, m)
	if text := gridText(grid); !strings.Contains(text, "[2Jcode") {
		t.Fatalf("the fence's printable text is missing:\n%s", text)
	}
}

// TestAnswerFallsBackToPlainRows pins the refusal: an answer the renderer
// yields no rows for keeps today's plain wrapped rows.
func TestAnswerFallsBackToPlainRows(t *testing.T) {
	const answer = "```\n```\n"
	m := modelFor(t, fakeLog(t, "main", assistantRecord(answer)), 60, 20)
	rows, ok := m.answerRows(m.layoutOf().width, answer, false)
	if ok || rows != nil {
		t.Fatalf("the empty fence rendered %d rows, want a refusal", len(rows))
	}
	if text := m.view(); !strings.Contains(text, "```") {
		t.Fatalf("the refused answer did not fall back to its plain rows:\n%s", text)
	}
}

// TestAnswerRowsFitTheWidth pins the geometry at a narrow and a wide pane: every
// body row is the content width and every answer row is one physical row.
func TestAnswerRowsFitTheWidth(t *testing.T) {
	for _, cols := range []int{40, 80} {
		m := modelFor(t, fakeLog(t, "main", userRecord("do it"), assistantRecord(styledAnswer)), cols, 40)
		l := m.layoutOf()
		for _, row := range m.transcript(l.width) {
			if got := segment.SegCells(row); got != l.width {
				t.Fatalf("%d cols: an answer row is %d cells, want %d", cols, got, l.width)
			}
		}
		for y, row := range m.frame() {
			if got := segment.SegCells(row.segs); got != cols {
				t.Fatalf("%d cols: frame row %d is %d cells, want %d", cols, y, got, cols)
			}
		}
		if text := gridText(testutilGrid(t, m)); !strings.Contains(text, "Ship bold and italic and code here.") {
			t.Errorf("%d cols: the answer is not painted:\n%s", cols, text)
		}
	}
}
