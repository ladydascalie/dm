package planview

import (
	"dm/internal/cells"
	"dm/internal/plan"
	"dm/internal/tui"
	"io"
	"strings"

	"github.com/cli/browser"
)

// OpenURL hands the url to the desktop through cli/browser, which knows the
// opener on linux, macOS and Windows. The view never fetches anything itself:
// the browser is the right place for a pull request.
func OpenURL(raw string) error {
	if _, err := plan.CheckLink(raw); err != nil {
		return err
	}
	return browser.OpenURL(raw)
}

// LinkMark is the row's hint that a unit has a link, without moving any column
// that another row depends on.
func LinkMark(u plan.UnitRow) string {
	if u.Link != "" {
		return "↗ "
	}
	return ""
}

// PromptMark is the row's hint that the unit was marked working with a prompt
// that was never confirmed. It is a mark, not a verdict: the status column
// keeps its word and the row keeps its section.
func PromptMark(u plan.UnitRow) string {
	if u.PromptPending {
		return plan.PromptPendingMark + "  "
	}
	return ""
}

// The view composes rows of styled text and one border vocabulary. The library
// this renderer used to draw with did three things for it: measure a line, draw
// a rounded box, and centre a block. They are row decoration, so they are
// written here as rows and cells, not as styles.

// displayWidth is how many cells s paints: its text, never its escapes.
func displayWidth(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if k := escapeLen(s[i:]); k > 0 {
			i += k
			continue
		}
		t := s[i:]
		j := strings.IndexByte(t, 0x1b)
		if j < 0 {
			j = len(t)
		}
		n += cells.Cells(t[:j])
		i += j
	}
	return n
}

// clipVisible keeps the first budget cells of s and every escape it passes, so
// a clipped line keeps the colours it had before the cut.
func clipVisible(s string, budget int) string {
	if budget <= 0 {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if k := escapeLen(s[i:]); k > 0 {
			b.WriteString(s[i : i+k])
			i += k
			continue
		}
		t := s[i:]
		j := strings.IndexByte(t, 0x1b)
		if j < 0 {
			j = len(t)
		}
		part := t[:j]
		if cells.Cells(part) > budget {
			b.WriteString(cells.Clip(part, budget))
			break
		}
		b.WriteString(part)
		budget -= cells.Cells(part)
		if budget <= 0 {
			break
		}
		i += j
	}
	return b.String()
}

// padVisible pads s to n cells with spaces. A line already at or past n cells is
// returned as it is.
func padVisible(s string, n int) string {
	if w := displayWidth(s); w < n {
		return s + strings.Repeat(" ", n-w)
	}
	return s
}

// box frames content with a rounded border and one cell of padding on each
// side. interior is the width inside the border, padding included: zero means
// as wide as the content needs. border paints the glyphs; the zero style leaves
// them in the terminal's own colours.
func box(content string, interior int, border viewStyle) string {
	lines := strings.Split(content, "\n")
	if interior <= 0 {
		widest := 0
		for _, l := range lines {
			widest = max(widest, displayWidth(l))
		}
		interior = widest + 2
	}
	inner := max(0, interior-2)
	rule := strings.Repeat("─", max(0, interior))
	var b strings.Builder
	b.WriteString(border.Render("╭"+rule+"╮") + "\n")
	for _, l := range lines {
		b.WriteString(border.Render("│") + " " + padVisible(clipVisible(l, inner), inner) + " " + border.Render("│") + "\n")
	}
	b.WriteString(border.Render("╰" + rule + "╯"))
	return b.String()
}

// centerBlock centres a block in a width by height box of cells: the
// whole-block offsets are split, the remainder goes below and right.
func centerBlock(block string, width, height int) string {
	lines := strings.Split(block, "\n")
	if w := width; w > 0 {
		for i, l := range lines {
			if gap := w - displayWidth(l); gap > 0 {
				lines[i] = strings.Repeat(" ", gap/2) + l
			}
		}
	}
	if gap := (height - len(lines)) / 2; gap > 0 {
		top := make([]string, gap)
		lines = append(top, lines...)
	}
	return strings.Join(lines, "\n")
}

// padLines pads or trims a block to exactly n lines.
func padLines(block string, n int) string {
	lines := strings.Split(block, "\n")
	for len(lines) < n {
		lines = append(lines, "")
	}
	return strings.Join(lines[:min(len(lines), max(0, n))], "\n")
}

// frameLines is the frame the view draws, one line per row: what a terminal
// shows, and what --once prints.
func frameLines(m viewModel) []string {
	return strings.Split(m.compose(), "\n")
}

// render is the frame as text: the composition, clamped to the model's geometry,
// stripped of its styles and padded to the last column. A caller with no
// terminal gets the frame the terminal shows without the cells that paint it:
// the --once frame, a test, a cast. The loop writes screen() instead, which
// keeps every span.
//
// The pad is not decoration. Every row of a full repaint is as wide as the frame,
// so a row that got shorter cannot leave its old tail on screen, and the
// one-shot frame keeps the trailing padding every row has had since the view was
// first printed.
func (m viewModel) render() string {
	lines := frameLines(m)
	if m.height > 0 && len(lines) > m.height {
		lines = lines[:m.height]
	}
	for i, line := range lines {
		if m.width > 0 {
			line = clipVisible(line, m.width)
		}
		lines[i] = padVisible(tui.StripStyles(line), m.width)
	}
	return strings.Join(lines, "\n")
}

// screen builds the frame at the model's geometry. Every line of the composition
// becomes one row of the runtime's Screen, which clips it to the frame and
// writes it. A row is one run of already painted text: the view's spans carry
// their own SGR, so the row starts with a reset and the terminal's own colours
// stay in charge of the text between them.
func screen(m viewModel) *tui.Screen {
	f := tui.NewScreen(max(1, m.width), max(1, m.height))
	for y, line := range frameLines(m) {
		if y >= f.Rows {
			break
		}
		f.Raw(0, y, "\x1b[0m"+line)
	}
	return f
}

// WriteFrame draws one frame to w in one write. The caller owns Enter and
// Leave: a loop writes those once, not per frame.
func WriteFrame(m viewModel, w io.Writer) error {
	return screen(m).Paint(w)
}
