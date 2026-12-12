package sinview

// The frame's tests read the painted bytes back as a grid, because the band and
// the caret are cell facts: a run's background and a reverse attribute do not
// show up in the plain text.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/sin"
	"dm/internal/testutil"
	"dm/internal/theme"
	"dm/internal/tui"
	"dm/internal/vt"

	"github.com/creack/pty"
)

// testutilGrid replays the frame's bytes into a terminal, so a test reads the
// same cells a pane would show.
func testutilGrid(t *testing.T, m *model) *vt.Grid {
	t.Helper()
	return testutil.TestVT(t, max(m.cols, 1), max(m.rows, 1), string(m.screen().Bytes())).Grid()
}

// sameRGB compares a cell colour with a theme colour.
func sameRGB(c vt.Color, want theme.RGB) bool {
	return c.Kind == vt.ColorRGB &&
		c.R == uint8(want.R) && c.G == uint8(want.G) && c.B == uint8(want.B)
}

// sink is a frame writer a test may read while the loop writes it.
type sink struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *sink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *sink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// waitFor blocks until the sink holds want.
func (s *sink) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(s.String(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%q never reached the terminal:\n%q", want, s.String())
}

// openPTY is a terminal at 80x24 for one test.
func openPTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() {
		_ = ptmx.Close()
		_ = tty.Close()
	})
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	return ptmx, tty
}

// TestFrameFillsThePane pins the layout: every row of the pane is written, and
// every row is exactly cols wide.
func TestFrameFillsThePane(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("draw the view"),
		assistantRecord("an answer", call("c1", "Read", `{"path":"a.go"}`)),
		toolResult("c1", "Read", "package sinview"),
	)
	sizes := [][2]int{{100, 30}, {80, 24}, {40, 12}, {20, 8}, {8, 4}, {3, 8}, {2, 4}, {1, 4}}
	for _, size := range sizes {
		m := modelFor(t, log, size[0], size[1])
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

// TestToolPanelHasNoFrame pins the look: a tool call is a tinted panel, not a
// box. A character cell is larger than a box glyph, so a frame left a strip of
// ground between the line and the panel; the panel runs edge to edge instead.
func TestToolPanelHasNoFrame(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("draw the view"),
		assistantRecord("an answer", call("c1", "Read", `{"path":"a.go"}`)),
		toolResult("c1", "Read", "package sinview"),
	)
	m := modelFor(t, log, 100, 30)
	l := m.layoutOf()
	grid := testutilGrid(t, m)
	tint := blockBG()

	panels := 0
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		tinted := 0
		var text strings.Builder
		for x := l.margin; x < l.margin+l.width; x++ {
			cell := grid.Cell(x, y)
			text.WriteString(cell.Content)
			if sameRGB(cell.Style.Bg, tint) {
				tinted++
			}
		}
		if tinted == 0 {
			continue
		}
		panels++
		if tinted != l.width {
			t.Errorf("panel row %d: %d of %d cells are on the panel, want edge to edge", y, tinted, l.width)
		}
		for _, glyph := range []string{
			th.Glyphs.BorderTopLeft, th.Glyphs.BorderTopRight, th.Glyphs.BorderBottomLeft,
			th.Glyphs.BorderVertical, th.Glyphs.BorderHorizontal,
		} {
			if strings.Contains(text.String(), glyph) {
				t.Errorf("panel row %d carries the frame glyph %q: %q", y, glyph, text.String())
			}
		}
	}
	if panels == 0 {
		t.Fatal("no panel row in the body")
	}
}

// blockRowsAt paints one tool call's block at a content width.
func blockRowsAt(width int, name, args, result string) [][]segment.Seg {
	return newModel("main").blockRows(width, blockCall{name: name, args: args, result: result, found: true})
}

// blockRowsWaiting paints one tool call that has no result yet.
func blockRowsWaiting(width int, name, args string) [][]segment.Seg {
	return newModel("main").blockRows(width, blockCall{name: name, args: args})
}

// blockRowsExpanded paints one tool call with ctrl+o set, so the caps are
// lifted.
func blockRowsExpanded(width int, name, args, result string) [][]segment.Seg {
	m := newModel("main")
	m.expandTools = true
	return m.blockRows(width, blockCall{name: name, args: args, result: result, found: true})
}

// blockGutterGlyph is the panel's edge: the theme's workspace bar.
func blockGutterGlyph() string {
	return th.Glyphs.WorkspaceBar
}

// panelText is one panel row's text without the edge and the two pad cells on
// each side. The pad is cut as text rather than as bytes, so a wide body row
// survives it whole.
func panelText(t *testing.T, row []segment.Seg) string {
	t.Helper()
	text := plainRow(row)
	gutter := blockGutterGlyph()
	if !strings.HasPrefix(text, gutter) {
		t.Fatalf("panel row does not start with the edge %q: %q", gutter, text)
	}
	text = strings.TrimPrefix(text, gutter)
	if len(text) < 2*blockPad {
		t.Fatalf("panel row is too short: %q", text)
	}
	return strings.TrimSuffix(strings.TrimPrefix(text, strings.Repeat(" ", blockPad)), strings.Repeat(" ", blockPad))
}

// TestToolPanelTitleIsTheFirstRow pins the title: the tool's name on the panel's
// first row, never the args, flush against the edge, and a name wider than the
// panel is clipped to it.
func TestToolPanelTitleIsTheFirstRow(t *testing.T) {
	long := strings.Repeat("dm/", 100)
	for _, width := range []int{20, 40, 80} {
		rows := blockRowsAt(width, "bash", `{"command":"`+long+`"}`, "ok")
		if got := segment.SegCells(rows[0]); got != width {
			t.Fatalf("%d: the title row is %d cells, want %d", width, got, width)
		}
		title := plainRow(rows[0])
		if !strings.HasPrefix(title, blockGutterGlyph()+"bash") {
			t.Errorf("%d: the title does not name the tool: %q", width, title)
		}
		if strings.Contains(title, "dm/") {
			t.Errorf("%d: the args reached the title row: %q", width, title)
		}
	}

	rows := blockRowsAt(20, strings.Repeat("N", 40), "", "ok")
	title := plainRow(rows[0])
	if got := segment.SegCells(rows[0]); got != 20 {
		t.Fatalf("the clipped title row is %d cells, want 20", got)
	}
	if want := 20 - blockTitleOverhead; strings.Count(title, "N") != want {
		t.Errorf("the name runs %d cells, want the panel's %d: %q", strings.Count(title, "N"), want, title)
	}
}

// TestToolBlockSummaryWrapsTheCommand pins the args inside the box: dim rows
// under the top border hold the wrapped command, a summary longer than three
// wrapped rows ends with a row that counts what it left out, and every row of
// the block is exactly the content width.
func TestToolBlockSummaryWrapsTheCommand(t *testing.T) {
	cmd := strings.Repeat("dm/", 100) // 300 cells, no spaces to break on
	for _, width := range []int{20, 40, 80, 120} {
		rows := blockRowsAt(width, "bash", `{"command":"`+cmd+`"}`, "ok")
		for y, row := range rows {
			if got := segment.SegCells(row); got != width {
				t.Errorf("%d row %d: %d cells, want %d", width, y, got, width)
			}
		}
		want := len(wrapLineAt(cmd, width-blockOverhead, blockInset))
		if want < 1 {
			t.Fatalf("%d: the command wraps to nothing", width)
		}
		var painted []string
		for _, row := range rows[1 : len(rows)-2] {
			// The row is the edge and the body: the summary's ink is the
			// body's run, one cell in. A bash command outranks its dump, so
			// the summary paints RailHeader. The block's last row is its foot.
			if got := row[len(row)-1].FG; got != th.Palette.RailHeader {
				t.Errorf("%d: a summary row is not the header ink: %+v", width, got)
			}
			painted = append(painted, strings.TrimRight(panelText(t, row), " "))
		}
		if got := rows[len(rows)-2][len(rows[len(rows)-2])-1].FG; got != blockRank("bash").body {
			t.Errorf("%d: the body row is not in the tool's ink: %v", width, got)
		}
		shown := want
		if want > toolSummaryLines {
			shown = toolSummaryLines + 1
		}
		if len(painted) != shown {
			t.Fatalf("%d: %d summary rows, want %d (the command wraps to %d)", width, len(painted), shown, want)
		}
		got := strings.Join(painted, "")
		if want > toolSummaryLines {
			last := painted[len(painted)-1]
			if wantRow := fmt.Sprintf("… %d more rows", want-toolSummaryLines); last != wantRow {
				t.Errorf("%d: the cap row is %q, want %q", width, last, wantRow)
			}
			got = strings.Join(painted[:len(painted)-1], "")
		}
		if !strings.HasPrefix(cmd, got) {
			t.Errorf("%d: the summary paints %q, which is not the command's start", width, got)
		}
		if want <= toolSummaryLines && got != cmd {
			t.Errorf("%d: the summary paints %q, want the whole command", width, got)
		}
	}
}

// TestToolBlockKeepsAScriptCommandWhole pins the here-doc: a command written as
// a script paints its lines verbatim, the indentation under the first line
// included, and never folds them to one row or breaks a token across two. The
// args go through json.Marshal, because a provider sends them escaped and the
// log keeps them that way.
func TestToolBlockKeepsAScriptCommandWhole(t *testing.T) {
	// The python here-doc shape an operator really sends: the first line names
	// the interpreter and the redirection, the body is indented, and the marker
	// ends it.
	script := "python3 - <<'EOF'\nimport sys\nfor line in sys.stdin:\n    print(line.strip())\nEOF"
	wire, err := json.Marshal(map[string]string{"command": script})
	if err != nil {
		t.Fatal(err)
	}
	for _, width := range []int{40, 80} {
		rows := blockRowsAt(width, "bash", string(wire), "ok")
		// Title, five script lines, the body, the foot.
		if len(rows) != 2+5+1 {
			t.Fatalf("%d: the block is %d rows, want title, five script lines and the body", width, len(rows))
		}
		for y, line := range strings.Split(script, "\n") {
			got := strings.TrimRight(panelText(t, rows[y+1]), " ")
			if got != line {
				t.Errorf("%d: script row %d paints %q, want the line verbatim: %q", width, y, got, line)
			}
		}
	}
	// At 20 columns the widest script line cannot fit the row, so the wrap
	// hard-breaks it; the block still holds its shape and every row is still
	// the content width.
	rows := blockRowsAt(20, "bash", string(wire), "ok")
	for y, row := range rows {
		if got := segment.SegCells(row); got != 20 {
			t.Errorf("20 row %d: %d cells, want 20", y, got)
		}
	}
	if got := strings.TrimRight(panelText(t, rows[1]), " "); got != "python3 -" {
		t.Errorf("20: the first script row paints %q, want the interpreter line", got)
	}
}

// TestScriptLinesKeepTheirTabStops pins a script's indentation: each line's
// tabs expand from that line's own start, so a Makefile recipe lands a tab stop
// deep of its target and can be copied back and run. A tab must never be
// measured from the block's inset, or the recipe is flattened to one space.
func TestScriptLinesKeepTheirTabStops(t *testing.T) {
	script := "cat > Makefile <<'EOF'\nrun:\n\techo hi\nEOF"
	wire, err := json.Marshal(map[string]string{"command": script})
	if err != nil {
		t.Fatal(err)
	}
	for _, width := range []int{90, 40, 20} {
		rows := blockRowsAt(width, "bash", string(wire), "ok")
		// The recipe line wraps to one row at each width, so the block is
		// title, four script lines (the command wraps to two at 20), body and
		// foot. Find the rows by their text rather than their index.
		var gotRun, gotRecipe, gotEnd bool
		for _, row := range rows {
			got := strings.TrimRight(panelText(t, row), " ")
			switch {
			case strings.HasSuffix(got, "run:"):
				gotRun = true
			case strings.HasSuffix(got, "echo hi"):
				gotRecipe = true
				// The recipe's depth is read against the target line, not
				// against the row's pad: the tab expands to the next stop
				// from its own line's start, and the pad is not part of the
				// operator's command.
				if depth := strings.Index(got, "echo hi"); depth != tabStop {
					t.Errorf("%d: the recipe paints %d cells in, want the tab stop of four: %q", width, depth, got)
				}
			case got == "EOF":
				gotEnd = true
			}
		}
		if !gotRun || !gotRecipe || !gotEnd {
			t.Errorf("%d: the here-doc lost a line: run=%v recipe=%v end=%v", width, gotRun, gotRecipe, gotEnd)
		}
		for y, row := range rows {
			if got := segment.SegCells(row); got != width {
				t.Errorf("%d row %d: %d cells, want %d", width, y, got, width)
			}
		}
	}

	// A python block keeps its nesting: two levels, four cells apart, the
	// depth each line's own tabs expand to.
	py := "if x:\n\tprint(1)\n\t\tprint(2)"
	wire2, err := json.Marshal(map[string]string{"command": py})
	if err != nil {
		t.Fatal(err)
	}
	rows := blockRowsAt(90, "bash", string(wire2), "ok")
	depths := []int{}
	for _, row := range rows {
		got := strings.TrimRight(panelText(t, row), " ")
		if i := strings.Index(got, "print(1)"); i >= 0 {
			depths = append(depths, i)
		}
		if i := strings.Index(got, "print(2)"); i >= 0 {
			depths = append(depths, i)
		}
	}
	if len(depths) != 2 {
		t.Fatalf("the python block paints %d call rows, want two", len(depths))
	}
	// One tab and two tabs, each expanded from the line's own start: four
	// cells apart, whatever the row's pad adds on both.
	if depths[0] != tabStop || depths[1] != 2*tabStop {
		t.Errorf("the python block nests at depths %v, want [4 8]: two levels, four cells apart", depths)
	}

	// The painted rows never lose a leading tab silently: the tab bytes read
	// back out of the args decide the depth the row must paint, past the
	// row's own pad.
	lines := strings.Split(py, "\n")
	for y, line := range lines {
		tabs := len(line) - len(strings.TrimLeft(line, "\t"))
		got := strings.TrimRight(panelText(t, rows[y+1]), " ")
		gotDepth := strings.Index(got, strings.TrimLeft(line, "\t"))
		if gotDepth != tabs*tabStop {
			t.Errorf("script row %d paints depth %d, want the %d tab(s) the args carry: %d cells", y, gotDepth, tabs, tabs*tabStop)
		}
	}
}

