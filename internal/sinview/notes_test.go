package sinview

// The notes column's tests: the toggle, the refusal on a narrow frame, the
// filter, the insert, the editor round trip, and the paint. Every test drives a
// temp state root with a note file the test wrote, so nothing reads the
// operator's own notes and no test sleeps.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/sin"
	"dm/internal/tui"
)

// notesWrite writes one note into dir at a pinned age, so the list's order is
// the test's and not the disk's.
func notesWrite(t *testing.T, dir, name, body string, age time.Duration) string {
	t.Helper()
	path := filepath.Join(dir, name+".md")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	return path
}

// notesModel is a frame over one log at 100 by 24 with a temp state root and a
// workspace, and the notes directory the column will read.
func notesModel(t *testing.T, bodies ...string) (*model, string) {
	t.Helper()
	state := t.TempDir()
	log := fakeLog(t, "main", userRecord("hello"), assistantRecord("ok"))
	m := modelFor(t, log, 100, 24)
	m.stateRoot = state
	m.workspace = "/home/b/Code/one"
	dir, err := sin.NotesRoot(state, m.workspace)
	if err != nil {
		t.Fatal(err)
	}
	for i, body := range bodies {
		name := fmt.Sprintf("2026120%d-120000", i+1)
		notesWrite(t, dir, name, body, time.Duration(len(bodies)-i)*time.Hour)
	}
	return m, dir
}

// openNotesColumn opens the column with alt+n, which is the door that works
// with a line already in the field: the typed /notes needs an empty line,
// because a command is a command only while no other text stands in front of it.
func openNotesColumn(t *testing.T, m *model) {
	t.Helper()
	m.key(tui.Key{Name: "alt+n"})
	if !m.notesOpen {
		t.Fatalf("alt+n opened no column: %q", m.notice)
	}
}

// openNotesByCommand types /notes on an empty line and enters it, which is the
// command door.
func openNotesByCommand(t *testing.T, m *model) {
	t.Helper()
	m.setInput("", 0)
	typeLine(m, "/notes")
	m.key(tui.Key{Name: "enter"})
	if !m.notesOpen {
		t.Fatalf("/notes opened no column: %q", m.notice)
	}
}

// notesRunEditor runs the editor a note key asks for and applies its answer.
// The script leaves the file alone, empties it, or removes it, so the return
// path reads the real file rather than a test's guess about the editor.
func notesRunEditor(t *testing.T, m *model, key, mode string) string {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "editor.sh")
	body := "#!/bin/sh\n"
	if mode == "empty" || mode == "remove" {
		body += "for last do :; done\n"
	}
	if mode == "empty" {
		body += ": > \"$last\"\n"
	}
	if mode == "remove" {
		body += "rm -f \"$last\"\n"
	}
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", script)
	cmds := m.key(tui.Key{Name: key})
	if len(cmds) != 1 || cmds[0].Exec == nil {
		t.Fatalf("%s asked for %+v, want one program", key, cmds)
	}
	path := m.notePath
	args := cmds[0].Exec.Args
	err := exec.Command(args[0], args[1:]...).Run()
	notice := tui.Notice{Text: cmds[0].Exec.Done}
	if err != nil {
		notice.Text, notice.Err = cmds[0].Exec.Fail, err
	}
	m.apply(notice)
	return path
}

// TestNotesColumnTogglesAndAClosedColumnPaintsTheSameFrame pins the overlay's
// one promise: a closed column costs the frame nothing, and alt+n opens and
// closes it.
func TestNotesColumnTogglesAndAClosedColumnPaintsTheSameFrame(t *testing.T) {
	m, _ := notesModel(t, "first note\n", "second note\n")
	before := m.view()

	m.key(tui.Key{Name: "alt+n"})
	if !m.notesOpen {
		t.Fatalf("alt+n opened no column: %q", m.notice)
	}
	if m.view() == before {
		t.Fatal("the open column painted the frame it paints closed")
	}
	m.key(tui.Key{Name: "alt+n"})
	if m.notesOpen {
		t.Fatal("alt+n did not close the column")
	}
	if got := m.view(); got != before {
		t.Fatalf("a closed column changed the frame:\n%s", got)
	}
}

// TestNotesCommandTogglesWhileABusyTurnRuns pins the command's Reads flag: the
// column opens and closes mid-turn, and nothing reaches the queue.
func TestNotesCommandTogglesWhileABusyTurnRuns(t *testing.T) {
	q := &queueChat{}
	m, _ := notesModel(t, "a note\n")
	m.agent = q
	m.busy = true
	m.cancel = func(error) {}

	openNotesByCommand(t, m)
	if len(q.Queued()) != 0 {
		t.Fatalf("the command queued %v, want nothing", q.Queued())
	}
	// While the column is open the line is the filter, so a typed /notes is
	// search text and never a command. The command's toggle is reached from the
	// dispatch, and it closes what it opened.
	if cmds := m.command("/notes"); len(cmds) != 0 {
		t.Fatalf("the closing /notes asked for %d commands", len(cmds))
	}
	if m.notesOpen {
		t.Fatal("a second /notes left the column open")
	}
	if len(q.Queued()) != 0 {
		t.Fatalf("the closing command queued %v, want nothing", q.Queued())
	}
}

// TestNotesColumnRefusesANarrowFrame pins the floor: below 60 columns the door
// is one notice and opens nothing.
func TestNotesColumnRefusesANarrowFrame(t *testing.T) {
	m, _ := notesModel(t, "a note\n")
	m.cols = 59
	if cmds := m.key(tui.Key{Name: "alt+n"}); len(cmds) != 0 || m.notesOpen {
		t.Fatalf("a 59 column frame opened the column: %q", m.notice)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "60") {
		t.Fatalf("notice = %q err=%v, want the column floor named", m.notice, m.noticeErr)
	}
	m.cols = 60
	m.key(tui.Key{Name: "alt+n"})
	if !m.notesOpen {
		t.Fatalf("a 60 column frame refused the column: %q", m.notice)
	}
}

