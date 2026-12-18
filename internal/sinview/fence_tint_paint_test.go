package sinview

// The fence paint: a settled answer's code fence paints each run in the colour
// its tint names, an unclassified run in the rail text, and the annotate
// selection still paints its solid band over a tinted fence.

import (
	"strings"
	"testing"

	"dm/internal/markdown"
	"dm/internal/theme"
	"dm/internal/tui"
	"dm/internal/vt"
)

// goFenceAnswer is one Go fence holding every token kind the paint names.
const goFenceAnswer = "```go\n// note\nfunc run() {\n\tx := \"s\"\n\tcall(42)\n}\n```\n"

// TestAnswerFencePaintsTints proves a go fence in a settled answer does not read
// as one grey wall: the keyword and the comment take two different colours, each
// the one the tint map names, and a span of TintNone stays the rail text.
func TestAnswerFencePaintsTints(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", assistantRecord(goFenceAnswer)), 60, 30)
	grid := testutilGrid(t, m)

	keyword := cellOfText(t, grid, "func")
	comment := cellOfText(t, grid, "// note")
	if keyword.Style.Fg == comment.Style.Fg {
		t.Fatalf("the keyword and the comment paint the same colour %+v", keyword.Style.Fg)
	}
	if !sameRGB(keyword.Style.Fg, tintInk[markdown.TintKeyword]) {
		t.Errorf("keyword = %+v, want the keyword ink", keyword.Style.Fg)
	}
	if !sameRGB(comment.Style.Fg, tintInk[markdown.TintComment]) {
		t.Errorf("comment = %+v, want the comment ink", comment.Style.Fg)
	}
	// A variable is TintVariable, which is the rail text, so an unclassified run
	// and a variable read the same as prose do.
	if c := cellOfText(t, grid, "x :="); !sameRGB(c.Style.Fg, th.Palette.RailText) {
		t.Errorf("variable = %+v, want the rail text", c.Style.Fg)
	}
	if c := cellOfText(t, grid, `"s"`); !sameRGB(c.Style.Fg, tintInk[markdown.TintString]) {
		t.Errorf("string = %+v, want the string ink", c.Style.Fg)
	}
	if c := cellOfText(t, grid, "42"); !sameRGB(c.Style.Fg, tintInk[markdown.TintNumber]) {
		t.Errorf("number = %+v, want the number ink", c.Style.Fg)
	}
	if c := cellOfText(t, grid, "run"); !sameRGB(c.Style.Fg, tintInk[markdown.TintFunction]) {
		t.Errorf("function = %+v, want the function ink", c.Style.Fg)
	}
	if c := cellOfText(t, grid, ":="); !sameRGB(c.Style.Fg, tintInk[markdown.TintOperator]) {
		t.Errorf("operator = %+v, want the operator ink", c.Style.Fg)
	}
	// Only keyword and heading take weight; the rest of the fence stays upright.
	if keyword.Style.Attrs&vt.Bold == 0 {
		t.Errorf("keyword is not bold: %+v", keyword.Style.Attrs)
	}
	for _, word := range []string{"// note", `"s"`, "42", "run", ":="} {
		if c := cellOfText(t, grid, word); c.Style.Attrs != 0 {
			t.Errorf("%q takes weight or slant: %+v", word, c.Style.Attrs)
		}
	}
}

// TestAnswerFenceUnknownLanguagePaintsOneColour proves a fence with a language
// chroma has no lexer for, and a bare fence with none, both paint every run in
// the rail text, so nothing regresses for a language chroma cannot read.
func TestAnswerFenceUnknownLanguagePaintsOneColour(t *testing.T) {
	for _, answer := range []string{
		"```nosuchlanguage\nfunc run() {\n\tx := 42\n}\n```\n",
		"```\nfunc run() {\n\tx := 42\n}\n```\n",
	} {
		m := modelFor(t, fakeLog(t, "main", assistantRecord(answer)), 60, 30)
		grid := testutilGrid(t, m)
		probes := []string{"func", "run", "42", "x"}
		for _, probe := range probes {
			if c := cellOfText(t, grid, probe); !sameRGB(c.Style.Fg, th.Palette.RailText) {
				t.Errorf("%q in an unknown-language fence = %+v, want the rail text", probe, c.Style.Fg)
			}
		}
		// The fence label paints its own dim accent, so it is not the probe.
		if c := cellOfText(t, grid, probes[0]); c.Style.Attrs != 0 {
			t.Errorf("an unknown-language fence run takes weight or slant: %+v", c.Style.Attrs)
		}
	}
}

// TestTintInkClearsContrast proves every colour the tint map names clears WCAG
// AA 4.5:1 on the rail ground, as a loop over the map, so a palette change
// cannot quietly drop one.
func TestTintInkClearsContrast(t *testing.T) {
	t.Parallel()
	for tint, ink := range tintInk {
		if r := theme.Contrast(ink, th.Palette.RailBG); r < 4.5 {
			t.Errorf("tint %v ink %+v on RailBG = %.2f:1, want >= 4.5:1", tint, ink, r)
		}
	}
	if len(tintInk) < 13 {
		t.Errorf("the tint map names %d colours, want one per tint", len(tintInk))
	}
}

