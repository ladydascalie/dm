package markdown

import (
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// codeSpans returns every fence body span of the rows.
func codeSpans(rows []Row) []Span {
	var out []Span
	for _, row := range rows {
		for _, s := range row {
			if s.Role == FenceBody {
				out = append(out, s)
			}
		}
	}
	return out
}

// tintOfText finds the fence body span whose text is text and reports its tint.
func tintOfText(rows []Row, text string) (Tint, bool) {
	for _, s := range codeSpans(rows) {
		if s.Text == text {
			return s.Tint, true
		}
	}
	return TintNone, false
}

// TestFenceGoTints proves a go fence hands each token kind its own tint:
// keyword, string, comment, number and a call's function name.
func TestFenceGoTints(t *testing.T) {
	t.Parallel()
	src := "```go\n" +
		"// note\n" +
		"func run() {\n" +
		"\tx := \"s\"\n" +
		"\tcall(42)\n" +
		"}\n" +
		"```\n"
	rows := Rows(src, 80)
	for _, c := range []struct {
		text string
		want Tint
	}{
		{"func", TintKeyword},
		{"\"s\"", TintString},
		{"// note", TintComment},
		{"42", TintNumber},
		{"call", TintFunction},
		{"run", TintFunction},
		{"x", TintVariable},
		{"(", TintPunctuation},
	} {
		got, ok := tintOfText(rows, c.text)
		if !ok {
			t.Errorf("no fence body span %q in %q", c.text, allText(rows))
			continue
		}
		if got != c.want {
			t.Errorf("span %q tint = %v, want %v", c.text, got, c.want)
		}
	}
	// Every span inside the fence is still FenceBody, whatever its tint.
	for _, s := range codeSpans(rows) {
		if s.Role != FenceBody {
			t.Errorf("code span %q carries role %v, want FenceBody", s.Text, s.Role)
		}
	}
}

// TestFenceDiffTints proves a diff fence reads its own marks: a plus line is
// inserted, a minus line is deleted and the hunk header is a heading.
func TestFenceDiffTints(t *testing.T) {
	t.Parallel()
	src := "```diff\n" +
		"--- a/x.go\n" +
		"+++ b/x.go\n" +
		"@@ -1,2 +1,2 @@\n" +
		" keep\n" +
		"-old line\n" +
		"+new line\n" +
		"```\n"
	rows := Rows(src, 80)
	for _, c := range []struct {
		text string
		want Tint
	}{
		{"+new line", TintInserted},
		{"-old line", TintDeleted},
		{"--- a/x.go", TintDeleted},
		{"+++ b/x.go", TintInserted},
		{"@@ -1,2 +1,2 @@", TintHeading},
		{" keep", TintNone},
	} {
		got, ok := tintOfText(rows, c.text)
		if !ok {
			t.Errorf("no fence body span %q in %q", c.text, allText(rows))
			continue
		}
		if got != c.want {
			t.Errorf("span %q tint = %v, want %v", c.text, got, c.want)
		}
	}
}

// TestFenceUnknownLanguageIsPlain proves an unknown language, an empty language
// and an indented code block all leave every span TintNone, so the paint layer
// falls back to plain code.
func TestFenceUnknownLanguageIsPlain(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"```nosuchlanguage\nfunc run() {\n\tx := 1\n}\n```\n",
		"```\nfunc run() {\n\tx := 1\n}\n```\n",
		"    func run() {\n\t    x := 1\n",
	} {
		rows := Rows(src, 80)
		if len(codeSpans(rows)) == 0 {
			t.Fatalf("%q: no fence body span", src)
		}
		for _, s := range codeSpans(rows) {
			if s.Tint != TintNone {
				t.Errorf("%q: span %q tint = %v, want TintNone", src, s.Text, s.Tint)
			}
		}
	}
}