// TestSingleLineCommandKeepsItsTabAlign pins the single line rule: a tab inside
// a one line command is alignment against the terminal, so it still expands
// from the block's inset column and folds with the rest of the command.
func TestSingleLineCommandKeepsItsTabAlign(t *testing.T) {
	cmd := "echo\ta\tb"
	wire, err := json.Marshal(map[string]string{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	rows := blockRowsAt(90, "bash", string(wire), "ok")
	// One summary row: the fold makes the command one line of single spaces.
	// Title, that row, the body, the foot.
	if len(rows) != 3+1 {
		t.Fatalf("the block is %d rows, want title, one summary row, the body and the foot", len(rows))
	}
	if got := strings.TrimRight(panelText(t, rows[1]), " "); got != "echo a b" {
		t.Errorf("the summary paints %q, want the folded command", got)
	}
}

// TestToolBlockCollapsesASingleLineCommand pins the other half of the rule: a
// one line command still folds its runs of whitespace to one line and still
// caps at the three rows a one line command is worth.
func TestToolBlockCollapsesASingleLineCommand(t *testing.T) {
	cmd := "echo   " + strings.Repeat("dm/", 100) // one line, 300 cells of it
	for _, width := range []int{20, 40} {
		rows := blockRowsAt(width, "bash", `{"command":"`+cmd+`"}`, "ok")
		want := len(wrapLineAt(collapse(cmd), width-blockOverhead, blockInset))
		if want < 1 {
			t.Fatalf("%d: the command wraps to nothing", width)
		}
		if want <= toolSummaryLines {
			t.Fatalf("%d: the command wraps to %d rows, want more than the cap", width, want)
		}
		// title, three summary rows, the cap row, the body.
		// title, three summary rows, the cap row, the body, the foot.
		if len(rows) != 2+toolSummaryLines+2 {
			t.Fatalf("%d: the block is %d rows, want title, three summary rows, the cap row, the body and the foot", width, len(rows))
		}
		last := strings.TrimRight(panelText(t, rows[len(rows)-3]), " ")
		if wantRow := fmt.Sprintf("… %d more rows", want-toolSummaryLines); last != wantRow {
			t.Errorf("%d: the cap row is %q, want %q", width, last, wantRow)
		}
	}
	// The fold itself: a one line value with runs of whitespace collapses to
	// one line.
	if got, want := toolSummary(`{"command":"echo    a   b"}`), "echo a b"; got != want {
		t.Errorf("the one line summary reads %q, want %q", got, want)
	}
}

// TestToolBlockCapsAScriptAtEightRows pins the script's cap: a command written
// as more rows than the script cap still ends with the more rows line, which
// counts what it left out.
func TestToolBlockCapsAScriptAtEightRows(t *testing.T) {
	script := "for i in 1 2 3; do\n" + strings.Repeat("  echo line\n", 20) + "done"
	wire, err := json.Marshal(map[string]string{"command": script})
	if err != nil {
		t.Fatal(err)
	}
	for _, width := range []int{20, 40, 80} {
		rows := blockRowsAt(width, "bash", string(wire), "ok")
		var want int
		for _, line := range strings.Split(script, "\n") {
			want += len(wrapLineAt(line, width-blockOverhead, blockInset))
		}
		if want <= toolScriptLines {
			t.Fatalf("%d: the script wraps to %d rows, want more than the cap", width, want)
		}
		// title, the cap's eight rows, the cap row, the body, the foot.
		if len(rows) != 2+toolScriptLines+2 {
			t.Fatalf("%d: the block is %d rows, want title, eight summary rows, the cap row, the body and the foot", width, len(rows))
		}
		last := strings.TrimRight(panelText(t, rows[len(rows)-3]), " ")
		if wantRow := fmt.Sprintf("… %d more rows", want-toolScriptLines); last != wantRow {
			t.Errorf("%d: the cap row is %q, want %q", width, last, wantRow)
		}
	}
}

// TestToolBlockCollapsesRawJSON pins the raw argument: a summary whose chosen
// value is the JSON itself still folds to one line, because this rule is about
// a command written as a script and not about pretty printing JSON.
func TestToolBlockCollapsesRawJSON(t *testing.T) {
	args := `{ "target": "a.go",  "note": "two  words" }`
	if got, want := toolSummary(args), collapse(args); got != want {
		t.Fatalf("the raw JSON summary reads %q, want the folded %q", got, want)
	}
	rows := blockRowsAt(80, "unknown_tool", args, "ok")
	if len(rows) != 4 { // title, one summary row, body, foot
		t.Fatalf("the block is %d rows, want title, one summary row, the body and the foot", len(rows))
	}
	if got := strings.TrimRight(panelText(t, rows[1]), " "); got != collapse(args) {
		t.Errorf("the raw JSON paints %q, want the folded %q", got, collapse(args))
	}
}

// TestWrapLineCostsOnePassOverTheLine proves a long line wraps in one pass.
// A log that echoed a pane's repaints holds a single line of tens of megabytes,
// and a wrap that re-measures the remainder for every row never returns: the
// pane that opens that log reads as crashed. The deadline is the assertion, so
// the fix cannot slide back into a slow loop unnoticed.
func TestWrapLineCostsOnePassOverTheLine(t *testing.T) {
	const width = 74
	line := strings.Repeat("dm/", 1<<20) // 3 MB on one line
	done := make(chan []string, 1)
	go func() { done <- wrapLine(line, width) }()
	var rows []string
	select {
	case rows = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("wrapping a 3 MB line took over ten seconds")
	}
	if len(rows) < 2 {
		t.Fatalf("the line wrapped to %d rows", len(rows))
	}
	for i, row := range rows {
		if got := cells.Cells(row); got > width {
			t.Fatalf("row %d is %d cells, past the %d a row holds", i, got, width)
		}
	}
	if got := strings.Join(rows, ""); got != line {
		t.Fatalf("the rows join to %d bytes, want the line's %d", len(got), len(line))
	}
}

// TestToolBlockWithoutArgsKeepsItsShape pins the empty summary: no rows, so the
// block is the top border, the body and the bottom border, as before.
func TestToolBlockWithoutArgsKeepsItsShape(t *testing.T) {
	for _, args := range []string{"", "  "} {
		rows := blockRowsAt(40, "Read", args, "package sinview")
		if len(rows) != 3 {
			t.Fatalf("args %q: panel is %d rows, want the title, the body and the foot", args, len(rows))
		}
		if got := strings.TrimRight(panelText(t, rows[2]), " "); got != "" {
			t.Errorf("args %q: the foot row paints %q, want only the tint", args, got)
		}
		for y, row := range rows {
			if got := segment.SegCells(row); got != 40 {
				t.Errorf("args %q row %d: %d cells, want 40", args, y, got)
			}
		}
		if got := strings.TrimRight(panelText(t, rows[1]), " "); got != "package sinview" {
			t.Errorf("args %q: the body row is %q", args, got)
		}
		// The foot closes the panel with the state ink on its gutter.
		if rows[2][0].FG != th.States["done"].Colour {
			t.Errorf("args %q: the foot's gutter paints %v, want the done ink", args, rows[2][0].FG)
		}
	}
}

// TestToolBlockSurfacesTheTint pins the surface: every panel row is the edge and
// the body, two segments of the content width on the tint, so the color reaches
// the panel's own edge and the ground outside it never cuts in.
func TestToolBlockSurfacesTheTint(t *testing.T) {
	tint := blockBG()
	if tint == th.Palette.RailBG {
		t.Fatal("the block tint is the rail ground: a call would not read as its own surface")
	}
	for y, row := range blockRowsAt(40, "bash", `{"command":"ls"}`, "ok") {
		// The title row is the edge, the name and the outcome; every other
		// row is the edge and the body. All of them carry the tint.
		if len(row) != 2 && len(row) != 3 {
			t.Errorf("row %d is %d segments, want the panel's edge and its runs", y, len(row))
		}
		if got := segment.SegCells(row); got != 40 {
			t.Errorf("row %d is %d cells, want 40", y, got)
		}
		for _, seg := range row {
			if seg.BG != tint {
				t.Errorf("row %d segment %q is on %+v, want the tint %+v", y, seg.Text, seg.BG, tint)
			}
		}
	}

	m := newModel("main")
	for _, seg := range m.ground(40) {
		if seg.BG != th.Palette.RailBG {
			t.Errorf("the ground is on %+v, want the rail ground", seg.BG)
		}
	}
}

// TestSkillReadIsOneLine pins the skill call: the body is instructions, so the
// block is the title row and its foot and no more, the title names what loaded,
// and the body never enters the turn.
func TestSkillReadIsOneLine(t *testing.T) {
	body := "# dungeon\n\n" + strings.Repeat("step\n", 40)
	for _, width := range []int{92, 40, 20, 12} {
		rows := blockRowsAt(width, "skill", `{"name":"dungeon"}`, body)
		if len(rows) != 2 {
			t.Fatalf("%d: a skill read is %d rows, want the title and the foot", width, len(rows))
		}
		for y, row := range rows {
			if got := segment.SegCells(row); got != width {
				t.Errorf("%d row %d: %d cells, want %d", width, y, got, width)
			}
			if row[0].Text != blockGutterGlyph() {
				t.Errorf("%d row %d does not open with the block gutter", width, y)
			}
			if row[0].FG != th.States["done"].Colour {
				t.Errorf("%d row %d paints %v, want the done ink", width, y, row[0].FG)
			}
			for _, seg := range row {
				if seg.BG != blockBG() {
					t.Errorf("%d row %d is on %+v, want the block tint", width, y, seg.BG)
				}
			}
		}
		text := strings.TrimRight(plainRow(rows[0]), " ")
		// The title clips the name rather than wrapping it, so a narrow
		// pane holds the mark, the tool's name, and as much of the skill's
		// as fits. The mark survives at the narrowest width that paints any
		// name at all.
		if !strings.HasPrefix(strings.TrimPrefix(text, blockGutterGlyph()), skillMark+" skill") {
			t.Errorf("%d: the line does not carry the mark and the tool's name: %q", width, text)
		}
		if strings.Contains(text, "step") {
			t.Errorf("%d: the body reached the turn: %q", width, text)
		}
	}
	// The name reads whole where the row holds it, mark included.
	if rows := blockRowsAt(40, "skill", `{"name":"dungeon"}`, body); !strings.Contains(plainRow(rows[0]), skillMark+" skill dungeon") {
		t.Errorf("the line does not name the skill: %q", plainRow(rows[0]))
	}
	// The size meta sits flush right through the meta every block uses.
	rows := blockRowsAt(92, "skill", `{"name":"dungeon"}`, body)
	if meta := blockTitleMeta(t, rows[0]); !strings.HasSuffix(meta, fmt.Sprintf("%d B", len(body))) {
		t.Errorf("the meta reads %q, want the body's %d bytes", meta, len(body))
	}
	// An unnamed skill still names the tool and keeps the shape.
	if rows := blockRowsAt(40, "skill", "{}", body); len(rows) != 2 || !strings.Contains(plainRow(rows[0]), "skill") {
		t.Errorf("an unnamed skill is %q", plainRow(rows[0]))
	}
}

// TestSkillMarkSurvivesTheNarrowPane pins the mark's cells: the mark rides the
// name, so it is painted wherever any name is painted at all. Below that the row
// has no room for a name, and the mark gives way with it. Every row stays
// exactly the content width.
func TestSkillMarkSurvivesTheNarrowPane(t *testing.T) {
	for width := 4; width <= 20; width++ {
		rows := blockRowsAt(width, "skill", `{"name":"dungeon"}`, "instructions")
		if len(rows) != 2 {
			t.Fatalf("%d: a skill read is %d rows, want the title and the foot", width, len(rows))
		}
		for y, row := range rows {
			if got := segment.SegCells(row); got != width {
				t.Errorf("%d row %d: %d cells, want %d", width, y, got, width)
			}
		}
		text := strings.TrimRight(plainRow(rows[0]), " ")
		// The edge and the trailing pad are what a title spends, so a row that
		// leaves a cell of name is the first width that paints the mark.
		hasName := width-blockTitleOverhead >= cells.Cells(skillMark)
		if hasName && !strings.Contains(text, skillMark) {
			t.Errorf("%d: the title %q paints a name without the mark", width, text)
		}
		if !hasName && strings.Contains(text, skillMark) {
			t.Errorf("%d: the title %q paints a name the row cannot hold", width, text)
		}
	}
}

// TestToolBlockStartsWithTheEdge pins the left edge: every row of a call's block
// opens with the theme's workspace bar in the call's state colour, on the same
// tint as the rest of the row, and the edge is its own run so the body stays
// tellable from it.
func TestToolBlockStartsWithTheEdge(t *testing.T) {
	tint := blockBG()
	gutter := blockGutterGlyph()
	if cells.Cells(gutter) != 1 {
		t.Fatalf("the edge glyph is %d cells, want one", cells.Cells(gutter))
	}
	cases := []struct {
		name   string
		args   string
		result string
		want   theme.RGB
	}{
		{"bash", `{"command":"ls"}`, "ok", th.States["done"].Colour},
		{"read", `{"path":"a.go"}`, "package sinview", th.States["done"].Colour},
		{"write", `{"path":"a.go"}`, "wrote 12 bytes", th.States["done"].Colour},
		{"edit", `{"path":"a.go"}`, "replaced once", th.States["done"].Colour},
		{"ask", `{"question":"which?"}`, "the second", th.States["done"].Colour},
		{"mcp__svc__lookup", `{"query":"x"}`, "found", th.States["done"].Colour},
		{"long_tool_name_with_args", `{"command":"ls -la","path":"a.go"}`, "one\ntwo", th.States["done"].Colour},
	}
	for _, c := range cases {
		rows := blockRowsAt(40, c.name, c.args, c.result)
		if len(rows) == 0 {
			t.Fatalf("%s: no rows", c.name)
		}
		for y, row := range rows {
			if len(row) < 2 {
				t.Fatalf("%s row %d: %d segments, want the edge and the body", c.name, y, len(row))
			}
			first := row[0]
			if first.Text != gutter {
				t.Errorf("%s row %d starts with %q, want the edge %q", c.name, y, first.Text, gutter)
			}
			if first.FG != c.want {
				t.Errorf("%s row %d edge ink is %v, want the state %v", c.name, y, first.FG, c.want)
			}
			for _, seg := range row {
				if seg.BG != tint {
					t.Errorf("%s row %d segment %q is on %+v, want the tint %+v", c.name, y, seg.Text, seg.BG, tint)
				}
			}
		}
	}
}

// TestToolBlockRanksTheInk pins the ranking by what a tool's output is for. The
// values are exact RGB, so a future palette shift cannot silently re-invert the
// order: on the block tint RailText is 11.65:1, RailHeader 6.01:1 and RailDim
// 4.60:1, so a command must outshine its own dump and an answer must outshine
// its command.
func TestToolBlockRanksTheInk(t *testing.T) {
	// The command ranking: the summary is the artefact, the dump is context.
	for _, name := range []string{"bash", "write", "edit", "BASH"} {
		rank := blockRank(name)
		if rank.summary != (theme.RGB{R: 166, G: 169, B: 189}) { // RailHeader
			t.Errorf("%s paints its summary in %v, want RailHeader", name, rank.summary)
		}
		if rank.body != (theme.RGB{R: 143, G: 147, B: 168}) { // RailDim
			t.Errorf("%s paints its body in %v, want RailDim", name, rank.body)
		}
	}
	// The answer ranking: the dump is the answer, the command is context. An
	// unknown name keeps it, so a new tool is never demoted by default.
	for _, name := range []string{"read", "code", "ask", "mcp__svc__lookup", "tool_search", "unknown_tool_v9", ""} {
		rank := blockRank(name)
		if rank.summary != (theme.RGB{R: 143, G: 147, B: 168}) { // RailDim
			t.Errorf("%s paints its summary in %v, want RailDim", name, rank.summary)
		}
		if rank.body != (theme.RGB{R: 233, G: 234, B: 241}) { // RailText
			t.Errorf("%s paints its body in %v, want RailText", name, rank.body)
		}
	}

	// The painted rows say the same, and the ranking is a real order: the
	// summary of a bash block outshines every body row of it, and the body of
	// a read block outshines the summary row.
	bash := blockRowsAt(40, "bash", `{"command":"ls","path":"a.go"}`, "line one\nline two\n")
	bashSummary := bash[1][len(bash[1])-1].FG
	if bashSummary != (theme.RGB{R: 166, G: 169, B: 189}) {
		t.Errorf("the bash summary paints %v, want RailHeader", bashSummary)
	}
	for y, row := range bash[2 : len(bash)-1] {
		if got := row[len(row)-1].FG; got != (theme.RGB{R: 143, G: 147, B: 168}) {
			t.Errorf("the bash body row %d paints %v, want RailDim", y, got)
		}
		if got := bashSummary; got == (theme.RGB{R: 143, G: 147, B: 168}) {
			t.Errorf("the bash summary ties its dump at row %d", y)
		}
	}

	read := blockRowsAt(40, "read", `{"path":"a.go"}`, "line one\nline two\n")
	readSummary := read[1][len(read[1])-1].FG
	if readSummary != (theme.RGB{R: 143, G: 147, B: 168}) {
		t.Errorf("the read summary paints %v, want RailDim", readSummary)
	}
	for y, row := range read[2 : len(read)-1] {
		if got := row[len(row)-1].FG; got != (theme.RGB{R: 233, G: 234, B: 241}) {
			t.Errorf("the read body row %d paints %v, want RailText", y, got)
		}
	}
	// The foot ends the panel: the tint, the state gutter, nothing else.
	foot := read[len(read)-1]
	if foot[0].FG != th.States["done"].Colour {
		t.Errorf("the foot's gutter paints %v, want the done ink", foot[0].FG)
	}
	if got := strings.TrimSpace(plainRow(foot[1:])); got != "" {
		t.Errorf("the foot paints %q, want only the tint", got)
	}
}

// TestToolBlockStateColour pins the edge and title ink: a call with no result
// yet is working, and a call whose result the log holds is done. Failure is not
// read here: it is the exit status's business.
func TestToolBlockStateColour(t *testing.T) {
	working := th.States["working"].Colour
	done := th.States["done"].Colour
	if working == done {
		t.Fatal("the working and done inks are the same colour")
	}
	pending := blockRowsWaiting(40, "bash", `{"command":"sleep 5"}`)
	filled := blockRowsAt(40, "bash", `{"command":"ls"}`, "ok")
	if len(pending) == 0 || len(filled) == 0 {
		t.Fatal("a block painted no rows")
	}
	for _, row := range pending {
		if row[0].FG != working {
			t.Errorf("a waiting row's edge paints %v, want the working ink", row[0].FG)
		}
	}
	for _, row := range filled {
		if row[0].FG != done {
			t.Errorf("a settled row's edge paints %v, want the done ink", row[0].FG)
		}
	}
	// The title carries the same state as the edge, on its name run. The
	// outcome flush right is the dim ink by design.
	for _, r := range []struct {
		rows [][]segment.Seg
		want theme.RGB
	}{{pending, working}, {filled, done}} {
		title := r.rows[0]
		if !strings.Contains(plainRow(title), "bash") {
			t.Fatalf("the first row is not the title: %q", plainRow(title))
		}
		for _, seg := range title[:2] {
			if seg.FG != r.want {
				t.Errorf("the title's name paints %v, want the state %v", seg.FG, r.want)
			}
		}
	}
}

// TestToolBlockPaintsAFailure pins the failure ink. The shape of the result
// decides, and the two shapes are exact: a result that ends with an exit line is
// the command's own, and its status rules; a one line "error: " result with no
// exit line is the tool's refusal. A multi line result with no exit line is
// neither, because a command's output can begin with those bytes and a refusal
// is one line.
func TestToolBlockPaintsAFailure(t *testing.T) {
	err := th.States["error"].Colour
	done := th.States["done"].Colour

	// A tool's own refusal: one line, "error: ", no exit line. The meta reads
	// "error", the way an exit reads "exit N".
	rows := blockRowsAt(40, "read", `{"path":"nope.go"}`, "error: open nope.go: no such file or directory")
	if rows[0][0].FG != err || rows[0][1].FG != err {
		t.Errorf("the refused title paints %v and %v, want the error ink on the gutter and the name", rows[0][0].FG, rows[0][1].FG)
	}
	if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, "error ") {
		t.Errorf("the refused meta reads %q, want the error outcome", meta)
	}
	for y, row := range rows {
		if row[0].FG != err {
			t.Errorf("the refused row %d paints %v, want the error ink", y, row[0].FG)
		}
	}

	// bash appends its status on every run, so a command whose own output
	// begins with "error: " is a clean run: the exit line rules it.
	rows = blockRowsAt(40, "bash", `{"command":"cat log"}`, "error: connection refused\nexit: 0\n")
	if rows[0][0].FG != done {
		t.Errorf("a clean run whose output begins with an error line paints %v, want the done ink", rows[0][0].FG)
	}
	if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, "✓ ") {
		t.Errorf("a clean run's meta reads %q, want the tick", meta)
	}

	// A command that printed and then died at the exec layer carries an exit
	// line with a non-zero status, so the error ink and the exit meta.
	rows = blockRowsAt(40, "bash", `{"command":"x"}`, "some output\nerror: exec failed\nexit: 1")
	if rows[0][0].FG != err {
		t.Errorf("an exec-layer failure paints %v, want the error ink", rows[0][0].FG)
	}
	if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, "exit 1 ") {
		t.Errorf("an exec-layer failure's meta reads %q, want the exit status", meta)
	}

	// An "error:" line under the first line is the command's output.
	rows = blockRowsAt(40, "bash", `{"command":"x"}`, "first line\nerror: later\n")
	if rows[0][0].FG != done {
		t.Errorf("a later error line paints %v, want the done ink", rows[0][0].FG)
	}

	// A non-bash tool's multi line result is not a refusal, even when the
	// first line begins like one: a refusal is one line, and a command's
	// output can begin with those bytes. Painted done, with the reason named.
	rows = blockRowsAt(40, "read", `{"path":"a.go"}`, "error: line one\nand more detail\n")
	if rows[0][0].FG != done {
		t.Errorf("a multi line result paints %v, want the done ink: the refusal rule is one line only", rows[0][0].FG)
	}

	// A tool with no result still reads running.
	pending := blockRowsWaiting(40, "bash", `{"command":"sleep 5"}`)
	if pending[0][0].FG != th.States["working"].Colour {
		t.Errorf("a waiting block paints %v, want the working ink", pending[0][0].FG)
	}
	if meta := blockTitleMeta(t, pending[0]); !strings.HasPrefix(meta, "running") {
		t.Errorf("a waiting block's meta reads %q, want the running line", meta)
	}
}

