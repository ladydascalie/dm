// Package markdown renders the markdown an agent writes as rows of role-tagged
// spans a terminal can paint.
//
// It names no colour, no theme and no background: a caller maps a Role to its
// own paint. Every row fits the width it was given, so a caller may hand a row
// to a pane without measuring it again.
package markdown

import (
	"fmt"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	gast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"

	"dm/internal/cells"
)

// Role is what a span is for, not how it looks. The caller paints it.
type Role int

const (
	// Text is ordinary prose, a raw HTML block, or a table cell.
	Text Role = iota
	// Bold is a strong span.
	Bold
	// Italic is an emphasis span.
	Italic
	// Code is an inline code span.
	Code
	// Heading1 is a level-one ATX heading, whole.
	Heading1
	// Heading2 is a level-two ATX heading, whole.
	Heading2
	// Heading3 is a level-three ATX heading, whole. A deeper heading
	// folds here, so the outline stops at three.
	Heading3
	// Quote is a blockquote's `│ ` prefix.
	Quote
	// Bullet is a list marker, ordered or not.
	Bullet
	// Rule is a thematic break or the rule under a table's header.
	Rule
	// FenceLabel is a fenced block's language, empty when it has none.
	FenceLabel
	// FenceBody is one line of a fenced block's code.
	FenceBody
	// TableHeader is one cell of a table's header row.
	TableHeader
	// Strike is a GFM strikethrough span.
	Strike
	// Link is a link's text. Its destination never reaches a row.
	Link
)

// Heading is the name Heading1 carried before the outline gained levels. It
// stays until the paint layer maps the three roles, so the tree builds.
const Heading = Heading1

// String names the role the way a failure reads.
func (r Role) String() string {
	switch r {
	case Bold:
		return "Bold"
	case Italic:
		return "Italic"
	case Code:
		return "Code"
	case Heading1:
		return "Heading1"
	case Heading2:
		return "Heading2"
	case Heading3:
		return "Heading3"
	case Quote:
		return "Quote"
	case Bullet:
		return "Bullet"
	case Rule:
		return "Rule"
	case FenceLabel:
		return "FenceLabel"
	case FenceBody:
		return "FenceBody"
	case TableHeader:
		return "TableHeader"
	case Strike:
		return "Strike"
	case Link:
		return "Link"
	default:
		return "Text"
	}
}

// Span is one run of text, what it is for, and where in the source it came
// from.
type Span struct {
	Text string
	Role Role
	// Src is the byte offset in the src Rows was given where Text's first
	// rune sits, or -1 when the span has no rune in the source.
	Src int
	// Tint is what the run of code is for, for a span inside a fence body. A
	// span outside a fence carries TintNone.
	Tint Tint
}

// noSrc marks a span with no rune in the source: a marker, a prefix, a rule,
// a pad, or a run whose runes the painter invented.
const noSrc = -1

// Row is one painted line: its spans in order, at most width cells wide.
type Row []Span

// engine is the parse prose trusts, with the same GFM set: an agent writes
// tables, task lists and bare links, and CommonMark alone would print them as
// punctuation.
var engine = goldmark.New(goldmark.WithExtensions(extension.GFM))

// Rows renders src as rows at most width cells wide. An empty answer yields no
// rows, so a caller can skip the block it would paint. Every span carries the
// byte offset in src its first rune came from, or -1 when it has none.
func Rows(src string, width int) []Row {
	if width < 1 || strings.TrimSpace(src) == "" {
		return nil
	}
	source := []byte(src)
	doc := engine.Parser().Parse(text.NewReader(source))
	r := &render{src: source, width: width}
	r.blocks(doc, env{})
	return r.trimBlank()
}

// env is where the next block paints: how deep the quote is and how many cells
// of list indent precede it.
type env struct {
	quote  int
	indent int
}

// render holds the source, the width and the rows built so far. cur is the
// source byte the inline walk has reached, so a node goldmark keeps a private
// segment for can still be found again.
type render struct {
	src   []byte
	width int
	rows  []Row
	cur   int
}

// blocks renders every child of n as a block, with one blank row between two
// siblings that are separate blocks. Siblings share a level by construction, so
// the separator never crosses a list item or a quote's edge.
func (r *render) blocks(n ast.Node, e env) {
	var prev ast.Node
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if prev != nil && separate(prev, c) && !r.endsBlank() {
			r.blank(e)
		}
		r.block(c, e)
		prev = c
	}
}

