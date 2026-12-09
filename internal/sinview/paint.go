package sinview

// The sin frame, built as rows of styled runs and painted through the runtime's
// Screen. Every row is exactly cols wide: a row the screen does not paint is
// erased, and a row that runs past cols is cut, so the renderer never leaves a
// hole in the frame.

import (
	"bytes"
	"io"
	"strings"
	"unicode/utf8"

	"dm/internal/cells"
	"dm/internal/hintbar"
	"dm/internal/segment"
	"dm/internal/theme"
	"dm/internal/tui"
)

// th is the frame's palette: the built-in theme, so the rest of dm's surfaces
// and this one share one vocabulary.
var th = theme.DefaultTheme()

// rowRun is one painted row: its runs, and the cell that holds the cursor.
// caret is -1 for every row but the prompt.
type rowRun struct {
	segs  []segment.Seg
	caret int
}

// layout is the frame's geometry. The header is pinned to the top, the footer,
// prompt and rule to the bottom, and the body takes what is left. A frame too
// short for a piece drops it whole rather than clipping it mid-glyph.
type layout struct {
	header   int
	bodyTop  int
	bodyRows int
	rule     int // -1 when the frame has no room for it
	prompt   int // -1 when the frame has no room for it
	footer   int // -1 when the frame has no room for it
	margin   int
	width    int
}

// layoutOf fits the five pieces into cols by rows. One cell of margin each side
// keeps the content off the pane's edge; below four columns the margin goes and
// the content takes the whole row.
func (m model) layoutOf() layout {
	l := layout{header: 0, rule: -1, prompt: -1, footer: -1}
	if m.cols >= 4 {
		l.margin = 1
	}
	l.width = max(m.cols-2*l.margin, 0)
	if m.rows >= 3 {
		l.footer = m.rows - 1
	}
	if m.rows >= 2 {
		l.prompt = m.rows - 2
	}
	// The rule needs one body row between the header and itself.
	if l.prompt > l.header+1 {
		l.rule = l.prompt - 1
	}
	end := m.rows
	if l.rule >= 0 {
		end = l.rule
	} else if l.prompt >= 0 {
		end = l.prompt
	}
	l.bodyTop = l.header + 1
	l.bodyRows = max(end-l.bodyTop, 0)
	return l
}

// frame is the whole frame's rows, top to bottom.
func (m model) frame() []rowRun {
	if m.cols <= 0 || m.rows <= 0 {
		return nil
	}
	l := m.layoutOf()
	rows := make([]rowRun, m.rows)
	for y := range rows {
		rows[y] = rowRun{segs: m.groundRow(), caret: -1}
	}
	rows[l.header] = rowRun{segs: m.headerRow(l), caret: -1}
	for i, segs := range m.body(l) {
		y := l.bodyTop + i
		if y >= 0 && y < len(rows) {
			rows[y] = rowRun{segs: segs, caret: -1}
		}
	}
	if l.rule >= 0 {
		rows[l.rule] = rowRun{segs: m.ruleRow(l), caret: -1}
	}
	if l.prompt >= 0 {
		rows[l.prompt] = m.promptRow(l)
	}
	if l.footer >= 0 {
		rows[l.footer] = rowRun{segs: m.footerRow(l), caret: -1}
	}
	return rows
}

// body lays the turn out in the rows between the header and the rule: the
// human band, one spacer, the tool block, then ground. A body too narrow for a
// piece leaves it out whole.
func (m model) body(l layout) [][]segment.Seg {
	out := m.band(l)
	if len(out) == 0 {
		return out
	}
	rest := l.bodyRows - len(out)
	if rest <= 0 {
		return out
	}
	// The spacer keeps the band and the block from sharing an edge.
	out = append(out, m.groundRow())
	rest--
	out = append(out, m.block(l, rest)...)
	for len(out) < l.bodyRows {
		out = append(out, m.groundRow())
	}
	return out
}

