package markdown

// Every span a row carries names the source byte its first rune was painted
// from, or -1 when it has none. These tests hold the renderer to that: the
// source holds the rune at the offset, the painted marks carry no offset, and a
// cut or a rewrite never hands a row a byte it did not come from.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// fixture is the fixture answer, read once for the offset tests.
func fixture(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("testdata", "fixture.md"))
	if err != nil {
		t.Fatalf("%v: the fixture answer is missing", err)
	}
	return string(src)
}

// spanName writes one span the way a failure reads.
func spanName(s Span) string {
	return s.Role.String() + ":" + s.Text
}

// TestSourceOffsetsNameTheirRune proves every span that names an offset names
// the byte its first rune came from, over the whole fixture at both golden
// widths.
func TestSourceOffsetsNameTheirRune(t *testing.T) {
	src := fixture(t)
	for _, width := range goldenWidths {
		real, none := 0, 0
		for i, row := range Rows(src, width) {
			for _, s := range row {
				if s.Src == noSrc {
					none++
					continue
				}
				real++
				if s.Src < 0 || s.Src >= len(src) {
					t.Errorf("width %d row %d span %s: Src %d is outside the source",
						width, i, spanName(s), s.Src)
					continue
				}
				painted, _ := utf8.DecodeRuneInString(s.Text)
				held, _ := utf8.DecodeRuneInString(src[s.Src:])
				if painted != held {
					t.Errorf("width %d row %d span %s: src[%d:] holds %q, not %q",
						width, i, spanName(s), s.Src, held, painted)
				}
			}
		}
		if real == 0 {
			t.Errorf("width %d: no span carries an offset", width)
		}
		t.Logf("width %d: %d spans name a rune, %d name none", width, real, none)
	}
}

// TestPaintedMarksCarryNoOffset proves the renderer's own paint names no rune:
// a list marker, the quote prefix, a rule or the rule under a table, a fence's
// language label, a separator row and the list indent all read -1.
func TestPaintedMarksCarryNoOffset(t *testing.T) {
	src := fixture(t)
	marks := map[Role]bool{
		Bullet:     true,
		Quote:      true,
		Rule:       true,
		FenceLabel: true,
	}
	for _, width := range goldenWidths {
		seen := 0
		for i, row := range Rows(src, width) {
			for _, s := range row {
				if marks[s.Role] && s.Src != noSrc {
					t.Errorf("width %d row %d: %v %q names src byte %d, want -1",
						width, i, s.Role, s.Text, s.Src)
				}
				if marks[s.Role] {
					seen++
				}
				// A row that holds only a space, or only a space-lead indent,
				// is paint the renderer laid down.
				if strings.TrimSpace(s.Text) == "" && s.Src != noSrc {
					t.Errorf("width %d row %d: painted space %q names src byte %d, want -1",
						width, i, s.Text, s.Src)
				}
			}
		}
		if seen == 0 {
			t.Errorf("width %d: the fixture painted no mark to check", width)
		}
	}
}

// TestWrappedRowOffsetsIncrease proves a wrapped paragraph hands each row the
// offset of the rune it opens on: the body span of every row starts further
// into the source than the body span of the row before.
func TestWrappedRowOffsetsIncrease(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"prose", "A sentence long enough to wrap over three rows at thirty columns wide.\n"},
		{"quote", "> A quoted sentence long enough to wrap over three rows at this width.\n"},
		{"bullet", "- A bulleted sentence long enough to wrap over three rows at this width.\n"},
		{"ordered", "1. An ordered sentence long enough to wrap over three rows at this width.\n"},
		{"emphasis", "Plain words then **bold words that wrap over another row or two** end.\n"},
	}
	for _, c := range cases {
		rows := Rows(c.src, 30)
		last, checked := noSrc, 0
		for i, row := range rows {
			at := noSrc
			for _, s := range row {
				if s.Src != noSrc {
					at = s.Src
					break
				}
			}
			if at == noSrc {
				t.Errorf("%s: row %d names no rune: %q", c.name, i, rowText(row))
				continue
			}
			if last != noSrc {
				checked++
				if at <= last {
					t.Errorf("%s: row %d body offset %d does not follow %d: %q",
						c.name, i, at, last, rowText(row))
				}
			}
			last = at
		}
		if checked == 0 {
			t.Errorf("%s: no wrapped row to check", c.name)
		}
	}
}

// TestPrefixThenBodyOffset proves a row whose first span is a painted prefix
// still names the right body rune: the marker does not shift the body's offset
// onto the marker's own cells.
func TestPrefixThenBodyOffset(t *testing.T) {
	for _, c := range []struct {
		src  string
		word string
	}{
		{"- item text\n", "item"},
		{"> quoted text\n", "quoted"},
		{"1. ordered text\n", "ordered"},
		{"> - nested quoted text\n", "nested"},
	} {
		row := Rows(c.src, 80)[0]
		if len(row) < 2 {
			t.Fatalf("%q: row = %+v, want a prefix then body", c.src, row)
		}
		if row[0].Src != noSrc {
			t.Errorf("%q: prefix %q names src byte %d, want -1", c.src, row[0].Text, row[0].Src)
		}
		body := row[len(row)-1]
		if body.Src == noSrc {
			t.Fatalf("%q: body %q names no rune", c.src, body.Text)
		}
		if !strings.HasPrefix(c.src[body.Src:], c.word) {
			t.Errorf("%q: body names src[%d:] = %q, want it to open %q",
				c.src, body.Src, c.src[body.Src:], c.word)
		}
	}
}

