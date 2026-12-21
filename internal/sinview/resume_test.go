package sinview

// The resume picker: this workspace's logs, the line that opened each, a fuzzy
// filter on the prompt line, and the three keys a list needs. At the startup
// door it is the first screen, before any log is opened.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dm/internal/cells"
	"dm/internal/sin"
	"dm/internal/tui"
)

// resumeModel is a view whose picker is open over a temp session root.
func resumeModel(t *testing.T, dir string) *model {
	t.Helper()
	m := newModel("main")
	m.state = dir
	m.openResume(false)
	return m
}

// picked ids of the rows the filter keeps, in ranked order.
func pickedIDs(m *model) []string {
	rows := m.resumeMatches()
	out := make([]string, 0, len(rows))
	for _, at := range rows {
		out = append(out, m.resume[at].id)
	}
	return out
}

// TestResumeShowsTheOpeningLine proves a row is the conversation, not its file
// name: the first user line, folded, with the current log marked.
func TestResumeShowsTheOpeningLine(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("  pick up   the plot\nsecond line"))
	writeLog(t, dir, "work", userRecord("another job"))
	now := time.Now()
	for _, id := range []string{"main", "work"} {
		if err := os.Chtimes(filepath.Join(dir, id+".jsonl"), now, now); err != nil {
			t.Fatal(err)
		}
	}

	picks := sessionPicks(dir, "main")
	if len(picks) != 2 {
		t.Fatalf("picks = %d, want 2", len(picks))
	}
	for _, p := range picks {
		switch p.id {
		case "main":
			if p.line != "pick up the plot" {
				t.Errorf("main line = %q", p.line)
			}
			if !p.current {
				t.Error("main is not marked current")
			}
		case "work":
			if p.line != "another job" {
				t.Errorf("work line = %q", p.line)
			}
		}
	}
}

// TestResumeFiltersTheList proves the prompt line is a fuzzy filter over the
// opening line and the id, and that an empty line keeps everything.
func TestResumeFiltersTheList(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("fix the rail"))
	writeLog(t, dir, "work", userRecord("review the spec"))
	m := resumeModel(t, dir)

	if got := pickedIDs(m); len(got) != 2 {
		t.Fatalf("an empty filter keeps %v, want both", got)
	}
	typeLine(m, "rail")
	if got := pickedIDs(m); len(got) != 1 || got[0] != "main" {
		t.Fatalf("filter rail = %v, want main", got)
	}
	m.setInput("work", 4)
	if got := pickedIDs(m); len(got) != 1 || got[0] != "work" {
		t.Fatalf("filter work = %v, want work", got)
	}
	m.setInput("zzz", 3)
	if got := pickedIDs(m); len(got) != 0 {
		t.Fatalf("filter zzz = %v, want none", got)
	}
}

// TestResumeEnterOpensTheSession proves enter takes the same switch a /session
// line takes, and leaves the picker.
func TestResumeEnterOpensTheSession(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one"))
	writeLog(t, dir, "work", userRecord("two"))
	m := newModel("main")
	m.state = dir
	chosen := ""
	m.open = func(id string) (opened, error) {
		chosen = id
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return opened{}, err
		}
		return opened{log: log, agent: &fakeChat{}}, nil
	}
	m.openResume(true)

	typeLine(m, "work")
	m.key(tui.Key{Name: "enter"})
	if chosen != "work" {
		t.Fatalf("opened %q, want work", chosen)
	}
	if m.resumeOpen {
		t.Fatal("the picker stayed open after a choice")
	}
	if m.session != "work" {
		t.Fatalf("session = %q, want work", m.session)
	}
	if m.log != nil {
		_ = m.log.Close()
	}
}

// TestResumeStartupDoorQuits proves -r's esc leaves sin, while the /session
// picker's esc only closes the list and returns to the frame.
func TestResumeStartupDoorQuits(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one"))
	m := newModel("main")
	m.state = dir

	m.openResume(true)
	cmds := m.key(tui.Key{Name: "esc"})
	if len(cmds) != 1 || !cmds[0].Quit {
		t.Fatalf("the startup esc returned %v, want quit", cmds)
	}

	m.openResume(false)
	if cmds := m.key(tui.Key{Name: "esc"}); len(cmds) != 0 {
		t.Fatalf("/session esc returned %v, want no command", cmds)
	}
	if m.resumeOpen {
		t.Fatal("esc did not close the picker")
	}
}