// band draws the human turn as a filled band: a blank band row, the turn
// wrapped to the inset width, and a closing band row. All of them are the
// content width, so the band is one block of ground with the text inset two
// cells. A body too short for the whole band keeps the text and drops the blank
// rows, because the turn is the part that says anything.
func (m model) band(l layout) [][]segment.Seg {
	if l.bodyRows <= 0 {
		return nil
	}
	lines := wrapLine(humanTurn, max(l.width-4, 1))
	height := min(len(lines)+2, l.bodyRows)
	texts := min(len(lines), height)
	blank := height - texts
	top, bottom := 0, 0
	if blank > 0 {
		top = 1
		bottom = blank - top
	}
	out := make([][]segment.Seg, 0, height)
	for i := 0; i < top; i++ {
		out = append(out, m.bandRow("", l))
	}
	for _, line := range lines[:texts] {
		out = append(out, m.bandRow("  "+line, l))
	}
	for i := 0; i < bottom; i++ {
		out = append(out, m.bandRow("", l))
	}
	return out
}

// bandRow is one row of the band: margin, the band's ground to the content
// width, margin.
func (m model) bandRow(text string, l layout) []segment.Seg {
	var segs []segment.Seg
	if l.margin > 0 {
		segs = append(segs, m.marginSeg())
	}
	segs = append(segs, segment.Seg{
		Text: padTo(text, l.width),
		FG:   th.Palette.RailText,
		BG:   th.Palette.RailFocusBG,
	})
	if l.margin > 0 {
		segs = append(segs, m.marginSeg())
	}
	return segs
}

// block draws the tool call as a titled, bordered block: a top border carrying
// the name and its args, one padded row per result line, and a closing border.
// It returns nothing when the body cannot hold three rows.
func (m model) block(l layout, avail int) [][]segment.Seg {
	if avail < 3 || l.width < 4 {
		return nil
	}
	lines := toolLines
	if n := avail - 2; n < len(lines) {
		lines = lines[:max(n, 1)]
	}
	out := make([][]segment.Seg, 0, len(lines)+2)
	out = append(out, m.row(l, m.blockTop(l)))
	for _, line := range lines {
		out = append(out, m.row(l, m.blockLine(line, l)))
	}
	out = append(out, m.row(l, m.blockBottom(l)))
	// A block taller than the body it was given is the body's whole answer.
	if len(out) > avail {
		out = out[:avail]
	}
	return out
}

// blockTop lays the title row: the corner and pad, the name, its args, then the
// horizontal fill to the far corner. A title longer than the row is elided, so
// the corner is always the last cell.
func (m model) blockTop(l layout) []segment.Seg {
	border := segment.Seg{FG: th.Palette.RailDim, BG: th.Palette.RailBG}
	name := segment.Seg{Text: toolName, FG: th.States[toolState].Colour, BG: th.Palette.RailBG}
	args := segment.Seg{Text: toolArgs, FG: th.Palette.RailDim, BG: th.Palette.RailBG}
	budget := max(l.width-3, 0)
	if cells.Cells(name.Text) > budget {
		name.Text = cells.Clip(name.Text, budget)
		args.Text = ""
	} else if used := cells.Cells(name.Text) + cells.Cells(args.Text); used > budget {
		args.Text = cells.Clip(args.Text, budget-cells.Cells(name.Text))
	}
	used := cells.Cells(name.Text) + cells.Cells(args.Text)
	fill := strings.Repeat(th.Glyphs.BorderHorizontal, max(budget-used, 0))

	top := border
	top.Text = th.Glyphs.BorderTopLeft + " "
	end := border
	end.Text = fill + th.Glyphs.BorderTopRight
	return []segment.Seg{top, name, args, end}
}

