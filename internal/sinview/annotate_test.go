package sinview

// The annotate mode's tests: the command opens it on the last settled answer,
// the motions move a byte range, the comment list fills and empties, and the
// strip paints at any width.

import (
	"strings"
	"testing"
	"unicode/utf8"

	"dm/internal/cells"
	"dm/internal/sin"
	"dm/internal/tui"
)

// annotateModel opens the mode on one answer at a size.
func annotateModel(t *testing.T, cols, rows int, answer string) *model {
	t.Helper()
	m := modelFor(t, fakeLog(t, "main", assistantRecord(answer)), cols, rows)
	typeLine(m, "/annotate")
	m.key(tui.Key{Name: "enter"})
	if !m.annotate {
		t.Fatalf("/annotate did not open the mode: %q (%v)", m.notice, m.noticeErr)
	}
	return m
}

// selected is the text the selection covers.
func selected(m *model) string { return m.anText[m.anStart:m.anEnd] }

// TestAnnotateOpensOnTheLastSettledAnswer proves the command opens the mode on
// the last assistant answer, with its first word selected.
func TestAnnotateOpensOnTheLastSettledAnswer(t *testing.T) {
	const first = "an earlier answer\n"
	const last = "The quick brown fox.\n"
	log := fakeLog(t, "main", assistantRecord(first), userRecord("go on"), assistantRecord(last))
	m := modelFor(t, log, 80, 24)
	typeLine(m, "/annotate")
	if !m.pickerOpen() {
		t.Fatal("/annotate is not a command the picker knows")
	}
	m.key(tui.Key{Name: "enter"})

	if !m.annotate {
		t.Fatalf("/annotate did not open the mode: %q", m.notice)
	}
	if m.notice != "" || m.noticeErr {
		t.Errorf("the open mode left the notice %q err=%v", m.notice, m.noticeErr)
	}
	if m.anSeq != 3 {
		t.Errorf("the mode targets Seq %d, want the last answer's 3", m.anSeq)
	}
	if m.anText != last {
		t.Errorf("anText = %q, want the last answer's content %q", m.anText, last)
	}
	if got := selected(m); got != "The" {
		t.Errorf("the opening selection is %q, want the first word %q", got, "The")
	}
	if m.anStart != 0 || m.anEnd != 3 {
		t.Errorf("the opening range is %d..%d, want 0..3", m.anStart, m.anEnd)
	}
	if len(m.prompt) != 0 {
		t.Errorf("the mode left the line %q, want it empty", string(m.prompt))
	}
}

// TestAnnotateRefusesASecondOpen proves a second /annotate while the mode is open
// reports the mode is already open and changes nothing.
func TestAnnotateRefusesASecondOpen(t *testing.T) {
	m := annotateModel(t, 80, 24, "The quick brown fox.\n")
	m.key(tui.Key{Name: "w"})
	before := [4]any{m.anSeq, m.anStart, m.anEnd, len(m.anList)}

	m.command("/annotate")
	if !m.noticeErr || !strings.Contains(m.notice, "annotate") {
		t.Errorf("a second /annotate said %q err=%v, want one error notice", m.notice, m.noticeErr)
	}
	if after := [4]any{m.anSeq, m.anStart, m.anEnd, len(m.anList)}; after != before {
		t.Errorf("a second /annotate moved the mode: %v, want %v", after, before)
	}
	// The alias dispatches the same command, and refuses the same way.
	m.notice = ""
	m.command("/comment")
	if !m.noticeErr || !strings.Contains(m.notice, "already open") {
		t.Errorf("/comment said %q err=%v, want the same refusal", m.notice, m.noticeErr)
	}
}

// TestAnnotateRefusesWithNoAnswer proves a session with no settled assistant
// answer refuses with one error notice and opens nothing.
func TestAnnotateRefusesWithNoAnswer(t *testing.T) {
	for _, c := range []struct {
		name string
		recs []sin.Record
	}{
		{"no records at all", nil},
		{"a user turn alone", []sin.Record{userRecord("hello")}},
		{"an assistant record with blank content", []sin.Record{assistantRecord("   \n")}},
	} {
		m := modelFor(t, fakeLog(t, "main", c.recs...), 80, 24)
		m.command("/annotate")
		if m.annotate {
			t.Errorf("%s: the mode opened with nothing to annotate", c.name)
		}
		if !m.noticeErr || m.notice == "" {
			t.Errorf("%s: the refusal left the notice %q err=%v, want one error notice", c.name, m.notice, m.noticeErr)
		}
		if m.anSeq != noOrigin {
			t.Errorf("%s: the refused mode kept target seq %d", c.name, m.anSeq)
		}
	}
}