// TestResumeDeleteRemovesALogAndRefusesTheOpenOne proves ctrl+d deletes a spent
// log and never the one being written.
func TestResumeDeleteRemovesALogAndRefusesTheOpenOne(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one"))
	writeLog(t, dir, "spent", userRecord("two"))
	m := resumeModel(t, dir)

	typeLine(m, "spent")
	m.key(tui.Key{Name: "ctrl+d"})
	if _, err := os.Stat(filepath.Join(dir, "spent.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("the spent log survived: %v", err)
	}
	if len(m.resume) != 1 {
		t.Fatalf("the list holds %d rows after the delete, want 1", len(m.resume))
	}

	m.setInput("main", 4)
	m.key(tui.Key{Name: "ctrl+d"})
	if _, err := os.Stat(filepath.Join(dir, "main.jsonl")); err != nil {
		t.Fatalf("the open log was deleted: %v", err)
	}
	if !strings.Contains(m.notice, "cannot delete") {
		t.Fatalf("notice = %q, want the refusal", m.notice)
	}
}

// splitBody is the body's rows as plain text, margins trimmed and each row cut
// at the gutter so a test can read the two columns apart.
func splitBody(t *testing.T, m *model) (string, string) {
	t.Helper()
	l := m.layoutOf()
	lines := bodyLines(m)
	listWidth := m.resumeListWidth(l.width)
	var left, right strings.Builder
	for _, line := range lines {
		content := contentOf(m, line)
		left.WriteString(strings.TrimRight(content[:listWidth], " ") + "\n")
		right.WriteString(strings.TrimRight(content[listWidth+splitGutter:], " ") + "\n")
	}
	return left.String(), right.String()
}

// TestResumeSplitPreviewsTheSelectedLog proves the second column is the selected
// log's real turns, so the operator picks a session by reading it and not by
// guessing from one opening line.
func TestResumeSplitPreviewsTheSelectedLog(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main",
		userRecord("fix the picker"),
		assistantRecord("the picker now previews"),
		userRecord("tail marker line"))
	writeLog(t, dir, "work", userRecord("an unrelated job"))
	m := resumeModel(t, dir)
	m.cols, m.rows = 110, 24

	left, right := splitBody(t, m)
	if !strings.Contains(left, "fix the picker") {
		t.Fatalf("the list does not name the log:\n%s", left)
	}
	for _, want := range []string{"fix the picker", "the picker now previews", "tail marker line"} {
		if !strings.Contains(right, want) {
			t.Errorf("the preview is missing %q:\n%s", want, right)
		}
	}
	if strings.Contains(right, "an unrelated job") {
		t.Errorf("the preview shows a log the selection does not name:\n%s", right)
	}
	if strings.Contains(left, "the picker now previews") {
		t.Errorf("the answer reached the list column:\n%s", left)
	}
}

