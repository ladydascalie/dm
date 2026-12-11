package sinview

// The footer speaks only when it has something to say: a notice, the scroll
// position, or the picker's keys. The bill is the header's and the busy mark is
// painted into the rule above the prompt, so an idle frame is quiet. The keys
// live behind /keybindings, so the frame spends no cell teaching one.

import (
	"strings"
	"testing"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/sin"
	"dm/internal/tui"
)

func billedLog(t *testing.T, prompt, completion int, cost float64) *sin.Session {
	t.Helper()
	return fakeLog(t, "main",
		userRecord("go"),
		sin.Record{
			Kind:  "usage",
			Model: "test/model",
			Usage: &sin.Usage{PromptTokens: prompt, CompletionTokens: completion, Cost: cost},
			Chars: &sin.ReqChars{},
		},
	)
}

// TestRuleCarriesTheSpinnerAndTheLabel pins the busy mark's new home: while a
// turn runs the rule reads as glyphs, a spinner, the label, then glyphs again to
// the pane's edge. An idle rule is one unbroken run.
func TestRuleCarriesTheSpinnerAndTheLabel(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 80, 30)
	m.window = 1048576
	l := m.layoutOf()
	glyph := th.Glyphs.BorderHorizontal

	idle := strings.Split(m.view(), "\n")[l.rule]
	if want := strings.Repeat(glyph, l.width); !strings.Contains(idle, want) {
		t.Fatalf("the idle rule is %q, want one unbroken run of %d glyphs", idle, l.width)
	}

	m.busy, m.spin, m.label = true, 0, "thinking"
	busy := strings.Split(m.view(), "\n")[l.rule]
	frame := spinnerFrames[0]
	if !strings.Contains(busy, frame+" thinking") {
		t.Fatalf("the busy rule is %q, want the spinner and its label", busy)
	}
	// The shape: glyphs, the mark, then glyphs to the end of the content width.
	lead := strings.Index(busy, " "+frame)
	if lead < 1 {
		t.Fatalf("the busy rule is %q, want glyphs before the spinner", busy)
	}
	trail := len(busy) - strings.LastIndex(busy, "thinking") - len("thinking")
	if trail < 2 {
		t.Fatalf("the busy rule is %q, want glyphs after the label", busy)
	}
	// The row is the pane: two cells of margin, then the content width.
	if got := segment.SegCells(m.ruleRow(l)); got != m.cols {
		t.Fatalf("the busy rule is %d cells, want the pane's %d", got, m.cols)
	}
	if got := strings.TrimSpace(busy); cells.Cells(got) != l.width {
		t.Fatalf("the busy rule is %d cells, want the content width %d: %q", cells.Cells(got), l.width, busy)
	}
	if strings.Contains(busy, strings.Repeat(glyph, l.width)) {
		t.Fatalf("the busy rule is still unbroken: %q", busy)
	}

	// An empty label falls back to the same word the footer used.
	m.label = ""
	if got := strings.Split(m.view(), "\n")[l.rule]; !strings.Contains(got, frame+" thinking") {
		t.Fatalf("the busy rule with no label is %q, want the fallback", got)
	}
}

// TestRuleKeepsThePromptModeColour pins the two inks: the spinner and the label
// take the working colour, and the rule keeps the colour it had, dim for a
// message and the warn amber for a command.
func TestRuleKeepsThePromptModeColour(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("go")), 80, 30)
	l := m.layoutOf()
	m.busy, m.spin, m.label = true, 0, "thinking"
	working := th.States["working"].Colour

	segs := m.ruleRow(l)
	var sawMark, sawRule bool
	for _, seg := range segs {
		switch {
		case strings.Contains(seg.Text, spinnerFrames[0]):
			sawMark = true
			if seg.FG != working {
				t.Errorf("the spinner's ink is %v, want the working colour %v", seg.FG, working)
			}
		case strings.Contains(seg.Text, th.Glyphs.BorderHorizontal):
			sawRule = true
			if seg.FG != th.Palette.RailDim {
				t.Errorf("the message rule's ink is %v, want the dim grey", seg.FG)
			}
		}
	}
	if !sawMark || !sawRule {
		t.Fatalf("the busy rule paints mark %v and rule %v, want both", sawMark, sawRule)
	}

	// A command line turns the rule amber and leaves the mark working.
	typeLine(m, "!ls")
	for _, seg := range m.ruleRow(l) {
		if strings.Contains(seg.Text, th.Glyphs.BorderHorizontal) && seg.FG != warnInk() {
			t.Errorf("the command rule's ink is %v, want the warn amber", seg.FG)
		}
	}
}

