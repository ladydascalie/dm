package sinview

// The annotate mode's tests: the command opens it on the last settled answer,
// the motions move a byte range, the comment list fills and empties, and the
// strip paints at any width.

import (
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"dm/internal/cells"
	"dm/internal/sin"
	"dm/internal/theme"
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

// TestAnnotateSelectionPaintsTheAccentBand proves the selected runes of the
// target answer carry the accent band with the rail ink on it, that the band
// reads far above the rail ground, and that no other answer text takes the
// band.
func TestAnnotateSelectionPaintsTheAccentBand(t *testing.T) {
	rail := th.Palette.RailBG
	if r := theme.Contrast(rail, th.Palette.BarAccent); r < 4.5 {
		t.Fatalf("the band on the rail ground = %.2f:1, want >= 4.5:1", r)
	}
	for _, cols := range []int{80, 30} {
		m := annotateModel(t, cols, 24, "The quick brown fox.\n")
		m.key(tui.Key{Name: "w"}) // The quick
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
				if s.FG != rail {
					t.Errorf("%d cols: %q on the band has ink %+v, want the rail ground %+v", cols, s.Text, s.FG, rail)
				}
				if r := theme.Contrast(s.FG, s.BG); r < 4.5 {
					t.Errorf("%d cols: %q on the band = %.2f:1, want >= 4.5:1", cols, s.Text, r)
				}
			}
		}
		if grounded == 0 {
			t.Fatalf("%d cols: no span carries the selection band", cols)
		}
		if strings.TrimRight(covered, " ") != "The quick" {
			t.Errorf("%d cols: the selected runes are %q, want %q", cols, covered, "The quick")
		}
		// A closed mode paints no selection band at all.
		m.key(tui.Key{Name: "esc"})
		for _, row := range m.transcript(m.layoutOf().width) {
			for _, s := range row {
				if s.BG == th.Palette.BarAccent {
					t.Errorf("%d cols: a closed mode still paints the selection band on %q", cols, s.Text)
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

// clickAt is a left press at a painted cell: the report the terminal sends,
// which carries the cell 1-based. col and row are the 0-based painted cell.
func clickAt(col, row int) tui.Mouse {
	return tui.Mouse{Col: col + 1, Row: row + 1, Button: 0}
}

// pressAt is one left press at a painted cell, at a pinned instant so the
// double-press window cannot race the wall clock. The clock is left as it was.
func pressAt(m *model, at time.Time, col, row int) {
	m.now = at
	m.mouse(clickAt(col, row))
	m.now = time.Time{}
}

// doubleClick is the pair of left presses that enters the mode from closed, at
// one pinned instant.
func doubleClick(m *model, col, row int) {
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	pressAt(m, at, col, row)
	pressAt(m, at.Add(50*time.Millisecond), col, row)
}

// paintFrame paints the model and returns the layout it painted at.
func paintFrame(m *model) layout {
	m.view()
	return m.layoutOf()
}

// cellOf finds the painted cell a word starts at: its body row and its content
// column, found through the same geometry the paint uses.
func cellOf(t *testing.T, m *model, want string) (col, row int) {
	t.Helper()
	l := m.layoutOf()
	lines := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows && y < len(lines); y++ {
		text := tui.StripStyles(lines[y])
		if l.margin > 0 {
			// The margin's own cell comes first in the painted row.
			g, _ := cells.FirstCluster(text)
			text = text[len(g):]
		}
		text = cells.Clip(text, l.width)
		if j := strings.Index(text, want); j >= 0 {
			return l.margin + cells.Cells(text[:j]), y
		}
	}
	t.Fatalf("no painted row holds %q:\n%s", want, m.view())
	return 0, 0
}

// TestClickSelectsTheWordUnderThePointer proves a left press names the word the
// operator pointed at, at a width where the answer wraps, and the mode stays
// open.
func TestClickSelectsTheWordUnderThePointer(t *testing.T) {
	const answer = "The quick brown fox jumps over the lazy dog and keeps running.\n"
	m := annotateModel(t, 40, 20, answer)
	col, row := cellOf(t, m, "brown")
	m.mouse(clickAt(col, row))

	if !m.annotate {
		t.Fatal("the click closed the mode")
	}
	if got := selected(m); got != "brown" {
		t.Errorf("the click selected %q, want %q", got, "brown")
	}
	want := strings.Index(answer, "brown")
	if m.anStart != want || m.anEnd != want+len("brown") {
		t.Errorf("the click named bytes %d..%d, want %d..%d", m.anStart, m.anEnd, want, want+len("brown"))
	}
	// A click in the middle of the second, wrapped row names its own word.
	col, row = cellOf(t, m, "lazy")
	m.mouse(clickAt(col, row))
	if got := selected(m); got != "lazy" {
		t.Errorf("the click on the wrapped row selected %q, want %q", got, "lazy")
	}
	if !m.annotate {
		t.Error("the second click closed the mode")
	}
}

// TestDoublePressOpensTheModeAndASinglePressDoesNot proves the way into the mode
// from closed is a double press: one press is what focusing this pane sends, so
// it leaves the mode closed, and a second press on the same word inside the
// window opens it on the word under the pointer.
func TestDoublePressOpensTheModeAndASinglePressDoesNot(t *testing.T) {
	const answer = "The quick brown fox jumps over the lazy dog.\n"
	log := fakeLog(t, "main", assistantRecord(answer))
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	// One press on the answer's word: the mode stays closed and nothing moves.
	m := modelFor(t, log, 60, 20)
	col, row := cellOf(t, m, "brown")
	pressAt(m, at, col, row)
	if m.annotate {
		t.Fatalf("one press opened the mode on %q", selected(m))
	}
	if m.anSeq != noOrigin {
		t.Errorf("one press kept target seq %d", m.anSeq)
	}

	// The second press on the same cell, inside the window, opens it there.
	pressAt(m, at.Add(50*time.Millisecond), col, row)
	if !m.annotate {
		t.Fatal("the second press inside the window did not open the mode")
	}
	if got := selected(m); got != "brown" {
		t.Errorf("the double press opened on %q, want %q", got, "brown")
	}

	// A second press outside the window is a fresh first press: closed again.
	far := modelFor(t, log, 60, 20)
	col, row = cellOf(t, far, "brown")
	pressAt(far, at, col, row)
	pressAt(far, at.Add(401*time.Millisecond), col, row)
	if far.annotate {
		t.Errorf("two presses apart by more than the window opened the mode on %q", selected(far))
	}

	// A second press on a different cell is not a pair either.
	other := modelFor(t, log, 60, 20)
	col, row = cellOf(t, other, "brown")
	col2, row2 := cellOf(t, other, "lazy")
	pressAt(other, at, col, row)
	pressAt(other, at.Add(50*time.Millisecond), col2, row2)
	if other.annotate {
		t.Errorf("presses on two cells opened the mode on %q", selected(other))
	}

	// A double click on one long word may land on two of its cells: that is
	// still one word, so it opens the mode there.
	long := modelFor(t, fakeLog(t, "main", assistantRecord("An extraordinary word.\n")), 60, 20)
	col, row = cellOf(t, long, "extraordinary")
	pressAt(long, at, col+2, row)
	pressAt(long, at.Add(50*time.Millisecond), col+7, row)
	if !long.annotate {
		t.Fatal("a double click across two cells of one word did not open the mode")
	}
	if got := selected(long); got != "extraordinary" {
		t.Errorf("the double press opened on %q, want %q", got, "extraordinary")
	}

	// A pair spends both presses, so a third press starts a new one and stays
	// closed.
	third := modelFor(t, log, 60, 20)
	col, row = cellOf(t, third, "brown")
	pressAt(third, at, col, row)
	pressAt(third, at.Add(50*time.Millisecond), col, row)
	if !third.annotate {
		t.Fatal("the pair did not open the mode")
	}
	third.key(tui.Key{Name: "esc"})
	if third.annotate {
		t.Fatal("esc left the mode open")
	}
	pressAt(third, at.Add(100*time.Millisecond), col, row)
	if third.annotate {
		t.Errorf("a press right after leaving the mode reopened it on %q", selected(third))
	}
}

// TestClickOnNothingChangesNothing proves a click on a painted mark, a pad, a
// fence label, the header or the footer changes nothing and never panics.
func TestClickOnNothingChangesNothing(t *testing.T) {
	const answer = "First answer here.\n\n- a bulleted item\n\n```go\nfunc aName() {}\n```\n\nshort\n"
	m := modelFor(t, fakeLog(t, "main", assistantRecord(answer)), 60, 20)
	m.command("/annotate")
	m.key(tui.Key{Name: "w"})
	l := paintFrame(m)
	before := [4]any{m.annotate, m.anSeq, m.anStart, m.anEnd}

	// The bullet marker, the fence label, the pad past the text, the header and
	// the footer.
	type spot struct {
		name     string
		col, row int
	}
	var spots []spot
	lines := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows && y < len(lines); y++ {
		text := cells.Clip(tui.StripStyles(lines[y]), l.margin+l.width)
		if strings.HasPrefix(text[l.margin:], "•") {
			spots = append(spots, spot{"the bullet marker", l.margin, y})
		}
		if strings.HasPrefix(text[l.margin:], "go") {
			spots = append(spots, spot{"the fence label", l.margin, y})
		}
		if strings.HasPrefix(text[l.margin:], "short") {
			spots = append(spots, spot{"the pad past the text", l.margin + l.width - 1, y})
		}
	}
	spots = append(spots,
		spot{"the header", l.margin, l.header},
		spot{"the footer", l.margin, l.footer},
		spot{"a column past the content width", m.cols - 1 + l.width, l.bodyTop},
		spot{"a row past the body", l.margin, l.bodyTop + l.bodyRows + 3},
		spot{"a negative row", l.margin, -1},
		spot{"a negative column", -1, l.bodyTop},
	)
	if len(spots) < 4 {
		t.Fatalf("the frame held too few marks to click: %+v", spots)
	}
	for _, s := range spots {
		m.mouse(clickAt(s.col, s.row))
		if after := [4]any{m.annotate, m.anSeq, m.anStart, m.anEnd}; after != before {
			t.Errorf("%s: the click changed the mode to %v, want %v", s.name, after, before)
		}
	}
	// A right press, a middle press and a release are not clicks either.
	col, row := cellOf(t, m, "bulleted")
	for _, ev := range []tui.Mouse{
		{Col: col, Row: row, Button: 1},
		{Col: col, Row: row, Button: 2},
		{Col: col, Row: row, Button: 0, Release: true},
	} {
		m.mouse(ev)
		if after := [4]any{m.annotate, m.anSeq, m.anStart, m.anEnd}; after != before {
			t.Errorf("%+v changed the mode to %v, want %v", ev, after, before)
		}
	}
}

// TestClickInAScrolledViewNamesTheRowUnderThePointer proves the pointer's row is
// mapped through the paint's own geometry: a scrolled view names the record the
// operator is looking at, not the row at that index from the top.
func TestClickInAScrolledViewNamesTheRowUnderThePointer(t *testing.T) {
	log := fakeLog(t, "main",
		assistantRecord("First answer here.\n"),
		assistantRecord("Second answer here.\n"),
		assistantRecord("Third answer here.\n"),
		assistantRecord("Fourth answer here.\n"),
		assistantRecord("Fifth answer here.\n"),
		assistantRecord("Sixth answer here.\n"),
		assistantRecord("Seventh answer here.\n"),
		assistantRecord("Eighth answer here.\n"),
	)
	m := modelFor(t, log, 40, 10)
	m.view()
	if m.maxOffset() == 0 {
		t.Fatal("the conversation does not scroll at this size")
	}
	m.scrollBy(1)
	if m.offset == 0 {
		t.Fatal("the window did not move off the tail")
	}
	l := paintFrame(m)

	// The body's first row is the second answer now, and the top index from the
	// head of the conversation is the first one.
	col, row := cellOf(t, m, "Second answer")
	seq, _, ok := m.clickOrigin(col, row)
	if !ok {
		t.Fatalf("the click at %d,%d named nothing: %q", col, row, plainRow(m.cache[0]))
	}
	if seq != 2 {
		t.Errorf("the click named seq %d, want the second answer's 2: the row is %d", seq, row)
	}
	// The same column at the top row of the window is not the first answer.
	if seq0, _, ok := m.clickOrigin(col, l.bodyTop); ok && seq0 == 1 {
		t.Errorf("the scrolled window still mapped the first answer: row %d", l.bodyTop)
	}
}

// TestClickWithTheModeClosedOpensItOnThatWord proves a double press on the last
// answer's word opens the mode on that word, and a press on an older answer
// leaves the mode closed and changes nothing: the mode covers the last settled
// answer alone.
func TestClickWithTheModeClosedOpensItOnThatWord(t *testing.T) {
	log := fakeLog(t, "main",
		assistantRecord("An older answer with words.\n"),
		userRecord("go on"),
		assistantRecord("The newest answer with words.\n"),
	)

	// An older answer is out of reach: the double press changes nothing at all.
	m := modelFor(t, log, 60, 20)
	if m.annotate {
		t.Fatal("the mode is open before the click")
	}
	col, row := cellOf(t, m, "older")
	doubleClick(m, col, row)
	if m.annotate {
		t.Errorf("a click on an earlier answer opened the mode on seq %d", m.anSeq)
	}
	if m.anSeq != noOrigin {
		t.Errorf("the refused click kept target seq %d", m.anSeq)
	}
	if m.notice != "" || m.noticeErr {
		t.Errorf("a click on an earlier answer said %q err=%v, want nothing", m.notice, m.noticeErr)
	}

	// The last answer's own word opens the mode there.
	m2 := modelFor(t, log, 60, 20)
	col, row = cellOf(t, m2, "newest")
	doubleClick(m2, col, row)
	if !m2.annotate {
		t.Fatalf("a click on the last answer did not open the mode: %q", m2.notice)
	}
	if m2.anSeq != 3 {
		t.Errorf("the mode targets seq %d, want the last answer's 3", m2.anSeq)
	}
	if got := selected(m2); got != "newest" {
		t.Errorf("the mode opened on %q, want %q", got, "newest")
	}
	if m2.anText != "The newest answer with words.\n" {
		t.Errorf("anText = %q, want the last record's content", m2.anText)
	}
}

// TestAnnotatePayloadShape pins the whole string: the heading, one numbered
// entry per comment, the quoted bytes, the comment indented two spaces, one
// blank line between entries and none after the last.
func TestAnnotatePayloadShape(t *testing.T) {
	const answer = "The quick brown fox jumps over the lazy dog.\n"
	m := annotateModel(t, 80, 24, answer)

	// Three comments on three words.
	for _, w := range []string{"quick", "brown", "lazy"} {
		at := strings.Index(answer, w)
		m.anStart, m.anEnd = at, at+len(w)
		m.key(tui.Key{Name: "enter"})
		typeLine(m, "note on "+w)
		m.key(tui.Key{Name: "enter"})
	}
	if len(m.anList) != 3 {
		t.Fatalf("anList holds %d entries, want 3: %+v", len(m.anList), m.anList)
	}
	want := "Annotating your last answer:\n" +
		"\n" +
		"1. \"quick\"\n" +
		"  note on quick\n" +
		"\n" +
		"2. \"brown\"\n" +
		"  note on brown\n" +
		"\n" +
		"3. \"lazy\"\n" +
		"  note on lazy"
	if got := annotatePayload(m.anList, m.anText, m.anSeq); got != want {
		t.Errorf("the payload is:\n%q\nwant:\n%q", got, want)
	}
}

// TestCtrlSSendsOneTurnWithTheWholePayload proves ctrl+s sends one user turn
// whose text is exactly the payload, and leaves the mode with an empty list.
func TestCtrlSSendsOneTurnWithTheWholePayload(t *testing.T) {
	const answer = "The quick brown fox jumps over the lazy dog.\n"
	log := fakeLog(t, "main", assistantRecord(answer))
	m := modelFor(t, log, 80, 24)
	fake := &fakeChat{}
	m.agent = fake
	m.command("/annotate")
	for _, w := range []string{"quick", "brown", "lazy"} {
		at := strings.Index(answer, w)
		m.anStart, m.anEnd = at, at+len(w)
		m.key(tui.Key{Name: "enter"})
		typeLine(m, "note on "+w)
		m.key(tui.Key{Name: "enter"})
	}
	want := "Annotating your last answer:\n" +
		"\n" +
		"1. \"quick\"\n" +
		"  note on quick\n" +
		"\n" +
		"2. \"brown\"\n" +
		"  note on brown\n" +
		"\n" +
		"3. \"lazy\"\n" +
		"  note on lazy"

	// The same door the prompt's enter takes, so the refusal path in enter does
	// not see it as a slash line.
	if isCommandLine(want) {
		t.Error("the payload reads as a command line")
	}
	cmds := m.key(tui.Key{Name: "ctrl+s"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("ctrl+s asked for %+v, want one read", cmds)
	}
	if !m.busy {
		t.Error("ctrl+s did not mark the turn busy")
	}
	m.apply(cmds[0].Read())
	if fake.calls != 1 {
		t.Errorf("the loop saw %d turns, want 1", fake.calls)
	}
	if fake.input != want {
		t.Errorf("the turn text is:\n%q\nwant:\n%q", fake.input, want)
	}
	if m.annotate {
		t.Error("the mode is still open after the send")
	}
	if len(m.anList) != 0 {
		t.Errorf("the send kept %d annotations", len(m.anList))
	}
	if m.anSeq != noOrigin || m.anText != "" {
		t.Errorf("the send kept the target: seq %d text %q", m.anSeq, m.anText)
	}
}

// TestAnnotateQuoteCutsAtTwoHundredRunes proves a quote longer than the cut ends
// with the ellipsis, and one exactly at the cut keeps its last rune.
func TestAnnotateQuoteCutsAtTwoHundredRunes(t *testing.T) {
	long := strings.Repeat("a", 300)
	m := annotateModel(t, 80, 24, long+"\n")
	m.anStart, m.anEnd = 0, 300
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "long")
	m.key(tui.Key{Name: "enter"})

	got := annotatePayload(m.anList, m.anText, m.anSeq)
	quote := strings.SplitN(got, "\n", 3)[2]
	quote = strings.TrimPrefix(quote, "1. \"")
	quote = strings.SplitN(quote, "\"\n", 2)[0]
	if n := len([]rune(quote)); n != anQuoteCut {
		t.Errorf("the cut quote is %d runes, want %d", n, anQuoteCut)
	}
	if !strings.HasSuffix(quote, "…") {
		t.Errorf("the cut quote ends %q, want the ellipsis", quote[len(quote)-2:])
	}
	if strings.Contains(quote, "…") && strings.Count(quote, "…") != 1 {
		t.Errorf("the cut quote holds %d ellipses, want one", strings.Count(quote, "…"))
	}

	// A span exactly at the cut is not cut, so its own last rune survives.
	m.anList = []annotation{{Seq: m.anSeq, Start: 0, End: anQuoteCut, Note: "exact"}}
	got = annotatePayload(m.anList, m.anText, m.anSeq)
	if strings.Contains(strings.SplitN(got, "\n", 4)[2], "…") {
		t.Errorf("a quote at the cut was elided: %q", got)
	}
}

// TestAnnotateQuoteFoldsNewlines proves a newline inside a quote becomes one
// space, and a comment with newlines keeps every line at the two-space indent.
func TestAnnotateQuoteFoldsNewlines(t *testing.T) {
	const answer = "first line\nsecond line\n"
	m := annotateModel(t, 80, 24, answer)
	m.anStart, m.anEnd = 0, len(answer)-1 // both lines, no trailing newline
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "one")
	m.key(tui.Key{Name: "shift+enter"})
	typeLine(m, "two")
	if got := string(m.prompt); got != "one\ntwo" {
		t.Fatalf("the comment line is %q, want two lines", got)
	}
	m.key(tui.Key{Name: "enter"})
	if len(m.anList) != 1 {
		t.Fatalf("anList holds %d entries, want 1: %+v", len(m.anList), m.anList)
	}
	want := "Annotating your last answer:\n\n1. \"first line second line\"\n  one\n  two"
	if got := annotatePayload(m.anList, m.anText, m.anSeq); got != want {
		t.Errorf("the payload is:\n%q\nwant:\n%q", got, want)
	}
}

// TestCtrlSOnAnEmptyListSaysSo proves an empty list sends nothing, says there is
// nothing to send, and stays in the mode.
func TestCtrlSOnAnEmptyListSaysSo(t *testing.T) {
	m := annotateModel(t, 80, 24, "The quick brown fox.\n")
	fake := &fakeChat{}
	m.agent = fake

	cmds := m.key(tui.Key{Name: "ctrl+s"})
	if len(cmds) != 0 {
		t.Errorf("ctrl+s on an empty list asked for %+v, want nothing", cmds)
	}
	if !m.annotate {
		t.Error("ctrl+s on an empty list closed the mode")
	}
	if !m.noticeErr || !strings.Contains(m.notice, "nothing to send") {
		t.Errorf("ctrl+s on an empty list said %q err=%v, want one error notice", m.notice, m.noticeErr)
	}
	if fake.calls != 0 || m.busy {
		t.Errorf("ctrl+s on an empty list started a turn: %d calls, busy %v", fake.calls, m.busy)
	}
}

// TestCtrlSWhileBusyRefuses proves a turn in flight refuses ctrl+s with the
// frame's own busy wording and sends nothing.
func TestCtrlSWhileBusyRefuses(t *testing.T) {
	m := annotateModel(t, 80, 24, "The quick brown fox.\n")
	fake := &fakeChat{}
	m.agent = fake
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "a note")
	m.key(tui.Key{Name: "enter"})
	if len(m.anList) != 1 {
		t.Fatalf("anList holds %d entries, want 1", len(m.anList))
	}
	m.busy = true

	cmds := m.key(tui.Key{Name: "ctrl+s"})
	if len(cmds) != 0 {
		t.Errorf("ctrl+s while busy asked for %+v, want nothing", cmds)
	}
	if want := "busy: finish or esc first"; m.notice != want || !m.noticeErr {
		t.Errorf("ctrl+s while busy said %q err=%v, want %q", m.notice, m.noticeErr, want)
	}
	if fake.calls != 0 {
		t.Errorf("ctrl+s while busy sent %d turns, want none", fake.calls)
	}
	if !m.annotate {
		t.Error("the refused send closed the mode")
	}
	if len(m.anList) != 1 {
		t.Errorf("the refused send dropped the list: %+v", m.anList)
	}
}

// TestClickUnderAPanelOrPickerChangesNothing proves a surface that owns the frame
// swallows the click whole: the rows under it are not the conversation's.
func TestClickUnderAPanelOrPickerChangesNothing(t *testing.T) {
	const answer = "The quick brown fox.\n"
	m := modelFor(t, fakeLog(t, "main", assistantRecord(answer)), 60, 20)
	m.command("/annotate")
	m.key(tui.Key{Name: "w"})
	before := [4]any{m.annotate, m.anSeq, m.anStart, m.anEnd}

	// A panel over the body.
	m.openPanel([]string{"a panel line"})
	paintFrame(m)
	for y := 0; y < m.rows; y++ {
		for x := 0; x < m.cols; x += 3 {
			m.mouse(clickAt(x, y))
			if after := [4]any{m.annotate, m.anSeq, m.anStart, m.anEnd}; after != before {
				t.Fatalf("a click at %d,%d under a panel changed the mode to %v", x, y, after)
			}
		}
	}
	m.panel = nil

	// The command picker, whose line holds a slash. The mode is closed first:
	// its own comment line never opens a picker.
	m.key(tui.Key{Name: "esc"})
	m.prompt = []rune("/tim")
	if !m.pickerOpen() {
		t.Fatal("the command picker did not open")
	}
	paintFrame(m)
	for y := 0; y < m.rows; y++ {
		for x := 0; x < m.cols; x += 3 {
			m.mouse(clickAt(x, y))
		}
	}
	if !m.pickerOpen() {
		t.Error("a click closed the picker")
	}
	if m.annotate {
		t.Error("a click under the picker opened the mode")
	}
}

// TestClickOnAnAnswerRowWithTheModeClosedNeedsAnAnswer proves a click on a
// session with no answer opens nothing and never panics.
func TestClickOnAnAnswerRowWithNoAnswerOpensNothing(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("only a question")), 60, 20)
	l := paintFrame(m)
	for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
		for x := 0; x < m.cols; x++ {
			m.mouse(clickAt(x, y))
		}
	}
	if m.annotate {
		t.Error("a click on a session with no answer opened the mode")
	}
	if m.anSeq != noOrigin {
		t.Errorf("the refused click kept target seq %d", m.anSeq)
	}
}

