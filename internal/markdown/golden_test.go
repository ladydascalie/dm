package markdown

// The fixture answer pinned as a golden frame: every row the renderer builds at
// a pane width, with each span's role written beside its text. A spacing, a
// level or a prefix that moves moves the file, so a regression fails a test
// instead of waiting for an eye.

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the fixture goldens from the renderer")

// goldenWidths are the pane widths the fixture is pinned at: one roomy and one
// where a table column and a long line must give.
var goldenWidths = []int{100, 50}

// TestFixtureGolden renders the fixture answer at both widths and compares the
// marked rows with the committed goldens. -update rewrites them.
func TestFixtureGolden(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("testdata", "fixture.md"))
	if err != nil {
		t.Fatalf("%v: the fixture answer is missing", err)
	}
	for _, width := range goldenWidths {
		want := goldenFrame(string(src), width)
		path := filepath.Join("testdata", fmt.Sprintf("fixture-%d.txt", width))
		if *update {
			if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Logf("rewrote %s", path)
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v: run go test ./internal/markdown -update", err)
		}
		if string(got) != want {
			t.Fatalf("%s is stale: run go test ./internal/markdown -update\n%s",
				path, firstDiff(string(got), want))
		}
	}
}

// blankMark stands in for a space at the edge of a span. Without it an indent,
// a hang and a separator row are invisible, and those are the rows this frame
// exists to pin.
const blankMark = "␣"

// goldenFrame flattens every row the renderer builds for src at width to one
// line: each span as its role name and its text, the spaces at either edge of a
// span written as blankMark. Interior spaces stay spaces, so a line still reads
// as the sentence it is. The frame names role and text only, so two spans of
// one role the source holds next to each other are one run here, whatever tint
// each carries: a tint is a colour question, not a shape.
func goldenFrame(src string, width int) string {
	var b strings.Builder
	for _, row := range Rows(src, width) {
		for i, span := range mergeRuns(row) {
			if i > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(span.Role.String())
			b.WriteByte(':')
			b.WriteString(markSpan(span.Text))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// mergeRuns joins spans of one role the source holds next to each other, so the
// frame shows the runs a reader sees and not the cuts a tint made inside them.
func mergeRuns(row Row) Row {
	var out Row
	for _, s := range row {
		if n := len(out); n > 0 && out[n-1].Role == s.Role && adjacent(out[n-1], s) {
			out[n-1].Text += s.Text
			continue
		}
		out = append(out, s)
	}
	return out
}

// markSpan writes one span's text with its edge spaces marked.
func markSpan(text string) string {
	body := strings.Trim(text, " ")
	if body == "" {
		return strings.Repeat(blankMark, len(text))
	}
	lead := len(text) - len(strings.TrimLeft(text, " "))
	trail := len(text) - len(strings.TrimRight(text, " "))
	return strings.Repeat(blankMark, lead) + body + strings.Repeat(blankMark, trail)
}

// firstDiff names the first line two goldens disagree on, so a failure reads as
// the row that moved and not as two walls of text.
func firstDiff(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) && i < len(w); i++ {
		if g[i] != w[i] {
			return fmt.Sprintf("line %d:\n got: %q\nwant: %q", i+1, g[i], w[i])
		}
	}
	return fmt.Sprintf("got %d lines, want %d", len(g), len(w))
}

// TestGoldenMarkCatchesTheOrderedHang proves the mark catches the ordered item's
// hang, which the fixture does not exercise: no item in it wraps at 100 or 50
// columns. A wrapped `10. ` item hangs four cells in, so its continuation opens
// with four blankMark cells and a moved hang moves the frame.
func TestGoldenMarkCatchesTheOrderedHang(t *testing.T) {
	frame := goldenFrame("10. an ordered item with a tail long enough to wrap at forty columns wide\n", 40)
	lines := strings.Split(strings.TrimSuffix(frame, "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("no wrapped row in:\n%s", frame)
	}
	if want := "Bullet:10." + blankMark; !strings.HasPrefix(lines[0], want) {
		t.Errorf("first row = %q, want it to open %q", lines[0], want)
	}
	if want := "Text:" + strings.Repeat(blankMark, 4); !strings.HasPrefix(lines[1], want) {
		t.Errorf("continuation = %q, want the hang %q", lines[1], want)
	}
	if want := "Text:" + strings.Repeat(blankMark, 3) + "|"; strings.HasPrefix(lines[1], want) {
		t.Errorf("continuation hangs three cells, which is a `1. ` item's hang: %q", lines[1])
	}
}