// TestRuleFitsThePane pins the narrow cases: at 20 and 8 columns the busy rule
// paints exactly the pane, dropping the label rather than overflowing, and at a
// width too small for the spinner and one glyph a side it stays a plain rule.
func TestRuleFitsThePane(t *testing.T) {
	for _, cols := range []int{80, 40, 20, 8, 6, 4} {
		m := modelFor(t, fakeLog(t, "main", userRecord("go")), cols, 12)
		l := m.layoutOf()
		m.busy, m.spin, m.label = true, 0, "a label far wider than any pane holds"
		if got := segment.SegCells(m.ruleRow(l)); got != m.cols {
			t.Errorf("%d cols: the busy rule is %d cells, want the pane's %d", cols, got, m.cols)
		}
		row := strings.TrimSpace(plainRow(m.ruleRow(l)))
		if cells.Cells(row) != l.width {
			t.Errorf("%d cols: the busy rule paints %d cells of content, want %d: %q", cols, cells.Cells(row), l.width, row)
		}
		glyph := th.Glyphs.BorderHorizontal
		if m.cols < 20 {
			// No room for a label: the spinner keeps its own cells and the rule
			// keeps at least one glyph on each side.
			if strings.Contains(row, "label") {
				t.Errorf("%d cols: the busy rule kept the label: %q", cols, row)
			}
		}
		if m.cols >= 20 {
			if !strings.Contains(row, glyph+glyph) {
				t.Errorf("%d cols: the busy rule lost its glyphs: %q", cols, row)
			}
		}
	}
}

// TestHeaderCarriesTheIdentityAndTheBill pins the split: the header names where
// and what, and carries the bill. The footer is idle ground, because the bill is
// the header's fact and the busy mark is the rule's.
func TestHeaderCarriesTheIdentityAndTheBill(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
	m.window = 1048576
	m.workspace = "/home/b/Code/Personal/dm"
	l := m.layoutOf()
	view := strings.Split(m.view(), "\n")
	header := view[l.header]
	if !strings.Contains(header, "dm · model") {
		t.Errorf("header is %q, want the base name then the model", header)
	}
	if !strings.Contains(header, "12k ctx") {
		t.Errorf("header is %q, want the bill", header)
	}
	// The bill is the header's alone: the footer says nothing about it. An idle
	// frame teaches the two prefixes there instead.
	footer := view[l.footer]
	if strings.Contains(footer, "ctx") || strings.Contains(footer, "$") {
		t.Errorf("footer = %q, want no bill", footer)
	}
}

// TestFooterTeachesThePrefixesWhileIdle pins the quiet frame: an empty prompt
// with no notice, no scroll and no picker names the two prefixes the field
// understands. The row keeps its place, so the frame does not jump the first
// time the footer has a word.
func TestFooterTeachesThePrefixesWhileIdle(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
	m.window = 1048576
	l := m.layoutOf()
	if l.footer < 0 {
		t.Fatal("the layout dropped the footer")
	}
	row := strings.Split(m.view(), "\n")[l.footer]
	for _, want := range []string{"/", "commands", "!", "shell"} {
		if !strings.Contains(row, want) {
			t.Fatalf("the idle footer paints %q, missing %q", row, want)
		}
	}
	if got := cells.Cells(row); got != m.cols {
		t.Fatalf("the idle footer is %d cells, want the pane's %d", got, m.cols)
	}
	// The hint leads the content: past the margin, the first cell is the cap's
	// own padding, so the row's ink starts at the left edge and the ground
	// after it is the pane's.
	if got := strings.TrimRight(row[l.margin:], " "); !strings.HasPrefix(got, " / ") {
		t.Fatalf("the hint does not lead the content: %q", row)
	}
}

