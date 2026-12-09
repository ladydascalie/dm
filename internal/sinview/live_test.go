package sinview

// The live tail's two parts: the blocks the answer has closed paint through the
// same markdown path as the settled copy, and the block still arriving stays
// plain. This file pins that split, its cost, and the two roles the answer
// gained.

import (
	"strings"
	"testing"

	"dm/internal/segment"
)

// liveClosed is the part of a streamed answer that has closed: a paragraph with
// bold in it, then a fence. liveOpen is the paragraph still arriving.
const (
	liveClosed = "First paragraph with **bold** text.\n\n```go\nfmt.Println(\"hi\")\n```\n"
	liveOpen   = "Second paragraph arriving *now*"
)

// liveText joins every painted row, so a failure reads the pane.
func liveText(rows [][]segment.Seg) string {
	var b strings.Builder
	for i, row := range rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(strings.TrimRight(segText(row), " "))
	}
	return b.String()
}

// sameRows compares two painted row sets run for run, so the copy is the same
// copy and not only the same words.
func sameRows(t *testing.T, what string, got, want [][]segment.Seg) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d rows, want %d\ngot:\n%s\nwant:\n%s", what, len(got), len(want), liveText(got), liveText(want))
	}
	for i := range want {
		if len(got[i]) != len(want[i]) {
			t.Fatalf("%s: row %d has %d runs, want %d", what, i, len(got[i]), len(want[i]))
		}
		for j := range want[i] {
			if got[i][j] != want[i][j] {
				t.Fatalf("%s: row %d run %d = %+v, want %+v", what, i, j, got[i][j], want[i][j])
			}
		}
	}
}

// TestLiveAnswerStylesClosedBlocks proves the closed blocks paint the settled
// way while the open block stays plain, at both fixture widths, with no width
// overflow and no row painted twice.
func TestLiveAnswerStylesClosedBlocks(t *testing.T) {
	for _, cols := range []int{40, 80} {
		m := modelFor(t, fakeLog(t, "main", userRecord("do it")), cols, 40)
		m.busy = true
		m.live = liveClosed + liveOpen
		l := m.layoutOf()

		want, ok := m.answerRows(l.width, liveClosed)
		if !ok {
			t.Fatalf("%d cols: the closed prefix rendered no rows", cols)
		}
		got := m.liveRows(l.width)
		if len(got) <= len(want) {
			t.Fatalf("%d cols: the live rows hold no open block:\n%s", cols, liveText(got))
		}
		sameRows(t, "the closed prefix", got[:len(want)], want)

		// One blank row, then the open block in plain text with its marks.
		if strings.TrimSpace(liveText(got[len(want):len(want)+1])) != "" {
			t.Fatalf("%d cols: no blank row between the closed prefix and the open block", cols)
		}
		open := got[len(want)+1:]
		if text := liveText(open); text != liveOpen {
			t.Fatalf("%d cols: open block = %q, want %q", cols, text, liveOpen)
		}
		for _, row := range open {
			for _, seg := range row {
				if seg.FG != th.Palette.RailText || seg.Bold || seg.Italic {
					t.Fatalf("%d cols: the open block is not plain: %+v", cols, seg)
				}
			}
		}

		for y, row := range m.frame() {
			if got := segment.SegCells(row.segs); got != cols {
				t.Fatalf("%d cols: frame row %d is %d cells", cols, y, got)
			}
		}
		grid := testutilGrid(t, m)
		text := gridText(grid)
		if strings.Contains(text, "**bold**") {
			t.Fatalf("%d cols: the closed block kept its marks:\n%s", cols, text)
		}
		if !strings.Contains(text, "*now*") {
			t.Fatalf("%d cols: the open block lost its marks:\n%s", cols, text)
		}
		for _, once := range []string{"First paragraph", "Second paragraph", "fmt.Println"} {
			if n := strings.Count(text, once); n != 1 {
				t.Fatalf("%d cols: %q painted %d times:\n%s", cols, once, n, text)
			}
		}
		if c := cellOfText(t, grid, "go"); !sameRGB(c.Style.Fg, fenceLabelColour()) {
			t.Fatalf("%d cols: the fence label = %+v, want the dim accent", cols, c)
		}
	}
}

