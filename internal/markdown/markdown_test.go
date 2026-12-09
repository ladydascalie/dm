package markdown

import (
	"strings"
	"testing"

	"dm/internal/cells"
)

// rowText joins a row's spans so a test reads the line the reader sees.
func rowText(row Row) string {
	var b strings.Builder
	for _, s := range row {
		b.WriteString(s.Text)
	}
	return b.String()
}

// allText joins every row.
func allText(rows []Row) string {
	var b strings.Builder
	for _, row := range rows {
		b.WriteString(rowText(row))
		b.WriteString("\n")
	}
	return b.String()
}

// spansWithRole returns the texts of the row's spans that carry role.
func spansWithRole(row Row, role Role) []string {
	var out []string
	for _, s := range row {
		if s.Role == role {
			out = append(out, s.Text)
		}
	}
	return out
}

// findRole returns the first span of the rows holding role.
func findRole(rows []Row, role Role) (Span, bool) {
	for _, row := range rows {
		for _, s := range row {
			if s.Role == role {
				return s, true
			}
		}
	}
	return Span{}, false
}

// TestInlineRoles proves emphasis and a code span keep their names and lose
// their punctuation.
func TestInlineRoles(t *testing.T) {
	t.Parallel()
	rows := Rows("a *slanted* and **heavy** and `code` end\n", 80)
	if got, want := allText(rows), "a slanted and heavy and code end\n"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	for role, want := range map[Role]string{Italic: "slanted", Bold: "heavy", Code: "code"} {
		span, ok := findRole(rows, role)
		if !ok {
			t.Fatalf("no %v span in %q", role, allText(rows))
		}
		if span.Text != want {
			t.Errorf("%v span = %q, want %q", role, span.Text, want)
		}
	}
	for _, mark := range []string{"*", "**", "`"} {
		if strings.Contains(allText(rows), mark) {
			t.Errorf("punctuation %q survived in %q", mark, allText(rows))
		}
	}
}

// TestFenceJSON proves a fenced block opens with its language and then holds
// its code, indentation and all.
func TestFenceJSON(t *testing.T) {
	t.Parallel()
	src := "```json\n{\n  \"a\": 1\n}\n```\n"
	rows := Rows(src, 80)
	label, ok := findRole(rows, FenceLabel)
	if !ok || label.Text != "json" {
		t.Fatalf("label = %+v (found %v), want json", label, ok)
	}
	if rows[0][0].Role != FenceLabel {
		t.Fatalf("label is not the first span: %+v", rows[0])
	}
	body := ""
	for _, row := range rows[1:] {
		body += rowText(row) + "\n"
	}
	if want := "{\n  \"a\": 1\n}\n"; body != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
	for _, row := range rows[1:] {
		for _, s := range row {
			if s.Role != FenceBody {
				t.Errorf("body row holds role %v: %+v", s.Role, row)
			}
		}
	}
}

// TestFenceKeepsIndent proves a wrapped code row keeps the indentation the
// line was written with.
func TestFenceKeepsIndent(t *testing.T) {
	t.Parallel()
	rows := Rows("```go\n\tdeep := \"a long value that must wrap over one narrow row\"\n```\n", 40)
	body := rows[1:]
	if len(body) < 2 {
		t.Fatalf("want a wrapped code body, got %d rows", len(body))
	}
	indent := "    "
	for _, row := range body {
		if !strings.HasPrefix(rowText(row), indent) {
			t.Errorf("row lost its indentation: %q", rowText(row))
		}
	}
}