// TestResumeSplitFollowsTheSelection proves moving the selection re-reads the
// log it lands on: a preview of the previous row would name a conversation the
// operator is not about to open.
func TestResumeSplitFollowsTheSelection(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("the newer one"))
	writeLog(t, dir, "work", userRecord("the older one"))
	now := time.Now()
	for _, id := range []string{"main", "work"} {
		at := now
		if id == "work" {
			at = now.Add(-time.Hour)
		}
		if err := os.Chtimes(filepath.Join(dir, id+".jsonl"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	m := resumeModel(t, dir)
	m.cols, m.rows = 110, 24

	_, right := splitBody(t, m)
	if !strings.Contains(right, "the newer one") {
		t.Fatalf("the first row's preview is not the newest log:\n%s", right)
	}
	m.key(tui.Key{Name: "down"})
	_, right = splitBody(t, m)
	if !strings.Contains(right, "the older one") {
		t.Fatalf("the preview did not follow the selection:\n%s", right)
	}
	if m.resumePreviewKey != "work" {
		t.Fatalf("the preview is keyed on %q, want work", m.resumePreviewKey)
	}
}

// TestResumeSplitKeepsTheListAloneOnANarrowFrame proves a pane too narrow for
// two columns keeps the list at its full width, because a preview squeezed under
// its own minimum is a column of cut words.
func TestResumeSplitKeepsTheListAloneOnANarrowFrame(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("a conversation with turns"))
	m := resumeModel(t, dir)
	m.cols, m.rows = 60, 24

	l := m.layoutOf()
	if m.resumeSplitWide(l.width) {
		t.Fatalf("a %d cell frame claims room for the split", l.width)
	}
	for _, line := range bodyLines(m) {
		if strings.Contains(contentOf(m, line), "a conversation with turns") &&
			strings.Count(contentOf(m, line), "a conversation with turns") > 1 {
			t.Fatalf("the narrow frame painted the opening line twice:\n%s", line)
		}
	}
	if got := m.resumeListWidth(l.width); got != l.width {
		t.Fatalf("the list paints at %d cells of %d, want the whole width", got, l.width)
	}
}

// TestResumeHidesALogWithNoTurn proves a log that holds no user message gets no
// row: an open that wrote nothing is not a conversation to continue. A list
// that keeps nothing says so with one dim line, so the column never reads as a
// broken panel.
func TestResumeHidesALogWithNoTurn(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main")
	m := resumeModel(t, dir)
	m.cols, m.rows = 110, 24

	if len(m.resume) != 0 {
		t.Fatalf("the picker holds %d rows for a log with no turn, want none", len(m.resume))
	}
	_, right := splitBody(t, m)
	if !strings.Contains(right, "no session") {
		t.Fatalf("the empty preview says nothing:\n%s", right)
	}
}

// TestResumeKeepsTheLogWithOneTurn pins the filter's line: a log that holds a
// user message keeps its row, and a log beside it with none gets no row.
func TestResumeKeepsTheLogWithOneTurn(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "empty", sessionRecord())
	writeLog(t, dir, "talked", sessionRecord(), userRecord("one turn"))
	m := resumeModel(t, dir)

	if got := pickedIDs(m); len(got) != 1 || got[0] != "talked" {
		t.Fatalf("the picker holds %v, want talked alone", got)
	}
}

// TestResumeSplitRowsFillTheContentWidth proves every split row is exactly the
// content width: a row wider than its pane narrows the column beside it, and the
// frame would paint past the margin.
func TestResumeSplitRowsFillTheContentWidth(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("a turn long enough to wrap at a narrow preview width "+strings.Repeat("word ", 20)))
	m := resumeModel(t, dir)

	for _, cols := range []int{73, 100, 140, 200} {
		m.cols, m.rows = cols, 24
		l := m.layoutOf()
		for i, line := range bodyLines(m) {
			if got := cells.Cells(contentOf(m, line)); got != l.width {
				t.Fatalf("%d cols row %d: %d cells, want the content width %d", cols, i, got, l.width)
			}
		}
	}
}

// TestResumeSplitCachesThePreview proves a repaint that selects the same log
// reuses the rows it built: a tick every fifty milliseconds must not re-read a
// log or re-wrap its turns.
func TestResumeSplitCachesThePreview(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one turn"), assistantRecord("one answer"))
	m := resumeModel(t, dir)
	m.cols, m.rows = 110, 24

	_ = m.view()
	reads := m.resumePreviewKey
	if reads == "" {
		t.Fatal("the first paint read no log")
	}
	rows := m.resumePreviewRuns
	_ = m.view()
	if &rows[0] != &m.resumePreviewRuns[0] {
		t.Fatal("the second paint rebuilt the preview rows")
	}

	// A close drops them, so the next open reads the log again rather than
	// painting a snapshot taken before the operator left the list.
	m.closeResume()
	if m.resumePreviewKey != "" || m.resumePreviewRuns != nil {
		t.Fatal("closing the picker kept the preview")
	}
}

