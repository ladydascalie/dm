package sinview

// The picker's tests: the table, the derived open state, the keys a list owns,
// and the row the frame paints. They drive the model's keys and read its rows;
// the two paint claims are read back as a grid.

import (
	"strings"
	"testing"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/tui"
)

// pickRows types the slash and settles the selection the way the next key
// would: up clamps at the first row, so the pick stays where the filter put it.
func pickRows(t *testing.T, m *model) []int {
	t.Helper()
	typeLine(m, "/")
	m.key(tui.Key{Name: "up"})
	if !m.pickerOpen() {
		t.Fatal("the slash did not open the picker")
	}
	return m.pickerMatches()
}

// TestPickerListsEveryCommandInTableOrder pins the empty query: every command,
// in the table's order, with the first row selected.
func TestPickerListsEveryCommandInTableOrder(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 80, 24
	rows := pickRows(t, m)
	if len(rows) != len(commandTable) {
		t.Fatalf("the empty query kept %d rows, want the table's %d", len(rows), len(commandTable))
	}
	for i, at := range rows {
		if at != i {
			t.Errorf("row %d points at table %d, want the table order", i, at)
		}
	}
	if m.pick != 0 {
		t.Errorf("the selection is %d, want the first row", m.pick)
	}
	view := m.view()
	at := -1
	for _, c := range commandTable {
		next := strings.Index(view, c.Name)
		if next < 0 {
			t.Fatalf("the picker does not list %s:\n%s", c.Name, view)
		}
		if next < at {
			t.Errorf("%s is painted above the command before it", c.Name)
		}
		at = next
	}
}

// TestPickerQueryNarrowsAndRanks pins the query: /ne leaves the one command it
// names, on the first row, and a changed query puts the selection back there.
func TestPickerQueryNarrowsAndRanks(t *testing.T) {
	m := newModel("main")
	rows := pickRows(t, m)
	m.key(tui.Key{Name: "down"})
	m.key(tui.Key{Name: "down"})
	if m.pick != len(rows)-1 {
		t.Fatalf("down walked to %d, want the last row %d", m.pick, len(rows)-1)
	}
	typeLine(m, "ne")
	// The next key settles the selection for the narrowed query.
	m.key(tui.Key{Name: "up"})
	rows = m.pickerMatches()
	if len(rows) == 0 {
		t.Fatal("/ne kept no rows")
	}
	if got := commandTable[rows[0]].Name; got != "/new" {
		t.Fatalf("/ne ranked %s first, want /new", got)
	}
	if m.pick != 0 {
		t.Errorf("the changed query left the selection at %d, want 0", m.pick)
	}
}

// TestPickerTableIsTheDispatchVocabulary pins the shared table: every name it
// lists dispatches, every alias dispatches a listed name without being listed,
// and a name no spelling accepts is in neither place.
func TestPickerTableIsTheDispatchVocabulary(t *testing.T) {
	m := newModel("main")
	m.state = t.TempDir()
	for _, c := range commandTable {
		m.notice = ""
		m.command(c.Name)
		if strings.HasPrefix(m.notice, "unknown command") {
			t.Errorf("%s is in the table but does not dispatch: %q", c.Name, m.notice)
		}
	}
	for alias, canon := range commandAliases {
		entry, ok := lookupCommand(alias)
		if !ok || entry.Name != canon {
			t.Errorf("alias %s dispatches %+v, want %s", alias, entry, canon)
		}
		for _, c := range commandTable {
			if c.Name == alias {
				t.Errorf("alias %s is listed in the table", alias)
			}
		}
		m.notice = ""
		m.command(alias)
		if strings.HasPrefix(m.notice, "unknown command") {
			t.Errorf("alias %s does not dispatch: %q", alias, m.notice)
		}
	}
	m.notice = ""
	m.command("/bogus")
	if !strings.HasPrefix(m.notice, "unknown command: /bogus") {
		t.Errorf("/bogus reads %q, want an unknown command", m.notice)
	}
	if _, ok := lookupCommand("/bogus"); ok {
		t.Error("/bogus is not a command yet lookupCommand found it")
	}
}