// TestSkillLoadPaintsAFailure pins the skill line's failure: a failed load
// paints the error ink on its one row, and a good load keeps the dim one. The
// row's shape, its ⊕ mark and its rail ground, is not this test's to change.
func TestSkillLoadPaintsAFailure(t *testing.T) {
	err := th.States["error"].Colour
	done := th.States["done"].Colour
	rows := blockRowsAt(40, "skill", `{"name":"dungeon"}`, "instructions")
	if len(rows) != 2 {
		t.Fatalf("a good load is %d rows, want the title and the foot", len(rows))
	}
	for y, row := range rows {
		if row[0].FG != done {
			t.Errorf("a good load row %d paints %v, want the done ink", y, row[0].FG)
		}
	}

	rows = blockRowsAt(40, "skill", `{"name":"nope"}`, `error: no skill named "nope"`)
	if len(rows) != 2 {
		t.Fatalf("a failed load is %d rows, want the title and the foot", len(rows))
	}
	for y, row := range rows {
		// The error ink reaches the gutter, the mark and the name: the
		// title's first two runs are the gutter and the mark-plus-name.
		if row[0].FG != err || row[1].FG != err {
			t.Errorf("a failed load row %d paints %v and %v, want the error ink", y, row[0].FG, row[1].FG)
		}
	}
	text := plainRow(rows[0])
	if !strings.Contains(text, skillMark+" skill nope") {
		t.Errorf("the failed line does not name the load with its mark: %q", text)
	}
	if got := segment.SegCells(rows[0]); got != 40 {
		t.Errorf("the failed line is %d cells, want 40", got)
	}
}

// TestToolBlockFillsTheContentWidth pins every row of a block to exactly the
// content width, at the widths a pane really takes, so the tint reaches the last
// cell and the renderer never leaves a hole beside a row.
func TestToolBlockFillsTheContentWidth(t *testing.T) {
	cmd := strings.Repeat("dm/", 100)
	for _, width := range []int{20, 40, 80} {
		for _, name := range []string{"bash", "read", "write", "edit", "ask", "mcp__svc__lookup"} {
			for _, rows := range [][][]segment.Seg{
				blockRowsAt(width, name, `{"command":"`+cmd+`"}`, strings.Repeat("out\n", 30)),
				blockRowsWaiting(width, name, `{"command":"ls"}`),
			} {
				for y, row := range rows {
					if got := segment.SegCells(row); got != width {
						t.Errorf("%d %s row %d: %d cells, want %d", width, name, y, got, width)
					}
				}
			}
		}
	}
}

// TestToolBlockSurvivesANarrowPane pins the two widths a block still has to
// paint: four and five cells, where the edge and its pads leave one cell or two
// for the text. Neither may panic or paint a negative width.
func TestToolBlockSurvivesANarrowPane(t *testing.T) {
	for _, width := range []int{4, 5} {
		rows := blockRowsAt(width, "bash", `{"command":"ls -la"}`, "a\nb")
		if len(rows) == 0 {
			t.Fatalf("%d: no rows", width)
		}
		for y, row := range rows {
			for _, seg := range row {
				if n := segment.SegCells([]segment.Seg{seg}); n < 0 {
					t.Errorf("%d row %d: segment %q is %d cells", width, y, seg.Text, n)
				}
			}
			if got := segment.SegCells(row); got != width {
				t.Errorf("%d row %d: %d cells, want %d", width, y, got, width)
			}
			if got := plainRow(row); !strings.HasPrefix(got, blockGutterGlyph()) {
				t.Errorf("%d row %d does not open with the edge: %q", width, y, got)
			}
		}
	}
	// Below four cells the block paints nothing at all, as it always has.
	if rows := blockRowsAt(3, "bash", `{"command":"ls"}`, "ok"); len(rows) != 0 {
		t.Errorf("a three-cell pane painted %d rows, want none", len(rows))
	}
}

// blockTitleMeta is a title row's outcome text: the dim run flush right.
func blockTitleMeta(t *testing.T, row []segment.Seg) string {
	t.Helper()
	if len(row) < 3 {
		t.Fatalf("the title has no outcome run: %q", plainRow(row))
	}
	if row[2].FG != th.Palette.RailDim {
		t.Errorf("the outcome paints %+v, want the dim ink", row[2].FG)
	}
	return strings.TrimRight(row[2].Text, " ")
}

// blockRowsDated paints one settled call whose stamps the panel can read: the
// call went out at start and the result landed span later.
func blockRowsDated(width int, name, args, result string, start time.Time, span time.Duration) [][]segment.Seg {
	return newModel("main").blockRows(width, blockCall{
		name: name, args: args, result: result, found: true,
		start: start, end: start.Add(span),
	})
}

// TestToolTitleNamesTheOutcome pins the meta: a settled call's title ends with
// its duration and size and names no running state, a failed bash block reads
// its exit status, and the failure paints the error ink on the gutter and the
// name.
func TestToolTitleNamesTheOutcome(t *testing.T) {
	start := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	rows := blockRowsDated(40, "read", `{"path":"a.go"}`, "package sinview\n", start, 400*time.Millisecond)
	title := plainRow(rows[0])
	if !strings.Contains(title, "read") {
		t.Fatalf("the title does not name the tool: %q", title)
	}
	meta := blockTitleMeta(t, rows[0])
	if meta != "✓ 0.4s 16 B" {
		t.Errorf("the settled meta reads %q, want a tick, the duration and the size", meta)
	}
	if strings.Contains(title, "running") {
		t.Errorf("the settled title names a running state: %q", title)
	}

	// A failure reads the exit registry.bash appends, not a tick, and the
	// error ink reaches the gutter and the name.
	rows = blockRowsAt(40, "bash", `{"command":"false"}`, "sh: false: not found\nexit: 1\n")
	if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, "exit 1 ") {
		t.Errorf("the failed meta reads %q, want the exit status", meta)
	}
	if rows[0][0].FG != th.States["error"].Colour || rows[0][1].FG != th.States["error"].Colour {
		t.Errorf("the failed title paints %v and %v, want the error ink on the gutter and the name",
			rows[0][0].FG, rows[0][1].FG)
	}

	// A zero exit is done: the tick stands and the ink is done's.
	rows = blockRowsAt(40, "bash", `{"command":"true"}`, "exit: 0\n")
	if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, "✓ ") {
		t.Errorf("the settled meta reads %q, want the tick", meta)
	}
	if rows[0][0].FG != th.States["done"].Colour {
		t.Errorf("the settled gutter paints %v, want the done ink", rows[0][0].FG)
	}
}

