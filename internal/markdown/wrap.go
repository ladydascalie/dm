package markdown

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"dm/internal/cells"
)

// tabStop is the column a tab advances to. The package never hands a tab to
// the terminal, so the stop is its own: four cells, the same as the rest of
// the chrome.
const tabStop = 4

// isControl reports whether r is a byte no row may carry: the C0 controls,
// DEL, and the C1 block, which carries the eight-bit twins of ESC.
func isControl(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

// sanitize drops every control byte and turns a tab into the spaces up to the
// next stop, so a painted row can never move a cursor. col is the column the
// text starts at, so a tab lands where the row will see it.
func sanitize(text string, col int) string {
	clean := true
	for _, r := range text {
		if isControl(r) {
			clean = false
			break
		}
	}
	if clean {
		return text
	}
	var b strings.Builder
	b.Grow(len(text) + tabStop)
	start := 0
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		if !isControl(r) {
			i += n
			continue
		}
		b.WriteString(text[start:i])
		col += cells.Cells(text[start:i])
		if r == '\t' {
			pad := tabStop - col%tabStop
			b.WriteString(strings.Repeat(" ", pad))
			col += pad
		}
		i += n
		start = i
	}
	b.WriteString(text[start:])
	return b.String()
}

// emit lays spans on as many rows as they need, at most r.width cells each.
// marker is laid on the first row only and hang is the cells every later row
// is indented past it, so a list item's text lines up under itself.
func (r *render) emit(spans []Span, e env, marker string, hang int) {
	first := r.prefix(e, 0, marker)
	next := r.prefix(e, hang, "")
	text, ranges := r.flatten(spans, spansCells(first))
	cuts := wrapCuts(text, r.width-spansCells(first), r.width-spansCells(next))
	if len(cuts) == 0 {
		// An empty paragraph still paints its marker, so an empty list item
		// does not vanish.
		if len(first) > 0 {
			r.rows = append(r.rows, first)
		}
		return
	}
	for i, c := range cuts {
		pre := first
		if i > 0 {
			pre = next
		}
		row := cloneSpans(pre)
		row = append(row, sliceSpans(text, ranges, c.start, c.end)...)
		r.rows = append(r.rows, row)
	}
}

// prefix is the paint that opens a row: the quote marks, the list indent, and
// the marker. It never takes more than width-1 cells, so the row always has a
// cell left for text and can never stand wider than the width. No prefix span
// has a rune of its own: the quote marks and the marker are painted, not
// copied.
func (r *render) prefix(e env, extra int, marker string) []Span {
	var out []Span
	if e.quote > 0 {
		out = append(out, Span{Text: strings.Repeat("│ ", e.quote), Role: Quote, Src: noSrc})
	}
	if gap := e.indent + extra; gap > 0 {
		out = append(out, Span{Text: strings.Repeat(" ", gap), Role: Text, Src: noSrc})
	}
	if marker != "" {
		out = append(out, Span{Text: marker, Role: Bullet, Src: noSrc})
	}
	return fitSpans(out, r.width-1)
}

// cut is a byte range in a flattened line.
type cut struct {
	start int
	end   int
}

// wrapCuts breaks text into rows: the first at most firstBudget cells wide,
// the rest at most restBudget. A break lands at a space where it can and by
// cells where a word is wider than the row.
func wrapCuts(text string, firstBudget, restBudget int) []cut {
	if text == "" {
		return nil
	}
	if firstBudget < 1 {
		firstBudget = 1
	}
	if restBudget < 1 {
		restBudget = 1
	}
	var cuts []cut
	start, budget := 0, firstBudget
	for start < len(text) {
		rest := text[start:]
		if cells.Cells(rest) <= budget {
			if end := trimSpaceEnd(text, start, len(text)); end > start {
				cuts = append(cuts, cut{start, end})
			}
			break
		}
		n := len(cells.Clip(rest, budget))
		if n == 0 {
			first, _ := cells.FirstCluster(rest)
			n = len(first)
		}
		end, next := start+n, start+n
		if j := strings.LastIndex(rest[:n], " "); j > 0 {
			end, next = start+j, start+j
		}
		if end = trimSpaceEnd(text, start, end); end > start {
			cuts = append(cuts, cut{start, end})
		}
		for next < len(text) && text[next] == ' ' {
			next++
		}
		start = next
		budget = restBudget
	}
	return cuts
}

// trimSpaceEnd walks end back over the spaces a break consumed.
func trimSpaceEnd(text string, start, end int) int {
	for end > start && text[end-1] == ' ' {
		end--
	}
	return end
}

