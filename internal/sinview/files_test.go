package sinview

// The file list's tests: the mention token, the read, the keys a list owns, and
// the rows the frame paints. They drive the model's keys and read the frame, and
// every tree they use is one they built under t.TempDir: no test reaches into
// git or into a real workspace.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/tui"
)

// fileFixture builds a tree under t.TempDir and a model whose list reads it
// through the fallback walk. The paths are the tree's, so a test states the read
// order it expects by the names it writes.
func fileFixture(t *testing.T, paths ...string) *model {
	t.Helper()
	dir := t.TempDir()
	for _, p := range paths {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := newModel("main")
	m.cols, m.rows = 80, 24
	m.workspace = dir
	// The seam runs the product's own fallback read, so a test sees the same
	// enumeration the operator does: the walk, then the rule that decides which
	// paths a mention can carry.
	m.fileList = func(string) filesListed { return fallbackFiles(dir, dir) }
	return m
}

// fileTree is the fixture every ranked test reads: three files under two
// directories, in the walk's own order.
func fileTree(t *testing.T) []string {
	t.Helper()
	return []string{
		"internal/palette/match.go",
		"internal/sinview/paint.go",
		"internal/sinview/view.go",
		"README.md",
	}
}

// readFiles runs the read the key asked for and hands its answer back the way
// the loop does. It returns every other command the key asked for, so a test can
// see that the key asked for nothing else.
func readFiles(t *testing.T, m *model, cmds []tui.Cmd) []tui.Cmd {
	t.Helper()
	rest := make([]tui.Cmd, 0, len(cmds))
	reads := 0
	for _, c := range cmds {
		if c.Read == nil {
			rest = append(rest, c)
			continue
		}
		reads++
		m.apply(c.Read())
	}
	if reads > 1 {
		t.Fatalf("the key asked for %d reads, want one", reads)
	}
	return rest
}

// openFiles types the "@" over a fixture and runs the read it asks for.
func openFiles(t *testing.T, m *model) {
	t.Helper()
	readFiles(t, m, m.key(tui.Key{Name: "@"}))
	if !m.mentionOpen() {
		t.Fatalf("the @ opened no list: %q", m.notice)
	}
}

// TestMentionTokenIsTheRunsFirstRune pins the derivation: a run whose first rune
// is "@" is a mention, and an email address, whose "@" sits inside the run, is
// not one.
func TestMentionTokenIsTheRunsFirstRune(t *testing.T) {
	for _, c := range []struct {
		line  string
		caret int
		ok    bool
		query string
	}{
		{"@", 1, true, ""},
		{"@view", 5, true, "view"},
		{"look at @view", 13, true, "view"},
		{"me@host", 7, false, ""},
		{"view", 4, false, ""},
		{"@a @b", 2, true, "a"},
		{"@a @b", 5, true, "b"},
		{"@view more", 5, true, "view"},
	} {
		tok, ok := mentionToken([]rune(c.line), c.caret)
		if ok != c.ok {
			t.Errorf("%q at %d: mention = %v, want %v", c.line, c.caret, ok, c.ok)
			continue
		}
		if ok && tok.query != c.query {
			t.Errorf("%q at %d: query = %q, want %q", c.line, c.caret, tok.query, c.query)
		}
	}
	// A caret on the "@" itself is not in the run the "@" starts.
	if _, ok := mentionToken([]rune("@ab"), 0); ok {
		t.Error("a caret before the @ reads a mention")
	}
	// The token is where it sits, so a completion replaces it and nothing else.
	tok, _ := mentionToken([]rune("look at @view now"), 12)
	if tok.start != 8 || tok.end != 12 {
		t.Errorf("the token spans %d..%d, want 8..12", tok.start, tok.end)
	}
}

// TestTypingAtOpensTheListInReadOrder pins the open: the "@" asks for one read,
// the answer lists every path the tree holds, in the order it was read.
func TestTypingAtOpensTheListInReadOrder(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	if m.filesReading {
		t.Error("the read is still marked in flight after its answer")
	}
	rows := m.fileMatches()
	if len(rows) != len(fileTree(t)) {
		t.Fatalf("the empty query kept %d rows, want the tree's %d: %v", len(rows), len(fileTree(t)), m.files)
	}
	for i := range rows {
		if rows[i] != i {
			t.Errorf("row %d points at %d, want the read order", i, rows[i])
		}
	}
	if m.filesSel != 0 {
		t.Errorf("the selection is %d, want the first row", m.filesSel)
	}
}

// TestFileListNarrowsAndRanks pins the query: "@view" leaves the one path the
// palette ranks first, and the selection goes back to that row.
func TestFileListNarrowsAndRanks(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	typeLine(m, "view")
	m.key(tui.Key{Name: "up"})
	rows := m.fileMatches()
	if len(rows) == 0 {
		t.Fatal("@view kept no rows")
	}
	if got := m.files[rows[0]]; got != "internal/sinview/view.go" {
		t.Fatalf("@view ranked %q first, want internal/sinview/view.go", got)
	}
	if m.filesSel != 0 {
		t.Errorf("the changed query left the selection at %d, want 0", m.filesSel)
	}
}

// TestFileSelectionClamps pins the two ends: up at the first row and down at the
// last both stay put.
func TestFileSelectionClamps(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	rows := m.fileMatches()
	m.key(tui.Key{Name: "up"})
	if m.filesSel != 0 {
		t.Fatalf("up past the first row landed on %d", m.filesSel)
	}
	for i := 1; i < len(rows); i++ {
		m.key(tui.Key{Name: "down"})
		if m.filesSel != i {
			t.Fatalf("down landed on %d, want %d", m.filesSel, i)
		}
	}
	m.key(tui.Key{Name: "down"})
	if m.filesSel != len(rows)-1 {
		t.Errorf("down past the last row landed on %d, want %d", m.filesSel, len(rows)-1)
	}
}

// TestTabInsertsThePathWithNoTrailingSpace pins tab: the token is replaced by
// the "@" and the path, the caret sits against the path, and nothing follows it.
// The "@" must survive, because a token is a mention only when its first rune is
// "@": a bare path is prose the model reads and no file the turn attaches.
func TestTabInsertsThePathWithNoTrailingSpace(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	m.key(tui.Key{Name: "down"})
	m.key(tui.Key{Name: "down"})
	sel := m.filePickSel(m.fileMatches())
	path := m.files[sel]
	want := "@" + path
	m.key(tui.Key{Name: "tab"})
	if got := string(m.prompt); got != want {
		t.Fatalf("tab filled %q, want %q", got, want)
	}
	if !strings.HasPrefix(string(m.prompt), "@") {
		t.Errorf("tab dropped the @, so the sent line names no file: %q", string(m.prompt))
	}
	if strings.HasSuffix(string(m.prompt), " ") {
		t.Errorf("tab left a trailing space: %q", string(m.prompt))
	}
	if m.caret != len([]rune(want)) {
		t.Errorf("the caret is at %d, want the end %d", m.caret, len([]rune(want)))
	}
	if m.mentionOpen() {
		t.Errorf("the completed path left the list open")
	}
}

// TestEnterInsertsThePathWithOneSpace pins enter: the same insertion, with the
// "@" kept, and the one trailing space that closes the list so the operator keeps
// typing after it.
func TestEnterInsertsThePathWithOneSpace(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	typeLine(m, "view")
	want := "@internal/sinview/view.go"
	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 0 {
		t.Fatalf("enter asked for %d commands, want the insertion alone", len(cmds))
	}
	if got := string(m.prompt); got != want+" " {
		t.Fatalf("enter filled %q, want %q", got, want+" ")
	}
	if !strings.HasPrefix(string(m.prompt), "@") {
		t.Errorf("enter dropped the @, so the sent line names no file: %q", string(m.prompt))
	}
	if m.caret != len([]rune(want))+1 {
		t.Errorf("the caret is at %d, want after the space", m.caret)
	}
	if m.mentionOpen() {
		t.Errorf("the completed path left the list open")
	}
}

// TestEnterOnTheListSendsNothing pins the frame's rule: enter completes, it does
// not send, and the loop records no turn. A second enter is what sends.
func TestEnterOnTheListSendsNothing(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	fake := &fakeChat{}
	m.agent = fake
	openFiles(t, m)
	typeLine(m, "view")
	m.key(tui.Key{Name: "enter"})
	if fake.calls != 0 {
		t.Fatalf("enter under the list ran %d turns", fake.calls)
	}
	if !strings.HasPrefix(string(m.prompt), "@internal/sinview/view.go") {
		t.Fatalf("enter left the line %q, want the completed mention", string(m.prompt))
	}
	// The next enter is the one that sends.
	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("the second enter asked for %+v, want one read", cmds)
	}
	m.apply(cmds[0].Read())
	if fake.calls != 1 {
		t.Fatalf("the second enter ran %d turns, want one", fake.calls)
	}
	// The line the loop receives is the mention, which is what the sending side
	// reads to attach the file.
	if fake.input != "@internal/sinview/view.go" {
		t.Errorf("the loop saw %q, want the mention", fake.input)
	}
}

