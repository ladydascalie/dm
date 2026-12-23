package tui

// The text helpers the screen stands on: measure a line by its cells, clip it
// without splitting a glyph or losing an escape, and read a line as text. The
// screen needs them to pad and clip its rows; a view that prints one frame to a
// pipe needs StripStyles to read it back.

import (
	"io"
	"os"
	"strings"

	"dm/internal/cells"
)

// EscapeLen is the byte length of the escape sequence s starts with, or 0 when
// it starts with none: a renderer's text carries SGR, and the width must not
// read a parameter as text.
func EscapeLen(s string) int {
	if len(s) == 0 || s[0] != 0x1b {
		return 0
	}
	if len(s) == 1 {
		return 1
	}
	switch s[1] {
	case '[': // CSI: parameters, then one final byte in @ to ~
		for i := 2; i < len(s); i++ {
			if s[i] >= 0x40 && s[i] <= 0x7e {
				return i + 1
			}
		}
		return len(s)
	case ']': // OSC ends at BEL or ST
		for i := 2; i < len(s); i++ {
			if s[i] == 0x07 {
				return i + 1
			}
			if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
		}
		return len(s)
	}
	return 2
}

// DisplayWidth is how many cells s paints: its text, never its escapes.
func DisplayWidth(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if k := EscapeLen(s[i:]); k > 0 {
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

// ClipVisible keeps the first budget cells of s and every escape it passes, so
// a clipped line keeps the colours it had before the cut.
func ClipVisible(s string, budget int) string {
	if budget <= 0 {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if k := EscapeLen(s[i:]); k > 0 {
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

// PadVisible pads s to n cells with spaces. A line already at or past n cells is
// returned as it is.
func PadVisible(s string, n int) string {
	if w := DisplayWidth(s); w < n {
		return s + strings.Repeat(" ", n-w)
	}
	return s
}

// StripStyles is s with every escape sequence taken out: the text a reader
// sees, and what a pipe gets.
func StripStyles(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if n := EscapeLen(s[i:]); n > 0 {
			i += n
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// IsTerminal reports whether w is a terminal, so a piped frame is printed once
// instead of drawn live.
func IsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