// TestBlockShapes proves a heading, a bullet list, an ordered list, a quote
// and a rule each paint their own shape.
func TestBlockShapes(t *testing.T) {
	t.Parallel()
	t.Run("heading", func(t *testing.T) {
		rows := Rows("## What changed\n", 80)
		if len(rows) != 1 || !strings.HasPrefix(rowText(rows[0]), "What changed") {
			t.Fatalf("rows = %q", allText(rows))
		}
		for _, s := range rows[0] {
			if s.Role != Heading2 {
				t.Errorf("heading span role = %v", s.Role)
			}
		}
	})
	t.Run("bullet", func(t *testing.T) {
		rows := Rows("- one\n  - two\n", 80)
		if len(rows) != 2 {
			t.Fatalf("rows = %q", allText(rows))
		}
		if got := spansWithRole(rows[0], Bullet); len(got) != 1 || got[0] != "• " {
			t.Errorf("top marker = %q", got)
		}
		second := rowText(rows[1])
		if !strings.HasPrefix(second, "  • two") {
			t.Errorf("nested item = %q, want a two-cell indent", second)
		}
	})
	t.Run("ordered", func(t *testing.T) {
		rows := Rows("1. one\n2. two\n", 80)
		if len(rows) != 2 {
			t.Fatalf("rows = %q", allText(rows))
		}
		for i, want := range []string{"1. ", "2. "} {
			if got := spansWithRole(rows[i], Bullet); len(got) != 1 || got[0] != want {
				t.Errorf("marker %d = %q, want %q", i, got, want)
			}
		}
	})
	t.Run("quote", func(t *testing.T) {
		rows := Rows("> quoted\n", 80)
		if len(rows) != 1 {
			t.Fatalf("rows = %q", allText(rows))
		}
		if got := spansWithRole(rows[0], Quote); len(got) != 1 || got[0] != "│ " {
			t.Errorf("quote prefix = %q", got)
		}
		if got := rowText(rows[0]); got != "│ quoted" {
			t.Errorf("quote row = %q", got)
		}
	})
	t.Run("nested quote", func(t *testing.T) {
		rows := Rows("> > deeper\n", 80)
		if len(rows) != 1 || rowText(rows[0]) != "│ │ deeper" {
			t.Errorf("nested quote = %q", allText(rows))
		}
	})
	t.Run("rule", func(t *testing.T) {
		rows := Rows("---\n", 40)
		if len(rows) != 1 {
			t.Fatalf("rows = %q", allText(rows))
		}
		for _, s := range rows[0] {
			if s.Role != Rule {
				t.Errorf("rule span role = %v", s.Role)
			}
			if strings.Trim(s.Text, "─") != "" {
				t.Errorf("rule text = %q", s.Text)
			}
		}
	})
}

// TestLinkTextOnly proves a link keeps its text and drops its destination.
func TestLinkTextOnly(t *testing.T) {
	t.Parallel()
	rows := Rows("see [tap me](https://example.com/x) now\n", 80)
	text := allText(rows)
	if text != "see tap me now\n" {
		t.Fatalf("text = %q", text)
	}
	if strings.Contains(text, "example.com") {
		t.Fatalf("destination survived: %q", text)
	}
}

// TestFencePaintsNoControlByte proves an escape sequence and a tab reach a row
// as paint, never as a byte the terminal reads.
func TestFencePaintsNoControlByte(t *testing.T) {
	t.Parallel()
	src := "```text\na\tb\nred\x1b[31mno\n```\n"
	rows := Rows(src, 80)
	text := allText(rows)
	for _, want := range []string{"a   b", "red[31mno"} {
		if !strings.Contains(text, want) {
			t.Errorf("want %q in %q", want, text)
		}
	}
	for _, row := range rows {
		for _, r := range rowText(row) {
			if isControl(r) {
				t.Errorf("control byte %#02x reached a row: %q", r, rowText(row))
			}
		}
	}
}

