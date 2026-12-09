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
	// Heading is an ATX heading, whole.
	Heading
	// Quote is a blockquote's `│ ` prefix.
	Quote
	// Bullet is a list marker, ordered or not.
	Bullet
	// Rule is a thematic break.
	Rule
	// FenceLabel is a fenced block's language, empty when it has none.
	FenceLabel
	// FenceBody is one line of a fenced block's code.
	FenceBody
)

// String names the role the way a failure reads.
func (r Role) String() string {
	switch r {
	case Bold:
		return "Bold"
	case Italic:
		return "Italic"
	case Code:
		return "Code"
	case Heading:
		return "Heading"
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
	default:
		return "Text"
	}
}

// Span is one run of text and what it is for.
type Span struct {
	Text string
	Role Role
}

// Row is one painted line: its spans in order, at most width cells wide.
type Row []Span

// engine is the parse prose trusts, with the same GFM set: an agent writes
// tables, task lists and bare links, and CommonMark alone would print them as
// punctuation.
var engine = goldmark.New(goldmark.WithExtensions(extension.GFM))

// Rows renders src as rows at most width cells wide. An empty answer yields no
// rows, so a caller can skip the block it would paint.
func Rows(src string, width int) []Row {
	if width < 1 || strings.TrimSpace(src) == "" {
		return nil
	}
	source := []byte(src)
	doc := engine.Parser().Parse(text.NewReader(source))
	r := &render{src: source, width: width}
	r.blocks(doc, env{})
	return r.rows
}

// env is where the next block paints: how deep the quote is and how many cells
// of list indent precede it.
type env struct {
	quote  int
	indent int
}

// render holds the source, the width and the rows built so far.
type render struct {
	src   []byte
	width int
	rows  []Row
}

// blocks renders every child of n as a block.
func (r *render) blocks(n ast.Node, e env) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		r.block(c, e)
	}
}

// block renders one block node.
func (r *render) block(n ast.Node, e env) {
	switch node := n.(type) {
	case *ast.Heading:
		// A heading is one paint, so its inline roles fold into Heading.
		r.emit(r.inline(node, Heading, true), e, "", 0)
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
			r.emit([]Span{{Text: line, Role: Text}}, e, "", 0)
		}
	case *gast.Table:
		r.table(node, e)
	default:
		if n.FirstChild() != nil {
			r.blocks(n, e)
			return
		}
		r.emit([]Span{{Text: string(n.Text(r.src)), Role: Text}}, e, "", 0)
	}
}

// fence renders a fenced code block: its language as a label row, then its
// code with the indentation it was written with.
func (r *render) fence(n *ast.FencedCodeBlock, e env) {
	if lang := strings.TrimSpace(string(n.Language(r.src))); lang != "" {
		r.emit([]Span{{Text: lang, Role: FenceLabel}}, e, "", 0)
	}
	for _, line := range blockLines(n, r.src) {
		r.codeLine(line, e)
	}
}

// code renders an indented code block: no label, the code as written.
func (r *render) code(n *ast.CodeBlock, e env) {
	for _, line := range blockLines(n, r.src) {
		r.codeLine(line, e)
	}
}

// codeLine lays one code line on as many rows as it needs. A break hard-cuts
// the line, and every continuation keeps the line's leading indentation.
func (r *render) codeLine(line string, e env) {
	pre := r.prefix(e, 0, "")
	line = sanitize(line, spansCells(pre))
	if line == "" {
		return
	}
	avail := r.width - spansCells(pre)
	if avail < 1 {
		avail = 1
	}
	for _, text := range codeRows(line, avail) {
		row := cloneSpans(pre)
		row = append(row, Span{Text: text, Role: FenceBody})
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

// item renders one list item: its first paragraph takes the marker and the
// rest hang two cells in, as does a nested list.
func (r *render) item(n ast.Node, e env, marker string) {
	first := true
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch node := c.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			spans := r.inline(node, Text, false)
			if first {
				r.emit(spans, e, marker, 2)
				first = false
			} else {
				inner := e
				inner.indent += 2
				r.emit(spans, inner, "", 0)
			}
		case *ast.List:
			inner := e
			inner.indent += 2
			r.list(node, inner)
			first = false
		default:
			inner := e
			inner.indent += 2
			r.block(c, inner)
			first = false
		}
	}
	if first {
		r.emit(nil, e, marker, 2)
	}
}

// rule paints a thematic break as a line of box drawing across the width.
func (r *render) rule(e env) {
	pre := r.prefix(e, 0, "")
	n := r.width - spansCells(pre)
	if n < 1 {
		n = 1
	}
	row := cloneSpans(pre)
	row = append(row, Span{Text: strings.Repeat("─", n), Role: Rule})
	r.rows = append(r.rows, row)
}

// table renders a table as plain aligned text. The alignment lives in the
// spaces, not in a rule, so a narrow width stays readable.
func (r *render) table(n *gast.Table, e env) {
	var lines [][]string
	for row := n.FirstChild(); row != nil; row = row.NextSibling() {
		var cells []string
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			cells = append(cells, plain(r.inline(cell, Text, false)))
		}
		lines = append(lines, cells)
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
	widths := make([]int, cols)
	for _, line := range lines {
		for i, cell := range line {
			if w := cells.Cells(cell); w > widths[i] {
				widths[i] = w
			}
		}
	}
	avail := r.width - spansCells(r.prefix(e, 0, "")) - 2*(cols-1)
	if avail < cols {
		avail = cols
	}
	for i := range widths {
		if widths[i] > avail/cols {
			widths[i] = avail / cols
		}
		if widths[i] < 1 {
			widths[i] = 1
		}
	}
	for _, line := range lines {
		var b strings.Builder
		for i := 0; i < cols; i++ {
			if i > 0 {
				b.WriteString("  ")
			}
			cell := ""
			if i < len(line) {
				cell = line[i]
			}
			b.WriteString(cells.Pad(cell, widths[i]))
		}
		r.emit([]Span{{Text: strings.TrimRight(b.String(), " "), Role: Text}}, e, "", 0)
	}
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

// blockLines returns a block's source lines, without their line endings.
func blockLines(n ast.Node, src []byte) []string {
	var b strings.Builder
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		b.Write(seg.Value(src))
	}
	if b.Len() == 0 {
		return nil
	}
	out := strings.Split(b.String(), "\n")
	if len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}
