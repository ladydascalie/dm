package markdown

import (
	"strings"
	"testing"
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
			if s.Role != Heading {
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
// columns are padded in spaces, and no pipe or rule survives.
func TestTablePlainText(t *testing.T) {
	t.Parallel()
	rows := Rows("| name | count |\n| --- | --- |\n| x | 12 |\n", 80)
	lines := strings.Split(strings.TrimSuffix(allText(rows), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("table rows = %q", lines)
	}
	if lines[0] != "name  count" || lines[1] != "x     12" {
		t.Fatalf("aligned lines = %q", lines)
	}
	if strings.Contains(allText(rows), "|") || strings.Contains(allText(rows), "-") {
		t.Errorf("table markup survived: %q", allText(rows))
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