// TestRowsFit proves every row fits the width it was handed, over the mixed
// markdown an agent writes.
func TestRowsFit(t *testing.T) {
	t.Parallel()
	src := strings.Join([]string{
		"# A heading that runs long enough to wrap at forty columns wide",
		"",
		"A paragraph with **bold text** and `inline code` and a verylongwordthatcannotbreak anywhere at all, plus a [link](https://example.com/a/very/long/target) inside.",
		"",
		"- a bullet with a long tail that must wrap onto a second row",
		"  - a nested bullet with a long tail that must wrap too",
		"1. an ordered item with a long tail that must wrap onto another row",
		"",
		"> a quote that runs long enough that it has to wrap within the width",
		"",
		"```go",
		"\tindented := \"a code line long enough that it must hard break at forty\"",
		"```",
		"",
		"| column one | column two |",
		"| --- | --- |",
		"| a long cell value here | another long cell value |",
	}, "\n")
	widths := []int{40, 80}
	for width := 1; width <= 40; width++ {
		widths = append(widths, width)
	}
	for _, width := range widths {
		for i, row := range Rows(src, width) {
			if got := spansCells(row); got > width {
				t.Errorf("width %d row %d is %d cells: %q", width, i, got, rowText(row))
			}
			for _, r := range rowText(row) {
				if isControl(r) {
					t.Errorf("width %d row %d holds control %#02x", width, i, r)
				}
			}
		}
	}
}