// blockLine is one body row: the vertical borders and the text padded to the
// inner width.
func (m model) blockLine(text string, l layout) []segment.Seg {
	inner := max(l.width-4, 0)
	border := segment.Seg{FG: th.Palette.RailDim, BG: th.Palette.RailBG}
	lead := border
	lead.Text = th.Glyphs.BorderVertical + " "
	tail := border
	tail.Text = " " + th.Glyphs.BorderVertical
	return []segment.Seg{
		lead,
		{Text: padTo(cells.Clip(text, inner), inner), FG: th.Palette.RailText, BG: th.Palette.RailBG},
		tail,
	}
}

// blockBottom closes the block with the horizontal run the top opened.
func (m model) blockBottom(l layout) []segment.Seg {
	border := segment.Seg{FG: th.Palette.RailDim, BG: th.Palette.RailBG}
	lead := border
	lead.Text = th.Glyphs.BorderBottomLeft + strings.Repeat(th.Glyphs.BorderHorizontal, max(l.width-2, 0))
	tail := border
	tail.Text = th.Glyphs.BorderBottomRight
	return []segment.Seg{lead, tail}
}

// headerRow names the session and the model on the left and pins the bill on
// the right.
func (m model) headerRow(l layout) []segment.Seg {
	left := []segment.Seg{
		{Text: "sin", FG: th.Palette.RailHeader, BG: th.Palette.RailBG, Bold: true},
		{Text: " · " + m.session + " · " + modelName, FG: th.Palette.RailDim, BG: th.Palette.RailBG},
	}
	right := []segment.Seg{{Text: billText, FG: th.Palette.RailDim, BG: th.Palette.RailBG}}
	return m.row(l, spread(left, right, l.width))
}

// ruleRow is the dim horizontal rule above the prompt.
func (m model) ruleRow(l layout) []segment.Seg {
	return m.row(l, []segment.Seg{{
		Text: strings.Repeat(th.Glyphs.BorderHorizontal, l.width),
		FG:   th.Palette.RailDim,
		BG:   th.Palette.RailBG,
	}})
}

// promptRow is the prompt line: the rail glyph, one space, the line, and the
// caret cell. The caret is a reverse-video cell, painted by fill because the
// segment vocabulary has no reverse attribute. The window and the caret column
// are measured in cells, so a wide rune before the caret moves it two columns.
func (m model) promptRow(l layout) rowRun {
	room := max(l.width-2, 0)
	if room == 0 {
		// Two cells hold the rail and its space and nothing else, and one cell
		// holds neither: the row is ground alone.
		return rowRun{segs: m.row(l, []segment.Seg{ground(l.width)}), caret: -1}
	}
	before, caretCh, after, caretOffset := promptWindow(m.prompt, m.caret, room)
	shown := caretOffset + cells.Cells(caretCh) + cells.Cells(after)
	pad := strings.Repeat(" ", max(room-shown, 0))

	plain := segment.Seg{FG: th.Palette.RailText, BG: th.Palette.RailBG}
	runs := []segment.Seg{}
	if l.margin > 0 {
		runs = append(runs, m.marginSeg())
	}
	runs = append(runs, segment.Seg{
		Text: th.Glyphs.WorkspaceBar,
		FG:   th.Palette.BarAccent,
		BG:   th.Palette.RailBG,
	})
	space := plain
	space.Text = " "
	runs = append(runs, space)
	if before != "" {
		pre := plain
		pre.Text = before
		runs = append(runs, pre)
	}
	caretSeg := plain
	caretSeg.Text = caretCh
	runs = append(runs, caretSeg)
	if after != "" {
		post := plain
		post.Text = after
		runs = append(runs, post)
	}
	if pad != "" {
		tail := plain
		tail.Text = pad
		runs = append(runs, tail)
	}
	if l.margin > 0 {
		runs = append(runs, m.marginSeg())
	}
	caretCol := l.margin + 2 + caretOffset
	return rowRun{segs: runs, caret: caretCol}
}

