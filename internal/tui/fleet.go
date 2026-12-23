package tui

// The fleet table vocabulary: segment runs, status colours, boxes, the row
// wrapper, the action-box row, and the small text rules the plan fleet
// (internal/planview) and the dev fleet (internal/devview) share. It names no
// plan and no dev fact.

import (
	"strings"
	"time"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/theme"
)

// FleetTheme is the palette every run carries: the theme's, so a theme file
// restyles the table with the rail and the client.
var FleetTheme = theme.DefaultTheme()

// Every run carries a foreground and a ground: segment.Write paints both, so a
// run that named neither would inherit whatever the last one left.

// FleetPlain is a run of ordinary table text on the rail ground.
func FleetPlain(text string) segment.Seg {
	return segment.Seg{Text: text, FG: FleetTheme.Palette.RailText, BG: FleetTheme.Palette.RailBG}
}

// FleetDim is a quiet run: a second line, a footer, and the columns a row is not
// pointing at.
func FleetDim(text string) segment.Seg {
	return segment.Seg{Text: text, FG: FleetTheme.Palette.RailDim, BG: FleetTheme.Palette.RailBG}
}

// FleetBold is a heading run.
func FleetBold(text string) segment.Seg {
	return segment.Seg{Text: text, FG: FleetTheme.Palette.RailText, BG: FleetTheme.Palette.RailBG, Bold: true}
}

// FleetSection is the section chip and the PREVIEW head: bold and quiet, so it
// names a group without competing with the rows under it.
func FleetSection(text string) segment.Seg {
	return segment.Seg{Text: text, FG: FleetTheme.Palette.RailHeader, BG: FleetTheme.Palette.RailBG, Bold: true}
}

// FleetSelected is the row under the cursor: the theme's focus ground, which is
// the rail's own selected-row idiom. segment has no reverse attribute.
func FleetSelected(text string) segment.Seg {
	return segment.Seg{Text: text, FG: FleetTheme.Palette.RailText, BG: FleetTheme.Palette.RailFocusBG, Bold: true}
}

// fleetStatusRGB maps a unit status to the colour its cell paints, from the
// theme's own state colours and accents. The families stay the ones the old
// 256-colour styles used: live amber, ready cyan, blocked red, failed orange,
// done green, unproven violet, and quiet dim for a unit with nothing to say.
func fleetStatusRGB(status string) theme.RGB {
	states := FleetTheme.States
	switch status {
	case "working":
		return states["working"].Colour
	case "ready":
		return states["idle"].Colour
	case "blocked", "unreadable", "rejected":
		return states["blocked"].Colour
	case "failed":
		return FleetTheme.Accents[4]
	case "done":
		return states["done"].Colour
	case "unproven":
		return FleetTheme.Accents[2]
	case "waiting", "canceled":
		return FleetTheme.Palette.RailDim
	}
	// planned, and any status the view does not know, read as ordinary text:
	// the old table had no style for them either.
	return FleetTheme.Palette.RailText
}

// fleetStatusBold is the weight the old styles gave a live or failed status.
func fleetStatusBold(status string) bool {
	switch status {
	case "working", "blocked", "failed", "unreadable", "rejected":
		return true
	}
	return false
}

// FleetStatus paints a status cell: its colour and weight name the band, on the
// rail ground the table uses.
func FleetStatus(status, text string) segment.Seg {
	return segment.Seg{
		Text: text,
		FG:   fleetStatusRGB(status),
		BG:   FleetTheme.Palette.RailBG,
		Bold: fleetStatusBold(status),
	}
}

// fleetRule is the full-width rule under the header and above the footer.

// FleetAction is one row of a fleet's action box: the key that runs it and the
// label the box paints. Both fleet views offer a box of these.
type FleetAction struct {
	Key   string
	Label string
}

// FleetSpread puts left and right on one row, right flush against the width,
// with one cell between them when they would otherwise touch.
func FleetSpread(left, right []segment.Seg, width int) []segment.Seg {
	gap := width - segment.SegCells(left) - segment.SegCells(right)
	gap = max(gap, 1)
	out := append(append([]segment.Seg{}, left...), FleetPlain(strings.Repeat(" ", gap)))
	return append(out, right...)
}

// FleetWindow keeps the cursor visible in a fixed number of rows.
func FleetWindow(rows [][]segment.Seg, cursor, n int) [][]segment.Seg {
	if len(rows) <= n {
		return rows
	}
	start := cursor - n/2
	if start < 0 {
		start = 0
	}
	if start+n > len(rows) {
		start = len(rows) - n
	}
	return rows[start : start+n]
}