// TestFooterIsGroundWithATypedPrompt pins the other half: the hint is only for
// the empty state, so a line in the field leaves the footer ground.
func TestFooterIsGroundWithATypedPrompt(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
	m.window = 1048576
	typeLine(m, "hello")
	l := m.layoutOf()
	row := strings.Split(m.view(), "\n")[l.footer]
	if got := strings.TrimSpace(row); got != "" {
		t.Fatalf("a typed prompt paints the footer %q, want ground alone", got)
	}
	if got := cells.Cells(row); got != m.cols {
		t.Fatalf("the footer is %d cells, want the pane's %d", got, m.cols)
	}
}

// TestFooterHintYieldsToEveryOtherVoice pins the four conditions: a notice, a
// scroll label, a busy mark and an open picker each take the row back.
func TestFooterHintYieldsToEveryOtherVoice(t *testing.T) {
	footer := func(m *model) string {
		l := m.layoutOf()
		return strings.Split(m.view(), "\n")[l.footer]
	}
	// A notice.
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
	m.window = 1048576
	m.notice = "saved"
	if row := footer(m); strings.Contains(row, "commands") {
		t.Fatalf("a notice keeps the hint: %q", row)
	}
	// Busy.
	m = modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
	m.window = 1048576
	m.busy = true
	if row := footer(m); strings.Contains(row, "commands") {
		t.Fatalf("a busy frame keeps the hint: %q", row)
	}
	// The picker's own bar.
	m = modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
	m.window = 1048576
	m.resumeOpen = true
	row := footer(m)
	if strings.Contains(row, "commands") {
		t.Fatalf("the picker keeps the idle hint: %q", row)
	}
	if !strings.Contains(row, "enter") {
		t.Fatalf("the picker's own hints are gone: %q", row)
	}
}

// TestFooterHintWaitsUnderAPanel proves the hint is taught only where the field
// is the frame's only surface. A panel owns the body and the keys: `/` dismisses
// it and opens no picker, so the hint would teach a key the frame does not
// honour. This is the review's finding 2, first repro.
func TestFooterHintWaitsUnderAPanel(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
	m.window = 1048576
	m.panel = []string{"timeline row"}
	l := m.layoutOf()
	if row := strings.Split(m.view(), "\n")[l.footer]; strings.Contains(row, "commands") {
		t.Fatalf("a panel keeps the idle hint: %q", row)
	}
}

// TestFooterHintWaitsUnderAList pins the lists: an empty field with the model
// list open is not the operator's prompt, so the hint would teach prefixes the
// list is not reading. The list owns the keys there.
func TestFooterHintWaitsUnderAList(t *testing.T) {
	m, _ := modelPicker(t)
	openModelList(t, m)
	l := m.layoutOf()
	if m.promptIdle() {
		t.Fatalf("the model list leaves the prompt idle")
	}
	if row := strings.Split(m.view(), "\n")[l.footer]; strings.Contains(row, "commands") {
		t.Fatalf("a list keeps the idle hint: %q", row)
	}

	// The session list too: it owns its own hint row, so the idle hint must not
	// share it.
	s, _ := modelPicker(t)
	s.resumeOpen = true
	if s.promptIdle() {
		t.Fatalf("the session list leaves the prompt idle")
	}
}

// TestFooterHintWaitsWhileScrolled pins the scroll branch the review found
// unpinned: an offset suppresses the hint as it suppresses ground.
func TestFooterHintWaitsWhileScrolled(t *testing.T) {
	m := wheelModel(t)
	m.mouse(tui.Mouse{Wheel: 1})
	l := m.layoutOf()
	row := strings.Split(m.view(), "\n")[l.footer]
	if strings.Contains(row, "commands") {
		t.Fatalf("a scrolled footer keeps the idle hint: %q", row)
	}
	if !strings.Contains(row, "↑") {
		t.Fatalf("the scrolled footer names no position: %q", row)
	}
}