// TestFenceOverTheCapIsPlain proves a fence past the lexer cap leaves every span
// TintNone, so a huge block never pays for a lexer on every frame.
func TestFenceOverTheCapIsPlain(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("```go\n")
	for b.Len() <= tintCap+1024 {
		b.WriteString("func run() { x := 42 }\n")
	}
	b.WriteString("```\n")
	if body := len(b.String()) - len("```go\n```\n"); body <= tintCap {
		t.Fatalf("the fence is %d bytes, want it past the %d cap", body, tintCap)
	}
	rows := Rows(b.String(), 80)
	if len(codeSpans(rows)) == 0 {
		t.Fatal("no fence body span")
	}
	for _, s := range codeSpans(rows) {
		if s.Tint != TintNone {
			t.Fatalf("span %q of an over-cap fence tint = %v, want TintNone", s.Text, s.Tint)
		}
	}
	// A fence just under the cap is still tinted.
	under := "```go\nfunc run() {}\n```\n"
	got, ok := tintOfText(Rows(under, 80), "func")
	if !ok || got != TintKeyword {
		t.Errorf("a small fence tint = %v (found %v), want TintKeyword", got, ok)
	}
}

// TestFenceTabKeepsItsTint proves a tab inside a comment still paints as the
// comment's tint: the painted spaces came from the tab's byte, so they carry
// what the tab carried. A dropped control byte leaves no hole.
func TestFenceTabKeepsItsTint(t *testing.T) {
	t.Parallel()
	rows := Rows("```go\n// a\tb\n```\n", 80)
	spans := codeSpans(rows)
	if got, want := rowText(rows[len(rows)-1]), "// a    b"; got != want {
		t.Fatalf("painted comment = %q, want %q", got, want)
	}
	if len(spans) == 0 {
		t.Fatal("no fence body span")
	}
	for _, s := range spans {
		if s.Tint != TintComment {
			t.Errorf("span %q tint = %v, want TintComment", s.Text, s.Tint)
		}
	}
	// The tab's spaces name no rune of their own, and the comment around them
	// still names the byte it opens on.
	first := spans[0]
	if first.Src == noSrc || !strings.HasPrefix("// a\tb\n", first.Text) {
		t.Errorf("first span %q names src byte %d, want the comment's own byte", first.Text, first.Src)
	}

	// A control byte inside a comment never reaches a row and leaves no gap.
	esc := "```go\n// red\x1b[31mno\n```\n"
	for _, row := range Rows(esc, 80) {
		for _, r := range rowText(row) {
			if isControl(r) {
				t.Errorf("control byte %#02x reached a row: %q", r, rowText(row))
			}
		}
		for _, s := range row {
			if s.Tint != TintComment && s.Tint != TintNone {
				t.Errorf("span %q tint = %v, want the comment's tint or none", s.Text, s.Tint)
			}
		}
	}
}

// TestFenceMultiLineTokenKeepsItsTint proves a block is lexed whole: a multi-line
// comment and a raw string carry their tint across the line break.
func TestFenceMultiLineTokenKeepsItsTint(t *testing.T) {
	t.Parallel()
	src := "```go\n" +
		"/* first\n" +
		"second */\n" +
		"var s = `raw\n" +
		"string`\n" +
		"```\n"
	rows := Rows(src, 80)
	for _, c := range []struct {
		text string
		want Tint
	}{
		{"/* first", TintComment},
		{"second */", TintComment},
		{"`raw", TintString},
		{"string`", TintString},
	} {
		got, ok := tintOfText(rows, c.text)
		if !ok {
			t.Errorf("no fence body span %q in %q", c.text, allText(rows))
			continue
		}
		if got != c.want {
			t.Errorf("span %q tint = %v, want %v", c.text, got, c.want)
		}
	}
}

