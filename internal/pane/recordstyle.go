package pane

import (
	"strconv"
	"strings"

	"dm/internal/vt"
)

// styleIndex returns the table index of one style, adding it to the table when
// it is new.
func (r *Recorder) styleIndex(st vt.Style) int {
	e := styleEntry(st)
	if i, ok := r.index[e]; ok {
		return i
	}
	i := len(r.styles)
	r.styles = append(r.styles, e)
	r.index[e] = i
	r.added = append(r.added, e)
	return i
}

// spansOf renders row y of the primary screen as spans.
func (r *Recorder) spansOf(y int) []Span {
	return r.rowSpans(r.term.Grid().Row(y))
}

// rowSpans renders one row of slots as spans: runs of one style and one link,
// with the trailing default blanks trimmed, because a row ends where its content
// ends.
func (r *Recorder) rowSpans(row []vt.Cell) []Span {
	end := len(row)
	for end > 0 && plainBlank(row[end-1]) {
		end--
	}
	var spans []Span
	for x := 0; x < end; {
		c := row[x]
		if c.IsContinuation() {
			x++
			continue
		}
		index := r.styleIndex(c.Style)
		if n := len(spans); n > 0 && spans[n-1].Index == index && spans[n-1].Link == c.Link {
			spans[n-1].Text += c.Content
		} else {
			spans = append(spans, Span{Index: index, Text: c.Content, Link: c.Link})
		}
		if w := int(c.Width); w > 0 {
			x += w
		} else {
			x++
		}
	}
	return spans
}

// fit sizes the log's mirror to the grid's rows. Rows the grid gained are rows
// the log does not hold.
func (r *Recorder) fit() {
	_, rows := r.term.Grid().Size()
	if len(r.entries) == rows {
		return
	}
	if len(r.entries) > rows {
		r.entries = r.entries[:rows]
		return
	}
	for len(r.entries) < rows {
		r.entries = append(r.entries, nil)
	}
}

// wrapWord is the record's wrap mark for a row.
func wrapWord(wrapped bool) string {
	if wrapped {
		return wrapSoft
	}
	return wrapHard
}

// plainBlank reports whether c paints nothing, so a row's tail can be trimmed
// there. A blank in a style or with a link paints something and stays.
func plainBlank(c vt.Cell) bool {
	return c.IsBlank() && c.Style == vt.DefaultStyle() && c.Link == ""
}

// nonNil makes an empty span list encode as [] and not null, so a client reads
// one shape for a row with no content.
func nonNil(spans []Span) []Span {
	if spans == nil {
		return []Span{}
	}
	return spans
}

// spanText is the text a row of spans costs a record.
func spanText(spans []Span) int {
	n := 0
	for _, s := range spans {
		n += len(s.Text)
	}
	return n
}

// cutSpans splits spans into the prefix that fits max bytes of text and the
// rest. A single span over the bound is cut at a cluster boundary, so a record
// never splits a cluster.
func cutSpans(spans []Span, max int) ([]Span, []Span) {
	n := 0
	for i, s := range spans {
		if n+len(s.Text) > max {
			if i == 0 {
				head, tail := cutText(s.Text, max)
				first := []Span{{Index: s.Index, Text: head, Link: s.Link}}
				if tail == "" {
					return first, spans[1:]
				}
				rest := append([]Span{{Index: s.Index, Text: tail, Link: s.Link}}, spans[1:]...)
				return first, rest
			}
			return spans[:i], spans[i:]
		}
		n += len(s.Text)
	}
	return spans, nil
}

// cutText splits s at the last cluster boundary at or below max bytes.
func cutText(s string, max int) (string, string) {
	if len(s) <= max {
		return s, ""
	}
	cut := 0
	for cut < len(s) {
		cluster, _ := vt.FirstCluster(s[cut:])
		if len(cluster) == 0 || cut+len(cluster) > max {
			break
		}
		cut += len(cluster)
	}
	return s[:cut], s[cut:]
}

// joinRows joins the picture's rows with newlines, cutting it to the burst bound
// at a row boundary and reporting the cut.
func joinRows(rows []string) (string, bool) {
	if len(rows) == 0 {
		return "", false
	}
	room := maxBurstText
	for i, row := range rows {
		if len(row)+1 > room {
			if i == 0 {
				head, _ := cutText(row, maxBurstText)
				return head, true
			}
			return strings.Join(rows[:i], "\n"), true
		}
		room -= len(row) + 1
	}
	return strings.Join(rows, "\n"), false
}

// styleEntry is the table's form of one style.
func styleEntry(st vt.Style) StyleEntry {
	return StyleEntry{Fg: colourName(st.Fg), Bg: colourName(st.Bg), A: attrLetters(st.Attrs, st.Underline)}
}

// colourName names one colour: "#rrggbb" for a 24-bit colour, "pN" for a palette
// index, and empty for the terminal default. A palette index is not a hex value
// here: the client's palette is the renderer's, and the index is what it needs.
func colourName(c vt.Color) string {
	switch c.Kind {
	case vt.ColorPalette:
		return "p" + strconv.Itoa(int(c.Index))
	case vt.ColorRGB:
		return "#" + hexByte(c.R) + hexByte(c.G) + hexByte(c.B)
	}
	return ""
}

// hexByte writes one byte as two lowercase hex digits.
func hexByte(b uint8) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[b>>4], digits[b&0x0f]})
}

// attrLetters is the short attribute string the spec names: b bold, d dim, i
// italic, u underline, r reverse, s strike.
func attrLetters(attrs uint8, underline vt.UnderlineStyle) string {
	var b strings.Builder
	if attrs&vt.Bold != 0 {
		b.WriteByte('b')
	}
	if attrs&vt.Faint != 0 {
		b.WriteByte('d')
	}
	if attrs&vt.Italic != 0 {
		b.WriteByte('i')
	}
	if underline != vt.UnderlineNone {
		b.WriteByte('u')
	}
	if attrs&vt.Reverse != 0 {
		b.WriteByte('r')
	}
	if attrs&vt.Strikethrough != 0 {
		b.WriteByte('s')
	}
	return b.String()
}

// cursorShape names the DECSCUSR shape a client draws.
func cursorShape(style int) string {
	switch style {
	case 3, 4:
		return "underline"
	case 5, 6:
		return "bar"
	}
	return "block"
}