// TestLiveTailSettlesWithoutReflow proves the settle is the open block becoming
// styled and nothing else: the live rows and the settled copy hold the same
// rows, line for line, and the answer is painted once.
func TestLiveTailSettlesWithoutReflow(t *testing.T) {
	const answer = liveClosed + "Second paragraph arriving now\n"
	for _, cols := range []int{40, 80} {
		live := modelFor(t, fakeLog(t, "main", userRecord("do it")), cols, 40)
		live.busy = true
		live.live = answer
		liveRows := live.liveRows(live.layoutOf().width)

		settled := modelFor(t, fakeLog(t, "main", userRecord("do it"), assistantRecord(answer)), cols, 40)
		want, ok := settled.answerRows(settled.layoutOf().width, answer)
		if !ok {
			t.Fatalf("%d cols: the settled answer rendered no rows", cols)
		}
		if len(liveRows) != len(want) {
			t.Fatalf("%d cols: live %d rows, settled %d\ngot:\n%s\nwant:\n%s",
				cols, len(liveRows), len(want), liveText(liveRows), liveText(want))
		}
		for i := range want {
			if got, w := liveText(liveRows[i:i+1]), liveText(want[i:i+1]); got != w {
				t.Fatalf("%d cols: row %d = %q live, %q settled", cols, i, got, w)
			}
		}

		// The open block is the only row that gains paint, and no row doubles.
		last := strings.TrimRight(segText(want[len(want)-1]), " ")
		if last != "Second paragraph arriving now" {
			t.Fatalf("%d cols: the settled tail = %q", cols, last)
		}
		if n := strings.Count(liveText(liveRows), "Second paragraph"); n != 1 {
			t.Fatalf("%d cols: the live tail painted the answer %d times", cols, n)
		}
		if n := strings.Count(gridText(testutilGrid(t, settled)), "Second paragraph"); n != 1 {
			t.Fatalf("%d cols: the settled frame painted the answer %d times", cols, n)
		}
	}
}

// TestClosedEnd pins the boundary rule: a blank line outside an unclosed fence,
// and a closing fence, each end a block. A blank line inside a fence is code.
func TestClosedEnd(t *testing.T) {
	cases := []struct{ name, src, closed string }{
		{"nothing closed", "one partial line", ""},
		{"a closed block", "one closed.\n\n", "one closed.\n\n"},
		{"an open block after", "one closed.\n\nopen", "one closed.\n\n"},
		{"a leading blank line", "\n\nintro", ""},
		{"a blank line of spaces", "intro\n\n  \nopen", "intro\n\n  \n"},
		{"a blank line inside a fence", "intro\n\n```go\ncode\n\ncode\n", "intro\n\n"},
		{"a closed fence", "intro\n\n```go\ncode\n```\n", "intro\n\n```go\ncode\n```\n"},
		{"a fence then an open block", "intro\n\n```go\ncode\n```\nopen", "intro\n\n```go\ncode\n```\n"},
		{"a tilde fence", "intro\n\n~~~\ncode\n~~~\nnext", "intro\n\n~~~\ncode\n~~~\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.src[:closedEnd(c.src)]; got != c.closed {
				t.Fatalf("closed = %q, want %q", got, c.closed)
			}
		})
	}
}

// TestLiveFenceStaysPlainUntilItCloses proves a fence that is still arriving is
// plain text, blank lines inside it and all, and that the block it becomes is
// styled once its own closing line lands.
func TestLiveFenceStaysPlainUntilItCloses(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("do it")), 80, 40)
	m.busy = true
	width := m.layoutOf().width

	m.live = "Intro paragraph.\n\n```go\nfmt.Println(\"hi\")\n\nmore code\n"
	rows := m.liveRows(width)
	if text := liveText(rows); !strings.Contains(text, "```go") || !strings.Contains(text, "more code") {
		t.Fatalf("the arriving fence is not plain:\n%s", text)
	}
	if strings.Contains(liveText(rows), "more code\n\n") {
		t.Fatalf("the blank line inside the fence painted a row:\n%s", liveText(rows))
	}
	for _, row := range rows[1:] {
		if strings.TrimSpace(segText(row)) == "" {
			continue // the blank row between the closed paragraph and the fence
		}
		for _, seg := range row {
			if seg.FG != th.Palette.RailText {
				t.Fatalf("the arriving fence paints %+v, want plain prose", seg)
			}
		}
	}
	// The paragraph above the fence is already styled.
	if got := liveText(rows[:1]); got != "Intro paragraph." {
		t.Fatalf("the closed paragraph = %q", got)
	}

	m.live += "```\n"
	rows = m.liveRows(width)
	if text := liveText(rows); strings.Contains(text, "```") {
		t.Fatalf("the finished fence kept its marks:\n%s", text)
	}
	label := segOf(t, rows, "go")
	if label.FG != fenceLabelColour() {
		t.Fatalf("the finished fence's label = %+v, want the dim accent", label)
	}
	if strings.Contains(liveText(rows), "more code") == false {
		t.Fatalf("the finished fence lost its body:\n%s", liveText(rows))
	}

	m.live += "\nNext paragraph."
	rows = m.liveRows(width)
	if got := liveText(rows[len(rows)-1:]); got != "Next paragraph." {
		t.Fatalf("the open block after the fence = %q", got)
	}
	if segOf(t, rows, "go").FG != fenceLabelColour() {
		t.Fatal("the fence lost its paint when the next block arrived")
	}
}