// TestNotesFilterNarrowsAndTheSelectionTracksIt pins the filter: the line is
// the query, the rows narrow to the matching titles, and the selection stays
// inside them as up and down move.
func TestNotesFilterNarrowsAndTheSelectionTracksIt(t *testing.T) {
	m, _ := notesModel(t, "grocery list\n", "the deploy plan\n", "another grocery note\n")
	openNotesColumn(t, m)
	if got := len(m.noteRows()); got != 3 {
		t.Fatalf("the empty filter kept %d rows, want 3", got)
	}
	typeLine(m, "grocery")
	m.key(tui.Key{Name: "down"})
	rows := m.noteRows()
	if len(rows) != 2 {
		t.Fatalf("grocery kept %d rows, want 2", len(rows))
	}
	if selIn(rows, m.notesSel) != 1 {
		t.Fatalf("down landed on %d, want the second row", selIn(rows, m.notesSel))
	}
	// A narrower query keeps the selection inside it.
	typeLine(m, " note")
	rows = m.noteRows()
	if len(rows) != 1 {
		t.Fatalf("the narrower query kept %d rows, want 1", len(rows))
	}
	if selIn(rows, m.notesSel) != 0 {
		t.Fatalf("the narrowed selection is %d, want 0", selIn(rows, m.notesSel))
	}
	if got := m.notes[rows[0]].Title; got != "another grocery note" {
		t.Fatalf("the surviving row is %q", got)
	}
}

// TestNotesEnterInsertsTheWholeNoteAtTheHeldLinesCaret pins the insert: the held
// line comes back at its own caret, the note goes in there, the column closes,
// and the notice names the note.
func TestNotesEnterInsertsTheWholeNoteAtTheHeldLinesCaret(t *testing.T) {
	m, _ := notesModel(t, "line one\nline two\n")
	typeLine(m, "ask: ")
	openNotesColumn(t, m)
	if len(m.prompt) != 0 {
		t.Fatalf("the open column left the line %q, want a filter", string(m.prompt))
	}
	m.key(tui.Key{Name: "enter"})
	if m.notesOpen {
		t.Fatal("enter left the column open")
	}
	if got, want := m.promptText(), "ask: line one\nline two"; got != want {
		t.Fatalf("the line is %q, want %q", got, want)
	}
	if m.noticeErr || m.notice != "line one" {
		t.Fatalf("notice = %q err=%v, want the note's title", m.notice, m.noticeErr)
	}
}

// TestNotesLongNoteFoldsToOnePlaceholder pins the paste rule at the threshold:
// a note over 512 runes becomes one placeholder, and the placeholder expands to
// the note in full.
func TestNotesLongNoteFoldsToOnePlaceholder(t *testing.T) {
	body := strings.Repeat("n", pasteRunes+1)
	m, _ := notesModel(t, body+"\n")
	openNotesColumn(t, m)
	m.key(tui.Key{Name: "enter"})
	if len(m.prompt) != 1 || len(m.pastes) != 1 {
		t.Fatalf("the insert left line %d store %d, want one placeholder", len(m.prompt), len(m.pastes))
	}
	if got := m.promptText(); got != body {
		t.Fatalf("the placeholder expands to %d runes, want %d", len([]rune(got)), len(body))
	}
}

// TestNotesLongNoteSendsAsItsRealText pins the send side: a note inserted from
// the column over the paste threshold reaches the loop as its whole text.
func TestNotesLongNoteSendsAsItsRealText(t *testing.T) {
	body := strings.Repeat("word ", 140) + "end"
	m, _ := notesModel(t, body+"\n")
	chat := &fakeChat{}
	m.agent = chat
	openNotesColumn(t, m)
	m.key(tui.Key{Name: "enter"})
	// The line holds one placeholder. Enter sends it, and the read the send asks
	// for is what the loop answers: the placeholder is spliced back before the
	// text leaves the view.
	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("enter asked for %+v, want one read", cmds)
	}
	m.apply(cmds[0].Read())
	if chat.input != body {
		t.Fatalf("the loop read %d runes, want the note's %d", len([]rune(chat.input)), len([]rune(body)))
	}
}

// TestNotesEscRestoresTheHeldLine pins the hold: esc closes the column and puts
// the line back exactly, caret included, so a message typed before the column
// opened is not lost to the search it was not.
func TestNotesEscRestoresTheHeldLine(t *testing.T) {
	m, _ := notesModel(t, "a note\n")
	typeLine(m, "half written")
	m.key(tui.Key{Name: "left"})
	m.key(tui.Key{Name: "left"})
	caret := m.caret
	openNotesColumn(t, m)
	typeLine(m, "note")
	m.key(tui.Key{Name: "esc"})
	if m.notesOpen {
		t.Fatal("esc left the column open")
	}
	if got := string(m.prompt); got != "half written" {
		t.Fatalf("the line came back as %q, want the held line", got)
	}
	if m.caret != caret {
		t.Fatalf("the caret came back at %d, want %d", m.caret, caret)
	}
}

