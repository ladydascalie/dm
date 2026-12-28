package sinview

// The lifecycle hook record's tests: the transcript row the frame paints and
// the stderr line the headless pipe prints. The records are fabricated here, so
// this package builds and passes before the loop that writes them lands.

import (
	"bytes"
	"strings"
	"testing"

	"dm/internal/sin"
)

// hookBodyRows is every painted body row of the frame, in paint order.
func hookBodyRows(t *testing.T, m *model) []string {
	t.Helper()
	l := m.layoutOf()
	grid := testutilGrid(t, m)
	rows := make([]string, 0, l.bodyRows)
	for i := 0; i < l.bodyRows; i++ {
		y := l.bodyTop + i
		var b strings.Builder
		for x := l.margin; x < l.margin+l.width; x++ {
			b.WriteString(grid.Cell(x, y).Content)
		}
		rows = append(rows, strings.TrimRight(b.String(), " "))
	}
	// The transcript is anchored at the tail of the body, so the blank ground
	// above it is not part of the rows the records painted.
	for len(rows) > 0 && strings.TrimSpace(rows[0]) == "" {
		rows = rows[1:]
	}
	return rows
}

// TestTranscriptPaintsAHookRecordAndItsBody pins the hook row: one quiet line
// naming the command, and the clipped output hung under it in the same ink a
// shell command's output takes.
func TestTranscriptPaintsAHookRecordAndItsBody(t *testing.T) {
	log := fakeLog(t, "main", sin.Record{
		Kind: "hook",
		Note: ".sin/hooks/turn-complete.sh",
		Body: "checked 3 files\nall good\n",
	})
	m := modelFor(t, log, 72, 30)

	rows := hookBodyRows(t, m)
	want := []string{"⚙ turn.complete .sin/hooks/turn-complete.sh", "  checked 3 files", "  all good"}
	if len(rows) != len(want) {
		t.Fatalf("the hook record painted %d rows %q, want %d %q", len(rows), rows, len(want), want)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Errorf("row %d = %q, want %q", i, rows[i], want[i])
		}
	}
	grid := testutilGrid(t, m)
	if mark := cellOfText(t, grid, "⚙"); !sameRGB(mark.Style.Fg, th.Palette.RailDim) {
		t.Errorf("the hook mark paints %v, want the rail dim %v", mark.Style.Fg, th.Palette.RailDim)
	}
	if body := cellOfText(t, grid, "checked 3 files"); !sameRGB(body.Style.Fg, th.Palette.RailDim) {
		t.Errorf("the hook output paints %v, want the rail dim %v", body.Style.Fg, th.Palette.RailDim)
	}
}

// TestTranscriptHookWithEmptyBodyAddsNoRow pins the quiet case: a hook that
// printed nothing paints its one line and nothing under it.
func TestTranscriptHookWithEmptyBodyAddsNoRow(t *testing.T) {
	log := fakeLog(t, "main", sin.Record{Kind: "hook", Note: ".sin/hooks/turn-complete.sh"})
	m := modelFor(t, log, 72, 30)

	rows := hookBodyRows(t, m)
	want := []string{"⚙ turn.complete .sin/hooks/turn-complete.sh"}
	if len(rows) != len(want) || rows[0] != want[0] {
		t.Fatalf("the empty hook record painted %q, want %q", rows, want)
	}
}

// TestTranscriptFailingHookTakesNoErrorInk pins the colour choice: a hook that
// failed says so in its own output, so the row keeps the quiet ink and no error
// mark.
func TestTranscriptFailingHookTakesNoErrorInk(t *testing.T) {
	log := fakeLog(t, "main",
		sin.Record{Kind: "hook", Note: ".sin/hooks/turn-complete.sh", Body: "exit 1: lint failed\n"},
		userRecord("hi"),
	)
	m := modelFor(t, log, 72, 30)

	view := m.view()
	if !strings.Contains(view, "⚙ turn.complete .sin/hooks/turn-complete.sh") {
		t.Fatalf("the transcript is missing the hook line:\n%s", view)
	}
	if strings.Contains(view, th.States["error"].Glyph+" ") {
		t.Fatalf("the failing hook row paints the error mark:\n%s", view)
	}
	grid := testutilGrid(t, m)
	if mark := cellOfText(t, grid, "⚙"); !sameRGB(mark.Style.Fg, th.Palette.RailDim) {
		t.Fatalf("the failing hook row paints %v, want the rail dim %v", mark.Style.Fg, th.Palette.RailDim)
	}
	if th.Palette.RailDim == th.States["error"].Colour {
		t.Fatalf("the rail dim equals the error colour %v, so the row cannot be told apart", th.States["error"].Colour)
	}
}

// TestStepPrinterPrintsHookResults pins the pipe's stderr: a hook result takes
// its own mark and one clipped line, and the tool and result lines for every
// other name stay as they were.
func TestStepPrinterPrintsHookResults(t *testing.T) {
	var buf bytes.Buffer
	print := stepPrinter(&buf)
	print(sin.Turn{Kind: "tool", Name: "bash", Text: "ls -la"})
	print(sin.Turn{Kind: "result", Name: "bash", Text: "a\nb"})
	print(sin.Turn{Kind: "result", Name: "hook", Text: "turn.complete: .sin/hooks/turn-complete.sh"})
	print(sin.Turn{Kind: "result", Name: "hook", Text: "turn.complete failed (exit 2): .sin/hooks/turn-complete.sh"})
	print(sin.Turn{Kind: "user", Name: "hook", Text: "the hook's feedback line"})

	want := "▸ bash ls -la\n" +
		"← a b\n" +
		"⚙ turn.complete: .sin/hooks/turn-complete.sh\n" +
		"⚙ turn.complete failed (exit 2): .sin/hooks/turn-complete.sh\n"
	if got := buf.String(); got != want {
		t.Fatalf("stepPrinter wrote:\n%q\nwant:\n%q", got, want)
	}
}

// TestStepPrinterClipsAHookResult pins the cap: a hook result is one line no
// matter how long its text is.
func TestStepPrinterClipsAHookResult(t *testing.T) {
	var buf bytes.Buffer
	print := stepPrinter(&buf)
	print(sin.Turn{Kind: "result", Name: "hook", Text: "turn.complete failed (exit 1): " + strings.Repeat("x", 400)})

	out := buf.String()
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("a hook result is not one line: %q", out)
	}
	if !strings.HasPrefix(out, "⚙ turn.complete failed (exit 1): ") {
		t.Fatalf("the clipped line lost its words: %q", out)
	}
	if n := len([]rune(strings.TrimRight(out, "\n"))); n > 164 {
		t.Fatalf("the clipped line is %d runes, want at most 164", n)
	}
}