// TestFooterPaintsTheNotice proves the notice still owns the footer, and that it
// beats the bill: the bill is the header's, so a message about the last action
// is never crowded off the row by a number.
func TestFooterPaintsTheNotice(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  bool
	}{
		{"a plain notice", false},
		{"an error notice", true},
	} {
		m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
		m.window = 1048576
		m.notice, m.noticeErr = "turn aborted", tc.err
		l := m.layoutOf()
		footer := strings.Split(m.view(), "\n")[l.footer]
		if !strings.Contains(footer, "turn aborted") {
			t.Fatalf("%s: footer = %q, want the notice", tc.name, footer)
		}
		if strings.Contains(footer, "ctx") {
			t.Fatalf("%s: footer = %q, want no bill", tc.name, footer)
		}
		want := th.Palette.RailDim
		if tc.err {
			want = th.States["error"].Colour
		}
		painted := false
		for _, seg := range m.statusSegs(l) {
			if seg.Text != "turn aborted" {
				continue
			}
			painted = true
			if seg.FG != want {
				t.Fatalf("%s: the notice's ink is %v, want %v", tc.name, seg.FG, want)
			}
		}
		if !painted {
			t.Fatalf("%s: the footer paints no notice segment", tc.name)
		}
	}
}

// TestFooterPaintsThePickerHints pins the one bar the frame still wears: the
// picker's keys, which are the only keys live behind it. A picker is a word, so
// the footer paints them.
func TestFooterPaintsThePickerHints(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("go")), 100, 30)
	m.resumeOpen = true
	l := m.layoutOf()
	footer := strings.Split(m.view(), "\n")[l.footer]
	for _, want := range []string{"enter", "ctrl+d", "esc"} {
		if !strings.Contains(footer, want) {
			t.Errorf("footer = %q, missing the picker's %q key", footer, want)
		}
	}
}

// TestFooterCarriesNoBill pins what left the row for good: the bill is the
// header's, and a footer that repeated it would print one fact twice on one
// screen. The spinner is not in this test because it does come back, in the one
// case the rule cannot paint it; TestBusyMarkFallsBackToTheFooter covers that.
func TestFooterCarriesNoBill(t *testing.T) {
	for _, rows := range []int{30, 3} {
		m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, rows)
		m.window = 1048576
		m.busy, m.spin, m.label = true, 0, "thinking"
		l := m.layoutOf()
		footer := strings.Split(m.view(), "\n")[l.footer]
		if strings.Contains(footer, "ctx") {
			t.Fatalf("%d rows: the footer carries the bill: %q", rows, footer)
		}
		for _, seg := range m.statusSegs(l) {
			if strings.Contains(seg.Text, "ctx") {
				t.Fatalf("%d rows: statusSegs carries the bill: %q", rows, seg.Text)
			}
		}
	}
}