// TestLinkTextOffsetNamesTheText proves a link's text names its own first rune,
// not the bracket that opened the link and not the destination that followed
// it. An autolink's label names its own first byte the same way.
func TestLinkTextOffsetNamesTheText(t *testing.T) {
	src := "see [tap me](https://example.com/x) now\n"
	span, ok := findRole(Rows(src, 80), Link)
	if !ok || span.Text != "tap me" {
		t.Fatalf("link span = %+v (found %v)", span, ok)
	}
	if !strings.HasPrefix(src[span.Src:], "tap me") {
		t.Errorf("link names src[%d:] = %q, want it to open %q",
			span.Src, src[max(0, span.Src):], "tap me")
	}
	for _, c := range []struct {
		src   string
		label string
	}{
		{"see <https://example.com/x> now\n", "https://example.com/x"},
		{"see https://example.com/y now\n", "https://example.com/y"},
	} {
		span, ok := findRole(Rows(c.src, 80), Link)
		if !ok || span.Text != c.label {
			t.Fatalf("%q: link span = %+v (found %v)", c.src, span, ok)
		}
		if !strings.HasPrefix(c.src[span.Src:], c.label) {
			t.Errorf("%q: link names src[%d:] = %q, want it to open %q",
				c.src, span.Src, c.src[span.Src:], c.label)
		}
	}
}

// TestCodeFenceLineOffsets proves every code line of a fenced block names its
// own first byte, so a row deep in the block still points where it was written.
func TestCodeFenceLineOffsets(t *testing.T) {
	src := "```go\nfirst line\nsecond line\nthird line\n```\n"
	rows := Rows(src, 80)
	if len(rows) != 4 {
		t.Fatalf("rows = %q", allText(rows))
	}
	last := -1
	for i, row := range rows[1:] {
		if len(row) != 1 || row[0].Role != FenceBody {
			t.Fatalf("row %d = %+v, want one FenceBody span", i+1, row)
		}
		s := row[0]
		if s.Src == noSrc {
			t.Errorf("row %d %q names no rune", i+1, s.Text)
			continue
		}
		if !strings.HasPrefix(src[s.Src:], s.Text) {
			t.Errorf("row %d names src[%d:] = %q, want it to open %q",
				i+1, s.Src, src[s.Src:], s.Text)
		}
		if s.Src <= last {
			t.Errorf("row %d offset %d does not follow %d", i+1, s.Src, last)
		}
		last = s.Src
	}
}

// TestCodeFenceWrapKeepsTheOffset proves a wrapped code row names the byte its
// own text resumes at, and a row whose hanging indent opens it names the same
// byte rather than the indent.
func TestCodeFenceWrapKeepsTheOffset(t *testing.T) {
	src := "```bash\ngit show HEAD -m --first-parent -- internal/sinview/paint.go\n```\n"
	rows := Rows(src, 30)
	if len(rows) < 3 {
		t.Fatalf("no wrapped code row: %q", allText(rows))
	}
	for i, row := range rows[1:] {
		body := row[len(row)-1]
		at := body.Src
		if at == noSrc {
			t.Errorf("wrapped row %d %q names no rune", i, body.Text)
			continue
		}
		trimmed := strings.TrimLeft(body.Text, " ")
		if !strings.HasPrefix(src[at:], trimmed) {
			t.Errorf("wrapped row %d names src[%d:] = %q, want it to open %q",
				i, at, src[at:], trimmed)
		}
	}
}

// TestCodeSpanOffsetNamesTheCode proves a code span names its first rune, not
// the backtick that opened it and not the space CommonMark stripped from either
// edge. A span whose soft break became a space names no rune at all, because
// the painted bytes are no longer the source bytes.
func TestCodeSpanOffsetNamesTheCode(t *testing.T) {
	for _, c := range []struct {
		src  string
		text string
	}{
		{"a `code` b\n", "code"},
		{"a `  code  ` b\n", "code"},
		{"a `` code `` b\n", "code"},
		{"a ` code more ` b\n", "code more"},
	} {
		rows := Rows(c.src, 80)
		span, ok := findRole(rows, Code)
		if !ok {
			t.Fatalf("%q: no Code span in %q", c.src, allText(rows))
		}
		if span.Text != c.text {
			t.Fatalf("%q: code span = %q, want %q", c.src, span.Text, c.text)
		}
		if span.Src == noSrc {
			t.Fatalf("%q: code span names no rune", c.src)
		}
		if !strings.HasPrefix(c.src[span.Src:], c.text) {
			t.Errorf("%q: src[%d:] = %q, want it to open %q",
				c.src, span.Src, c.src[span.Src:], c.text)
		}
		if c.src[span.Src] == '`' {
			t.Errorf("%q: code span names the backtick at %d", c.src, span.Src)
		}
	}
	// A soft break inside a code span becomes a space the source does not hold,
	// so the span names no rune.
	rows := Rows("a `code\nmore` b\n", 80)
	span, ok := findRole(rows, Code)
	if !ok {
		t.Fatalf("no Code span in %q", allText(rows))
	}
	if span.Text != "code more" {
		t.Fatalf("code span = %q, want %q", span.Text, "code more")
	}
	if span.Src != noSrc {
		t.Errorf("a code span with a rewritten break names src byte %d, want -1", span.Src)
	}
}