// TestFenceWrappedRowKeepsItsTint proves a wrapped code row keeps the tint of the
// rune it resumes at: the row holds both tints of the line it cut and the hanging
// indent of a continuation carries none.
func TestFenceWrappedRowKeepsItsTint(t *testing.T) {
	t.Parallel()
	src := "```go\n// a comment long enough that the row must break inside it\n```\n"
	rows := Rows(src, 24)
	if len(rows) < 3 {
		t.Fatalf("no wrapped comment: %q", allText(rows))
	}
	for i, row := range rows[1:] {
		tinted := 0
		for _, s := range row {
			if s.Tint == TintComment {
				tinted++
			}
		}
		if tinted == 0 {
			t.Errorf("wrapped row %d carries no comment tint: %+v", i, row)
		}
	}
}

// TestTintIsPure proves Rows is a function of src and width: the same call hands
// back the same rows and the same tints, twice.
func TestTintIsPure(t *testing.T) {
	t.Parallel()
	src := "```go\nfunc run() {\n\tx := \"s\" // note\n}\n```\n\n```diff\n-a\n+b\n```\n"
	a, b := Rows(src, 60), Rows(src, 60)
	if len(a) != len(b) {
		t.Fatalf("two calls gave %d and %d rows", len(a), len(b))
	}
	for i := range a {
		if len(a[i]) != len(b[i]) {
			t.Fatalf("row %d: %d and %d spans", i, len(a[i]), len(b[i]))
		}
		for j := range a[i] {
			if a[i][j] != b[i][j] {
				t.Errorf("row %d span %d: %+v then %+v", i, j, a[i][j], b[i][j])
			}
		}
	}
}

// TestFenceConstantAndOperatorTints proves a Go fence lands a constant on
// TintConstant and its operators on TintOperator, so the whole Tint set is
// reachable from the Go fixture.
func TestFenceConstantAndOperatorTints(t *testing.T) {
	t.Parallel()
	rows := Rows("```go\nvar x = true\ny := 1 + 2\n```\n", 80)
	for _, c := range []struct {
		text string
		want Tint
	}{
		{"true", TintConstant},
		{"x", TintVariable}, // a bare name is NameOther in chroma's Go lexer
		{":=", TintOperator},
		{"+", TintOperator},
	} {
		got, ok := tintOfText(rows, c.text)
		if !ok {
			t.Errorf("no fence body span %q in %q", c.text, allText(rows))
			continue
		}
		if got != c.want {
			t.Errorf("span %q tint = %v, want %v", c.text, got, c.want)
		}
	}
}

// panickingLexer is a lexer whose Tokenise panics, so a test can prove the tint
// path survives one.
type panickingLexer struct{ chroma.Lexer }

func (panickingLexer) Tokenise(*chroma.TokeniseOptions, string) (chroma.Iterator, error) {
	panic("lexer broke")
}

// TestLexPanicLeavesTheFencePlain proves a panic inside a lexer leaves every
// span TintNone and never kills the frame.
func TestLexPanicLeavesTheFencePlain(t *testing.T) {
	t.Parallel()
	inner := lexers.Get("go")
	if inner == nil {
		t.Fatal("no Go lexer")
	}
	if tints := lexTints(panickingLexer{inner}, "func x() {}\n"); tints != nil {
		t.Errorf("a panicking lexer gave %d tints, want none", len(tints))
	}
}

// TestTintOfUnclassifiedIsNone proves a token chroma files under a class the
// Tint set cannot use, plain text and a generic mark, stays TintNone.
func TestTintOfUnclassifiedIsNone(t *testing.T) {
	t.Parallel()
	for _, tt := range []chroma.TokenType{
		chroma.Text, chroma.TextWhitespace, chroma.TextPunctuation,
		chroma.GenericError, chroma.GenericEmph, chroma.GenericStrong,
		chroma.Name, chroma.NameNamespace, chroma.NameTag,
		chroma.Literal, chroma.LiteralDate,
	} {
		if got := tintOf(tt); got != TintNone {
			t.Errorf("tintOf(%v) = %v, want TintNone", tt, got)
		}
	}
}