// TestLiveStyledPrefixIsNotReparsed proves the cost: a tick that closes no block
// parses nothing and keeps the rows it built, a block that closes costs one
// parse, and a width change rebuilds once.
func TestLiveStyledPrefixIsNotReparsed(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("do it")), 60, 40)
	m.busy = true
	width := m.layoutOf().width
	m.live = "One block.\n\nTwo block.\n\nThree"

	base := m.liveParses
	first := m.liveRows(width)
	if got := m.liveParses - base; got != 1 {
		t.Fatalf("the first frame cost %d parses, want 1", got)
	}
	for i := 0; i < 20; i++ {
		m.live += " more"
		m.liveRows(width)
		if got := m.liveParses - base; got != 1 {
			t.Fatalf("tick %d re-parsed the closed prefix: %d parses", i, got)
		}
	}
	if again := m.liveRows(width); &again[0][0] != &first[0][0] {
		t.Fatal("the styled rows were rebuilt by a tick that closed nothing")
	}

	// A block closing costs one parse, not one per tick.
	m.live += "\n\nFour"
	m.liveRows(width)
	if got := m.liveParses - base; got != 2 {
		t.Fatalf("a closed block cost %d parses, want 1 more", got)
	}
	// The rows it built are the settled rows for that prefix.
	prefix := m.live[:closedEnd(m.live)]
	want, ok := m.answerRows(width, prefix)
	if !ok {
		t.Fatal("the closed prefix rendered no rows")
	}
	got := m.liveRows(width)
	if len(got) < len(want) {
		t.Fatalf("live rows = %d, want at least %d", len(got), len(want))
	}
	sameRows(t, "the rebuilt prefix", got[:len(want)], want)

	// A width change rebuilds everything, once.
	before := m.liveParses
	m.liveRows(width - 10)
	if got := m.liveParses - before; got != 1 {
		t.Fatalf("the width change cost %d parses, want 1", got)
	}
}

// TestStrikeAndLinkPaint proves the answer's two new roles land in sin's
// palette off the prose colour: strike in the rail dim, a link in the accent,
// neither on a background, and a struck word in a title taking the heading's
// colour instead.
func TestStrikeAndLinkPaint(t *testing.T) {
	const answer = "a ~~struck~~ word and a [link](https://example.com/x) here\n\n## a ~~quiet~~ title\n"
	m := modelFor(t, fakeLog(t, "main", userRecord("do it"), assistantRecord(answer)), 60, 20)
	grid := testutilGrid(t, m)

	struck := cellOfText(t, grid, "struck")
	if !sameRGB(struck.Style.Fg, th.Palette.RailDim) {
		t.Errorf("struck = %+v, want the rail dim", struck)
	}
	if sameRGB(struck.Style.Fg, th.Palette.RailText) {
		t.Error("struck paints the prose colour")
	}
	if !sameRGB(struck.Style.Bg, th.Palette.RailBG) {
		t.Errorf("struck carries ground %+v, want the rail ground", struck.Style.Bg)
	}
	link := cellOfText(t, grid, "link")
	if !sameRGB(link.Style.Fg, th.Palette.BarAccent) {
		t.Errorf("link = %+v, want the accent", link)
	}
	if link.Style.Fg == struck.Style.Fg {
		t.Error("a link and a struck word paint the same colour")
	}
	if !sameRGB(link.Style.Bg, th.Palette.RailBG) {
		t.Errorf("link carries ground %+v, want the rail ground", link.Style.Bg)
	}
	if quiet := cellOfText(t, grid, "quiet"); !sameRGB(quiet.Style.Fg, th.Palette.BarAccent) {
		t.Errorf("a struck word in a title = %+v, want the heading's accent", quiet)
	}
	text := gridText(grid)
	for _, gone := range []string{"example.com", "~~"} {
		if strings.Contains(text, gone) {
			t.Errorf("%q survived the paint:\n%s", gone, text)
		}
	}

	// The live path maps the same roles: a closed block carries Strike too.
	live := modelFor(t, fakeLog(t, "main", userRecord("do it")), 60, 20)
	live.busy = true
	live.live = answer + "\n"
	if seg := segOf(t, live.liveRows(live.layoutOf().width), "struck"); seg.FG != th.Palette.RailDim {
		t.Errorf("the live tail painted a struck word %+v, want the rail dim", seg)
	}
}

