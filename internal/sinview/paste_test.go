package sinview

// The paste placeholder's tests: a large block becomes one rune in the line and
// paints as its label, so the frame's cost does not follow the block's length,
// and every door out of the view splices the block back byte for byte.

import (
	"os"
	"strings"
	"testing"

	"dm/internal/tui"
)

// pasteOf inserts body through the paste key, the way the loop hands it over.
func pasteOf(m *model, body string) {
	m.key(tui.Key{Name: "paste", Text: body})
}

// TestPasteLargeBlockBecomesOnePlaceholder pins the cost: a 1 MB paste leaves a
// short line, and promptFitOf's row count is bounded by the label's width and
// not by the block.
func TestPasteLargeBlockBecomesOnePlaceholder(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 100, 24
	body := strings.Repeat("x", 1<<20)
	pasteOf(m, body)

	if len(m.prompt) > 4 {
		t.Fatalf("a 1 MB paste left %d runes in the line, want one placeholder", len(m.prompt))
	}
	if len(m.pastes) != 1 {
		t.Fatalf("the store holds %d entries, want one", len(m.pastes))
	}
	want := "[pasted 1048576 characters]"
	if got := m.pastes[0].label; got != want {
		t.Fatalf("label = %q, want %q", got, want)
	}
	room := m.promptRoom(m.layoutOf().width)
	fit := promptFitOf(m.prompt, m.caret, room, m.pastes)
	if len(fit.rows) > 3 {
		t.Fatalf("a 1 MB paste wrapped to %d rows, want a bounded block", len(fit.rows))
	}
	if n := len(promptFitOf(m.prompt, m.caret, room, m.pastes).rows); n != len(fit.rows) {
		t.Fatalf("row count is not stable across calls: %d and %d", n, len(fit.rows))
	}
}

// TestPastePlaceholderPaintsAsItsLabelOnOneRow pins the paint: the label paints
// in the prompt's ink on one row and the block never wraps.
func TestPastePlaceholderPaintsAsItsLabelOnOneRow(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 100, 24
	body := strings.Repeat("line\n", 400)
	pasteOf(m, body)

	rows := blockText(t, m)
	joined := strings.Join(rows, "\n")
	label := "[pasted 2000 characters]"
	if !strings.Contains(joined, label) {
		t.Fatalf("the label %q is not painted:\n%s", label, joined)
	}
	if len(rows) != 1 {
		t.Fatalf("the block painted on %d rows, want one: %q", len(rows), rows)
	}
}

// TestPasteBackspaceRemovesTheWholePlaceholder pins the edit rule: one press
// removes the block and its store entry is left with no rune.
func TestPasteBackspaceRemovesTheWholePlaceholder(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 80, 24
	pasteOf(m, strings.Repeat("y", 600))
	if len(m.prompt) != 1 {
		t.Fatalf("the line holds %d runes, want one placeholder", len(m.prompt))
	}
	m.key(tui.Key{Name: "backspace"})
	if len(m.prompt) != 0 || m.caret != 0 {
		t.Fatalf("backspace left %d runes, caret %d", len(m.prompt), m.caret)
	}
	// The orphaned entry no longer answers for any rune in the line.
	if got := m.promptText(); got != "" {
		t.Fatalf("the empty line expands to %q", got)
	}
}

// TestPasteSendsTheBlockByteForByte pins the send path: enter splices every
// placeholder back, so the loop sees the block the operator pasted.
func TestPasteSendsTheBlockByteForByte(t *testing.T) {
	m := newModel("main")
	fake := &fakeChat{}
	m.agent = fake
	m.cols, m.rows = 100, 24
	before := "pre "
	m.setInput(before, len([]rune(before)))
	body := "one\ntwo\n" + strings.Repeat("z", 700)
	// A block after typed text, and a second block after it.
	pasteOf(m, body)
	pasteOf(m, body)
	if len(m.prompt) != len([]rune(before))+2 {
		t.Fatalf("the line holds %d runes, want the text and two placeholders", len(m.prompt))
	}
	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("enter asked for %+v, want one read", cmds)
	}
	m.apply(cmds[0].Read())
	if fake.input != before+body+body {
		t.Fatalf("the loop saw %d runes, want the two blocks byte for byte", len([]rune(fake.input)))
	}
	if got := m.hist[len(m.hist)-1]; got != before+body+body {
		t.Fatalf("history holds %d runes, want the expanded line", len([]rune(got)))
	}
	if len(m.pastes) != 0 || len(m.prompt) != 0 {
		t.Fatalf("the send left store %d and line %d", len(m.pastes), len(m.prompt))
	}
}