// TestSpaceClosesTheListAndKeepsThePath pins the derivation: a space ends the
// token, so the list closes and the completed path stays on the line.
func TestSpaceClosesTheListAndKeepsThePath(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	typeLine(m, "view")
	m.key(tui.Key{Name: "tab"})
	path := string(m.prompt)
	m.key(tui.Key{Name: " "})
	if m.mentionOpen() {
		t.Fatalf("a space left the list open on %q", string(m.prompt))
	}
	if got, want := string(m.prompt), path+" "; got != want {
		t.Fatalf("the space left %q, want %q", got, want)
	}

	// A space typed while the list is open closes it too, and the run stays.
	other := fileFixture(t, fileTree(t)...)
	openFiles(t, other)
	typeLine(other, "vi")
	other.key(tui.Key{Name: " "})
	if other.mentionOpen() {
		t.Fatalf("a space left the open list on %q", string(other.prompt))
	}
	if got, want := string(other.prompt), "@vi "; got != want {
		t.Errorf("the space left %q, want %q", got, want)
	}
}

// TestBackspacePastTheAtClosesTheList pins the other end of the token: the rune
// that removes the "@" ends the mention.
func TestBackspacePastTheAtClosesTheList(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	typeLine(m, "vi")
	if !m.mentionOpen() {
		t.Fatal("@vi closed the list")
	}
	m.key(tui.Key{Name: "backspace"})
	m.key(tui.Key{Name: "backspace"})
	if !m.mentionOpen() {
		t.Fatal("backspace inside the token closed the list")
	}
	m.key(tui.Key{Name: "backspace"})
	if m.mentionOpen() {
		t.Fatalf("backspace past the @ left the list open on %q", string(m.prompt))
	}
	if len(m.prompt) != 0 {
		t.Errorf("the line holds %q, want it empty", string(m.prompt))
	}
}