// TestToolTitleRunningKeepsTheWorkingInk pins the block still out: the meta is
// the running line alone, on the working colour, and no duration or size rides
// beside it.
func TestToolTitleRunningKeepsTheWorkingInk(t *testing.T) {
	m := newModel("main")
	m.now = time.Date(2025, 1, 2, 3, 4, 47, 0, time.UTC)
	rows := m.blockRows(40, blockCall{
		name: "bash", args: `{"command":"sleep 90"}`,
		start: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	})
	meta := blockTitleMeta(t, rows[0])
	if meta != "running for 42s" {
		t.Errorf("the running meta reads %q, want the running line", meta)
	}
	if rows[0][0].FG != th.States["working"].Colour || rows[0][1].FG != th.States["working"].Colour {
		t.Errorf("the running title paints %v and %v, want the working ink", rows[0][0].FG, rows[0][1].FG)
	}
}

// TestToolTitleNeverCutsTheMetaBare pins the meta's clip: a meta the row cannot
// hold whole is elided from its tail or dropped whole, never cut bare, so a
// byte count or a duration is never read as a wrong one. The widths are the
// reviewer's: a 46 byte result on a long MCP name at 25 to 35 columns.
func TestToolTitleNeverCutsTheMetaBare(t *testing.T) {
	start := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, width := range []int{25, 27, 29, 31, 33, 35} {
		rows := blockRowsDated(width, "mcp__svc__lookup", `{"query":"x"}`, strings.Repeat("x", 46), start, 1500*time.Millisecond)
		title := rows[0]
		if got := segment.SegCells(title); got != width {
			t.Errorf("%d: the title is %d cells, want %d", width, got, width)
		}
		if len(title) < 3 {
			t.Errorf("%d: the title has no meta run: %q", width, plainRow(title))
			continue
		}
		meta := strings.TrimRight(title[2].Text, " ")
		mark := th.Glyphs.ElideMark()
		whole := meta == "✓ 1.5s 46 B"
		if !whole && !strings.Contains(meta, mark) {
			t.Errorf("%d: the meta %q is cut bare, want it elided or whole", width, meta)
		}
		if whole && meta != "✓ 1.5s 46 B" {
			t.Errorf("%d: the meta %q is neither whole nor elided", width, meta)
		}
		// The half-width ceiling still bounds the meta, mark included.
		if cells.Cells(meta) > max(width/2, 1) {
			t.Errorf("%d: the meta %q runs past its %d-cell ceiling", width, meta, max(width/2, 1))
		}
	}
}

// TestToolTitleElidesTheMeta pins the narrow pane: the outcome gives way before
// the name does, so the name is the last thing to leave the row.
func TestToolTitleElidesTheMeta(t *testing.T) {
	start := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	// The body and the span make the meta wide: "exit 1 1.2s 92 B" wants 16
	// cells, more than half of either width, so it has to give ground.
	body := "out " + strings.Repeat("x", 88) + "\nexit: 1\n"
	for _, width := range []int{20, 30} {
		rows := blockRowsDated(width, "bash", `{"command":"ls"}`, body, start, 1200*time.Millisecond)
		title := plainRow(rows[0])
		if got := segment.SegCells(rows[0]); got != width {
			t.Errorf("%d: the title is %d cells, want %d", width, got, width)
		}
		if !strings.HasPrefix(title, blockGutterGlyph()+"bash") {
			t.Errorf("%d: the title does not name the tool: %q", width, title)
		}
		meta := blockTitleMeta(t, rows[0])
		if !strings.Contains(meta, th.Glyphs.ElideMark()) {
			t.Errorf("%d: the meta %q is not elided, the name should have given way first", width, meta)
		}
		// Half the content width is the ceiling the brief gives the meta, and
		// the tick's own mark is the smallest honest outcome.
		if want := max(width/2, 1); cells.Cells(meta) > want {
			t.Errorf("%d: the meta runs %q at %d cells, wider than its %d-cell ceiling", width, meta, cells.Cells(meta), want)
		}
	}

	// A pane too narrow for a name and any meta drops the meta whole: no run,
	// no cut, the edge and the name alone, on the one surface run that carries
	// the row to its width.
	rows := blockRowsAt(8, "bash", "", "ok")
	if got := segment.SegCells(rows[0]); got != 8 {
		t.Errorf("the narrow title is %d cells, want 8", got)
	}
	if len(rows[0]) != 2 {
		t.Errorf("the narrow title is %d segments, want the edge and the name alone", len(rows[0]))
	}
	if got := strings.TrimRight(plainRow(rows[0]), " "); got != blockGutterGlyph()+"bash" {
		t.Errorf("the narrow title reads %q, want the edge and the name alone", got)
	}
}

// TestToolTitleOutcomeReachesTheFrame pins the meta through the real path: the
// rows read from the log carry the result's stamp, so a settled block's title
// ends with the tick and the size, and a call still out reads the running line.
func TestToolTitleOutcomeReachesTheFrame(t *testing.T) {
	start := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	log := fakeLog(t, "main",
		sin.Record{Kind: "msg", TS: start.Format(time.RFC3339Nano),
			Msg: &sin.Message{Role: "assistant", ToolCalls: []sin.ToolCall{call("c1", "read", `{"path":"a.go"}`)}}},
		sin.Record{Kind: "msg", TS: start.Add(400 * time.Millisecond).Format(time.RFC3339Nano),
			Msg: &sin.Message{Role: "tool", ToolCallID: "c1", Content: "package sinview\n"}},
	)
	m := modelFor(t, log, 60, 20)
	m.now = start
	view := m.view()
	if !strings.Contains(view, "✓ 0.4s 16 B") {
		t.Fatalf("the settled block does not name its duration and size:\n%s", view)
	}
	if strings.Contains(view, "running") {
		t.Errorf("the settled block names a running state:\n%s", view)
	}

	// A call the log has not answered keeps the running line on the title.
	pending := fakeLog(t, "main",
		sin.Record{Kind: "msg", TS: start.Format(time.RFC3339Nano),
			Msg: &sin.Message{Role: "assistant", ToolCalls: []sin.ToolCall{call("c2", "bash", `{"command":"sleep 90"}`)}}},
	)
	m = modelFor(t, pending, 60, 20)
	m.now = time.Date(2025, 1, 2, 3, 4, 47, 0, time.UTC)
	if view := m.view(); !strings.Contains(view, "running for 42s") {
		t.Errorf("the waiting block does not name its age:\n%s", view)
	}
}

// TestToolSummaryRowsFollowTheExpandFlag pins the summary cap under ctrl+o: a
// script that runs past the cap is capped while collapsed and whole when the
// flag is set, and a one line command keeps its three rows either way. The bug
// this pins: the cap ignored the flag, so a fifteen line here-doc was cut off
// with no way to read it.
func TestToolSummaryRowsFollowTheExpandFlag(t *testing.T) {
	lines := []string{"python3 - <<'PY'"}
	for i := 1; i <= 13; i++ {
		lines = append(lines, fmt.Sprintf("    step(%d)", i))
	}
	lines = append(lines, "PY")
	script := strings.Join(lines, "\n")
	wire, err := json.Marshal(map[string]string{"command": script})
	if err != nil {
		t.Fatal(err)
	}

	// Collapsed: title, eight script rows, the more-rows row, the body, the
	// foot. Every script line is short of 85 cells, so each wraps to one row
	// at 90.
	collapsed := blockRowsAt(90, "bash", string(wire), "ok")
	if len(collapsed) != 2+toolScriptLines+2 {
		t.Fatalf("the collapsed block is %d rows, want title, eight script rows, the cap row, the body and the foot", len(collapsed))
	}
	last := strings.TrimRight(panelText(t, collapsed[len(collapsed)-3]), " ")
	if wantRow := fmt.Sprintf("… %d more rows", 15-toolScriptLines); last != wantRow {
		t.Errorf("the cap row is %q, want %q", last, wantRow)
	}

	// Expanded: all fifteen lines, and no cap row.
	expanded := blockRowsExpanded(90, "bash", string(wire), "ok")
	if len(expanded) != 2+15+1 {
		t.Fatalf("the expanded block is %d rows, want title, the fifteen script lines, the body and the foot", len(expanded))
	}
	for y, line := range lines {
		if got := strings.TrimRight(panelText(t, expanded[y+1]), " "); got != line {
			t.Errorf("expanded script row %d paints %q, want %q", y, got, line)
		}
	}
	if strings.Contains(plainRow(expanded[len(expanded)-2]), "more rows") {
		t.Errorf("the expanded block kept a cap row: %q", plainRow(expanded[len(expanded)-2]))
	}
	// The reviewer's counter-example: the two blocks must differ.
	if len(expanded) == len(collapsed) && plainRow(expanded[0]) == plainRow(collapsed[0]) &&
		plainRow(expanded[len(expanded)-2]) == plainRow(collapsed[len(collapsed)-2]) {
		t.Error("the expanded block is identical to the collapsed one")
	}

	// A one line command keeps its three rows with and without the flag, and
	// the cap row names the rest either way.
	cmd := "echo " + strings.Repeat("dm/", 100)
	for _, expand := range []bool{false, true} {
		var rows [][]segment.Seg
		if expand {
			rows = blockRowsExpanded(90, "bash", `{"command":"`+cmd+`"}`, "ok")
		} else {
			rows = blockRowsAt(90, "bash", `{"command":"`+cmd+`"}`, "ok")
		}
		if expand {
			continue // the flag lifts this cap too; its own test pins the shape
		}
		// title, three summary rows, the cap row, the body, the foot.
		if len(rows) != 2+toolSummaryLines+2 {
			t.Fatalf("the one line block is %d rows, want title, three summary rows, the cap row, the body and the foot", len(rows))
		}
		if last := strings.TrimRight(panelText(t, rows[len(rows)-3]), " "); !strings.HasPrefix(last, "… ") {
			t.Errorf("the one line cap row is %q, want the more-rows line", last)
		}
	}
	// With the flag, the one line command is whole: every wrapped row of the
	// fold, and no cap row. The fold breaks at the space, so "echo" leads.
	expanded = blockRowsExpanded(90, "bash", `{"command":"`+cmd+`"}`, "ok")
	wantRows := len(summaryBody(collapse(cmd), 90-blockOverhead, 1<<20)) + 1 // the foot
	if len(expanded) != 2+wantRows {
		t.Fatalf("the expanded one line block is %d rows, want title, the summary's %d wrapped rows and the body", len(expanded), wantRows)
	}
	if first := strings.TrimRight(panelText(t, expanded[1]), " "); first != "echo" {
		t.Errorf("the expanded summary leads %q, want echo", first)
	}
	if last := strings.TrimRight(panelText(t, expanded[len(expanded)-3]), " "); !strings.HasPrefix(last, "dm/") && last != collapse(cmd) {
		t.Errorf("the expanded summary ends %q, want the command's tail", last)
	}
}

// TestToolBodyLiftsWithTheFlag pins the body cap's own expansion, so the summary
// cannot ride a flag the body lost.
func TestToolBodyLiftsWithTheFlag(t *testing.T) {
	// The result carries a status, because bash always produces one: the body
	// paints the output alone, and the status lives on the title.
	var many strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&many, "line %d\n", i)
	}
	result := many.String() + "exit: 0\n"
	collapsed := blockRowsAt(90, "bash", `{"command":"seq 30"}`, result)
	// Title, summary, the body's twelve lines, the cap row, the foot.
	if len(collapsed) != 1+1+toolBodyLines+2 {
		t.Fatalf("the collapsed block is %d rows, want title, one summary row, the body's %d, the cap row and the foot", len(collapsed), toolBodyLines)
	}
	if last := strings.TrimRight(panelText(t, collapsed[len(collapsed)-2]), " "); !strings.HasPrefix(last, "… ") {
		t.Errorf("the body cap row is %q, want the more-lines line", last)
	}

	expanded := blockRowsExpanded(90, "bash", `{"command":"seq 30"}`, result)
	// Title, summary, the thirty body lines, the foot. The status line is the
	// harness's, so it costs no row here either.
	if len(expanded) != 2+30+1 {
		t.Fatalf("the expanded block is %d rows, want title, one summary row, the thirty body lines and the foot", len(expanded))
	}
	if last := strings.TrimRight(panelText(t, expanded[len(expanded)-2]), " "); last != "line 29" {
		t.Errorf("the expanded body ends %q, want line 29", last)
	}
}

// TestBodyPaintsTheOutputNotTheStatus pins the strip: the exit status line is
// the harness's, not the command's output, so the body is measured without it
// and the title's meta is the only place the status appears.
func TestBodyPaintsTheOutputNotTheStatus(t *testing.T) {
	twelve := strings.Repeat("line\n", 12)
	rows := blockRowsAt(90, "bash", `{"command":"x"}`, twelve+"exit: 0\n")
	// Title, summary, the twelve body lines, the foot: no cap row.
	if len(rows) != 1+1+toolBodyLines+1 {
		t.Fatalf("the block is %d rows, want title, one summary row, the body's %d and the foot", len(rows), toolBodyLines)
	}
	if last := strings.TrimRight(panelText(t, rows[len(rows)-2]), " "); last != "line" {
		t.Errorf("the body ends %q, want the twelfth output line", last)
	}

	// Thirteen output lines: the cap row counts the output alone.
	thirteen := strings.Repeat("line\n", 13)
	rows = blockRowsAt(90, "bash", `{"command":"x"}`, thirteen+"exit: 0\n")
	if last := strings.TrimRight(panelText(t, rows[len(rows)-2]), " "); last != "… 1 more lines" {
		t.Errorf("the cap row reads %q, want the output's one hidden line", last)
	}

	// Forty: the cap row still counts the output alone.
	forty := strings.Repeat("line\n", 40)
	rows = blockRowsAt(90, "bash", `{"command":"x"}`, forty+"exit: 0\n")
	if last := strings.TrimRight(panelText(t, rows[len(rows)-2]), " "); last != "… 28 more lines" {
		t.Errorf("the cap row reads %q, want the output's %d hidden lines", last, 40-toolBodyLines)
	}

	// A failed command keeps its error line in the body: the exec-failure
	// branch appends the error line before the status, and the error line is
	// what the operator is left to read.
	rows = blockRowsAt(90, "bash", `{"command":"x"}`, "some output\nerror: exec failed\nexit: 1")
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); !strings.Contains(got, "error: exec failed") {
		t.Errorf("the body ends %q, want the error line and no status line", got)
	}

	// A result whose own last line begins with those bytes but is not an
	// integer status keeps the line as output, for bash and for a tool that
	// appends no status of its own.
	rows = blockRowsAt(90, "bash", `{"command":"x"}`, "down\nexit: not a number\n")
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); !strings.Contains(got, "exit: not a number") {
		t.Errorf("the body ends %q, want the command's own last line", got)
	}
	rows = blockRowsAt(90, "dm", `{"action":"pane-read"}`, "piped text\nexit: not a number\n")
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); !strings.Contains(got, "exit: not a number") {
		t.Errorf("the body ends %q, want the tool's own last line", got)
	}
}