// separate says whether two sibling blocks need a blank row between them. A
// heading carries its air above and glues to the block it heads, so nothing
// follows it; two headings still part, because the second needs its own air.
func separate(prev, next ast.Node) bool {
	_, heading := prev.(*ast.Heading)
	_, another := next.(*ast.Heading)
	return !heading || another
}

// blank appends the separator row. At the top level it is one span holding a
// single space, so a caller that pads rows paints ground rather than nothing.
// Inside a quote it carries the quote's prefix for every level it sits under,
// so the quote reads as one block with air between its paragraphs, not as two
// quotes with a bare row between them.
func (r *render) blank(e env) {
	row := cloneSpans(r.prefix(e, 0, ""))
	if len(row) == 0 {
		row = Row{{Text: " ", Role: Text, Src: noSrc}}
	}
	r.rows = append(r.rows, row)
}

// endsBlank reports whether the last row is already a separator.
func (r *render) endsBlank() bool {
	return len(r.rows) > 0 && blankRow(r.rows[len(r.rows)-1])
}

// blankRow says whether a row is a separator: it holds no prose, only the
// quote prefix it sits under and the space a top-level separator carries.
func blankRow(row Row) bool {
	if len(row) == 0 {
		return false
	}
	for _, s := range row {
		if s.Role != Quote && strings.TrimSpace(s.Text) != "" {
			return false
		}
	}
	return true
}

// trimBlank drops separators that landed at the very start or end of the rows,
// which can only happen when a block emits nothing.
func (r *render) trimBlank() []Row {
	start, end := 0, len(r.rows)
	for start < end && blankRow(r.rows[start]) {
		start++
	}
	for end > start && blankRow(r.rows[end-1]) {
		end--
	}
	return r.rows[start:end]
}

// block renders one block node.
func (r *render) block(n ast.Node, e env) {
	switch node := n.(type) {
	case *ast.Heading:
		// A heading is one paint, so its inline roles fold into its level.
		r.emit(r.inline(node, headingRole(node.Level), true), e, "", 0)
	case *ast.Paragraph:
		r.emit(r.inline(node, Text, false), e, "", 0)
	case *ast.TextBlock:
		r.emit(r.inline(node, Text, false), e, "", 0)
	case *ast.FencedCodeBlock:
		r.fence(node, e)
	case *ast.CodeBlock:
		r.code(node, e)
	case *ast.List:
		r.list(node, e)
	case *ast.Blockquote:
		inner := e
		inner.quote++
		r.blocks(node, inner)
	case *ast.ThematicBreak:
		r.rule(e)
	case *ast.HTMLBlock:
		for _, line := range blockLines(node, r.src) {
			r.emit([]Span{{Text: line.text, Role: Text, Src: line.src}}, e, "", 0)
		}
	case *gast.Table:
		r.table(node, e)
	default:
		if n.FirstChild() != nil {
			r.blocks(n, e)
			return
		}
		r.emit([]Span{{Text: leafText(r.src, n), Role: Text, Src: noSrc}}, e, "", 0)
	}
}

// leafText is the raw text of a node with no children, for a block this
// renderer does not name. goldmark deprecated Node.Text, so the walk collects
// the literal segments instead: a text segment holds its bytes, and a string
// node holds its own.
func leafText(src []byte, n ast.Node) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch t := c.(type) {
			case *ast.Text:
				b.Write(t.Segment.Value(src))
			case *ast.String:
				b.Write(t.Value)
			}
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

// headingRole maps an ATX level to its role. h4 and deeper fold into Heading3.
func headingRole(level int) Role {
	switch level {
	case 1:
		return Heading1
	case 2:
		return Heading2
	default:
		return Heading3
	}
}

// fence renders a fenced code block: its language as a label row, then its
// code with the indentation it was written with. The label is paint, so it
// carries no offset; each code line carries the offset of its own first byte.
// The block is lexed whole, once, so a token that spans lines keeps its tint.
func (r *render) fence(n *ast.FencedCodeBlock, e env) {
	lang := strings.TrimSpace(string(n.Language(r.src)))
	if lang != "" {
		r.emit([]Span{{Text: lang, Role: FenceLabel, Src: noSrc}}, e, "", 0)
	}
	lines := blockLines(n, r.src)
	text, at := blockText(lines)
	all := fenceTints(lang, text)
	for i, line := range lines {
		r.codeLine(line, e, tintSpan(all, at[i], len(line.text)))
	}
}

// code renders an indented code block: no label, the code as written. An
// indented block names no language, so it carries no tint.
func (r *render) code(n *ast.CodeBlock, e env) {
	for _, line := range blockLines(n, r.src) {
		r.codeLine(line, e, nil)
	}
}

