package planview

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"dm/internal/cells"
	"dm/internal/plan"
	"dm/internal/theme"
	"dm/internal/tui"
)

// The overlay is the per-unit detail pane: what the unit is, what it waits for,
// and the files kept with it. The list can only show a row; a brief or a report
// needs somewhere to be read.
//
// The pane paints theme styles into strings, the way the other renderers touch
// the frame. Nothing here talks to a terminal.

var (
	// ovBoldStyle is a name: the unit id, a reader's file, a section heading.
	ovBoldStyle = theme.Style{Attrs: theme.AttrBold}
	// ovDimStyle is the second voice: the lane, the counts, the hint, and the
	// metadata beside a file.
	ovDimStyle = theme.Style{Attrs: theme.AttrFaint}
	// ovSectionStyle names a block without competing with the rows under it.
	ovSectionStyle = theme.Style{Attrs: theme.AttrBold | theme.AttrFaint}
	// ovSelectedStyle is the row the cursor is on: inverse, so it reads as one
	// bar whatever its text.
	ovSelectedStyle = theme.Style{Attrs: theme.AttrBold | theme.AttrReverse}

	// ovMatchStyle is every other hit on screen: the reader must show why a line
	// matched without hiding the current one. Yellow on black, from the theme's
	// palette.
	ovMatchStyle = theme.Style{Fg: ovBlack, Bg: ovColour(theme.PaletteRGB(220))}
	// ovCurrentMatchStyle is the hit n and N sit on, so a cycle lands somewhere
	// the eye can find.
	ovCurrentMatchStyle = theme.Style{Fg: ovBlack, Bg: ovColour(theme.PaletteRGB(39)), Attrs: theme.AttrBold}

	// ovBlack is the text colour on a match: the highlight is the ground, and
	// black keeps the ratio on the light palette entries.
	ovBlack = theme.RGBColor(0, 0, 0)

	// ovStatusStyles is the unit's state in colour. The entries are the xterm
	// palette numbers the old table named, so the pane reads the same on a 256
	// colour terminal.
	ovStatusStyles = map[string]theme.Style{
		"blocked":  {Fg: ovColour(theme.PaletteRGB(203)), Attrs: theme.AttrBold},
		"failed":   {Fg: ovColour(theme.PaletteRGB(214)), Attrs: theme.AttrBold},
		"working":  {Fg: ovColour(theme.PaletteRGB(42)), Attrs: theme.AttrBold},
		"ready":    {Fg: ovColour(theme.PaletteRGB(220))},
		"waiting":  ovDimStyle,
		"unproven": {Fg: ovColour(theme.PaletteRGB(213))},
		"rejected": {Fg: ovColour(theme.PaletteRGB(203))},
		"done":     {Fg: ovColour(theme.PaletteRGB(71))},
		"canceled": ovDimStyle,
	}

	// ovGlyphs is the box the cards sit in. The theme's rounded border is the
	// shape the cards had, so a border has a single source.
	ovGlyphs = theme.DefaultTheme().Glyphs
)

// ovPaint writes text with one style. An empty style writes the text alone: a
// pane of plain prose must not carry an escape per run, and a line that has
// nothing to say keeps its cells.
func ovPaint(st theme.Style, text string) string {
	if text == "" {
		return ""
	}
	if st == (theme.Style{}) {
		return text
	}
	return st.SGR() + text + "\x1b[0m"
}

// ovColour is a theme colour as a style colour.
func ovColour(c theme.RGB) theme.Color {
	return theme.RGBColor(uint8(c.R), uint8(c.G), uint8(c.B))
}

// ovStatusOf is a unit's state in colour. A state the table does not name is
// plain: the pane shows the word either way.
func ovStatusOf(status string) theme.Style {
	return ovStatusStyles[status]
}

// ovWrapLines wraps s to width and splits it into lines. An empty string is one
// empty line, so a block with nothing to say still keeps its place.
func ovWrapLines(s string, width int) []string {
	return strings.Split(wrap(s, width), "\n")
}

// ovFrame draws the card's box: the theme's rounded border, one cell of padding
// each side, and content exactly width-2 cells wide. width counts the padding
// inside it, which is how the old style sized a card: the box is width+2 cells
// wide and the text column is width-2, so a card keeps the columns it had.
//
// The frame wraps each line to the column too. The pane wraps its text to the
// card's width, and the old style wrapped that result again to its text column;
// a line two cells too wide therefore left its last word on the next row. That
// is the card's reading geometry, quirk included, so it is written here rather
// than at every call site. The rows the pane builds are strings already, so the
// frame pads and wraps by visible cells, never by escapes.
func ovFrame(width int, lines []string) []string {
	column := max(1, width-2)
	bar := strings.Repeat(ovGlyphs.BorderHorizontal, width)
	out := make([]string, 0, len(lines)+2)
	out = append(out, ovGlyphs.BorderTopLeft+bar+ovGlyphs.BorderTopRight)
	for _, line := range lines {
		for _, part := range ovWrapLine(line, column) {
			out = append(out, ovGlyphs.BorderVertical+" "+ovPad(part, column)+" "+ovGlyphs.BorderVertical)
		}
	}
	return append(out, ovGlyphs.BorderBottomLeft+bar+ovGlyphs.BorderBottomRight)
}