// promptWindow is the line as the room sees it: the text before the caret that
// fits, the cluster under the caret, the text after it, and the caret's column
// inside the room. The caret is always inside the window, so a wide rune before
// it never pushes the caret off the row.
func promptWindow(prompt []rune, caret, room int) (before, caretCh, after string, caretOffset int) {
	caret = min(max(caret, 0), len(prompt))
	caretCh = " "
	if caret < len(prompt) {
		caretCh = string(prompt[caret])
	}
	if cells.Cells(caretCh) > room {
		// A cluster wider than the room cannot sit in it; the caret still marks
		// the spot.
		caretCh = " "
	}
	head := string(prompt[:caret])
	tail := ""
	if caret < len(prompt) {
		tail = string(prompt[caret+1:])
	}
	caretCells := cells.Cells(caretCh)
	headCells := cells.Cells(head)
	start := max(headCells+caretCells-room, 0)
	before = cells.ClipTail(head, headCells-start)
	caretOffset = cells.Cells(before)
	after = cells.Clip(tail, max(room-caretOffset-caretCells, 0))
	return before, caretCh, after, caretOffset
}

// footerRow is the key hint bar with the bill pinned right.
func (m model) footerRow(l layout) []segment.Seg {
	bar := hintbar.Bar{
		Hints: []hintbar.Hint{
			{Keys: []string{"q"}, Label: "quit"},
			{Keys: []string{"esc"}, Label: "cancel"},
			{Keys: []string{"enter"}, Label: "send"},
		},
		Right: []segment.Seg{{Text: billText, FG: th.Palette.RailDim, BG: th.Palette.RailBG}},
	}
	segs := segment.ClipSegs(bar.Segments(l.width, th), l.width)
	if pad := l.width - segment.SegCells(segs); pad > 0 {
		segs = append(segs, segment.Seg{
			Text: strings.Repeat(" ", pad),
			FG:   th.Palette.RailBG,
			BG:   th.Palette.RailBG,
		})
	}
	return m.row(l, segs)
}

// groundRow is an empty row on the rail ground.
func (m model) groundRow() []segment.Seg {
	return []segment.Seg{ground(m.cols)}
}

// ground is n cells of the rail ground.
func ground(n int) segment.Seg {
	return segment.Seg{
		Text: strings.Repeat(" ", max(n, 0)),
		FG:   th.Palette.RailBG,
		BG:   th.Palette.RailBG,
	}
}

// marginSeg is the one-cell ground margin beside the content.
func (m model) marginSeg() segment.Seg {
	return segment.Seg{Text: " ", FG: th.Palette.RailBG, BG: th.Palette.RailBG}
}

// row wraps content runs in the margins. The layout's width already excludes
// them, so a caller hands the content alone.
func (m model) row(l layout, segs []segment.Seg) []segment.Seg {
	if l.margin == 0 {
		return segs
	}
	out := make([]segment.Seg, 0, len(segs)+2)
	out = append(out, m.marginSeg())
	out = append(out, segs...)
	out = append(out, m.marginSeg())
	return out
}

// spread puts left and right on one row, right flush against the width, with
// ground between them. A left run that would collide with the right is elided.
func spread(left, right []segment.Seg, width int) []segment.Seg {
	rightCells := segment.SegCells(right)
	if rightCells >= width {
		return segment.ClipSegs(right, width)
	}
	if segment.SegCells(left)+rightCells+1 > width {
		left = segment.ElideSegs(th, left, width-rightCells-1)
	}
	gap := width - segment.SegCells(left) - rightCells
	out := append([]segment.Seg{}, left...)
	if gap > 0 {
		out = append(out, segment.Seg{
			Text: strings.Repeat(" ", gap),
			FG:   th.Palette.RailBG,
			BG:   th.Palette.RailBG,
		})
	}
	return append(out, right...)
}