// codeLine lays one code line on as many rows as it needs, with no tint.
func (r *render) codeLine(line blockLine, e env, tints []Tint) {
	pre := r.prefix(e, 0, "")
	col := spansCells(pre)
	text := sanitize(line.text, col)
	if text == "" {
		return
	}
	mp, from := codeMap(line.text, col)
	painted := paintTints(tints, from)
	avail := r.width - col
	if avail < 1 {
		avail = 1
	}
	for _, chunk := range codeRows(text, avail) {
		row := cloneSpans(pre)
		if chunk.indent != "" {
			row = append(row, Span{Text: chunk.indent, Role: FenceBody, Src: noSrc})
		}
		row = append(row, codeRuns(mp, text, chunk.at, chunk.at+len(chunk.body), line.src, FenceBody, painted)...)
		r.rows = append(r.rows, row)
	}
}

// list renders a list, one item at a time, with the marker it was written
// with: a dot for an ordered list, a bullet for the rest.
func (r *render) list(n *ast.List, e env) {
	num := n.Start
	if num < 1 {
		num = 1
	}
	for item := n.FirstChild(); item != nil; item = item.NextSibling() {
		marker := "• "
		if n.IsOrdered() {
			marker = fmt.Sprintf("%d. ", num)
			num++
		}
		r.item(item, e, marker)
	}
}

// item renders one list item: its first paragraph takes the marker and every
// later row hangs at the marker's own width, so a wrapped line starts under
// the text and not under the space after the marker. A bullet's marker is two
// cells, `1. ` is three and `10. ` is four. The indent a child block inherits
// is the same width, so a nested item hangs inside its own level.
func (r *render) item(n ast.Node, e env, marker string) {
	hang := cells.Cells(marker)
	first := true
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch node := c.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			spans := r.inline(node, Text, false)
			if first {
				r.emit(spans, e, marker, hang)
				first = false
			} else {
				inner := e
				inner.indent += hang
				r.emit(spans, inner, "", 0)
			}
		case *ast.List:
			inner := e
			inner.indent += hang
			r.list(node, inner)
			first = false
		default:
			inner := e
			inner.indent += hang
			r.block(c, inner)
			first = false
		}
	}
	if first {
		r.emit(nil, e, marker, hang)
	}
}

// rule paints a thematic break as a line of box drawing across the width. The
// line is paint, so it carries no offset.
func (r *render) rule(e env) {
	pre := r.prefix(e, 0, "")
	n := r.width - spansCells(pre)
	if n < 1 {
		n = 1
	}
	row := cloneSpans(pre)
	row = append(row, Span{Text: strings.Repeat("─", n), Role: Rule, Src: noSrc})
	r.rows = append(r.rows, row)
}

// cell is one table cell: its text and the offset in the source its first rune
// sits at, or -1 when that rune has no origin.
type cell struct {
	text string
	src  int
}