// ovWrapLine re-wraps one painted line to column visible cells, breaking at a
// space and keeping every escape with the text it paints. A line that already
// fits is returned as it is, and a line with no space to break at is clipped to
// the column.
func ovWrapLine(line string, column int) []string {
	var out []string
	for {
		if ovCells(line) <= column {
			return append(out, line)
		}
		at, ok := ovBreakAt(line, column)
		if !ok {
			return append(out, tui.ClipVisible(line, column))
		}
		out = append(out, line[:at])
		line = strings.TrimLeft(line[at:], " ")
	}
}

// ovBreakAt is the byte offset of the last space in line whose visible prefix
// fits column, and false when there is no such space.
func ovBreakAt(line string, column int) (int, bool) {
	at, width := -1, 0
	for i := 0; i < len(line); {
		if n := tui.EscapeLen(line[i:]); n > 0 {
			i += n
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		if r == ' ' && width <= column {
			at = i
		}
		width += cells.Cells(string(r))
		if width > column && at < 0 {
			return -1, false
		}
		i += size
	}
	return at, at >= 0
}

// ovPad fills a painted line on the right to width visible cells. A line that
// already fills the box is left alone: the frame clips none of it.
func ovPad(line string, width int) string {
	if n := width - ovCells(line); n > 0 {
		return line + strings.Repeat(" ", n)
	}
	return line
}

// ovPlace centres a card in a width by height region and returns the lines as
// one string, the blank rows included. The frame clamp trims whatever the
// region cannot hold; a short card sits in the middle of what is left.
func ovPlace(lines []string, width, height int) string {
	if len(lines) == 0 {
		return ""
	}
	left := max(0, (width-ovCells(lines[0]))/2)
	top := max(0, (height-len(lines))/2)
	out := make([]string, 0, max(height, len(lines)))
	pad := strings.Repeat(" ", left)
	for i := 0; i < top; i++ {
		out = append(out, "")
	}
	for _, line := range lines {
		out = append(out, pad+line)
	}
	for len(out) < height {
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}

// ovCells is a painted line's visible width. The pane measures its own lines
// to pad them, so it must count what the terminal shows, not the escapes.
func ovCells(line string) int {
	return cells.Cells(ovPlain(line))
}

// ovPlain is a painted line without its escapes. It walks the same sequences
// tui.EscapeLen finds, so the reader's search and the frame's padding both read the
// text and never a colour parameter.
func ovPlain(line string) string {
	if !strings.ContainsRune(line, 0x1b) {
		return line
	}
	var b strings.Builder
	for i := 0; i < len(line); {
		if n := tui.EscapeLen(line[i:]); n > 0 {
			i += n
			continue
		}
		b.WriteByte(line[i])
		i++
	}
	return b.String()
}

// File is one file a unit keeps: what the overlay lists and what a page
// renders. Size and Mod are zero when the file is missing.
type File struct {
	Path  string
	Label string
	Size  int64
	Mod   time.Time
	Err   string
}

// artifacts is the detail overlay's view of one unit's files.
func (m viewModel) artifacts(u plan.UnitRow) []File {
	return UnitArtifacts(m.state, m.statePath, u.ID)
}

// UnitArtifacts resolves the files a unit keeps: the ones attached by hand,
// then the brief and report a dispatch writes under the encounter directory,
// which is the plan's own .dungeon/ so they live as long as the plan does.
func UnitArtifacts(st plan.State, statePath, unit string) []File {
	var out []File
	seen := map[string]bool{}

	dir := filepath.Dir(statePath)
	// A label is the shortest name that is unambiguous on screen: relative to
	// the state directory when the file lives there, else to home.
	label := func(path string) string {
		if rel, err := filepath.Rel(dir, path); err == nil && !strings.HasPrefix(rel, "..") {
			return rel
		}
		if home, err := os.UserHomeDir(); err == nil {
			if rel, err := filepath.Rel(home, path); err == nil && !strings.HasPrefix(rel, "..") {
				return "~/" + rel
			}
		}
		return path
	}

	add := func(path string) {
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		a := File{Path: path, Label: label(path)}
		if info, err := os.Stat(path); err != nil {
			a.Err = "missing"
		} else if info.IsDir() {
			a.Err = "directory"
		} else {
			a.Size, a.Mod = info.Size(), info.ModTime()
		}
		out = append(out, a)
	}

	if us, ok := st.Units[unit]; ok {
		for _, f := range us.Files {
			add(f)
		}
	}
	add(filepath.Join(dir, "briefs", unit+".md"))
	add(filepath.Join(dir, "reports", unit+".md"))
	return out
}

func (m viewModel) detailOverlay() string {
	u, ok := m.cardRow()
	if !ok {
		return ovPaint(ovDimStyle, "no units")
	}
	inner := max(20, min(m.width-6, 110))
	var lines []string
	lines = append(lines, m.detailHead(u, inner)...)
	lines = append(lines, m.detailFiles(u, inner)...)
	lines = append(lines, m.detailHistory(u, inner)...)
	// The card closes on one empty row: the pane built its body as text ending
	// in a newline, so the box has always held that last row.
	lines = append(lines, "")

	back := "d close"
	if m.cardID != "" {
		back = "esc back"
	}
	box := ovFrame(inner, lines)
	hint := ovPaint(ovDimStyle, "j/k file · enter read · "+back)
	return ovPlace(box, m.width, max(4, m.height-5)) + "\n" + hint
}

// detailHead is the card's opening: the unit as a name and a state, its goal,
// the counts it waits on, and its note.
func (m viewModel) detailHead(u plan.UnitRow, inner int) []string {
	var lines []string
	lines = append(lines,
		ovPaint(ovBoldStyle, u.ID)+"  "+ovPaint(ovStatusOf(u.Status), u.Status)+
			ovPaint(ovDimStyle, fmt.Sprintf("  %s %s", u.Role, u.Minion)),
		"")
	lines = append(lines, ovWrapLines(u.Goal, inner)...)
	lines = append(lines, "")

	deps := fmt.Sprintf("deps %d/%d", u.DepsDone, u.DepsTotal)
	if len(u.WaitsOn) > 0 {
		deps += " · waits " + strings.Join(u.WaitsOn, " ")
	}
	if u.Pane != "" {
		deps += " · pane " + u.Pane
		if u.Agent != "" {
			deps += " (" + u.Agent + ")"
		}
	}
	lines = append(lines, ovPaint(ovDimStyle, cells.Truncate(deps, inner)))
	if u.Note != "" {
		lines = append(lines, ovWrapLines("note: "+u.Note, inner)...)
	}
	return lines
}

// detailFiles is the link and the files the unit keeps, with the cursor row
// drawn as one inverse bar.
func (m viewModel) detailFiles(u plan.UnitRow, inner int) []string {
	var lines []string
	files := m.artifacts(u)
	if u.Link != "" {
		lines = append(lines, "", ovPaint(ovSectionStyle, "LINK"), cells.Truncate(u.Link, inner))
	}
	lines = append(lines, "", ovPaint(ovSectionStyle, fmt.Sprintf("FILES %d", len(files))))
	for i, a := range files {
		lines = append(lines, m.detailFileRow(i, a, inner))
	}
	if len(files) == 0 {
		lines = append(lines, ovPaint(ovDimStyle, "none. attach one with: dm plan attach "+u.ID+" <path>"))
	}
	return lines
}

// detailFileRow is one file line: the cursor mark, the label, and the size and
// age or the reason the file is not there.
func (m viewModel) detailFileRow(i int, a File, inner int) string {
	mark := " "
	if i == m.artIdx {
		mark = "▸"
	}
	meta := a.Err
	if meta == "" {
		meta = fmt.Sprintf("%s  %s", humanSize(a.Size), cells.Age(a.Mod.UTC().Format(time.RFC3339)))
	}
	label := fmt.Sprintf("%s %s", mark, a.Label)
	line := label + "  " + meta
	switch {
	case i == m.artIdx:
		// The cursor's row is one inverse bar: the metadata loses its own
		// weight so the ground holds the whole line.
		return ovPaint(ovSelectedStyle, cells.Truncate(line, inner))
	case ovCells(line) <= inner:
		return label + "  " + ovPaint(ovDimStyle, meta)
	default:
		return cells.Truncate(line, inner)
	}
}

// detailHistory is the last few status changes, oldest first, wrapped.
func (m viewModel) detailHistory(u plan.UnitRow, inner int) []string {
	us, ok := m.state.Units[u.ID]
	if !ok || len(us.History) == 0 {
		return nil
	}
	lines := []string{"", ovPaint(ovSectionStyle, "HISTORY")}
	start := max(0, len(us.History)-5)
	for _, c := range us.History[start:] {
		when := c.At
		if t, err := time.Parse(time.RFC3339, c.At); err == nil {
			when = t.Local().Format("15:04")
		}
		line := fmt.Sprintf("%s %s → %s", when, tui.OrDash(c.From), c.To)
		if c.Note != "" {
			line += "  " + c.Note
		}
		for _, wrapped := range ovWrapLines(line, inner) {
			lines = append(lines, ovPaint(ovDimStyle, wrapped))
		}
	}
	return lines
}

func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1fk", float64(n)/1024)
	}
	return fmt.Sprintf("%.1fM", float64(n)/(1024*1024))
}