// TestAnnotateMotionsMoveTheByteRange proves w, b, e, h and l move and extend
// the selection exactly as stated, by byte offset.
func TestAnnotateMotionsMoveTheByteRange(t *testing.T) {
	const answer = "The quick brown fox jumps.\n"
	m := annotateModel(t, 80, 24, answer)
	steps := []struct {
		key   string
		start int
		end   int
	}{
		{"w", 0, 9},   // The quick
		{"w", 0, 15},  // The quick brown
		{"w", 0, 19},  // The quick brown fox
		{"b", 10, 15}, // brown
		{"b", 4, 9},   // quick
		{"b", 0, 3},   // The
		{"b", 0, 3},   // the head of the text does not move
		{"e", 0, 3},   // at the word end already
		{"l", 0, 4},   // one rune right
		{"h", 0, 3},   // one rune left
		{"h", 0, 2},   // one rune left again
		{"h", 0, 1},
		{"h", 0, 0}, // the far edge never goes past the start
		{"e", 0, 3}, // e from inside a word reaches its end
	}
	for _, s := range steps {
		m.key(tui.Key{Name: s.key})
		if m.anStart != s.start || m.anEnd != s.end {
			t.Errorf("after %s the range is %d..%d, want %d..%d (%q)",
				s.key, m.anStart, m.anEnd, s.start, s.end, selected(m))
		}
		if m.anStart > m.anEnd {
			t.Fatalf("after %s the range inverted: %d..%d", s.key, m.anStart, m.anEnd)
		}
	}
	// l never walks past the end of the text.
	for range len(answer) + 8 {
		m.key(tui.Key{Name: "l"})
	}
	if m.anEnd != len(m.anText) && m.anEnd != len(answer)-1 {
		if m.anEnd > len(m.anText) {
			t.Errorf("l walked the selection past the text: %d > %d", m.anEnd, len(m.anText))
		}
	}
}

// TestAnnotateCommentLandsInTheList proves enter opens the comment, a typed
// comment lands in anList on the second enter, and the line is cleared.
func TestAnnotateCommentLandsInTheList(t *testing.T) {
	m := annotateModel(t, 80, 24, "The quick brown fox.\n")
	m.key(tui.Key{Name: "w"}) // The quick
	if m.anEditing {
		t.Fatal("the mode is editing before enter")
	}
	m.key(tui.Key{Name: "enter"})
	if !m.anEditing {
		t.Fatal("enter did not open the comment")
	}
	if len(m.prompt) != 0 || m.caret != 0 {
		t.Fatalf("the comment opened on %q caret %d, want an empty line", string(m.prompt), m.caret)
	}
	typeLine(m, "why this word")
	m.key(tui.Key{Name: "enter"})

	if m.anEditing {
		t.Error("the second enter did not return to selection")
	}
	if len(m.anList) != 1 {
		t.Fatalf("anList holds %d entries, want 1: %+v", len(m.anList), m.anList)
	}
	want := annotation{Seq: m.anSeq, Start: 0, End: 9, Note: "why this word"}
	if m.anList[0] != want {
		t.Errorf("the annotation is %+v, want %+v", m.anList[0], want)
	}
	if len(m.prompt) != 0 || m.caret != 0 {
		t.Errorf("the committed comment left the line %q caret %d", string(m.prompt), m.caret)
	}
	if m.anStart != 0 || m.anEnd != 9 {
		t.Errorf("the selection moved to %d..%d, want it left at 0..9", m.anStart, m.anEnd)
	}
}