// TestStatusReadsOnlyWhereTheHarnessWroteIt pins the read side of the scope: a
// tool that appends no status is never failed by its content, so a
// status-shaped last line in it paints done with a tick and the line stays in
// the body. One predicate, statusOf, answers both this and the strip.
func TestStatusReadsOnlyWhereTheHarnessWroteIt(t *testing.T) {
	done := th.States["done"].Colour
	tick := "✓"

	// The reviewer's counter-example: a dm pane read whose pane text ends
	// with the line. Done ink, a tick, the line in the body.
	rows := blockRowsAt(60, "dm", `{"action":"pane-read"}`, "pane one\nexit: 2\n")
	if rows[0][0].FG != done {
		t.Errorf("the dm block paints %v, want the done ink", rows[0][0].FG)
	}
	if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, tick) {
		t.Errorf("the dm meta reads %q, want the tick", meta)
	}
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); !strings.Contains(got, "exit: 2") {
		t.Errorf("the dm body ends %q, want the pane's own line", got)
	}

	// A box_watch whose message ends with the line: the gutter's ink and the
	// body, the pair round four left out.
	rows = blockRowsAt(60, "box_watch", `{"prefix":"lane/"}`, "wake\nexit: 2\n")
	if rows[0][0].FG != done {
		t.Errorf("the box_watch gutter paints %v, want the done ink", rows[0][0].FG)
	}
	if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, tick) {
		t.Errorf("the box_watch meta reads %q, want the tick", meta)
	}
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); !strings.Contains(got, "exit: 2") {
		t.Errorf("the box_watch body ends %q, want the message's last line", got)
	}

	// An ask whose answer ends with the line.
	rows = blockRowsAt(60, "ask", `{"question":"which?"}`, "the second\nexit: 3\n")
	if rows[0][0].FG != done {
		t.Errorf("the ask block paints %v, want the done ink", rows[0][0].FG)
	}
	if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, tick) {
		t.Errorf("the ask meta reads %q, want the tick", meta)
	}

	// A name the table has not met.
	rows = blockRowsAt(60, "unknown_tool_v9", `{"query":"x"}`, "out\nexit: 4\n")
	if rows[0][0].FG != done {
		t.Errorf("the unknown tool paints %v, want the done ink", rows[0][0].FG)
	}
	if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, tick) {
		t.Errorf("the unknown tool's meta reads %q, want the tick", meta)
	}

	// The tools that do write a status keep reading it: bash, run and code
	// with a non-zero status paint the error ink and the exit meta.
	err := th.States["error"].Colour
	for _, c := range []struct{ name, args, result, want string }{
		{"bash", `{"command":"x"}`, "down\nexit: 4\n", "exit 4"},
		{"run", `{"script":"print('x')"}`, "partial\nexit: 5\n", "exit 5"},
		{"code", `{"script":"1"}`, "partial\nexit: 6\n", "exit 6"},
	} {
		rows := blockRowsAt(60, c.name, c.args, c.result)
		if rows[0][0].FG != err {
			t.Errorf("%s paints %v, want the error ink", c.name, rows[0][0].FG)
		}
		if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, c.want) {
			t.Errorf("%s's meta reads %q, want %q", c.name, meta, c.want)
		}
	}

	// A bash result whose only content is one line beginning "error: " still
	// paints the error ink: bash is in the map, the line has no exit status,
	// and the refusal rule reads it.
	rows = blockRowsAt(60, "bash", `{"command":""}`, "error: command is empty")
	if rows[0][0].FG != err {
		t.Errorf("the refused bash paints %v, want the error ink", rows[0][0].FG)
	}
	if meta := blockTitleMeta(t, rows[0]); !strings.HasPrefix(meta, "error") {
		t.Errorf("the refused bash's meta reads %q, want the error outcome", meta)
	}
}

// TestBodyStripFollowsTheTool pins the strip's scope: only the tools that
// append a status line are stripped, so a status-shaped line in any other
// tool's content is the content itself and the operator reads it.
func TestBodyStripFollowsTheTool(t *testing.T) {
	// A dm pane read whose pane text ends with the line: three lines in, three
	// lines painted. The summary row paints the args, so the body is the rows
	// after it.
	rows := blockRowsAt(60, "dm", `{"action":"pane-read"}`, "one\nexit: 1\nmore\n")
	var painted []string
	for _, row := range rows[2 : len(rows)-1] {
		painted = append(painted, strings.TrimRight(panelText(t, row), " "))
	}
	if strings.Join(painted, "|") != "one|exit: 1|more" {
		t.Fatalf("the dm body paints %q, want every line of the pane's text", strings.Join(painted, "|"))
	}

	// A box_watch whose message ends with the line keeps it.
	rows = blockRowsAt(60, "box_watch", `{"prefix":"lane/"}`, "wake\nexit: 2\n")
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); !strings.Contains(got, "exit: 2") {
		t.Errorf("the box_watch body ends %q, want the message's last line", got)
	}

	// A read call whose content ends with a line beginning those bytes keeps
	// it: read appends no status.
	rows = blockRowsAt(60, "read", `{"path":"a.go"}`, "package sinview\nexit: 3\n")
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); !strings.Contains(got, "exit: 3") {
		t.Errorf("the read body ends %q, want the content's last line", got)
	}

	// bash is still stripped, and its meta still names the status.
	rows = blockRowsAt(60, "bash", `{"command":"x"}`, "down\nexit: 4\n")
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); strings.Contains(got, "exit: 4") {
		t.Errorf("the bash body ends %q, want the status line gone", got)
	}
	if meta := blockTitleMeta(t, rows[0]); !strings.Contains(meta, "exit 4") {
		t.Errorf("the bash meta reads %q, want the status", meta)
	}

	// A run call's trailing status is stripped while its error line stays.
	rows = blockRowsAt(60, "run", `{"script":"print('x')"}`, "partial\nerror: the script died\nexit: 5")
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); !strings.Contains(got, "error: the script died") {
		t.Errorf("the run body ends %q, want the error line and no status line", got)
	}
	// A code call strips the same way.
	rows = blockRowsAt(60, "code", `{"script":"1"}`, "partial\nexit: 6\n")
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); strings.Contains(got, "exit: 6") {
		t.Errorf("the code body ends %q, want the status line gone", got)
	}

	// A name the table has not met is never stripped.
	rows = blockRowsAt(60, "unknown_tool_v9", `{"query":"x"}`, "a\nexit: 9\n")
	if got := strings.TrimRight(plainRow(rows[len(rows)-2]), " "); !strings.Contains(got, "exit: 9") {
		t.Errorf("the unknown tool's body ends %q, want its content whole", got)
	}
}

// TestToolBlockFootClosesThePanel pins the seam: two stacked calls each end on
// a tinted foot row, with exactly one ground row between a block's foot and the
// next block's title, so the pair reads as two panels and not as one panel with
// a hole. A running block's foot carries the working ink, and a skill line
// paints no foot.
func TestToolBlockFootClosesThePanel(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("go"),
		assistantRecord("", call("c1", "bash", `{"command":"git status --short"}`)),
		toolResult("c1", "bash", " M paint.go\n"),
		assistantRecord("", call("c2", "bash", `{"command":"git diff --stat"}`)),
		toolResult("c2", "bash", " paint.go | 2 +\n"),
	)
	m := modelFor(t, log, 40, 30)
	l := m.layoutOf()
	grid := testutilGrid(t, m)
	tint := blockBG()
	done := th.States["done"].Colour

	panels := 0
	footRows := 0
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		tinted := 0
		for x := l.margin; x < l.margin+l.width; x++ {
			if sameRGB(grid.Cell(x, y).Style.Bg, tint) {
				tinted++
			}
		}
		if tinted == 0 {
			continue
		}
		panels++
		// Every tinted row is edge to edge: the tint reaches the last cell.
		if tinted != l.width {
			t.Errorf("row %d: %d of %d cells are on the tint, want edge to edge", y, tinted, l.width)
		}
		// A foot row is a tinted row whose only text is the gutter.
		var text strings.Builder
		for x := l.margin; x < l.margin+l.width; x++ {
			text.WriteString(grid.Cell(x, y).Content)
		}
		if strings.TrimSpace(strings.TrimPrefix(text.String(), blockGutterGlyph())) == "" {
			footRows++
			if got := grid.Cell(l.margin, y).Style.Fg; !sameRGB(got, done) {
				t.Errorf("the foot row %d paints %v, want the done ink", y, got)
			}
		}
	}
	if footRows != 2 {
		t.Fatalf("%d tinted rows carry a foot, want one per block", footRows)
	}
	if panels < 2*2 {
		t.Fatalf("%d tinted rows, want two panels of title and rows plus feet", panels)
	}

	// Exactly one ground row sits between the first foot and the second title.
	groundRows := 0
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		if sameRGB(grid.Cell(l.margin, y).Style.Bg, tint) {
			groundRows = 0
			continue
		}
		groundRows++
	}
	if groundRows != 1 {
		t.Errorf("the longest ground run after a foot is %d rows, want the one gap row", groundRows)
	}

	// A block still holds its width at the pane's sizes, foot included.
	for _, width := range []int{20, 40, 80} {
		rows := blockRowsAt(width, "bash", `{"command":"ls"}`, "ok")
		foot := rows[len(rows)-1]
		if got := segment.SegCells(foot); got != width {
			t.Errorf("%d: the foot is %d cells, want %d", width, got, width)
		}
		if len(foot) != 2 || foot[0].Text != blockGutterGlyph() {
			t.Errorf("%d: the foot is %d segments, want the gutter and the tint", width, len(foot))
		}
	}

	// A running block's foot carries the working ink.
	waiting := blockRowsWaiting(40, "bash", `{"command":"sleep 5"}`)
	if foot := waiting[len(waiting)-1]; foot[0].FG != th.States["working"].Colour {
		t.Errorf("a running foot paints %v, want the working ink", foot[0].FG)
	}

	// A skill line paints the same shape as any block: title and foot, the
	// body still off.
	skill := blockRowsAt(40, "skill", `{"name":"dungeon"}`, "instructions")
	if len(skill) != 2 {
		t.Fatalf("a skill read is %d rows, want the title and the foot", len(skill))
	}
}

// TestToolBlockSteadyWhenSettled pins the cache key: the age rides it only while
// a call is out, so a settled block's rows do not rebuild every second.
func TestToolBlockSteadyWhenSettled(t *testing.T) {
	start := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	log := fakeLog(t, "main",
		sin.Record{Kind: "msg", TS: start.Format(time.RFC3339Nano),
			Msg: &sin.Message{Role: "assistant", ToolCalls: []sin.ToolCall{call("c1", "read", `{"path":"a.go"}`)}}},
		sin.Record{Kind: "msg", TS: start.Add(400 * time.Millisecond).Format(time.RFC3339Nano),
			Msg: &sin.Message{Role: "tool", ToolCallID: "c1", Content: "package sinview\n"}},
	)
	m := modelFor(t, log, 60, 20)
	m.now = start
	m.transcript(60)
	before := m.cacheKey
	m.now = start.Add(5 * time.Second)
	m.transcript(60)
	if m.cacheKey != before {
		t.Errorf("a settled block moved the cache key: %+v, want %+v", m.cacheKey, before)
	}

	// A call still out moves the key once a second, so its age still repaints.
	open := fakeLog(t, "main",
		sin.Record{Kind: "msg", TS: start.Format(time.RFC3339Nano),
			Msg: &sin.Message{Role: "assistant", ToolCalls: []sin.ToolCall{call("c2", "bash", `{"command":"sleep 90"}`)}}},
	)
	m = modelFor(t, open, 60, 20)
	m.now = start
	m.transcript(60)
	before = m.cacheKey
	m.now = start.Add(3 * time.Second)
	m.transcript(60)
	if m.cacheKey == before {
		t.Error("a waiting block kept its cache key: its age would never move")
	}
}

// TestHeaderPaintsTheWorkspaceBaseThenTheModel pins the left half: the
// workspace's last path element, then the model's short name, in that order.
// The full path is not painted: the tail is what names a checkout, and the head
// spends cells the bill needs.
func TestHeaderPaintsTheWorkspaceBaseThenTheModel(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 120, 20)
	m.window = 1048576
	m.workspace = "/home/b/Code/Personal/dm"
	l := m.layoutOf()
	header := plainRow(m.headerRow(l))
	if !strings.Contains(header, "dm · model") {
		t.Fatalf("header = %q, want the base name then the model", header)
	}
	if strings.Contains(header, "/home/b/Code/Personal/dm") {
		t.Errorf("header = %q, want the base name and not the whole path", header)
	}
	if strings.Contains(header, "~/") {
		t.Errorf("header = %q, want no home-abbreviated path", header)
	}
	// A trailing separator still names the directory it ends on.
	m.workspace = "/home/b/Code/Personal/dm/"
	if got := plainRow(m.headerRow(l)); !strings.Contains(got, "dm · model") {
		t.Errorf("header = %q, want dm for a path written with a trailing slash", got)
	}
}

// TestHeaderPaintsTheBillFlushRightInTheMeterColour pins the right half: the
// footer's bill, set against the pane's right edge, in the colour the measured
// share earns. A bill that changes width must not move the left half.
func TestHeaderPaintsTheBillFlushRightInTheMeterColour(t *testing.T) {
	log := billedLog(t, 12000, 10, 0.42)
	m := modelFor(t, log, 120, 20)
	m.window = 1048576
	m.workspace = "/home/b/Code/Personal/dm"
	l := m.layoutOf()

	bill := m.meter()
	if bill == "" {
		t.Fatal("the fixture log measures no bill")
	}
	segs := m.headerRow(l)
	row := plainRow(segs)
	if got := strings.TrimRight(row, " "); !strings.HasSuffix(got, bill) {
		t.Fatalf("header = %q, want it to end with the bill %q", got, bill)
	}
	want := m.meterFG()
	painted := false
	for _, seg := range segs {
		if seg.Text != bill {
			continue
		}
		painted = true
		if seg.FG != want {
			t.Errorf("the bill's ink is %+v, want the meter's %+v", seg.FG, want)
		}
	}
	if !painted {
		t.Fatalf("header %q paints no bill segment", row)
	}

	// The warning bands survive on the header: a conversation at the alert
	// share turns the bill red.
	hot := modelFor(t, billedLog(t, 90000, 10, 0.42), 120, 20)
	hot.window = 100000
	hot.workspace = "/home/b/Code/Personal/dm"
	hot.meter()
	if got := hot.meterFG(); got != th.Palette.RailDiffDel {
		t.Fatalf("the meter at 90 percent is %+v, want the alert colour", got)
	}
	for _, seg := range hot.headerRow(hot.layoutOf()) {
		if seg.Text == hot.meter() && seg.FG != th.Palette.RailDiffDel {
			t.Errorf("the header bill at the alert share is %+v, want %+v", seg.FG, th.Palette.RailDiffDel)
		}
	}
}