// TestNotesCtrlNRefusesWhileABusyTurnRuns pins the refusal: the editor takes the
// terminal, so a turn in flight says so and runs no program.
func TestNotesCtrlNRefusesWhileABusyTurnRuns(t *testing.T) {
	m, _ := notesModel(t, "a note\n")
	openNotesColumn(t, m)
	m.busy = true
	m.cancel = func(error) {}
	if cmds := m.key(tui.Key{Name: "ctrl+n"}); len(cmds) != 0 {
		t.Fatalf("ctrl+n mid-turn asked for %d commands, want none", len(cmds))
	}
	if !m.noticeErr || !strings.Contains(m.notice, "busy") {
		t.Fatalf("notice = %q err=%v, want the busy sentence", m.notice, m.noticeErr)
	}
	if m.notePath != "" {
		t.Fatalf("a refused ctrl+n set the note path %q", m.notePath)
	}
}

// TestNotesEditorRoundTripCreatesANote pins ctrl+n end to end: the program runs
// with the fresh path, the file the editor wrote joins the list, the new note is
// the selection, and the notice says it was saved.
func TestNotesEditorRoundTripCreatesANote(t *testing.T) {
	t.Setenv("EDITOR", "true")
	m, dir := notesModel(t, "an old note\n")
	openNotesColumn(t, m)
	cmds := m.key(tui.Key{Name: "ctrl+n"})
	if len(cmds) != 1 || cmds[0].Exec == nil || m.notePath == "" {
		t.Fatalf("ctrl+n asked for %+v, want one program", cmds)
	}
	args := cmds[0].Exec.Args
	if args[len(args)-1] != m.notePath {
		t.Fatalf("the editor was given %q, want the fresh note %q", args[len(args)-1], m.notePath)
	}
	if !strings.HasPrefix(m.notePath, dir) {
		t.Fatalf("the fresh note %q is outside %q", m.notePath, dir)
	}
	if _, err := os.Stat(m.notePath); !os.IsNotExist(err) {
		t.Fatalf("ctrl+n created the file itself: %v", err)
	}
	if err := os.WriteFile(m.notePath, []byte("a brand new note\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := m.notePath
	m.apply(tui.Notice{Text: cmds[0].Exec.Done})

	if len(m.notes) != 2 {
		t.Fatalf("the list holds %d notes, want 2", len(m.notes))
	}
	rows := m.noteRows()
	n := m.notes[rows[selIn(rows, m.notesSel)]]
	if n.Path != path {
		t.Fatalf("the selection is %q, want the new note %q", n.Path, path)
	}
	if n.Title != "a brand new note" {
		t.Fatalf("the new note's title is %q", n.Title)
	}
	if m.noticeErr || m.notice != "note saved" {
		t.Fatalf("notice = %q err=%v, want the saved sentence", m.notice, m.noticeErr)
	}
}

// TestNotesEditorEmptyFileIsRemoved pins the other half of the round trip: an
// empty file is removed and no empty note joins the list.
func TestNotesEditorEmptyFileIsRemoved(t *testing.T) {
	t.Setenv("EDITOR", "true")
	m, _ := notesModel(t, "an old note\n")
	openNotesColumn(t, m)
	cmds := m.key(tui.Key{Name: "ctrl+n"})
	path := m.notePath
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m.apply(tui.Notice{Text: cmds[0].Exec.Done})

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the empty note survived: %v", err)
	}
	if len(m.notes) != 1 {
		t.Fatalf("the list holds %d notes, want the one it had", len(m.notes))
	}
	if m.noticeErr {
		t.Fatalf("the empty note is an error notice: %q", m.notice)
	}
	if m.notice != "note empty: removed" {
		t.Fatalf("notice = %q, want the emptied-file sentence", m.notice)
	}
}

// TestNotesListRereadsAfterTheEditor pins the second read: a note another
// program added while the column was open shows up when the editor returns, and
// one deleted outside the column leaves.
func TestNotesListRereadsAfterTheEditor(t *testing.T) {
	t.Setenv("EDITOR", "true")
	m, dir := notesModel(t, "first note\n", "second note\n")
	openNotesColumn(t, m)
	added := notesWrite(t, dir, "20261209-090000", "written elsewhere\n", 2*time.Hour)
	old := m.notes[0].Path

	cmds := m.key(tui.Key{Name: "ctrl+n"})
	if err := os.WriteFile(m.notePath, []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	m.apply(tui.Notice{Text: cmds[0].Exec.Done})

	var seen []string
	for _, n := range m.notes {
		seen = append(seen, filepath.Base(n.Path))
	}
	if !strings.Contains(strings.Join(seen, ","), filepath.Base(added)) {
		t.Fatalf("the note written elsewhere is missing: %v", seen)
	}
	if strings.Contains(strings.Join(seen, ","), filepath.Base(old)) {
		t.Fatalf("the deleted note is still listed: %v", seen)
	}
}

// TestNotesCtrlDDeletesSelectedNoteAndClampsSelection pins the delete round
// trip: the file goes, the list is read again, and the last row clamps to the
// new last row.
func TestNotesCtrlDDeletesSelectedNoteAndClampsSelection(t *testing.T) {
	m, _ := notesModel(t, "first note\n", "second note\n", "third note\n")
	openNotesColumn(t, m)
	rows := m.noteRows()
	m.notesSel = len(rows) - 1
	doomed := m.notes[rows[m.notesSel]]

	m.key(tui.Key{Name: "ctrl+d"})

	if _, err := os.Stat(doomed.Path); !os.IsNotExist(err) {
		t.Fatalf("the selected note survived: %v", err)
	}
	if len(m.notes) != 2 {
		t.Fatalf("the list holds %d notes, want 2", len(m.notes))
	}
	if m.noticeErr || m.notice != "deleted "+doomed.Title {
		t.Fatalf("notice = %q err=%v, want the deleted title", m.notice, m.noticeErr)
	}
	rows = m.noteRows()
	if got := selIn(rows, m.notesSel); got != len(rows)-1 {
		t.Fatalf("the selection is %d, want the new last row %d", got, len(rows)-1)
	}
	for _, n := range m.notes {
		if n.Path == doomed.Path {
			t.Fatalf("the deleted note is still listed: %q", n.Path)
		}
	}
}

// TestNotesCtrlDFirstAndLastRows pins both ends of the list. Deleting the
// first row keeps the selection on the row that moves into its place.
func TestNotesCtrlDFirstAndLastRows(t *testing.T) {
	for _, tc := range []struct {
		name string
		last bool
	}{
		{name: "first"},
		{name: "last", last: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := notesModel(t, "first note\n", "second note\n", "third note\n")
			openNotesColumn(t, m)
			rows := m.noteRows()
			if tc.last {
				m.notesSel = len(rows) - 1
			}
			doomed := m.notes[rows[selIn(rows, m.notesSel)]]
			m.key(tui.Key{Name: "ctrl+d"})
			if _, err := os.Stat(doomed.Path); !os.IsNotExist(err) {
				t.Fatalf("the selected note survived: %v", err)
			}
			rows = m.noteRows()
			if len(rows) != 2 {
				t.Fatalf("the filtered list holds %d rows, want 2", len(rows))
			}
			want := 0
			if tc.last {
				want = 1
			}
			if got := selIn(rows, m.notesSel); got != want {
				t.Fatalf("the selection is %d, want %d", got, want)
			}
		})
	}
}

// TestNotesCtrlDRefusesWithoutARow pins the empty-store refusal. It removes
// nothing and leaves the column open.
func TestNotesCtrlDRefusesWithoutARow(t *testing.T) {
	m, dir := notesModel(t)
	openNotesColumn(t, m)
	m.key(tui.Key{Name: "ctrl+d"})
	if !m.noticeErr || m.notice != "no note to delete" {
		t.Fatalf("notice = %q err=%v, want the empty-store refusal", m.notice, m.noticeErr)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("the empty store gained %d entries", len(entries))
	}
	if !m.notesOpen {
		t.Fatal("the refusal closed the column")
	}
}

// TestNotesCtrlDExternalDeleteLeavesListAlone pins the stale-row case: a file
// removed outside the column produces the remove error and no list movement.
func TestNotesCtrlDExternalDeleteLeavesListAlone(t *testing.T) {
	m, _ := notesModel(t, "first note\n", "second note\n")
	openNotesColumn(t, m)
	doomed := m.notes[0]
	if err := os.Remove(doomed.Path); err != nil {
		t.Fatal(err)
	}
	before := append([]sin.Note(nil), m.notes...)
	beforeSel := m.notesSel

	m.key(tui.Key{Name: "ctrl+d"})

	if !m.noticeErr || !strings.HasPrefix(m.notice, "delete: ") {
		t.Fatalf("notice = %q err=%v, want the remove error", m.notice, m.noticeErr)
	}
	if len(m.notes) != len(before) {
		t.Fatalf("the list changed from %d to %d notes", len(before), len(m.notes))
	}
	for i := range before {
		if m.notes[i].Path != before[i].Path || m.notes[i].Title != before[i].Title {
			t.Fatalf("row %d changed from %+v to %+v", i, before[i], m.notes[i])
		}
	}
	if m.notesSel != beforeSel {
		t.Fatalf("the selection moved from %d to %d", beforeSel, m.notesSel)
	}
}

// TestNotesCtrlERunsEditorOnSelectedPath pins the editor command: one Exec,
// with the selected note's own path last in argv.
func TestNotesCtrlERunsEditorOnSelectedPath(t *testing.T) {
	t.Setenv("EDITOR", "fake-editor --flag")
	m, _ := notesModel(t, "first note\n", "second note\n")
	openNotesColumn(t, m)
	rows := m.noteRows()
	m.notesSel = 1
	want := m.notes[rows[selIn(rows, m.notesSel)]].Path

	cmds := m.key(tui.Key{Name: "ctrl+e"})

	if len(cmds) != 1 || cmds[0].Exec == nil {
		t.Fatalf("ctrl+e asked for %+v, want one program", cmds)
	}
	args := cmds[0].Exec.Args
	if len(args) == 0 || args[len(args)-1] != want {
		t.Fatalf("the editor argv is %q, want the selected path %q last", args, want)
	}
	if got := strings.Join(args, " "); !strings.HasPrefix(got, "fake-editor --flag ") {
		t.Fatalf("the editor argv is %q, want the fake editor and its flag", got)
	}
	if m.notePath != want {
		t.Fatalf("the editor path is %q, want %q", m.notePath, want)
	}
}

// TestNotesCtrlERefusesWhileBusy pins the terminal guard: a turn in flight
// gets the frame's busy sentence and no editor command.
func TestNotesCtrlERefusesWhileBusy(t *testing.T) {
	m, _ := notesModel(t, "a note\n")
	openNotesColumn(t, m)
	m.busy = true
	m.cancel = func(error) {}
	if cmds := m.key(tui.Key{Name: "ctrl+e"}); len(cmds) != 0 {
		t.Fatalf("ctrl+e mid-turn asked for %d commands, want none", len(cmds))
	}
	if !m.noticeErr || m.notice != "busy: finish or esc first" {
		t.Fatalf("notice = %q err=%v, want the busy sentence", m.notice, m.noticeErr)
	}
	if m.notePath != "" {
		t.Fatalf("a refused ctrl+e set the note path %q", m.notePath)
	}
}

// TestNotesCtrlERefusesWithoutARow pins the empty-store refusal.
func TestNotesCtrlERefusesWithoutARow(t *testing.T) {
	m, _ := notesModel(t)
	openNotesColumn(t, m)
	if cmds := m.key(tui.Key{Name: "ctrl+e"}); len(cmds) != 0 {
		t.Fatalf("ctrl+e with no row asked for %d commands, want none", len(cmds))
	}
	if !m.noticeErr || m.notice != "no note to edit" {
		t.Fatalf("notice = %q err=%v, want the empty-store refusal", m.notice, m.noticeErr)
	}
	if m.notePath != "" {
		t.Fatalf("a refused ctrl+e set the note path %q", m.notePath)
	}
}

// TestNotesCtrlEEditedTitleReordersAndSelectionFollows pins the editor return:
// a changed title and Mod order are read back, and the edited note stays selected.
func TestNotesCtrlEEditedTitleReordersAndSelectionFollows(t *testing.T) {
	t.Setenv("EDITOR", "true")
	m, _ := notesModel(t, "alpha note\n", "beta note\n", "gamma note\n")
	openNotesColumn(t, m)
	rows := m.noteRows()
	m.notesSel = len(rows) - 1
	beforePos := selIn(rows, m.notesSel)
	path := m.notes[rows[beforePos]].Path
	cmds := m.key(tui.Key{Name: "ctrl+e"})
	if len(cmds) != 1 || cmds[0].Exec == nil {
		t.Fatalf("ctrl+e asked for %+v, want one program", cmds)
	}
	if err := os.WriteFile(path, []byte("renamed alpha\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	newest := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, newest, newest); err != nil {
		t.Fatal(err)
	}
	m.apply(tui.Notice{Text: cmds[0].Exec.Done})

	if len(m.notes) != 3 {
		t.Fatalf("the list holds %d notes, want 3", len(m.notes))
	}
	if m.notes[0].Path != path || m.notes[0].Title != "renamed alpha" {
		t.Fatalf("the first row is %+v, want the renamed note", m.notes[0])
	}
	rows = m.noteRows()
	afterPos := selIn(rows, m.notesSel)
	if afterPos == beforePos {
		t.Fatalf("the edited note stayed at row %d, want its new order", afterPos)
	}
	selected := m.notes[rows[afterPos]]
	if selected.Path != path {
		t.Fatalf("the selection is %q, want the edited note %q", selected.Path, path)
	}
	if m.noticeErr || m.notice != "note saved" {
		t.Fatalf("notice = %q err=%v, want the saved sentence", m.notice, m.noticeErr)
	}
}

// TestNotesCtrlEEmptyFileRemovesNote pins the shared emptied-file rule for an
// existing note: the file is removed and no empty row joins the list.
func TestNotesCtrlEEmptyFileRemovesNote(t *testing.T) {
	t.Setenv("EDITOR", "true")
	m, _ := notesModel(t, "keep this note\n", "erase this note\n")
	openNotesColumn(t, m)
	rows := m.noteRows()
	m.notesSel = len(rows) - 1
	path := m.notes[rows[selIn(rows, m.notesSel)]].Path
	cmds := m.key(tui.Key{Name: "ctrl+e"})
	if err := os.WriteFile(path, []byte(" \n\t\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.apply(tui.Notice{Text: cmds[0].Exec.Done})

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the emptied note survived: %v", err)
	}
	if len(m.notes) != 1 {
		t.Fatalf("the list holds %d notes, want 1", len(m.notes))
	}
	if m.noticeErr || m.notice != "note empty: removed" {
		t.Fatalf("notice = %q err=%v, want the emptied-file sentence", m.notice, m.noticeErr)
	}
	for _, n := range m.notes {
		if n.Path == path {
			t.Fatalf("the emptied note is still listed: %q", n.Path)
		}
	}
	if rows := m.noteRows(); selIn(rows, m.notesSel) >= len(rows) {
		t.Fatalf("the selection is outside the remaining rows")
	}
}

// TestNotesCtrlEFailedEditorKeepsExistingNote pins the difference between a
// fresh path and an existing note when the editor returns an error.
func TestNotesCtrlEFailedEditorKeepsExistingNote(t *testing.T) {
	t.Setenv("EDITOR", "true")
	m, _ := notesModel(t, "keep this note\n")
	openNotesColumn(t, m)
	path := m.notes[0].Path
	cmds := m.key(tui.Key{Name: "ctrl+e"})
	m.apply(tui.Notice{Text: cmds[0].Exec.Fail, Err: fmt.Errorf("editor broke")})
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the failed edit removed the existing note: %v", err)
	}
	if !m.noticeErr || !strings.HasPrefix(m.notice, "editor: ") {
		t.Fatalf("notice = %q err=%v, want the editor error", m.notice, m.noticeErr)
	}
}

// TestNotesCtrlDAndCtrlEUseFilteredSelection pins the row lookup for both keys:
// a filter and a moved selection choose the filtered row, not whole-list row zero,
// and neither key edits the filter text.
func TestNotesCtrlDAndCtrlEUseFilteredSelection(t *testing.T) {
	t.Run("delete", func(t *testing.T) {
		m, _ := notesModel(t, "zero row\n", "needle one\n", "needle two\n")
		openNotesColumn(t, m)
		typeLine(m, "needle")
		m.key(tui.Key{Name: "down"})
		rows := m.noteRows()
		if len(rows) != 2 {
			t.Fatalf("the filter kept %d rows, want 2", len(rows))
		}
		target := m.notes[rows[selIn(rows, m.notesSel)]]
		unfilteredFirst := m.notes[0].Path
		if target.Path == unfilteredFirst {
			t.Fatal("the fixture selected whole-list row zero")
		}
		filter := m.promptText()
		m.key(tui.Key{Name: "ctrl+d"})
		if _, err := os.Stat(target.Path); !os.IsNotExist(err) {
			t.Fatalf("the filtered selection survived: %v", err)
		}
		if _, err := os.Stat(unfilteredFirst); err != nil {
			t.Fatalf("whole-list row zero was removed: %v", err)
		}
		if m.promptText() != filter {
			t.Fatalf("ctrl+d changed the filter from %q to %q", filter, m.promptText())
		}
	})

	t.Run("edit", func(t *testing.T) {
		t.Setenv("EDITOR", "true")
		m, _ := notesModel(t, "zero row\n", "needle one\n", "needle two\n")
		openNotesColumn(t, m)
		typeLine(m, "needle")
		m.key(tui.Key{Name: "down"})
		rows := m.noteRows()
		target := m.notes[rows[selIn(rows, m.notesSel)]]
		unfilteredFirst := m.notes[0].Path
		if target.Path == unfilteredFirst {
			t.Fatal("the fixture selected whole-list row zero")
		}
		filter := m.promptText()
		cmds := m.key(tui.Key{Name: "ctrl+e"})
		if len(cmds) != 1 || cmds[0].Exec == nil {
			t.Fatalf("ctrl+e asked for %+v, want one program", cmds)
		}
		args := cmds[0].Exec.Args
		if args[len(args)-1] != target.Path {
			t.Fatalf("the editor got %q, want the filtered selection %q", args[len(args)-1], target.Path)
		}
		if m.promptText() != filter {
			t.Fatalf("ctrl+e changed the filter from %q to %q", filter, m.promptText())
		}
	})
}

// TestNotesColumnPaintsNoticesOnItsBottomRow pins the notice's home while the
// column is open. The footer's right-aligned copy used to be clipped away.
func TestNotesColumnPaintsNoticesOnItsBottomRow(t *testing.T) {
	for _, tc := range []struct {
		name       string
		bodies     []string
		act        func(*testing.T, *model)
		wantNotice string
		wantPaint  string
		wantErr    bool
	}{
		{
			name:   "delete",
			bodies: []string{"first note\n"},
			act: func(t *testing.T, m *model) {
				m.key(tui.Key{Name: "ctrl+d"})
			},
			wantNotice: "deleted first note",
			wantPaint:  "deleted first note",
		},
		{
			name:   "busy refusal",
			bodies: []string{"a note\n"},
			act: func(t *testing.T, m *model) {
				m.busy = true
				m.cancel = func(error) {}
				m.key(tui.Key{Name: "ctrl+e"})
			},
			wantNotice: "busy: finish or esc first",
			wantPaint:  "busy: finish or esc first",
			wantErr:    true,
		},
		{
			name:   "remove error",
			bodies: []string{"first note\n", "second note\n"},
			act: func(t *testing.T, m *model) {
				if err := os.Remove(m.notes[0].Path); err != nil {
					t.Fatal(err)
				}
				m.key(tui.Key{Name: "ctrl+d"})
			},
			wantNotice: "delete: ",
			wantPaint:  "delete: remove",
			wantErr:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := notesModel(t, tc.bodies...)
			m.cols = 100
			openNotesColumn(t, m)
			tc.act(t, m)
			if !strings.HasPrefix(m.notice, tc.wantNotice) || m.noticeErr != tc.wantErr {
				t.Fatalf("notice = %q err=%v, want prefix %q err=%v", m.notice, m.noticeErr, tc.wantNotice, tc.wantErr)
			}
			frame := m.frame()
			for y, row := range frame {
				if got := segment.SegCells(row.segs); got != m.cols {
					t.Fatalf("row %d is %d cells, want %d", y, got, m.cols)
				}
			}
			bottom := frame[len(frame)-1].segs
			if got := plainRow(bottom); !strings.Contains(got, tc.wantPaint) {
				t.Fatalf("the column's bottom row is %q, want it to paint %q", got, tc.wantPaint)
			}
			if got := strings.Count(m.view(), tc.wantPaint); got != 1 {
				t.Fatalf("the frame paints %q %d times, want once", tc.wantPaint, got)
			}
			if tc.wantErr {
				found := false
				for _, seg := range bottom {
					if seg.FG == th.States["error"].Colour && strings.Contains(seg.Text, tc.wantPaint) {
						found = true
					}
				}
				if !found {
					t.Fatalf("the bottom row does not paint %q in the error ink", tc.wantPaint)
				}
			}
		})
	}
}

// TestNotesFreshEditorCreatesNoFile pins the abandoned fresh-note case. The
// path never existed, so the return is the non-error empty-note result.
func TestNotesFreshEditorCreatesNoFile(t *testing.T) {
	m, _ := notesModel(t, "an old note\n")
	openNotesColumn(t, m)

	path := notesRunEditor(t, m, "ctrl+n", "noop")

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the abandoned fresh path exists or stat failed unexpectedly: %v", err)
	}
	if m.noticeErr || m.notice != "note empty: removed" {
		t.Fatalf("notice = %q err=%v, want the non-error empty-note result", m.notice, m.noticeErr)
	}
	if len(m.notes) != 1 || m.notes[0].Title != "an old note" {
		t.Fatalf("the re-read list is %+v, want only the old note", m.notes)
	}
}