// TestEscapeClosesTheListAndLeavesTheLine pins esc: the list goes, the line and
// the caret stay exactly as they were, and the next edit opens it again.
func TestEscapeClosesTheListAndLeavesTheLine(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	typeLine(m, "vi")
	line, caret := string(m.prompt), m.caret
	m.key(tui.Key{Name: "esc"})
	if m.mentionOpen() {
		t.Fatal("esc left the list open")
	}
	if got := string(m.prompt); got != line {
		t.Errorf("esc changed the line to %q, want %q", got, line)
	}
	if m.caret != caret {
		t.Errorf("esc moved the caret to %d, want %d", m.caret, caret)
	}
	// A rune typed after the esc is an edit, so the list is open again.
	m.key(tui.Key{Name: "e"})
	if !m.mentionOpen() {
		t.Fatalf("an edit after the esc left the list shut on %q", string(m.prompt))
	}
}

// TestCaretOutsideTheTokenClosesTheList pins the caret's part: moving before the
// "@" closes it, and a caret inside the run keeps it open.
func TestCaretOutsideTheTokenClosesTheList(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	typeLine(m, "vi")
	m.key(tui.Key{Name: "left"})
	if !m.mentionOpen() {
		t.Fatalf("a caret inside the run closed the list on %q", string(m.prompt))
	}
	m.key(tui.Key{Name: "left"})
	m.key(tui.Key{Name: "left"})
	if m.caret != 0 {
		t.Fatalf("the caret is at %d, want 0", m.caret)
	}
	if m.mentionOpen() {
		t.Fatalf("a caret before the @ left the list open on %q", string(m.prompt))
	}
	// Text after the caret does not close it: the token ends where the caret is.
	m.setInput("@vi", 2)
	if !m.mentionOpen() {
		t.Fatal("a caret inside the token closed the list")
	}
}

// TestEmailShapedTokenOpensNothing pins the rule against the shape that looks
// like a mention and is not one.
func TestEmailShapedTokenOpensNothing(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	m.setInput("mail me@host", 12)
	if m.mentionOpen() {
		t.Fatal("an email address opened the list")
	}
	for _, c := range m.key(tui.Key{Name: "t"}) {
		if c.Read != nil {
			t.Fatal("an email address asked for a read")
		}
	}
}

// TestNoFileMatchPaintsTheNote pins the empty query: one dim row saying so,
// inside the same block, so the list never collapses while the operator types.
func TestNoFileMatchPaintsTheNote(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	m.cols, m.rows = 80, 24
	openFiles(t, m)
	typeLine(m, "zzz")
	if got := len(m.fileMatches()); got != 0 {
		t.Fatalf("@zzz kept %d rows, want none", got)
	}
	found := false
	for _, line := range bodyLines(m) {
		if strings.TrimSpace(contentOf(m, line)) == "no file matches" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the frame paints no note:\n%s", m.view())
	}
	// Tab on no match completes nothing and leaves the line alone.
	line := string(m.prompt)
	m.key(tui.Key{Name: "tab"})
	if got := string(m.prompt); got != line {
		t.Errorf("tab changed the line to %q, want %q", got, line)
	}
}

// TestFileRowsFitThePane pins the width rule at two common sizes: every row of
// the frame is exactly the pane, the file list's included, and its content is
// the content width.
func TestFileRowsFitThePane(t *testing.T) {
	for _, cols := range []int{40, 80} {
		m := fileFixture(t, fileTree(t)...)
		m.cols, m.rows = cols, 24
		openFiles(t, m)
		l := m.layoutOf()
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
		for i, line := range bodyLines(m) {
			if got := cells.Cells(contentOf(m, line)); got != l.width {
				t.Errorf("%d cols: body row %d content is %d cells, want %d", cols, i, got, l.width)
			}
		}
	}
}