// TestTablePlainText proves a table reaches a row as aligned plain text: the
// columns are padded in spaces, and no pipe or alignment row survives.
func TestTablePlainText(t *testing.T) {
	t.Parallel()
	rows := Rows("| name | count |\n| --- | --- |\n| x | 12 |\n", 80)
	lines := strings.Split(strings.TrimSuffix(allText(rows), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("table rows = %q", lines)
	}
	if lines[0] != "name  count" || lines[2] != "x     12" {
		t.Fatalf("aligned lines = %q", lines)
	}
	if strings.Trim(lines[1], "─") != "" || lines[1] == "" {
		t.Fatalf("rule row = %q, want a run of ─", lines[1])
	}
	if strings.Contains(allText(rows), "|") || strings.Contains(allText(rows), "---") {
		t.Errorf("table markup survived: %q", allText(rows))
	}
}

// TestTableHeader proves a table reads as a header, a rule, then data: the
// header's cells carry TableHeader, the rule follows it, and the alignment row
// is swallowed.
func TestTableHeader(t *testing.T) {
	t.Parallel()
	rows := Rows("| name | count |\n| --- | --- |\n| x | 12 |\n", 80)
	if len(rows) != 3 {
		t.Fatalf("rows = %q", allText(rows))
	}
	got := spansWithRole(rows[0], TableHeader)
	if len(got) != 2 || got[0] != "name" || got[1] != "count" {
		t.Fatalf("header cells = %q", got)
	}
	if spansWithRole(rows[2], TableHeader) != nil {
		t.Errorf("a data cell carries TableHeader: %+v", rows[2])
	}
	for _, span := range rows[1] {
		if span.Role != Rule {
			t.Errorf("rule row holds role %v: %+v", span.Role, rows[1])
		}
	}
	if rowText(rows[2]) != "x     12" {
		t.Errorf("data row = %q", rowText(rows[2]))
	}
}

// TestBlockSeparation proves the fixture's shapes: one blank row between two
// sibling blocks, none at the very start or end, and none inside a list.
func TestBlockSeparation(t *testing.T) {
	t.Parallel()
	assertRows := func(t *testing.T, rows []Row, want ...string) {
		t.Helper()
		if len(rows) != len(want) {
			t.Fatalf("rows = %q, want %q", allText(rows), want)
		}
		for i, w := range want {
			if rowText(rows[i]) != w {
				t.Errorf("row %d = %q, want %q", i, rowText(rows[i]), w)
			}
		}
	}
	t.Run("paragraph to paragraph", func(t *testing.T) {
		rows := Rows("First paragraph.\n\nSecond paragraph.\n", 80)
		assertRows(t, rows, "First paragraph.", " ", "Second paragraph.")
		if len(rows[1]) != 1 || rows[1][0].Role != Text || rows[1][0].Text != " " {
			t.Fatalf("separator = %#v, want one Text span holding a space", rows[1])
		}
	})
	t.Run("paragraph to ordered list", func(t *testing.T) {
		rows := Rows("A paragraph.\n\n1. one\n2. two\n", 80)
		assertRows(t, rows, "A paragraph.", " ", "1. one", "2. two")
	})
	t.Run("two lists", func(t *testing.T) {
		rows := Rows("- a\n- b\n\n1. c\n2. d\n", 80)
		assertRows(t, rows, "• a", "• b", " ", "1. c", "2. d")
	})
	t.Run("rule to paragraph", func(t *testing.T) {
		rows := Rows("---\n\nAfter the rule.\n", 80)
		assertRows(t, rows, strings.Repeat("─", 80), " ", "After the rule.")
		for _, span := range rows[0] {
			if span.Role != Rule {
				t.Errorf("rule row holds role %v", span.Role)
			}
		}
	})
	t.Run("list items adjacent", func(t *testing.T) {
		rows := Rows("- a\n- b\n- c\n", 80)
		assertRows(t, rows, "• a", "• b", "• c")
		for i, row := range rows {
			if blankRow(row) {
				t.Errorf("blank row inside the list at %d", i)
			}
		}
	})
	t.Run("no blank at start or end", func(t *testing.T) {
		rows := Rows("\n\nFirst.\n\n---\n\n", 80)
		if len(rows) == 0 {
			t.Fatal("no rows")
		}
		if blankRow(rows[0]) || blankRow(rows[len(rows)-1]) {
			t.Fatalf("rows open or close blank: %q", allText(rows))
		}
	})
	t.Run("heading glues to its block", func(t *testing.T) {
		rows := Rows("## Title\n\nBody under the heading.\n", 80)
		assertRows(t, rows, "Title", "Body under the heading.")
	})
}

// TestHeadingLevels proves h1, h2 and h3 keep their level and h4 and deeper
// fold into Heading3.
func TestHeadingLevels(t *testing.T) {
	t.Parallel()
	rows := Rows("# One\n\n## Two\n\n### Three\n\n#### Four\n\n##### Five\n", 80)
	want := []struct {
		text string
		role Role
	}{
		{"One", Heading1},
		{"", 0},
		{"Two", Heading2},
		{"", 0},
		{"Three", Heading3},
		{"", 0},
		{"Four", Heading3},
		{"", 0},
		{"Five", Heading3},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %q", allText(rows))
	}
	for i, w := range want {
		if w.text == "" {
			if !blankRow(rows[i]) {
				t.Errorf("row %d = %q, want a separator", i, rowText(rows[i]))
			}
			continue
		}
		if got := rowText(rows[i]); got != w.text {
			t.Errorf("row %d = %q, want %q", i, got, w.text)
		}
		for _, span := range rows[i] {
			if span.Role != w.role {
				t.Errorf("%q span role = %v, want %v", w.text, span.Role, w.role)
			}
		}
	}
}

// TestSeparatedRowsFitTheWidth proves the new separators and the table rule keep
// the width contract at the two fixture widths.
func TestSeparatedRowsFitTheWidth(t *testing.T) {
	t.Parallel()
	src := strings.Join([]string{
		"## Table",
		"",
		"| Column | Type | Notes |",
		"| --- | --- | --- |",
		"| `turnGap` | const int | blank rows around a human turn |",
		"",
		"Two paragraphs here.",
		"",
		"And a second one with **bold** and `code`.",
		"",
		"1. one",
		"2. two",
		"",
		"A closing paragraph.",
	}, "\n")
	for _, width := range []int{40, 80} {
		rows := Rows(src, width)
		if len(rows) == 0 {
			t.Fatalf("%d cols: no rows", width)
		}
		if blankRow(rows[0]) || blankRow(rows[len(rows)-1]) {
			t.Errorf("%d cols: rows open or close blank", width)
		}
		for i, row := range rows {
			if got := spansCells(row); got > width {
				t.Errorf("%d cols: row %d is %d cells: %q", width, i, got, rowText(row))
			}
			if blankRow(row) && (len(row) != 1 || row[0].Text != " ") {
				t.Errorf("%d cols: separator %d = %#v", width, i, row)
			}
		}
	}
}

// TestEmpty proves an empty answer yields no rows, so the caller paints none.
func TestEmpty(t *testing.T) {
	t.Parallel()
	for _, src := range []string{"", "   \n\t\n", "\x1b"} {
		if rows := Rows(src, 80); len(rows) != 0 {
			t.Errorf("Rows(%q) = %d rows", src, len(rows))
		}
	}
}

// TestRawHTMLIsText proves raw HTML reaches a row as its own text, never as a
// shape the caller might paint.
func TestRawHTMLIsText(t *testing.T) {
	t.Parallel()
	rows := Rows("before <b>loud</b> after\n\n<div>x</div>\n", 80)
	text := allText(rows)
	for _, want := range []string{"<b>loud</b>", "<div>x</div>"} {
		if !strings.Contains(text, want) {
			t.Errorf("want %q as text in %q", want, text)
		}
	}
	for _, row := range rows {
		for _, s := range row {
			if s.Role != Text {
				t.Errorf("raw HTML span role = %v", s.Role)
			}
		}
	}
}

// leadSpaces is how many cells of indentation a row opens with.
func leadSpaces(row Row) int {
	text := rowText(row)
	return len(text) - len(strings.TrimLeft(text, " "))
}

// TestListItemHang proves a wrapped continuation starts under the item's own
// text: a bullet's marker is two cells, `1. ` is three and `10. ` is four.
func TestListItemHang(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"ordered", "1. an ordered item with a tail long enough to wrap at forty\n", 3},
		{"two digit", "10. an ordered item with a tail long enough to wrap at forty\n", 4},
		{"bullet", "- a bullet item with a tail long enough to wrap at forty\n", 2},
	}
	for _, c := range cases {
		rows := Rows(c.src, 40)
		if len(rows) < 2 {
			t.Fatalf("%s: want a wrapped row, rows = %q", c.name, allText(rows))
		}
		for i, row := range rows[1:] {
			if got := leadSpaces(row); got != c.want {
				t.Errorf("%s: continuation %d hangs at %d, want %d: %q", c.name, i, got, c.want, rowText(row))
			}
		}
	}
}

