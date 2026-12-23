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

// HasControl reports whether text holds anything Sanitize would change.
func HasControl(text string) bool {
	for _, r := range text {
		if isControl(r) {
			return true
		}
	}
	return false
}

// Sanitize drops every control byte and turns a tab into the spaces up to the
// next stop, so a painted row can never move a cursor. col is the column the
// text starts at, so a tab lands where the row will see it.
func Sanitize(text string, col int) string {
	if !HasControl(text) {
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

// codeChunk is one row a code line was broken into: the indent the renderer
// opens a continuation with, the painted code bytes the row carries, and the
// byte offset in the painted line those bytes start at.
//
// The indent is the renderer's own, laid on so a continuation starts where the
// code does, so it names no source rune. The code beside it is the line's own
// bytes, so it names the byte the row resumes at.
type codeChunk struct {
	indent string
	body   string
	at     int
}

// codeMap is the source byte each painted byte of a code line came from, in
// order, or -1 where the painter invented the byte, beside the raw byte index
// of the line that produced each painted byte. raw is the line's source bytes
// and col is the column the line starts at, which is what a tab expands
// against. A tab becomes up to tabStop spaces and a control byte is dropped, so
// those bytes name no rune and they break the one-to-one map: a run of painted
// bytes is only one run of the source while the numbers step by one. Every one
// of a tab's spaces still came from the tab's own byte, so the tint it carries
// is the tab's, and a dropped control byte paints nothing at all.
func codeMap(raw string, col int) (mp, from []int) {
	mp = make([]int, 0, len(raw)+tabStop)
	from = make([]int, 0, len(raw)+tabStop)
	for i := 0; i < len(raw); {
		r, n := utf8.DecodeRuneInString(raw[i:])
		if !isControl(r) {
			for k := 0; k < n; k++ {
				mp = append(mp, i+k)
				from = append(from, i+k)
			}
			col += cells.Cells(string(r))
			i += n
			continue
		}
		if r == '\t' {
			pad := tabStop - col%tabStop
			for k := 0; k < pad; k++ {
				mp = append(mp, noSrc)
				from = append(from, i)
			}
			col += pad
		}
		i += n
	}
	return mp, from
}

// codeRuns cuts one painted slice of a code line into spans by origin and by
// tint. A run of painted bytes the source holds next to each other and that
// carry one tint becomes one span naming the byte it opens on; a run the
// painter invented, an expanded tab or a dropped control byte, becomes one span
// naming nothing. base is the source offset of the line's first byte, or -1
// when the line has none, and tints is the tint of every painted byte of the
// line, or nil when the line has no tint.
func codeRuns(mp []int, text string, from, to, base int, role Role, tints []Tint) []Span {
	if from >= to {
		return nil
	}
	nomap := base == noSrc || len(mp) < to
	same := func(a, b int) bool {
		if a == noSrc || b == noSrc {
			return a == b
		}
		return b == a+1
	}
	tintAt := func(i int) Tint {
		if tints == nil || i >= len(tints) {
			return TintNone
		}
		return tints[i]
	}
	var out []Span
	start := from
	for i := from + 1; i <= to; i++ {
		if i < to && tintAt(i) == tintAt(i-1) && (nomap || same(mp[i-1], mp[i])) {
			continue
		}
		src := noSrc
		if !nomap && mp[start] != noSrc {
			src = base + mp[start]
		}
		paint(&out, Span{Text: text[start:i], Role: role, Src: src, Tint: tintAt(start)})
		start = i
	}
	return out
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
			rows = append(rows, codeChunk{indent: prefix, body: rest, at: start})
			break
		}
		n := len(cells.Clip(rest, budget))
		if n == 0 {
			first, _ := cells.FirstCluster(rest)
			n = len(first)
		}
		rows = append(rows, codeChunk{indent: prefix, body: rest[:n], at: start})
		start += n
	}
	return rows
}

// spanRange is where one span's text sits in a flattened line, the source byte
// its first rune came from, whether that text is the source's own bytes from
// there on, and the tint the span carries. A span that is not its own source
// bytes, such as a table cell padded or elided, names its first rune and
// nothing after it.
type spanRange struct {
	start int
	end   int
	role  Role
	src   int
	exact bool
	tint  Tint
}

// flatten joins spans into one string, sanitizes it, and remembers where each
// role sits so a wrapped row can be cut back into spans. col is the column the
// line starts at, for tab expansion. A span sanitize rewrote takes -1: its
// painted runes no longer map one to one onto the source bytes.
func (r *render) flatten(spans []Span, col int) (string, []spanRange) {
	var b strings.Builder
	var out []spanRange
	for _, s := range spans {
		text := Sanitize(s.Text, col)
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
		out = append(out, spanRange{start: start, end: b.Len(), role: s.Role, src: src, exact: exact, tint: s.Tint})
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
		paint(&out, Span{Text: text[from:to], Role: rg.role, Src: src, Tint: rg.tint})
	}
	return out
}

// paint appends s and merges it into a neighbour of the same role and tint, so
// a caller paints one run. It merges only when the two runs sit next to each
// other in the source too: a merged run keeps the offset of the span that opens
// it, and a reader counts the merged cells as source bytes from there on. The
// two-space gap between table cells, a cell's pad and the space a line break
// becomes are all painted text the source does not hold at that spot, so a run
// across one of them is not one run of the source and must not be merged.
func paint(out *[]Span, s Span) {
	if s.Text == "" {
		return
	}
	if n := len(*out); n > 0 && (*out)[n-1].Role == s.Role && (*out)[n-1].Tint == s.Tint && adjacent((*out)[n-1], s) {
		(*out)[n-1].Text += s.Text
		return
	}
	*out = append(*out, s)
}

// adjacent says whether two spans sit next to each other in the source, which
// is what makes their merged text one verbatim run. Two spans with no source
// rune merge freely: the merged span still has none to name. A span with an
// offset and one without never merge, and neither do two spans the source
// holds a gap between.
func adjacent(prev, next Span) bool {
	if prev.Src == noSrc || next.Src == noSrc {
		return prev.Src == next.Src
	}
	return next.Src == prev.Src+len(prev.Text)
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
		out = append(out, Span{Text: text, Role: s.Role, Src: s.Src, Tint: s.Tint})
	}
	return out
}