// FleetBox draws a border round content that is inner cells wide, one cell of
// padding each side. A content row longer than inner is clipped and a shorter
// one is padded, so every row of the box is the same width.
func FleetBox(rows [][]segment.Seg, inner int, border theme.RGB) [][]segment.Seg {
	edge := func(text string) segment.Seg {
		return segment.Seg{Text: text, FG: border, BG: FleetTheme.Palette.RailBG}
	}
	run := func(n int) segment.Seg {
		return segment.Seg{Text: strings.Repeat(FleetTheme.Glyphs.BorderHorizontal, max(0, n)), FG: border, BG: FleetTheme.Palette.RailBG}
	}
	out := make([][]segment.Seg, 0, len(rows)+2)
	out = append(out, []segment.Seg{
		edge(FleetTheme.Glyphs.BorderTopLeft),
		run(inner + 2),
		edge(FleetTheme.Glyphs.BorderTopRight),
	})
	for _, row := range rows {
		row = segment.ClipSegs(row, inner)
		if pad := inner - segment.SegCells(row); pad > 0 {
			row = append(row, FleetPlain(strings.Repeat(" ", pad)))
		}
		line := []segment.Seg{edge(FleetTheme.Glyphs.BorderVertical), FleetPlain(" ")}
		line = append(append(line, row...), FleetPlain(" "), edge(FleetTheme.Glyphs.BorderVertical))
		out = append(out, line)
	}
	out = append(out, []segment.Seg{
		edge(FleetTheme.Glyphs.BorderBottomLeft),
		run(inner + 2),
		edge(FleetTheme.Glyphs.BorderBottomRight),
	})
	return out
}

// FleetOverlay lays box over the last rows of body, flush right. It replaces the
// covered row whole, as the old overlay did: the box needs its air, and a
// half covered row reads as neither.
func FleetOverlay(body, box [][]segment.Seg, width int) [][]segment.Seg {
	out := append([][]segment.Seg{}, body...)
	pad := max(0, width-FleetMaxCells(box))
	offset := len(out) - len(box)
	for i, line := range box {
		y := offset + i
		if y < 0 || y >= len(out) {
			continue
		}
		row := []segment.Seg{FleetPlain(strings.Repeat(" ", pad))}
		out[y] = append(row, line...)
	}
	return out
}

// FleetMaxCells is the widest row of a block, in cells.
func FleetMaxCells(rows [][]segment.Seg) int {
	w := 0
	for _, row := range rows {
		w = max(w, segment.SegCells(row))
	}
	return w
}

// FleetRow is one row of the frame. Runs are what the fleet paints, on the rail
// ground the table uses; Painted says Text is a row another renderer already
// painted, escapes and all, and the frame must not repaint it. The two never
// mix on a row: a block another renderer painted is a block of its own rows.
type FleetRow struct {
	Runs    []segment.Seg
	Text    string
	Painted bool
}

// FleetRuns wraps rows the table painted, so a block of them can stand in a
// frame that also carries rows handed in already painted.
func FleetRuns(rows [][]segment.Seg) []FleetRow {
	out := make([]FleetRow, len(rows))
	for i, row := range rows {
		out[i] = FleetRow{Runs: row}
	}
	return out
}

// Fit clips the row to width and pads it to it. A row the fleet paints reaches
// the frame edge on the rail ground; a row another renderer painted keeps its
// own SGR and takes plain spaces after it, so no ground is forced on it.
func (r FleetRow) Fit(width int) FleetRow {
	if r.Painted {
		r.Text = PadVisible(ClipVisible(r.Text, width), width)
		return r
	}
	r.Runs = segment.ClipSegs(r.Runs, width)
	if pad := width - segment.SegCells(r.Runs); pad > 0 {
		r.Runs = append(r.Runs, FleetPlain(strings.Repeat(" ", pad)))
	}
	return r
}

// Write hands the row to the screen: a painted row goes in as it was painted, a
// table row as runs the screen paints.
func (r FleetRow) Write(s *Screen, y int) {
	if r.Painted {
		s.Raw(0, y, r.Text)
		return
	}
	s.Row(0, y, r.Runs)
}

// FleetAge is how long ago t was, in the short form the fleet rows print.
func FleetAge(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return cells.Age(t.UTC().Format(time.RFC3339))
}

// OrDash is s, or a dash when s is empty: an absent field still reads as a
// column.
func OrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
