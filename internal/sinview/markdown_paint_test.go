package sinview

// The answer's paint: a settled answer renders through the markdown renderer in
// sin's own palette, while the streaming tail stays plain and an answer the
// renderer refuses falls back to the plain rows.

import (
	"strings"
	"testing"

	"dm/internal/segment"
	"dm/internal/theme"
	"dm/internal/vt"
)

// styledAnswer carries one of every role: a heading, prose with bold, italic and
// inline code, a bullet list, a quote, a rule and a json fence.
const styledAnswer = "## Plan\n\nShip **bold** and _italic_ and `code` here.\n\n- one\n- two\n\n> quoted\n\n---\n\n| name | count |\n| --- | --- |\n| x | 12 |\n\n```json\n{\"ok\":true}\n```\n"

// blockAnswer is the fixture's shape in one answer: two paragraphs, three
// heading levels, two lists, a rule and a table. Every blank row in it comes
// from the markdown package.
const blockAnswer = "First paragraph.\n\nSecond paragraph.\n\n# Top\n\n## Section\n\n### Detail\n\n- one\n- two\n\n1. first\n2. second\n\n---\n\n| name | count |\n| --- | --- |\n| x | 12 |\n\nClosing paragraph.\n"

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
	if !sameRGB(head.Style.Fg, th.Palette.BarAccent) || head.Style.Attrs&vt.Bold != 0 {
		t.Errorf("heading = %+v, want the accent without bold", head)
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
	if c := cellOfText(t, grid, `{"ok":true}`); !sameRGB(c.Style.Fg, th.Palette.RailDim) {
		t.Errorf("fence punctuation = %+v, want the rail dim", c)
	}
	if c := cellOfText(t, grid, `"ok"`); !sameRGB(c.Style.Fg, th.Palette.RailText) {
		t.Errorf("unclassified fence run = %+v, want the rail text", c)
	}

	// A heading opens a block: exactly one row above it is ground, and the row
	// above that is not, so the caller and the rows do not both space it.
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

// TestAnswerTailStaysPlainUntilItSettles pins the flicker: every block the live
// tail has closed paints the way the settled copy will paint it, and the block
// still arriving stays plain, punctuation and all, until it closes.
func TestAnswerTailStaysPlainUntilItSettles(t *testing.T) {
	live := modelFor(t, fakeLog(t, "main", userRecord("do it")), 60, 60)
	live.live = styledAnswer + "and **arriving** words"
	live.busy = true
	liveGrid := testutilGrid(t, live)
	if text := gridText(liveGrid); !strings.Contains(text, "**arriving**") {
		t.Fatalf("the open block is not plain markdown:\n%s", text)
	}
	if c := cellOfText(t, liveGrid, "bold"); c.Style.Attrs&vt.Bold == 0 {
		t.Fatalf("a closed block of the live tail is not styled: %+v", c)
	}
	y := rowFor(t, liveGrid, "**arriving**")
	for x := 0; x < live.cols; x++ {
		if attrs := liveGrid.Cell(x, y).Style.Attrs; attrs&(vt.Bold|vt.Italic) != 0 {
			t.Fatalf("open block cell %d,%d carries weight or slant: %+v", x, y, attrs)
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
	rows, ok := m.answerRows(m.layoutOf().width, answer)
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

// segText joins one painted run set, the line the pane shows.
func segText(segs []segment.Seg) string {
	var b strings.Builder
	for _, seg := range segs {
		b.WriteString(seg.Text)
	}
	return b.String()
}

// segOf finds the first painted span whose text holds want.
func segOf(t *testing.T, rows [][]segment.Seg, want string) segment.Seg {
	t.Helper()
	for _, row := range rows {
		for _, seg := range row {
			if strings.Contains(seg.Text, want) {
				return seg
			}
		}
	}
	t.Fatalf("no painted span holds %q", want)
	return segment.Seg{}
}

// TestAnswerBlockSpacing proves an answer's blocks are separated by the rows the
// markdown package emits: one blank row, never two, and no blank row at either
// end of the answer.
func TestAnswerBlockSpacing(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main"), 80, 40)
	rows, ok := m.answerRows(80, blockAnswer)
	if !ok {
		t.Fatal("the answer rendered no rows")
	}
	want := []string{
		"First paragraph.", "",
		"Second paragraph.", "",
		"Top", "",
		"Section", "",
		"Detail",
		"• one", "• two", "",
		"1. first", "2. second", "",
		"RULE 80", "",
		"name  count", "RULE 11", "x     12", "",
		"Closing paragraph.",
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %d, want %d", len(rows), len(want))
	}
	for i, w := range want {
		got := strings.TrimRight(segText(rows[i]), " ")
		switch w {
		case "RULE 80", "RULE 11":
			n := 80
			if w == "RULE 11" {
				n = 11
			}
			if got != strings.Repeat("─", n) {
				t.Errorf("row %d = %q, want a rule %d cells wide", i, got, n)
			}
		default:
			if got != w {
				t.Errorf("row %d = %q, want %q", i, got, w)
			}
		}
	}
	for i := 1; i < len(rows); i++ {
		if strings.TrimSpace(segText(rows[i])) == "" && strings.TrimSpace(segText(rows[i-1])) == "" {
			t.Errorf("rows %d and %d are both blank", i-1, i)
		}
	}
	if strings.TrimSpace(segText(rows[0])) == "" || strings.TrimSpace(segText(rows[len(rows)-1])) == "" {
		t.Error("the answer opens or closes with a blank row")
	}
}

// TestAnswerHeadingLevelsPaint proves the outline reads without a marker: the
// top level is the accent in bold, the second the accent alone, the third dim
// and bold.
func TestAnswerHeadingLevelsPaint(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main"), 80, 40)
	rows, ok := m.answerRows(80, blockAnswer)
	if !ok {
		t.Fatal("the answer rendered no rows")
	}
	for _, want := range []struct {
		text string
		fg   theme.RGB
		bold bool
	}{
		{"Top", th.Palette.BarAccent, true},
		{"Section", th.Palette.BarAccent, false},
		{"Detail", th.Palette.RailDim, true},
	} {
		seg := segOf(t, rows, want.text)
		if seg.FG != want.fg || seg.Bold != want.bold {
			t.Errorf("%q = fg %+v bold %v, want fg %+v bold %v", want.text, seg.FG, seg.Bold, want.fg, want.bold)
		}
	}
}

// TestAnswerTableHeaderPaints proves a table reads as a header above its rule:
// the header's cells are the accent in bold, the rule is dim, then the data.
func TestAnswerTableHeaderPaints(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main"), 80, 40)
	rows, ok := m.answerRows(80, blockAnswer)
	if !ok {
		t.Fatal("the answer rendered no rows")
	}
	header := segOf(t, rows, "name")
	if header.FG != th.Palette.BarAccent || !header.Bold {
		t.Errorf("table header = fg %+v bold %v, want the accent in bold", header.FG, header.Bold)
	}
	at := -1
	for i, row := range rows {
		if strings.TrimRight(segText(row), " ") == "name  count" {
			at = i
			break
		}
	}
	if at < 0 || at+2 >= len(rows) {
		t.Fatalf("no header row found")
	}
	if got := strings.TrimRight(segText(rows[at+1]), " "); strings.Trim(got, "─") != "" || got == "" {
		t.Fatalf("row under the header = %q, want a rule", got)
	}
	for _, seg := range rows[at+1] {
		if strings.TrimSpace(seg.Text) == "" {
			continue
		}
		if seg.FG != th.Palette.RailDim {
			t.Errorf("table rule = fg %+v, want the rail dim", seg.FG)
		}
	}
	if got := strings.TrimRight(segText(rows[at+2]), " "); got != "x     12" {
		t.Errorf("data row = %q, want x     12", got)
	}
}

// TestAnswerHeadingIsNotSpacedTwice proves the caller adds no heading blank: an
// answer that opens with a heading paints the heading on its first row, and a
// paragraph before a heading has exactly one blank row between them.
func TestAnswerHeadingIsNotSpacedTwice(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main"), 80, 40)
	rows, ok := m.answerRows(80, "## Title\n\nBody under it.\n")
	if !ok || len(rows) != 2 {
		t.Fatalf("rows = %d, want the heading and its body", len(rows))
	}
	if got := strings.TrimRight(segText(rows[0]), " "); got != "Title" {
		t.Errorf("first row = %q, want Title", got)
	}
	if got := strings.TrimRight(segText(rows[1]), " "); got != "Body under it." {
		t.Errorf("second row = %q, want the body", got)
	}

	rows, ok = m.answerRows(80, "A paragraph.\n\n## Title\n\nBody.\n")
	if !ok {
		t.Fatal("the answer rendered no rows")
	}
	between := 0
	for _, row := range rows[1:] {
		if strings.TrimSpace(segText(row)) == "" {
			between++
			continue
		}
		if strings.TrimRight(segText(row), " ") == "Title" {
			break
		}
	}
	if between != 1 {
		t.Errorf("blank rows before the heading = %d, want 1", between)
	}
}