// TestNestedItemHangsInsideItsLevel proves a nested item hangs at its parent's
// marker width, not at an absolute two cells, and that its own wrap hangs one
// marker further in again.
func TestNestedItemHangsInsideItsLevel(t *testing.T) {
	t.Parallel()
	src := "1. parent text that is long enough to wrap at forty columns\n" +
		"   1. nested text that is long enough to wrap at forty too\n"
	rows := Rows(src, 40)
	nested := -1
	for i, row := range rows {
		text := strings.TrimLeft(rowText(row), " ")
		if strings.HasPrefix(text, "1. nested") && leadSpaces(row) == 3 {
			nested = i
		}
	}
	if nested < 0 {
		t.Fatalf("no nested item at three cells: %q", allText(rows))
	}
	if nested+1 >= len(rows) {
		t.Fatalf("nested item did not wrap: %q", allText(rows))
	}
	if got := leadSpaces(rows[nested+1]); got != 6 {
		t.Errorf("nested continuation hangs at %d, want 6: %q", got, rowText(rows[nested+1]))
	}
}

// TestQuoteBlankCarriesThePrefix proves a blank row between two paragraphs of
// one quote keeps the quote's prefix, so the quote never breaks in two.
func TestQuoteBlankCarriesThePrefix(t *testing.T) {
	t.Parallel()
	rows := Rows("> first paragraph.\n>\n> second paragraph.\n", 80)
	if len(rows) != 3 {
		t.Fatalf("rows = %q", allText(rows))
	}
	for i, row := range rows {
		if got := spansWithRole(row, Quote); len(got) != 1 || got[0] != "│ " {
			t.Errorf("row %d carries quote prefix %q: %q", i, got, rowText(row))
		}
	}
	if got := rowText(rows[1]); got != "│ " {
		t.Errorf("separator = %q, want the quote prefix alone", got)
	}
}