// TestAnnotateEmptyCommentIsRefused proves an empty comment is refused with one
// notice and the operator stays editing, so a keystroke cannot throw the words
// away.
func TestAnnotateEmptyCommentIsRefused(t *testing.T) {
	m := annotateModel(t, 80, 24, "The quick brown fox.\n")
	m.key(tui.Key{Name: "enter"})
	for _, blank := range []string{"", "   "} {
		m.prompt, m.caret = nil, 0
		typeLine(m, blank)
		m.key(tui.Key{Name: "enter"})
		if !m.anEditing {
			t.Fatalf("%q: the refused comment left editing", blank)
		}
		if len(m.anList) != 0 {
			t.Fatalf("%q: the refused comment landed in anList: %+v", blank, m.anList)
		}
		if !m.noticeErr || m.notice == "" {
			t.Errorf("%q: the refusal left the notice %q err=%v, want one error notice", blank, m.notice, m.noticeErr)
		}
	}
}

// TestAnnotateEscKeepsTheSelectionThenLeaves proves esc while editing abandons
// the comment and keeps the selection, and esc again leaves the mode and clears
// the list.
func TestAnnotateEscKeepsTheSelectionThenLeaves(t *testing.T) {
	m := annotateModel(t, 80, 24, "The quick brown fox.\n")
	m.key(tui.Key{Name: "w"}) // The quick, 0..9
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "half a thought")

	m.key(tui.Key{Name: "esc"})
	if !m.annotate {
		t.Fatal("esc while editing left the mode")
	}
	if m.anEditing {
		t.Error("esc while editing left the comment open")
	}
	if len(m.prompt) != 0 {
		t.Errorf("esc left the half-written comment %q in the line", string(m.prompt))
	}
	if m.anStart != 0 || m.anEnd != 9 {
		t.Errorf("esc moved the selection to %d..%d, want it kept at 0..9", m.anStart, m.anEnd)
	}
	if len(m.anList) != 0 {
		t.Errorf("esc landed the abandoned comment in anList: %+v", m.anList)
	}

	// One comment in the list, then esc leaves and clears.
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "kept")
	m.key(tui.Key{Name: "enter"})
	if len(m.anList) != 1 {
		t.Fatalf("anList holds %d entries, want 1", len(m.anList))
	}
	m.key(tui.Key{Name: "esc"})
	if m.annotate {
		t.Error("esc did not leave the mode")
	}
	if len(m.anList) != 0 {
		t.Errorf("leaving the mode kept %d annotations", len(m.anList))
	}
	if m.anSeq != noOrigin || m.anText != "" || m.anStart != 0 || m.anEnd != 0 {
		t.Errorf("leaving the mode kept the target: seq %d text %q range %d..%d",
			m.anSeq, m.anText, m.anStart, m.anEnd)
	}
}

// TestAnnotateCtrlDDropsTheCoveringAnnotation proves ctrl+d drops the comment
// whose range covers the selection, and the last one when none does, and says
// nothing at all about an empty list.
func TestAnnotateCtrlDDropsTheCoveringAnnotation(t *testing.T) {
	m := annotateModel(t, 80, 24, "The quick brown fox.\n")

	// An empty list is silent.
	m.notice, m.noticeErr = "", false
	m.key(tui.Key{Name: "ctrl+d"})
	if m.notice != "" || m.noticeErr {
		t.Errorf("ctrl+d on an empty list said %q err=%v, want nothing", m.notice, m.noticeErr)
	}

	// One comment on The, one on brown.
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "first")
	m.key(tui.Key{Name: "enter"})
	m.key(tui.Key{Name: "w"})
	m.key(tui.Key{Name: "w"})
	m.key(tui.Key{Name: "w"})
	m.key(tui.Key{Name: "b"}) // brown, 10..15
	if got := selected(m); got != "brown" {
		t.Fatalf("the selection is %q, want brown", got)
	}
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "second")
	m.key(tui.Key{Name: "enter"})
	if len(m.anList) != 2 {
		t.Fatalf("anList holds %d entries, want 2: %+v", len(m.anList), m.anList)
	}

	// The covering one goes, whichever it is in the list.
	m.anStart, m.anEnd = 0, 3
	m.key(tui.Key{Name: "ctrl+d"})
	if len(m.anList) != 1 || m.anList[0].Note != "second" {
		t.Fatalf("ctrl+d on the covered range left %+v, want the second alone", m.anList)
	}

	// A selection nothing covers drops the last one.
	m.anStart, m.anEnd = 20, 24
	m.key(tui.Key{Name: "ctrl+d"})
	if len(m.anList) != 0 {
		t.Errorf("ctrl+d with nothing covering the range left %+v, want the list empty", m.anList)
	}
}