// TestFixF5ClickOnAnEarlierAnswerChangesNothing proves the mode covers the last
// settled answer alone: a click on an earlier answer leaves the mode closed and
// the mode's state untouched, and a click on the last answer's word still opens
// it there.
func TestFixF5ClickOnAnEarlierAnswerChangesNothing(t *testing.T) {
	log := fakeLog(t, "main",
		assistantRecord("the earlier answer text\n"),
		userRecord("go on"),
		assistantRecord("the latest answer text\n"),
	)
	m := modelFor(t, log, 60, 24)
	if m.annotate {
		t.Fatal("the mode is open before the click")
	}
	before := [4]any{m.annotate, m.anSeq, m.anStart, m.anEnd}

	col, row := cellOf(t, m, "earlier")
	m.mouse(clickAt(col, row))
	if after := [4]any{m.annotate, m.anSeq, m.anStart, m.anEnd}; after != before {
		t.Errorf("a click on an earlier answer changed the mode to %v, want %v", after, before)
	}
	if m.notice != "" || m.noticeErr {
		t.Errorf("a click on an earlier answer said %q err=%v, want nothing", m.notice, m.noticeErr)
	}

	// The last answer's word still opens it, on that word.
	col, row = cellOf(t, m, "latest")
	doubleClick(m, col, row)
	if !m.annotate {
		t.Fatalf("a click on the last answer did not open the mode: %q", m.notice)
	}
	if m.anSeq != 3 {
		t.Errorf("the mode targets seq %d, want the last answer's 3", m.anSeq)
	}
	if got := selected(m); got != "latest" {
		t.Errorf("the mode opened on %q, want %q", got, "latest")
	}
}