// TestNestedQuoteBlankCarriesBothPrefixes proves a blank row inside a nested
// quote carries one prefix per level it sits under.
func TestNestedQuoteBlankCarriesBothPrefixes(t *testing.T) {
	t.Parallel()
	rows := Rows("> > first paragraph.\n> >\n> > second paragraph.\n", 80)
	if len(rows) != 3 {
		t.Fatalf("rows = %q", allText(rows))
	}
	if got := spansWithRole(rows[1], Quote); len(got) != 1 || got[0] != "│ │ " {
		t.Errorf("separator = %q, want both prefixes", rowText(rows[1]))
	}
}

// TestTableCellElides proves a cell the column cannot hold ends in the
// ellipsis, and its row still paints exactly the width it was given.
func TestTableCellElides(t *testing.T) {
	t.Parallel()
	rows := Rows("| header |\n| --- |\n| a cell value that will not fit the row |\n", 20)
	if len(rows) != 3 {
		t.Fatalf("rows = %q", allText(rows))
	}
	cell := rowText(rows[2])
	if !strings.HasSuffix(cell, cells.Ellipsis) {
		t.Errorf("clipped cell = %q, want the ellipsis at the end", cell)
	}
	if got := spansCells(rows[2]); got != 20 {
		t.Errorf("clipped row is %d cells, want 20: %q", got, cell)
	}
}

// TestTableElidedCellKeepsColumnsAligned proves a column after an elided cell
// still starts where it would have, so a numbers column stays aligned.
func TestTableElidedCellKeepsColumnsAligned(t *testing.T) {
	t.Parallel()
	src := "| kind | value |\n| --- | --- |\n| averyverylongkind | 12 |\n"
	rows := Rows(src, 20)
	data := rowText(rows[2])
	if !strings.HasSuffix(strings.Fields(data)[0], cells.Ellipsis) {
		t.Fatalf("first cell was not elided: %q", data)
	}
	if !strings.HasSuffix(data, " 12") {
		t.Errorf("numbers column lost its place: %q", data)
	}
	if got := cells.Cells(data[:strings.Index(data, "12")]); got != 15 {
		t.Errorf("numbers column starts at %d, want 15: %q", got, data)
	}
}

// TestTableDropsTrailingColumn proves a width that cannot hold every column
// drops the trailing one instead of wrapping the table out of its width, and
// the kept columns still fit exactly.
func TestTableDropsTrailingColumn(t *testing.T) {
	t.Parallel()
	rows := Rows("| aaa | bbb | ccc |\n| --- | --- | --- |\n| aaa | bbb | ccc |\n", 6)
	if len(rows) != 3 {
		t.Fatalf("rows = %q", allText(rows))
	}
	if text := allText(rows); strings.Contains(text, "ccc") {
		t.Errorf("the dropped column still painted: %q", text)
	}
	for i, row := range rows {
		if got := spansCells(row); got > 6 {
			t.Errorf("row %d is %d cells, want at most 6: %q", i, got, rowText(row))
		}
	}
}

// TestStrikeRole proves a GFM strikethrough keeps its text and loses its
// tildes, and that the text carries Strike inside a paragraph.
func TestStrikeRole(t *testing.T) {
	t.Parallel()
	rows := Rows("a ~~struck~~ word\n", 80)
	if got, want := allText(rows), "a struck word\n"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	span, ok := findRole(rows, Strike)
	if !ok {
		t.Fatalf("no Strike span in %q", allText(rows))
	}
	if span.Text != "struck" {
		t.Errorf("Strike span = %q, want struck", span.Text)
	}
	if strings.Contains(allText(rows), "~") {
		t.Errorf("a tilde survived in %q", allText(rows))
	}
}