// TestNotesExistingNoteVanishesMidEditIsAnError pins the other missing-file
// case. An existing note is the operator's file, so its disappearance is a read
// error and no other note is removed.
func TestNotesExistingNoteVanishesMidEditIsAnError(t *testing.T) {
	m, _ := notesModel(t, "keep this note\n", "vanish mid-edit\n")
	openNotesColumn(t, m)
	rows := m.noteRows()
	m.notesSel = len(rows) - 1
	vanished := m.notes[rows[selIn(rows, m.notesSel)]].Path
	kept := m.notes[rows[0]].Path

	notesRunEditor(t, m, "ctrl+e", "remove")

	if _, err := os.Stat(vanished); !os.IsNotExist(err) {
		t.Fatalf("the fake editor did not remove its note: %v", err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("another note was removed: %v", err)
	}
	if !m.noticeErr || !strings.HasPrefix(m.notice, "note: ") || !strings.Contains(m.notice, "no such file") {
		t.Fatalf("notice = %q err=%v, want the existing note's read error", m.notice, m.noticeErr)
	}
	if len(m.notes) != 1 || m.notes[0].Path != kept {
		t.Fatalf("the re-read list is %+v, want only the surviving note", m.notes)
	}
}

// TestNotesEditorReadFailureLeavesNoteAlone pins the difference between an
// unreadable file and an emptied one. A successful editor exit must not turn a
// read failure into a removal.
func TestNotesEditorReadFailureLeavesNoteAlone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read a mode 000 file; this refusal needs an unprivileged user")
	}
	m, _ := notesModel(t, "do not erase\n")
	openNotesColumn(t, m)
	rows := m.noteRows()
	path := m.notes[rows[selIn(rows, m.notesSel)]].Path
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })

	notesRunEditor(t, m, "ctrl+e", "noop")

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the unreadable note was removed: %v", err)
	}
	if !m.noticeErr || !strings.HasPrefix(m.notice, "note: ") {
		t.Fatalf("notice = %q err=%v, want one read error", m.notice, m.noticeErr)
	}
	if len(m.notes) != 1 {
		t.Fatalf("the re-read list holds %d notes, want 1", len(m.notes))
	}
	if want := strings.TrimSuffix(filepath.Base(path), ".md"); m.notes[0].Title != want {
		t.Fatalf("the re-read title is %q, want the unreadable file's fallback %q", m.notes[0].Title, want)
	}
}

