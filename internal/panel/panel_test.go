package panel

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"dm/internal/hintbar"
	"dm/internal/layout"
	"dm/internal/segment"
	"dm/internal/theme"
	"dm/internal/vt"
)

// panelChar is one cell of a replayed screen; an empty string means nothing was
// painted there.
func panelChar(screen *vt.Term, x, y int) string {
	return screen.Grid().Cell(x, y).Content
}

// panelRow is one row of a replayed screen as a string, trailing blanks dropped.
func panelRow(screen *vt.Term, y, x, w int) string {
	var b strings.Builder
	for i := 0; i < w; i++ {
		c := panelChar(screen, x+i, y)
		if c == "" {
			c = " "
		}
		b.WriteString(c)
	}
	return strings.TrimRight(b.String(), " ")
}

// panelFilled is a screen with every cell set to X, so a test can tell a painted
// cell from an untouched one.
func panelFilled(t *testing.T, cols, rows int, raw []byte) *vt.Term {
	t.Helper()
	screen := vt.NewTerm(cols, rows)
	var fill strings.Builder
	for y := 0; y < rows; y++ {
		fmt.Fprintf(&fill, "\x1b[%d;1H%s", y+1, strings.Repeat("X", cols))
	}
	screen.Write([]byte(fill.String()))
	screen.Write(raw)
	screen.Flush()
	return screen
}

// panelScreen replays what draw paints into a fresh screen.
func panelScreen(t *testing.T, cols, rows int, draw func(*bytes.Buffer)) *vt.Term {
	t.Helper()
	var b bytes.Buffer
	draw(&b)
	screen := vt.NewTerm(cols, rows)
	screen.Write(b.Bytes())
	screen.Flush()
	return screen
}

// TestPanelWithoutTitle paints a box that carries no label: the whole top and
// bottom rows are border, and the interior painter's text sits inside.
func TestPanelWithoutTitle(t *testing.T) {
	r := layout.Rect{X: 3, Y: 2, W: 6, H: 3}
	screen := panelScreen(t, 20, 10, func(b *bytes.Buffer) {
		PaintPanel(b, Box{
			Theme: theme.DefaultTheme(), Rect: r, Title: PanelTitle{},
			Hint: nil, Active: true,
		}, func(w *bytes.Buffer, inner layout.Rect) {
			fmt.Fprintf(w, "\x1b[%d;%dHAB", inner.Y+1, inner.X+1)
		})
	})
	if got, want := panelRow(screen, r.Y-1, r.X-1, r.W+2), theme.DefaultTheme().Glyphs.BorderTopLeft+strings.Repeat(theme.DefaultTheme().Glyphs.BorderHorizontal, r.W)+theme.DefaultTheme().Glyphs.BorderTopRight; got != want {
		t.Fatalf("top row = %q, want %q", got, want)
	}
	if got, want := panelRow(screen, r.Y+r.H, r.X-1, r.W+2), theme.DefaultTheme().Glyphs.BorderBottomLeft+strings.Repeat(theme.DefaultTheme().Glyphs.BorderHorizontal, r.W)+theme.DefaultTheme().Glyphs.BorderBottomRight; got != want {
		t.Fatalf("bottom row = %q, want %q", got, want)
	}
	if got := panelRow(screen, r.Y, r.X, r.W); got != "AB" {
		t.Fatalf("first interior row = %q, want the painted text", got)
	}
	if got := panelChar(screen, r.X-1, r.Y); got != theme.DefaultTheme().Glyphs.BorderVertical {
		t.Fatalf("left border = %q, want the vertical glyph", got)
	}
	if got := panelChar(screen, r.X+r.W, r.Y); got != theme.DefaultTheme().Glyphs.BorderVertical {
		t.Fatalf("right border = %q, want the vertical glyph", got)
	}
}