// TestLinkRole proves a link's text carries Link and its destination stays
// dropped.
func TestLinkRole(t *testing.T) {
	t.Parallel()
	rows := Rows("see [text](https://example.com/x) now\n", 80)
	if got, want := allText(rows), "see text now\n"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	span, ok := findRole(rows, Link)
	if !ok {
		t.Fatalf("no Link span in %q", allText(rows))
	}
	if span.Text != "text" {
		t.Errorf("Link span = %q, want text", span.Text)
	}
	if strings.Contains(allText(rows), "example.com") {
		t.Errorf("destination survived in %q", allText(rows))
	}
	if strings.Contains(allText(rows), "](") {
		t.Errorf("link markup survived in %q", allText(rows))
	}
}

// TestMarksFoldIntoAHeading proves a struck word and a link inside a heading
// take the heading's role, so neither escapes the title.
func TestMarksFoldIntoAHeading(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src  string
		role Role
	}{
		{"## ~~struck~~ in a title\n", Heading2},
		{"### ~~struck~~ in a title\n", Heading3},
	} {
		rows := Rows(c.src, 80)
		if got, want := allText(rows), "struck in a title\n"; got != want {
			t.Fatalf("%q text = %q, want %q", c.src, got, want)
		}
		for _, span := range rows[0] {
			if span.Role != c.role {
				t.Errorf("%q span role = %v, want %v", span.Text, span.Role, c.role)
			}
		}
		if _, ok := findRole(rows, Strike); ok {
			t.Errorf("%q let a Strike span escape the heading", c.src)
		}
	}
	rows := Rows("# [text](https://example.com/x) in a title\n", 80)
	if got, want := allText(rows), "text in a title\n"; got != want {
		t.Fatalf("link in a title text = %q, want %q", got, want)
	}
	if _, ok := findRole(rows, Link); ok {
		t.Errorf("a Link span escaped the heading: %q", allText(rows))
	}
	for _, span := range rows[0] {
		if span.Role != Heading1 {
			t.Errorf("heading span role = %v, want Heading1", span.Role)
		}
	}
}

// TestImageAltStaysText proves an image's alt text carries the role of the
// prose around it, not Link: the destination is dropped with nothing to mark.
func TestImageAltStaysText(t *testing.T) {
	t.Parallel()
	rows := Rows("before ![alt words](https://example.com/x.png) after\n", 80)
	if got, want := allText(rows), "before alt words after\n"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	if _, ok := findRole(rows, Link); ok {
		t.Errorf("image alt took Link: %q", allText(rows))
	}
	for _, span := range rows[0] {
		if span.Role != Text {
			t.Errorf("image alt span role = %v, want Text", span.Role)
		}
	}
}

// TestAutolinkTakesLink proves an autolink's label is a link's own text, so it
// carries Link and its address survives as text.
func TestAutolinkTakesLink(t *testing.T) {
	t.Parallel()
	rows := Rows("see <https://example.com/x> now\n", 80)
	span, ok := findRole(rows, Link)
	if !ok {
		t.Fatalf("no Link span in %q", allText(rows))
	}
	if span.Text != "https://example.com/x" {
		t.Errorf("autolink label = %q, want its address", span.Text)
	}
	if !strings.Contains(allText(rows), "see https://example.com/x now") {
		t.Errorf("autolink text = %q", allText(rows))
	}
	// A bare address is an autolink too, so it takes Link the same way.
	bare := Rows("see https://example.com/x now\n", 80)
	span, ok = findRole(bare, Link)
	if !ok || span.Text != "https://example.com/x" {
		t.Errorf("bare autolink = %+v (found %v) in %q", span, ok, allText(bare))
	}
}