// TestNotesEditorEmptyRemoveFailureIsAnError pins the removal result. An
// emptied file that cannot be removed stays on disk and reports the error.
func TestNotesEditorEmptyRemoveFailureIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can remove a file in a mode 0500 directory; this refusal needs an unprivileged user")
	}
	m, _ := notesModel(t, "erase me\n")
	openNotesColumn(t, m)
	rows := m.noteRows()
	path := m.notes[rows[selIn(rows, m.notesSel)]].Path
	if err := os.Chmod(m.notesDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(m.notesDir, 0o700) })

	notesRunEditor(t, m, "ctrl+e", "empty")

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the emptied note did not remain readable: %v", err)
	}
	if len(b) != 0 {
		t.Fatalf("the fake editor left %q, want an empty file", b)
	}
	if !m.noticeErr || !strings.HasPrefix(m.notice, "note empty: ") || m.notice == "note empty: removed" {
		t.Fatalf("notice = %q err=%v, want the removal error", m.notice, m.noticeErr)
	}
	if len(m.notes) != 1 {
		t.Fatalf("the re-read list holds %d notes, want the file that remains", len(m.notes))
	}
}

// TestNotesColumnKeepsEveryRowColsCellsWide pins the geometry: with the column
// open every row of the frame is exactly cols cells wide, the main content is
// clipped to what the column leaves, and the column takes
// min(max(cols/3, 20), 36) cells with one cell of gap.
func TestNotesColumnKeepsEveryRowColsCellsWide(t *testing.T) {
	for _, cols := range []int{60, 80, 120} {
		m, _ := notesModel(t, "a note with a long enough title to run past the column\n")
		m.cols = cols
		openNotesColumn(t, m)
		for y, r := range m.frame() {
			if got := segment.SegCells(r.segs); got != cols {
				t.Fatalf("%d cols: row %d is %d cells, want %d", cols, y, got, cols)
			}
		}
		if want := min(max(cols/3, notesColMin), notesColMax); m.notesCols() != want {
			t.Fatalf("%d cols: column is %d cells, want %d", cols, m.notesCols(), want)
		}
		// The column's own rows are the column's width each.
		for y, r := range m.notesColRows(m.notesCols(), 6) {
			if got := segment.SegCells(r); got != m.notesCols() {
				t.Fatalf("%d cols: column row %d is %d cells, want %d", cols, y, got, m.notesCols())
			}
		}
	}
}

