package markdown

import (
	"bytes"
	"strings"

	"github.com/yuin/goldmark/ast"
	gast "github.com/yuin/goldmark/extension/ast"
)

// inline renders a block's inline children. role is what an unmarked run
// becomes; forced says the block has already chosen one paint for every span,
// as a heading does. Every span it returns is a verbatim copy of the source
// bytes at its Src, or carries noSrc: the cut into rows merges neighbours once
// nothing needs to slice inside them any more.
func (r *render) inline(n ast.Node, role Role, forced bool) []Span {
	r.cur = nodeStart(n)
	var out []Span
	r.walkInline(n, role, forced, &out)
	r.cur = noSrc
	return out
}

// nodeStart is the offset a block's first line starts at, or -1 when the node
// keeps no line, or opens with spaces the source does not hold.
func nodeStart(n ast.Node) int {
	if n.Type() != ast.TypeBlock {
		return noSrc
	}
	lines := n.Lines()
	if lines == nil || lines.Len() == 0 {
		return noSrc
	}
	seg := lines.At(0)
	if seg.Padding != 0 {
		return noSrc
	}
	return seg.Start
}

// findSrc locates a run's text in the source and returns its offset. goldmark
// keeps a code span's or an autolink's segment private, so the walk carries a
// cursor and looks forward: siblings sit in source order.
func (r *render) findSrc(text string) int {
	if r.cur < 0 || text == "" {
		return noSrc
	}
	i := bytes.Index(r.src[r.cur:], []byte(text))
	if i < 0 {
		return noSrc
	}
	at := r.cur + i
	r.cur = at + len(text)
	return at
}

// walkInline appends the spans under n.
func (r *render) walkInline(n ast.Node, role Role, forced bool, out *[]Span) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch node := c.(type) {
		case *ast.Text:
			// The segment names the bytes this run was painted from. A padded
			// segment opens with spaces the source does not hold, so it has no
			// origin to name.
			seg := node.Segment
			src := noSrc
			if seg.Padding == 0 {
				src = seg.Start
			}
			if seg.Stop > r.cur {
				r.cur = seg.Stop
			}
			add(out, Span{Text: string(seg.Value(r.src)), Role: role, Src: src})
			if node.SoftLineBreak() || node.HardLineBreak() {
				// A break becomes a space the source does not hold.
				add(out, Span{Text: " ", Role: role, Src: noSrc})
			}
		case *ast.String:
			add(out, Span{Text: string(node.Value), Role: role, Src: noSrc})
		case *ast.CodeSpan:
			child := role
			if !forced {
				child = Code
			}
			text, at := codeText(node, r.src)
			add(out, Span{Text: text, Role: child, Src: at})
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
			label := string(node.Label(r.src))
			add(out, Span{Text: label, Role: child, Src: r.findSrc(label)})
		case *ast.RawHTML:
			var b strings.Builder
			src := noSrc
			for i := 0; i < node.Segments.Len(); i++ {
				seg := node.Segments.At(i)
				if i == 0 && seg.Padding == 0 {
					src = seg.Start
				}
				if i > 0 && seg.Start != node.Segments.At(i-1).Stop {
					src = noSrc
				}
				if seg.Padding != 0 {
					src = noSrc
				}
				b.Write(seg.Value(r.src))
			}
			add(out, Span{Text: b.String(), Role: role, Src: src})
		case *gast.TaskCheckBox:
			// The box is the source's own "[x]" or "[ ]"; the space after it is
			// the renderer's, so it is a run of its own with no origin.
			mark := "[ ]"
			if node.IsChecked {
				mark = "[x]"
			}
			add(out, Span{Text: mark, Role: role, Src: r.findSrc(mark)})
			add(out, Span{Text: " ", Role: role, Src: noSrc})
		default:
			if c.FirstChild() != nil {
				r.walkInline(c, role, forced, out)
			}
		}
	}
}

// add appends s, dropping an empty one. It never merges: a run keeps its own
// text and its own origin until a row is cut, so a span that is sliced still
// knows which source byte each of its runes came from.
func add(out *[]Span, s Span) {
	if s.Text == "" {
		return
	}
	*out = append(*out, s)
}

// codeText is a code span's content and the offset of its first rune: the
// offset names the first rune that survives the strip, never the backtick and
// never the stripped space. A span whose text no longer sits verbatim in the
// source carries no offset, because a cut inside it would name the wrong byte:
// a soft break becomes a space, and a space this code adds is not the source's.
func codeText(node *ast.CodeSpan, src []byte) (string, int) {
	var b strings.Builder
	at := noSrc
	for c := node.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			if at == noSrc && t.Segment.Padding == 0 {
				at = t.Segment.Start
			}
			b.Write(t.Segment.Value(src))
		}
	}
	s := strings.ReplaceAll(b.String(), "\n", " ")
	if len(s) >= 2 && s[0] == ' ' && s[len(s)-1] == ' ' && strings.TrimSpace(s) != "" {
		s = s[1 : len(s)-1]
		// goldmark has already trimmed one space at each edge by moving the
		// segments, so this strip comes off the span's own text. The rune that
		// survives sits one byte further on.
		if at != noSrc {
			at++
		}
	}
	if at != noSrc && (at+len(s) > len(src) || string(src[at:at+len(s)]) != s) {
		at = noSrc
	}
	if s == "" {
		at = noSrc
	}
	return s, at
}