// TestSelectedFileRowTakesTheFocusGround pins the paint on the grid: the selected
// row is the focus ground with the accent name, its directory is the dim hint in
// the tree's column, and an unselected row keeps the rail ground.
func TestSelectedFileRowTakesTheFocusGround(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	// A conversation above the block, so the frame has something to keep visible
	// under it.
	m.log = fakeLog(t, "main", userRecord("draw the view"), assistantRecord("an answer"))
	m.cols, m.rows = 80, 24
	openFiles(t, m)
	l := m.layoutOf()
	body := bodyLines(m)
	top := len(body) - (len(fileTree(t)) + 2)
	if top < 0 {
		t.Fatalf("the body has no room for the block: %d rows", len(body))
	}
	// The list is in read order, so the root's own file comes first. One down
	// puts the selection on a nested path, which is the row this case reads: its
	// hint is a directory and not nothing.
	grid := testutilGrid(t, m)
	y := l.bodyTop + top + 1
	if fileDir(m.files[m.fileMatches()[0]]) != "" {
		t.Fatalf("the first row is nested, so this case pins no root row")
	}
	m.key(tui.Key{Name: "down"})
	grid = testutilGrid(t, m)
	y = l.bodyTop + top + 2
	got := m.files[m.filePickSel(m.fileMatches())]
	if fileDir(got) == "" {
		t.Fatalf("the second row is %q at the workspace root, so this case pins no hint", got)
	}
	col := m.fileCol(l.width)
	cell := grid.Cell(l.margin+pickerInset, y)
	if !sameRGB(cell.Style.Bg, th.Palette.RailFocusBG) {
		t.Errorf("the selected row's ground is %+v, want the focus ground", cell.Style.Bg)
	}
	if !sameRGB(cell.Style.Fg, th.Palette.BarAccent) {
		t.Errorf("the selected name is %+v, want the accent", cell.Style.Fg)
	}
	if want := []rune(got)[0]; cell.Content != string(want) {
		t.Errorf("the selected row starts %q, want %q", cell.Content, string(want))
	}
	hint := grid.Cell(l.margin+pickerInset+col+pickerGap, y)
	if !sameRGB(hint.Style.Fg, th.Palette.RailDim) {
		t.Errorf("the selected hint is %+v, want the dim colour", hint.Style.Fg)
	}
	if want := []rune(fileDir(got))[0]; hint.Content != string(want) {
		t.Errorf("the hint starts %q, want %q", hint.Content, string(want))
	}
	next := grid.Cell(l.margin+pickerInset, y+1)
	if !sameRGB(next.Style.Bg, th.Palette.RailBG) {
		t.Errorf("an unselected row's ground is %+v, want the rail ground", next.Style.Bg)
	}
	// The conversation above the block is still visible: the block sits under it.
	if above := l.bodyRows - (len(fileTree(t)) + 2); above > 0 {
		if got := strings.TrimSpace(contentOf(m, body[top-1])); got == "" {
			t.Errorf("the row above the block is empty, want the conversation")
		}
	}
}

// TestMentionPaintFollowsTheTokenSpan pins the accent on a mention that is not
// the line's first rune: the paint reads the token's span, so a word in the
// middle of the line wears the accent and the text around it does not.
func TestMentionPaintFollowsTheTokenSpan(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	m.cols, m.rows = 80, 16
	openFiles(t, m)
	line := "read @view now"
	m.setInput(line, 10)
	if !m.mentionOpen() {
		t.Fatal("a mid-line mention did not open the list")
	}
	l := m.layoutOf()
	grid := testutilGrid(t, m)
	if got := grid.Cell(l.margin, l.prompt); !sameRGB(got.Style.Fg, th.Palette.RailText) {
		t.Errorf("the word before the mention paints %v, want the line's ink", got.Style.Fg)
	}
	at := l.margin + cells.Cells("read ")
	if got := grid.Cell(at, l.prompt); got.Content != "@" {
		t.Fatalf("the mention starts on %q, want the @", got.Content)
	}
	if got := grid.Cell(at, l.prompt); !sameRGB(got.Style.Fg, th.Palette.BarAccent) {
		t.Errorf("the mention paints %v, want the accent", got.Style.Fg)
	}
	after := l.margin + cells.Cells("read @view")
	if got := grid.Cell(after, l.prompt); !sameRGB(got.Style.Fg, th.Palette.RailText) {
		t.Errorf("the caret cell paints %v, want the line's ink", got.Style.Fg)
	}
}

// TestMentionAccentSurvivesASoftWrap pins the span against the block: a mention
// that starts on a later row than the line's first still wears the accent on
// every rune of it, and the text before it on that row does not.
func TestMentionAccentSurvivesASoftWrap(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	m.cols, m.rows = 24, 16
	openFiles(t, m)
	line := strings.Repeat("x", 30) + " @view"
	m.setInput(line, len([]rune(line)))
	if !m.mentionOpen() {
		t.Fatal("the wrapped mention did not open the list")
	}
	l := m.layoutOf()
	if l.promptRows < 2 {
		t.Fatalf("the line is %d rows, want it wrapped", l.promptRows)
	}
	grid := testutilGrid(t, m)
	seen := 0
	for row := 0; row < l.promptRows; row++ {
		for x := l.margin; x < l.margin+l.width; x++ {
			cell := grid.Cell(x, l.prompt+row)
			if strings.TrimSpace(cell.Content) == "" {
				continue
			}
			accent := sameRGB(cell.Style.Fg, th.Palette.BarAccent)
			switch cell.Content {
			case "@", "v", "i", "e", "w":
				if !accent {
					t.Errorf("row %d column %d holds %q and is not the accent", row, x, cell.Content)
				}
				seen++
			default:
				if accent && (cell.Content == "x" || cell.Content == " ") {
					t.Errorf("row %d column %d holds %q and borrowed the accent", row, x, cell.Content)
				}
			}
		}
	}
	if seen != len("@view") {
		t.Errorf("the accent covers %d runes, want the whole token %d", seen, len("@view"))
	}
}