// TestPanelTitleAndBar paints the title on the top border row and a hint bar on
// the bottom one, both one cell clear of a corner, so neither eats one. The bar
// covers the rule cells it needs and leaves the rest of the row the rule.
func TestPanelTitleAndBar(t *testing.T) {
	r := layout.Rect{X: 3, Y: 2, W: 16, H: 3}
	screen := panelScreen(t, 24, 10, func(b *bytes.Buffer) {
		hint := &hintbar.Bar{Hints: []hintbar.Hint{{Keys: []string{"esc"}, Label: "close"}}}
		PaintPanel(b, Box{
			Theme: theme.DefaultTheme(), Rect: r, Title: PanelTitle{Text: "title", Style: PanelTitleStyle},
			Hint: hint, Active: false,
		}, nil)
	})
	if got, want := panelRow(screen, r.Y-1, r.X-1, r.W+2), "╭─title──────────╮"; got != want {
		t.Fatalf("title row = %q, want %q", got, want)
	}
	if got, want := panelRow(screen, r.Y+r.H, r.X-1, r.W+2), "╰─ esc  close────╯"; got != want {
		t.Fatalf("hint row = %q, want the bar between the rules %q", got, want)
	}
}

// TestPanelBarKeepsTheCorners: a bar wider than the row it rides clips to the
// interior minus two, so both corners keep their rune and no cap covers one.
func TestPanelBarKeepsTheCorners(t *testing.T) {
	r := layout.Rect{X: 3, Y: 2, W: 12, H: 2}
	screen := panelScreen(t, 24, 10, func(b *bytes.Buffer) {
		hint := &hintbar.Bar{Hints: []hintbar.Hint{
			{Keys: []string{"j/k"}, Label: "move"},
			{Keys: []string{"esc"}, Label: "close"},
		}}
		PaintPanel(b, Box{
			Theme: theme.DefaultTheme(), Rect: r, Title: PanelTitle{},
			Hint: hint, Active: false,
		}, nil)
	})
	row := []rune(panelRow(screen, r.Y+r.H, r.X-1, r.W+2))
	if row[0] != '╰' {
		t.Fatalf("bottom row = %q, want the left corner", string(row))
	}
	if row[len(row)-1] != '╯' {
		t.Fatalf("bottom row = %q, want the right corner", string(row))
	}
	if row[1] != '─' {
		t.Fatalf("bottom row = %q, want the rule cell beside the corner", string(row))
	}
}

// TestPanelNilBarLeavesTheRule: a nil bar paints no hint, so the bottom row is a
// plain rule between its corners.
func TestPanelNilBarLeavesTheRule(t *testing.T) {
	r := layout.Rect{X: 3, Y: 2, W: 6, H: 2}
	screen := panelScreen(t, 20, 10, func(b *bytes.Buffer) {
		PaintPanel(b, Box{
			Theme: theme.DefaultTheme(), Rect: r, Title: PanelTitle{},
			Hint: nil, Active: false,
		}, nil)
	})
	if got, want := panelRow(screen, r.Y+r.H, r.X-1, r.W+2), "╰──────╯"; got != want {
		t.Fatalf("bottom row = %q, want %q", got, want)
	}
}

// TestPanelBarCarriesNoStatus: a border placement carries no right status, so a
// bar with one paints only its hints.
func TestPanelBarCarriesNoStatus(t *testing.T) {
	r := layout.Rect{X: 3, Y: 2, W: 20, H: 2}
	screen := panelScreen(t, 30, 10, func(b *bytes.Buffer) {
		hint := &hintbar.Bar{
			Hints: []hintbar.Hint{{Keys: []string{"esc"}}},
			Right: []segment.Seg{{Text: "recent 40%"}},
		}
		PaintPanel(b, Box{
			Theme: theme.DefaultTheme(), Rect: r, Title: PanelTitle{},
			Hint: hint, Active: false,
		}, nil)
	})
	if got := panelRow(screen, r.Y+r.H, r.X-1, r.W+2); strings.Contains(got, "recent") {
		t.Fatalf("bottom row = %q, want no status on a border", got)
	}
}