// TestPasteQueuedStripPaintsTheRealText pins the queue path: a queued line holds
// the block, and the strip paints it with the row's neighbours intact.
func TestPasteQueuedStripPaintsTheRealText(t *testing.T) {
	fake := &queueChat{}
	m := busyModel(t, fake)
	body := strings.Repeat("q", 600)
	pasteOf(m, body)
	m.key(tui.Key{Name: "alt+enter"})
	if len(fake.held) != 1 || fake.held[0].Input != body {
		t.Fatalf("the loop queued %d lines, want the block byte for byte", len(fake.held))
	}
	m.busy = false
	rows := queueLines(t, m)
	if len(rows) == 0 {
		t.Fatal("the frame painted nothing")
	}
	// The strip shows the operator's own text, and the frame still paints.
	found := false
	for _, r := range rows {
		if strings.Contains(r, "qqqq") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the queued strip does not paint the block:\n%s", strings.Join(rows, "\n"))
	}
	// ctrl+o still toggles tool output beside a placeholder in the line.
	pasteOf(m, body)
	m.key(tui.Key{Name: "ctrl+o"})
	if !m.expandTools {
		t.Fatal("ctrl+o did not toggle beside a placeholder")
	}
	m.key(tui.Key{Name: "ctrl+o"})
	if m.expandTools {
		t.Fatal("ctrl+o did not toggle back")
	}
}

// TestPasteSurvivesAMention pins setInput: the mention completion rebuilds the
// line through it, and the placeholder must survive beside the accepted path.
func TestPasteSurvivesAMention(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 100, 24
	pasteOf(m, strings.Repeat("m", 700))
	// A mention token after the placeholder, with its list settled. A space
	// ends the run, because the token is the run of non-space runes at the
	// caret.
	m.files = []string{"main.go"}
	m.setInput(string(m.prompt)+" @main", 7)
	if len(m.prompt) != 7 {
		t.Fatalf("the line holds %d runes, want the placeholder and the token", len(m.prompt))
	}
	m.insertFile([]int{0}, true)
	if len(m.pastes) != 1 {
		t.Fatalf("the store holds %d entries after the mention, want the one", len(m.pastes))
	}
	if r := m.prompt[0]; r < placeholderBase {
		t.Fatalf("the placeholder rune became %q, want it kept", r)
	}
	got := m.promptText()
	if !strings.HasPrefix(got, strings.Repeat("m", 700)) {
		t.Fatalf("the block did not survive the mention: %d runes", len(got))
	}
	if !strings.Contains(got, "@main.go ") {
		t.Fatalf("the mention did not complete: %q", got[len(got)-20:])
	}
}

// TestPasteEditorRoundTrip pins the editor: edit writes the real block, and a
// large returned block folds back into one fresh placeholder.
func TestPasteEditorRoundTrip(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 100, 24
	body := strings.Repeat("e", 800)
	pasteOf(m, body)
	cmds := m.key(tui.Key{Name: "ctrl+g"})
	if len(cmds) != 1 || cmds[0].Exec == nil || m.editPath == "" {
		t.Fatalf("ctrl+g asked for %+v, want one editor command", cmds)
	}
	b, err := os.ReadFile(m.editPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != body {
		t.Fatalf("the editor file holds %d runes, want the block of %d", len([]rune(string(b))), len(body))
	}
	// The editor returns a large block: it folds into one fresh placeholder.
	back := strings.Repeat("r", 900)
	if err := os.WriteFile(m.editPath, []byte(back+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.applyNotice(tui.Notice{})
	if len(m.prompt) != 1 || len(m.pastes) != 1 {
		t.Fatalf("the fold left line %d store %d, want one placeholder", len(m.prompt), len(m.pastes))
	}
	if got := m.promptText(); got != back {
		t.Fatalf("the folded placeholder expands to %d runes, want %d", len(got), len(back))
	}
}

// TestPasteBelowTheThresholdIsLiteral pins the threshold: 512 runes of paste is
// typed text, and 513 is a placeholder.
func TestPasteBelowTheThresholdIsLiteral(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 100, 24
	body := strings.Repeat("t", pasteRunes)
	pasteOf(m, body)
	if len(m.pastes) != 0 {
		t.Fatalf("a %d rune paste made a placeholder, want literal text", pasteRunes)
	}
	if got := string(m.prompt); got != body {
		t.Fatalf("the line holds %d runes, want the %d typed", len(got), pasteRunes)
	}

	n := newModel("main")
	n.cols, n.rows = 100, 24
	pasteOf(n, strings.Repeat("t", pasteRunes+1))
	if len(n.pastes) != 1 || len(n.prompt) != 1 {
		t.Fatalf("a %d rune paste left line %d store %d, want one placeholder", pasteRunes+1, len(n.prompt), len(n.pastes))
	}
}

// TestPasteTypedPlane15RuneIsPlainText pins the lookup: a plane 15 rune with no
// store entry is ordinary text and expands to itself.
func TestPasteTypedPlane15RuneIsPlainText(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 100, 24
	// No store entry exists, so the rune is text.
	m.setInput(string(rune(placeholderBase+7)), 1)
	if got := m.promptText(); got != string(rune(placeholderBase+7)) {
		t.Fatalf("an unbacked plane 15 rune expanded to %q, want itself", got)
	}
	if _, ok := placeholderBlock(m.pastes, rune(placeholderBase+7)); ok {
		t.Fatal("an unbacked plane 15 rune named a store entry")
	}
	// With an entry behind it, the same rune names the block.
	pasteOf(m, strings.Repeat("p", 600))
	if got := m.promptText(); !strings.HasSuffix(got, strings.Repeat("p", 600)) {
		t.Fatalf("the backed placeholder expanded to %d runes, want the block", len(got))
	}
}
