package markdown

import (
	"strings"

	"github.com/yuin/goldmark/ast"
	gast "github.com/yuin/goldmark/extension/ast"
)

// inline renders a block's inline children. role is what an unmarked run
// becomes; forced says the block has already chosen one paint for every span,
// as a heading does.
func (r *render) inline(n ast.Node, role Role, forced bool) []Span {
	var out []Span
	r.walkInline(n, role, forced, &out)
	return out
}

// walkInline appends the spans under n.
func (r *render) walkInline(n ast.Node, role Role, forced bool, out *[]Span) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch node := c.(type) {
		case *ast.Text:
			add(out, Span{Text: string(node.Segment.Value(r.src)), Role: role})
			if node.SoftLineBreak() || node.HardLineBreak() {
				add(out, Span{Text: " ", Role: role})
			}
		case *ast.String:
			add(out, Span{Text: string(node.Value), Role: role})
		case *ast.CodeSpan:
			child := role
			if !forced {
				child = Code
			}
			add(out, Span{Text: codeText(node, r.src), Role: child})
		case *ast.Emphasis:
			child := role
			if !forced {
				child = Italic
				if node.Level >= 2 {
					child = Bold
				}
			}
			r.walkInline(node, child, forced, out)
		case *gast.Strikethrough:
			child := role
			if !forced {
				child = Strike
			}
			r.walkInline(node, child, forced, out)
		case *ast.Link:
			// Only the text: a destination inside a row would break the line.
			// The text takes Link unless the block already forced a role.
			child := role
			if !forced {
				child = Link
			}
			r.walkInline(node, child, forced, out)
		case *ast.Image:
			// The alt text takes the role of the prose around it: the picture's
			// destination is dropped, so there is no link to mark.
			r.walkInline(node, role, forced, out)
		case *ast.AutoLink:
			// An autolink's label is its destination, so it is trivially a
			// link's own text and takes Link.
			child := role
			if !forced {
				child = Link
			}
			add(out, Span{Text: string(node.Label(r.src)), Role: child})
		case *ast.RawHTML:
			var b strings.Builder
			for i := 0; i < node.Segments.Len(); i++ {
				seg := node.Segments.At(i)
				b.Write(seg.Value(r.src))
			}
			add(out, Span{Text: b.String(), Role: role})
		case *gast.TaskCheckBox:
			mark := "[ ] "
			if node.IsChecked {
				mark = "[x] "
			}
			add(out, Span{Text: mark, Role: role})
		default:
			if c.FirstChild() != nil {
				r.walkInline(c, role, forced, out)
			}
		}
	}
}

// add appends s, trimming nothing and merging it into a neighbour of the same
// role so a caller paints one run.
func add(out *[]Span, s Span) {
	if s.Text == "" {
		return
	}
	if n := len(*out); n > 0 && (*out)[n-1].Role == s.Role {
		(*out)[n-1].Text += s.Text
		return
	}
	*out = append(*out, s)
}

// codeText is a code span's content: its markers gone, a soft break turned
// into a space, and the one space CommonMark strips from each edge.
func codeText(node *ast.CodeSpan, src []byte) string {
	var b strings.Builder
	for c := node.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			b.Write(t.Segment.Value(src))
		}
	}
	s := strings.ReplaceAll(b.String(), "\n", " ")
	if len(s) >= 2 && s[0] == ' ' && s[len(s)-1] == ' ' && strings.TrimSpace(s) != "" {
		s = s[1 : len(s)-1]
	}
	return s
}
