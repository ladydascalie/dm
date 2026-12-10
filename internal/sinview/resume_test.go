package sinview

// The resume picker: this workspace's logs, the line that opened each, a filter
// on the prompt line, and the three keys a list needs.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// TestResumeFiltersTheList proves the prompt line narrows the list, on the id
// or the opening line.
func TestResumeFiltersTheList(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("fix the rail"))
	writeLog(t, dir, "work", userRecord("review the spec"))
	m := resumeModel(t, dir)

	typeLine(m, "rail")
	if rows := m.resumeMatches(); len(rows) != 1 || rows[0].id != "main" {
		t.Fatalf("filter rail = %+v, want main", rows)
	}
	m.setInput("work", 4)
	if rows := m.resumeMatches(); len(rows) != 1 || rows[0].id != "work" {
		t.Fatalf("filter work = %+v, want work", rows)
	}
	m.setInput("nothing", 7)
	if rows := m.resumeMatches(); len(rows) != 0 {
		t.Fatalf("filter nothing = %+v, want none", rows)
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
	opened := ""
	m.open = func(id string) (*sin.Session, chat, error) {
		opened = id
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return nil, nil, err
		}
		return log, &fakeChat{}, nil
	}
	m.openResume(true)

	typeLine(m, "work")
	m.key(tui.Key{Name: "enter"})
	if opened != "work" {
		t.Fatalf("opened %q, want work", opened)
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

// TestResumeEscapeQuitsTheStartupDoor proves -r's esc leaves sin, while the
// /session picker's esc only closes the list.
func TestResumeEscapeQuitsTheStartupDoor(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("one"))
	m := newModel("main")
	m.state = dir

	m.openResume(true)
	cmds := m.key(tui.Key{Name: "esc"})
	if len(cmds) != 1 || !cmds[0].Quit {
		t.Fatalf("-r esc returned %v, want quit", cmds)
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