// TestPanelDropsTitleWhenNarrow drops a label that cannot fit between the
// corners, rather than letting it cover one.
func TestPanelDropsTitleWhenNarrow(t *testing.T) {
	r := layout.Rect{X: 3, Y: 2, W: 2, H: 2}
	screen := panelScreen(t, 20, 10, func(b *bytes.Buffer) {
		PaintPanel(b, Box{
			Theme: theme.DefaultTheme(), Rect: r, Title: PanelTitle{Text: "title", Style: PanelTitleStyle},
			Hint: nil, Active: true,
		}, nil)
	})
	if got, want := panelRow(screen, r.Y-1, r.X-1, r.W+2), "╭──╮"; got != want {
		t.Fatalf("top row = %q, want the plain border %q", got, want)
	}
	if got, want := panelRow(screen, r.Y+r.H, r.X-1, r.W+2), "╰──╯"; got != want {
		t.Fatalf("bottom row = %q, want the plain border %q", got, want)
	}
}

// TestPanelTruncatesTitleAtThreeWide pins what a three-wide interior does with a
// title longer than its one cell. The base float painter cut the title to fit,
// so the panel keeps that behaviour as intended: the title is truncated to the
// single cell between the border runes, never dropped and never over a corner.
// Dropping it instead would move bytes for every three-wide float with a title.
func TestPanelTruncatesTitleAtThreeWide(t *testing.T) {
	r := layout.Rect{X: 4, Y: 3, W: 3, H: 2}
	var b bytes.Buffer
	PaintPanel(&b, Box{
		Theme: theme.DefaultTheme(), Rect: r, Title: PanelTitle{Text: "title", Style: PanelTitleStyle},
		Hint: nil, Active: false,
	}, nil)
	screen := panelFilled(t, 20, 10, b.Bytes())
	if got, want := panelRow(screen, r.Y-1, r.X-1, r.W+2), "╭─t─╮"; got != want {
		t.Fatalf("title row = %q, want the title cut to its one cell %q", got, want)
	}
	if got, want := panelRow(screen, r.Y+r.H, r.X-1, r.W+2), "╰───╯"; got != want {
		t.Fatalf("bottom row = %q, want the plain border %q", got, want)
	}
	for y := 0; y < 10; y++ {
		for x := 0; x < 20; x++ {
			in := x >= r.X-1 && x <= r.X+r.W && y >= r.Y-1 && y <= r.Y+r.H
			if !in {
				if got := panelChar(screen, x, y); got != "X" {
					t.Fatalf("cell %d,%d outside the box = %q", x, y, got)
				}
			}
		}
	}
}

// TestPanelFillTitleRowWritesOnce paints the menu look: a dim row continued
// with the border rune. The whole row is one write, corners included, and the
// box pass leaves it alone, so its cells and its bytes are the caller's.
func TestPanelFillTitleRowWritesOnce(t *testing.T) {
	r := layout.Rect{X: 4, Y: 3, W: 10, H: 2}
	var b bytes.Buffer
	PaintPanel(&b, Box{
		Theme: theme.DefaultTheme(), Rect: r, Title: PanelTitle{
			Text:  " title ",
			Style: "\x1b[0m\x1b[90m",
			Fill:  theme.DefaultTheme().Glyphs.BorderHorizontal,
		},
		Hint: nil, Active: false,
	}, nil)
	out := b.String()
	// The style carries the panel ground, so the fill glyphs are opaque too.
	if want := "\x1b[0m\x1b[90m" + theme.DefaultTheme().Palette.RailBG.BG() + "\x1b[3;4H╭ title ───╮"; !strings.HasPrefix(out, want) {
		t.Fatalf("band starts %q, want the row in one write %q", out, want)
	}
	if n := strings.Count(out, "\x1b[3;"); n != 1 {
		t.Fatalf("the top row takes %d moves, want the row in one write", n)
	}
	if n := strings.Count(out, "╭ title ───╮"); n != 1 {
		t.Fatalf("the row appears %d times, want 1", n)
	}
	if n := strings.Count(out, " title "); n != 1 {
		t.Fatalf("label appears %d times in the band, want 1", n)
	}
	screen := panelFilled(t, 20, 10, b.Bytes())
	if got, want := panelRow(screen, r.Y-1, r.X-1, r.W+2), "╭ title ───╮"; got != want {
		t.Fatalf("title row = %q, want %q", got, want)
	}
	if got, want := panelRow(screen, r.Y+r.H, r.X-1, r.W+2), "╰──────────╯"; got != want {
		t.Fatalf("bottom row = %q, want %q", got, want)
	}
}