// TestPickerSelectionClamps pins the two ends: up at the first row and down at
// the last both stay put.
func TestPickerSelectionClamps(t *testing.T) {
	m := newModel("main")
	rows := pickRows(t, m)
	m.key(tui.Key{Name: "up"})
	if m.pick != 0 {
		t.Fatalf("up past the first row landed on %d", m.pick)
	}
	for i := 1; i < len(rows); i++ {
		m.key(tui.Key{Name: "down"})
		if m.pick != i {
			t.Fatalf("down landed on %d, want %d", m.pick, i)
		}
	}
	m.key(tui.Key{Name: "down"})
	if m.pick != len(rows)-1 {
		t.Errorf("down past the last row landed on %d, want %d", m.pick, len(rows)-1)
	}
}

// TestPickerEnterRunsTheHighlightedCommand pins the enter path: the highlighted
// row runs through the same dispatch a typed line takes, and the line is
// cleared. The picked row is reached by moving, so the highlight is what runs
// and not the line that opened the picker.
func TestPickerEnterRunsTheHighlightedCommand(t *testing.T) {
	log := fakeLog(t, "main", userRecord("earlier"))
	m := modelFor(t, log, 80, 24)
	typeLine(m, "/")
	for m.pick < len(commandTable)-1 {
		m.key(tui.Key{Name: "down"})
	}
	if got := commandTable[m.pickerMatches()[m.pick]].Name; got != "/timeline" {
		t.Fatalf("the selection sits on %s, want /timeline", got)
	}
	m.key(tui.Key{Name: "enter"})
	if len(m.panel) == 0 || !strings.Contains(m.panel[0], "timetable") {
		t.Fatalf("enter opened %v, want the timetable", m.panel)
	}
	if len(m.prompt) != 0 || m.caret != 0 {
		t.Errorf("enter left the line %q caret %d", string(m.prompt), m.caret)
	}

	// The typed spelling reaches the same command through the same path.
	m = modelFor(t, fakeLog(t, "main", userRecord("earlier")), 80, 24)
	typeLine(m, "/timeline")
	if !m.pickerOpen() {
		t.Fatal("/timeline closed the picker")
	}
	m.key(tui.Key{Name: "enter"})
	if len(m.panel) == 0 || !strings.Contains(m.panel[0], "timetable") {
		t.Fatalf("enter opened %v, want the timetable", m.panel)
	}
	if len(m.prompt) != 0 {
		t.Errorf("enter left the line %q", string(m.prompt))
	}
}

// TestPickerClosesWhenTheCommandEnds pins the derivation: a space starts the
// argument, and the backspace that takes the slash ends the picker.
func TestPickerClosesWhenTheCommandEnds(t *testing.T) {
	m := newModel("main")
	typeLine(m, "/ne")
	m.key(tui.Key{Name: " "})
	if m.pickerOpen() {
		t.Fatalf("a space left the picker open on %q", string(m.prompt))
	}
	if got := string(m.prompt); got != "/ne " {
		t.Errorf("the space left the line %q, want the rune", got)
	}

	m = newModel("main")
	typeLine(m, "/")
	m.key(tui.Key{Name: "backspace"})
	if m.pickerOpen() || len(m.prompt) != 0 {
		t.Fatalf("backspace past the slash left %q open", string(m.prompt))
	}
}