// TestAccentedRunsMapsTheSpan pins the one paint helper on its own, including
// the case a frame rarely reaches: a row that lost its head to a clip still
// paints the token where the token really is, because from is the line index of
// the row's first painted rune and not the row's start.
func TestAccentedRunsMapsTheSpan(t *testing.T) {
	// "@abc" on a row that starts at line index 0: the whole row is the token.
	whole := accentedRuns("@abc", 0, mention{start: 0, end: 4}, th.Palette.RailText, th.Palette.RailBG)
	if got := segment.SegCells(whole); got != 4 {
		t.Fatalf("the row is %d cells, want 4", got)
	}
	if whole[0].FG != th.Palette.BarAccent {
		t.Errorf("the token paints %v, want the accent", whole[0].FG)
	}

	// The same token on a row whose head was dropped: the row's text starts at
	// line index 2, so only "bc" is left and it is still the token.
	clipped := accentedRuns("bc", 2, mention{start: 0, end: 4}, th.Palette.RailText, th.Palette.RailBG)
	if len(clipped) != 1 || clipped[0].Text != "bc" {
		t.Fatalf("the clipped row painted %+v, want one run of bc", clipped)
	}
	if clipped[0].FG != th.Palette.BarAccent {
		t.Errorf("the clipped token paints %v, want the accent", clipped[0].FG)
	}

	// A row that holds no part of the token is one run of the line's ink.
	past := accentedRuns("zz", 20, mention{start: 0, end: 4}, th.Palette.RailText, th.Palette.RailBG)
	if len(past) != 1 || past[0].FG != th.Palette.RailText {
		t.Fatalf("a row past the token painted %+v, want one run of the line's ink", past)
	}

	// A token in the middle of a row splits it three ways, and the ink either
	// side of it is the line's.
	mid := accentedRuns("at @ab now", 0, mention{start: 3, end: 6}, th.Palette.RailText, th.Palette.RailBG)
	if len(mid) != 3 {
		t.Fatalf("the mid-line row painted %d runs, want three", len(mid))
	}
	if mid[0].Text != "at " || mid[1].Text != "@ab" || mid[2].Text != " now" {
		t.Fatalf("the runs read %q %q %q", mid[0].Text, mid[1].Text, mid[2].Text)
	}
	if mid[1].FG != th.Palette.BarAccent {
		t.Errorf("the mid-line token paints %v, want the accent", mid[1].FG)
	}
}

// TestFooterHintTeachesTheAt pins the discoverability: an empty prompt names the
// three prefixes, and the file list's own presence takes the hint row back.
func TestFooterHintTeachesTheAt(t *testing.T) {
	keys := map[string]bool{}
	for _, h := range idleHints() {
		for _, k := range h.Keys {
			keys[k] = true
		}
	}
	for _, want := range []string{"/", "@", "!"} {
		if !keys[want] {
			t.Errorf("the idle hint does not teach %s", want)
		}
	}
	m := fileFixture(t, fileTree(t)...)
	l := m.layoutOf()
	row := strings.Split(m.view(), "\n")[l.footer]
	if !strings.Contains(row, "files") {
		t.Fatalf("the idle footer does not teach the files: %q", row)
	}

	openFiles(t, m)
	if m.promptIdle() {
		t.Fatal("the file list leaves the prompt idle")
	}
	row = strings.Split(m.view(), "\n")[l.footer]
	if strings.Contains(row, "shell") {
		t.Errorf("the open list keeps the idle hint: %q", row)
	}
	// The transcript's window is not held behind the list: blockOpen names it,
	// so the body measures its own scroll against the block it paints.
	if !m.blockOpen() {
		t.Error("the file list leaves the body to the conversation")
	}
	if got := m.newerTop(l); got != -1 {
		t.Errorf("the new-messages bar paints at %d under the list", got)
	}
}

// TestKeySectionsListTheFileKeys pins the panel: the frame names the "@", and
// the file list has a section of its own in the shape the command picker's has.
func TestKeySectionsListTheFileKeys(t *testing.T) {
	var frame, files *int
	for i, s := range keySections {
		switch s.title {
		case "the frame":
			for _, k := range s.keys {
				if k.keys == "@" {
					frame = &i
				}
			}
		case "the files, while the caret is in an @word":
			files = &i
		}
	}
	if frame == nil {
		t.Fatal("the frame's section does not name the @")
	}
	if files == nil {
		t.Fatal("the keybindings have no file list section")
	}
	want := map[string]bool{"up / down": false, "tab": false, "enter": false, "esc": false}
	for _, k := range keySections[*files].keys {
		if _, ok := want[k.keys]; ok {
			want[k.keys] = true
		}
		if k.label == "" {
			t.Errorf("%s has no sentence", k.keys)
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("the file list section does not name %s", k)
		}
	}
}