// TestBusyMarkFallsBackToTheFooter pins the busy mark's one fallback: the rule
// is its home, but a frame too short for a rule row, or a row too narrow for a
// caption, would otherwise paint no mark at all and a long turn would read as a
// hung program. The footer takes the mark in exactly those two cases, in the
// working colour, and gives it back the moment the rule can carry it.
func TestBusyMarkFallsBackToTheFooter(t *testing.T) {
	frame := spinnerFrames[0]
	tests := []struct {
		name       string
		cols, rows int
		prompt     string
		wantRule   bool
		// word is how much of the label the row must hold. A row too narrow for
		// the whole word keeps its start, which is the mark's identity.
		word string
	}{
		// A three-row frame has no rule: header, body, footer.
		{"no rule row", 40, 3, "", false, "running"},
		// A prompt tall enough to take the rule's row on a short frame.
		{"a tall prompt on a short frame", 40, 8, "1\n2\n3\n4\n5\n6", false, "running"},
		// Too narrow for a caption, with a rule present: the mark moves down
		// rather than the row growing past the pane.
		{"no room for a caption", 6, 12, "", false, "r"},
		// A rule with room keeps the mark, and the footer stays quiet.
		{"a rule that fits", 80, 24, "", true, "running"},
	}
	for _, tc := range tests {
		m := modelFor(t, billedLog(t, 12000, 10, 0.42), tc.cols, tc.rows)
		m.window = 1048576
		m.busy, m.spin, m.label = true, 0, "running"
		if tc.prompt != "" {
			m.prompt = []rune(tc.prompt)
		}
		l := m.layoutOf()
		rows := strings.Split(m.view(), "\n")
		rule := ""
		if l.rule >= 0 {
			rule = rows[l.rule]
		}
		footer := ""
		if l.footer >= 0 {
			footer = rows[l.footer]
		}
		if tc.wantRule {
			if l.rule < 0 {
				t.Fatalf("%s: the frame dropped the rule", tc.name)
			}
			if !strings.Contains(rule, frame) || !strings.Contains(rule, tc.word) {
				t.Fatalf("%s: the rule = %q, want the busy mark", tc.name, rule)
			}
			if strings.TrimSpace(footer) != "" {
				t.Fatalf("%s: the footer also speaks: %q", tc.name, footer)
			}
			continue
		}
		if strings.Contains(rule, frame) {
			t.Fatalf("%s: the rule still carries the mark: %q", tc.name, rule)
		}
		// The label clips to what the row holds, the way the old footer's mark
		// did: the spinner and the start of the word are the mark's identity.
		if !strings.Contains(footer, frame) || !strings.Contains(footer, tc.word) {
			t.Fatalf("%s: footer = %q, want the busy mark", tc.name, footer)
		}
		// The mark keeps the working ink wherever it lands.
		painted := false
		for _, seg := range m.statusSegs(l) {
			if !strings.Contains(seg.Text, frame) {
				continue
			}
			painted = true
			if seg.FG != th.States["working"].Colour {
				t.Fatalf("%s: the mark's ink is %v, want the working colour", tc.name, seg.FG)
			}
		}
		if !painted {
			t.Fatalf("%s: statusSegs paints no mark", tc.name)
		}
		// The row still fits the pane with the mark on it.
		if got := cells.Cells(footer); got != m.cols {
			t.Fatalf("%s: the footer is %d cells, want the pane's %d", tc.name, got, m.cols)
		}
	}

	// The empty label still reads as the fallback word, in the footer as in the
	// rule.
	m := modelFor(t, fakeLog(t, "main", userRecord("go")), 40, 3)
	m.busy, m.spin, m.label = true, 0, ""
	l := m.layoutOf()
	if footer := strings.Split(m.view(), "\n")[l.footer]; !strings.Contains(footer, frame+" thinking") {
		t.Fatalf("the fallback footer = %q, want the default label", footer)
	}
}

// TestBusyMarkOutlivesEveryNotice pins the invariant the second review found
// broken: on every frame where a turn runs and no rule paints a caption, exactly
// one spinner run is painted, at every width from 8 columns up, for every notice
// the code can set. The footer gives the right-hand runs only the cells the
// hints leave and clips them from the head, so a mark appended after a notice is
// the run that used to disappear, and a turn with no mark reads as hung.
//
// The notices are the real strings from view.go, not a placeholder: the widest
// one is set mid-turn, which is exactly when the mark matters.
func TestBusyMarkOutlivesEveryNotice(t *testing.T) {
	frame := spinnerFrames[0]
	notices := []string{
		"thinking hidden",
		"thinking shown",
		"tool output collapsed",
		"tool output expanded",
		"images cleared",
		"busy: finish or esc first",
		"! wants a command after it",
		"no session open",
		"this session cannot run commands",
		"busy: this session cannot steer, so the line is still yours",
		"busy: this session cannot queue a follow-up, so the line is still yours",
		"queued: steer",
		"queued: follow-up",
		"no queued messages to restore",
		"restored 3 queued message",
		"turn aborted",
		"error: the host refused the call",
		"command aborted",
		"! exit status 1",
		"editor: no such file",
		"image attached: screenshot.png",
		"image: unsupported format",
		"unknown command: /notacommand",
		"this session has no router: it runs without a key",
		"route: reading the host list",
		`route floor wants 500k, 1m, 250000 or off, got "x"`,
		"route floor 1M, cache cleared",
		"this session cannot fold",
		"this session cannot show its prompt",
		"bad session name",
		"no session opener",
	}
	for _, notice := range notices {
		for _, cols := range []int{8, 9, 12, 20, 24, 36, 48, 63, 64, 80, 120} {
			// rows=3 drops the rule, which is where the footer has to take the
			// mark. rows=24 keeps the rule, where the rule carries it instead.
			m := modelFor(t, fakeLog(t, "main", userRecord("go")), cols, 3)
			m.busy, m.spin, m.label = true, 0, "running"
			m.notice, m.noticeErr = notice, true
			l := m.layoutOf()
			if l.rule >= 0 {
				t.Fatalf("%s at %d cols: the fixture kept the rule", notice, cols)
			}
			footer := strings.Split(m.view(), "\n")[l.footer]
			if got := strings.Count(footer, frame); got != 1 {
				t.Fatalf("%q at %d cols: the footer paints %d marks, want exactly one: %q", notice, cols, got, footer)
			}
			if got := cells.Cells(footer); got != m.cols {
				t.Fatalf("%q at %d cols: the footer is %d cells, want %d: %q", notice, cols, got, m.cols, footer)
			}
		}
	}
}