// TestRewrittenSpanCarriesNoOffset proves a span sanitize rewrote names no
// rune: an expanded tab and a dropped control byte both break the one-to-one
// map onto the source.
func TestRewrittenSpanCarriesNoOffset(t *testing.T) {
	for _, c := range []string{
		"a\tb prose\n",
		"prose with a \x1b[31m escape\n",
		"```text\ncode\twith a tab\n```\n",
	} {
		rows := Rows(c, 80)
		if len(rows) == 0 {
			t.Fatalf("%q: no rows to check", c)
		}
		for i, row := range rows {
			for _, s := range row {
				if s.Src != noSrc {
					t.Errorf("%q row %d span %s names src byte %d, want -1",
						c, i, spanName(s), s.Src)
				}
			}
		}
	}
}

// TestTableCellOffsetNamesTheCell proves a table cell's span names the cell's
// first rune, and that the pad inside the span and the gap between two columns
// cost it nothing.
func TestTableCellOffsetNamesTheCell(t *testing.T) {
	src := "| name | count |\n| --- | --- |\n| x | 12 |\n"
	rows := Rows(src, 80)
	if len(rows) != 3 {
		t.Fatalf("rows = %q", allText(rows))
	}
	header := spansWithRole(rows[0], TableHeader)
	if len(header) != 2 {
		t.Fatalf("header cells = %q", header)
	}
	for i, want := range []string{"name", "count"} {
		cell := rows[0][i*2]
		if cell.Role != TableHeader || !strings.HasPrefix(cell.Text, want) {
			t.Fatalf("span %d = %s, want the %q cell", i, spanName(cell), want)
		}
		if cell.Src == noSrc {
			t.Fatalf("cell %q names no rune", want)
		}
		if !strings.HasPrefix(src[cell.Src:], want+" ") {
			t.Errorf("cell %q names src[%d:] = %q", want, cell.Src, src[cell.Src:])
		}
	}
	data := rows[2]
	if len(data) != 1 {
		t.Fatalf("data row = %s, want one span", rowText(rows[2]))
	}
	if data[0].Src == noSrc || !strings.HasPrefix(src[data[0].Src:], "x | 12") {
		t.Errorf("data row names src[%d:] = %q, want the x cell",
			data[0].Src, src[max(0, data[0].Src):])
	}
	// The gap between the two header cells is paint.
	gap := rows[0][1]
	if strings.TrimSpace(gap.Text) != "" || gap.Src != noSrc {
		t.Errorf("column gap = %s, want painted space with -1", spanName(gap))
	}
}

// TestEveryOffsetNamesItsRuneOverTheWidths proves the invariant holds while the
// width forces wraps, elisions and dropped columns: over a spread of widths,
// every span that names an offset names the byte its first rune came from.
func TestEveryOffsetNamesItsRuneOverTheWidths(t *testing.T) {
	srcs := []string{
		fixture(t),
		"# A heading that runs long enough to wrap at forty columns wide\n\n" +
			"A paragraph with **bold text** and `inline code` and a verylongwordthatcannotbreak anywhere at all, plus a [link](https://example.com/a/very/long/target) inside.\n\n" +
			"- a bullet with a long tail that must wrap onto a second row\n" +
			"  - a nested bullet with a long tail that must wrap too\n" +
			"1. an ordered item with a long tail that must wrap onto another row\n\n" +
			"> a quote that runs long enough that it has to wrap within the width\n\n" +
			"```go\n\tindented := \"a code line long enough that it must hard break at forty\"\n```\n\n" +
			"| column one | column two |\n| --- | --- |\n| a long cell value here | another long cell value |\n",
	}
	for _, src := range srcs {
		for width := 1; width <= 100; width++ {
			for i, row := range Rows(src, width) {
				for _, s := range row {
					if s.Src == noSrc {
						continue
					}
					if s.Src < 0 || s.Src >= len(src) {
						t.Fatalf("width %d row %d span %s: Src %d is outside the source",
							width, i, spanName(s), s.Src)
					}
					painted, _ := utf8.DecodeRuneInString(s.Text)
					held, _ := utf8.DecodeRuneInString(src[s.Src:])
					if painted != held {
						t.Fatalf("width %d row %d span %s: src[%d:] holds %q, not %q",
							width, i, spanName(s), s.Src, held, painted)
					}
				}
			}
		}
	}
}