// TestAnnotateSwallowsEveryOtherKey proves the motions are the whole vocabulary:
// a rune the mode does not name never reaches the prompt line.
func TestAnnotateSwallowsEveryOtherKey(t *testing.T) {
	m := annotateModel(t, 80, 24, "The quick brown fox.\n")
	before := [2]int{m.anStart, m.anEnd}
	for _, name := range []string{"q", "x", "z", "/", "@", "1", " ", "7", "ctrl+p", "tab"} {
		cmds := m.key(tui.Key{Name: name})
		if len(cmds) != 0 {
			t.Errorf("%q asked the loop for %+v, want nothing", name, cmds)
		}
		if len(m.prompt) != 0 {
			t.Errorf("%q landed in the line: %q", name, string(m.prompt))
		}
		if !m.annotate {
			t.Fatalf("%q closed the mode", name)
		}
		if m.anStart != before[0] || m.anEnd != before[1] {
			t.Errorf("%q moved the selection to %d..%d, want %d..%d",
				name, m.anStart, m.anEnd, before[0], before[1])
		}
	}
	// A slash in a comment line is a character, not a command.
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "/not a command")
	if m.pickerOpen() {
		t.Error("a slash in a comment line opened the command picker")
	}
	if got := string(m.prompt); got != "/not a command" {
		t.Errorf("the comment line holds %q, want the slash kept as text", got)
	}
}

// TestAnnotateOpensWhileATurnRuns proves a turn in flight does not refuse
// /annotate: the mode changes only the frame's own state, so Reads is load
// bearing. m.busy is left exactly as it was.
func TestAnnotateOpensWhileATurnRuns(t *testing.T) {
	fake := &fakeChat{}
	log := fakeLog(t, "main", assistantRecord("The quick brown fox.\n"))
	m := modelFor(t, log, 80, 24)
	m.agent = fake
	m.busy = true

	m.command("/annotate")
	if !m.annotate {
		t.Fatalf("/annotate was refused while a turn ran: %q", m.notice)
	}
	if !m.busy {
		t.Error("opening the mode cleared the busy mark")
	}
	if fake.calls != 0 {
		t.Errorf("the mode sent %d turns, want none", fake.calls)
	}
	// The whole command path agrees: readsCommand holds for it, so enter's busy
	// gate lets it through.
	if !readsCommand("/annotate") {
		t.Error("readsCommand does not hold for /annotate, so a busy frame would refuse it")
	}
}

// TestAnnotateSelectionPaintsTheFocusGround proves the selected runes of the
// target answer carry the focus ground and no other answer text changes colour.
func TestAnnotateSelectionPaintsTheFocusGround(t *testing.T) {
	for _, cols := range []int{80, 30} {
		m := annotateModel(t, cols, 24, "The quick brown fox.\n")
		m.key(tui.Key{Name: "w"}) // The quick
		rows := m.transcript(m.layoutOf().width)

		grounded := 0
		var covered string
		for _, row := range rows {
			for _, s := range row {
				if s.BG == th.Palette.RailFocusBG {
					grounded++
					covered += s.Text
				}
			}
		}
		if grounded == 0 {
			t.Fatalf("%d cols: no span carries the selection ground", cols)
		}
		if strings.TrimRight(covered, " ") != "The quick" {
			t.Errorf("%d cols: the selected runes are %q, want %q", cols, covered, "The quick")
		}
		// A closed mode paints no selection ground at all.
		m.key(tui.Key{Name: "esc"})
		for _, row := range m.transcript(m.layoutOf().width) {
			for _, s := range row {
				if s.BG == th.Palette.RailFocusBG {
					t.Errorf("%d cols: a closed mode still paints the selection ground on %q", cols, s.Text)
				}
			}
		}
	}
}

