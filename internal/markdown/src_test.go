package markdown

// Every span a row carries names the source byte its first rune was painted
// from, or -1 when it has none. These tests hold the renderer to that: the
// source holds the rune at the offset, the painted marks carry no offset, and a
// cut or a rewrite never hands a row a byte it did not come from.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"dm/internal/cells"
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
				// A span of nothing but spaces names a rune only when the
				// source holds those spaces at that offset: an indent inside a
				// fence is code the operator can click, and the fixture's diff
				// block has them. What names nothing is a run the painter
				// invented, which the mark roles above cover.
				if strings.TrimSpace(s.Text) == "" && s.Src != noSrc && !strings.HasPrefix(src[s.Src:], s.Text) {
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
		if len(row) == 0 {
			t.Fatalf("row %d is empty, want its code spans", i+1)
		}
		for _, s := range row {
			if s.Role != FenceBody {
				t.Fatalf("row %d span %q has role %v, want FenceBody", i+1, s.Text, s.Role)
			}
		}
		s := row[0]
		if s.Src == noSrc {
			t.Errorf("row %d %q names no rune", i+1, rowText(row))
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

// TestRewrittenSpanCarriesNoOffset proves a span sanitize rewrote names no rune:
// an expanded tab and a dropped control byte both break the one-to-one map onto
// the source. The run the rewrite invented names nothing, and the runs either
// side of it that are still the source's own bytes keep their offsets.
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
		rewritten := 0
		for i, row := range rows {
			for _, s := range row {
				if s.Src == noSrc {
					rewritten++
					continue
				}
				// Whatever a fix names must be a rune the source holds there.
				first, _ := utf8.DecodeRuneInString(s.Text)
				held, _ := utf8.DecodeRuneInString(c[s.Src:])
				if first != held {
					t.Errorf("%q row %d span %s names src byte %d, which holds %q",
						c, i, spanName(s), s.Src, held)
				}
			}
		}
		if rewritten == 0 {
			t.Errorf("%q: no span names nothing, so the rewrite lost nothing", c)
		}
	}
}

// TestTableCellOffsetNamesTheCell proves a table cell's span names the cell's
// first rune, and that neither the two-space gap between two columns nor the
// pad inside a cell costs it any of its own bytes.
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
		at := -1
		for _, s := range rows[0] {
			if s.Role == TableHeader && s.Src != noSrc && strings.HasPrefix(src[s.Src:], want) {
				at = s.Src
				break
			}
		}
		if at < 0 {
			t.Fatalf("header cell %d names no rune for %q in %s", i, want, rowSpanNames(rows[0]))
		}
	}
	// Every named span on the data row is the source's own bytes at its
	// offset, so the x cell and the 12 cell each name their own first rune.
	named := 0
	for _, s := range rows[2] {
		if s.Src == noSrc {
			continue
		}
		named++
		if !strings.HasPrefix(src[s.Src:], s.Text) {
			t.Errorf("data row span %s names src[%d:] = %q", spanName(s), s.Src, src[s.Src:])
		}
	}
	if named != 2 {
		t.Errorf("the data row names %d spans, want the two cells: %s", named, rowSpanNames(rows[2]))
	}
	// The gap between the two header cells is paint.
	for _, s := range rows[0] {
		if s.Role == Text && strings.TrimSpace(s.Text) == "" && s.Src != noSrc {
			t.Errorf("column gap %s names src byte %d, want -1", spanName(s), s.Src)
		}
	}
}