// TestHistorySurvivesTheClosedPicker pins recall against the picker: esc clears
// the command line, and up on the empty line recalls a sent one.
func TestHistorySurvivesTheClosedPicker(t *testing.T) {
	m := newModel("main")
	m.hist = []string{"one", "two"}
	typeLine(m, "/ne")
	m.key(tui.Key{Name: "esc"})
	if m.pickerOpen() || len(m.prompt) != 0 {
		t.Fatalf("esc left %q with the picker open=%v", string(m.prompt), m.pickerOpen())
	}
	m.key(tui.Key{Name: "up"})
	if got := string(m.prompt); got != "two" {
		t.Fatalf("up recalled %q, want two", got)
	}
	if m.pickerOpen() {
		t.Errorf("a recalled line without a slash opened the picker")
	}
	m.key(tui.Key{Name: "down"})
	if got := string(m.prompt); got != "" {
		t.Errorf("down restored %q, want the empty draft", got)
	}
}

// TestPickerRowsFitThePane pins the width rule at two common sizes: every row
// of the frame is exactly the pane, the picker's included.
func TestPickerRowsFitThePane(t *testing.T) {
	for _, cols := range []int{40, 80} {
		m := newModel("main")
		m.cols, m.rows = cols, 24
		typeLine(m, "/")
		for y, r := range m.frame() {
			if got := segment.SegCells(r.segs); got != cols {
				t.Errorf("%d cols: frame row %d is %d cells", cols, y, got)
			}
		}
		for i, line := range strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n") {
			if got := cells.Cells(line); got != cols {
				t.Errorf("%d cols: view row %d is %d cells: %q", cols, i, got, line)
			}
		}
	}
}

// TestPickerPaintUsesTheFocusGround pins the paint on the grid: the selected
// row is the focus ground with the accent name and a dim hint, and the row
// above the list is the conversation, still visible.
func TestPickerPaintUsesTheFocusGround(t *testing.T) {
	log := fakeLog(t, "main", userRecord("draw the view"), assistantRecord("an answer"))
	m := modelFor(t, log, 60, 20)
	typeLine(m, "/")
	l := m.layoutOf()
	n := min(len(m.pickerMatches()), l.bodyRows)
	if n == 0 {
		t.Fatal("the picker painted no rows")
	}
	top := l.bodyTop + l.bodyRows - n
	grid := testutilGrid(t, m)

	selected := grid.Cell(l.margin, top)
	if !sameRGB(selected.Style.Bg, th.Palette.RailFocusBG) {
		t.Errorf("the selected row's ground is %+v, want the focus ground", selected.Style.Bg)
	}
	if !sameRGB(selected.Style.Fg, th.Palette.BarAccent) {
		t.Errorf("the selected name is %+v, want the accent", selected.Style.Fg)
	}
	if selected.Content != "/" {
		t.Errorf("the selected row starts with %q, want /", selected.Content)
	}
	hint := grid.Cell(l.margin+len("/new")+2, top)
	if !sameRGB(hint.Style.Fg, th.Palette.RailDim) {
		t.Errorf("the selected hint is %+v, want the dim colour", hint.Style.Fg)
	}
	if next := grid.Cell(l.margin, top+1); !sameRGB(next.Style.Bg, th.Palette.RailBG) {
		t.Errorf("an unselected row's ground is %+v, want the rail ground", next.Style.Bg)
	}
	// The conversation keeps the row above the list: the answer is still read.
	if got := grid.Cell(l.margin, top-1).Content; got != "a" {
		t.Errorf("the row above the picker holds %q, want the conversation", got)
	}
}

// TestFooterNamesThePickerOnAnEmptyLine pins the hint: an empty prompt names
// the slash, and a line being typed drops it, because the slash is a rune there.
func TestFooterNamesThePickerOnAnEmptyLine(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 80, 20
	l := m.layoutOf()
	footer := func() string {
		return strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")[l.footer]
	}
	if row := footer(); !strings.Contains(row, "/") || !strings.Contains(row, "commands") {
		t.Errorf("the empty prompt's footer does not name the picker: %q", row)
	}
	typeLine(m, "x")
	if row := footer(); strings.Contains(row, "commands") {
		t.Errorf("a typed line still names the picker: %q", row)
	}
}