// TestAnswerFenceKeepsTheRailGround proves no cell of an answer row holding a
// tinted fence paints a ground other than the rail background: a tint is ink
// only, never a second ground.
func TestAnswerFenceKeepsTheRailGround(t *testing.T) {
	for _, answer := range []string{
		goFenceAnswer,
		"```diff\n--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-old\n+new\n```\n",
	} {
		m := modelFor(t, fakeLog(t, "main", assistantRecord(answer)), 60, 30)
		grid := testutilGrid(t, m)
		l := m.layoutOf()
		fenced := 0
		for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
			text := grid.Text(y)
			if !strings.Contains(text, "func") && !strings.Contains(text, "new") {
				continue
			}
			fenced++
			for x := l.margin; x < l.margin+l.width; x++ {
				if c := grid.Cell(x, y); !sameRGB(c.Style.Bg, th.Palette.RailBG) {
					t.Fatalf("answer cell %d,%d has ground %+v, want the rail background", x, y, c.Style.Bg)
				}
			}
		}
		if fenced == 0 {
			t.Fatalf("no tinted fence row was painted in %q", answer)
		}
	}
}

// TestTintPaintIsInkOnly proves the paint function itself never sets a ground:
// a tint returns a colour and a weight flag, and nothing else.
func TestTintPaintIsInkOnly(t *testing.T) {
	t.Parallel()
	for tint := range tintInk {
		ink, bold := tintPaint(tint)
		seg := answerSeg(markdown.Span{Text: "x", Role: markdown.FenceBody, Tint: tint})
		if seg.FG != ink || seg.Bold != bold {
			t.Errorf("tint %v: answerSeg = %+v, want fg %+v bold %v", tint, seg, ink, bold)
		}
		if seg.BG != th.Palette.RailBG {
			t.Errorf("tint %v took a ground %+v, want the rail background", tint, seg.BG)
		}
		if seg.Italic {
			t.Errorf("tint %v took slant", tint)
		}
	}
	// A tint the map does not name keeps the rail text.
	seg := answerSeg(markdown.Span{Text: "x", Role: markdown.FenceBody, Tint: markdown.Tint(99)})
	if seg.FG != th.Palette.RailText {
		t.Errorf("an unnamed tint = %+v, want the rail text", seg.FG)
	}
}

// TestAnnotateSelectionWinsOverATint proves the annotate selection still paints
// its one solid band over a tinted fence: the covered runes take the accent as
// their ground and the rail ground as their ink, so no tint leaks through.
func TestAnnotateSelectionWinsOverATint(t *testing.T) {
	for _, cols := range []int{80, 40} {
		m := annotateModel(t, cols, 30, goFenceAnswer)
		// Walk the selection across the whole fence, so it covers a keyword, a
		// comment and a string in turn.
		for i := 0; i < 12; i++ {
			m.key(tui.Key{Name: "w"})
		}
		rows := m.transcript(m.layoutOf().width)
		grounded := 0
		var covered string
		for _, row := range rows {
			for _, s := range row {
				if s.BG != th.Palette.BarAccent {
					continue
				}
				grounded++
				covered += s.Text
				if s.FG != th.Palette.RailBG {
					t.Errorf("%d cols: %q on the band has ink %+v, want the rail ground", cols, s.Text, s.FG)
				}
				if r := theme.Contrast(s.FG, s.BG); r < 4.5 {
					t.Errorf("%d cols: %q on the band = %.2f:1, want >= 4.5:1", cols, s.Text, r)
				}
			}
		}
		if grounded == 0 {
			t.Fatalf("%d cols: no span carries the selection band over the tinted fence", cols)
		}
		if covered == "" {
			t.Errorf("%d cols: the band covered no runes", cols)
		}
		// No other cell of an answer row takes the band, and every tinted cell
		// outside it keeps its tint ink on the rail ground.
		coveredAt := 0
		for _, row := range rows {
			for _, s := range row {
				if s.BG == th.Palette.BarAccent {
					coveredAt++
					continue
				}
				if s.BG != th.Palette.RailBG {
					t.Errorf("%d cols: span %q has ground %+v, want the rail ground", cols, s.Text, s.BG)
				}
			}
		}
		if coveredAt == 0 {
			t.Errorf("%d cols: no band span was painted", cols)
		}
	}
}

// TestAnnotateBandOverATintedFenceKeepsEveryRune proves the band carries only
// runes the selection names: a tinted fence's runs are cut into the band, not
// painted past it. The fence's language label is paint with no source rune, so
// the selection never covers it and the band never carries it.
func TestAnnotateBandOverATintedFenceKeepsEveryRune(t *testing.T) {
	m := annotateModel(t, 80, 30, goFenceAnswer)
	for i := 0; i < 3; i++ {
		m.key(tui.Key{Name: "w"})
	}
	want := selected(m)
	if want == "" {
		t.Fatal("the selection names no runes")
	}
	var band string
	for _, row := range m.transcript(m.layoutOf().width) {
		for _, s := range row {
			if s.BG == th.Palette.BarAccent {
				band += s.Text
			}
		}
	}
	if band == "" {
		t.Fatal("the band covered no runes of the tinted fence")
	}
	// A row paints no newline, so the band reads as the selected runes run
	// together, minus the fence's language label, which names no source rune
	// and so is never selectable.
	flat := strings.ReplaceAll(want, "\n", "")
	if !strings.Contains(flat, band) {
		t.Errorf("the band carries %q, which the selection %q does not name", band, want)
	}
	if !strings.Contains(band, "// note") {
		t.Errorf("the band %q missed the fence's comment run", band)
	}
}