// TestFileListReadIsKeptPerWorkspace pins the read: a second "@" under the same
// workspace asks for nothing, because the tree the first one read is kept.
func TestFileListReadIsKeptPerWorkspace(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	m.key(tui.Key{Name: "esc"})
	m.setInput("", 0)
	if cmds := m.key(tui.Key{Name: "@"}); len(cmds) != 0 {
		t.Fatalf("a second @ asked for %d commands, want the held tree", len(cmds))
	}
	if !m.mentionOpen() {
		t.Fatal("a second @ opened no list")
	}
	if got := len(m.fileMatches()); got != len(fileTree(t)) {
		t.Errorf("a second @ holds %d rows, want %d", got, len(fileTree(t)))
	}

	// A different workspace is a different tree, so the read is asked for again.
	m.workspace = t.TempDir()
	if cmds := m.key(tui.Key{Name: "v"}); len(cmds) == 0 {
		t.Fatal("a second workspace asked for no read")
	}
}

// TestFileReadFailureIsOneNotice pins the failure: one error notice, no list,
// and the frame keeps its conversation.
func TestFileReadFailureIsOneNotice(t *testing.T) {
	m := fileFixture(t)
	m.fileList = func(string) filesListed {
		return filesListed{dir: m.workspace, err: os.ErrPermission}
	}
	readFiles(t, m, m.key(tui.Key{Name: "@"}))
	if len(m.files) != 0 {
		t.Fatalf("a failed read holds %d paths", len(m.files))
	}
	if !m.noticeErr || !strings.Contains(m.notice, "permission") {
		t.Fatalf("notice = %q err=%v, want the failure named", m.notice, m.noticeErr)
	}
	if got := len(m.fileMatches()); got != 0 {
		t.Errorf("a failed read lists %d rows", got)
	}
}

// TestNothingUnderTheListStartsATurn pins the frame's rule against the keys a
// line would answer: no key under the open list sends, queues, runs a command or
// opens a second list.
func TestNothingUnderTheListStartsATurn(t *testing.T) {
	for _, k := range []tui.Key{
		{Name: "enter"}, {Name: "alt+enter"}, {Name: "alt+up"}, {Name: "ctrl+g"},
		{Name: "ctrl+v"}, {Name: "tab"}, {Name: "/"}, {Name: "!"},
	} {
		m := fileFixture(t, fileTree(t)...)
		m.hist = []string{"old line"}
		fake := &fakeChat{}
		m.agent = fake
		openFiles(t, m)
		typeLine(m, "vi")
		line := string(m.prompt)
		for _, c := range m.key(k) {
			if c.Read != nil {
				m.apply(c.Read())
			}
		}
		if fake.calls != 0 {
			t.Errorf("%s under the list ran %d turns", k.Name, fake.calls)
		}
		if m.panel != nil {
			t.Errorf("%s under the list opened a panel", k.Name)
		}
		if len(m.queued) != 0 {
			t.Errorf("%s under the list queued %d lines", k.Name, len(m.queued))
		}
		if m.resumeOpen || m.modelOpen || len(m.images) != 0 {
			t.Errorf("%s under the list opened another surface", k.Name)
		}
		// The line is the filter: a printable rune is its text and a list key is
		// its own. Enter and tab complete the row, which closes the list by the
		// rule that opened it, and that is pinned above. Everything else leaves
		// both alone.
		if !editsLine(k) && k.Name != "enter" && k.Name != "tab" {
			if got := string(m.prompt); got != line {
				t.Errorf("%s under the list changed the line to %q, want %q", k.Name, got, line)
			}
			if !m.mentionOpen() {
				t.Errorf("%s under the list closed it", k.Name)
			}
		}
	}
}

// TestTheListCannotBeTheCommandPicker pins the two open rules against each
// other: a mention token can hold a slash, but a line that opens one list
// cannot open the other, because a mention begins with "@" and the command
// picker needs the line to begin with "/". One list holds the frame, and the
// rule that says so is proof rather than a precedence to remember.
func TestTheListCannotBeTheCommandPicker(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	openFiles(t, m)
	typeLine(m, "/view")
	if !m.mentionOpen() {
		t.Fatal("the list closed on the slash")
	}
	if m.pickerOpen() {
		t.Fatal("the mention line does not satisfy pickerOpen")
	}
	if m.commandPickerOpen() {
		t.Fatal("the file list handed the frame to the command picker")
	}
	// The other way round: a command line the picker owns opens no mention.
	for _, line := range []string{"@view", "@/view", "/@view", "a @view", "/x @view"} {
		for caret := 0; caret <= len([]rune(line)); caret++ {
			probe := newModel("main")
			probe.setInput(line, caret)
			if probe.mentionOpen() && probe.pickerOpen() {
				t.Errorf("%q at %d opened both lists", line, caret)
			}
		}
	}
}

// spacedTree is the fixture this unit names: one path a mention can carry and one
// it cannot, in the same directory, so a query that reaches both proves the drop
// is the enumeration's and not the ranking's.
func spacedTree(t *testing.T) *model {
	t.Helper()
	return fileFixture(t, "dir/a b.go", "dir/ab.go")
}

