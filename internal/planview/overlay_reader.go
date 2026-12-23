package planview

import (
	"dm/internal/theme"
	"dm/internal/tui"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// readerDisplay is what the reader draws: rendered markdown when the file was
// rendered at this width, else the source lines. Nothing here renders.
func (m viewModel) readerDisplay() []string {
	if len(m.readerRendered) > 0 {
		return m.readerRendered
	}
	return m.readerLines
}

// renderReader turns the source into display lines once, when the file is
// opened and again only when the pane's width changes. Rendering in the frame
// path made every keystroke pay for a full markdown parse.
func (m *viewModel) renderReader() {
	m.readerRendered = nil
	if !isMarkdown(m.reader) || len(m.readerLines) == 0 || len(m.readerLines) > 2000 {
		m.readerWidth = 0
		return
	}
	width := max(40, m.width-8)
	if width == m.readerWidth && len(m.readerRendered) > 0 {
		return
	}
	m.readerRendered = renderMarkdown(strings.Join(m.readerLines, "\n"), width)
	m.readerWidth = width
}

func (m viewModel) readerView() string {
	inner := max(20, m.width-6)
	rows := max(3, m.height-8)
	lines := m.readerDisplay()
	body := []string{ovPaint(ovDimStyle, "empty file")}
	if len(lines) > 0 {
		end := min(len(lines), m.readerTop+rows)
		body = m.paintedLines(lines, end)
	}
	title := fmt.Sprintf("%s  %d lines", filepath.Base(m.reader), len(lines))
	box := append([]string{ovPaint(ovBoldStyle, title)}, body...)
	for len(box) < rows {
		box = append(box, "")
	}
	return ovPlace(ovFrame(inner, box), m.width, max(4, m.height-5)) + "\n" +
		ovPaint(ovDimStyle, m.readerHint())
}

// readerHint is the reader footer. The search prompt takes it over while the
// operator types, and the match count stays after enter so n and N make sense.
func (m viewModel) readerHint() string {
	count := "no match"
	if len(m.matches) > 0 {
		count = fmt.Sprintf("%d/%d", m.matchIdx+1, len(m.matches))
	}
	switch {
	case m.searching:
		return "/" + m.query + "▏  " + count + " · enter keep · esc cancel"
	case m.query != "":
		return "/" + m.query + "  " + count + " · n next · N prev · esc back"
	}
	return "j/k scroll · esc back · d close"
}

// paintedLines is the visible slice of the reader, with the search painted in.
// A hit is painted on the display line the matches point at, so what the
// operator scrolls to and what lights up are the same line.
func (m viewModel) paintedLines(lines []string, end int) []string {
	out := append([]string(nil), lines[m.readerTop:end]...)
	if m.query == "" || len(m.matches) == 0 {
		return out
	}
	current := -1
	if m.matchIdx >= 0 && m.matchIdx < len(m.matches) {
		current = m.matches[m.matchIdx]
	}
	for i := range out {
		line := m.readerTop + i
		if !holdsLine(m.matches, line) {
			continue
		}
		style := ovMatchStyle
		if line == current {
			style = ovCurrentMatchStyle
		}
		out[i] = highlightANSI(out[i], m.query, style)
	}
	return out
}

// holdsLine reports whether line is one of the sorted match lines.
func holdsLine(matches []int, line int) bool {
	i := sort.SearchInts(matches, line)
	return i < len(matches) && matches[i] == line
}

// highlightANSI paints every case-insensitive occurrence of query in style. It
// matches the visible text only: an escape sequence is never a hit, so a query
// such as "m" cannot land inside a colour code.
func highlightANSI(line, query string, style theme.Style) string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return line
	}
	// plain is the visible text and at maps each of its bytes to the byte it
	// starts at in line, escapes included.
	var plain strings.Builder
	var at []int
	for i := 0; i < len(line); {
		if n := tui.EscapeLen(line[i:]); n > 0 {
			i += n
			continue
		}
		at = append(at, i)
		plain.WriteByte(line[i])
		i++
	}
	vis := plain.String()
	lower := strings.ToLower(vis)
	if len(lower) != len(vis) {
		// Case folding changed the byte count, so offsets no longer map. Leave
		// the line alone rather than paint the wrong span.
		return line
	}
	var b strings.Builder
	from, prev := 0, 0
	for {
		j := strings.Index(lower[from:], q)
		if j < 0 {
			break
		}
		start, finish := from+j, from+j+len(q)
		rawStart := at[start]
		rawEnd := len(line)
		if finish < len(at) {
			rawEnd = at[finish]
		}
		b.WriteString(line[prev:rawStart])
		b.WriteString(ovPaint(style, vis[start:finish]))
		prev = rawEnd
		from = finish
	}
	if prev == 0 {
		return line
	}
	b.WriteString(line[prev:])
	return b.String()
}

// readerMatches lists the display lines holding the query, case folded. The
// display is what the operator sees, so a hit is a line on screen, not a source
// line: the rendered line numbers are the ones the reader scrolls by.
func readerMatches(lines []string, query string) []int {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var out []int
	for i, line := range lines {
		if strings.Contains(strings.ToLower(ovPlain(line)), q) {
			out = append(out, i)
		}
	}
	return out
}

// searchReader recomputes the matches and jumps to the first one at or after
// the line the search started on, so refining a query keeps its place in the
// file instead of snapping back to the top.
func (m *viewModel) searchReader() {
	m.matches = readerMatches(m.readerDisplay(), m.query)
	if len(m.matches) == 0 {
		m.matchIdx = 0
		return
	}
	m.matchIdx = 0
	for i, line := range m.matches {
		if line >= m.searchTop {
			m.matchIdx = i
			break
		}
	}
	m.readerTop = m.matches[m.matchIdx]
}

// jumpMatch moves to a match and wraps at either end.
func (m *viewModel) jumpMatch(i int) {
	if len(m.matches) == 0 {
		return
	}
	n := len(m.matches)
	m.matchIdx = ((i % n) + n) % n
	m.readerTop = m.matches[m.matchIdx]
}

// reflowSearch re-finds the query after a re-render, which changes the display
// lines the matches point into. The match index survives.
func (m *viewModel) reflowSearch() {
	if m.query == "" {
		return
	}
	m.matches = readerMatches(m.readerDisplay(), m.query)
	m.jumpMatch(m.matchIdx)
}

// searchKey drives the reader's search prompt. Typing refines the query and
// previews the first hit; enter keeps it, esc puts the reader back where the
// search started.
func (m *viewModel) searchKey(key string) {
	switch key {
	case "esc":
		m.searching = false
		m.query, m.matches, m.matchIdx = "", nil, 0
		m.readerTop = m.searchTop
	case "enter":
		m.searching = false
		if len(m.matches) == 0 && m.query != "" {
			m.notice = "no match for " + m.query
		}
	case "ctrl+u":
		m.query, m.matches, m.matchIdx = "", nil, 0
		m.readerTop = m.searchTop
	case "backspace":
		if r := []rune(m.query); len(r) > 0 {
			m.query = string(r[:len(r)-1])
			m.searchReader()
		}
	default:
		if len([]rune(key)) == 1 {
			m.query += key
			m.searchReader()
		}
	}
}