// TestNoticeStillReadsBesideTheMark pins the other half: the mark wins its cells
// but the notice is not thrown away. A row with room for both paints both, and
// the notice keeps its own ink so a warning still reads as one.
func TestNoticeStillReadsBesideTheMark(t *testing.T) {
	frame := spinnerFrames[0]
	m := modelFor(t, fakeLog(t, "main", userRecord("go")), 80, 3)
	m.busy, m.spin, m.label = true, 0, "running"
	m.notice, m.noticeErr = "turn aborted", false
	l := m.layoutOf()
	footer := strings.Split(m.view(), "\n")[l.footer]
	for _, want := range []string{"turn aborted", frame + " running"} {
		if !strings.Contains(footer, want) {
			t.Fatalf("the footer = %q, missing %q", footer, want)
		}
	}
	if strings.Index(footer, "turn aborted") > strings.Index(footer, frame) {
		t.Fatalf("the footer = %q, want the notice before the mark", footer)
	}
	// The scroll label keeps its place after the mark.
	m.mouse(tui.Mouse{Wheel: 1})
	got := strings.Split(m.view(), "\n")[m.layoutOf().footer]
	for _, want := range []string{"↑ ", frame + " running"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the scrolled footer = %q, missing %q", got, want)
		}
	}
}

// TestBusyMarkIsNeverPaintedTwice pins the boundary: whichever row carries the
// mark, it carries it alone. Two marks on one frame would be one turn counted
// twice.
func TestBusyMarkIsNeverPaintedTwice(t *testing.T) {
	frame := spinnerFrames[0]
	for _, cols := range []int{4, 6, 8, 12, 20, 40, 80} {
		for _, rows := range []int{3, 6, 10, 24} {
			m := modelFor(t, fakeLog(t, "main", userRecord("go")), cols, rows)
			m.busy, m.spin, m.label = true, 0, "running"
			view := m.view()
			if got := strings.Count(view, frame); got > 1 {
				t.Fatalf("%dx%d: the frame paints the mark %d times:\n%s", cols, rows, got, view)
			}
		}
	}
}

// TestKeybindingsListsTheFrameKeys pins the panel /keybindings opens: every key
// the table names is on screen, reached by typing the command like any other.
func TestKeybindingsListsTheFrameKeys(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("go")), 100, 30)
	typeLine(m, "/keybindings")
	if cmds := m.key(tui.Key{Name: "enter"}); len(cmds) != 0 {
		t.Fatalf("enter returned %d commands, want the panel and no work", len(cmds))
	}
	if len(m.panel) == 0 {
		t.Fatal("enter opened no panel")
	}
	text := strings.Join(m.panel, "\n")
	for _, want := range []string{"keybindings", "the frame", "the session picker", "ctrl+g"} {
		if !strings.Contains(text, want) {
			t.Errorf("the panel is %q, missing %q", text, want)
		}
	}
	for _, section := range keySections {
		for _, k := range section.keys {
			if !strings.Contains(text, k.keys) {
				t.Errorf("the panel does not name %q", k.keys)
			}
			if !strings.Contains(text, k.label) {
				t.Errorf("the panel does not say what %q does", k.keys)
			}
		}
	}
	// A glance, not a place: any other key puts the session back.
	m.key(tui.Key{Name: "x"})
	if m.panel != nil {
		t.Fatal("a key left the panel open")
	}
}