// TestHeaderNamesNoSession pins what left the header: the session id. The frame
// is one conversation, so its name earns no cell, and the picker before a
// session exists names nothing either.
//
// The assertion looks for the session between the separators, which is where the
// header would paint it, not for a substring of the whole row. A substring
// search would fail for a checkout named sin-* or a model whose vendor is main,
// and neither has anything to do with a session.
func TestHeaderNamesNoSession(t *testing.T) {
	for _, tc := range []struct{ workspace, model string }{
		{"/home/b/Code/Personal/dm", "test/model"},
		{"/w/sin-chrome-w1", "test/model"},
		{"/home/b/Code/myp/main", "test/model"},
		{"/home/b/Code/Personal/dm", "acme/main"},
	} {
		m := modelFor(t, fakeLog(t, "fixture-session", userRecord("go")), 120, 20)
		m.workspace, m.modelID = tc.workspace, tc.model
		l := m.layoutOf()
		for _, state := range []struct {
			name string
			set  func()
		}{
			{"open session", func() {}},
			{"no session yet", func() { m.session = "" }},
			{"picker before the choice", func() { m.session = ""; m.resumeOpen = true }},
		} {
			state.set()
			// A session id is painted as its own run between two separators, so
			// that is the shape to look for. The legal name and model stay, so
			// the test cannot pass by the header painting nothing.
			var runs []string
			for _, seg := range m.headerRow(l) {
				runs = append(runs, seg.Text)
			}
			for i, text := range runs {
				if i == 0 || i == len(runs)-1 {
					continue
				}
				if text == " · "+m.session && m.session != "" {
					t.Errorf("%s (%s, %s): the header paints the session id: %v", state.name, tc.workspace, tc.model, runs)
				}
				if strings.Contains(text, "fixture-session") {
					t.Errorf("%s (%s, %s): the session id is on the header: %v", state.name, tc.workspace, tc.model, runs)
				}
				if strings.Contains(text, "· resume") {
					t.Errorf("%s (%s, %s): the header names the picker: %v", state.name, tc.workspace, tc.model, runs)
				}
			}
			row := plainRow(m.headerRow(l))
			if !strings.Contains(row, shortModel(tc.model)) {
				t.Errorf("%s (%s, %s): the header lost the model: %q", state.name, tc.workspace, tc.model, row)
			}
			if base := filepath.Base(tc.workspace); !strings.Contains(row, base[min(len(base)-1, 3):]) {
				t.Errorf("%s (%s, %s): the header lost the workspace: %q", state.name, tc.workspace, tc.model, row)
			}
		}
	}
}

// TestHeaderKeepsTheNameOnANarrowPane pins the floor under the left half: at 20
// and 12 columns the header still names where the view runs, and the bill gives
// way instead. A header that painted only the bill would say nothing about the
// directory, which is the one reason the name is on the row at all.
func TestHeaderKeepsTheNameOnANarrowPane(t *testing.T) {
	for _, cols := range []int{20, 12} {
		m := modelFor(t, billedLog(t, 12000, 10, 0.42), cols, 20)
		m.window = 1048576
		m.workspace = "/home/b/Code/Personal/dm"
		l := m.layoutOf()
		segs := m.headerRow(l)
		row := plainRow(segs)
		if got := segment.SegCells(segs); got != m.cols {
			t.Fatalf("%d cols: the header is %d cells, want the pane's %d", cols, got, m.cols)
		}
		// The name leads the row and reaches the end of it.
		if trimmed := strings.TrimSpace(row); !strings.HasPrefix(trimmed, "dm") && !strings.HasSuffix(trimmed, "dm") {
			t.Errorf("%d cols: the header = %q, want the workspace's name", cols, row)
		}
		// The bill yielded: what it paints is shorter than the bill it folded.
		if bill := m.meter(); bill != "" && strings.Contains(row, bill) {
			t.Errorf("%d cols: the header = %q, want the bill folded, not the whole %q", cols, row, bill)
		}
	}
}

// TestHeaderElidesTheNameFromTheHead pins the direction of the cut: the end of
// the name is what survives, so two checkouts that differ at the end still read
// apart on a pane too narrow for either name whole.
func TestHeaderElidesTheNameFromTheHead(t *testing.T) {
	rows := map[string]string{}
	for _, ws := range []string{"/w/sin-chrome-w1", "/w/sin-chrome-w2"} {
		m := modelFor(t, billedLog(t, 12000, 10, 0.42), 30, 20)
		m.window = 1048576
		m.workspace = ws
		rows[ws] = plainRow(m.headerRow(m.layoutOf()))
	}
	a, b := rows["/w/sin-chrome-w1"], rows["/w/sin-chrome-w2"]
	if a == b {
		t.Fatalf("two checkouts paint the same header at 30 columns: %q", a)
	}
	// Both keep the end of their name, which is where they differ.
	if !strings.Contains(a, "w1") || !strings.Contains(b, "w2") {
		t.Fatalf("the cut took the end of the name: %q and %q", a, b)
	}
	// And neither paints the head of the name, which is the part they share.
	if strings.HasPrefix(strings.TrimSpace(a), "sin-chrome") {
		t.Fatalf("the header kept the head of the name: %q", a)
	}
}

// TestFoldedBillCutsOnAFieldBoundary pins the fold's shape at every width. The
// bill is made of fields joined by " · ", and a folded bill is whole fields or
// nothing. The cut used to land mid-string, so a row read "dm · mod ·
// $0.42000" with the separator dangling, or "2000…" with a fragment of a cost
// and no unit beside it.
//
// The bill is folded twice on its way to the row: sin.TurnMeter folds it to the
// content width, then trimRight folds it again to what the name floor leaves. So
// the fields to compare against are read at the same width the row is painted
// at, never from a wider pane.
func TestFoldedBillCutsOnAFieldBoundary(t *testing.T) {
	m := modelFor(t, billedLog(t, 13440, 200, 0.0041), 100, 20)
	m.window = 1048576
	m.workspace = "/home/b/Code/Personal/dm"
	for cols := 8; cols <= 140; cols++ {
		m.cols = cols
		segs := m.headerRow(m.layoutOf())
		if got := segment.SegCells(segs); got != cols {
			t.Fatalf("%d cols: the header is %d cells, want %d", cols, got, cols)
		}
		// The row carries margins and ground too, so the bill is the last run
		// with text in it.
		bill := ""
		for i := len(segs) - 1; i >= 0; i-- {
			if text := strings.TrimSpace(segs[i].Text); text != "" {
				bill = text
				break
			}
		}
		fields := strings.Split(m.meter(), " · ")
		tail, marked := strings.CutPrefix(bill, "… ")
		if !marked {
			// No mark on the bill's run. Three shapes are legal: the whole bill,
			// no bill at all (the run is the name because the bill is absent), or
			// the bill folded away by sin.TurnMeter already. A fragment is none
			// of them.
			whole := m.meter()
			absent := !strings.Contains(bill, "$") && !strings.Contains(bill, "ctx")
			folded := strings.Contains(whole, bill) && strings.HasPrefix(whole, bill)
			if !absent && !folded && bill != whole {
				t.Fatalf("%d cols: a row with no mark ends %q, want the bill whole, folded, or absent", cols, bill)
			}
			continue
		}
		// What follows the mark must be a whole tail of the bill's fields.
		ok := false
		for i := range fields {
			if tail == strings.Join(fields[i:], " · ") {
				ok = true
				break
			}
		}
		if !ok {
			t.Fatalf("%d cols: the folded bill is %q, want whole fields of %q", cols, tail, fields)
		}
		// It never leads with a separator, and never doubles one against the
		// name's own space: the cut used to leave either.
		if strings.HasPrefix(tail, "·") || strings.HasPrefix(tail, " ") {
			t.Fatalf("%d cols: the folded bill leads with a separator: %q", cols, bill)
		}
		if strings.Contains(bill, "· ") && strings.Contains(bill, "  ") {
			t.Fatalf("%d cols: the folded bill has a doubtful gap: %q", cols, bill)
		}
	}
}

// TestFoldedBillNeverSplitsANumber pins the specific fragments the second review
// measured: "2000…" at 16 columns and "x · $0.42000…" at 24. A bill cut inside a
// cost paints a number with no unit beside it, which is worse than no bill.
func TestFoldedBillNeverSplitsANumber(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42000), 100, 20)
	m.window = 1048576
	m.workspace = "/home/b/Code/Personal/dm"
	full := m.meter()
	for cols := 8; cols <= 60; cols++ {
		m.cols = cols
		row := strings.TrimRight(plainRow(m.headerRow(m.layoutOf())), " ")
		// Every "$" the row paints must be followed by a whole cost: digits, a
		// point and digits, and nothing cut.
		for i := 0; i < len(row); i++ {
			if row[i] != '$' {
				continue
			}
			rest := row[i:]
			if strings.HasSuffix(rest, "…") {
				t.Fatalf("%d cols: a cost is cut mid-number: %q (bill %q)", cols, row, full)
			}
			if !strings.Contains(full, rest) {
				t.Fatalf("%d cols: the cost %q is not a whole field of %q", cols, rest, full)
			}
		}
		// A digits-only fragment ending in the mark is the same fault.
		if idx := strings.Index(row, "… "); idx > 0 {
			before := row[:idx]
			if n := len(before); n > 0 && before[n-1] >= '0' && before[n-1] <= '9' {
				t.Fatalf("%d cols: the bill ends on a bare number: %q", cols, row)
			}
		}
	}
}

// TestHeaderLeavesNoGapForAnEmptyWorkspace pins the empty case: the model alone
// on the left, with no separator standing where the workspace name would go.
func TestHeaderLeavesNoGapForAnEmptyWorkspace(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 120, 20)
	m.window = 1048576
	m.workspace = ""
	l := m.layoutOf()
	row := plainRow(m.headerRow(l))
	if got := strings.TrimRight(row, " "); !strings.HasSuffix(got, m.meter()) {
		t.Fatalf("header = %q, want the bill flush right", got)
	}
	// The left half is the model and nothing else: no separator before it, and
	// no separator between it and the ground that follows.
	content := strings.TrimSpace(strings.TrimSuffix(strings.TrimRight(row, " "), m.meter()))
	if content != "model" {
		t.Fatalf("the left half is %q, want the model alone", content)
	}
	if strings.HasPrefix(row, " ·") {
		t.Errorf("header = %q, want no separator before an empty workspace's model", row)
	}
	if m.modelID != "" && strings.Contains(content, "·") {
		t.Errorf("the left half is %q, want no separator at all", content)
	}
	// And the row still fills the pane, so the ground between the halves is one
	// run rather than a hole.
	if got := segment.SegCells(m.headerRow(l)); got != m.cols {
		t.Errorf("header is %d cells, want the pane's %d", got, m.cols)
	}
}

// TestPromptRowHoldsTheCursor pins the caret: the prompt row carries a
// reverse-video cell at the caret column, and the typed text sits before it.
func TestPromptRowHoldsTheCursor(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	cell := grid.Cell(l.margin+1, l.prompt)
	if cell.Style.Attrs&vt.Reverse == 0 {
		t.Fatalf("the empty prompt's caret cell is not reverse video: %+v", cell)
	}
	if !sameRGB(cell.Style.Bg, th.Palette.RailBG) {
		t.Errorf("the caret cell's ground is %+v, want the rail ground", cell.Style.Bg)
	}

	typeLine(m, "a")
	grid = testutilGrid(t, m)
	if got := grid.Cell(l.margin+1, l.prompt).Content; got != "a" {
		t.Errorf("the typed rune is %q, want a", got)
	}
	caret := grid.Cell(l.margin+1+m.caret, l.prompt)
	if caret.Style.Attrs&vt.Reverse == 0 {
		t.Fatalf("the caret did not move past the typed rune: %+v", caret)
	}
}

// TestPromptRowKeepsTheCaretOnWideRunes pins the caret in cells: a wide rune
// takes two columns, so the caret lands after both and never splits one.
func TestPromptRowKeepsTheCaretOnWideRunes(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12
	for _, name := range []string{"日", "本"} {
		m.key(tui.Key{Name: name})
	}
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	for i, want := range []string{"日", "本"} {
		if got := grid.Cell(l.margin+1+i*2, l.prompt).Content; got != want {
			t.Fatalf("prompt cell %d carries %q, want %q", l.margin+1+i*2, got, want)
		}
	}
	// Two wide runes are four cells, so the caret sits on the fifth.
	caret := grid.Cell(l.margin+1+4, l.prompt)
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
	m.key(tui.Key{Name: "left"})
	grid = testutilGrid(t, m)
	onRune := grid.Cell(l.margin+1+2, l.prompt)
	if onRune.Style.Attrs&vt.Reverse == 0 {
		t.Fatalf("the caret on a wide rune is not reverse video: %+v", onRune)
	}
	if onRune.Content != "本" {
		t.Errorf("the caret cell paints %q, want the wide rune", onRune.Content)
	}
	if next := grid.Cell(l.margin+1+3, l.prompt); next.Content != "本" {
		t.Errorf("the wide rune lost its second cell: %q", next.Content)
	}
}

// promptCaretCell reads the caret out of the painted block: the row and column
// of the reverse-video cell, or -1, -1 when the block paints none.
func promptCaretCell(t *testing.T, m *model) (row, col int) {
	t.Helper()
	l := m.layoutOf()
	grid := testutilGrid(t, m)
	for y := l.prompt; y < l.prompt+l.promptRows; y++ {
		for x := 0; x < m.cols; x++ {
			if grid.Cell(x, y).Style.Attrs&vt.Reverse != 0 {
				return y, x
			}
		}
	}
	return -1, -1
}

