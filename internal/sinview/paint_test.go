package sinview

// The frame's tests read the painted bytes back as a grid, because the band and
// the caret are cell facts: a run's background and a reverse attribute do not
// show up in the plain text.

import (
	"context"
	"io"
	"os"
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

// TestToolBlockBorderCloses pins the block: a top border with the title, body
// rows between verticals, and a bottom border that spans the content width.
func TestToolBlockBorderCloses(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("draw the view"),
		assistantRecord("an answer", call("c1", "Read", `{"path":"a.go"}`)),
		toolResult("c1", "Read", "package sinview"),
	)
	m := modelFor(t, log, 100, 30)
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
	if !strings.Contains(content(top), "Read") {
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
	m := newModel("main")
	m.cols, m.rows = 40, 12
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	cell := grid.Cell(l.margin+2, l.prompt)
	if cell.Style.Attrs&vt.Reverse == 0 {
		t.Fatalf("the empty prompt's caret cell is not reverse video: %+v", cell)
	}
	if !sameRGB(cell.Style.Bg, th.Palette.RailBG) {
		t.Errorf("the caret cell's ground is %+v, want the rail ground", cell.Style.Bg)
	}

	typeLine(m, "a")
	grid = testutilGrid(t, m)
	if got := grid.Cell(l.margin+2, l.prompt).Content; got != "a" {
		t.Errorf("the typed rune is %q, want a", got)
	}
	caret := grid.Cell(l.margin+2+m.caret, l.prompt)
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
	m.key(tui.Key{Name: "left"})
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

// TestPromptKeepsALinePastTheRow pins the inverse of the old cap: the line keeps
// every cell past the row width, and the row windows it around the caret instead
// of refusing a rune. The frame stays one physical row per model row and the
// prompt row is exactly the pane wide at every size, so nothing wraps.
func TestPromptKeepsALinePastTheRow(t *testing.T) {
	for _, cols := range []int{8, 40, 80} {
		m := newModel("main")
		m.cols, m.rows = cols, 6
		l := m.layoutOf()
		room := max(l.width-2, 0)
		// Two wide runes close the line, so the cell count is wider than the
		// rune count and a cap that counted runes would still refuse it.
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

		// caretCol reads the prompt row's reverse-video cell, or -1 when the
		// caret is not painted on it.
		caretCol := func() int {
			grid := testutilGrid(t, m)
			for x := 0; x < cols; x++ {
				if grid.Cell(x, l.prompt).Style.Attrs&vt.Reverse != 0 {
					return x
				}
			}
			return -1
		}
		inRoom := func(col int) bool {
			return col >= l.margin+2 && col < l.margin+2+room
		}
		checkRow := func() {
			t.Helper()
			rows := m.frame()
			if len(rows) != m.rows {
				t.Fatalf("%d cols: %d physical rows, want %d", cols, len(rows), m.rows)
			}
			for y, r := range rows {
				if got := segment.SegCells(r.segs); got != cols {
					t.Fatalf("%d cols: row %d is %d cells, want %d", cols, y, got, cols)
				}
			}
			if c, r := testutilGrid(t, m).Size(); c != cols || r != m.rows {
				t.Fatalf("%d cols: the terminal holds %dx%d, want %dx%d", cols, c, r, cols, m.rows)
			}
			if col := caretCol(); !inRoom(col) {
				t.Fatalf("%d cols: caret column %d is outside the room", cols, col)
			}
		}
		checkRow()

		// Walk the caret to the head and back to the tail: it stays on the row
		// at every position, so a long line never hides the caret. The walk is
		// counted in runes, which is what the caret indexes.
		runes := len([]rune(line))
		for i := 0; i < runes; i++ {
			m.key(tui.Key{Name: "left"})
			checkRow()
		}
		if m.caret != 0 {
			t.Fatalf("%d cols: walking left left the caret at %d", cols, m.caret)
		}
		for i := 0; i < runes; i++ {
			m.key(tui.Key{Name: "right"})
			checkRow()
		}
		if m.caret != runes {
			t.Fatalf("%d cols: walking right left the caret at %d", cols, m.caret)
		}

		// ctrl+a puts the caret at the head and a typed rune inserts there, so
		// the window paints the start of the line again.
		m.key(tui.Key{Name: "ctrl+a"})
		m.key(tui.Key{Name: "z"})
		if m.caret != 1 || string(m.prompt) != "z"+line {
			t.Fatalf("%d cols: the head insert made %q caret %d", cols, string(m.prompt), m.caret)
		}
		checkRow()
		grid := testutilGrid(t, m)
		if got := grid.Cell(l.margin+2, l.prompt).Content; got != "z" {
			t.Fatalf("%d cols: the window does not start at the line: cell holds %q", cols, got)
		}
		if grid.Cell(l.margin+3, l.prompt).Style.Attrs&vt.Reverse == 0 {
			t.Fatalf("%d cols: the caret is not after the inserted rune", cols)
		}
	}
}

// TestHeaderAndFooterCarryTheBill pins the two facts every frame names.
func TestHeaderAndFooterCarryTheBill(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("go"),
		sin.Record{
			Kind:  "usage",
			Model: "test/model",
			Usage: &sin.Usage{PromptTokens: 12000, CompletionTokens: 10, TotalTokens: 12010, Cost: 0.42},
			Chars: &sin.ReqChars{},
		},
	)
	m := modelFor(t, log, 100, 30)
	m.budget = 32000
	l := m.layoutOf()
	view := m.view()
	header := strings.Split(view, "\n")[l.header]
	if !strings.Contains(header, "sin · main · model") {
		t.Errorf("header is %q", header)
	}
	if !strings.Contains(header, "ctx") {
		t.Errorf("header carries no bill: %q", header)
	}
	footer := strings.Split(view, "\n")[l.footer]
	if !strings.Contains(footer, "ctx") {
		t.Errorf("footer carries no bill: %q", footer)
	}
	if !strings.Contains(footer, "send") || !strings.Contains(footer, "cancel") || !strings.Contains(footer, "quit") {
		t.Errorf("footer carries no keys: %q", footer)
	}
	// The pinned meter never pushes the row past the pane.
	if got := cells.Cells(strings.TrimRight(header, " ")); got > m.cols {
		t.Errorf("header is %d cells, wider than the pane %d", got, m.cols)
	}
}

// TestLoopPaintsResizesAndQuits drives the real loop through a pty: it enters
// the alternate screen, paints the frame, takes a typed line, repaints on
// SIGWINCH, and gives the terminal back when ctrl+c quits.
func TestLoopPaintsResizesAndQuits(t *testing.T) {
	ptmx, tty := openPTY(t)
	log := fakeLog(t, "main", userRecord("draw the view"))
	m := modelFor(t, log, 80, 24)
	out := &sink{}
	done := make(chan int, 1)
	go func() {
		done <- tui.Run(context.Background(), tty, out, io.Discard, 20*time.Millisecond, &live{m: m, mu: &sync.Mutex{}})
	}()

	out.waitFor(t, " · main · model")
	first := out.String()
	for _, want := range []string{"\x1b[?1049h", "\x1b[?25l", " · main · model", "draw the view", "ctrl+c"} {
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