// table renders a table as a header, a rule, then aligned data. The header's
// cells carry TableHeader so a caller can pick them out; the alignment row is
// the parser's, so it never becomes a row. A cell is padded into one span, and
// that span keeps the offset of the cell's first rune, so the pad does not cost
// the cell its origin.
func (r *render) table(n *gast.Table, e env) {
	var lines [][]cell
	for row := n.FirstChild(); row != nil; row = row.NextSibling() {
		var line []cell
		for node := row.FirstChild(); node != nil; node = node.NextSibling() {
			spans := r.inline(node, Text, false)
			c := cell{text: plain(spans), src: noSrc}
			if len(spans) > 0 {
				c.src = spans[0].Src
			}
			line = append(line, c)
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return
	}
	cols := 0
	for _, line := range lines {
		if len(line) > cols {
			cols = len(line)
		}
	}
	natural := make([]int, cols)
	for _, line := range lines {
		for i, c := range line {
			if w := cells.Cells(c.text); w > natural[i] {
				natural[i] = w
			}
		}
	}
	widths, dropped := fitColumns(natural, r.width-spansCells(r.prefix(e, 0, "")))
	if dropped > 0 {
		for i, line := range lines {
			lines[i] = line[:min(len(line), cols-dropped)]
		}
	}
	r.tableRow(lines[0], widths, true, e)
	r.tableRule(widths, e)
	for _, line := range lines[1:] {
		r.tableRow(line, widths, false, e)
	}
}

// tableGap is the two cells between two table columns, and minCol is the
// narrowest column worth keeping: the ellipsis and one cell of text.
const (
	tableGap = 2
	minCol   = 2
)

// fitColumns fits natural widths into avail cells and reports how many
// trailing columns the width could not hold at all. Every kept column starts
// at one cell and grows one cell a round while it is under its natural width,
// so a narrow column stops early and the room left goes to the wide ones. A
// column too narrow to hold the ellipsis and a cell of text says nothing, so
// the trailing columns go rather than paint a row of marks.
func fitColumns(natural []int, avail int) ([]int, int) {
	cols := len(natural)
	for cols > 1 && minCol*cols+tableGap*(cols-1) > avail {
		cols--
	}
	widths := make([]int, cols)
	for i := range widths {
		widths[i] = 1
	}
	left := avail - (cols + tableGap*(cols-1))
	for left > 0 {
		grew := false
		for i := range widths {
			if left == 0 {
				break
			}
			if widths[i] >= natural[i] {
				continue
			}
			widths[i]++
			left--
			grew = true
		}
		if !grew {
			break
		}
	}
	return widths, len(natural) - cols
}

// tableRow lays one table line on as aligned cells, the header's cells under
// TableHeader and a data row's under Text. The gap between two columns and the
// space a pad adds have no rune in the source, so a cell's span names the
// cell's first rune and nothing else on the row carries an offset.
func (r *render) tableRow(line []cell, widths []int, header bool, e env) {
	var spans []Span
	for i := range widths {
		if i > 0 {
			add(&spans, Span{Text: "  ", Role: Text, Src: noSrc})
		}
		c := cell{src: noSrc}
		if i < len(line) {
			c = line[i]
		}
		role := Text
		if header {
			role = TableHeader
		}
		// Elide marks the cut, then Pad keeps the columns after it aligned. The
		// cell's own text is the source's bytes, so it keeps the offset of the
		// cell's first rune. The ellipsis and the pad are the renderer's, and a
		// reader counts painted cells as source bytes, so each is its own span
		// with no rune to name.
		text := cells.Elide(c.text, widths[i])
		if text != "" && text != c.text && strings.HasSuffix(text, cells.Ellipsis) {
			body := strings.TrimSuffix(text, cells.Ellipsis)
			add(&spans, Span{Text: body, Role: role, Src: c.src})
			add(&spans, Span{Text: cells.Ellipsis, Role: role, Src: noSrc})
		} else {
			src := c.src
			if text == "" {
				src = noSrc
			}
			add(&spans, Span{Text: text, Role: role, Src: src})
		}
		if pad := widths[i] - cells.Cells(text); pad > 0 {
			add(&spans, Span{Text: strings.Repeat(" ", pad), Role: role, Src: noSrc})
		}
	}
	if n := len(spans); n > 0 {
		spans[n-1].Text = strings.TrimRight(spans[n-1].Text, " ")
		if spans[n-1].Text == "" {
			spans = spans[:n-1]
		}
	}
	r.emit(spans, e, "", 0)
}

// tableRule paints the rule under the header: as wide as the table, never
// wider than the row it sits in.
func (r *render) tableRule(widths []int, e env) {
	w := 2 * (len(widths) - 1)
	for _, width := range widths {
		w += width
	}
	if room := r.width - spansCells(r.prefix(e, 0, "")); w > room {
		w = room
	}
	if w < 1 {
		w = 1
	}
	row := cloneSpans(r.prefix(e, 0, ""))
	row = append(row, Span{Text: strings.Repeat("─", w), Role: Rule, Src: noSrc})
	r.rows = append(r.rows, row)
}

// plain joins spans into the text a table cell holds: the roles are dropped
// because a cell is one run of aligned prose.
func plain(spans []Span) string {
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Text)
	}
	return b.String()
}

// blockLine is one source line of a code block, with the byte offset its first
// rune sits at.
type blockLine struct {
	text string
	src  int
}

// blockLines returns a block's source lines, without their line endings, each
// with the offset of its own first byte. A segment that carries a padding opens
// with spaces the source does not hold, so its first line takes -1.
func blockLines(n ast.Node, src []byte) []blockLine {
	var out []blockLine
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		at := noSrc
		if seg.Padding == 0 {
			at = seg.Start
		}
		text := string(seg.Value(src))
		for text != "" {
			line, rest, split := strings.Cut(text, "\n")
			out = append(out, blockLine{text: line, src: at})
			if at != noSrc {
				at += len(line) + len("\n")
			}
			if !split {
				break
			}
			text = rest
		}
	}
	return out
}