// caretInBlock asserts the caret is painted inside the prompt block and inside
// the row's text area, and returns where.
func caretInBlock(t *testing.T, m *model) (row, col int) {
	t.Helper()
	l := m.layoutOf()
	row, col = promptCaretCell(t, m)
	if row < 0 {
		t.Fatalf("%dx%d: the prompt block paints no caret", m.cols, m.rows)
	}
	if row < l.prompt || row >= l.prompt+l.promptRows {
		t.Fatalf("%dx%d: caret row %d is outside the block %d..%d", m.cols, m.rows, row, l.prompt, l.prompt+l.promptRows-1)
	}
	if col < l.margin+1 || col > l.margin+l.width-1 {
		t.Fatalf("%dx%d: caret column %d is outside the content %d..%d", m.cols, m.rows, col, l.margin+1, l.margin+l.width-1)
	}
	return row, col
}

// blockText is the prompt block's rows as plain text: the text area only, with
// the indent and the padding trimmed off the tail.
func blockText(t *testing.T, m *model) []string {
	t.Helper()
	l := m.layoutOf()
	grid := testutilGrid(t, m)
	out := make([]string, 0, l.promptRows)
	for y := l.prompt; y < l.prompt+l.promptRows; y++ {
		var b strings.Builder
		for x := l.margin + 1; x < l.margin+l.width; x++ {
			b.WriteString(grid.Cell(x, y).Content)
		}
		out = append(out, strings.TrimRight(b.String(), " "))
	}
	return out
}

// frameIsWholeRows pins the two facts every size must hold: the frame is rows
// tall, and every row is exactly cols cells.
func frameIsWholeRows(t *testing.T, m *model) {
	t.Helper()
	rows := m.frame()
	if len(rows) != m.rows {
		t.Fatalf("%dx%d: %d rows, want %d", m.cols, m.rows, len(rows), m.rows)
	}
	for y, r := range rows {
		if got := segment.SegCells(r.segs); got != m.cols {
			t.Fatalf("%dx%d: row %d is %d cells, want %d", m.cols, m.rows, y, got, m.cols)
		}
	}
}

// TestPromptGrowsWithTheLine pins the block's growth: the line keeps every rune,
// the block takes another row when the line reaches the room and the caret needs
// a cell of its own, and three times the room is the rows the arithmetic says.
func TestPromptGrowsWithTheLine(t *testing.T) {
	for _, cols := range []int{40, 80} {
		m := newModel("main")
		m.cols, m.rows = cols, 12
		room := promptRoom(m.layoutOf().width)
		if got := m.layoutOf().promptRows; got != 1 {
			t.Fatalf("%d cols: an empty line takes %d rows, want one", cols, got)
		}
		typeLine(m, strings.Repeat("x", room-1))
		if got := m.layoutOf().promptRows; got != 1 {
			t.Fatalf("%d cols: a line of %d cells takes %d rows, want one", cols, room-1, got)
		}
		typeLine(m, "x")
		if got := m.layoutOf().promptRows; got != 2 {
			t.Fatalf("%d cols: typing past the room takes %d rows, want two", cols, got)
		}
		frameIsWholeRows(t, m)
		if c, r := testutilGrid(t, m).Size(); c != cols || r != 12 {
			t.Fatalf("%d cols: the terminal holds %dx%d, want %dx12", cols, c, r, cols)
		}

		// Three times the room is three rows of text. The caret at the end of
		// the last full row takes the row it sits on, and at the head it does
		// not, so the arithmetic is the wrap's alone.
		line := strings.Repeat("x", 3*room)
		m.setInput(line, len([]rune(line)))
		if got := m.layoutOf().promptRows; got != 4 {
			t.Fatalf("%d cols: %d cells with the caret at the end take %d rows, want four", cols, cells.Cells(line), got)
		}
		if row, _ := caretInBlock(t, m); row != m.layoutOf().prompt+3 {
			t.Fatalf("%d cols: the caret is on block row %d, want the last", cols, row-m.layoutOf().prompt)
		}
		m.key(tui.Key{Name: "ctrl+a"})
		if got := m.layoutOf().promptRows; got != 3 {
			t.Fatalf("%d cols: %d cells with the caret at the head take %d rows, want three", cols, cells.Cells(line), got)
		}
		if got := string(m.prompt); got != line {
			t.Fatalf("%d cols: the line holds %d runes, want all %d", cols, len([]rune(got)), len([]rune(line)))
		}
		frameIsWholeRows(t, m)
	}
}

// TestPromptKeepsALinePastTheRow is the growing form of the old claim: a line
// longer than the row is kept whole, the block grows over it, and the caret
// stays inside the block at every position.
func TestPromptKeepsALinePastTheRow(t *testing.T) {
	for _, cols := range []int{8, 40, 80} {
		m := newModel("main")
		m.cols, m.rows = cols, 12
		l := m.layoutOf()
		room := promptRoom(l.width)
		// Two wide runes close the line, so the cell count is wider than the
		// rune count and a block that counted runes would misplace the caret.
		line := strings.Repeat("x", room+16) + "日本"
		typeLine(m, line)

		if got := string(m.prompt); got != line {
			t.Fatalf("%d cols: the line holds %d runes, want all %d", cols, len([]rune(got)), len([]rune(line)))
		}
		if got, want := cells.Cells(line), room+20; got != want {
			t.Fatalf("%d cols: the line covers %d cells, want %d", cols, got, want)
		}
		if m.caret != len(m.prompt) {
			t.Fatalf("%d cols: the caret is at %d, want the end %d", cols, m.caret, len(m.prompt))
		}
		checkBlock := func() {
			t.Helper()
			frameIsWholeRows(t, m)
			caretInBlock(t, m)
			if got := len(m.frame()); got != m.rows {
				t.Fatalf("%d cols: %d physical rows, want %d", cols, got, m.rows)
			}
			if c, r := testutilGrid(t, m).Size(); c != cols || r != m.rows {
				t.Fatalf("%d cols: the terminal holds %dx%d, want %dx%d", cols, c, r, cols, m.rows)
			}
		}
		checkBlock()

		// Walk the caret to the head and back to the tail: it stays in the
		// block at every position, so a long line never hides the caret. The
		// walk is counted in runes, which is what the caret indexes.
		runes := len([]rune(line))
		for i := 0; i < runes; i++ {
			m.key(tui.Key{Name: "left"})
			checkBlock()
		}
		if m.caret != 0 {
			t.Fatalf("%d cols: walking left left the caret at %d", cols, m.caret)
		}
		for i := 0; i < runes; i++ {
			m.key(tui.Key{Name: "right"})
			checkBlock()
		}
		if m.caret != runes {
			t.Fatalf("%d cols: walking right left the caret at %d", cols, m.caret)
		}

		// ctrl+a puts the caret at the head and a typed rune inserts there, so
		// the block paints the start of the line again.
		m.key(tui.Key{Name: "ctrl+a"})
		m.key(tui.Key{Name: "z"})
		if m.caret != 1 || string(m.prompt) != "z"+line {
			t.Fatalf("%d cols: the head insert made %q caret %d", cols, string(m.prompt), m.caret)
		}
		checkBlock()
		l = m.layoutOf()
		grid := testutilGrid(t, m)
		if got := grid.Cell(l.margin+1, l.prompt).Content; got != "z" {
			t.Fatalf("%d cols: the block does not start at the line: cell holds %q", cols, got)
		}
		if grid.Cell(l.margin+2, l.prompt).Style.Attrs&vt.Reverse == 0 {
			t.Fatalf("%d cols: the caret is not after the inserted rune", cols)
		}
	}
}

// TestPromptBlockShrinksOnBackspace pins the other direction: deleting runes
// drops the rows the line no longer needs, and never grows the block.
func TestPromptBlockShrinksOnBackspace(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12
	room := promptRoom(m.layoutOf().width)
	line := strings.Repeat("x", 3*room+5)
	m.setInput(line, len([]rune(line)))
	if got := m.layoutOf().promptRows; got != 4 {
		t.Fatalf("a line past three rooms takes %d rows, want four", got)
	}
	last := 4
	for i := 0; i < len(line); i++ {
		m.key(tui.Key{Name: "backspace"})
		got := m.layoutOf().promptRows
		if got > last {
			t.Fatalf("backspace %d grew the block from %d to %d rows", i+1, last, got)
		}
		last = got
		caretInBlock(t, m)
	}
	if last != 1 {
		t.Fatalf("the empty line keeps %d rows, want one", last)
	}
	if len(m.prompt) != 0 || m.caret != 0 {
		t.Fatalf("the deletes left %q caret %d", string(m.prompt), m.caret)
	}
}

// TestPromptBlockWindowsPastEightRows pins the cap: a line of ten rows keeps an
// eight-row block, the head scrolls off, and the caret's row is painted.
func TestPromptBlockWindowsPastEightRows(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 16
	room := promptRoom(m.layoutOf().width)
	line := "HEAD" + strings.Repeat("x", 9*room-4)
	m.setInput(line, len([]rune(line)))
	l := m.layoutOf()

	if l.promptRows != promptMaxRows {
		t.Fatalf("the block is %d rows, want the cap of %d", l.promptRows, promptMaxRows)
	}
	if got := l.prompt + l.promptRows - 1; got != m.rows-2 {
		t.Fatalf("the block ends at row %d, want %d", got, m.rows-2)
	}
	row, _ := caretInBlock(t, m)
	if row != l.prompt+l.promptRows-1 {
		t.Fatalf("the caret is on block row %d, want the last of %d", row-l.prompt, l.promptRows)
	}
	// The head has scrolled off: the line's opening word is not on the block,
	// and its first row starts mid-line rather than at the line's head. The
	// glyph no longer marks row 0, so the first cell of the row's text is the
	// marker: the line is exactly nine rows of x, so a scrolled block starts on
	// an x and the head word is off the top.
	lines := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")
	block := strings.Join(lines[l.prompt:l.prompt+l.promptRows], "\n")
	if strings.Contains(block, "HEAD") {
		t.Fatalf("the block still paints the head of the line:\n%s", block)
	}
	if got := testutilGrid(t, m).Cell(l.margin+1, l.prompt).Content; got != "x" {
		t.Fatalf("the block's first row starts with %q, so the head has not scrolled", got)
	}
	frameIsWholeRows(t, m)

	// A shorter line keeps its head: its first row starts with the line's own
	// first rune.
	m.setInput("short", len([]rune("short")))
	l = m.layoutOf()
	if l.promptRows != 1 {
		t.Fatalf("a short line takes %d rows, want one", l.promptRows)
	}
	if got := testutilGrid(t, m).Cell(l.margin+1, l.prompt).Content; got != "s" {
		t.Fatalf("a short line's only row starts with %q, want the head of the line", got)
	}
}

// TestPromptNewlineStartsARow pins the typed newline: shift+enter and ctrl+j
// each break the row and put the caret at column 0 of the row they start. The
// key sends nothing.
func TestPromptNewlineStartsARow(t *testing.T) {
	for _, key := range []string{"shift+enter", "ctrl+j"} {
		m := newModel("main")
		m.cols, m.rows = 40, 12
		fake := &fakeChat{}
		m.agent = fake
		typeLine(m, "ab")
		if cmds := m.key(tui.Key{Name: key}); cmds != nil {
			t.Fatalf("%s asked for %+v, want no send", key, cmds)
		}
		if got, want := string(m.prompt), "ab\n"; got != want {
			t.Fatalf("%s left %q, want %q", key, got, want)
		}
		if m.caret != len(m.prompt) {
			t.Fatalf("%s left the caret at %d, want the end %d", key, m.caret, len(m.prompt))
		}
		l := m.layoutOf()
		if l.promptRows != 2 {
			t.Fatalf("%s painted %d rows, want two", key, l.promptRows)
		}
		row, col := caretInBlock(t, m)
		if row != l.prompt+1 || col != l.margin+1 {
			t.Fatalf("%s put the caret at (%d,%d), want the second row at column %d", key, row, col, l.margin+1)
		}
		if fake.calls != 0 {
			t.Fatalf("%s sent the line", key)
		}
		frameIsWholeRows(t, m)
	}
}

// TestPromptNewlineSplitsTheRowMidLine pins the break point: a newline inside a
// line splits the row where it stands, not at the space or the word before it.
func TestPromptNewlineSplitsTheRowMidLine(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 14
	m.setInput("alpha beta", 8)
	m.key(tui.Key{Name: "shift+enter"})
	if got, want := string(m.prompt), "alpha be\nta"; got != want {
		t.Fatalf("the line is %q, want %q", got, want)
	}
	l := m.layoutOf()
	if l.promptRows != 2 {
		t.Fatalf("the block is %d rows, want two", l.promptRows)
	}
	rows := blockText(t, m)
	if len(rows) != 2 || rows[0] != "alpha be" || rows[1] != "ta" {
		t.Fatalf("the block paints %q, want the split at the caret", rows)
	}
	row, col := caretInBlock(t, m)
	if row != l.prompt+1 || col != l.margin+1 {
		t.Fatalf("the caret is at (%d,%d), want the tail's column 0", row, col)
	}
}

// TestPromptCapHoldsAcrossNewlines pins the cap with both breaks at once: three
// newlines and a long line keep the block at eight rows, and the caret's row is
// still painted.
func TestPromptCapHoldsAcrossNewlines(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 16
	room := promptRoom(m.layoutOf().width)
	line := "\n\n\n" + strings.Repeat("x", 10*room)
	m.setInput(line, len([]rune(line)))
	l := m.layoutOf()
	if l.promptRows != promptMaxRows {
		t.Fatalf("the block is %d rows, want the cap of %d", l.promptRows, promptMaxRows)
	}
	row, _ := caretInBlock(t, m)
	if row != l.prompt+l.promptRows-1 {
		t.Fatalf("the caret is on block row %d, want the last of %d", row-l.prompt, l.promptRows)
	}
	frameIsWholeRows(t, m)
}

// TestPromptBlockKeepsAWideRuneWhole pins the edge case: a wide rune that would
// straddle the row's end starts the next row, so both of its cells are painted
// in one row and the caret lands after them.
func TestPromptBlockKeepsAWideRuneWhole(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12
	room := promptRoom(m.layoutOf().width)
	// One cell left on the first row: the wide rune cannot take it.
	line := strings.Repeat("x", room-1) + "日"
	typeLine(m, line)
	l := m.layoutOf()
	if l.promptRows != 2 {
		t.Fatalf("the line takes %d rows, want the rune on a row of its own", l.promptRows)
	}
	grid := testutilGrid(t, m)
	for i, x := range []int{l.margin + 1, l.margin + 2} {
		if got := grid.Cell(x, l.prompt+1).Content; got != "日" {
			t.Fatalf("the rune's cell %d paints %q, want the whole rune", i, got)
		}
	}
	if got := grid.Cell(l.margin+1, l.prompt).Content; got != "x" {
		t.Fatalf("the first row carries %q, want the last x", got)
	}
	if last := grid.Cell(l.margin+l.width-1, l.prompt).Content; last == "日" {
		t.Fatalf("the rune straddles the first row's end")
	}
	row, col := caretInBlock(t, m)
	if row != l.prompt+1 || col != l.margin+3 {
		t.Fatalf("the caret is at (%d,%d), want (%d,%d)", row, col, l.prompt+1, l.margin+4)
	}
}

