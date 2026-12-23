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
	"dm/internal/vt"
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

// withCommands swaps the command table for one test and restores it, so a test
// can state a list longer than the real one without touching the product.
func withCommands(t *testing.T, entries ...commandEntry) {
	t.Helper()
	old := commandTable
	commandTable = entries
	t.Cleanup(func() { commandTable = old })
}

// bodyLines is the body's rows as plain text, margins included.
func bodyLines(m *model) []string {
	l := m.layoutOf()
	lines := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")
	out := make([]string, 0, l.bodyRows)
	for i := 0; i < l.bodyRows; i++ {
		out = append(out, lines[l.bodyTop+i])
	}
	return out
}

// contentOf is one body line with the layout's margins trimmed off. It counts
// cells and not bytes, because a body row can hold a multi-byte glyph: the
// session list marks the open log, and ▸ is three bytes in one cell.
func contentOf(m *model, line string) string {
	l := m.layoutOf()
	rest := line
	for skip := l.margin; skip > 0; skip-- {
		g, w := cells.FirstCluster(rest)
		rest = rest[len(g):]
		skip -= w - 1
	}
	return cells.Clip(rest, l.width)
}

// transcriptTail is the last row the transcript paints, without its padding.
func transcriptTail(t *testing.T, m *model) string {
	t.Helper()
	rows := m.transcript(m.layoutOf().width)
	if len(rows) == 0 {
		t.Fatal("the transcript painted no rows")
	}
	return strings.TrimRight(plainRow(rows[len(rows)-1]), " ")
}