// codeChunk is one row a code line was broken into: its painted text, the byte
// offset in the line its own body starts at, and whether a hanging indent
// opens it.
type codeChunk struct {
	text string
	at   int
	hang bool
}

// codeRows breaks one code line into rows at most width cells wide. A break is
// by cells, never at a space: indentation is the code's meaning. Every row
// after the first keeps the line's leading indentation.
func codeRows(line string, width int) []codeChunk {
	indent := line[:len(line)-len(strings.TrimLeft(line, " "))]
	ind := cells.Cells(indent)
	if ind >= width {
		indent, ind = "", 0
	}
	var rows []codeChunk
	for start := 0; start < len(line); {
		prefix, budget := "", width
		if len(rows) > 0 {
			prefix, budget = indent, width-ind
		}
		if budget < 1 {
			prefix, budget = "", width
		}
		rest := line[start:]
		if cells.Cells(rest) <= budget {
			rows = append(rows, codeChunk{text: prefix + rest, at: start, hang: prefix != ""})
			break
		}
		n := len(cells.Clip(rest, budget))
		if n == 0 {
			first, _ := cells.FirstCluster(rest)
			n = len(first)
		}
		rows = append(rows, codeChunk{text: prefix + rest[:n], at: start, hang: prefix != ""})
		start += n
	}
	return rows
}

// spanRange is where one span's text sits in a flattened line, the source byte
// its first rune came from, and whether that text is the source's own bytes
// from there on. A span that is not its own source bytes, such as a table cell
// padded or elided, names its first rune and nothing after it.
type spanRange struct {
	start int
	end   int
	role  Role
	src   int
	exact bool
}

// flatten joins spans into one string, sanitizes it, and remembers where each
// role sits so a wrapped row can be cut back into spans. col is the column the
// line starts at, for tab expansion. A span sanitize rewrote takes -1: its
// painted runes no longer map one to one onto the source bytes.
func (r *render) flatten(spans []Span, col int) (string, []spanRange) {
	var b strings.Builder
	var out []spanRange
	for _, s := range spans {
		text := sanitize(s.Text, col)
		if text == "" {
			continue
		}
		src := s.Src
		if text != s.Text {
			src = noSrc
		}
		start := b.Len()
		b.WriteString(text)
		exact := src != noSrc && src+len(text) <= len(r.src) &&
			bytes.Equal(r.src[src:src+len(text)], []byte(text))
		out = append(out, spanRange{start: start, end: b.Len(), role: s.Role, src: src, exact: exact})
		col += cells.Cells(text)
	}
	return b.String(), out
}

// sliceSpans cuts the spans of text down to the byte range start..end. A piece
// that opens inside a span starts on a later rune, so its offset moves by the
// bytes the cut consumed inside that span; a span whose text is not the
// source's own bytes cannot say which rune that is, so a later piece takes -1.
// Neighbours of one role merge here, once no later cut needs to know which rune
// inside them a row opened on.
func sliceSpans(text string, ranges []spanRange, start, end int) []Span {
	var out []Span
	for _, rg := range ranges {
		from, to := max(rg.start, start), min(rg.end, end)
		if from >= to {
			continue
		}
		src := noSrc
		if rg.src != noSrc && (from == rg.start || rg.exact) {
			src = rg.src + (from - rg.start)
		}
		paint(&out, Span{Text: text[from:to], Role: rg.role, Src: src})
	}
	return out
}

// paint appends s and merges it into a neighbour of the same role, so a caller
// paints one run. A merged run keeps the offset of the span that opens it,
// because that span holds its first rune.
func paint(out *[]Span, s Span) {
	if s.Text == "" {
		return
	}
	if n := len(*out); n > 0 && (*out)[n-1].Role == s.Role {
		(*out)[n-1].Text += s.Text
		return
	}
	*out = append(*out, s)
}

// spansCells is the painted width of a span set.
func spansCells(spans []Span) int {
	n := 0
	for _, s := range spans {
		n += cells.Cells(s.Text)
	}
	return n
}

// cloneSpans copies a prefix so a row may append to it without touching the
// prefix the next row shares.
func cloneSpans(spans []Span) []Span {
	return append([]Span(nil), spans...)
}

// fitSpans clips a span set to budget cells, whole clusters only.
func fitSpans(spans []Span, budget int) []Span {
	if budget <= 0 {
		return nil
	}
	var out []Span
	for _, s := range spans {
		if budget <= 0 {
			break
		}
		text := cells.Clip(s.Text, budget)
		if text == "" {
			if s.Text != "" {
				break
			}
			continue
		}
		budget -= cells.Cells(text)
		out = append(out, Span{Text: text, Role: s.Role, Src: s.Src})
	}
	return out
}