// TestPromptBlockRowShape pins the block's rows: two cells of indent open every
// row, so the text starts at one column on all of them, and each row is ground
// to the content width. A message carries no bar glyph: the field is a plain
// block and the caret is the only mark in it.
func TestPromptBlockRowShape(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12
	room := promptRoom(m.layoutOf().width)
	line := strings.Repeat("x", room+5)
	typeLine(m, line)
	l := m.layoutOf()
	if l.promptRows != 2 {
		t.Fatalf("the block is %d rows, want two", l.promptRows)
	}
	grid := testutilGrid(t, m)

	// The one cell of indent is ground on every row, including the first.
	for y := l.prompt; y < l.prompt+l.promptRows; y++ {
		if got := grid.Cell(l.margin, y).Content; got != " " {
			t.Errorf("row %d cell 0 is %q, want ground", y-l.prompt, got)
		}
		// The text runs from the same column on every row, and the last cell
		// before the right margin is the row's own ground.
		if got := grid.Cell(l.margin+1, y).Content; got != "x" {
			t.Errorf("row %d starts its text with %q, want the line", y-l.prompt, got)
		}
		if grid.Cell(l.margin+l.width-1, y).Style.Attrs&vt.Reverse != 0 {
			t.Errorf("row %d ends with the caret", y-l.prompt)
		}
	}
	// The continuation row holds the tail and the caret sits after it.
	if got := grid.Cell(l.margin+1+4, l.prompt+1).Content; got != "x" {
		t.Errorf("the continuation row's last rune is %q, want the line's tail", got)
	}
	if row, col := caretInBlock(t, m); row != l.prompt+1 || col != l.margin+1+5 {
		t.Fatalf("the caret is at (%d,%d), want (%d,%d)", row, col, l.prompt+1, l.margin+6)
	}
}

// TestPromptBlockGivesTheLayoutItsRoom pins the frame's arithmetic: the block's
// last row is pinned two rows above the foot, the strip sits above the block,
// the rule above the strip, and the body keeps what is left.
func TestPromptBlockGivesTheLayoutItsRoom(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 40, 12
	room := promptRoom(m.layoutOf().width)
	empty := m.layoutOf()

	// One row of growth spends one body row.
	typeLine(m, strings.Repeat("x", room))
	l := m.layoutOf()
	if l.promptRows != 2 {
		t.Fatalf("the block is %d rows, want two", l.promptRows)
	}
	if got := l.prompt + l.promptRows - 1; got != m.rows-2 {
		t.Fatalf("the block ends at row %d, want %d", got, m.rows-2)
	}
	if got := empty.bodyRows - l.bodyRows; got != 1 {
		t.Fatalf("the body lost %d rows, want the one the block took", got)
	}

	// An attachment puts its strip between the rule and the block.
	m.images = []string{"/tmp/sin-images/main/image-1.png"}
	l = m.layoutOf()
	if l.strip != l.prompt-1 {
		t.Fatalf("the strip is at row %d, want the row above the block %d", l.strip, l.prompt-1)
	}
	if l.rule != l.strip-1 {
		t.Fatalf("the rule is at row %d, want the row above the strip %d", l.rule, l.strip-1)
	}
	if got := l.prompt + l.promptRows - 1; got != m.rows-2 {
		t.Fatalf("the block ends at row %d with the strip open, want %d", got, m.rows-2)
	}
	frameIsWholeRows(t, m)
}

// TestPromptBlockDropsWholeRowsInAShortFrame pins the short frame: the block
// gives up rows whole and never clips one, the strip and the rule drop whole
// before the block does, and the frame still fills the pane.
func TestPromptBlockDropsWholeRowsInAShortFrame(t *testing.T) {
	for _, size := range [][2]int{{40, 12}, {40, 6}, {40, 4}, {40, 3}, {40, 2}, {20, 4}, {8, 4}} {
		m := newModel("main")
		m.cols, m.rows = size[0], size[1]
		m.images = []string{"/tmp/sin-images/main/image-1.png"}
		room := max(promptRoom(m.layoutOf().width), 1)
		line := strings.Repeat("x", 6*room)
		m.setInput(line, len([]rune(line)))
		l := m.layoutOf()

		frameIsWholeRows(t, m)
		if l.prompt < 0 {
			continue
		}
		if l.promptRows < 1 || l.promptRows > promptMaxRows {
			t.Fatalf("%dx%d: the block is %d rows", size[0], size[1], l.promptRows)
		}
		if got := l.prompt + l.promptRows - 1; got != m.rows-2 {
			t.Fatalf("%dx%d: the block ends at row %d, want %d", size[0], size[1], got, m.rows-2)
		}
		// Two rows hold the header and the block and nothing else, the way they
		// held the header and the single prompt row.
		minTop := l.header + 1
		if m.rows < 3 {
			minTop = l.header
		}
		if l.prompt < minTop {
			t.Fatalf("%dx%d: the block starts at row %d, above %d", size[0], size[1], l.prompt, minTop)
		}
		if l.strip >= 0 && l.strip != l.prompt-1 {
			t.Fatalf("%dx%d: the strip is at row %d, want the row above the block", size[0], size[1], l.strip)
		}
		if l.rule >= 0 && l.rule != l.prompt-1 && l.rule != l.strip-1 {
			t.Fatalf("%dx%d: the rule is at row %d, neither above the block nor above the strip", size[0], size[1], l.rule)
		}
		if size[1] <= 4 && (l.strip >= 0 || l.rule >= 0) {
			t.Fatalf("%dx%d: a frame this short kept the strip %d or the rule %d", size[0], size[1], l.strip, l.rule)
		}
		caretInBlock(t, m)
	}
}

// TestLoopPaintsResizesAndQuits drives the real loop through a pty: it enters
// the alternate screen, paints the frame, takes a typed line, repaints on
// SIGWINCH, and gives the terminal back when ctrl+c quits.
func TestLoopPaintsResizesAndQuits(t *testing.T) {
	ptmx, tty := openPTY(t)
	log := fakeLog(t, "main", userRecord("draw the view"))
	m := modelFor(t, log, 80, 24)
	// The header names the workspace's base name, so the paint has one to show.
	m.workspace = "/tmp/dm"
	out := &sink{}
	done := make(chan int, 1)
	go func() {
		done <- tui.Run(context.Background(), tty, out, io.Discard, 20*time.Millisecond, &live{m: m, mu: &sync.Mutex{}})
	}()

	// The header paints the base name and the model as two runs, because the
	// name carries the header ink and the model the dim one. The pty sees the
	// escape between them, so the run that is contiguous is the model's own.
	out.waitFor(t, "· model")
	first := out.String()
	for _, want := range []string{"\x1b[?1049h", "\x1b[?25l", "· model", "draw the view"} {
		if !strings.Contains(first, want) {
			t.Fatalf("the first frame is missing %q:\n%q", want, first)
		}
	}
	// The rule spans the content width: two cells in from the pty's 80.
	if !strings.Contains(first, strings.Repeat(th.Glyphs.BorderHorizontal, 78)) {
		t.Fatalf("the first frame has no 78-cell rule:\n%q", first)
	}

	// A typed line reaches the prompt row.
	if _, err := ptmx.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, "hello")

	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 100, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, strings.Repeat(th.Glyphs.BorderHorizontal, 98))

	if _, err := ptmx.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("ctrl+c left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}
	if !strings.Contains(out.String(), "\x1b[?25h\x1b[?1049l\x1b[0m") {
		t.Fatalf("the loop left the terminal on the alternate screen:\n%q", out.String())
	}
}

// TestHeaderColoursTheBillByWindowShare pins the warning: the bill stays dim
// with room, turns amber at 70 percent of the window and red at 90. A session
// that cannot measure its prompt keeps the dim colour, because a warning with
// no number behind it is noise. The bill is the header's, so the bands are read
// off the painted header row.
func TestHeaderColoursTheBillByWindowShare(t *testing.T) {
	tests := []struct {
		name   string
		prompt int
		window int
		want   theme.RGB
	}{
		{"room", 10000, 100000, th.Palette.RailDim},
		{"under the warn", 69999, 100000, th.Palette.RailDim},
		{"at the warn", 70000, 100000, th.Palette.RailWorking},
		{"under the alert", 89999, 100000, th.Palette.RailWorking},
		{"at the alert", 90000, 100000, th.Palette.RailDiffDel},
		{"no window", 90000, 0, th.Palette.RailDim},
	}
	for _, tc := range tests {
		log := fakeLog(t, "main",
			userRecord("go"),
			sin.Record{
				Kind:  "usage",
				Model: "test/model",
				Usage: &sin.Usage{PromptTokens: tc.prompt, Cost: 0.01},
				Chars: &sin.ReqChars{},
			},
		)
		m := modelFor(t, log, 100, 30)
		m.window = tc.window
		m.workspace = "/home/b/Code/Personal/dm"
		// The bill is read first: measuring it is what fills the share meterFG
		// colours. A header paint does the same, in the same order.
		bill := m.meter()
		if bill == "" {
			t.Fatalf("%s: the fixture measures no bill", tc.name)
		}
		if got := m.meterFG(); got != tc.want {
			t.Fatalf("%s: the meter's colour is %v, want %v", tc.name, got, tc.want)
		}
		// The warning rides on the header now, so the band has to reach the
		// painted row and not only the helper.
		segs := m.headerRow(m.layoutOf())
		found := false
		for _, seg := range segs {
			if seg.Text != bill {
				continue
			}
			found = true
			if seg.FG != tc.want {
				t.Fatalf("%s: the header's bill is %v, want %v", tc.name, seg.FG, tc.want)
			}
		}
		if !found {
			t.Fatalf("%s: the header paints no bill: %v", tc.name, segs)
		}
	}
}

// TestCommandModeRuleCarriesTheMode pins the rule above the field as the mode's
// widest signal: a "!" line paints it in the warn amber, a plain line leaves it
// dim chrome. It drives the model's keys and reads the painted frame, so the
// claim is what the operator sees, not what a helper computes.
//
// The field's own ink is pinned in the same test, because the rule and the text
// are one mode signalled twice: a change that recolours one and not the other
// would pass a test that read only one of them.
func TestCommandModeRuleCarriesTheMode(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 60, 16
	l := m.layoutOf()
	if l.rule < 0 {
		t.Fatalf("%dx%d: the frame has no rule to read", m.cols, m.rows)
	}

	// The rule's leading segment, and the field's first text cell, in one read.
	leading := func() (vt.Cell, vt.Cell) {
		grid := testutilGrid(t, m)
		return grid.Cell(l.margin, l.rule), grid.Cell(l.margin+1, l.prompt)
	}
	// Both inks, in one place, so a failure names what each surface painted.
	check := func(mode string, wantRule, wantField theme.RGB) {
		t.Helper()
		ruleCell, fieldCell := leading()
		if !sameRGB(ruleCell.Style.Fg, wantRule) {
			t.Fatalf("%s: the rule paints %v, want %v", mode, ruleCell.Style.Fg, wantRule)
		}
		if !sameRGB(fieldCell.Style.Fg, wantField) {
			t.Fatalf("%s: the field paints %v, want %v", mode, fieldCell.Style.Fg, wantField)
		}
		// The mode is the ink, not a new surface: the ground never moves.
		if !sameRGB(ruleCell.Style.Bg, th.Palette.RailBG) {
			t.Fatalf("%s: the rule's ground is %v, want the rail ground", mode, ruleCell.Style.Bg)
		}
	}

	// A plain message, typed through the key path: dim rule, body ink in the
	// field.
	typeLine(m, "hello")
	check("a message", th.Palette.RailDim, th.Palette.RailText)

	// Cleared by keys, so the mode is the line and the next case starts empty.
	for range len(m.prompt) {
		m.key(tui.Key{Name: "backspace"})
	}
	if got := string(m.prompt); got != "" {
		t.Fatalf("backspace left %q, want an empty line", got)
	}

	// A command, typed the same way: the rule and the field both carry the warn
	// amber.
	typeLine(m, "!ls")
	check("a command", th.Palette.RailWorking, th.Palette.RailWorking)

	// The two inks agree: one mode signalled twice, never one without the other.
	// Read through promptInk, which is the rule's own source of the mode.
	ruleCell, _ := leading()
	if !sameRGB(ruleCell.Style.Fg, m.promptInk()) {
		t.Fatalf("the rule paints %v, want the field's ink %v", ruleCell.Style.Fg, m.promptInk())
	}

	// And deleting the "!" returns the rule to the dim chrome, so the mode is
	// the line and not a latch.
	for range 2 {
		m.key(tui.Key{Name: "backspace"})
	}
	if got := string(m.prompt); got != "!" {
		t.Fatalf("backspace left %q, want the mark alone", got)
	}
	check("the mark alone", th.Palette.RailWorking, th.Palette.RailWorking)

	m.key(tui.Key{Name: "backspace"})
	if got := string(m.prompt); got != "" {
		t.Fatalf("backspace left %q, want an empty line", got)
	}
	check("a cleared line", th.Palette.RailDim, th.Palette.RailText)
}

// TestTitleNameSitsFlushAgainstTheEdge pins the block's left edge as one column
// of state and nothing else: the tool's name opens the title run, so the title
// starts one cell pair left of the body's text. The body keeps its pad, which is
// what makes the name read as the label of the output under it.
func TestTitleNameSitsFlushAgainstTheEdge(t *testing.T) {
	const width = 40
	rows := blockRowsAt(width, "bash", `{"command":"ls -A"}`, "aa\nbb")
	title := plainRow(rows[0])
	if !strings.HasPrefix(title, blockGutterGlyph()+"bash") {
		t.Fatalf("the title does not open on the edge and the name: %q", title)
	}
	// The body keeps its two cells of pad, so the name stands one column pair
	// to the left of the output it belongs to.
	for _, row := range rows[1 : len(rows)-1] {
		if got := plainRow(row); !strings.HasPrefix(got, blockGutterGlyph()+"  ") {
			t.Errorf("a body row lost its pad: %q", got)
		}
	}
	if got := segment.SegCells(rows[0]); got != width {
		t.Fatalf("the title is %d cells, want %d", got, width)
	}
}