// TestFixF6DecoderReportClickSelectsTheWord proves the report the decoder hands
// the view, which carries the cell 1-based as the terminal sent it, lands on the
// word the operator pointed at on both axes. The bytes are the ones a terminal
// sends for that cell, decoded and then clicked: the two sides cannot drift.
func TestFixF6DecoderReportClickSelectsTheWord(t *testing.T) {
	const answer = "The quick brown fox jumps over the lazy dog and keeps on running for a while.\n"
	m := annotateModel(t, 40, 30, answer)
	col, row := cellOf(t, m, "brown")

	// The terminal reports the cell 1-based, so the painted cell plus one.
	report := []byte("\x1b[<0;" + strconv.Itoa(col+1) + ";" + strconv.Itoa(row+1) + "M")
	k, n, ok := tui.Decode(report)
	if !ok || n != len(report) {
		t.Fatalf("Decode(%q) did not read the whole report: %d, %v", report, n, ok)
	}
	if k.Mouse == nil {
		t.Fatalf("Decode(%q) emitted no mouse event", report)
	}
	if k.Mouse.Col != col+1 || k.Mouse.Row != row+1 {
		t.Errorf("the decoder turned Cx=%d Cy=%d into Col=%d Row=%d, want the same 1-based pair",
			col+1, row+1, k.Mouse.Col, k.Mouse.Row)
	}
	m.mouse(*k.Mouse)
	if got := selected(m); got != "brown" {
		t.Errorf("the real report selected %q, want %q: painted cell %d,%d", got, "brown", col, row)
	}

	// The same word on the wrapped second row: the row axis cannot drift either.
	col, row = cellOf(t, m, "lazy")
	report = []byte("\x1b[<0;" + strconv.Itoa(col+1) + ";" + strconv.Itoa(row+1) + "M")
	k, _, ok = tui.Decode(report)
	if !ok || k.Mouse == nil {
		t.Fatalf("Decode(%q) emitted no mouse event", report)
	}
	m.mouse(*k.Mouse)
	if got := selected(m); got != "lazy" {
		t.Errorf("the second row's report selected %q, want %q: painted cell %d,%d", got, "lazy", col, row)
	}

	// The 0-based pair as a literal is not what the real report carries, and it
	// must not be what the code reads: a click one cell off on both axes lands
	// somewhere else.
	m2 := annotateModel(t, 40, 30, answer)
	col, row = cellOf(t, m2, "brown")
	m2.mouse(tui.Mouse{Col: col, Row: row, Button: 0})
	if got := selected(m2); got == "brown" {
		t.Errorf("the 0-based pair %d,%d selected %q, so the 1-based report is not what the code reads",
			col, row, got)
	}
}