// pickerRowLine is the picker row one command paints. It matches the whole
// name and not a prefix of it, because /key sits inside /keybindings: the row
// pads the name, so a longer name continues with a letter where a padded one
// continues with a space.
func pickerRowLine(t *testing.T, m *model, name string) string {
	t.Helper()
	head := strings.Repeat(" ", pickerInset) + name
	for _, line := range bodyLines(m) {
		content := contentOf(m, line)
		if !strings.HasPrefix(content, head) {
			continue
		}
		if rest := content[len(head):]; rest == "" || strings.HasPrefix(rest, " ") {
			return content
		}
	}
	t.Fatalf("the picker does not list %s:\n%s", name, m.view())
	return ""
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
	body := strings.Join(bodyLines(m), "\n")
	at := -1
	for _, c := range commandTable {
		next := strings.Index(body, pickerRowLine(t, m, c.Name))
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
	for range len(rows) - 1 {
		m.key(tui.Key{Name: "down"})
	}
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
		if commandTable[m.pickerMatches()[m.pick]].Name == "/timeline" {
			break
		}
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

// TestTabCompletesTheHighlightedCommand pins the completion: the slash and tab
// fill the table's first command, which takes an argument, with the one space
// that closes the picker by its own open rule.
func TestTabCompletesTheHighlightedCommand(t *testing.T) {
	if !commandTable[0].Arg {
		t.Fatalf("the table's first command takes no argument, so this case pins nothing")
	}
	m := newModel("main")
	typeLine(m, "/")
	m.key(tui.Key{Name: "tab"})
	if got, want := string(m.prompt), commandTable[0].Name+" "; got != want {
		t.Fatalf("tab filled %q, want %q", got, want)
	}
	if m.caret != len([]rune(m.prompt)) {
		t.Fatalf("the caret is at %d, want the end %d", m.caret, len(m.prompt))
	}
	if m.pickerOpen() {
		t.Fatalf("the completed argument line left the picker open: %q", string(m.prompt))
	}
}

// TestTabCompletesACommandWithoutAnArgument pins the other half: a command with
// no argument is filled with no space, and the list stays open on that match.
func TestTabCompletesACommandWithoutAnArgument(t *testing.T) {
	m := newModel("main")
	typeLine(m, "/ti")
	m.key(tui.Key{Name: "tab"})
	if got, want := string(m.prompt), "/timeline"; got != want {
		t.Fatalf("tab filled %q, want %q", got, want)
	}
	if m.caret != len([]rune("/timeline")) {
		t.Fatalf("the caret is at %d, want the end", m.caret)
	}
	if !m.pickerOpen() {
		t.Fatalf("the completed name closed the picker")
	}
	if rows := m.pickerMatches(); len(rows) != 1 || commandTable[rows[0]].Name != "/timeline" {
		t.Fatalf("the completed name keeps %d rows, want /timeline alone", len(rows))
	}
}

// TestTabCompletesTheThirdRow pins the selection: after the slash and two
// downs, tab fills the third command and the caret follows it.
func TestTabCompletesTheThirdRow(t *testing.T) {
	m := newModel("main")
	typeLine(m, "/")
	m.key(tui.Key{Name: "down"})
	m.key(tui.Key{Name: "down"})
	if m.pick != 2 {
		t.Fatalf("the selection is %d, want the third row", m.pick)
	}
	m.key(tui.Key{Name: "tab"})
	want := commandTable[2].Name
	if got := string(m.prompt); got != want {
		t.Fatalf("tab filled %q, want the third command %q", got, want)
	}
	if m.caret != len([]rune(want)) {
		t.Fatalf("the caret is at %d, want the end of %q", m.caret, want)
	}
}

// TestTabSettlesTheSelectionFirst pins the query that just changed: tab uses
// the row the filter names now, not the row the previous query left selected.
func TestTabSettlesTheSelectionFirst(t *testing.T) {
	m := newModel("main")
	typeLine(m, "/")
	m.key(tui.Key{Name: "down"})
	m.key(tui.Key{Name: "down"})
	typeLine(m, "ne")
	m.key(tui.Key{Name: "tab"})
	if got, want := string(m.prompt), "/new "; got != want {
		t.Fatalf("tab filled %q, want the match the query names, %q", got, want)
	}
}

// TestTabDoesNothingWithThePickerClosed pins tab outside the list: it inserts
// neither a tab byte nor a space, and the caret stays where it was.
func TestTabDoesNothingWithThePickerClosed(t *testing.T) {
	m := newModel("main")
	m.key(tui.Key{Name: "tab"})
	if len(m.prompt) != 0 || m.caret != 0 {
		t.Fatalf("tab on the empty line left %q caret %d", string(m.prompt), m.caret)
	}
	typeLine(m, "hello world")
	for i := 0; i < 6; i++ {
		m.key(tui.Key{Name: "left"})
	}
	m.key(tui.Key{Name: "tab"})
	if got := string(m.prompt); got != "hello world" {
		t.Fatalf("tab changed the line to %q", got)
	}
	if strings.ContainsRune(string(m.prompt), '\t') {
		t.Fatalf("tab put a tab byte on the line")
	}
	if m.caret != 5 {
		t.Fatalf("tab moved the caret to %d, want 5", m.caret)
	}
}

// TestTabDoesNothingWithNoMatch pins the empty query: a query the table does
// not keep is not completed, and the line and caret are untouched.
func TestTabDoesNothingWithNoMatch(t *testing.T) {
	m := newModel("main")
	typeLine(m, "/zzz")
	if got := len(m.pickerMatches()); got != 0 {
		t.Fatalf("/zzz kept %d rows, want none", got)
	}
	caret := m.caret
	m.key(tui.Key{Name: "tab"})
	if got := string(m.prompt); got != "/zzz" {
		t.Fatalf("tab changed the line to %q", got)
	}
	if m.caret != caret {
		t.Fatalf("tab moved the caret to %d, want %d", m.caret, caret)
	}
	if !m.pickerOpen() {
		t.Fatalf("tab closed the picker with no match")
	}
}

// TestEnterAfterATabRunsTheCommand pins the path after a completion: the
// completed line dispatches through the switch a typed line takes.
func TestEnterAfterATabRunsTheCommand(t *testing.T) {
	log := fakeLog(t, "main", userRecord("earlier"))
	m := modelFor(t, log, 80, 24)
	typeLine(m, "/ti")
	m.key(tui.Key{Name: "tab"})
	if got := string(m.prompt); got != "/timeline" {
		t.Fatalf("tab filled %q, want /timeline", got)
	}
	m.key(tui.Key{Name: "enter"})
	if len(m.panel) == 0 || !strings.Contains(m.panel[0], "timetable") {
		t.Fatalf("enter after the tab opened %v, want the timetable", m.panel)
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

// TestPickerClosesOnWhitespace pins the open rule against every whitespace
// that can stand in the line: a space, a tab and a newline each start the
// argument, so the line is not a command name any more.
func TestPickerClosesOnWhitespace(t *testing.T) {
	m := newModel("main")
	typeLine(m, "/new")
	if !m.pickerOpen() {
		t.Fatal("/new did not open the picker")
	}
	m.key(tui.Key{Name: "shift+enter"})
	if m.pickerOpen() {
		t.Fatalf("a newline left the picker open on %q", string(m.prompt))
	}
	if got, want := string(m.prompt), "/new\n"; got != want {
		t.Fatalf("the newline left %q, want %q", got, want)
	}

	for _, line := range []string{"/new\tx", "/new\nx"} {
		m := newModel("main")
		m.setInput(line, len([]rune(line)))
		if m.pickerOpen() {
			t.Fatalf("%q left the picker open", line)
		}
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
// row is the focus ground with the accent name and a dim hint at the table's
// column, the air above it is ground, and the conversation keeps the row above
// the air.
func TestPickerPaintUsesTheFocusGround(t *testing.T) {
	log := fakeLog(t, "main", userRecord("draw the view"), assistantRecord("an answer"))
	m := modelFor(t, log, 60, 22)
	typeLine(m, "/")
	l := m.layoutOf()
	body := bodyLines(m)
	top := len(body) - (len(commandTable) + 2)
	if top < 1 {
		t.Fatalf("the body has no room above the block: %d rows", len(body))
	}
	grid := testutilGrid(t, m)
	selectedY := l.bodyTop + top + 1

	selected := grid.Cell(l.margin+pickerInset, selectedY)
	if !sameRGB(selected.Style.Bg, th.Palette.RailFocusBG) {
		t.Errorf("the selected row's ground is %+v, want the focus ground", selected.Style.Bg)
	}
	if !sameRGB(selected.Style.Fg, th.Palette.BarAccent) {
		t.Errorf("the selected name is %+v, want the accent", selected.Style.Fg)
	}
	if selected.Content != "/" {
		t.Errorf("the selected row's name starts with %q, want /", selected.Content)
	}
	hint := grid.Cell(l.margin+pickerHintCol(), selectedY)
	if !sameRGB(hint.Style.Fg, th.Palette.RailDim) {
		t.Errorf("the selected hint is %+v, want the dim colour", hint.Style.Fg)
	}
	if want := []rune(commandTable[0].Hint)[0]; hint.Content != string(want) {
		t.Errorf("the selected hint starts with %q, want %q", hint.Content, string(want))
	}
	if next := grid.Cell(l.margin+pickerInset, selectedY+1); !sameRGB(next.Style.Bg, th.Palette.RailBG) {
		t.Errorf("an unselected row's ground is %+v, want the rail ground", next.Style.Bg)
	}
	if below := strings.TrimSpace(contentOf(m, body[top+len(commandTable)+1])); below != "" {
		t.Errorf("the row below the list carries %q, want air", below)
	}
	// The conversation keeps the row above the air: the answer is still read.
	if got, want := strings.TrimRight(contentOf(m, body[top-1]), " "), transcriptTail(t, m); got != want {
		t.Errorf("the row above the block is %q, want the transcript's tail %q", got, want)
	}
}

// TestPickerBlockHasAirAboveAndBelowTheList pins the block on the grid: ground
// above and below the list, the list in table order between them, the
// transcript's tail above the air and the rule below it.
func TestPickerBlockHasAirAboveAndBelowTheList(t *testing.T) {
	log := fakeLog(t, "main", userRecord("draw the view"), assistantRecord("an answer"))
	m := modelFor(t, log, 60, 22)
	typeLine(m, "/")
	l := m.layoutOf()
	body := bodyLines(m)
	top := len(body) - (len(commandTable) + 2)
	grid := testutilGrid(t, m)
	for _, at := range []int{top, top + len(commandTable) + 1} {
		for x := l.margin; x < l.margin+l.width; x++ {
			cell := grid.Cell(x, l.bodyTop+at)
			if strings.TrimSpace(cell.Content) != "" {
				t.Fatalf("block row %d column %d carries %q, want ground", at, x, cell.Content)
			}
			if !sameRGB(cell.Style.Bg, th.Palette.RailBG) {
				t.Fatalf("block row %d column %d ground is %+v, want the rail ground", at, x, cell.Style.Bg)
			}
		}
	}
	for i, c := range commandTable {
		line := contentOf(m, body[top+1+i])
		if want := strings.Repeat(" ", pickerInset) + c.Name; !strings.HasPrefix(line, want) {
			t.Errorf("list row %d is %q, want the inset and %s", i, line, c.Name)
		}
	}
	if got, want := strings.TrimRight(contentOf(m, body[top-1]), " "), transcriptTail(t, m); got != want {
		t.Errorf("the row above the block is %q, want the transcript's tail %q", got, want)
	}
	lines := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")
	if l.rule < 0 || !strings.HasPrefix(strings.TrimSpace(lines[l.rule]), th.Glyphs.BorderHorizontal) {
		t.Errorf("the picker's trailing air does not sit against the rule")
	}
}

// TestPickerBlockDropsTheTrailingAirFirst pins the short body: at four body
// rows and three commands the leading air stays and the trailing one goes.
func TestPickerBlockDropsTheTrailingAirFirst(t *testing.T) {
	withCommands(t,
		commandEntry{Name: "/alpha", Hint: "one"},
		commandEntry{Name: "/bravo", Hint: "two"},
		commandEntry{Name: "/charlie", Hint: "three"},
	)
	m := newModel("main")
	m.cols, m.rows = 60, 8
	l := m.layoutOf()
	if l.bodyRows != 4 {
		t.Fatalf("the body is %d rows, want the four this case pins", l.bodyRows)
	}
	typeLine(m, "/")
	body := bodyLines(m)
	if len(body) != l.bodyRows {
		t.Fatalf("the body is %d rows, want %d", len(body), l.bodyRows)
	}
	if got := strings.TrimSpace(contentOf(m, body[0])); got != "" {
		t.Errorf("the first body row is %q, want the leading air", got)
	}
	for i, c := range commandTable {
		line := contentOf(m, body[1+i])
		if want := strings.Repeat(" ", pickerInset) + c.Name; !strings.HasPrefix(line, want) {
			t.Errorf("row %d is %q, want the inset and %s", 1+i, line, c.Name)
		}
	}
}

// TestPickerBlockTakesNoAirWhenTheListFillsTheBody pins the second drop: a
// four-row list in a four-row body loses both air rows and keeps every command.
func TestPickerBlockTakesNoAirWhenTheListFillsTheBody(t *testing.T) {
	withCommands(t,
		commandEntry{Name: "/alpha", Hint: "one"},
		commandEntry{Name: "/bravo", Hint: "two"},
		commandEntry{Name: "/charlie", Hint: "three"},
		commandEntry{Name: "/delta", Hint: "four"},
	)
	m := newModel("main")
	m.cols, m.rows = 60, 8
	l := m.layoutOf()
	if l.bodyRows != 4 {
		t.Fatalf("the body is %d rows, want the four this case pins", l.bodyRows)
	}
	typeLine(m, "/")
	body := bodyLines(m)
	if len(body) != 4 {
		t.Fatalf("the block is %d rows, want the body's four", len(body))
	}
	for i, c := range commandTable {
		line := contentOf(m, body[i])
		if want := strings.Repeat(" ", pickerInset) + c.Name; !strings.HasPrefix(line, want) {
			t.Errorf("row %d is %q, want %s with no air above it", i, line, c.Name)
		}
	}
}

// TestPickerBlockKeepsTheHeadOfALongList pins the overflow rule: a list longer
// than the body keeps its head, where the best matches are.
func TestPickerBlockKeepsTheHeadOfALongList(t *testing.T) {
	withCommands(t,
		commandEntry{Name: "/alpha", Hint: "one"},
		commandEntry{Name: "/bravo", Hint: "two"},
		commandEntry{Name: "/charlie", Hint: "three"},
		commandEntry{Name: "/delta", Hint: "four"},
	)
	m := newModel("main")
	m.cols, m.rows = 60, 6
	l := m.layoutOf()
	if l.bodyRows != 2 {
		t.Fatalf("the body is %d rows, want the two this case pins", l.bodyRows)
	}
	typeLine(m, "/")
	body := bodyLines(m)
	if len(body) != 2 {
		t.Fatalf("the body is %d rows, want 2", len(body))
	}
	for i := 0; i < 2; i++ {
		line := contentOf(m, body[i])
		if want := strings.Repeat(" ", pickerInset) + commandTable[i].Name; !strings.HasPrefix(line, want) {
			t.Errorf("row %d is %q, want the head's %s", i, line, commandTable[i].Name)
		}
	}
}

// TestPickerBlockKeepsTheSelectedRowWhenTheHeadCannot pins the other half of
// the overflow rule: the window slides only as far as the selection needs, so
// the row the operator picked is never the one dropped.
func TestPickerBlockKeepsTheSelectedRowWhenTheHeadCannot(t *testing.T) {
	withCommands(t,
		commandEntry{Name: "/alpha", Hint: "one"},
		commandEntry{Name: "/bravo", Hint: "two"},
		commandEntry{Name: "/charlie", Hint: "three"},
		commandEntry{Name: "/delta", Hint: "four"},
	)
	m := newModel("main")
	m.cols, m.rows = 60, 6
	typeLine(m, "/")
	for i := 0; i < 3; i++ {
		m.key(tui.Key{Name: "down"})
	}
	if m.pick != 3 {
		t.Fatalf("the selection is %d, want the last row", m.pick)
	}
	body := bodyLines(m)
	if len(body) != 2 {
		t.Fatalf("the body is %d rows, want 2", len(body))
	}
	line := contentOf(m, body[1])
	if want := strings.Repeat(" ", pickerInset) + commandTable[3].Name; !strings.HasPrefix(line, want) {
		t.Errorf("the bottom row is %q, want the selected %s", line, commandTable[3].Name)
	}
	l := m.layoutOf()
	cell := testutilGrid(t, m).Cell(l.margin+pickerInset, l.bodyTop+1)
	if !sameRGB(cell.Style.Bg, th.Palette.RailFocusBG) {
		t.Errorf("the selected row's ground is %+v, want the focus ground", cell.Style.Bg)
	}
}

// TestPickerRowsTakeTheContentWidth pins the width rule inside the block: every
// body row is the pane, and its content is the content width, at 40 and 80.
func TestPickerRowsTakeTheContentWidth(t *testing.T) {
	for _, cols := range []int{40, 80} {
		m := newModel("main")
		m.cols, m.rows = cols, 24
		typeLine(m, "/")
		l := m.layoutOf()
		for i, line := range bodyLines(m) {
			if got := cells.Cells(line); got != cols {
				t.Errorf("%d cols: body row %d is %d cells, want %d", cols, i, got, cols)
			}
			if got := cells.Cells(contentOf(m, line)); got != l.width {
				t.Errorf("%d cols: body row %d content is %d cells, want %d", cols, i, got, l.width)
			}
		}
		for y, r := range m.frame() {
			if got := segment.SegCells(r.segs); got != cols {
				t.Errorf("%d cols: frame row %d is %d cells, want %d", cols, y, got, cols)
			}
		}
	}
}

// TestPickerHintsSitInTheTablesColumn pins the fixed column: every hint starts
// where the table's widest name plus the gap puts it, and a narrowed query
// keeps that column rather than following the filtered set's names.
func TestPickerHintsSitInTheTablesColumn(t *testing.T) {
	// The widest name is read from the table, so adding a command cannot leave a
	// stale column expectation behind.
	widest := ""
	for _, c := range commandTable {
		if cells.Cells(c.Name) > cells.Cells(widest) {
			widest = c.Name
		}
	}
	if got, want := pickerNameWidth(), cells.Cells(widest); got != want {
		t.Fatalf("the name column is %d cells, want the table's widest name %d", got, want)
	}
	col := pickerHintCol()
	if want := pickerInset + cells.Cells(widest) + pickerGap; col != want {
		t.Fatalf("the hint column is %d, want the widest name plus the gap %d", col, want)
	}
	m := newModel("main")
	m.cols, m.rows = 80, 24
	typeLine(m, "/")
	find := func(name string) string { return pickerRowLine(t, m, name) }
	for _, c := range commandTable {
		line := find(c.Name)
		if got := strings.Index(line, c.Hint); got != col {
			t.Errorf("%s's hint starts at %d, want the table's column %d in %q", c.Name, got, col, line)
		}
	}
	// The narrowed list holds one row, and its hint still starts where the
	// whole table put it, not where the one name ends. The query is one that
	// names a single command: a short one can also match a longer command's
	// hint, since the filter scores a hint as a subsequence too.
	typeLine(m, "reload")
	matches := m.pickerMatches()
	if len(matches) != 1 || commandTable[matches[0]].Name != "/reload" {
		t.Fatalf("/reload kept %d rows, want /reload alone", len(matches))
	}
	line := find("/reload")
	if got := strings.Index(line, commandTable[matches[0]].Hint); got != col {
		t.Errorf("the narrowed hint starts at %d, want the table's column %d in %q", got, col, line)
	}
	if narrow := pickerInset + cells.Cells("/reload") + pickerGap; col == narrow {
		t.Errorf("the hint column came from the filtered set: %d", narrow)
	}
}

// TestPickerSelectionGroundSpansTheContentWidth pins the selection: the focus
// ground runs from the content margin to the last content cell, and the margins
// keep the rail ground.
func TestPickerSelectionGroundSpansTheContentWidth(t *testing.T) {
	m := newModel("main")
	// Tall enough for the whole table and its air: the block is windowed on a
	// shorter body, and the row arithmetic below names the list's first row.
	m.cols, m.rows = 60, 24
	typeLine(m, "/")
	l := m.layoutOf()
	top := len(bodyLines(m)) - (len(commandTable) + 2)
	y := l.bodyTop + top + 1
	grid := testutilGrid(t, m)
	for x := l.margin; x < l.margin+l.width; x++ {
		cell := grid.Cell(x, y)
		if !sameRGB(cell.Style.Bg, th.Palette.RailFocusBG) {
			t.Fatalf("column %d of the selected row is %+v, want the focus ground", x, cell.Style.Bg)
		}
	}
	for _, x := range []int{0, m.cols - 1} {
		if cell := grid.Cell(x, y); !sameRGB(cell.Style.Bg, th.Palette.RailBG) {
			t.Errorf("margin column %d is %+v, want the rail ground", x, cell.Style.Bg)
		}
	}
}

// TestPickerNoMatchRowKeepsTheBlock pins the empty query: one dim row inside
// the same block and air, so the picker never collapses while typing.
func TestPickerNoMatchRowKeepsTheBlock(t *testing.T) {
	log := fakeLog(t, "main", userRecord("draw the view"), assistantRecord("an answer"))
	m := modelFor(t, log, 60, 20)
	typeLine(m, "/zzz")
	if !m.pickerOpen() {
		t.Fatal("/zzz closed the picker")
	}
	if got := len(m.pickerMatches()); got != 0 {
		t.Fatalf("/zzz kept %d rows, want none", got)
	}
	l := m.layoutOf()
	body := bodyLines(m)
	top := len(body) - 3
	if got := strings.TrimSpace(contentOf(m, body[top+1])); got != "no command matches" {
		t.Fatalf("the no-match row is %q, want the notice", got)
	}
	grid := testutilGrid(t, m)
	cell := grid.Cell(l.margin+pickerInset, l.bodyTop+top+1)
	if !sameRGB(cell.Style.Fg, th.Palette.RailDim) {
		t.Errorf("the no-match text is %+v, want the dim colour", cell.Style.Fg)
	}
	if !sameRGB(cell.Style.Bg, th.Palette.RailBG) {
		t.Errorf("the no-match ground is %+v, want the rail ground", cell.Style.Bg)
	}
	for _, at := range []int{top, top + 2} {
		if got := strings.TrimSpace(contentOf(m, body[at])); got != "" {
			t.Errorf("row %d is %q, want air", at, got)
		}
	}
	if got, want := strings.TrimRight(contentOf(m, body[top-1]), " "), transcriptTail(t, m); got != want {
		t.Errorf("the row above the block is %q, want the transcript's tail %q", got, want)
	}
}

// TestPickerSlashPaintsTheAccent pins the picker's own mark in the field: with
// the picker open and the caret on the slash, the slash is the caret cell, so it
// reads through the reverse video in the accent rather than the line's ink.
func TestPickerSlashPaintsTheAccent(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 60, 16
	for _, r := range "/he" {
		m.key(tui.Key{Name: string(r)})
	}
	if !m.pickerOpen() {
		t.Fatal("the slash did not open the picker")
	}
	// Three lefts put the caret back on the slash.
	for range 3 {
		m.key(tui.Key{Name: "left"})
	}
	if m.caret != 0 {
		t.Fatalf("the caret is at %d, want 0", m.caret)
	}

	l := m.layoutOf()
	grid := testutilGrid(t, m)
	slash := grid.Cell(l.margin, l.prompt)
	if slash.Content != "/" {
		t.Fatalf("the caret cell holds %q, want the slash", slash.Content)
	}
	if slash.Style.Attrs&vt.Reverse == 0 {
		t.Errorf("the slash lost the caret's reverse video")
	}
	if !sameRGB(slash.Style.Fg, th.Palette.BarAccent) {
		t.Fatalf("the slash paints %v, want the accent %v", slash.Style.Fg, th.Palette.BarAccent)
	}

	// The query after it keeps the line's ink.
	query := grid.Cell(l.margin+2, l.prompt)
	if !sameRGB(query.Style.Fg, th.Palette.RailText) {
		t.Errorf("the query paints %v, want the line's ink", query.Style.Fg)
	}
	if query.Style.Attrs&vt.Reverse != 0 {
		t.Errorf("the query borrowed the caret's reverse video")
	}
}

// TestPickerSlashOnAWrappedRow pins the accent on a row that is not the line's
// first: a wrapped query's second row opens on ordinary text, so it takes the
// line's ink. Only the row that really opens on the slash wears the accent.
func TestPickerSlashOnAWrappedRow(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 24, 16
	for _, r := range "/abcdefghijklmnopqrstuvwxyz" {
		m.key(tui.Key{Name: string(r)})
	}
	if !m.pickerOpen() {
		t.Fatal("the query did not open the picker")
	}
	l := m.layoutOf()
	if l.promptRows < 2 {
		t.Fatalf("the block is %d rows, want the line wrapped", l.promptRows)
	}
	grid := testutilGrid(t, m)

	// Row 0 opens on the slash and wears the accent.
	head := grid.Cell(l.margin, l.prompt)
	if head.Content != "/" {
		t.Fatalf("row 0 opens on %q, want the slash", head.Content)
	}
	if !sameRGB(head.Style.Fg, th.Palette.BarAccent) {
		t.Errorf("row 0's slash paints %v, want the accent", head.Style.Fg)
	}
	// Row 1 opens mid-line, so it is the line's ink.
	next := grid.Cell(l.margin, l.prompt+1)
	if next.Content == "/" {
		t.Fatalf("row 1 opens on the slash, want the wrapped text")
	}
	if !sameRGB(next.Style.Fg, th.Palette.RailText) {
		t.Errorf("row 1 paints %v, want the line's ink", next.Style.Fg)
	}
}

// TestPickerAccentNeedsTheLinesOwnSlash pins the guard: a wrapped row that
// happens to break just before a "/" begins with one, but it is not the line's
// opening slash and must not wear the accent.
func TestPickerAccentNeedsTheLinesOwnSlash(t *testing.T) {
	const line = "/abcdefghijklmnopqrs/tuvwxyz"
	m := newModel("main")
	m.cols, m.rows = 22, 16
	m.setInput(line, len([]rune(line)))
	if !m.pickerOpen() {
		t.Fatal("the line did not open the picker")
	}
	l := m.layoutOf()
	grid := testutilGrid(t, m)

	// Row 1 starts with the query's own "/" at index 20, not the line's.
	second := grid.Cell(l.margin, l.prompt+1)
	if second.Content != "/" {
		t.Fatalf("row 1 opens on %q, want the wrapped slash", second.Content)
	}
	if sameRGB(second.Style.Fg, th.Palette.BarAccent) {
		t.Fatalf("an inner slash borrowed the accent, want the line's ink")
	}
	// Row 0's slash is the line's own and keeps the accent.
	first := grid.Cell(l.margin, l.prompt)
	if !sameRGB(first.Style.Fg, th.Palette.BarAccent) {
		t.Errorf("the opening slash paints %v, want the accent", first.Style.Fg)
	}
}

// TestSlashAccentBelongsToTheCommandPicker pins the review's finding 1: the
// accent marks the command picker, and a list's filter may begin with a slash
// too. The model list owns the keys there, so the slash is the filter's text and
// takes the line's ink. v7 paints the accent only on the command picker's line.
func TestSlashAccentBelongsToTheCommandPicker(t *testing.T) {
	m, _ := modelPicker(t)
	openModelList(t, m)
	typeLine(m, "/")
	if !m.modelOpen {
		t.Fatal("the slash closed the model list")
	}
	if !m.pickerOpen() {
		t.Fatal("the slash line does not satisfy pickerOpen")
	}
	l := m.layoutOf()
	grid := testutilGrid(t, m)
	slash := grid.Cell(l.margin, l.prompt)
	if slash.Content != "/" {
		t.Fatalf("the field holds %q, want the slash", slash.Content)
	}
	if sameRGB(slash.Style.Fg, th.Palette.BarAccent) {
		t.Fatalf("a list's filter slash borrowed the command picker's accent")
	}
	if !sameRGB(slash.Style.Fg, th.Palette.RailText) {
		t.Errorf("the filter slash paints %v, want the line's ink", slash.Style.Fg)
	}
}

// TestPromptPaintsOneInkWithoutThePicker pins the other half: a closed picker
// leaves the field in one ink, including a caret that sits on the slash. v7
// paints the slash in the accent whenever the picker stands, so the accent is
// the picker's mark and not the caret's.
func TestPromptPaintsOneInkWithoutThePicker(t *testing.T) {
	m := newModel("main")
	m.cols, m.rows = 60, 16
	for _, r := range "/he" {
		m.key(tui.Key{Name: string(r)})
	}
	l := m.layoutOf()

	// With the picker open the slash is the accent wherever the caret sits.
	grid := testutilGrid(t, m)
	if got := grid.Cell(l.margin, l.prompt); !sameRGB(got.Style.Fg, th.Palette.BarAccent) {
		t.Fatalf("with the picker open the slash paints %v, want the accent", got.Style.Fg)
	}

	// A slash with a space is an argument line, so the picker is closed and the
	// whole field, slash included, is the line's ink.
	m.setInput("/he x", 0)
	if m.pickerOpen() {
		t.Fatal("a line with a space is still a picker")
	}
	grid = testutilGrid(t, m)
	got := grid.Cell(l.margin, l.prompt)
	if !sameRGB(got.Style.Fg, th.Palette.RailText) {
		t.Fatalf("a closed picker paints the slash %v, want the line's ink", got.Style.Fg)
	}
	if got.Style.Attrs&vt.Reverse == 0 {
		t.Errorf("the caret lost its reverse video on a closed picker")
	}
}