// TestNotesColumnPaintsItsRows pins what the column shows: the header names the
// count and the keys, a row per note, the selected row on the focus ground, and
// one dim row when the store is empty.
func TestNotesColumnPaintsItsRows(t *testing.T) {
	m, _ := notesModel(t, "alpha note\n", "beta note\n")
	openNotesColumn(t, m)
	rows := m.notesColRows(m.notesCols(), 6)
	head := plainRow(rows[0])
	if !strings.Contains(head, "notes 2") || !strings.Contains(head, "ctrl+n") {
		t.Fatalf("header = %q, want the count and the keys", head)
	}
	// The list is newest first, so the first row is the note the store ranks
	// first and the selection starts on it.
	first := m.notes[0].Title
	sel := rows[1]
	if !sameString(plainRow(sel), " "+first) {
		t.Fatalf("selected row = %q, want %s", plainRow(sel), first)
	}
	if sel[0].BG != th.Palette.RailFocusBG {
		t.Fatalf("the selected row's ground is not the focus ground")
	}

	empty, _ := notesModel(t)
	openNotesColumn(t, empty)
	erows := empty.notesColRows(empty.notesCols(), 6)
	if got := strings.TrimSpace(plainRow(erows[1])); got != "no notes yet" {
		t.Fatalf("empty store row = %q, want the one notice row", got)
	}
}