// TestASpacedPathIsNeverOffered pins the enumeration: the candidate set holds the
// path the @grammar can carry and not the one it cannot, so the ranking, the rows
// and the insert cannot disagree about which paths exist.
func TestASpacedPathIsNeverOffered(t *testing.T) {
	m := spacedTree(t)
	openFiles(t, m)
	for _, p := range m.files {
		if strings.ContainsFunc(p, unicode.IsSpace) {
			t.Errorf("the list holds %q, which no mention can carry", p)
		}
	}
	if got := len(m.files); got != 1 {
		t.Fatalf("the list holds %d paths, want the one carryable path: %v", got, m.files)
	}
	if got := m.files[0]; got != "dir/ab.go" {
		t.Errorf("the list holds %q, want dir/ab.go", got)
	}
	// The row is the path the list holds, and the spaced one is on no row.
	body := strings.Join(bodyLines(m), "\n")
	if !strings.Contains(body, "ab.go") {
		t.Errorf("the frame does not list the carryable path:\n%s", body)
	}
	if strings.Contains(body, "a b.go") {
		t.Errorf("the frame lists the spaced path:\n%s", body)
	}
}

// TestNoQueryCompletesASpacedPath pins the pick: the spaced path is not a row, so
// no query reaches it, and the one that would rank it if it were offered still
// leaves the plain path. Tab then completes the path the line can carry.
func TestNoQueryCompletesASpacedPath(t *testing.T) {
	for _, query := range []string{"a", "dir", "dir/a", "b.go"} {
		m := spacedTree(t)
		openFiles(t, m)
		typeLine(m, query)
		for _, at := range m.fileMatches() {
			if strings.ContainsFunc(m.files[at], unicode.IsSpace) {
				t.Errorf("@%s ranks %q, which no mention can carry", query, m.files[at])
			}
		}
		m.key(tui.Key{Name: "tab"})
		if got := string(m.prompt); strings.Contains(got, "a b.go") {
			t.Errorf("@%s completed the spaced path: %q", query, got)
		}
		if got, want := string(m.prompt), "@dir/ab.go"; got != want {
			t.Errorf("@%s tab filled %q, want %q", query, got, want)
		}
	}

	// "@a b" is a token that ends at the space, so it names "a" and completes
	// nothing from the spaced path; the space closes the list and leaves the run.
	m := spacedTree(t)
	openFiles(t, m)
	typeLine(m, "a b")
	if m.mentionOpen() {
		t.Fatalf("a space left the list open on %q", string(m.prompt))
	}
	if got := string(m.prompt); strings.Contains(got, "a b.go") {
		t.Errorf("@a b produced the spaced path: %q", got)
	}
}

// TestTheDropIsNamedInOneDimRow pins clause 2: one row under the list says how
// many candidates were dropped, dim like the note a list with no match wears, and
// short enough to read on a narrow pane.
func TestTheDropIsNamedInOneDimRow(t *testing.T) {
	for _, cols := range []int{40, 80} {
		m := spacedTree(t)
		m.cols, m.rows = cols, 24
		openFiles(t, m)
		if m.filesDropped != 1 {
			t.Fatalf("%d cols: the list dropped %d candidates, want one", cols, m.filesDropped)
		}
		l := m.layoutOf()
		want := droppedNote(1)
		found := ""
		for _, line := range bodyLines(m) {
			if content := contentOf(m, line); strings.Contains(content, want) {
				found = content
			}
		}
		if found == "" {
			t.Fatalf("%d cols: the frame does not name the drop %q:\n%s", cols, want, m.view())
		}
		// The row is dim, and it fits the content width like every other row.
		if got := cells.Cells(found); got != l.width {
			t.Errorf("%d cols: the drop row is %d cells, want the content width %d", cols, got, l.width)
		}
		grid := testutilGrid(t, m)
		dimSeen := false
		for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
			var b strings.Builder
			for x := l.margin; x < l.margin+l.width; x++ {
				b.WriteString(grid.Cell(x, y).Content)
			}
			row := strings.TrimRight(b.String(), " ")
			if strings.Contains(row, want) {
				if !sameRGB(grid.Cell(l.margin+pickerInset, y).Style.Fg, th.Palette.RailDim) {
					t.Errorf("%d cols: the drop row is %+v, want the dim colour", cols, grid.Cell(l.margin+pickerInset, y).Style.Fg)
				}
				dimSeen = true
			}
		}
		if !dimSeen {
			t.Errorf("%d cols: the drop row is not painted", cols)
		}
	}
}

// TestNoSpacedPathMeansNoRow pins the other half of clause 2: a tree with nothing
// dropped says nothing, so the row is a fact about the tree and not chrome.
func TestNoSpacedPathMeansNoRow(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	m.cols, m.rows = 80, 24
	openFiles(t, m)
	if m.filesDropped != 0 {
		t.Fatalf("a tree with no spaced path dropped %d candidates", m.filesDropped)
	}
	for _, line := range bodyLines(m) {
		content := contentOf(m, line)
		if strings.Contains(content, "not listed") {
			t.Fatalf("a tree with no spaced path names a drop: %q", content)
		}
	}
}

// TestOneSpacedCandidateReadsInTheSingular pins the message's grammar: one path is
// one path, and a count of one is not "1 paths".
func TestOneSpacedCandidateReadsInTheSingular(t *testing.T) {
	if got := droppedNote(1); strings.Contains(got, "paths") {
		t.Errorf("one dropped path reads %q, want the singular", got)
	}
	if got := droppedNote(3); !strings.Contains(got, "3 paths") {
		t.Errorf("three dropped paths read %q, want the count", got)
	}
	// Short enough to read at the narrowest pane the frame is tested at: the
	// content width there is 38 cells, less the two-cell inset.
	for _, n := range []int{1, 2, 9, 99, 5000} {
		if got := cells.Cells(droppedNote(n)) + pickerInset; got > 38 {
			t.Errorf("%d dropped reads %d cells, want it to fit a 40 column pane", n, got)
		}
	}
}

