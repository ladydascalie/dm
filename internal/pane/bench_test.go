package pane

// The cost of one 32 KiB read through the terminal parser. A pane's read loop
// takes 32 KiB from the pty, runs the OSC filter, scrubs, and hands the chunk to
// vt.Write; this benchmark prices that last stage on its own, so a regression in
// the parser is not hidden behind the filter or the scrub.
//
// Three corpora, because a byte class is not another byte class: plain text is
// one cell per rune, an SGR sequence builds a style and looks it up, and an OSC
// sequence parses a string command instead of painting a cell.
//
// The three corpora hold the same number of lines and every line fits the 80
// column grid with no wrap, so the scroll count and the row writes are the same
// for all three and the variable is what the bytes are. A corpus of shorter
// lines would scroll the 24 row grid more often per chunk and would read as the
// slower byte class for a reason that is not the byte class.

import (
	"testing"

	"dm/internal/vt"
)

const (
	// benchChunk is the size of one pty read in a pane's read loop.
	benchChunk = 32 << 10
	// benchLines and benchLineW pin the shape every corpus shares. A line is
	// 62 painted cells plus CRLF, which fits an 80 column grid with no wrap, so
	// 512 lines fill the chunk exactly.
	benchLines = 512
	benchLineW = 62
)

const (
	// plainPiece is compiler and test output with no escape at all.
	plainPiece = "ok  dm/internal/server 0.412s "
	// sgrPiece is a coloured line: bold, an indexed colour, an underline and
	// the reset after each run.
	sgrPiece = "\x1b[1;32mPASS\x1b[0m \x1b[38;5;208mwarn:\x1b[0m \x1b[4msee docs\x1b[0m "
	// oscPiece is what an agent pane emits: a window title, a hyperlink and its
	// text.
	oscPiece = "\x1b]0;sin w1p1\x07\x1b]8;;https://example.test\x1b\\x\x1b]8;;\x1b\\ "
)

// benchCorpus tiles piece across a line, pads the line to the shared width and
// repeats the line to fill the chunk. The pad is a dot, not a space, so a padded
// cell still paints and the grid's trailing blank trim cannot hide it. Neither
// the tile nor the pad ever splits an escape sequence.
func benchCorpus(piece string) []byte {
	line := make([]byte, 0, benchLineW+2)
	for len(line)+len(piece) <= benchLineW {
		line = append(line, piece...)
	}
	for len(line) < benchLineW {
		line = append(line, '.')
	}
	line = append(line, '\r', '\n')
	out := make([]byte, 0, benchChunk)
	for len(out)+len(line) <= benchChunk {
		out = append(out, line...)
	}
	return out
}

// benchCorpora is the three byte classes, built once.
func benchCorpora() []struct {
	name string
	data []byte
} {
	return []struct {
		name string
		data []byte
	}{
		{"plain", benchCorpus(plainPiece)},
		{"sgr", benchCorpus(sgrPiece)},
		{"osc", benchCorpus(oscPiece)},
	}
}

// BenchmarkTermWrite prices one 32 KiB chunk through the parser and the grid it
// writes. The terminal is built once per corpus and reused, which is the steady
// state of a pane: the grid is already full, so every line of output scrolls one
// row out. SetBytes makes the MB/s a rate over the chunk a pty delivers, so the
// number reads as the output rate one pane keeps up with.
func BenchmarkTermWrite(b *testing.B) {
	for _, c := range benchCorpora() {
		b.Run(c.name, func(b *testing.B) {
			term := vt.NewTerm(80, 24)
			b.SetBytes(int64(len(c.data)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				term.Write(c.data)
			}
		})
	}
}

// TestBenchCorporaShareAShape guards the comparison: every corpus is one chunk
// of the same line count, no line wraps, and each corpus leaves the parser idle
// at the chunk boundary, so no iteration finishes a sequence the next one
// started.
func TestBenchCorporaShareAShape(t *testing.T) {
	for _, c := range benchCorpora() {
		if len(c.data) != benchChunk {
			t.Fatalf("%s is %d bytes, want a %d byte read", c.name, len(c.data), benchChunk)
		}
		if got := benchLinesOf(c.data); got != benchLines {
			t.Fatalf("%s holds %d lines, want %d: the corpora no longer compare", c.name, got, benchLines)
		}
		// A whole sequence leaves the parser idle. The chunk ends on its line
		// break, so the last two painted lines sit on rows 21 and 22 and the
		// cursor waits on an empty last row. Painted cells are not compared
		// across corpora: an SGR or an OSC run spends bytes without painting a
		// cell, which is the difference these three are here to price.
		term := vt.NewTerm(80, 24)
		term.Write(c.data)
		term.Flush()
		for _, y := range []int{21, 22} {
			if got := term.Grid().Text(y); got == "" {
				t.Fatalf("%s painted no cell on row %d", c.name, y)
			}
		}
		// Each corpus must reach the parser family it is named for, else the
		// benchmark compares one byte class to itself three times.
		switch c.name {
		case "plain":
			if term.Title() != "" {
				t.Fatalf("the plain corpus set a window title %q: it carries an OSC", term.Title())
			}
			if cell := term.Grid().Cell(0, 22); cell.Style != vt.DefaultStyle() {
				t.Fatalf("the plain corpus left its first cell styled: it carries an SGR")
			}
		case "osc":
			if term.Title() != "sin w1p1" {
				t.Fatalf("the osc corpus left the title %q: its OSC did not parse", term.Title())
			}
		case "sgr":
			// A styled cell is the witness: the plain corpus leaves every cell
			// at the default style, so a coloured one proves the SGR reached the
			// grid rather than being dropped.
			if cell := term.Grid().Cell(0, 22); cell.Style == vt.DefaultStyle() {
				t.Fatalf("the sgr corpus left its first cell unstyled: the SGR did not reach the grid")
			}
		}
	}
}

// benchLinesOf counts the CRLF pairs in a corpus.
func benchLinesOf(data []byte) int {
	n := 0
	for i := 1; i < len(data); i++ {
		if data[i-1] == '\r' && data[i] == '\n' {
			n++
		}
	}
	return n
}