// sameString trims the padding off a painted row and compares it whole.
func sameString(got, want string) bool {
	return strings.TrimRight(got, " ") == want
}

// TestNotesHiddenBelowTheFloorKeepsEveryRowColsCellsWide pins the paint rule the
// door alone could not: a resize under 60 columns leaves the column open in
// state and paints no column, so every frame row is exactly cols cells wide and
// the frame still builds. A resize back over the floor paints the column again.
func TestNotesHiddenBelowTheFloorKeepsEveryRowColsCellsWide(t *testing.T) {
	m, _ := notesModel(t, "a note\n")
	m.cols = 100
	openNotesColumn(t, m)
	wide := m.view()

	for _, cols := range []int{59, 40, 20, 10} {
		m.cols = cols
		if !m.notesOpen {
			t.Fatalf("%d cols: the column left the state, want it open and hidden", cols)
		}
		if !m.notesHidden() {
			t.Fatalf("%d cols: the column does not report itself hidden", cols)
		}
		for y, r := range m.frame() {
			if got := segment.SegCells(r.segs); got != cols {
				t.Fatalf("%d cols: row %d is %d cells, want %d", cols, y, got, cols)
			}
		}
		if lines := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n"); len(lines) != m.rows {
			t.Fatalf("%d cols: the frame painted %d rows, want %d", cols, len(lines), m.rows)
		}
		// The footer says the column is standing down, until the row is too
		// narrow to carry the words at all.
		if label := "notes hidden"; cols >= 40 && !strings.Contains(m.view(), label) {
			t.Errorf("%d cols: the footer does not say the column is hidden", cols)
		}
	}

	m.cols = 100
	if m.notesHidden() {
		t.Fatal("the column is still hidden at 100 columns")
	}
	if got := m.view(); got != wide {
		t.Fatalf("the column did not come back after the resize:\n%s", got)
	}
}