// TestFixF7EmptySelectionRefusesTheComment proves a comment on an empty
// selection is refused the way an empty comment is: one notice, still editing,
// nothing in the list. A comment on a selection of one rune still lands.
func TestFixF7EmptySelectionRefusesTheComment(t *testing.T) {
	m := annotateModel(t, 60, 20, "The quick brown fox\n")
	for range 8 {
		m.key(tui.Key{Name: "h"})
	}
	if m.anStart != 0 || m.anEnd != 0 {
		t.Fatalf("the h motion left the selection %d..%d, want it empty at the head", m.anStart, m.anEnd)
	}
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "note on nothing")
	m.key(tui.Key{Name: "enter"})

	if !m.anEditing {
		t.Error("the refused comment left editing")
	}
	if len(m.anList) != 0 {
		t.Errorf("a comment on an empty selection landed in the list: %+v", m.anList)
	}
	if !m.noticeErr || m.notice == "" {
		t.Errorf("the refusal left the notice %q err=%v, want one error notice", m.notice, m.noticeErr)
	}

	// One rune of selection is enough to commit.
	m.key(tui.Key{Name: "esc"})
	m.key(tui.Key{Name: "l"})
	if m.anStart >= m.anEnd {
		t.Fatalf("the l motion left the selection empty: %d..%d", m.anStart, m.anEnd)
	}
	m.key(tui.Key{Name: "enter"})
	typeLine(m, "note on one rune")
	m.key(tui.Key{Name: "enter"})
	if len(m.anList) != 1 {
		t.Fatalf("a comment on one rune left the list with %d entries, want 1", len(m.anList))
	}
	if got := annotatePayload(m.anList, m.anText, m.anSeq); strings.Contains(got, `""`) {
		t.Errorf("the payload quotes nothing: %q", got)
	}
}
