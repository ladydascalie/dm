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
	footer := view[l.footer]
	if got := strings.TrimSpace(footer); got != "" {
		t.Errorf("footer = %q, want plain ground while nothing is said", got)
	}
}

// TestFooterIsGroundWhileIdle pins the quiet frame: with no notice, no scroll
// and no picker, the footer paints nothing but ground. The row keeps its place,
// so the frame does not jump the first time the footer has a word.
func TestFooterIsGroundWhileIdle(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
	m.window = 1048576
	l := m.layoutOf()
	if l.footer < 0 {
		t.Fatal("the layout dropped the footer")
	}
	row := strings.Split(m.view(), "\n")[l.footer]
	if got := strings.TrimSpace(row); got != "" {
		t.Fatalf("the idle footer paints %q, want ground alone", got)
	}
	if got := cells.Cells(row); got != m.cols {
		t.Fatalf("the idle footer is %d cells, want the pane's %d", got, m.cols)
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
		for _, seg := range m.statusSegs() {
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

// TestFooterCarriesNoBillAndNoSpinner pins what left the row: the bill is the
// header's, and the spinner is painted into the rule. A footer that repeated
// either would print one fact twice on one screen.
func TestFooterCarriesNoBillAndNoSpinner(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 30)
	m.window = 1048576
	l := m.layoutOf()
	// The busy turn is the case that used to paint the spinner here.
	m.busy, m.spin, m.label = true, 0, "thinking"
	footer := strings.Split(m.view(), "\n")[l.footer]
	if got := strings.TrimSpace(footer); got != "" {
		t.Fatalf("the busy footer paints %q, want ground", got)
	}
	for _, seg := range m.statusSegs() {
		if strings.Contains(seg.Text, "thinking") || strings.Contains(seg.Text, spinnerFrames[0]) {
			t.Fatalf("the footer still carries the spinner: %q", seg.Text)
		}
		if strings.Contains(seg.Text, "ctx") {
			t.Fatalf("the footer still carries the bill: %q", seg.Text)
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