// TestResumeHintSaysWhenInWords proves the meta reads as a person says it: a
// human age and a size, no minted id and no second date. The id of a log the
// operator named stays, because the name is what the lane was called.
func TestResumeHintSaysWhenInWords(t *testing.T) {
	now := time.Date(2026, 12, 11, 16, 5, 0, 0, time.UTC)
	m := newModel("main")
	m.now = now
	cases := []struct {
		name string
		pick sessionPick
		want string
	}{
		{"a log written just now", sessionPick{id: "20261211-160501", mod: now.Add(-20 * time.Second), size: 366}, "just now  366 B"},
		{"minutes", sessionPick{id: "20261211-150000", mod: now.Add(-12 * time.Minute), size: 2048}, "12m ago  2.0 KB"},
		{"hours", sessionPick{id: "20261211-100000", mod: now.Add(-5 * time.Hour), size: 1024 * 1024}, "5h ago  1.0 MB"},
		{"days", sessionPick{id: "20261208-100000", mod: now.Add(-72 * time.Hour), size: 10}, "3d ago  10 B"},
		{"weeks", sessionPick{id: "20261011-100000", mod: now.Add(-14 * 24 * time.Hour), size: 10}, "2w ago  10 B"},
		{"a named lane", sessionPick{id: "sin-route-w1", mod: now.Add(-2 * time.Hour), size: 10}, "2h ago  10 B  sin-route-w1"},
		{"a minted id with a collision suffix", sessionPick{id: "20261211-150000-2", mod: now.Add(-time.Hour), size: 10}, "1h ago  10 B"},
	}
	for _, c := range cases {
		if got := m.resumeHint(c.pick); got != c.want {
			t.Errorf("%s: hint = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestResumeHintDropsTheTimestamp proves the two dates the old hint printed are
// gone: the minted id is the creation second and the meta is the age, so the
// same fact never lands on one row twice.
func TestResumeHintDropsTheTimestamp(t *testing.T) {
	m := newModel("main")
	p := sessionPick{id: "20261211-104207", mod: m.clock(), size: 1}
	if got := m.resumeHint(p); strings.Contains(got, "12-11") || strings.Contains(got, "104207") {
		t.Fatalf("hint = %q, want neither the date column nor the raw id", got)
	}
}

// TestResumeSplitGivesThePreviewTheWidth proves the preview is the wider column
// at every width the split runs at: the list is a name and a short meta, and the
// preview is what the operator reads to choose.
func TestResumeSplitGivesThePreviewTheWidth(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("a turn"))
	m := resumeModel(t, dir)
	for _, cols := range []int{80, 100, 120, 150, 200, 400} {
		m.cols, m.rows = cols, 24
		l := m.layoutOf()
		if !m.resumeSplitWide(l.width) {
			t.Fatalf("%d cols: the split does not run", cols)
		}
		list := m.resumeListWidth(l.width)
		preview := l.width - list - splitGutter
		if preview <= list {
			t.Errorf("%d cols: preview %d is not wider than the list %d", cols, preview, list)
		}
		if list < splitListMin || preview < splitPreviewMin {
			t.Errorf("%d cols: list %d preview %d, want at least %d and %d", cols, list, preview, splitListMin, splitPreviewMin)
		}
	}
}

// TestResumeRowMarksTheOpenSession proves the row the frame is writing carries
// the mark, and that the mark is the theme's own glyph so a glyph set that
// redraws it redraws the row.
func TestResumeRowMarksTheOpenSession(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("the open one"))
	writeLog(t, dir, "spent", userRecord("a spent one"))
	m := resumeModel(t, dir)
	m.session = "main"
	m.resume = sessionPicks(dir, "main")

	for _, p := range m.resume {
		row := plainRow(m.resumeRow(60, p, false))
		marked := strings.Contains(row, th.Glyphs.ActiveMark)
		if p.current != marked {
			t.Errorf("%s: current=%v, the mark is painted=%v, row %q", p.id, p.current, marked, row)
		}
	}
}

// TestResumeFilterStillFindsAMintedID proves the id the row no longer prints is
// still searchable: an operator or a lane that knows a log by its minted id can
// type it, and the row it names is the row that answers.
func TestResumeFilterStillFindsAMintedID(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "20261211-103549", userRecord("a conversation about the rail"))
	writeLog(t, dir, "main", userRecord("another job"))
	m := resumeModel(t, dir)

	m.setInput("103549", 6)
	if got := pickedIDs(m); len(got) != 1 || got[0] != "20261211-103549" {
		t.Fatalf("filter 103549 = %v, want the minted log alone", got)
	}

	// A named log is still found by its name, ranked above an id match, so the
	// better guess keeps the top row.
	m.setInput("main", 4)
	if got := pickedIDs(m); len(got) == 0 || got[0] != "main" {
		t.Fatalf("filter main = %v, want main first", got)
	}
}