// TestPanelClipsInterior runs an interior painter that writes past its rect on
// every side. The panel keeps the border, the cells beside it, and the moves the
// painter aimed outside the box.
func TestPanelClipsInterior(t *testing.T) {
	r := layout.Rect{X: 4, Y: 3, W: 4, H: 2}
	var b bytes.Buffer
	PaintPanel(&b, Box{
		Theme: theme.DefaultTheme(), Rect: r, Title: PanelTitle{Text: "T", Style: PanelTitleStyle},
		Hint: nil, Active: true,
	}, func(w *bytes.Buffer, inner layout.Rect) {
		// Past the right edge, the row would run over the border.
		fmt.Fprintf(w, "\x1b[%d;%dHABCDEFG", inner.Y+1, inner.X+1)
		// Above, below and left of the box.
		fmt.Fprintf(w, "\x1b[%d;%dHXXXX", inner.Y, inner.X-1)
		fmt.Fprintf(w, "\x1b[%d;%dHYYYY", inner.Y+inner.H+1, inner.X)
		fmt.Fprintf(w, "\x1b[%d;%dHZZ", inner.Y+1, inner.X-1)
	})
	screen := panelFilled(t, 20, 10, b.Bytes())
	if got, want := panelRow(screen, r.Y-1, r.X-1, r.W+2), "╭─T──╮"; got != want {
		t.Fatalf("title row = %q, want the border intact %q", got, want)
	}
	if got, want := panelRow(screen, r.Y+r.H, r.X-1, r.W+2), "╰────╯"; got != want {
		t.Fatalf("bottom row = %q, want the border intact %q", got, want)
	}
	if got := panelRow(screen, r.Y, r.X-1, r.W+2); got != "│ABCD│" {
		t.Fatalf("interior row = %q, want the text cut at the edge", got)
	}
	for y := 0; y < 10; y++ {
		for x := 0; x < 20; x++ {
			in := x >= r.X-1 && x <= r.X+r.W && y >= r.Y-1 && y <= r.Y+r.H
			got := panelChar(screen, x, y)
			if !in && got != "X" {
				t.Fatalf("cell %d,%d outside the box = %q", x, y, got)
			}
		}
	}
	// No move reaches outside the box: the painter's out-of-box moves are gone
	// with the text that followed them.
	for _, m := range panelMoveRe.FindAllSubmatch(b.Bytes(), -1) {
		y, _ := strconv.Atoi(string(m[1]))
		x, _ := strconv.Atoi(string(m[2]))
		if x-1 < r.X-1 || x-1 > r.X+r.W || y-1 < r.Y-1 || y-1 > r.Y+r.H {
			t.Fatalf("a move lands at %d,%d outside the box %+v", x-1, y-1, r)
		}
	}
}

// panelMoveRe finds every absolute cursor move a panel writes.
var panelMoveRe = regexp.MustCompile("\x1b\\[([0-9]+);([0-9]+)H")

// panelMovesInGrid returns the one-based moves a buffer writes, failing on any
// that lands outside a cols x rows grid.
func panelMovesInGrid(t *testing.T, b []byte, cols, rows int) [][2]int {
	t.Helper()
	var out [][2]int
	for _, m := range panelMoveRe.FindAllSubmatch(b, -1) {
		y, _ := strconv.Atoi(string(m[1]))
		x, _ := strconv.Atoi(string(m[2]))
		if x < 1 || x > cols || y < 1 || y > rows {
			t.Fatalf("a move lands at row %d, col %d outside the %dx%d grid", y, x, cols, rows)
		}
		out = append(out, [2]int{y, x})
	}
	return out
}

// panelHas reports whether moves holds the one-based address (row, col).
func panelHas(moves [][2]int, row, col int) bool {
	for _, m := range moves {
		if m[0] == row && m[1] == col {
			return true
		}
	}
	return false
}