// wrapLine breaks text into rows of at most width cells, at its spaces. A word
// wider than the row hard-breaks at the width, because the band has no room to
// elide and a long address must still be readable. Cutting walks grapheme
// clusters, so a wide rune counts its cells and is never split.
func wrapLine(text string, width int) []string {
	if width < 1 || cells.Cells(text) <= width {
		return []string{text}
	}
	var rows []string
	for cells.Cells(text) > width {
		cut := len(cells.Clip(text, width))
		if j := strings.LastIndex(text[:cut], " "); j > 0 {
			rows = append(rows, text[:j])
			text = strings.TrimLeft(text[j:], " ")
			continue
		}
		if cut == 0 { // one cluster wider than the whole row
			first, _ := cells.FirstCluster(text)
			cut = len(first)
		}
		rows = append(rows, text[:cut])
		text = text[cut:]
	}
	if text != "" {
		rows = append(rows, text)
	}
	// A wrapped row never ends in spaces: the break consumed them.
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return rows
}

// padTo clips text to width cells and pads it with spaces to exactly width.
func padTo(text string, width int) string {
	text = cells.Clip(text, width)
	if gap := width - cells.Cells(text); gap > 0 {
		text += strings.Repeat(" ", gap)
	}
	return text
}

// rgb is a theme colour as the style vocabulary names it.
func rgb(c theme.RGB) theme.Color {
	return theme.RGBColor(uint8(c.R), uint8(c.G), uint8(c.B))
}

// fill writes the frame to a screen. The prompt row is split at the caret so
// that one cell goes out as reverse video: Screen writes runs in order, so the
// caret cannot be painted over the row afterwards.
func (m model) fill(s *tui.Screen) {
	for y, r := range m.frame() {
		if r.caret < 0 {
			s.Row(0, y, r.segs)
			continue
		}
		before, caretCh, after := splitAt(r.segs, r.caret)
		s.Row(0, y, before)
		caretStyle := theme.Style{
			Fg:    rgb(th.Palette.RailText),
			Bg:    rgb(th.Palette.RailBG),
			Attrs: theme.AttrReverse,
		}
		ground := theme.Style{Fg: rgb(th.Palette.RailText), Bg: rgb(th.Palette.RailBG)}
		s.Raw(r.caret, y, caretStyle.SGR()+caretCh+ground.SGR())
		s.Row(r.caret+cells.Cells(caretCh), y, after)
	}
}

// splitAt cuts a row at cell col: the runs before it, the cluster at it, and
// the runs after. The caret cell is always inside a text run the renderer laid.
func splitAt(segs []segment.Seg, col int) (before []segment.Seg, ch string, after []segment.Seg) {
	before = []segment.Seg{}
	after = []segment.Seg{}
	x := 0
	i := 0
	for ; i < len(segs); i++ {
		seg := segs[i]
		w := cells.Cells(seg.Text)
		if x+w <= col {
			before = append(before, seg)
			x += w
			continue
		}
		head := cells.Clip(seg.Text, col-x)
		rest := seg.Text[len(head):]
		if head != "" {
			hs := seg
			hs.Text = head
			before = append(before, hs)
		}
		r, n := utf8.DecodeRuneInString(rest)
		ch = string(r)
		if tail := rest[n:]; tail != "" {
			ts := seg
			ts.Text = tail
			after = append(after, ts)
		}
		i++
		break
	}
	after = append(after, segs[i:]...)
	if ch == "" {
		ch = " "
	}
	return before, ch, after
}

// screen is the frame on a screen of its own size, ready for Paint or Bytes.
func (m model) screen() *tui.Screen {
	s := tui.NewScreen(max(m.cols, 1), max(m.rows, 1))
	m.fill(s)
	return s
}

// paint draws one frame to w in one write.
func (m model) paint(w io.Writer) error {
	return m.screen().Paint(w)
}

// View is the frame as plain text: one row per line, no escapes. It is what a
// pipe gets, and the caret cell is an ordinary cell there.
func (m model) view() string {
	var buf bytes.Buffer
	for _, r := range m.frame() {
		var line strings.Builder
		for _, s := range r.segs {
			line.WriteString(s.Text)
		}
		buf.WriteString(padTo(line.String(), m.cols))
		buf.WriteByte('\n')
	}
	return buf.String()
}