// TestAnnotateStripPaintsAtWideAndNarrowWidths proves the strip's two texts
// paint, the strip never overlaps the header, the transcript or the footer, and
// a narrow frame loses hints from the tail rather than breaking the layout.
func TestAnnotateStripPaintsAtWideAndNarrowWidths(t *testing.T) {
	answer := "The quick brown fox jumps over the lazy dog.\n"
	for _, cols := range []int{100, 60, 30, 16, 8, 4} {
		m := annotateModel(t, cols, 20, answer)
		l := m.layoutOf()
		if l.anStrip < 0 {
			t.Fatalf("%d cols: the mode has no strip row", cols)
		}
		if l.anStrip <= l.header || l.anStrip >= l.footer {
			t.Errorf("%d cols: the strip row %d sits at the header %d or the footer %d",
				cols, l.anStrip, l.header, l.footer)
		}
		if l.anStrip < l.bodyTop+l.bodyRows {
			t.Errorf("%d cols: the strip row %d overlaps the body ending at %d",
				cols, l.anStrip, l.bodyTop+l.bodyRows)
		}
		// Every painted row is exactly the frame width, so nothing spills.
		lines := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")
		if len(lines) != m.rows {
			t.Fatalf("%d cols: %d rows painted, want %d", cols, len(lines), m.rows)
		}
		for i, line := range lines {
			if got := cells.Cells(line); got != m.cols {
				t.Errorf("%d cols: row %d is %d cells, want %d", cols, i, got, m.cols)
			}
		}
		strip := contentOf(m, lines[l.anStrip])
		if strings.TrimSpace(strip) == "" {
			t.Errorf("%d cols: the strip painted nothing", cols)
			continue
		}
		if cols >= 100 && !strings.Contains(strip, anSelectHint) {
			t.Errorf("%d cols: the wide strip lost the hints: %q", cols, strings.TrimRight(strip, " "))
		}
		if cols >= 30 && !strings.HasPrefix(strip, "0 annotations") {
			t.Errorf("%d cols: the strip opens %q, want the count", cols, strip)
		}

		// While editing, the strip quotes the selection and names the two keys.
		m.key(tui.Key{Name: "enter"})
		l = m.layoutOf()
		lines = strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")
		strip = contentOf(m, lines[l.anStrip])
		if l.width > cells.Cells(anEditHint)+2 && !strings.Contains(strip, anEditHint) {
			t.Errorf("%d cols: the editing strip lost its hint: %q", cols, strip)
		}
		if l.width > cells.Cells(anEditHint)+8 && !strings.Contains(strip, `"The"`) {
			t.Errorf("%d cols: the editing strip did not quote the selection: %q", cols, strip)
		}
	}
}

// TestAnnotateStripQuotesALongSelectionCut proves a selection wider than the
// frame is cut with an ellipsis, so the strip never spills.
func TestAnnotateStripQuotesALongSelectionCut(t *testing.T) {
	m := annotateModel(t, 40, 20, "averyveryverylongword and more\n")
	m.key(tui.Key{Name: "enter"})
	l := m.layoutOf()
	lines := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")
	strip := contentOf(m, lines[l.anStrip])
	if !strings.Contains(strip, cells.Ellipsis) {
		t.Errorf("the cut quote carries no ellipsis: %q", strip)
	}
	if got := cells.Cells(lines[l.anStrip]); got != m.cols {
		t.Errorf("the strip row is %d cells, want %d", got, m.cols)
	}
}

// TestAnnotateKeybindingsNameTheModeKeys proves /keybindings lists the mode's
// keys in the same shape as its neighbours.
func TestAnnotateKeybindingsNameTheModeKeys(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("go")), 100, 30)
	m.showKeybindings()
	text := strings.Join(m.panel, "\n")
	for _, want := range []string{
		"the annotate mode, at /annotate",
		"w / b", "h / l", "e", "enter", "ctrl+d", "ctrl+s", "esc",
		"next word, or the whole selection to the previous word",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the keybindings panel is missing %q", want)
		}
	}
	// Every row the mode's section names has a sentence, like its neighbours.
	found := false
	for _, s := range keySections {
		if s.title != "the annotate mode, at /annotate" {
			continue
		}
		found = true
		for _, k := range s.keys {
			if k.keys == "" || k.label == "" {
				t.Errorf("the annotate row %+v is missing a key or a sentence", k)
			}
		}
	}
	if !found {
		t.Error("the keybindings have no annotate section")
	}
}