// TestNotesHeldLineKeepsItsPasteBlock pins the hold's other half: a placeholder
// rune is only a rune while its block lives, so the held line carries its store
// with it and esc restores the exact pre-open line, caret and pastes.
func TestNotesHeldLineKeepsItsPasteBlock(t *testing.T) {
	body := strings.Repeat("word ", 200)
	m, _ := notesModel(t, "a note\n")
	m.pasteText(body)
	typeLine(m, " and tail")
	m.key(tui.Key{Name: "left"})
	before, caret := append([]rune(nil), m.prompt...), m.caret
	if want := 1000 + len(" and tail"); utf8.RuneCountInString(m.promptText()) != want {
		t.Fatalf("the line reads %d runes before the open, want %d", utf8.RuneCountInString(m.promptText()), want)
	}

	openNotesColumn(t, m)
	if len(m.prompt) != 0 || len(m.pastes) != 0 {
		t.Fatalf("the open column left line %d store %d, want an empty filter", len(m.prompt), len(m.pastes))
	}
	m.key(tui.Key{Name: "esc"})

	if string(m.prompt) != string(before) {
		t.Fatalf("the prompt came back as %q, want %q", string(m.prompt), string(before))
	}
	if m.caret != caret {
		t.Fatalf("the caret came back at %d, want %d", m.caret, caret)
	}
	if len(m.pastes) != 1 {
		t.Fatalf("the store came back with %d blocks, want the one it held", len(m.pastes))
	}
	if got := utf8.RuneCountInString(m.promptText()); got != 1000+len(" and tail") {
		t.Fatalf("the restored line reads %d runes, want the block and the tail", got)
	}
	if !strings.HasPrefix(m.promptText(), body) {
		t.Fatalf("the restored block is not the block that was pasted")
	}
}

// TestNotesInsertLandsBesideALivePlaceholder pins the same rule on enter: the
// note goes in beside the held placeholder and the held block is live, so
// promptText carries both the block's text and the note.
func TestNotesInsertLandsBesideALivePlaceholder(t *testing.T) {
	body := strings.Repeat("word ", 200)
	m, _ := notesModel(t, "the note text\n")
	m.pasteText(body)
	openNotesColumn(t, m)
	m.key(tui.Key{Name: "enter"})

	got := m.promptText()
	if !strings.HasPrefix(got, body) {
		t.Fatalf("the line reads %q, want the block first", got)
	}
	if !strings.HasSuffix(got, "the note text") {
		t.Fatalf("the note did not land beside the block: %q", got)
	}
	if want := 1000 + len("the note text"); utf8.RuneCountInString(got) != want {
		t.Fatalf("the line reads %d runes, want %d", utf8.RuneCountInString(got), want)
	}
	if len(m.pastes) != 1 {
		t.Fatalf("the store holds %d blocks, want the held one", len(m.pastes))
	}
}

// TestNotesRowsAreClippedAndTheCaretSurvives pins the clip: the main content is
// cut to what the column leaves and the caret cell is kept only where it lands
// in the main content.
func TestNotesRowsAreClippedAndTheCaretSurvives(t *testing.T) {
	m, _ := notesModel(t, "a note\n")
	typeLine(m, "a long line typed into the field")
	openNotesColumn(t, m)
	// The filter line is the line now, so its caret is inside the main content.
	frame := m.frame()
	found := false
	for _, r := range frame {
		if r.caret >= 0 {
			found = true
			if r.caret >= m.cols-m.notesCols()-1 {
				t.Fatalf("the caret landed at %d, inside the column", r.caret)
			}
		}
	}
	if !found {
		t.Fatal("the open column lost the caret row")
	}
	// A line longer than the main content keeps a row of cols cells.
	if got, want := cells.Cells(m.view()), m.cols; got < want {
		t.Fatalf("the view is narrower than the frame")
	}
}
