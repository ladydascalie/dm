package sinview

// The fence paint: a settled answer's code fence paints each run in the colour
// its tint names, an unclassified run in the rail text, and the annotate
// selection still paints its solid band over a tinted fence.

import (
	"math"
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

// TestFenceCommentSeparatesFromCode proves a go line with a trailing comment
// paints the comment in a colour the eye can tell from the operator and the
// punctuation beside it: the comment has its own hue, not the grey the code
// around it is built from.
func TestFenceCommentSeparatesFromCode(t *testing.T) {
	// The line holds a real operator (`+`), the punctuation around a call and a
	// trailing comment, so all three sit on one row for the eye to compare.
	const answer = "```go\nx := 1 + 2 // note\ncall(y)\n```\n"
	m := modelFor(t, fakeLog(t, "main", assistantRecord(answer)), 60, 30)
	grid := testutilGrid(t, m)

	comment := cellOfText(t, grid, "// note")
	operator := cellOfText(t, grid, "+")
	paren := cellOfText(t, grid, "(y)")
	for _, c := range []struct {
		name string
		cell vt.Cell
	}{
		{"operator", operator},
		{"punctuation", paren},
	} {
		if comment.Style.Fg == c.cell.Style.Fg {
			t.Errorf("the comment and the %s paint the same colour %+v", c.name, comment.Style.Fg)
		}
		if sameRGB(comment.Style.Fg, tintInk[markdown.TintPunctuation]) {
			t.Errorf("the comment paints the punctuation ink; the eye cannot see where it starts")
		}
	}
	if !sameRGB(comment.Style.Fg, tintInk[markdown.TintComment]) {
		t.Errorf("comment = %+v, want the comment ink", comment.Style.Fg)
	}
	if !sameRGB(operator.Style.Fg, tintInk[markdown.TintOperator]) {
		t.Errorf("operator = %+v, want the operator ink", operator.Style.Fg)
	}
	if !sameRGB(paren.Style.Fg, tintInk[markdown.TintPunctuation]) {
		t.Errorf("punctuation = %+v, want the punctuation ink", paren.Style.Fg)
	}
	// The comment reads as prose in the margin: it takes no weight or slant.
	if comment.Style.Attrs != 0 {
		t.Errorf("the comment takes weight or slant: %+v", comment.Style.Attrs)
	}
}

// TestFenceNumberSeparatesFromConstant proves true and 42 in one expression
// paint two colours the eye can tell apart: a number is orange and a constant is
// magenta, not two warm oranges.
func TestFenceNumberSeparatesFromConstant(t *testing.T) {
	const answer = "```go\nvar y = true\nz := 42\n```\n"
	m := modelFor(t, fakeLog(t, "main", assistantRecord(answer)), 60, 30)
	grid := testutilGrid(t, m)

	number := cellOfText(t, grid, "42")
	constant := cellOfText(t, grid, "true")
	if number.Style.Fg == constant.Style.Fg {
		t.Fatalf("42 and true paint the same colour %+v", number.Style.Fg)
	}
	if !sameRGB(number.Style.Fg, tintInk[markdown.TintNumber]) {
		t.Errorf("42 = %+v, want the number ink", number.Style.Fg)
	}
	if !sameRGB(constant.Style.Fg, tintInk[markdown.TintConstant]) {
		t.Errorf("true = %+v, want the constant ink", constant.Style.Fg)
	}
	// The constant takes no weight, so the hue is the only difference and the
	// two must not be a near-identical pair.
	if constant.Style.Attrs != 0 {
		t.Errorf("a constant takes weight or slant: %+v", constant.Style.Attrs)
	}
}

// TestTintInkCommentHasItsOwnHue proves the comment ink is not the punctuation
// ink, and that the operator and the heading inks differ: the two collisions
// the review found.
func TestTintInkCommentHasItsOwnHue(t *testing.T) {
	t.Parallel()
	if tintInk[markdown.TintComment] == tintInk[markdown.TintPunctuation] {
		t.Error("TintComment and TintPunctuation share one colour")
	}
	if tintInk[markdown.TintNumber] == tintInk[markdown.TintConstant] {
		t.Error("TintNumber and TintConstant share one colour")
	}
	if tintInk[markdown.TintOperator] == tintInk[markdown.TintHeading] {
		t.Error("TintOperator and TintHeading share one colour")
	}
}

// de2000 is the CIEDE2000 colour difference between two theme colours, the
// perceptual distance the review measures. It is test-only so the theme keeps
// one public surface: contrast is the measure dm holds its palette to, and this
// is the measure a reader's eye feels.
func de2000(a, b theme.RGB) float64 {
	lab := func(c theme.RGB) (float64, float64, float64) {
		lin := func(v int) float64 {
			s := float64(v) / 255
			if s <= 0.04045 {
				return s / 12.92
			}
			return math.Pow((s+0.055)/1.055, 2.4)
		}
		r, g, bl := lin(c.R), lin(c.G), lin(c.B)
		x := 0.4124564*r + 0.3575761*g + 0.1804375*bl
		y := 0.2126729*r + 0.7151522*g + 0.0721750*bl
		z := 0.0193339*r + 0.1191920*g + 0.9503041*bl
		f := func(t float64) float64 {
			if t > 216.0/24389.0 {
				return math.Cbrt(t)
			}
			return (24389.0/27.0*t + 16) / 116
		}
		fx, fy, fz := f(x/0.95047), f(y), f(z/1.08883)
		return 116*fy - 16, 500 * (fx - fy), 200 * (fy - fz)
	}
	l1, a1, b1 := lab(a)
	l2, a2, b2 := lab(b)
	const rad = math.Pi / 180
	c1, c2 := math.Hypot(a1, b1), math.Hypot(a2, b2)
	cbar := (c1 + c2) / 2
	g := 0.5 * (1 - math.Sqrt(math.Pow(cbar, 7)/(math.Pow(cbar, 7)+math.Pow(25, 7))))
	ap1, ap2 := (1+g)*a1, (1+g)*a2
	c1p, c2p := math.Hypot(ap1, b1), math.Hypot(ap2, b2)
	h1 := math.Atan2(b1, ap1)
	if h1 < 0 {
		h1 += 2 * math.Pi
	}
	h2 := math.Atan2(b2, ap2)
	if h2 < 0 {
		h2 += 2 * math.Pi
	}
	dlp, dcp := l2-l1, c2p-c1p
	var dhp float64
	switch {
	case c1p*c2p == 0:
	case math.Abs(h2-h1) <= math.Pi:
		dhp = h2 - h1
	case h2-h1 > math.Pi:
		dhp = h2 - h1 - 2*math.Pi
	default:
		dhp = h2 - h1 + 2*math.Pi
	}
	dHp := 2 * math.Sqrt(c1p*c2p) * math.Sin(dhp/2)
	lbar, cbarp := (l1+l2)/2, (c1p+c2p)/2
	var hbar float64
	switch {
	case c1p*c2p == 0:
		hbar = h1 + h2
	case math.Abs(h1-h2) <= math.Pi:
		hbar = (h1 + h2) / 2
	case h1+h2 < 2*math.Pi:
		hbar = (h1 + h2 + 2*math.Pi) / 2
	default:
		hbar = (h1 + h2 - 2*math.Pi) / 2
	}
	t := 1 - 0.17*math.Cos(hbar-30*rad) + 0.24*math.Cos(2*hbar) +
		0.32*math.Cos(3*hbar+6*rad) - 0.20*math.Cos(4*hbar-63*rad)
	dtheta := 30 * math.Exp(-math.Pow((hbar/rad-275)/25, 2))
	rc := 2 * math.Sqrt(math.Pow(cbarp, 7)/(math.Pow(cbarp, 7)+math.Pow(25, 7)))
	sl := 1 + 0.015*math.Pow(lbar-50, 2)/math.Sqrt(20+math.Pow(lbar-50, 2))
	sc := 1 + 0.045*cbarp
	sh := 1 + 0.015*cbarp*t
	rt := -math.Sin(2*dtheta*rad) * rc
	return math.Sqrt(math.Pow(dlp/sl, 2) + math.Pow(dcp/sc, 2) + math.Pow(dHp/sh, 2) + rt*(dcp/sc)*(dHp/sh))
}

// TestTintInkSeparatesAtAGlance proves the two pairs the review flagged are now
// a perceptual distance apart, measured in CIEDE2000: a number from a constant
// (orange against magenta, 42.2), and a comment from the punctuation, operator
// and function name beside it (16.4, 16.4 and 16.7, against the 0.0 a comment
// and the punctuation shared before). The theme holds 7 hues plus the rails, so
// 16 is what a muted comment reaches; the numbers live in the tintInk comment.
func TestTintInkSeparatesAtAGlance(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b markdown.Tint
		want float64
		why  string
	}{
		{markdown.TintNumber, markdown.TintConstant, 40, "42 against true"},
		{markdown.TintComment, markdown.TintPunctuation, 15, "a comment against the punctuation beside it"},
		{markdown.TintComment, markdown.TintOperator, 15, "a comment against the operator beside it"},
		{markdown.TintComment, markdown.TintFunction, 15, "a comment against a call name"},
	} {
		got := de2000(tintInk[c.a], tintInk[c.b])
		if got < c.want {
			t.Errorf("dE2000(%v, %v) = %.1f, want >= %.0f (%s)", c.a, c.b, got, c.want, c.why)
		}
	}
	// The pairwise minimum over the whole map is 0.0, operator and punctuation,
	// which sit side by side and both stay quiet grey. The smallest gap over two
	// distinct inks is 5.6, string against inserted, which never share a fence
	// because no lexer emits both. Both numbers sit in the tintInk comment and
	// are not asserted here.
}