// rowSpanNames writes one row's spans the way a failure reads.
func rowSpanNames(row Row) string {
	var b strings.Builder
	for i, s := range row {
		if i > 0 {
			b.WriteString(" | ")
		}
		b.WriteString(s.Role.String())
		b.WriteByte(':')
		if s.Src == noSrc {
			b.WriteString("-1:")
		} else {
			b.WriteString(strconv.Itoa(s.Src) + ":")
		}
		b.WriteString(strconv.Quote(s.Text))
	}
	return b.String()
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
			"| column one | column two |\n| --- | --- |\n| a long cell value here | another long cell value |\n\n" +
			// The four shapes the round-one findings named: a table with an
			// elided cell, a paragraph past both break kinds, and a fenced
			// block whose line wraps.
			"| name | description |\n| --- | --- |\n| alpha | a very long description that will elide |\n\n" +
			"first line  \nsecond line here\n\n" +
			"first line\nsecond line here\n\n" +
			"```go\nfunc main() {\n\tprintln(\"a fenced line that wraps too\")\n}\n```\n",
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

// verbatimAt says whether a span's text is the source's own bytes at its
// offset. A span that is not verbatim cannot say which rune a later cell inside
// it names, so a fix that keeps the offset must keep this true.
func verbatimAt(src string, s Span) bool {
	if s.Src == noSrc || s.Src < 0 || s.Src+len(s.Text) > len(src) {
		return false
	}
	return src[s.Src:s.Src+len(s.Text)] == s.Text
}

// TestF1TableSecondColumnNamesItsOwnByte proves the two-space gap between two
// table columns and a cell's pad are not source bytes: every named span of a
// data row is the source's own run, so the second column's first cell names the
// byte the operator sees and not one shifted by the gap or the pad.
func TestF1TableSecondColumnNamesItsOwnByte(t *testing.T) {
	const answer = "| name | description |\n| --- | --- |\n| alpha | a very long description that will elide |\n"
	rows := Rows(answer, 34)
	if len(rows) != 3 {
		t.Fatalf("rows = %q", allText(rows))
	}
	data := rows[2]
	named := map[string]int{}
	for _, s := range data {
		if s.Src == noSrc {
			continue
		}
		if !verbatimAt(answer, s) {
			t.Errorf("span %s names src[%d:] = %q, which is not its text",
				spanName(s), s.Src, answer[s.Src:])
		}
		named[s.Text] = s.Src
	}
	// The alpha cell names the alpha bytes, and the description cell names the
	// byte that "a very long" opens on, not one shifted by the gap.
	want := map[string]int{
		"alpha":                      strings.Index(answer, "alpha"),
		"a very long description th": strings.Index(answer, "a very long description"),
	}
	for text, at := range want {
		got, ok := named[text]
		if !ok {
			t.Errorf("the data row holds no named span %q: %s", text, rowSpanNames(data))
			continue
		}
		if got != at {
			t.Errorf("%q names byte %d, want %d", text, got, at)
		}
	}
	// The gap and the eliding ellipsis name nothing.
	for _, s := range data {
		if s.Text == "  " && s.Src != noSrc {
			t.Errorf("the column gap names src byte %d, want -1", s.Src)
		}
		if strings.Trim(s.Text, cells.Ellipsis) == "" && s.Src != noSrc {
			t.Errorf("the elision %q names src byte %d, want -1", s.Text, s.Src)
		}
	}
	if len(named) == 0 {
		t.Error("no span of the data row names a rune")
	}
}

// TestF2ElidingCellNamesNoRunePastTheText proves an ellipsis the width added
// names nothing: it stands where the cell's tail was, so a reader must not count
// it as source cells. A cell the width trimmed with no ellipsis keeps its
// offset, and a cell that is nothing but the ellipsis names nothing.
func TestF2ElidingCellNamesNoRunePastTheText(t *testing.T) {
	const answer = "| description |\n| --- |\n| a very long description that will elide |\n"
	for _, width := range []int{26, 20, 14} {
		rows := Rows(answer, width)
		if len(rows) != 3 {
			t.Fatalf("width %d: rows = %q", width, allText(rows))
		}
		elided := 0
		for _, s := range rows[2] {
			if s.Src == noSrc {
				continue
			}
			if !verbatimAt(answer, s) {
				t.Errorf("width %d: span %s names src[%d:] = %q, which is not its text",
					width, spanName(s), s.Src, answer[s.Src:])
			}
			if strings.Contains(s.Text, cells.Ellipsis) {
				t.Errorf("width %d: span %s holds the ellipsis and names byte %d",
					width, spanName(s), s.Src)
			}
		}
		for _, s := range rows[2] {
			if strings.Contains(s.Text, cells.Ellipsis) {
				elided++
				if s.Src != noSrc {
					t.Errorf("width %d: the eliding %s names src byte %d, want -1",
						width, spanName(s), s.Src)
				}
			}
		}
		if elided == 0 {
			t.Errorf("width %d: the row elided nothing, so the case pins nothing: %s",
				width, rowSpanNames(rows[2]))
		}
	}

	// A cell trimmed with no ellipsis keeps its offset.
	trimmed := Rows("| ab | cd |\n| --- | --- |\n| ef | gh |\n", 12)
	for _, s := range trimmed[2] {
		if s.Src == noSrc {
			continue
		}
		if !verbatimAt("| ab | cd |\n| --- | --- |\n| ef | gh |\n", s) {
			t.Errorf("a trimmed cell %s names a byte that is not its text", spanName(s))
		}
	}
}

// TestF3BreakSpaceNamesNothing proves a line break painted as one space names no
// source rune and breaks the run: every cell after a hard or a soft break names
// its own byte, at a wide width and at a width that wraps the paragraph.
func TestF3BreakSpaceNamesNothing(t *testing.T) {
	for _, c := range []struct {
		name string
		src  string
	}{
		{"hard", "first line  \nsecond line here\n"},
		{"soft", "first line\nsecond line here\n"},
	} {
		for _, width := range []int{48, 34} {
			rows := Rows(c.src, width)
			if len(rows) == 0 {
				t.Fatalf("%s width %d: no rows", c.name, width)
			}
			breaks := 0
			seen := map[string]bool{}
			for i, row := range rows {
				for _, s := range row {
					if s.Src == noSrc {
						if strings.TrimSpace(s.Text) == "" {
							breaks++
						}
						continue
					}
					if !verbatimAt(c.src, s) {
						t.Errorf("%s width %d row %d: span %s names src[%d:] = %q, which is not its text",
							c.name, width, i, spanName(s), s.Src, c.src[s.Src:])
					}
					seen[strings.TrimSpace(s.Text)] = true
				}
			}
			if breaks == 0 {
				t.Errorf("%s width %d: no break space names nothing: %s",
					c.name, width, allText(rows))
			}
			// Every word of the paragraph is named by a span that holds its own
			// first byte, so no cell past the break is off.
			for _, word := range []string{"first line", "second line here"} {
				if !seen[word] {
					t.Errorf("%s width %d: no span holds %q: %s", c.name, width, word, allText(rows))
				}
			}
		}
	}
}

// TestF4CodeRowResumesAtItsOwnByte proves a fenced block row that wraps names the
// byte it resumes at, whether the line is indented or not: the indent the
// renderer lays on names nothing, and the code beside it names its own first
// byte. A tab-indented fence names every row the same way.
func TestF4CodeRowResumesAtItsOwnByte(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"plain", "```bash\ngit show HEAD -m --first-parent -- internal/sinview/paint.go\n```\n"},
		{"indented", "```go\n    a fenced line that wraps over the width of the pane here\n```\n"},
		{"tab indented", "```go\nfunc main() {\n\tprintln(\"a fenced line that wraps too\")\n}\n```\n"},
	}
	for _, c := range cases {
		for _, width := range []int{30, 46} {
			rows := Rows(c.src, width)
			namedRows := map[int]bool{}
			for i, row := range rows {
				for _, s := range row {
					if s.Role != FenceBody || s.Src == noSrc {
						continue
					}
					namedRows[i] = true
					if !verbatimAt(c.src, s) {
						t.Errorf("%s width %d row %d: span %s names src[%d:] = %q, which is not its text",
							c.name, width, i, spanName(s), s.Src, c.src[s.Src:])
					}
				}
			}
			// Every body row names at least one rune, and each row's named byte
			// is further into the source than the row before it.
			last := -1
			for i, row := range rows {
				if len(row) == 0 || row[len(row)-1].Role != FenceBody && row[0].Role != FenceBody {
					continue
				}
				if row[0].Role == FenceLabel {
					continue
				}
				if !namedRows[i] {
					t.Errorf("%s width %d row %d names no rune: %s", c.name, width, i, rowSpanNames(row))
					continue
				}
				at := -1
				for _, s := range row {
					if s.Role == FenceBody && s.Src != noSrc {
						at = s.Src
						break
					}
				}
				if at >= 0 && last >= 0 && at <= last {
					t.Errorf("%s width %d row %d names byte %d, which does not follow %d",
						c.name, width, i, at, last)
				}
				if at >= 0 {
					last = at
				}
			}
		}
	}
}