// TestAnnotateStripIsAbsentWithTheModeClosed proves a closed mode costs no row:
// the strip exists only while the mode is open.
func TestAnnotateStripIsAbsentWithTheModeClosed(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", assistantRecord("The quick brown fox.\n")), 80, 20)
	if l := m.layoutOf(); l.anStrip != -1 {
		t.Fatalf("a closed mode took strip row %d", l.anStrip)
	}
	m.command("/annotate")
	if l := m.layoutOf(); l.anStrip < 0 {
		t.Fatalf("the open mode took no strip row: %+v", m.layoutOf())
	}
	m.key(tui.Key{Name: "esc"})
	if l := m.layoutOf(); l.anStrip != -1 {
		t.Errorf("leaving the mode kept strip row %d", l.anStrip)
	}
}

// TestAnnotateTargetSurvivesALaterRecord proves the target is a snapshot taken
// when the mode opens: a different log behind the same mode cannot move it.
func TestAnnotateTargetSurvivesALaterRecord(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", assistantRecord("The quick brown fox.\n")), 80, 24)
	m.command("/annotate")
	if m.anSeq != 1 {
		t.Fatalf("the mode targets Seq %d, want 1", m.anSeq)
	}
	text := m.anText
	// The frame's log moves on: another session with a later answer behind it.
	m.log = fakeLog(t, "main", assistantRecord("The quick brown fox.\n"), assistantRecord("a later answer entirely\n"))
	if m.anSeq != 1 || m.anText != text {
		t.Errorf("a later record moved the target: seq %d text %q", m.anSeq, m.anText)
	}
	if got := selected(m); got != "The" {
		t.Errorf("a later record moved the selection to %q", got)
	}
	// A repaint at this width still paints the selection out of the snapshot.
	m.transcript(m.layoutOf().width)
	if got := selected(m); got != "The" {
		t.Errorf("the repaint moved the selection to %q", got)
	}
}

// TestAnnotateSelectionKeepsTheMapTrue proves painting the selection splits the
// painted runs without losing the map: every offset still names the record's
// rune, and a click inside the selection names its own byte.
func TestAnnotateSelectionKeepsTheMapTrue(t *testing.T) {
	const answer = "A **bold run** then `code` here.\n"
	m := modelFor(t, fakeLog(t, "main", assistantRecord(answer)), 80, 24)
	width := m.layoutOf().width
	m.transcript(width)
	m.command("/annotate")
	m.key(tui.Key{Name: "w"})
	m.key(tui.Key{Name: "w"})
	m.transcript(width)

	if len(m.cacheOrigins) != len(m.cache) {
		t.Fatalf("the selection broke the map: %d origins for %d rows", len(m.cacheOrigins), len(m.cache))
	}
	for i, o := range m.cacheOrigins {
		if o.seq == noOrigin {
			continue
		}
		if len(o.offs) != len(m.cache[i]) {
			t.Errorf("row %d: %d offsets for %d segments", i, len(o.offs), len(m.cache[i]))
		}
		for j, at := range o.offs {
			if at == noOrigin {
				continue
			}
			if at < 0 || at >= len(answer) {
				t.Errorf("row %d seg %d: offset %d is outside the answer", i, j, at)
				continue
			}
			held, _ := utf8.DecodeRuneInString(answer[at:])
			painted, _ := utf8.DecodeRuneInString(m.cache[i][j].Text)
			if held != painted {
				t.Errorf("row %d seg %d: answer[%d:] holds %q, painted %q", i, j, at, held, painted)
			}
		}
	}
	row, col := rowOf(t, m, "bold run")
	seq, at, ok := m.originAt(row, col+2)
	if !ok {
		t.Fatalf("a column inside the selection named no rune: %q", plainRow(m.cache[row]))
	}
	if seq != 1 {
		t.Errorf("seq = %d, want 1", seq)
	}
	if !strings.HasPrefix(answer[at:], "ld run") {
		t.Errorf("the column named src[%d:] = %q, want it to open %q", at, answer[at:], "ld run")
	}
}