// TestDrawPaneBoxOnGridClips keeps the border cells that land on the grid and
// drops the rest. The box around content at Y=15, H=10 runs to row 26 and
// column 13; pre-fix the bottom border wrote row 26, col 2. The on-screen
// vertical at row 20, col 2 must survive.
func TestDrawPaneBoxOnGridClips(t *testing.T) {
	content := layout.Rect{X: 2, Y: 15, W: 10, H: 10}
	var b bytes.Buffer
	DrawPaneBoxOnGrid(&b, theme.DefaultTheme(), content, false, "", 100, 20)
	if b.Len() == 0 {
		t.Fatal("a partially visible box wrote nothing")
	}
	moves := panelMovesInGrid(t, b.Bytes(), 100, 20)
	if !panelHas(moves, 20, 2) {
		t.Fatalf("the on-screen border cell at row 20, col 2 was dropped: %v", moves)
	}
}

// TestDrawPanePaddingOnGridClips keeps the ring cells that land on the grid.
// The ring around content at Y=15, H=10 runs to row 26; pre-fix it wrote row
// 21, col 2, the first row past a 20-row grid. The on-screen ring at row 20,
// col 2 must survive.
func TestDrawPanePaddingOnGridClips(t *testing.T) {
	content := layout.Rect{X: 2, Y: 15, W: 10, H: 10}
	box := layout.BoxRect(content, 1)
	var b bytes.Buffer
	DrawPanePaddingOnGrid(&b, box, content, 100, 20)
	if b.Len() == 0 {
		t.Fatal("a partially visible ring wrote nothing")
	}
	moves := panelMovesInGrid(t, b.Bytes(), 100, 20)
	if !panelHas(moves, 20, 2) {
		t.Fatalf("the on-screen ring cell at row 20, col 2 was dropped: %v", moves)
	}
}

// TestDrawPaneBoxKindColours proves the border's precedence: a kind-bearing
// pane keeps the theme's amber (th.Palette.RailWorking, not a hard-coded SGR)
// whether or not it is focused, because the gate colour is the fact the
// operator needs first; the focused pane with no kind is bright cyan; and a
// pane with no kind and no focus keeps the dim grey. The amber is compared
// against the theme's own FG escape, so the test holds at any colour depth.
func TestDrawPaneBoxKindColours(t *testing.T) {
	th := theme.DefaultTheme()
	amber := th.Palette.RailWorking.FG()
	rect := layout.Rect{X: 10, Y: 5, W: 20, H: 8}

	var focused bytes.Buffer
	DrawPaneBox(&focused, th, rect, true, "gate")
	if !strings.Contains(focused.String(), amber) {
		t.Fatalf("focused kind-bearing box is not amber %q: %q", amber, focused.String())
	}
	if strings.Contains(focused.String(), "\x1b[1;96m") || strings.Contains(focused.String(), "\x1b[90m") {
		t.Fatalf("focused kind-bearing box kept another colour: %q", focused.String())
	}
	// Focus on a kind-bearing pane is the bold weight: the amber alone cannot
	// say which of two gated panes is focused.
	if !strings.Contains(focused.String(), "\x1b[0m\x1b[1m"+amber) {
		t.Fatalf("focused kind-bearing box is not the bold amber: %q", focused.String())
	}

	var marked bytes.Buffer
	DrawPaneBox(&marked, th, rect, false, "gate")
	if !strings.Contains(marked.String(), amber) {
		t.Fatalf("kind-bearing box is not amber %q: %q", amber, marked.String())
	}
	if strings.Contains(marked.String(), "\x1b[1;96m") || strings.Contains(marked.String(), "\x1b[90m") {
		t.Fatalf("kind-bearing box kept another colour: %q", marked.String())
	}
	if strings.Contains(marked.String(), "\x1b[0m\x1b[1m") {
		t.Fatalf("an unfocused kind-bearing box is bold: %q", marked.String())
	}

	var focusedPlain bytes.Buffer
	DrawPaneBox(&focusedPlain, th, rect, true, "")
	if !strings.Contains(focusedPlain.String(), "\x1b[1;96m") {
		t.Fatalf("focused box with no kind is not bright cyan: %q", focusedPlain.String())
	}

	var plain bytes.Buffer
	DrawPaneBox(&plain, th, rect, false, "")
	if !strings.Contains(plain.String(), "\x1b[90m") || strings.Contains(plain.String(), amber) {
		t.Fatalf("a pane with no kind is not dim: %q", plain.String())
	}
}