// TestTheCapCutsTheListAndSaysSo pins the bound: a tree past the cap keeps its
// head and says it was cut.
func TestTheCapCutsTheListAndSaysSo(t *testing.T) {
	out := make([]byte, 0, (filesCap+5)*2)
	for i := 0; i <= filesCap+4; i++ {
		out = append(out, []byte("f"+strconv.Itoa(i))...)
		out = append(out, 0)
	}
	paths, cut := splitNul(out)
	if len(paths) != filesCap {
		t.Fatalf("the cap kept %d paths, want %d", len(paths), filesCap)
	}
	if !cut {
		t.Error("the cap cut the list and did not say so")
	}
	if paths[0] != "f0" {
		t.Errorf("the head is %q, want f0", paths[0])
	}
	m := newModel("main")
	m.applyFiles(filesListed{dir: "d", paths: paths, cut: true})
	if !strings.Contains(m.notice, "more not shown") {
		t.Errorf("notice = %q, want the cut named", m.notice)
	}
	if m.noticeErr {
		t.Error("a cut list is reported as an error")
	}
}

// TestTheWalkSkipsWhatNobodyMentions pins the fallback: the directories that are
// not the operator's work are never entered, and a hook-free file is.
func TestTheWalkSkipsWhatNobodyMentions(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"keep.go", "node_modules/dep/index.js", "vendor/x/y.go", ".git/config", ".dungeon/plan.kdl"} {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	paths, _, err := walkFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != "keep.go" {
		t.Fatalf("the walk listed %v, want keep.go alone", paths)
	}
}

// TestTheSelectedPathIsPaintedAtEveryBodyHeight pins the window against the
// body: however short the body and however far down the selection walks, the
// selected row is one of the rows on screen, and the row painted selected is the
// row the pick names. A list windowed by the painter and then windowed again by
// the block would lose the selection on a short body and nowhere else.
func TestTheSelectedPathIsPaintedAtEveryBodyHeight(t *testing.T) {
	paths := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		paths = append(paths, "dir/file_"+strconv.Itoa(i)+".go")
	}
	for _, rows := range []int{6, 8, 10, 14, 24} {
		m := fileFixture(t, paths...)
		m.cols, m.rows = 80, rows
		openFiles(t, m)
		l := m.layoutOf()
		if l.bodyRows < 1 {
			t.Fatalf("%d rows: the body is %d rows", m.rows, l.bodyRows)
		}
		matches := m.fileMatches()
		for _, sel := range []int{0, 1, len(matches) / 2, len(matches) - 2, len(matches) - 1} {
			if sel < 0 || sel >= len(matches) {
				continue
			}
			m.filesSel = sel
			m.filesQuery = m.fileQuery()
			want := m.files[matches[sel]]
			painted := false
			selectedRow := ""
			for _, line := range bodyLines(m) {
				content := contentOf(m, line)
				if !strings.Contains(content, ".go") {
					continue
				}
				if strings.Contains(content, want) {
					painted = true
				}
			}
			// The selected row's ground is the focus ground, and its name is
			// the pick: read it back as a cell rather than as a string.
			grid := testutilGrid(t, m)
			for y := l.bodyTop; y < l.bodyTop+l.bodyRows; y++ {
				if !sameRGB(grid.Cell(l.margin+pickerInset, y).Style.Bg, th.Palette.RailFocusBG) {
					continue
				}
				var b strings.Builder
				for x := l.margin + pickerInset; x < l.margin+l.width; x++ {
					b.WriteString(grid.Cell(x, y).Content)
				}
				selectedRow = b.String()
			}
			if !painted {
				t.Errorf("%d rows sel %d: the picked path %q is not on screen", m.rows, sel, want)
			}
			if !strings.HasPrefix(selectedRow, want) {
				t.Errorf("%d rows sel %d: the selected row is %q, want %q", m.rows, sel, selectedRow, want)
			}
		}
	}
}

// TestHistorySurvivesTheClosedFileList pins recall against the list: esc closes
// it leaving the line, so up still walks the sent lines.
func TestHistorySurvivesTheClosedFileList(t *testing.T) {
	m := fileFixture(t, fileTree(t)...)
	m.hist = []string{"one", "two"}
	openFiles(t, m)
	typeLine(m, "vi")
	m.key(tui.Key{Name: "esc"})
	if m.mentionOpen() {
		t.Fatal("esc left the list open")
	}
	m.setInput("", 0)
	m.key(tui.Key{Name: "up"})
	if got := string(m.prompt); got != "two" {
		t.Fatalf("up recalled %q, want two", got)
	}
	if m.mentionOpen() {
		t.Error("a recalled line opened the file list")
	}
	m.key(tui.Key{Name: "down"})
	if got := string(m.prompt); got != "" {
		t.Errorf("down restored %q, want the empty draft", got)
	}
}