// benchAnswer is a closed answer of n paragraphs, the shape an agent writes:
// prose with a bold run and an inline code span, each block a blank line apart.
func benchAnswer(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString("A paragraph of prose with **bold** and `code` in it, long enough to wrap at eighty columns.\n\n")
	}
	return b.String()
}

// BenchmarkLiveTickOpen measures a tick that only grows the open block: the
// kept rows are reused and nothing is parsed, so the tick pays a wrap of the
// tail and nothing else.
func BenchmarkLiveTickOpen(b *testing.B) {
	m := newModel("main")
	m.cols, m.rows = 80, 40
	m.busy = true
	m.live = benchAnswer(40) + "the open paragraph is still arriving and grows with every chunk"
	width := m.layoutOf().width
	m.liveRows(width)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.liveRows(width)
	}
}

// BenchmarkLiveTickClosed measures a tick that closes one block: the closed
// prefix is parsed again, so the tick pays one markdown parse of the prefix.
func BenchmarkLiveTickClosed(b *testing.B) {
	m := newModel("main")
	m.cols, m.rows = 80, 40
	m.busy = true
	m.live = benchAnswer(40) + "open"
	width := m.layoutOf().width
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.liveStyled = livePrefix{}
		m.liveRows(width)
	}
}

// BenchmarkLiveStream measures a whole answer arriving eight bytes at a time:
// what a tick costs over a turn, and how many of them parse.
func BenchmarkLiveStream(b *testing.B) {
	const chunk = 8
	answer := benchAnswer(40) + "a tail paragraph that stays open until the turn settles"
	width := 80
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m := newModel("main")
		m.cols, m.rows = 80, 40
		m.busy = true
		for at := 0; at < len(answer); at += chunk {
			m.live = answer[:min(at+chunk, len(answer))]
			m.liveRows(width)
		}
		if i == 0 {
			b.ReportMetric(float64(m.liveParses), "parses/stream")
			b.ReportMetric(float64(len(answer))/chunk, "ticks/stream")
			b.ReportMetric(float64(len(answer)), "bytes")
		}
	}
}

// TestLiveHeadingGluesToItsBody proves the gap above the open block is the
// renderer's own: a heading heading a block that is still arriving takes no
// blank row, and a paragraph does.
func TestLiveHeadingGluesToItsBody(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("do it")), 80, 40)
	m.busy = true
	width := m.layoutOf().width

	m.live = "## Title\n\nBody still arriving"
	rows := m.liveRows(width)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want the heading and its body:\n%s", len(rows), liveText(rows))
	}
	if got := liveText(rows); got != "Title\nBody still arriving" {
		t.Fatalf("rows = %q, want the heading glued to its body", got)
	}

	m.live = "## Title\n\nBody that closed.\n\nopen paragraph"
	rows = m.liveRows(width)
	got := liveText(rows)
	if want := "Title\nBody that closed.\n\nopen paragraph"; got != want {
		t.Fatalf("rows = %q, want %q", got, want)
	}
}

// TestLiveRefusedAnswerStaysPlain proves an answer the renderer reads nothing in
// keeps the plain rows the settled path falls back to, and that the refusal is
// not paid for again on every tick.
func TestLiveRefusedAnswerStaysPlain(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("do it")), 60, 20)
	m.busy = true
	width := m.layoutOf().width
	m.live = "```\n```\nstill arriving"
	if text := liveText(m.liveRows(width)); !strings.Contains(text, "```") || !strings.Contains(text, "still arriving") {
		t.Fatalf("the refused answer is not plain:\n%s", text)
	}
	base := m.liveParses
	m.liveRows(width)
	m.liveRows(width)
	if got := m.liveParses - base; got != 0 {
		t.Fatalf("the refusal was paid for again: %d parses", got)
	}
}
